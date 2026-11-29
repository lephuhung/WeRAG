package service

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// emailChangePath is the frontend route of the change-email link
// (frontend-next app/confirm-email).
const emailChangePath = "/confirm-email"

// Errors of the change-email flow.
var (
	ErrEmailChangeInvalidAddress = errors.New("the new email address is not valid")
	ErrEmailChangeSame           = errors.New("the new email address is the same as the current one")
	ErrEmailChangeTaken          = errors.New("this email address is already used by another account")
	ErrEmailChangeBadPassword    = errors.New("current password is incorrect")
	ErrEmailChangeNoPassword     = errors.New("this account has no password yet; set a password first")
)

// EmailChange is the result of a confirmed change-email link.
type EmailChange struct {
	User     *types.User
	OldEmail string
}

// mailSendable reports why no link can be mailed: no SMTP account, or no
// FRONTEND_BASE_URL to build the link with.
func (s *AccountEmailService) mailSendable(ctx context.Context) error {
	if s.notifier == nil || !s.notifier.SMTPConfig(ctx).Ready() {
		return ErrEmailNotConfigured
	}
	if s.notifier.baseURL() == "" {
		return ErrEmailNoBaseURL
	}
	return nil
}

// RequestEmailChange mails a confirmation link to newEmail after checking
// the current password. Nothing about the account changes until the link
// is opened (ConfirmEmailChange). Returns the normalized new address.
func (s *AccountEmailService) RequestEmailChange(ctx context.Context, userID, newEmail, password string) (string, error) {
	addr := normalizeEmail(newEmail)
	if parsed, err := mail.ParseAddress(addr); err != nil || parsed.Address != addr || len(addr) > 255 {
		return "", ErrEmailChangeInvalidAddress
	}
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil || user == nil {
		return "", errors.New("account not found")
	}
	if strings.EqualFold(addr, user.Email) {
		return "", ErrEmailChangeSame
	}
	if user.Preferences.OidcOnlyLogin != nil && *user.Preferences.OidcOnlyLogin {
		return "", ErrEmailChangeNoPassword
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return "", ErrEmailChangeBadPassword
	}
	if err := s.mailSendable(ctx); err != nil {
		return "", err
	}
	if taken, err := s.emailTaken(ctx, addr, user.ID); err != nil {
		return "", err
	} else if taken {
		return "", ErrEmailChangeTaken
	}
	if err := s.cooldown(ctx, user.ID, types.EmailTokenChangeEmail); err != nil {
		return "", err
	}
	token, err := s.mintToken(ctx, user, types.EmailTokenChangeEmail, types.EmailChangeTokenTTL, addr)
	if err != nil {
		return "", err
	}
	link := s.linkWithToken(emailChangePath, token)
	if err := s.send(ctx, s.notifier.SMTPConfig(ctx), changeEmailEmail(user.Username, addr, link), addr); err != nil {
		return "", err
	}
	logger.Infof(ctx, "[AccountEmail] change-email link for user %s sent to %s", user.ID, secutils.SanitizeForLog(addr))
	return addr, nil
}

// emailTaken reports whether another live account uses addr (any case).
func (s *AccountEmailService) emailTaken(ctx context.Context, addr, selfID string) (bool, error) {
	other, err := s.users.GetUserByEmail(ctx, addr)
	if err != nil && !isUserLookupNotFound(err) {
		return false, err
	}
	return other != nil && other.ID != selfID, nil
}

// ConfirmEmailChange spends a change-email token and moves the account to
// the address the link was mailed to: the address counts as confirmed and
// every session of the account is revoked (it signs in again with the new
// address). The old address gets a notice by mail, best effort.
func (s *AccountEmailService) ConfirmEmailChange(ctx context.Context, token string) (*EmailChange, error) {
	row, user, err := s.consume(ctx, types.EmailTokenChangeEmail, token)
	if err != nil {
		return nil, err
	}
	addr := normalizeEmail(row.PendingEmail)
	if addr == "" {
		return nil, ErrEmailTokenInvalid
	}
	// someone signed up with the address after the link went out
	if taken, err := s.emailTaken(ctx, addr, user.ID); err != nil {
		return nil, err
	} else if taken {
		return nil, ErrEmailChangeTaken
	}
	old := user.Email
	now := s.now()
	user.Email = addr
	user.EmailVerifiedAt = &now
	user.UpdatedAt = now
	if err := s.users.UpdateUser(ctx, user); err != nil {
		return nil, err
	}
	if s.auth != nil {
		if err := s.auth.RevokeTokensByUserID(ctx, user.ID); err != nil {
			logger.Warnf(ctx, "[AccountEmail] revoke sessions of %s after email change: %v", user.ID, err)
		}
	}
	if s.notifier != nil && old != "" {
		username := user.Username
		s.notifier.background(ctx, "email changed notice", func(ctx context.Context) {
			cfg := s.notifier.SMTPConfig(ctx)
			if !cfg.Ready() {
				return
			}
			if err := s.send(ctx, cfg, emailChangedNotice(username, addr), old); err != nil {
				logger.Warnf(ctx, "[AccountEmail] email-changed notice to the old address not sent: %v", err)
			}
		})
	}
	logger.Infof(ctx, "[AccountEmail] email of user %s changed (token %s)", user.ID, row.ID)
	return &EmailChange{User: user, OldEmail: old}, nil
}

// changeEmailEmail is the confirmation mail sent to the new address.
func changeEmailEmail(username, addr, link string) emailContent {
	return emailContent{
		Subject:  "Xác nhận địa chỉ email mới",
		Greeting: "Chào " + username + ",",
		Intro: "Có yêu cầu chuyển tài khoản của bạn sang địa chỉ email " + addr + ". Nhấn nút dưới đây để xác nhận; " +
			"sau đó bạn đăng nhập bằng địa chỉ mới. Liên kết có hiệu lực trong 24 giờ và chỉ dùng được một lần.",
		Outro:    "Nếu bạn không yêu cầu, hãy bỏ qua email này; tài khoản vẫn giữ địa chỉ cũ.",
		LinkText: "Xác nhận email mới",
		Link:     link,
	}
}

// emailChangedNotice tells the old address that the account moved.
func emailChangedNotice(username, addr string) emailContent {
	return emailContent{
		Subject:  "Địa chỉ email của tài khoản đã được thay đổi",
		Greeting: "Chào " + username + ",",
		Intro: "Tài khoản của bạn vừa được chuyển sang địa chỉ email " + addr + ". Từ nay hãy đăng nhập bằng địa chỉ mới; " +
			"mọi phiên đăng nhập cũ đã bị đăng xuất.",
		Outro: "Nếu không phải bạn thực hiện, hãy liên hệ ngay quản trị viên để khoá tài khoản.",
	}
}
