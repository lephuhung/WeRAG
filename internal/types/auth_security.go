package types

import (
	"context"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"
)

// Account security: sign-in sessions (auth_tokens rows grouped by
// session_id, migration 000207), the audit actions of account events and
// the in-app security notices of the account owner.

// ClientInfo is the device a request comes from: its User-Agent and
// client IP (gin's ClientIP, which honours the trusted proxies only).
// middleware.ClientInfo puts it on every request context so whatever
// mints tokens or audits an account event can record it.
type ClientInfo struct {
	UserAgent string
	IP        string
}

// The stored lengths of ClientInfo (auth_tokens.user_agent / ip_address).
const (
	ClientUserAgentMaxLen = 512
	ClientIPMaxLen        = 64
)

type clientInfoKey struct{}

// WithClientInfo returns ctx carrying info: valid UTF-8 (a raw header may
// carry any bytes; Postgres refuses invalid UTF-8 in text columns), cut to
// the stored lengths.
func WithClientInfo(ctx context.Context, info ClientInfo) context.Context {
	info.UserAgent = TruncateUTF8(strings.ToValidUTF8(strings.TrimSpace(info.UserAgent), ""), ClientUserAgentMaxLen)
	info.IP = TruncateUTF8(strings.ToValidUTF8(strings.TrimSpace(info.IP), ""), ClientIPMaxLen)
	return context.WithValue(ctx, clientInfoKey{}, info)
}

// ClientInfoFromContext returns the request's device (zero when unknown).
func ClientInfoFromContext(ctx context.Context) ClientInfo {
	if ctx == nil {
		return ClientInfo{}
	}
	info, _ := ctx.Value(clientInfoKey{}).(ClientInfo)
	return info
}

// TruncateUTF8 cuts s to at most maxBytes bytes without splitting a rune.
func TruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// NetworkKey is the rate-limit key of a client IP: the address itself for
// IPv4, its /64 network for IPv6 (one subscriber usually holds a whole
// /64, so per-address budgets would be free to multiply). Anything that is
// not an IP is returned as is ("" stays "").
func NetworkKey(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return addr.String()
	}
	return prefix.String()
}

// AuthSession is one signed-in device of the caller (GET /auth/sessions):
// a token pair and the pairs its refreshes made. ID is the session id (the
// refresh token row's id for sessions from before migration 000207).
type AuthSession struct {
	ID           string    `json:"id"`
	UserAgent    string    `json:"user_agent"`
	IPAddress    string    `json:"ip_address"`
	CreatedAt    time.Time `json:"created_at"`
	LastActiveAt time.Time `json:"last_active_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Current      bool      `json:"current"`
}

// SessionKey is the session a token row belongs to: its session_id, or the
// row's own id for rows minted before sessions were recorded.
func (t *AuthToken) SessionKey() string {
	if t == nil {
		return ""
	}
	if t.SessionID != "" {
		return t.SessionID
	}
	return t.ID
}

// Audit actions of account events. They are account-level, not about an
// organization, so they are stored with tenant_id = 0 and show in the
// SuperAdmin audit log (GET /system/admin/audit-log) like system.*.
// TargetUserID is the account; ActorUserID the account too, except a
// SuperAdmin reset (system.user_password_reset stays the admin's row).
// Details never carry a password or a code; ip / user_agent identify the
// device. A failure for an identifier with no account is not audited: the
// row would store a stranger's (often mistyped) address.
const (
	AuditActionAuthLoginSucceeded  AuditAction = "auth.login_succeeded"
	AuditActionAuthLoginFailed     AuditAction = "auth.login_failed"
	AuditActionAuthLoginLocked     AuditAction = "auth.login_locked"
	AuditActionAuthPasswordChanged AuditAction = "auth.password_changed"
	// AuditActionAuthPasswordReset: reset through the mailed link.
	AuditActionAuthPasswordReset   AuditAction = "auth.password_reset"
	AuditActionAuth2FAEnabled      AuditAction = "auth.2fa_enabled"
	AuditActionAuth2FADisabled     AuditAction = "auth.2fa_disabled"
	AuditActionAuthEmailVerified   AuditAction = "auth.email_verified"
	AuditActionAuthSessionsRevoked AuditAction = "auth.sessions_revoked"
)

// Kinds of the security notices (UserNotification) of an account owner.
// The title and body are stored in Vietnamese (clients that do not know a
// kind show them as is); payload: UserNotificationSecurityPayload.
const (
	UserNotificationPasswordChanged    = "security_password_changed"
	UserNotificationPasswordReset      = "security_password_reset"
	UserNotificationPasswordResetAdmin = "security_password_reset_admin"
	UserNotificationTwoFactorDisabled  = "security_2fa_disabled"
	UserNotificationLoginLocked        = "security_login_locked"
)

// UserNotificationSecurityPayload is the payload of a security notice:
// when, from which device (empty for a SuperAdmin reset), and for a lock
// how many minutes it lasts.
type UserNotificationSecurityPayload struct {
	At          time.Time `json:"at"`
	IP          string    `json:"ip,omitempty"`
	UserAgent   string    `json:"user_agent,omitempty"`
	LockMinutes int       `json:"lock_minutes,omitempty"`
}
