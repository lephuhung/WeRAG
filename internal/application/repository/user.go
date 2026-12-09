package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/gorm"
)

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrUserAlreadyExists  = errors.New("user already exists")
	ErrTokenNotFound      = errors.New("token not found")
	ErrCannotRevokeSelf   = errors.New("cannot revoke your own system admin privileges")
	ErrLastSystemAdmin    = errors.New("cannot revoke the last remaining system administrator")
	ErrUserNotSystemAdmin = errors.New("user is not a system administrator")
)

// userRepository implements user repository interface
type userRepository struct {
	db *gorm.DB
}

// NewUserRepository creates a new user repository
func NewUserRepository(db *gorm.DB) interfaces.UserRepository {
	return &userRepository{db: db}
}

// CreateUser creates a user
func (r *userRepository) CreateUser(ctx context.Context, user *types.User) error {
	// users.tenant_id is nullable in both PostgreSQL and SQLite. GORM would
	// otherwise serialise the uint64 zero value as 0, which violates the
	// PostgreSQL FK and loses the distinction between "not provisioned yet"
	// and a real tenant. Omitting the column stores SQL NULL; reads hydrate it
	// back as zero, the domain sentinel used by tenantless auth flows.
	if user != nil && user.TenantID == 0 {
		return r.db.WithContext(ctx).Omit("tenant_id").Create(user).Error
	}
	return r.db.WithContext(ctx).Create(user).Error
}

