package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestEmailChangeFlow(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", true)
	f.addUser(t, "u2", "taken@example.com", true)
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk1", UserID: u.ID, Token: "t1", TokenType: "access_token", ExpiresAt: f.now.Add(time.Hour)}).Error)

	// checks before any mail
	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "wrong")
	require.ErrorIs(t, err, ErrEmailChangeBadPassword)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "OLD@example.com", "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailChangeSame)
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "Taken@Example.com", "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailChangeTaken, "taken case-insensitively")
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "not an address", "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailChangeInvalidAddress)
	require.Empty(t, f.sender.sent)

	addr, err := f.svc.RequestEmailChange(ctx, u.ID, " New@Example.com ", "OldPassw0rd")
	require.NoError(t, err)
	require.Equal(t, "new@example.com", addr)
	require.Equal(t, []string{"new@example.com"}, f.sender.recipients(), "the link goes to the NEW address")
	require.Contains(t, f.sender.sent[0].Text, "https://ai.example.vn/confirm-email?token=")
	require.Equal(t, "old@example.com", f.reload(t, "u1").Email, "nothing changes before the link is opened")

	// cooldown
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailResendTooSoon)

	tok := f.tokens(t)[0]
	// a token of another purpose does not work here, nor this one there
	_, err = f.svc.VerifyEmail(ctx, tok)
	require.ErrorIs(t, err, ErrEmailTokenInvalid)

	got, err := f.svc.ConfirmEmailChange(ctx, tok)
	require.NoError(t, err)
	require.Equal(t, "old@example.com", got.OldEmail)
	after := f.reload(t, "u1")
	require.Equal(t, "new@example.com", after.Email)
	require.NotNil(t, after.EmailVerifiedAt)
	var live int64
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("user_id = ? AND is_revoked = ?", u.ID, false).Count(&live).Error)
	require.Zero(t, live, "sessions are revoked")
	require.Contains(t, f.sender.recipients(), "old@example.com", "the old address is told")

	// single use
	_, err = f.svc.ConfirmEmailChange(ctx, tok)
	require.ErrorIs(t, err, ErrEmailTokenInvalid)
}

func TestEmailChangeExpiryAndTakenMeanwhile(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "old@example.com", true)

	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd")
	require.NoError(t, err)
	f.now = f.now.Add(types.EmailChangeTokenTTL + time.Second)
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[0])
	require.ErrorIs(t, err, ErrEmailTokenExpired)

	// a second link; the address is registered by someone else before it is opened
	_, err = f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd")
	require.NoError(t, err)
	f.addUser(t, "u2", "NEW@example.com", true)
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[1])
	require.ErrorIs(t, err, ErrEmailChangeTaken)
	require.Equal(t, "old@example.com", f.reload(t, "u1").Email)
}

func TestEmailChangeNeedsMail(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, &mailSettings{values: map[string]any{}})
	u := f.addUser(t, "u1", "old@example.com", true)
	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailNotConfigured)
}

func TestEmailChangeNeedsBaseURL(t *testing.T) {
	ctx := context.Background()
	f2 := newAccountEmailFixture(t, smtpOn())
	f2.svc.notifier.baseURL = func() string { return "" }
	u2 := f2.addUser(t, "u1", "old@example.com", true)
	_, err := f2.svc.RequestEmailChange(ctx, u2.ID, "new@example.com", "OldPassw0rd")
	require.ErrorIs(t, err, ErrEmailNoBaseURL)
	require.Equal(t, "old@example.com", f2.reload(t, "u1").Email)
}
