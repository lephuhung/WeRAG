package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/mailer"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// EmailVerificationRequiredSettingKey switches the sign-up activation mail
// (and the login refusal of unconfirmed accounts) on and off at runtime.
const EmailVerificationRequiredSettingKey = "auth.email_verification_required"

// Frontend routes of the mailed links (frontend-next app/verify-email,
// app/reset-password).
const (
	emailVerifyPath = "/verify-email"
	emailResetPath  = "/reset-password"
)

// Errors of the mailed-link flows. Messages are what the API returns; the
// web app maps them to its own strings.
var (
	ErrEmailTokenInvalid    = errors.New("the link is invalid or has already been used")
	ErrEmailTokenExpired    = errors.New("the link has expired; please request a new one")
	ErrEmailNotConfigured   = errors.New("outgoing email is not configured; contact the administrator")
	ErrEmailResendTooSoon   = errors.New("an email was sent a moment ago; please wait a minute and check your inbox")
	ErrEmailAlreadyVerified = errors.New("this email address is already confirmed")
	ErrEmailNoBaseURL       = errors.New("FRONTEND_BASE_URL is not set; the link cannot be built")
)

// AccountEmailService runs the two flows that prove an address: the
// activation link mailed at sign-up and the forgotten-password link. The
// mail carries a random token; the row keeps only its SHA-256.
type AccountEmailService struct {
	users    interfaces.UserRepository
	tokens   interfaces.UserEmailTokenRepository
	auth     interfaces.AuthTokenRepository
	settings interfaces.SystemSettingService
	notifier *EmailNotifier
	now      func() time.Time
	// send mails synchronously (the caller reports failures); tests swap it.
	send func(ctx context.Context, cfg mailer.Config, c emailContent, to string) error
	// security audits account events and notifies the owner (optional).
	security *AuthSecurity
	// mcpTokens revokes the personal MCP tokens on a reset (optional).
	mcpTokens interfaces.MCPUserTokenRevoker
}

// UseMCPUserTokenRevoker sets where the personal MCP tokens are revoked
// when a password is reset by mail.
func (s *AccountEmailService) UseMCPUserTokenRevoker(r interfaces.MCPUserTokenRevoker) {
	s.mcpTokens = r
}

// UseAuthSecurity sets where account events are audited and the owner is
// notified (optional).
func (s *AccountEmailService) UseAuthSecurity(sec *AuthSecurity) { s.security = sec }

// NewAccountEmailService wires the service.
func NewAccountEmailService(
	users interfaces.UserRepository,
	tokens interfaces.UserEmailTokenRepository,
	auth interfaces.AuthTokenRepository,
	settings interfaces.SystemSettingService,
	notifier *EmailNotifier,
) *AccountEmailService {
	s := &AccountEmailService{users: users, tokens: tokens, auth: auth, settings: settings, notifier: notifier, now: time.Now}
	s.send = func(ctx context.Context, cfg mailer.Config, c emailContent, to string) error {
		_, err := notifier.sendEach(ctx, cfg, c, []string{to})
		return err
	}
	return s
}

// settingOn reads the runtime switch (default on).
func (s *AccountEmailService) settingOn(ctx context.Context) bool {
	if s.settings == nil {
		return true
	}
	return s.settings.GetBool(ctx, EmailVerificationRequiredSettingKey, "", true)
}

// mailReady reports whether a mail can be sent and linked.
func (s *AccountEmailService) mailReady(ctx context.Context) bool {
	return s.notifier != nil && s.notifier.SMTPConfig(ctx).Ready() && s.notifier.baseURL() != ""
}

// VerificationRequired reports whether a new sign-up must confirm its
// address before it can sign in: the switch is on and a mail can actually
// go out. Without SMTP the account is created confirmed (and a warning is
// logged), so a mail outage never locks sign-up.
func (s *AccountEmailService) VerificationRequired(ctx context.Context) bool {
	if !s.settingOn(ctx) {
		return false
	}
	if !s.mailReady(ctx) {
		logger.Warnf(ctx, "[AccountEmail] %s is on but SMTP or FRONTEND_BASE_URL is not configured; new accounts are created confirmed", EmailVerificationRequiredSettingKey)
		return false
	}
	return true
}

