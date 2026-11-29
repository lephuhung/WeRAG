package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
)

// An unconfirmed account that is in use (an invite account: signed in, a
// member of an organization) changes its address: the confirmed link proves
// the new mailbox, so the account ends up confirmed — UpdateUser alone no
// longer writes email_verified_at.
func TestEmailChangeConfirmsAnUnverifiedAccount(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", false)

	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.NoError(t, err)
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[0], "OldPassw0rd")
	require.NoError(t, err)
	after := f.reload(t, "u1")
	require.Equal(t, "new@example.com", after.Email)
	require.NotNil(t, after.EmailVerifiedAt)
}

// An unconfirmed account older than the activation link is only someone
// else's to take when it was never used: an invite account (membership,
// session) keeps its address against a sign-up and against an email change.
func TestLiveUnconfirmedAccountKeepsItsAddress(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	inv := f.addUser(t, "inv", "invited@example.com", false)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", inv.ID).Update("created_at", f.now.Add(-48*time.Hour)).Error)
	require.NoError(t, f.db.Create(&types.TenantMember{UserID: inv.ID, TenantID: 42, Role: types.TenantRoleMember}).Error)
	other := f.addUser(t, "other", "other@example.com", true)

	_, err := f.svc.RequestEmailChange(ctx, other.ID, "invited@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailChangeTaken)

	users := &userService{userRepo: repository.NewUserRepository(f.db), systemSettingSvc: &mailSettings{values: map[string]any{}}}
	_, err = users.Register(ctx, &types.RegisterRequest{Username: "intruder", Email: "invited@example.com", Password: "Passw0rd!", AcceptTerms: true})
	require.ErrorIs(t, err, ErrUserEmailExists)
	require.Equal(t, "inv", f.reload(t, "inv").Username)

	// a signed-in account without a membership is live too
	require.NoError(t, f.db.Where("user_id = ?", inv.ID).Delete(&types.TenantMember{}).Error)
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk", UserID: inv.ID, Token: "t", TokenType: "refresh_token", ExpiresAt: f.now.Add(time.Hour)}).Error)
	_, err = users.Register(ctx, &types.RegisterRequest{Username: "intruder", Email: "invited@example.com", Password: "Passw0rd!", AcceptTerms: true})
	require.ErrorIs(t, err, ErrUserEmailExists)

	// never used: released
	require.NoError(t, f.db.Where("user_id = ?", inv.ID).Delete(&types.AuthToken{}).Error)
	got, err := users.Register(ctx, &types.RegisterRequest{Username: "owner", Email: "invited@example.com", Password: "Passw0rd!", AcceptTerms: true})
	require.NoError(t, err)
	require.Equal(t, inv.ID, got.ID)
}

// Locking an account (e.g. after a takeover) withdraws its pending mailed
// links but keeps the owner's revert link, so the "revert pending" guard
// still holds after an unlock.
func TestLockKeepsRevertLink(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	admin := f.addUser(t, "admin", "admin@example.com", true)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", admin.ID).Update("is_system_admin", true).Error)
	u := f.addUser(t, "u1", "new@example.com", true)
	for i, purpose := range []string{types.EmailTokenRevertEmail, types.EmailTokenChangeEmail} {
		require.NoError(t, f.db.Create(&types.UserEmailToken{
			ID: purpose, UserID: u.ID, Purpose: purpose, TokenHash: string(rune('a' + i)), ExpiresAt: f.now.Add(time.Hour),
		}).Error)
	}
	_, _, err := repository.NewUserRepository(f.db).SetUserActive(ctx, u.ID, admin.ID, false)
	require.NoError(t, err)
	var left []types.UserEmailToken
	require.NoError(t, f.db.Where("user_id = ?", u.ID).Find(&left).Error)
	require.Len(t, left, 1)
	require.Equal(t, types.EmailTokenRevertEmail, left[0].Purpose)
}

// A released address takes the account's memberships, sessions and pending
// links with it, and the row ends locked as well as soft-deleted.
func TestReleaseUserCleansUp(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "sq", "squat@example.com", false)
	require.NoError(t, f.db.Create(&types.TenantMember{UserID: u.ID, TenantID: 7, Role: types.TenantRoleMember}).Error)
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk", UserID: u.ID, Token: "t", TokenType: "refresh_token", ExpiresAt: f.now.Add(time.Hour)}).Error)
	require.NoError(t, repository.NewUserRepository(f.db).ReleaseUser(ctx, u.ID))

	var row types.User
	require.NoError(t, f.db.Unscoped().Where("id = ?", u.ID).Take(&row).Error)
	require.False(t, row.IsActive)
	require.True(t, row.DeletedAt.Valid)
	require.Equal(t, "deleted-sq@deleted.invalid", row.Email)
	var n int64
	require.NoError(t, f.db.Model(&types.TenantMember{}).Where("user_id = ?", u.ID).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("user_id = ?", u.ID).Count(&n).Error)
	require.Zero(t, n)
}
