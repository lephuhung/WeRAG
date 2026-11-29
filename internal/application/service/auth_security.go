package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// auth_security.go — what the sign-in and account code records about the
// security of an account:
//
//   - the per-account login throttle: consecutive failures (wrong password,
//     wrong two-factor or recovery code) are counted per normalised login
//     identifier, whether or not an account has it, so the answers never
//     tell which addresses exist; after auth.login_max_failures (5) of them
//     within auth.login_lock_minutes (15) the identifier is locked for that
//     long; a successful sign-in or a mailed password reset clears it;
//   - the audit rows of account events (types.AuditActionAuth*, tenant 0);
//   - the in-app security notices of the account owner (never email: the
//     product sends user notices in the app).
//
// Every method is nil-safe, so code paths and tests without the
// dependencies behave as before.

// Settings of the login throttle.
const (
	LoginMaxFailuresSettingKey = "auth.login_max_failures"
	LoginLockMinutesSettingKey = "auth.login_lock_minutes"
	defaultLoginMaxFailures    = 5
	defaultLoginLockMinutes    = 15
)

// LoginLockedError is the answer to a sign-in of a locked identifier, the
// same for an account and for an address with none.
type LoginLockedError struct {
	RetryAfter  time.Duration
	LockMinutes int
}

func (e *LoginLockedError) Error() string {
	return fmt.Sprintf("login temporarily locked for %d minutes after too many failed attempts", e.LockMinutes)
}

// NormalizeLoginIdentifier is the throttle's key of a login identifier:
// trimmed and lower-cased (an address typed "An@X.vn" and "an@x.vn" is one
// identifier, as GetUserByEmail matches LOWER(email)).
func NormalizeLoginIdentifier(identifier string) string {
	return strings.ToLower(strings.TrimSpace(identifier))
}

// AuthSecurity records the security events of accounts.
type AuthSecurity struct {
	throttle      *loginThrottle
	audit         interfaces.AuditLogService
	notifications interfaces.UserNotificationRepository
	settings      interfaces.SystemSettingService
	now           func() time.Time
}

// NewAuthSecurity creates the recorder. rdb may be nil (in-process
// throttle: per backend instance and lost on restart).
func NewAuthSecurity(
	rdb *redis.Client,
	audit interfaces.AuditLogService,
	notifications interfaces.UserNotificationRepository,
	settings interfaces.SystemSettingService,
) *AuthSecurity {
	a := &AuthSecurity{audit: audit, notifications: notifications, settings: settings, now: time.Now}
	a.throttle = newLoginThrottle(rdb, func() time.Time { return a.now() })
	return a
}

func (a *AuthSecurity) loginLimits(ctx context.Context) (int, time.Duration) {
	maxFailures, minutes := int64(defaultLoginMaxFailures), int64(defaultLoginLockMinutes)
	if a.settings != nil {
		maxFailures = a.settings.GetInt(ctx, LoginMaxFailuresSettingKey, "", maxFailures)
		minutes = a.settings.GetInt(ctx, LoginLockMinutesSettingKey, "", minutes)
	}
	if maxFailures < 1 {
		maxFailures = defaultLoginMaxFailures
	}
	if minutes < 1 {
		minutes = defaultLoginLockMinutes
	}
	return int(maxFailures), time.Duration(minutes) * time.Minute
}

func lockMinutes(d time.Duration) int { return int((d + time.Minute - 1) / time.Minute) }

// CheckLogin refuses (LoginLockedError) a sign-in of a locked identifier.
// Called before any account lookup, so the answer does not depend on one.
func (a *AuthSecurity) CheckLogin(ctx context.Context, identifier string) error {
	if a == nil {
		return nil
	}
	_, lock := a.loginLimits(ctx)
	if left := a.throttle.lockedFor(ctx, NormalizeLoginIdentifier(identifier)); left > 0 {
		return &LoginLockedError{RetryAfter: left, LockMinutes: lockMinutes(lock)}
	}
	return nil
}

// LoginFailed counts a failed sign-in of identifier (user nil when no
// account has it) and returns a LoginLockedError when this failure locked
// it. reason: "password" or "two_factor" (audit only).
func (a *AuthSecurity) LoginFailed(ctx context.Context, identifier string, user *types.User, reason string) error {
	if a == nil {
		return nil
	}
	maxFailures, lock := a.loginLimits(ctx)
	locked := a.throttle.fail(ctx, NormalizeLoginIdentifier(identifier), maxFailures, lock)
	if user != nil {
		a.Audit(ctx, types.AuditActionAuthLoginFailed, user, types.AuditOutcomeFailed, map[string]any{"reason": reason})
	}
	if !locked {
		return nil
	}
	if user != nil {
		a.Audit(ctx, types.AuditActionAuthLoginLocked, user, types.AuditOutcomeDenied, map[string]any{
			"failures": maxFailures, "lock_minutes": lockMinutes(lock),
		})
		a.Notify(ctx, user, types.UserNotificationLoginLocked, lockMinutes(lock))
	}
	return &LoginLockedError{RetryAfter: lock, LockMinutes: lockMinutes(lock)}
}

