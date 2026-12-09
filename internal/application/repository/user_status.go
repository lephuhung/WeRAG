package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrCannotDisableSelf rejects a SuperAdmin locking their own account.
	ErrCannotDisableSelf = errors.New("cannot lock your own account")
	// ErrLastActiveSystemAdmin rejects locking the only SuperAdmin who can
	// still sign in: the platform would be left without an administrator.
	ErrLastActiveSystemAdmin = errors.New("cannot lock the last active system administrator")
	// ErrActorNotActiveSystemAdmin rejects a change whose actor was locked
	// or lost the SuperAdmin role after the request was authenticated.
	ErrActorNotActiveSystemAdmin = errors.New("the acting account is no longer an active system administrator")
)

// lockForUpdate adds FOR UPDATE on dialects that have it (SQLite tests
// serialise writers anyway).
func lockForUpdate(tx *gorm.DB) *gorm.DB {
	switch tx.Dialector.Name() {
	case "postgres", "mysql":
		return tx.Clauses(clause.Locking{Strength: "UPDATE"})
	default:
		return tx
	}
}

// lockSystemAdmins locks every SuperAdmin row (locked ones included) in id
// order and checks that actorID is one of them and active. Every
// transaction that guards the "at least one active SuperAdmin" rule takes
// these locks first, in the same order, so two admins acting on each other
// at once queue up instead of deadlocking.
func lockSystemAdmins(tx *gorm.DB, actorID string) ([]types.User, error) {
	var admins []types.User
	if err := lockForUpdate(tx).Select("id", "is_active").
		Where("is_system_admin = ?", true).
		Order("id ASC").
		Find(&admins).Error; err != nil {
		return nil, err
	}
	for _, a := range admins {
		if a.ID == actorID && a.IsActive {
			return admins, nil
		}
	}
	return nil, ErrActorNotActiveSystemAdmin
}

func countActive(admins []types.User) int {
	n := 0
	for _, a := range admins {
		if a.IsActive {
			n++
		}
	}
	return n
}

// SetUserActive locks (active=false) or unlocks an account inside a
// transaction: the SuperAdmin rows are locked first (lockSystemAdmins, which
// also re-checks that the actor is still an active SuperAdmin), then the
// target row, so concurrent locks cannot both see "two active admins" and
// leave none. Locking also deletes the account's unused mailed links
// (activation, password reset).
//
// Returns the row after the write and whether it changed; an account that
// already has the requested state is returned unchanged (changed=false).
// Errors: ErrCannotDisableSelf, ErrLastActiveSystemAdmin,
// ErrActorNotActiveSystemAdmin, ErrUserNotFound.
func (r *userRepository) SetUserActive(ctx context.Context, userID, actorID string, active bool) (*types.User, bool, error) {
	if !active && userID == actorID {
		return nil, false, ErrCannotDisableSelf
	}
	var out *types.User
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		admins, err := lockSystemAdmins(tx, actorID)
		if err != nil {
			return err
		}
		var user types.User
		if err := lockForUpdate(tx).Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if !active {
			// pending links die with the lock, also on a repeated lock
			// The owner's 72 h revert link survives (lookups refuse links
			// while the account is locked): a lock as incident response
			// must not lift the guard against a takeover's email change.
			if err := tx.Where("user_id = ? AND used_at IS NULL AND purpose <> ?", userID, types.EmailTokenRevertEmail).
				Delete(&types.UserEmailToken{}).Error; err != nil {
				return err
			}
		}
		if user.IsActive == active {
			out = &user
			return nil
		}
		if !active && user.IsSystemAdmin && countActive(admins) <= 1 {
			return ErrLastActiveSystemAdmin
		}
		now := time.Now()
		if err := tx.Model(&types.User{}).Where("id = ?", userID).
			UpdateColumns(map[string]any{"is_active": active, "updated_at": now}).Error; err != nil {
			return err
		}
		user.IsActive = active
		user.UpdatedAt = now
		out = &user
		changed = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, changed, nil
}

