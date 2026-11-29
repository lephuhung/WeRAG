package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestEmailChangeFlow(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", true)
	f.addUser(t, "u2", "taken@example.com", true)
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk1", UserID: u.ID, Token: "t1", TokenType: "access_token", ExpiresAt: f.now.Add(time.Hour)}).Error)

	// checks before any mail
	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "wrong", "")
	require.ErrorIs(t, err, ErrEmailChangeBadPassword)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "OLD@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailChangeSame)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "Taken@Example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailChangeTaken, "taken case-insensitively")
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "not an address", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailChangeInvalidAddress)
	require.Empty(t, f.sender.sent)

	addr, err := f.svc.RequestEmailChange(ctx, u.ID, " New@Example.com ", "OldPassw0rd", "")
	require.NoError(t, err)
	require.Equal(t, "new@example.com", addr)
	require.Equal(t, []string{"new@example.com"}, f.sender.recipients(), "the link goes to the NEW address")
	require.Contains(t, f.sender.sent[0].Text, "https://ai.example.vn/confirm-email?token=")
	require.Equal(t, "old@example.com", f.reload(t, "u1").Email, "nothing changes before the link is opened")

	// cooldown, checked before the taken-address answer (no probing)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailResendTooSoon)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "taken@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailResendTooSoon, "the cooldown answers first")

	tok := f.tokens(t)[0]
	// a token of another purpose does not work here, nor this one there
	_, err = f.svc.VerifyEmail(ctx, tok)
	require.ErrorIs(t, err, ErrEmailTokenInvalid)

	// the link alone is not enough: a wrong password changes nothing and
	// leaves the link usable
	_, err = f.svc.ConfirmEmailChange(ctx, tok, "wrong")
	require.ErrorIs(t, err, ErrEmailChangeBadPassword)
	require.Equal(t, "old@example.com", f.reload(t, "u1").Email)

	got, err := f.svc.ConfirmEmailChange(ctx, tok, "OldPassw0rd")
	require.NoError(t, err)
	require.Equal(t, "old@example.com", got.OldEmail)
	after := f.reload(t, "u1")
	require.Equal(t, "new@example.com", after.Email)
	require.NotNil(t, after.EmailVerifiedAt)
	var live int64
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("user_id = ? AND is_revoked = ?", u.ID, false).Count(&live).Error)
	require.Zero(t, live, "sessions are revoked")

	// single use
	_, err = f.svc.ConfirmEmailChange(ctx, tok, "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailTokenInvalid)

	// the old address is told, with a revert link valid 72 h
	require.Equal(t, "old@example.com", f.sender.sent[len(f.sender.sent)-1].To[0])
	require.Contains(t, f.sender.sent[len(f.sender.sent)-1].Text, "https://ai.example.vn/revert-email?token=")
	revert := f.tokens(t)[len(f.sender.sent)-1]
	var row types.UserEmailToken
	require.NoError(t, f.db.Where("purpose = ?", types.EmailTokenRevertEmail).Take(&row).Error)
	require.Equal(t, f.now.Add(types.EmailRevertTokenTTL), row.ExpiresAt.UTC())

	// while the revert link works, no second change can void it
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "third@example.com", "OldPassw0rd", "")
	var pending *EmailChangeRevertPendingError
	require.ErrorAs(t, err, &pending)
	require.Equal(t, row.ExpiresAt.UTC(), pending.Until.UTC())
	require.Contains(t, err.Error(), "can still be reverted until")

	// someone signs up with the old address meanwhile (unconfirmed, fresh):
	// the revert takes the address back anyway
	f.addUser(t, "squatter", "OLD@example.com", false)

	back, err := f.svc.RevertEmailChange(ctx, revert)
	require.NoError(t, err)
	require.Equal(t, "old@example.com", back.User.Email)
	restored := f.reload(t, "u1")
	require.Equal(t, "old@example.com", restored.Email)
	require.Error(t, bcrypt.CompareHashAndPassword([]byte(restored.PasswordHash), []byte("OldPassw0rd")),
		"the password is replaced: the owner resets it through the restored mailbox")
	var squatter types.User
	require.NoError(t, f.db.Unscoped().Where("id = ?", "squatter").Take(&squatter).Error)
	require.True(t, squatter.DeletedAt.Valid)
	_, err = f.svc.RevertEmailChange(ctx, revert)
	require.ErrorIs(t, err, ErrEmailTokenInvalid, "single use")
}

