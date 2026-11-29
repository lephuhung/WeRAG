package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// Frontend routes of the change-email, revert and delete links
// (frontend-next app/confirm-email, app/revert-email, app/confirm-delete).
const (
	emailChangePath   = "/confirm-email"
	emailRevertPath   = "/revert-email"
	accountDeletePath = "/confirm-delete"
)

// Errors of the change-email flow.
var (
	ErrEmailChangeInvalidAddress = errors.New("the new email address is not valid")
	ErrEmailChangeSame           = errors.New("the new email address is the same as the current one")
	ErrEmailChangeTaken          = errors.New("this email address is already used by another account")
	ErrEmailChangeBadPassword    = errors.New("current password is incorrect")
	ErrEmailChangeNoPassword     = errors.New("this account has no password yet; set a password first")
	ErrEmailChangeTwoFactor      = errors.New("a valid two-factor code (or recovery code) is required")
	ErrAccountHasPassword        = errors.New("this account has a password; confirm the deletion with it")
)

// EmailChangeRevertPendingError refuses a new email change while the
// revert link of the previous one still works: otherwise a second change
// (to an address the intruder controls) would void the link mailed to the
// owner's old address.
type EmailChangeRevertPendingError struct {
	Until time.Time
}

func (e *EmailChangeRevertPendingError) Error() string {
	return "the previous email change can still be reverted until " + formatDateTimeVN(e.Until) +
		"; a new change is possible after that"
}

