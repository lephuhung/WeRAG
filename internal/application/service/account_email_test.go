package service

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/mailer"
	"github.com/Tencent/WeKnora/internal/types"
)

type accountEmailFixture struct {
	svc    *AccountEmailService
	db     *gorm.DB
	sender *fakeMailSender
	now    time.Time
}

// mail links of the fake sender: the token of every mail, in order.
func (f *accountEmailFixture) tokens(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, m := range f.sender.sent {
		i := strings.Index(m.Text, "?token=")
		require.GreaterOrEqual(t, i, 0, "mail must carry a link with a token:\n%s", m.Text)
		rest := m.Text[i+len("?token="):]
		tok := strings.FieldsFunc(rest, func(r rune) bool { return r == '\n' || r == ' ' })[0]
		dec, err := url.QueryUnescape(tok)
		require.NoError(t, err)
		out = append(out, dec)
	}
	return out
}

func newAccountEmailFixture(t *testing.T, settings *mailSettings) *accountEmailFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.UserEmailToken{}, &types.AuthToken{}, &types.TenantMember{}))
	f := &accountEmailFixture{db: db, sender: &fakeMailSender{}, now: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
	users := repository.NewUserRepository(db)
	tokens := repository.NewUserEmailTokenRepository(db)
	auth := repository.NewAuthTokenRepository(db)
	n := NewEmailNotifier(nil, settings, users, nil, nil, nil, nil)
	n.sender = f.sender
	n.baseURL = func() string { return "https://ai.example.vn" }
	n.async = func(fn func()) { fn() } // background sends run inline
	f.svc = NewAccountEmailService(users, tokens, auth, settings, n)
	f.svc.now = func() time.Time { return f.now }
	f.svc.send = func(ctx context.Context, cfg mailer.Config, c emailContent, to string) error {
		_, err := n.sendEach(ctx, cfg, c, []string{to})
		return err
	}
	return f
}

func (f *accountEmailFixture) addUser(t *testing.T, id, email string, verified bool) *types.User {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte("OldPassw0rd"), bcrypt.MinCost)
	u := &types.User{ID: id, Username: id, Email: email, PasswordHash: string(hash), IsActive: true, CreatedAt: f.now, UpdatedAt: f.now}
	if verified {
		at := f.now
		u.EmailVerifiedAt = &at
	}
	require.NoError(t, f.db.Omit("tenant_id").Create(u).Error)
	return u
}

func (f *accountEmailFixture) reload(t *testing.T, id string) *types.User {
	t.Helper()
	var u types.User
	require.NoError(t, f.db.Where("id = ?", id).Take(&u).Error)
	return &u
}

func TestVerificationRequiredNeedsSwitchAndMail(t *testing.T) {
	ctx := context.Background()
	on := newAccountEmailFixture(t, smtpOn())
	require.True(t, on.svc.VerificationRequired(ctx), "switch default on + SMTP ready")

	off := smtpOn()
	off.values[EmailVerificationRequiredSettingKey] = false
	require.False(t, newAccountEmailFixture(t, off).svc.VerificationRequired(ctx), "switch off")

	noMail := &mailSettings{values: map[string]any{}}
	require.False(t, newAccountEmailFixture(t, noMail).svc.VerificationRequired(ctx), "no SMTP: accounts are created confirmed")
}

func TestSendVerificationThenVerify(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "an@example.com", false)

	require.NoError(t, f.svc.SendVerification(ctx, u))
	require.Equal(t, []string{"an@example.com"}, f.sender.recipients())
	require.Contains(t, f.sender.sent[0].Text, "https://ai.example.vn/verify-email?token=")
	require.Contains(t, f.sender.sent[0].Subject, "Xác nhận")

	// the row keeps the hash only
	var row types.UserEmailToken
	require.NoError(t, f.db.Take(&row).Error)
	tok := f.tokens(t)[0]
	require.NotEqual(t, tok, row.TokenHash)
	require.Equal(t, hashEmailToken(tok), row.TokenHash)
	require.Equal(t, f.now.Add(types.EmailVerifyTokenTTL), row.ExpiresAt.UTC())

	// a wrong token does nothing
	_, err := f.svc.VerifyEmail(ctx, tok+"x")
	require.ErrorIs(t, err, ErrEmailTokenInvalid)
	require.Nil(t, f.reload(t, "u1").EmailVerifiedAt)

	got, err := f.svc.VerifyEmail(ctx, tok)
	require.NoError(t, err)
	require.Equal(t, "u1", got.ID)
	require.NotNil(t, f.reload(t, "u1").EmailVerifiedAt)

	// single use
	_, err = f.svc.VerifyEmail(ctx, tok)
	require.ErrorIs(t, err, ErrEmailTokenInvalid)

	// nothing more to send for a confirmed account
	require.ErrorIs(t, f.svc.SendVerification(ctx, f.reload(t, "u1")), ErrEmailAlreadyVerified)
	require.NoError(t, f.svc.ResendVerification(ctx, "an@example.com"), "resend stays silent for a confirmed address")
	require.Len(t, f.sender.sent, 1)
}