// GetUserByID gets a user by ID
func (r *userRepository) GetUserByID(ctx context.Context, id string) (*types.User, error) {
	var user types.User
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// GetUsersByIDs batch-fetches users by id with a single SELECT … WHERE id IN (…)
// and projects the result into a map keyed by user id. Returns an empty
// map for an empty input slice. Missing ids are silently absent from
// the result (consistent with the interface contract used by tenant
// member hydration).
func (r *userRepository) GetUsersByIDs(ctx context.Context, ids []string) (map[string]*types.User, error) {
	out := make(map[string]*types.User, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var users []*types.User
	if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		out[u.ID] = u
	}
	return out, nil
}

// GetUserByEmail gets a user by email, case-insensitively: sign-up stores
// the address lower-cased and phones capitalise the first letter at login
// (index idx_users_email_lower, migration 000206).
func (r *userRepository) GetUserByEmail(ctx context.Context, email string) (*types.User, error) {
	var user types.User
	if err := r.db.WithContext(ctx).Where("LOWER(email) = LOWER(?)", strings.TrimSpace(email)).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// GetUserByUsername gets a user by username
func (r *userRepository) GetUserByUsername(ctx context.Context, username string) (*types.User, error) {
	var user types.User
	if err := r.db.WithContext(ctx).Where("username = ?", username).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// GetUserByTenantID returns the user an organization API key acts as, in
// one query:
//
//  1. the earliest active admin member of the tenant (tenant_members role
//     admin or legacy owner, status active, not deleted; earliest
//     membership created_at, then membership id);
//  2. else the earliest user whose home pointer users.tenant_id is the
//     tenant (created_at, then id).
//
// The id tiebreaks make the choice deterministic when timestamps tie. The
// row's is_active is not filtered: a locked choice is returned so the caller
// can refuse it, rather than silently moving the key to another account.
func (r *userRepository) GetUserByTenantID(ctx context.Context, tenantID uint64) (*types.User, error) {
	var user types.User
	err := r.db.WithContext(ctx).
		Joins("LEFT JOIN tenant_members tm ON tm.user_id = users.id AND tm.tenant_id = ? "+
			"AND tm.deleted_at IS NULL AND tm.status = ? AND tm.role IN ?",
			tenantID, types.TenantMemberStatusActive,
			[]types.TenantRole{types.TenantRoleAdmin, types.TenantRoleOwner}).
		Where("tm.id IS NOT NULL OR users.tenant_id = ?", tenantID).
		Order("CASE WHEN tm.id IS NULL THEN 1 ELSE 0 END, tm.created_at ASC, tm.id ASC, users.created_at ASC, users.id ASC").
		Take(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// guardedUserColumns are never written by UpdateUser. Its callers load a
// row, change a field and save the whole row back; a lock (SetUserActive)
// or an address confirmation (MarkEmailVerified) committed in between would
// otherwise be silently undone by the stale copy. Those two methods are the
// only writers of these columns (CreateUser sets them on insert).
//
// is_system_admin and can_access_all_tenants are guarded the same way: a
// stale save by the target (profile, preferences) must not undo a revoke or
// a promote. PromoteSystemAdmin / RevokeSystemAdmin are their writers.
//
// last_login_at is written by RecordLogin on every sign-in; a copy loaded
// before that sign-in must not move it back.
var guardedUserColumns = []string{"is_active", "email_verified_at", "is_system_admin", "can_access_all_tenants", "last_login_at"}

// UpdateUser saves every column of user except the guarded ones (account
// state and platform role, see guardedUserColumns).
func (r *userRepository) UpdateUser(ctx context.Context, user *types.User) error {
	if user != nil && user.TenantID == 0 {
		return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// Preserve Save's all-fields behaviour while keeping the nullable
			// tenant column out of the struct write, then explicitly store NULL.
			// Writing uint64(0) would violate the PostgreSQL tenant FK.
			if err := tx.Omit(append([]string{"tenant_id"}, guardedUserColumns...)...).Save(user).Error; err != nil {
				return err
			}
			return tx.Model(&types.User{}).
				Where("id = ?", user.ID).
				UpdateColumn("tenant_id", nil).Error
		})
	}
	return r.db.WithContext(ctx).Omit(guardedUserColumns...).Save(user).Error
}

// RecordLogin stamps users.last_login_at with one targeted UPDATE (never a
// whole-row save, which would race with the other writers of the row).
// Only moves forward: an older time (a slow request) does not overwrite a
// newer one.
func (r *userRepository) RecordLogin(ctx context.Context, userID string, at time.Time) error {
	return r.db.WithContext(ctx).Model(&types.User{}).
		Where("id = ? AND (last_login_at IS NULL OR last_login_at < ?)", userID, at).
		UpdateColumn("last_login_at", at).Error
}

// DeleteUser deletes a user
func (r *userRepository) DeleteUser(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Where("id = ?", id).Delete(&types.User{}).Error
}

// ListUsers lists every user (any role, any active state) with pagination
// and an optional username/email ILIKE filter plus an account-state filter
// (types.UserStatusFilter; empty = all). Returns the total count
// alongside the page so the system-admin UI can paginate without a second
// roundtrip. Ordered created_at DESC, id ASC — same stable ordering as
// ListSystemAdmins.
func (r *userRepository) ListUsers(ctx context.Context, offset, limit int, query string, status types.UserStatusFilter) ([]*types.User, int64, error) {
	var users []*types.User
	var total int64

	base := r.db.WithContext(ctx).Model(&types.User{})
	if query != "" {
		pattern := "%" + query + "%"
		base = base.Where("username ILIKE ? OR email ILIKE ?", pattern, pattern)
	}
	switch status {
	case types.UserStatusActive:
		base = base.Where("is_active = ? AND email_verified_at IS NOT NULL", true)
	case types.UserStatusUnverified:
		base = base.Where("is_active = ? AND email_verified_at IS NULL", true)
	case types.UserStatusDisabled:
		base = base.Where("is_active = ?", false)
	case types.UserStatusIdle:
		cutoff := time.Now().AddDate(0, 0, -types.UserIdleDays)
		base = base.Where("is_active = ? AND COALESCE(last_login_at, created_at) < ?", true, cutoff)
	}
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	q := base.Order("created_at DESC, id ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if offset > 0 {
		q = q.Offset(offset)
	}
	if err := q.Find(&users).Error; err != nil {
		return nil, 0, err
	}
	return users, total, nil
}

// ListSystemAdmins lists users where is_system_admin = true.
//
// Walks idx_users_is_system_admin (created in migration 000052), so the
// query stays cheap even on a large users table — only the small subset
// of system admins is scanned. Returns total count alongside the page so
// the management UI can render pagination without a second roundtrip.
//
// Ordered by created_at DESC for stable, newest-first listing; ties are
// further broken by id to keep paging deterministic across boundaries.
// limit <= 0 means "no limit" (matches ListUsers semantics); callers in
// production pass a sane page size.
func (r *userRepository) ListSystemAdmins(ctx context.Context, offset, limit int) ([]*types.User, int64, error) {
	var users []*types.User
	var total int64

	base := r.db.WithContext(ctx).Model(&types.User{}).Where("is_system_admin = ?", true)
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	query := base.Order("created_at DESC, id ASC")
	if limit > 0 {
		query = query.Limit(limit)
	}
	if offset > 0 {
		query = query.Offset(offset)
	}
	if err := query.Find(&users).Error; err != nil {
		return nil, 0, err
	}
	return users, total, nil
}

// RevokeSystemAdmin revokes system-admin privileges inside a transaction.
// It locks the SuperAdmin rows (id order, lockSystemAdmins) before the
// target and counts only active ones, so concurrent revokes and locks
// cannot leave the platform without an active administrator. The actor
// must still be an active SuperAdmin (ErrActorNotActiveSystemAdmin).
//
// Return contract:
//   - (user, nil): revoke actually happened; user.IsSystemAdmin == false
//   - (user, ErrUserNotSystemAdmin): target was already not an admin;
//     no row was written. Caller should treat as idempotent success but
//     MUST distinguish it from a real revoke for audit purposes — the
//     surfaced `user` is the unchanged DB row.
//   - (nil, ErrCannotRevokeSelf | ErrLastSystemAdmin | ErrUserNotFound | …):
//     hard rejection; no row written.
func (r *userRepository) RevokeSystemAdmin(ctx context.Context, userID, actorID string) (*types.User, error) {
	if userID == actorID {
		return nil, ErrCannotRevokeSelf
	}

	var revoked *types.User
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// SuperAdmin rows first, in id order (same order as SetUserActive),
		// then the target; the actor must still be an active SuperAdmin.
		admins, err := lockSystemAdmins(tx, actorID)
		if err != nil {
			return err
		}
		var user types.User
		if err := lockForUpdate(tx).
			Where("id = ?", userID).
			First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if !user.IsSystemAdmin {
			revoked = &user
			return ErrUserNotSystemAdmin
		}
		// Only admins who can still sign in count: revoking the last active
		// one would leave the platform without an administrator. A locked
		// admin may always be revoked.
		if user.IsActive && countActive(admins) <= 1 {
			return ErrLastSystemAdmin
		}

		user.IsSystemAdmin = false
		// Only SuperAdmins may carry can_access_all_tenants; drop it with
		// the role so the row stays valid for later writes.
		user.CanAccessAllTenants = false
		if err := tx.Model(&types.User{}).Where("id = ?", user.ID).
			UpdateColumns(map[string]any{"is_system_admin": false, "can_access_all_tenants": false}).Error; err != nil {
			return err
		}
		revoked = &user
		return nil
	})
	// Propagate ErrUserNotSystemAdmin up to the handler alongside the
	// (unchanged) user row. The handler treats it as idempotent success
	// but emits an audit row with changed=false so a probing pattern
	// ("revoke every random user id we know") still leaves a trail.
	if errors.Is(err, ErrUserNotSystemAdmin) {
		return revoked, err
	}
	if err != nil {
		return nil, err
	}
	return revoked, nil
}

// ListGuestUsers lists the active accounts that are Guests: not a SuperAdmin
// and without an active membership of a live, named tenant (the rule of
// types.CountsAsMembership). Synthetic principals have no users row. Only
// the columns the usage page shows are read (id, username, email,
// created_at); the rest of each row is left zero.
func (r *userRepository) ListGuestUsers(ctx context.Context) ([]*types.User, error) {
	var users []*types.User
	err := r.db.WithContext(ctx).
		Select("id", "username", "email", "created_at").
		Where("is_active = ? AND is_system_admin = ?", true, false).
		Where(`NOT EXISTS (SELECT 1 FROM tenant_members m JOIN tenants t ON t.id = m.tenant_id
			WHERE m.user_id = users.id AND m.deleted_at IS NULL AND m.status = ?
			AND t.deleted_at IS NULL AND TRIM(t.name) <> '')`, types.TenantMemberStatusActive).
		Order("created_at ASC").
		Find(&users).Error
	return users, err
}

// SearchUsers searches users by username or email
func (r *userRepository) SearchUsers(ctx context.Context, query string, limit int) ([]*types.User, error) {
	var users []*types.User
	searchPattern := "%" + query + "%"

	dbQuery := r.db.WithContext(ctx).
		Where("username ILIKE ? OR email ILIKE ?", searchPattern, searchPattern).
		Where("is_active = ?", true).
		Order("username ASC")

	if limit > 0 {
		dbQuery = dbQuery.Limit(limit)
	} else {
		dbQuery = dbQuery.Limit(20) // default limit
	}

	if err := dbQuery.Find(&users).Error; err != nil {
		return nil, err
	}
	return users, nil
}

// authTokenRepository implements auth token repository interface
type authTokenRepository struct {
	db *gorm.DB
}

// NewAuthTokenRepository creates a new auth token repository
func NewAuthTokenRepository(db *gorm.DB) interfaces.AuthTokenRepository {
	return &authTokenRepository{db: db}
}

// CreateToken creates an auth token
func (r *authTokenRepository) CreateToken(ctx context.Context, token *types.AuthToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

// GetTokenByValue gets a token by its value
func (r *authTokenRepository) GetTokenByValue(ctx context.Context, tokenValue string) (*types.AuthToken, error) {
	var token types.AuthToken
	if err := r.db.WithContext(ctx).Where("token = ?", tokenValue).First(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTokenNotFound
		}
		return nil, err
	}
	return &token, nil
}

// GetTokenByID gets a token by its primary key
func (r *authTokenRepository) GetTokenByID(ctx context.Context, id string) (*types.AuthToken, error) {
	var token types.AuthToken
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTokenNotFound
		}
		return nil, err
	}
	return &token, nil
}