// LoginSucceeded clears the identifier's failures and audits the sign-in.
func (a *AuthSecurity) LoginSucceeded(ctx context.Context, identifier string, user *types.User, method string) {
	if a == nil {
		return
	}
	if identifier != "" {
		a.throttle.reset(ctx, NormalizeLoginIdentifier(identifier))
	}
	a.Audit(ctx, types.AuditActionAuthLoginSucceeded, user, types.AuditOutcomeSuccess, map[string]any{"method": method})
}

// ClearLoginFailures lifts a lock and its count (a mailed password reset:
// the owner of the mailbox proved who they are).
func (a *AuthSecurity) ClearLoginFailures(ctx context.Context, identifier string) {
	if a == nil || identifier == "" {
		return
	}
	a.throttle.reset(ctx, NormalizeLoginIdentifier(identifier))
}

// Audit writes one account event (tenant 0: the SuperAdmin audit log) about
// user, from the request's device. The actor is the signed-in caller when
// there is one, else the account itself. Best effort.
func (a *AuthSecurity) Audit(ctx context.Context, action types.AuditAction, user *types.User, outcome types.AuditOutcome, details map[string]any) {
	if a == nil || a.audit == nil || user == nil {
		return
	}
	d := map[string]any{"target_email": user.Email, "target_username": user.Username}
	info := types.ClientInfoFromContext(ctx)
	if info.IP != "" {
		d["ip"] = info.IP
	}
	if info.UserAgent != "" {
		d["user_agent"] = info.UserAgent
	}
	for k, v := range details {
		d[k] = v
	}
	raw, _ := json.Marshal(d)
	actor, _ := types.UserIDFromContext(ctx)
	if actor == "" {
		actor = user.ID
	}
	if err := a.audit.Log(ctx, &types.AuditLog{
		TenantID:     0,
		ActorUserID:  actor,
		ActorRole:    "user",
		Action:       action,
		TargetType:   "user",
		TargetID:     user.ID,
		TargetUserID: user.ID,
		Outcome:      outcome,
		Details:      types.JSON(raw),
	}); err != nil {
		logger.Warnf(ctx, "[auth-security] audit %s for %s: %v", action, user.ID, err)
	}
}

// Notify writes a security notice of kind to the account owner. lockMin is
// the lock length of security_login_locked (0 otherwise). Best effort.
func (a *AuthSecurity) Notify(ctx context.Context, user *types.User, kind string, lockMin int) {
	if a == nil || a.notifications == nil || user == nil {
		return
	}
	now := a.now()
	payload := types.UserNotificationSecurityPayload{At: now, LockMinutes: lockMin}
	// a SuperAdmin reset comes from the admin's browser, not the owner's
	if kind != types.UserNotificationPasswordResetAdmin {
		info := types.ClientInfoFromContext(ctx)
		payload.IP, payload.UserAgent = info.IP, info.UserAgent
	}
	title, body := securityNoticeText(kind, payload)
	raw, _ := json.Marshal(payload)
	n := &types.UserNotification{
		ID:        uuid.NewString(),
		UserID:    user.ID,
		Kind:      kind,
		Title:     title,
		Body:      body,
		Payload:   types.JSON(raw),
		DedupeKey: fmt.Sprintf("%s:%s:%d", kind, user.ID, now.UnixNano()),
		CreatedAt: now,
	}
	if _, err := a.notifications.Create(ctx, n); err != nil {
		logger.Warnf(ctx, "[auth-security] notice %s for %s: %v", kind, user.ID, err)
	}
}

// securityNoticeText is the stored (Vietnamese) title and body of a
// security notice; the web app renders the kind in the reader's language.
func securityNoticeText(kind string, p types.UserNotificationSecurityPayload) (string, string) {
	at := formatDateTimeVN(p.At)
	from := ""
	if p.IP != "" {
		from = " (IP " + p.IP + ")"
	}
	const notYou = " Nếu không phải bạn, hãy đặt lại mật khẩu ngay."
	switch kind {
	case types.UserNotificationPasswordChanged:
		return "Mật khẩu đã được đổi",
			"Mật khẩu tài khoản của bạn đã được đổi lúc " + at + from + "; các thiết bị khác đã bị đăng xuất." + notYou
	case types.UserNotificationPasswordReset:
		return "Mật khẩu đã được đặt lại qua email",
			"Mật khẩu tài khoản của bạn đã được đặt lại qua liên kết trong email lúc " + at + from + "; mọi thiết bị đã bị đăng xuất." + notYou
	case types.UserNotificationPasswordResetAdmin:
		return "Quản trị viên đã đặt lại mật khẩu",
			"Quản trị viên hệ thống đã đặt lại mật khẩu tài khoản của bạn lúc " + at + "; mọi thiết bị đã bị đăng xuất. Hãy đổi sang mật khẩu của riêng bạn."
	case types.UserNotificationTwoFactorDisabled:
		return "Xác thực hai bước đã tắt",
			"Xác thực hai bước của tài khoản đã được tắt lúc " + at + from + ". Nếu không phải bạn, hãy đổi mật khẩu và bật lại xác thực hai bước."
	case types.UserNotificationLoginLocked:
		return "Đăng nhập bị tạm khoá",
			fmt.Sprintf("Đăng nhập vào tài khoản của bạn bị tạm khoá %d phút từ %s do nhập sai nhiều lần%s.", p.LockMinutes, at, from) + notYou
	}
	return "Cảnh báo bảo mật tài khoản", "Có thay đổi bảo mật trên tài khoản của bạn lúc " + at + from + "."
}