func TestVerifyTokenExpiresAndResendCooldown(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "an@example.com", false)
	require.NoError(t, f.svc.SendVerification(ctx, u))
	first := f.tokens(t)[0]

	// a second mail within the cooldown is silently skipped (the answer
	// must not say whether the address has an account)
	require.NoError(t, f.svc.ResendVerification(ctx, "AN@example.com "))
	require.Len(t, f.sender.sent, 1)
	require.ErrorIs(t, f.svc.SendVerification(ctx, u), ErrEmailResendTooSoon, "the internal error names the reason")
	// unknown address: same silent success, no mail
	require.NoError(t, f.svc.ResendVerification(ctx, "nobody@example.com"))
	require.Len(t, f.sender.sent, 1)

	// after the cooldown a new link replaces the old one
	f.now = f.now.Add(2 * time.Minute)
	require.NoError(t, f.svc.ResendVerification(ctx, "an@example.com"))
	require.Len(t, f.sender.sent, 2)
	second := f.tokens(t)[1]
	_, err := f.svc.VerifyEmail(ctx, first)
	require.ErrorIs(t, err, ErrEmailTokenInvalid, "the earlier link is withdrawn")

	// and the new one dies after 24 h
	f.now = f.now.Add(types.EmailVerifyTokenTTL + time.Second)
	_, err = f.svc.VerifyEmail(ctx, second)
	require.ErrorIs(t, err, ErrEmailTokenExpired)
}

func TestPasswordResetFlow(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	u := f.addUser(t, "u1", "an@example.com", false)
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk1", UserID: u.ID, Token: "t1", TokenType: "access_token", ExpiresAt: f.now.Add(time.Hour)}).Error)

	// unknown address: same answer, no mail
	require.NoError(t, f.svc.RequestPasswordReset(ctx, "nobody@example.com"))
	require.Empty(t, f.sender.sent)

	require.NoError(t, f.svc.RequestPasswordReset(ctx, "an@example.com"))
	require.Len(t, f.sender.sent, 1)
	require.Contains(t, f.sender.sent[0].Text, "https://ai.example.vn/reset-password?token=")
	tok := f.tokens(t)[0]

	// policy first, link not spent
	_, err := f.svc.ResetPassword(ctx, tok, "short", false)
	require.ErrorIs(t, err, ErrPasswordPolicy)
	_, err = f.svc.ResetPassword(ctx, tok, "lowercase1only", true)
	require.ErrorIs(t, err, ErrComplexPasswordPolicy)

	got, err := f.svc.ResetPassword(ctx, tok, "NewPassw0rd!", true)
	require.NoError(t, err)
	require.Equal(t, "u1", got.ID)
	after := f.reload(t, "u1")
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(after.PasswordHash), []byte("NewPassw0rd!")))
	require.NotNil(t, after.EmailVerifiedAt, "using the mailed link proves the address")

	// sessions revoked, link spent
	var live int64
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("user_id = ? AND is_revoked = ?", u.ID, false).Count(&live).Error)
	require.Zero(t, live)
	_, err = f.svc.ResetPassword(ctx, tok, "NewPassw0rd!", true)
	require.ErrorIs(t, err, ErrEmailTokenInvalid)

	// a spent link does not delay the next request (cooldown counts
	// unused tokens only); expiry: 1 h
	require.NoError(t, f.svc.RequestPasswordReset(ctx, "an@example.com"))
	require.Len(t, f.sender.sent, 2)
	require.NoError(t, f.svc.RequestPasswordReset(ctx, "an@example.com"), "within the cooldown: silent, no mail")
	require.Len(t, f.sender.sent, 2)
	f.now = f.now.Add(types.EmailResetTokenTTL + time.Second)
	_, err = f.svc.ResetPassword(ctx, f.tokens(t)[1], "NewPassw0rd!", false)
	require.ErrorIs(t, err, ErrEmailTokenExpired)
}

func TestPasswordResetWithoutSMTP(t *testing.T) {
	f := newAccountEmailFixture(t, &mailSettings{values: map[string]any{}})
	f.addUser(t, "u1", "an@example.com", true)
	require.ErrorIs(t, f.svc.RequestPasswordReset(context.Background(), "an@example.com"), ErrEmailNotConfigured)
}

// A link mailed before the account was locked must not reset its password
// or confirm its address (even if the row survived the lock's clean-up).
func TestMailedLinksRefuseLockedAccount(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	f.addUser(t, "u1", "an@example.com", false)
	require.NoError(t, f.svc.SendVerification(ctx, f.reload(t, "u1")))
	require.NoError(t, f.svc.RequestPasswordReset(ctx, "an@example.com"))
	toks := f.tokens(t)
	require.Len(t, toks, 2)

	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "u1").Update("is_active", false).Error)

	_, err := f.svc.VerifyEmail(ctx, toks[0])
	require.ErrorIs(t, err, ErrEmailTokenInvalid)
	_, err = f.svc.ResetPassword(ctx, toks[1], "NewPassw0rd!", false)
	require.ErrorIs(t, err, ErrEmailTokenInvalid)

	after := f.reload(t, "u1")
	require.Nil(t, after.EmailVerifiedAt)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(after.PasswordHash), []byte("OldPassw0rd")))
}