// GetTokensByUserID gets all tokens for a user
func (r *authTokenRepository) GetTokensByUserID(ctx context.Context, userID string) ([]*types.AuthToken, error) {
	var tokens []*types.AuthToken
	if err := r.db.WithContext(ctx).Where("user_id = ?", userID).Find(&tokens).Error; err != nil {
		return nil, err
	}
	return tokens, nil
}

// UpdateToken updates a token
func (r *authTokenRepository) UpdateToken(ctx context.Context, token *types.AuthToken) error {
	return r.db.WithContext(ctx).Save(token).Error
}

// DeleteToken deletes a token
func (r *authTokenRepository) DeleteToken(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Where("id = ?", id).Delete(&types.AuthToken{}).Error
}

// DeleteExpiredTokens deletes all expired tokens
func (r *authTokenRepository) DeleteExpiredTokens(ctx context.Context) error {
	return r.db.WithContext(ctx).Where("expires_at < NOW()").Delete(&types.AuthToken{}).Error
}

// RevokeTokensByUserID revokes all tokens for a user
func (r *authTokenRepository) RevokeTokensByUserID(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Model(&types.AuthToken{}).Where("user_id = ?", userID).Update("is_revoked", true).Error
}

// ListLiveTokens returns the user's unrevoked, unexpired tokens, newest first.
func (r *authTokenRepository) ListLiveTokens(ctx context.Context, userID string, now time.Time) ([]*types.AuthToken, error) {
	var tokens []*types.AuthToken
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND is_revoked = ? AND expires_at > ?", userID, false, now).
		Order("created_at DESC").
		Find(&tokens).Error
	return tokens, err
}