// LoginBlockedUnverified reports whether Login must refuse this account:
// the switch is on and the address is not confirmed.
func (s *AccountEmailService) LoginBlockedUnverified(ctx context.Context, user *types.User) bool {
	return user != nil && user.EmailVerifiedAt == nil && s.settingOn(ctx)
}

// newToken mints the random token of a link and stores its hash.
func (s *AccountEmailService) newToken(ctx context.Context, user *types.User, purpose string, ttl time.Duration) (string, error) {
	return s.mintToken(ctx, user, purpose, ttl, "")
}

// mintToken is newToken with the pending address of a change_email link.
func (s *AccountEmailService) mintToken(ctx context.Context, user *types.User, purpose string, ttl time.Duration, pendingEmail string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now()
	row := &types.UserEmailToken{
		UserID:       user.ID,
		Purpose:      purpose,
		TokenHash:    hashEmailToken(token),
		Email:        user.Email,
		PendingEmail: pendingEmail,
		ExpiresAt:    now.Add(ttl),
		CreatedAt:    now,
	}
	if err := s.tokens.Create(ctx, row); err != nil {
		return "", err
	}
	return token, nil
}

func hashEmailToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// cooldown refuses a second mail of the same purpose within
// EmailTokenResendCooldown.
func (s *AccountEmailService) cooldown(ctx context.Context, userID, purpose string) error {
	last, err := s.tokens.LatestCreatedAt(ctx, userID, purpose)
	if err != nil {
		return err
	}
	if !last.IsZero() && s.now().Sub(last) < types.EmailTokenResendCooldown {
		return ErrEmailResendTooSoon
	}
	return nil
}

func (s *AccountEmailService) linkWithToken(path, token string) string {
	return s.notifier.link(path + "?token=" + url.QueryEscape(token))
}

// SendVerification mails the activation link to user. It is synchronous so
// the sign-up can tell the user whether the mail went out.
func (s *AccountEmailService) SendVerification(ctx context.Context, user *types.User) error {
	if user == nil {
		return errors.New("no user")
	}
	if user.EmailVerifiedAt != nil {
		return ErrEmailAlreadyVerified
	}
	if !s.mailReady(ctx) {
		return ErrEmailNotConfigured
	}
	if err := s.cooldown(ctx, user.ID, types.EmailTokenVerify); err != nil {
		return err
	}
	token, err := s.newToken(ctx, user, types.EmailTokenVerify, types.EmailVerifyTokenTTL)
	if err != nil {
		return err
	}
	link := s.linkWithToken(emailVerifyPath, token)
	cfg := s.notifier.SMTPConfig(ctx)
	if err := s.send(ctx, cfg, verifyEmail(user.Username, link), user.Email); err != nil {
		return err
	}
	logger.Infof(ctx, "[AccountEmail] activation mail sent to %s", secutils.SanitizeForLog(user.Email))
	return nil
}

// ResendVerification mails a fresh activation link to the account of
// `email`. It never says whether the address has an account: an unknown,
// already-confirmed or just-mailed (cooldown) address returns nil too, and
// the mail itself goes out in the background so the answer takes the same
// time either way. Only "mail cannot be sent at all" is reported.
func (s *AccountEmailService) ResendVerification(ctx context.Context, email string) error {
	if !s.mailReady(ctx) {
		return ErrEmailNotConfigured
	}
	user, err := s.users.GetUserByEmail(ctx, normalizeEmail(email))
	if err != nil && !isUserLookupNotFound(err) {
		logger.Warnf(ctx, "[AccountEmail] resend: user lookup failed: %v", err)
	}
	if user == nil || !user.IsActive || user.EmailVerifiedAt != nil {
		return nil
	}
	s.notifier.background(ctx, "activation mail", func(ctx context.Context) {
		if err := s.SendVerification(ctx, user); err != nil && !errors.Is(err, ErrEmailAlreadyVerified) {
			logger.Warnf(ctx, "[AccountEmail] resend to %s not sent: %v", secutils.SanitizeForLog(user.Email), err)
		}
	})
	return nil
}