// MarkEmailVerified stamps email_verified_at on an account whose address is
// not confirmed yet. An already confirmed account is returned unchanged
// (changed=false); the conditional UPDATE keeps the first timestamp when
// two calls race.
func (r *userRepository) MarkEmailVerified(ctx context.Context, userID string, at time.Time) (*types.User, bool, error) {
	res := r.db.WithContext(ctx).Model(&types.User{}).
		Where("id = ? AND email_verified_at IS NULL", userID).
		UpdateColumns(map[string]any{"email_verified_at": at, "updated_at": at})
	if res.Error != nil {
		return nil, false, res.Error
	}
	user, err := r.GetUserByID(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	return user, res.RowsAffected > 0, nil
}

// ErrUserLocked rejects promoting a locked account.
var ErrUserLocked = errors.New("the account is locked")

// PromoteSystemAdmin grants the SuperAdmin role with a targeted write, in
// the same lock order as SetUserActive / RevokeSystemAdmin (SuperAdmin rows
// first, then the target) and with the same actor re-check. changed=false
// when the target already is a SuperAdmin. A locked target is refused
// (ErrUserLocked).
func (r *userRepository) PromoteSystemAdmin(ctx context.Context, userID, actorID string) (*types.User, bool, error) {
	var out *types.User
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockSystemAdmins(tx, actorID); err != nil {
			return err
		}
		var user types.User
		if err := lockForUpdate(tx).Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		out = &user
		if user.IsSystemAdmin {
			return nil
		}
		if !user.IsActive {
			return ErrUserLocked
		}
		now := time.Now()
		if err := tx.Model(&types.User{}).Where("id = ?", userID).
			UpdateColumns(map[string]any{"is_system_admin": true, "updated_at": now}).Error; err != nil {
			return err
		}
		user.IsSystemAdmin = true
		user.UpdatedAt = now
		changed = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, changed, nil
}

// TakeOverUnverifiedUser hands a stale, never-confirmed sign-up row to a new
// self-serve sign-up of the same address: name, address, password and
// creation time are replaced in one conditional UPDATE that only matches
// while the row is still unconfirmed, not locked, not deleted and has the
// created_at the caller read. false = the row changed meanwhile (confirmed,
// locked, taken over by someone else) and nothing was written.
func (r *userRepository) TakeOverUnverifiedUser(ctx context.Context, user *types.User, readCreatedAt time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&types.User{}).
		Where("id = ? AND email_verified_at IS NULL AND is_active = ? AND created_at = ? AND deleted_at IS NULL",
			user.ID, true, readCreatedAt).
		Scopes(abandonedSignupScope).
		UpdateColumns(map[string]any{
			"username":      user.Username,
			"email":         user.Email,
			"password_hash": user.PasswordHash,
			"created_at":    user.CreatedAt,
			"updated_at":    user.UpdatedAt,
			// The new sign-up's own consent and (invite) verification.
			"email_verified_at": user.EmailVerifiedAt,
			"terms_accepted_at": user.TermsAcceptedAt,
			"terms_version":     user.TermsVersion,
			// a new owner has not signed in yet
			"last_login_at": nil,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// GrantFirstSystemAdmin makes userID a SuperAdmin only while the platform
// has none (startup bootstrap, no actor): one conditional UPDATE, so two
// instances starting together cannot both promote. Locked accounts are not
// promoted. false = nothing written (an admin exists, or the user is
// missing or locked).
func (r *userRepository) GrantFirstSystemAdmin(ctx context.Context, userID string) (bool, error) {
	res := r.db.WithContext(ctx).Model(&types.User{}).
		Where("id = ? AND is_active = ? AND is_system_admin = ?", userID, true, false).
		Where("NOT EXISTS (SELECT 1 FROM users a WHERE a.is_system_admin = ? AND a.deleted_at IS NULL)", true).
		UpdateColumns(map[string]any{"is_system_admin": true, "updated_at": time.Now()})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// abandonedSignupScope narrows a users query to sign-ups that were never
// used: no home organization, no membership and no sign-in session. Only
// those may lose their address to someone else (a stale self-serve sign-up
// cannot sign in before confirming, so it has none of these). An invite
// account or one a SuperAdmin added to an organization is a live account
// even while its address is unconfirmed.
func abandonedSignupScope(db *gorm.DB) *gorm.DB {
	return db.Where("users.tenant_id IS NULL").
		Where("NOT EXISTS (SELECT 1 FROM tenant_members tm WHERE tm.user_id = users.id AND tm.deleted_at IS NULL)").
		Where("NOT EXISTS (SELECT 1 FROM auth_tokens atk WHERE atk.user_id = users.id)")
}

// IsAbandonedSignup reports whether userID is an unconfirmed sign-up that
// was never used (see abandonedSignupScope). Age is the caller's rule.
func (r *userRepository) IsAbandonedSignup(ctx context.Context, userID string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&types.User{}).
		Where("users.id = ? AND users.email_verified_at IS NULL", userID).
		Scopes(abandonedSignupScope).Count(&n).Error
	return n == 1, err
}

// ReleaseUser frees the address of an unconfirmed account that loses it to
// someone else: in one transaction the row is anonymized and locked, its
// memberships, sessions and pending links go, and it is soft-deleted.
func (r *userRepository) ReleaseUser(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		if err := tx.Model(&types.User{}).Where("id = ?", userID).UpdateColumns(map[string]any{
			"username":   "deleted-" + userID,
			"email":      "deleted-" + userID + "@deleted.invalid",
			"is_active":  false,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&types.TenantMember{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&types.AuthToken{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ? AND used_at IS NULL", userID).Delete(&types.UserEmailToken{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", userID).Delete(&types.User{}).Error
	})
}
