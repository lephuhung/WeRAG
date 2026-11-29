package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedAdmin(t *testing.T, db *gorm.DB, id string, active bool) {
	t.Helper()
	seedUser(t, db, id, 0, actingBase, active)
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", id).Update("is_system_admin", true).Error)
}

func openUserStatusDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openActingUserDB(t)
	require.NoError(t, db.AutoMigrate(&types.UserEmailToken{}))
	return db
}

func isActive(t *testing.T, db *gorm.DB, id string) bool {
	t.Helper()
	var row types.User
	require.NoError(t, db.Where("id = ?", id).First(&row).Error)
	return row.IsActive
}

func TestSetUserActiveRefusesSelfLock(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedAdmin(t, db, "a2", true)
	repo := &userRepository{db: db}

	_, _, err := repo.SetUserActive(context.Background(), "a1", "a1", false)
	require.ErrorIs(t, err, ErrCannotDisableSelf)

	// unlocking yourself is not refused (it is a no-op for an active caller)
	u, changed, err := repo.SetUserActive(context.Background(), "a1", "a1", true)
	require.NoError(t, err)
	require.False(t, changed)
	require.True(t, u.IsActive)
}

// With the actor re-checked inside the transaction, "never lock the last
// active SuperAdmin" holds by construction: the actor is an active admin
// and cannot lock itself. The explicit count stays as a second guard.
func TestSetUserActiveKeepsAnActiveSuperAdmin(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedAdmin(t, db, "a2", true)
	seedAdmin(t, db, "a3", false) // a locked admin does not count
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()

	_, changed, err := repo.SetUserActive(ctx, "a2", "a1", false)
	require.NoError(t, err)
	require.True(t, changed)
	require.False(t, isActive(t, db, "a2"))

	// a1 is now the last active admin: the locked a2 (whose token was
	// valid a moment ago), the locked a3 and a non-admin cannot act
	for _, actor := range []string{"a2", "a3", "u1"} {
		_, _, err = repo.SetUserActive(ctx, "a1", actor, false)
		require.ErrorIs(t, err, ErrActorNotActiveSystemAdmin, actor)
	}
	_, _, err = repo.SetUserActive(ctx, "a1", "a1", false)
	require.ErrorIs(t, err, ErrCannotDisableSelf)
	require.True(t, isActive(t, db, "a1"))
}

func TestSetUserActiveLocksRegularUserAndIsIdempotent(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()
	now := time.Now()
	used := now
	require.NoError(t, db.Create(&types.UserEmailToken{ID: "t1", UserID: "u1", Purpose: types.EmailTokenReset, TokenHash: "h1", ExpiresAt: now.Add(time.Hour), CreatedAt: now}).Error)
	require.NoError(t, db.Create(&types.UserEmailToken{ID: "t2", UserID: "u1", Purpose: types.EmailTokenVerify, TokenHash: "h2", ExpiresAt: now.Add(time.Hour), UsedAt: &used, CreatedAt: now}).Error)

	_, changed, err := repo.SetUserActive(ctx, "u1", "a1", false)
	require.NoError(t, err)
	require.True(t, changed)
	_, changed, err = repo.SetUserActive(ctx, "u1", "a1", false)
	require.NoError(t, err)
	require.False(t, changed)

	// the pending link is gone, the spent one stays as history
	var ids []string
	require.NoError(t, db.Model(&types.UserEmailToken{}).Where("user_id = ?", "u1").Pluck("id", &ids).Error)
	require.Equal(t, []string{"t2"}, ids)

	_, _, err = repo.SetUserActive(ctx, "missing", "a1", false)
	require.ErrorIs(t, err, ErrUserNotFound)
}

// A request that loaded the row before a lock / confirmation and saves it
// afterwards must not undo either.
func TestUpdateUserNeverWritesActiveOrVerified(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()

	stale, err := repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	_, _, err = repo.SetUserActive(ctx, "u1", "a1", false)
	require.NoError(t, err)
	_, _, err = repo.MarkEmailVerified(ctx, "u1", actingBase)
	require.NoError(t, err)

	stale.Avatar = "new.png" // e.g. a profile edit in flight
	require.NoError(t, repo.UpdateUser(ctx, stale))

	got, err := repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	require.False(t, got.IsActive, "lock undone by a stale save")
	require.NotNil(t, got.EmailVerifiedAt, "confirmation undone by a stale save")
	require.Equal(t, "new.png", got.Avatar)

	// the tenantless branch of UpdateUser too
	stale.TenantID = 0
	stale.IsActive = true
	stale.EmailVerifiedAt = nil
	require.NoError(t, repo.UpdateUser(ctx, stale))
	got, err = repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	require.False(t, got.IsActive)
	require.NotNil(t, got.EmailVerifiedAt)

	// and a home-tenant user (the non-transaction branch)
	stale.TenantID = 7
	require.NoError(t, repo.UpdateUser(ctx, stale))
	got, err = repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	require.False(t, got.IsActive)
	require.NotNil(t, got.EmailVerifiedAt)
}