// VerifyEmail confirms the address behind an activation token and returns
// the user.
func (s *AccountEmailService) VerifyEmail(ctx context.Context, token string) (*types.User, error) {
	row, user, err := s.consume(ctx, types.EmailTokenVerify, token)
	if err != nil {
		return nil, err
	}
	if user.EmailVerifiedAt == nil {
		verified, _, err := s.users.MarkEmailVerified(ctx, user.ID, s.now())
		if err != nil {
			return nil, err
		}
		user = verified
	}
	s.security.Audit(ctx, types.AuditActionAuthEmailVerified, user, types.AuditOutcomeSuccess, nil)
	logger.Infof(ctx, "[AccountEmail] email confirmed for user %s (token %s)", user.ID, row.ID)
	return user, nil
}

// RequestPasswordReset mails the reset link to the account of `email`. Like
// ResendVerification it never reveals whether the address exists: unknown
// address, cooldown and a failed send all answer nil, and the mail goes out
// in the background.
func (s *AccountEmailService) RequestPasswordReset(ctx context.Context, email string) error {
	if !s.mailReady(ctx) {
		return ErrEmailNotConfigured
	}
	user, err := s.users.GetUserByEmail(ctx, normalizeEmail(email))
	if err != nil && !isUserLookupNotFound(err) {
		logger.Warnf(ctx, "[AccountEmail] reset: user lookup failed: %v", err)
	}
	if user == nil || !user.IsActive {
		return nil
	}
	s.notifier.background(ctx, "password reset mail", func(ctx context.Context) {
		if err := s.sendPasswordReset(ctx, user); err != nil {
			logger.Warnf(ctx, "[AccountEmail] reset mail to %s not sent: %v", secutils.SanitizeForLog(user.Email), err)
		}
	})
	return nil
}

// sendPasswordReset mints the reset link of user and mails it.
func (s *AccountEmailService) sendPasswordReset(ctx context.Context, user *types.User) error {
	if err := s.cooldown(ctx, user.ID, types.EmailTokenReset); err != nil {
		return err
	}
	token, err := s.newToken(ctx, user, types.EmailTokenReset, types.EmailResetTokenTTL)
	if err != nil {
		return err
	}
	link := s.linkWithToken(emailResetPath, token)
	cfg := s.notifier.SMTPConfig(ctx)
	if err := s.send(ctx, cfg, resetPasswordEmail(user.Username, link), user.Email); err != nil {
		return err
	}
	logger.Infof(ctx, "[AccountEmail] password reset mail sent to %s", secutils.SanitizeForLog(user.Email))
	return nil
}

// Wait blocks until the background mails started so far are sent (tests).
func (s *AccountEmailService) Wait() { s.notifier.Wait() }

// ResetPassword sets a new password through a reset token: the token is
// spent, every session of the account is revoked, and the address counts
// as confirmed (the owner of the mailbox just used it).
func (s *AccountEmailService) ResetPassword(ctx context.Context, token, newPassword string, complexPassword bool) (*types.User, error) {
	if err := ValidatePasswordPolicy(newPassword, complexPassword); err != nil {
		return nil, err
	}
	// hash before spending the token: a bcrypt failure must not burn the link
	hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	row, user, err := s.consume(ctx, types.EmailTokenReset, token)
	if err != nil {
		return nil, err
	}
	now := s.now()
	user.PasswordHash = string(hashed)
	user.UpdatedAt = now
	if user.Preferences.OidcOnlyLogin != nil && *user.Preferences.OidcOnlyLogin {
		cleared := false
		user.Preferences.OidcOnlyLogin = &cleared
	}
	if err := s.users.UpdateUser(ctx, user); err != nil {
		return nil, err
	}
	// UpdateUser leaves email_verified_at alone; the targeted write keeps
	// a concurrent confirmation's timestamp.
	if user.EmailVerifiedAt == nil {
		verified, _, err := s.users.MarkEmailVerified(ctx, user.ID, now)
		if err != nil {
			return nil, err
		}
		user = verified
	}
	if s.auth != nil {
		if err := s.auth.RevokeTokensByUserID(ctx, user.ID); err != nil {
			logger.Warnf(ctx, "[AccountEmail] revoke sessions of %s after reset: %v", user.ID, err)
		}
	}
	if s.mcpTokens != nil {
		if _, err := s.mcpTokens.RevokeAllForUser(ctx, user.ID); err != nil {
			logger.Warnf(ctx, "[AccountEmail] revoke MCP tokens of %s after reset: %v", user.ID, err)
		}
	}
	// the mailbox owner proved who they are: a sign-in lock is lifted
	s.security.ClearLoginFailures(ctx, user.Email)
	s.security.Audit(ctx, types.AuditActionAuthPasswordReset, user, types.AuditOutcomeSuccess, nil)
	s.security.Notify(ctx, user, types.UserNotificationPasswordReset, 0)
	logger.Infof(ctx, "[AccountEmail] password reset for user %s (token %s)", user.ID, row.ID)
	return user, nil
}