// sessionMatch selects the rows of one session: its session_id, or the row
// itself for rows from before sessions were recorded.
const sessionMatch = "(session_id = ? OR (session_id = '' AND id = ?))"

// RevokeSession revokes the user's live tokens of one session.
func (r *authTokenRepository) RevokeSession(ctx context.Context, userID, sessionKey string) (int64, error) {
	if sessionKey == "" {
		return 0, nil
	}
	res := r.db.WithContext(ctx).Model(&types.AuthToken{}).
		Where("user_id = ? AND is_revoked = ? AND "+sessionMatch, userID, false, sessionKey, sessionKey).
		Updates(map[string]any{"is_revoked": true, "updated_at": time.Now()})
	return res.RowsAffected, res.Error
}

// RevokeOtherSessions revokes the user's live tokens of every other session.
func (r *authTokenRepository) RevokeOtherSessions(ctx context.Context, userID string, keepSessionKeys ...string) (int64, error) {
	q := r.db.WithContext(ctx).Model(&types.AuthToken{}).Where("user_id = ? AND is_revoked = ?", userID, false)
	for _, keep := range keepSessionKeys {
		if keep != "" {
			q = q.Where("NOT "+sessionMatch, keep, keep)
		}
	}
	res := q.Updates(map[string]any{"is_revoked": true, "updated_at": time.Now()})
	return res.RowsAffected, res.Error
}

// RotateRefreshToken claims oldID and stores its successors atomically.
func (r *authTokenRepository) RotateRefreshToken(ctx context.Context, oldID string, successors ...*types.AuthToken) (bool, error) {
	claimed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		res := tx.Model(&types.AuthToken{}).
			Where("id = ? AND is_revoked = ?", oldID, false).
			Updates(map[string]any{"is_revoked": true, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		for _, t := range successors {
			if err := tx.Create(t).Error; err != nil {
				return err
			}
		}
		claimed = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return claimed, nil
}

// RevokeLegacyTokens revokes the user's live tokens from before sessions.
func (r *authTokenRepository) RevokeLegacyTokens(ctx context.Context, userID string) (int64, error) {
	res := r.db.WithContext(ctx).Model(&types.AuthToken{}).
		Where("user_id = ? AND is_revoked = ? AND session_id = ''", userID, false).
		Updates(map[string]any{"is_revoked": true, "updated_at": time.Now()})
	return res.RowsAffected, res.Error
}

// TouchToken records a use of the token, at most once per staleness window.
func (r *authTokenRepository) TouchToken(ctx context.Context, id string, at, staleBefore time.Time) error {
	return r.db.WithContext(ctx).Model(&types.AuthToken{}).
		Where("id = ? AND (last_used_at IS NULL OR last_used_at < ?)", id, staleBefore).
		UpdateColumn("last_used_at", at).Error
}