func TestRevokeSystemAdminCountsOnlyActiveAdmins(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedAdmin(t, db, "a2", true)
	seedAdmin(t, db, "a3", false)
	repo := &userRepository{db: db}
	ctx := context.Background()

	// a locked admin may always be revoked
	u, err := repo.RevokeSystemAdmin(ctx, "a3", "a1")
	require.NoError(t, err)
	require.False(t, u.IsSystemAdmin)

	// lock a2 → a1 is the last active admin; a2 (locked) cannot act
	_, _, err = repo.SetUserActive(ctx, "a2", "a1", false)
	require.NoError(t, err)
	_, err = repo.RevokeSystemAdmin(ctx, "a1", "a2")
	require.ErrorIs(t, err, ErrActorNotActiveSystemAdmin)

	// unlock a2, then a2 revokes a1 → fine (a2 stays); a1 is no longer an
	// admin and cannot revoke a2
	_, _, err = repo.SetUserActive(ctx, "a2", "a1", true)
	require.NoError(t, err)
	_, err = repo.RevokeSystemAdmin(ctx, "a1", "a2")
	require.NoError(t, err)
	_, err = repo.RevokeSystemAdmin(ctx, "a2", "a1")
	require.ErrorIs(t, err, ErrActorNotActiveSystemAdmin)
}

// A stale save by the target (profile, preferences) must not undo a
// revoke or a promote.
func TestUpdateUserNeverWritesSystemAdminRole(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedAdmin(t, db, "a2", true)
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()

	staleAdmin, err := repo.GetUserByID(ctx, "a2")
	require.NoError(t, err)
	_, err = repo.RevokeSystemAdmin(ctx, "a2", "a1")
	require.NoError(t, err)
	staleAdmin.Avatar = "a.png"
	staleAdmin.CanAccessAllTenants = true
	require.NoError(t, repo.UpdateUser(ctx, staleAdmin))
	got, err := repo.GetUserByID(ctx, "a2")
	require.NoError(t, err)
	require.False(t, got.IsSystemAdmin, "revoke undone by a stale save")
	require.False(t, got.CanAccessAllTenants)
	require.Equal(t, "a.png", got.Avatar)

	staleUser, err := repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	_, changed, err := repo.PromoteSystemAdmin(ctx, "u1", "a1")
	require.NoError(t, err)
	require.True(t, changed)
	require.NoError(t, repo.UpdateUser(ctx, staleUser))
	got, err = repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	require.True(t, got.IsSystemAdmin, "promote undone by a stale save")
}

func TestPromoteSystemAdminGuards(t *testing.T) {
	db := openUserStatusDB(t)
	seedAdmin(t, db, "a1", true)
	seedAdmin(t, db, "a2", false)
	seedUser(t, db, "u1", 0, actingBase, true)
	seedUser(t, db, "locked", 0, actingBase, false)
	repo := &userRepository{db: db}
	ctx := context.Background()

	_, _, err := repo.PromoteSystemAdmin(ctx, "u1", "a2")
	require.ErrorIs(t, err, ErrActorNotActiveSystemAdmin, "a locked admin cannot promote")
	_, _, err = repo.PromoteSystemAdmin(ctx, "locked", "a1")
	require.ErrorIs(t, err, ErrUserLocked)
	_, _, err = repo.PromoteSystemAdmin(ctx, "missing", "a1")
	require.ErrorIs(t, err, ErrUserNotFound)
	_, changed, err := repo.PromoteSystemAdmin(ctx, "a1", "a1")
	require.NoError(t, err)
	require.False(t, changed, "already admin: no-op")
}

func TestGrantFirstSystemAdminOnlyWithoutAdmins(t *testing.T) {
	db := openUserStatusDB(t)
	seedUser(t, db, "u1", 0, actingBase, true)
	seedUser(t, db, "u2", 0, actingBase, true)
	seedUser(t, db, "locked", 0, actingBase, false)
	repo := &userRepository{db: db}
	ctx := context.Background()

	ok, err := repo.GrantFirstSystemAdmin(ctx, "locked")
	require.NoError(t, err)
	require.False(t, ok, "a locked account is not bootstrapped")
	ok, err = repo.GrantFirstSystemAdmin(ctx, "u1")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = repo.GrantFirstSystemAdmin(ctx, "u2")
	require.NoError(t, err)
	require.False(t, ok, "a SuperAdmin exists now")
	got, err := repo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	require.True(t, got.IsSystemAdmin)
}