func TestEmailChangeExpiryAndTakenMeanwhile(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", true)

	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.NoError(t, err)
	f.now = f.now.Add(types.EmailChangeTokenTTL + time.Second)
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[0], "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailTokenExpired)

	// a second link; the address is registered and confirmed by someone
	// else before it is opened
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.NoError(t, err)
	f.addUser(t, "u2", "NEW@example.com", true)
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[1], "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailChangeTaken)
	require.Equal(t, "old@example.com", f.reload(t, "u1").Email)
}

// A sign-up that never confirmed its address within 24 h does not hold it.
func TestEmailChangeTakesOverStaleSignup(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", true)
	f.addUser(t, "ghost", "typo@example.com", false) // created at f.now, never confirmed

	f.now = f.now.Add(types.EmailVerifyTokenTTL + time.Hour)
	_, err := f.svc.RequestEmailChange(ctx, u.ID, "typo@example.com", "OldPassw0rd", "")
	require.NoError(t, err)
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[0], "OldPassw0rd")
	require.NoError(t, err)
	require.Equal(t, "typo@example.com", f.reload(t, "u1").Email)
	var ghost types.User
	require.NoError(t, f.db.Unscoped().Where("id = ?", "ghost").Take(&ghost).Error)
	require.True(t, ghost.DeletedAt.Valid, "the stale sign-up released the address")
}

func TestEmailChangeRequiresTwoFactor(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", true)
	require.NoError(t, f.db.Model(u).Updates(map[string]any{"two_factor_enabled": true, "totp_secret": "JBSWY3DPEHPK3PXP"}).Error)
	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailChangeTwoFactor)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "000000")
	require.ErrorIs(t, err, ErrEmailChangeTwoFactor)
	require.Empty(t, f.sender.sent)
}

func TestAccountDeletionLinkForAccountWithoutPassword(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	withPw := f.addUser(t, "u1", "pw@example.com", true)
	require.ErrorIs(t, f.svc.RequestAccountDeletionLink(ctx, withPw.ID), ErrAccountHasPassword)

	oidc := f.addUser(t, "u2", "sso@example.com", true)
	on := true
	oidc.Preferences.OidcOnlyLogin = &on
	require.NoError(t, f.db.Save(oidc).Error)
	require.NoError(t, f.svc.RequestAccountDeletionLink(ctx, oidc.ID))
	require.Equal(t, []string{"sso@example.com"}, f.sender.recipients())
	require.Contains(t, f.sender.sent[0].Text, "https://ai.example.vn/confirm-delete?token=")
	tok := f.tokens(t)[0]

	got, err := f.svc.AccountDeletionTokenUser(ctx, tok)
	require.NoError(t, err)
	require.Equal(t, "u2", got.ID)
	_, err = f.svc.AccountDeletionTokenUser(ctx, tok)
	require.NoError(t, err, "looking up does not spend the link (a refused deletion keeps it)")
	f.now = f.now.Add(types.EmailDeleteTokenTTL + time.Second)
	_, err = f.svc.AccountDeletionTokenUser(ctx, tok)
	require.ErrorIs(t, err, ErrEmailTokenExpired)

	// no email change for an account without a password
	_, err = f.svc.RequestEmailChange(ctx, oidc.ID, "new@example.com", "", "")
	require.ErrorIs(t, err, ErrEmailChangeNoPassword)
}

func TestEmailChangeNeedsMail(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, &mailSettings{values: map[string]any{}})
	u := f.addUser(t, "u1", "old@example.com", true)
	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailNotConfigured)
}

func TestEmailChangeNeedsBaseURL(t *testing.T) {
	ctx := context.Background()
	f2 := newAccountEmailFixture(t, smtpOn())
	f2.svc.notifier.baseURL = func() string { return "" }
	u2 := f2.addUser(t, "u1", "old@example.com", true)
	_, err := f2.svc.RequestEmailChange(ctx, u2.ID, "new@example.com", "OldPassw0rd", "")
	require.ErrorIs(t, err, ErrEmailNoBaseURL)
	require.Equal(t, "old@example.com", f2.reload(t, "u1").Email)
}