// consume looks the token up, checks it, spends it and loads its user.
func (s *AccountEmailService) consume(ctx context.Context, purpose, token string) (*types.UserEmailToken, *types.User, error) {
	row, user, err := s.lookupToken(ctx, purpose, token)
	if err != nil {
		return nil, nil, err
	}
	if err := s.spendToken(ctx, row); err != nil {
		return nil, nil, err
	}
	return row, user, nil
}

// lookupToken finds a live (unused, unexpired) token of purpose and loads
// its user, without spending it.
func (s *AccountEmailService) lookupToken(ctx context.Context, purpose, token string) (*types.UserEmailToken, *types.User, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, nil, ErrEmailTokenInvalid
	}
	row, err := s.tokens.FindByHash(ctx, purpose, hashEmailToken(token))
	if err != nil {
		return nil, nil, err
	}
	if row == nil || row.UsedAt != nil {
		return nil, nil, ErrEmailTokenInvalid
	}
	if s.now().After(row.ExpiresAt) {
		return nil, nil, ErrEmailTokenExpired
	}
	user, err := s.users.GetUserByID(ctx, row.UserID)
	if err != nil || user == nil {
		return nil, nil, ErrEmailTokenInvalid
	}
	// A locked account cannot confirm its address or reset its password
	// through a link mailed before the lock; same answer as a bad link.
	if !user.IsActive {
		return nil, nil, ErrEmailTokenInvalid
	}
	// the account was renamed to another address since the mail went out
	if row.Email != "" && !strings.EqualFold(row.Email, user.Email) {
		return nil, nil, ErrEmailTokenInvalid
	}
	return row, user, nil
}

// spendToken marks a looked-up token used (once) and purges expired ones.
func (s *AccountEmailService) spendToken(ctx context.Context, row *types.UserEmailToken) error {
	now := s.now()
	ok, err := s.tokens.MarkUsed(ctx, row.ID, now)
	if err != nil {
		return err
	}
	if !ok {
		return ErrEmailTokenInvalid
	}
	// housekeeping: expired links of everyone
	if _, err := s.tokens.DeleteExpired(ctx, now); err != nil {
		logger.Warnf(ctx, "[AccountEmail] purge expired tokens: %v", err)
	}
	return nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// verifyEmail is the activation mail.
func verifyEmail(username, link string) emailContent {
	return emailContent{
		Subject:  "Xác nhận địa chỉ email của bạn",
		Greeting: "Chào " + username + ",",
		Intro: "Bạn vừa đăng ký tài khoản bằng địa chỉ email này. Hãy nhấn nút dưới đây để xác nhận email và kích hoạt tài khoản. " +
			"Liên kết có hiệu lực trong 24 giờ.",
		Outro:    "Nếu bạn không đăng ký, hãy bỏ qua email này; tài khoản sẽ không được kích hoạt.",
		LinkText: "Xác nhận email",
		Link:     link,
	}
}

// resetPasswordEmail is the forgotten-password mail.
func resetPasswordEmail(username, link string) emailContent {
	return emailContent{
		Subject:  "Đặt lại mật khẩu",
		Greeting: "Chào " + username + ",",
		Intro: "Có yêu cầu đặt lại mật khẩu cho tài khoản dùng địa chỉ email này. Nhấn nút dưới đây để chọn mật khẩu mới. " +
			"Liên kết có hiệu lực trong 1 giờ và chỉ dùng được một lần.",
		Outro:    "Nếu bạn không yêu cầu, hãy bỏ qua email này; mật khẩu hiện tại vẫn giữ nguyên.",
		LinkText: "Đặt lại mật khẩu",
		Link:     link,
	}
}