// ---- login throttle ----

const (
	loginThrottleKeyPrefix = "auth:login_throttle:"
	// loginThrottleMaxEntries bounds the in-process store against a spray
	// of random identifiers; expired entries are dropped past it.
	loginThrottleMaxEntries = 10000
)

// loginFailScript counts a failure and locks once max is reached:
// KEYS[1] = failure count, KEYS[2] = lock; ARGV[1] = max, ARGV[2] = lock ms
// (also how long failures are counted together). Returns 1 when locked now.
var loginFailScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[2]) end
if n >= tonumber(ARGV[1]) then
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
  redis.call('DEL', KEYS[1])
  return 1
end
return 0
`)

type loginThrottleEntry struct {
	failures    int
	windowEnds  time.Time
	lockedUntil time.Time
}

// loginThrottle keeps the failures and locks of login identifiers, in
// Redis when there is one (shared, survives restarts), else in process.
// Keys are hashes: the store never holds an address.
type loginThrottle struct {
	rdb     *redis.Client
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]*loginThrottleEntry
}

func newLoginThrottle(rdb *redis.Client, now func() time.Time) *loginThrottle {
	if now == nil {
		now = time.Now
	}
	return &loginThrottle{rdb: rdb, now: now, entries: map[string]*loginThrottleEntry{}}
}

func loginThrottleHash(identifier string) string {
	sum := sha256.Sum256([]byte(identifier))
	return hex.EncodeToString(sum[:16])
}

func redisFailKey(h string) string { return loginThrottleKeyPrefix + "fail:" + h }
func redisLockKey(h string) string { return loginThrottleKeyPrefix + "lock:" + h }

// lockedFor returns how long identifier stays locked (0: not locked).
func (t *loginThrottle) lockedFor(ctx context.Context, identifier string) time.Duration {
	h := loginThrottleHash(identifier)
	if t.rdb != nil {
		d, err := t.rdb.PTTL(ctx, redisLockKey(h)).Result()
		if err == nil {
			if d > 0 {
				return d
			}
			return 0
		}
		logger.Warnf(ctx, "[auth-security] login throttle (redis) unavailable, in-process: %v", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.entries[h]; e != nil {
		if left := e.lockedUntil.Sub(t.now()); left > 0 {
			return left
		}
	}
	return 0
}

// fail counts one failure; true when it locked the identifier.
func (t *loginThrottle) fail(ctx context.Context, identifier string, maxFailures int, lock time.Duration) bool {
	h := loginThrottleHash(identifier)
	if t.rdb != nil {
		n, err := loginFailScript.Run(ctx, t.rdb, []string{redisFailKey(h), redisLockKey(h)}, maxFailures, lock.Milliseconds()).Int()
		if err == nil {
			return n == 1
		}
		logger.Warnf(ctx, "[auth-security] login throttle (redis) unavailable, in-process: %v", err)
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.entries) >= loginThrottleMaxEntries {
		t.pruneLocked(now)
	}
	e := t.entries[h]
	if e == nil || (!now.Before(e.windowEnds) && !now.Before(e.lockedUntil)) {
		e = &loginThrottleEntry{windowEnds: now.Add(lock)}
		t.entries[h] = e
	}
	e.failures++
	if e.failures >= maxFailures {
		e.failures = 0
		e.lockedUntil = now.Add(lock)
		e.windowEnds = e.lockedUntil
		return true
	}
	return false
}

// reset forgets the identifier's failures and lock.
func (t *loginThrottle) reset(ctx context.Context, identifier string) {
	h := loginThrottleHash(identifier)
	if t.rdb != nil {
		if err := t.rdb.Del(ctx, redisFailKey(h), redisLockKey(h)).Err(); err != nil {
			logger.Warnf(ctx, "[auth-security] login throttle reset (redis): %v", err)
		}
	}
	t.mu.Lock()
	delete(t.entries, h)
	t.mu.Unlock()
}

func (t *loginThrottle) pruneLocked(now time.Time) {
	for k, e := range t.entries {
		if !now.Before(e.windowEnds) && !now.Before(e.lockedUntil) {
			delete(t.entries, k)
		}
	}
}