// EmailChange is the result of a confirmed (or reverted) change of address.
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
// the current password (and the 2FA code when two-factor sign-in is on).
// Nothing about the account changes until the link is opened and the
// password given again (ConfirmEmailChange). Returns the normalized new
// address. Errors ErrEmailChangeBadPassword / ErrEmailChangeTwoFactor are
// the failed re-authentications the caller counts.
func (s *AccountEmailService) RequestEmailChange(ctx context.Context, userID, newEmail, password, totpCode string) (string, error) {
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
	if !HasUsablePassword(user) {
		return "", ErrEmailChangeNoPassword
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return "", ErrEmailChangeBadPassword
	}
	if user.TwoFactorEnabled && !verifySecondFactor(user, totpCode) {
		return "", ErrEmailChangeTwoFactor
	}
	if pending, err := s.tokens.LatestUnused(ctx, user.ID, types.EmailTokenRevertEmail); err != nil {
		return "", err
	} else if pending != nil && s.now().Before(pending.ExpiresAt) {
		return "", &EmailChangeRevertPendingError{Until: pending.ExpiresAt}
	}
	if err := s.mailSendable(ctx); err != nil {
		return "", err
	}
	// throttle before the taken check: the answer must not become an
	// unthrottled way to probe which addresses have accounts
	if err := s.cooldown(ctx, user.ID, types.EmailTokenChangeEmail); err != nil {
		return "", err
	}
	if taken, _, err := s.emailTaken(ctx, addr, user.ID, nil); err != nil {
		return "", err
	} else if taken {
		return "", ErrEmailChangeTaken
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

// abandonedSignup reports whether u is a sign-up that never opened its
// activation link within its lifetime and was never used (no organization,
// membership or session): its address counts as free (same rule as the
// Register takeover).
func (s *AccountEmailService) abandonedSignup(ctx context.Context, u *types.User) bool {
	if u == nil || u.EmailVerifiedAt != nil || s.now().Sub(u.CreatedAt) <= types.EmailVerifyTokenTTL {
		return false
	}
	ok, err := s.users.IsAbandonedSignup(ctx, u.ID)
	if err != nil {
		logger.Warnf(ctx, "[AccountEmail] abandoned-signup check of %s: %v", u.ID, err)
	}
	return ok
}

// emailTaken reports whether another live account uses addr (any case). An
// abandoned sign-up does not count, nor (releaseSince set, i.e. a revert)
// an unconfirmed account created at or after releaseSince — the moment the
// address was left, so a squatter cannot block the owner's way back. A
// releasable account is returned so the caller can release the address.
func (s *AccountEmailService) emailTaken(ctx context.Context, addr, selfID string, releaseSince *time.Time) (bool, *types.User, error) {
	other, err := s.users.GetUserByEmail(ctx, addr)
	if err != nil && !isUserLookupNotFound(err) {
		return false, nil, err
	}
	if other == nil || other.ID == selfID {
		return false, nil, nil
	}
	if s.abandonedSignup(ctx, other) ||
		(releaseSince != nil && other.EmailVerifiedAt == nil && !other.CreatedAt.Before(*releaseSince)) {
		return false, other, nil
	}
	return true, nil, nil
}

// releaseStaleAddress frees the address held by a releasable unconfirmed
// account: anonymized, locked, its memberships, sessions and pending links
// removed, soft-deleted.
func (s *AccountEmailService) releaseStaleAddress(ctx context.Context, stale *types.User) error {
	if stale == nil {
		return nil
	}
	if err := s.users.ReleaseUser(ctx, stale.ID); err != nil {
		return err
	}
	logger.Infof(ctx, "[AccountEmail] unconfirmed account %s released its address", stale.ID)
	return nil
}

// moveAccount sets the address of user (confirmed) and revokes every
// session. reverting: the account returns to its owner's old address — any
// never-confirmed sign-up holding it is released whatever its age, and the
// password is replaced by a random one, so the owner sets a new one
// through the restored mailbox (whoever changed the address knew it).
func (s *AccountEmailService) moveAccount(ctx context.Context, user *types.User, addr string, releaseSince *time.Time) error {
	reverting := releaseSince != nil
	taken, stale, err := s.emailTaken(ctx, addr, user.ID, releaseSince)
	if err != nil {
		return err
	}
	if taken {
		return ErrEmailChangeTaken
	}
	if err := s.releaseStaleAddress(ctx, stale); err != nil {
		return err
	}
	now := s.now()
	user.Email = addr
	user.EmailVerifiedAt = &now
	user.UpdatedAt = now
	if reverting {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(raw)), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		user.PasswordHash = string(hash)
	}
	if err := s.users.UpdateUser(ctx, user); err != nil {
		return err
	}
	// UpdateUser leaves email_verified_at alone; the link proved the
	// mailbox, so stamp it with the targeted write (an unconfirmed invite
	// account becomes confirmed here).
	if _, _, err := s.users.MarkEmailVerified(ctx, user.ID, now); err != nil {
		return err
	}
	if s.auth != nil {
		if err := s.auth.RevokeTokensByUserID(ctx, user.ID); err != nil {
			logger.Warnf(ctx, "[AccountEmail] revoke sessions of %s after email change: %v", user.ID, err)
		}
	}
	return nil
}

// ConfirmEmailChange applies a change-email link: the password of the
// account is required again (the link alone went to an address that may
// have been mistyped). The token is spent only once the account has moved;
// a wrong password leaves it usable. The account moves to the address the
// link was mailed to (confirmed), every session is revoked, and the old
// address gets a mail with a 72 h link that moves the account back.
func (s *AccountEmailService) ConfirmEmailChange(ctx context.Context, token, password string) (*EmailChange, error) {
	row, user, err := s.lookupToken(ctx, types.EmailTokenChangeEmail, token)
	if err != nil {
		return nil, err
	}
	addr := normalizeEmail(row.PendingEmail)
	if addr == "" {
		return nil, ErrEmailTokenInvalid
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return nil, ErrEmailChangeBadPassword
	}
	old := user.Email
	if err := s.moveAccount(ctx, user, addr, nil); err != nil {
		return nil, err
	}
	// spent after the move: a concurrent confirm of the same link moved
	// the account to the same address, so a lost race is harmless
	if err := s.spendToken(ctx, row); err != nil && !errors.Is(err, ErrEmailTokenInvalid) {
		logger.Warnf(ctx, "[AccountEmail] spend change-email token %s: %v", row.ID, err)
	}
	if err := s.tokens.DeleteUnused(ctx, user.ID); err != nil {
		logger.Warnf(ctx, "[AccountEmail] withdraw pending links of %s: %v", user.ID, err)
	}
	// the old address may be registered by someone else now: it must not
	// carry this account's sign-in lock to them
	s.security.ClearLoginFailures(ctx, old)
	s.mailRevertLink(ctx, user, old)
	logger.Infof(ctx, "[AccountEmail] email of user %s changed (token %s)", user.ID, row.ID)
	return &EmailChange{User: user, OldEmail: old}, nil
}

// mailRevertLink mints the revert link (row email = the new address, so a
// later change voids it; pending = the old one) and mails it to the old
// address in the background.
func (s *AccountEmailService) mailRevertLink(ctx context.Context, user *types.User, old string) {
	if s.notifier == nil || old == "" || s.mailSendable(ctx) != nil {
		return
	}
	token, err := s.mintToken(ctx, user, types.EmailTokenRevertEmail, types.EmailRevertTokenTTL, old)
	if err != nil {
		logger.Warnf(ctx, "[AccountEmail] revert link for %s not made: %v", user.ID, err)
		return
	}
	link := s.linkWithToken(emailRevertPath, token)
	username, addr := user.Username, user.Email
	s.notifier.background(ctx, "email changed notice", func(ctx context.Context) {
		cfg := s.notifier.SMTPConfig(ctx)
		if err := s.send(ctx, cfg, emailChangedNotice(username, addr, link), old); err != nil {
			logger.Warnf(ctx, "[AccountEmail] email-changed notice to the old address not sent: %v", err)
		}
	})
}

// RevertEmailChange applies the link mailed to the old address: the
// account moves back there (confirmed), its password is replaced by a
// random one (reset it through the restored mailbox), every session is
// revoked and every pending link withdrawn.
func (s *AccountEmailService) RevertEmailChange(ctx context.Context, token string) (*EmailChange, error) {
	row, user, err := s.lookupToken(ctx, types.EmailTokenRevertEmail, token)
	if err != nil {
		return nil, err
	}
	old := normalizeEmail(row.PendingEmail)
	if old == "" {
		return nil, ErrEmailTokenInvalid
	}
	current := user.Email
	// The revert link is minted just after the account left the old
	// address; until then the address was the owner's (no one else could
	// register it), so a minute's margin covers that gap safely.
	since := row.CreatedAt.Add(-time.Minute)
	if err := s.moveAccount(ctx, user, old, &since); err != nil {
		return nil, err
	}
	if err := s.spendToken(ctx, row); err != nil && !errors.Is(err, ErrEmailTokenInvalid) {
		logger.Warnf(ctx, "[AccountEmail] spend revert token %s: %v", row.ID, err)
	}
	if err := s.tokens.DeleteUnused(ctx, user.ID); err != nil {
		logger.Warnf(ctx, "[AccountEmail] withdraw pending links of %s: %v", user.ID, err)
	}
	// the address the account left is free again (see ConfirmEmailChange)
	s.security.ClearLoginFailures(ctx, current)
	logger.Infof(ctx, "[AccountEmail] email change of user %s reverted (token %s)", user.ID, row.ID)
	return &EmailChange{User: user, OldEmail: current}, nil
}

// RequestAccountDeletionLink mails a 1 h link confirming the deletion of an
// account that has no usable password (OIDC). Refused for an account with
// a password: that one confirms with it.
func (s *AccountEmailService) RequestAccountDeletionLink(ctx context.Context, userID string) error {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil || user == nil {
		return errors.New("account not found")
	}
	if HasUsablePassword(user) {
		return ErrAccountHasPassword
	}
	if err := s.mailSendable(ctx); err != nil {
		return err
	}
	if err := s.cooldown(ctx, user.ID, types.EmailTokenDeleteAccount); err != nil {
		return err
	}
	token, err := s.mintToken(ctx, user, types.EmailTokenDeleteAccount, types.EmailDeleteTokenTTL, "")
	if err != nil {
		return err
	}
	link := s.linkWithToken(accountDeletePath, token)
	if err := s.send(ctx, s.notifier.SMTPConfig(ctx), deleteAccountEmail(user.Username, link), user.Email); err != nil {
		return err
	}
	logger.Infof(ctx, "[AccountEmail] account deletion link sent to user %s", user.ID)
	return nil
}

// AccountDeletionTokenUser returns the account a live delete_account link
// belongs to, without spending it: the deletion removes the token rows, and
// a refused deletion (sole administrator) leaves the link usable.
func (s *AccountEmailService) AccountDeletionTokenUser(ctx context.Context, token string) (*types.User, error) {
	_, user, err := s.lookupToken(ctx, types.EmailTokenDeleteAccount, token)
	return user, err
}

// changeEmailEmail is the confirmation mail sent to the new address.
func changeEmailEmail(username, addr, link string) emailContent {
	return emailContent{
		Subject:  "Xác nhận địa chỉ email mới",
		Greeting: "Chào " + username + ",",
		Intro: "Có yêu cầu chuyển tài khoản của bạn sang địa chỉ email " + addr + ". Nhấn nút dưới đây và nhập mật khẩu tài khoản để xác nhận; " +
			"sau đó bạn đăng nhập bằng địa chỉ mới. Liên kết có hiệu lực trong 24 giờ và chỉ dùng được một lần.",
		Outro:    "Nếu bạn không yêu cầu, hãy bỏ qua email này; tài khoản vẫn giữ địa chỉ cũ.",
		LinkText: "Xác nhận email mới",
		Link:     link,
	}
}

// emailChangedNotice tells the old address that the account moved, with
// the link that moves it back.
func emailChangedNotice(username, addr, revertLink string) emailContent {
	return emailContent{
		Subject:  "Địa chỉ email của tài khoản đã được thay đổi",
		Greeting: "Chào " + username + ",",
		Intro: "Tài khoản của bạn vừa được chuyển sang địa chỉ email " + addr + "; mọi phiên đăng nhập cũ đã bị đăng xuất. " +
			"Nếu không phải bạn thực hiện, nhấn nút dưới đây để chuyển tài khoản về địa chỉ này (liên kết có hiệu lực trong " +
			"72 giờ). Mật khẩu cũ khi đó bị huỷ: hãy đặt mật khẩu mới bằng \"Quên mật khẩu\" với địa chỉ này.",
		Outro:    "Nếu chính bạn đã đổi email, hãy bỏ qua thư này.",
		LinkText: "Đây không phải tôi — chuyển về địa chỉ cũ",
		Link:     revertLink,
	}
}

// deleteAccountEmail confirms the deletion of an account without password.
func deleteAccountEmail(username, link string) emailContent {
	return emailContent{
		Subject:  "Xác nhận xoá tài khoản",
		Greeting: "Chào " + username + ",",
		Intro: "Có yêu cầu xoá vĩnh viễn tài khoản dùng địa chỉ email này. Nhấn nút dưới đây để mở trang xác nhận. " +
			"Liên kết có hiệu lực trong 1 giờ.",
		Outro:    "Nếu bạn không yêu cầu, hãy bỏ qua email này; tài khoản vẫn giữ nguyên.",
		LinkText: "Xác nhận xoá tài khoản",
		Link:     link,
	}
}
