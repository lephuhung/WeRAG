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

func TestSetUserActiveRefusesSelfLock(t *testing.T) {
	db := openActingUserDB(t)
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

func TestSetUserActiveGuardsLastActiveSuperAdmin(t *testing.T) {
	db := openActingUserDB(t)
	seedAdmin(t, db, "a1", true)
	seedAdmin(t, db, "a2", false) // a locked admin does not count
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()

	// a regular user (u1 is not an admin, but a non-admin actor never reaches
	// the repo through the HTTP layer) cannot lock the only active admin
	_, _, err := repo.SetUserActive(ctx, "a1", "u1", false)
	require.ErrorIs(t, err, ErrLastActiveSystemAdmin)

	// once a2 is unlocked, a2 may lock a1
	_, changed, err := repo.SetUserActive(ctx, "a2", "a1", true)
	require.NoError(t, err)
	require.True(t, changed)
	u, changed, err := repo.SetUserActive(ctx, "a1", "a2", false)
	require.NoError(t, err)
	require.True(t, changed)
	require.False(t, u.IsActive)

	var row types.User
	require.NoError(t, db.Where("id = ?", "a1").First(&row).Error)
	require.False(t, row.IsActive)
}

func TestSetUserActiveLocksRegularUserAndIsIdempotent(t *testing.T) {
	db := openActingUserDB(t)
	seedAdmin(t, db, "a1", true)
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()

	_, changed, err := repo.SetUserActive(ctx, "u1", "a1", false)
	require.NoError(t, err)
	require.True(t, changed)
	_, changed, err = repo.SetUserActive(ctx, "u1", "a1", false)
	require.NoError(t, err)
	require.False(t, changed)

	_, _, err = repo.SetUserActive(ctx, "missing", "a1", false)
	require.ErrorIs(t, err, ErrUserNotFound)
}

func TestMarkEmailVerifiedKeepsFirstTimestamp(t *testing.T) {
	db := openActingUserDB(t)
	seedUser(t, db, "u1", 0, actingBase, true)
	repo := &userRepository{db: db}
	ctx := context.Background()
	first := time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC)

	u, changed, err := repo.MarkEmailVerified(ctx, "u1", first)
	require.NoError(t, err)
	require.True(t, changed)
	require.NotNil(t, u.EmailVerifiedAt)

	u, changed, err = repo.MarkEmailVerified(ctx, "u1", first.Add(time.Hour))
	require.NoError(t, err)
	require.False(t, changed)
	require.True(t, u.EmailVerifiedAt.Equal(first))

	_, _, err = repo.MarkEmailVerified(ctx, "missing", first)
	require.ErrorIs(t, err, ErrUserNotFound)
}

func TestListUsersStatusFilter(t *testing.T) {
	db := openActingUserDB(t)
	seedUser(t, db, "verified", 0, actingBase, true)
	seedUser(t, db, "unverified", 0, actingBase.Add(time.Minute), true)
	seedUser(t, db, "locked", 0, actingBase.Add(2*time.Minute), false)
	at := actingBase
	require.NoError(t, db.Model(&types.User{}).Where("id IN ?", []string{"verified", "locked"}).
		Update("email_verified_at", at).Error)
	repo := &userRepository{db: db}

	ids := func(status types.UserStatusFilter) []string {
		users, total, err := repo.ListUsers(context.Background(), 0, 50, "", status)
		require.NoError(t, err)
		out := make([]string, 0, len(users))
		for _, u := range users {
			out = append(out, u.ID)
		}
		require.EqualValues(t, len(out), total)
		return out
	}
	require.ElementsMatch(t, []string{"verified", "unverified", "locked"}, ids(types.UserStatusAll))
	require.Equal(t, []string{"verified"}, ids(types.UserStatusActive))
	require.Equal(t, []string{"unverified"}, ids(types.UserStatusUnverified))
	require.Equal(t, []string{"locked"}, ids(types.UserStatusDisabled))
}
