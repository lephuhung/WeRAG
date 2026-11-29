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
//   - the login throttle. Every sign-in attempt is counted before its
//     password is checked (so a parallel burst cannot slip guesses past the
//     limit) under two keys of the normalised login identifier — whether or
//     not an account has it, so the answers never tell which addresses
//     exist:
//     the identifier from the client's network (IP, IPv6 /64):
//     auth.login_max_failures (5) failures in auth.login_lock_minutes (15)
//     lock that pair for as long; a stranger elsewhere therefore cannot
//     lock the owner out (one address may still be a whole office behind
//     NAT);
//     the identifier from anywhere: auth.login_max_failures_account (50)
//     failures in the same window lock it everywhere, against guessing
//     spread over many addresses.
//     A successful sign-in clears its counters, a mailed or SuperAdmin
//     password reset every counter and lock of the identifier; an attempt
//     that ends neither way (unconfirmed address, disabled account, first
//     step of two-factor) gives its slot back.
//   - the audit rows of account events (types.AuditActionAuth*, tenant 0);
//   - the in-app security notices of the account owner (never email: the
//     product sends user notices in the app).
//
// Every method is nil-safe, so code paths and tests without the
// dependencies behave as before.

// Settings of the login throttle.
const (
	LoginMaxFailuresSettingKey        = "auth.login_max_failures"
	LoginMaxFailuresAccountSettingKey = "auth.login_max_failures_account"
	LoginLockMinutesSettingKey        = "auth.login_lock_minutes"
	defaultLoginMaxFailures           = 5
	defaultLoginMaxFailuresAccount    = 50
	defaultLoginLockMinutes           = 15
)

// LoginLockedError is the answer to a sign-in of a locked identifier, the
// same for an account and for an address with none. RetryAfter is the time
// left; LockMinutes is it rounded up.
type LoginLockedError struct {
	RetryAfter  time.Duration
	LockMinutes int
}

func newLoginLockedError(left time.Duration) *LoginLockedError {
	if left < time.Second {
		left = time.Second
	}
	return &LoginLockedError{RetryAfter: left, LockMinutes: lockMinutes(left)}
}

// LoginBusyError: the identifier's budget is held by attempts still being
// checked (a double submit), nothing is locked: retry in a moment.
type LoginBusyError struct {
	RetryAfter time.Duration
}

// loginBusyRetry is how long a refused double submit is told to wait.
const loginBusyRetry = 3 * time.Second

func (e *LoginBusyError) Error() string {
	return "another sign-in attempt is still being checked; please retry in a moment"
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

// loginLimits are the throttle's budgets: per (identifier, network), per
// identifier, and the window = lock length.
type loginLimits struct {
	pairMax, accountMax int
	lock                time.Duration
}

func (a *AuthSecurity) loginLimits(ctx context.Context) loginLimits {
	pair, account, minutes := int64(defaultLoginMaxFailures), int64(defaultLoginMaxFailuresAccount), int64(defaultLoginLockMinutes)
	if a.settings != nil {
		pair = a.settings.GetInt(ctx, LoginMaxFailuresSettingKey, "", pair)
		account = a.settings.GetInt(ctx, LoginMaxFailuresAccountSettingKey, "", account)
		minutes = a.settings.GetInt(ctx, LoginLockMinutesSettingKey, "", minutes)
	}
	if pair < 1 {
		pair = defaultLoginMaxFailures
	}
	if account < pair {
		account = pair
	}
	if minutes < 1 {
		minutes = defaultLoginLockMinutes
	}
	return loginLimits{pairMax: int(pair), accountMax: int(account), lock: time.Duration(minutes) * time.Minute}
}

func lockMinutes(d time.Duration) int { return int((d + time.Minute - 1) / time.Minute) }

// LoginAttempt is one sign-in attempt holding its throttle slot; end it
// with exactly one of Failed, Succeeded or Release (Release after another
// is a no-op, so `defer attempt.Release(ctx)` is safe). A nil attempt (no
// AuthSecurity) does nothing.
type LoginAttempt struct {
	a       *AuthSecurity
	keys    throttleKeys
	limits  loginLimits
	settled bool
}

// BeginLogin reserves a slot for a sign-in of identifier from the
// request's network, or refuses it: LoginLockedError when the identifier
// is locked there or everywhere, LoginBusyError when its budget is only
// held by attempts still in flight. Called before any account lookup, so the answer does not depend
// on one.
func (a *AuthSecurity) BeginLogin(ctx context.Context, identifier string) (*LoginAttempt, error) {
	if a == nil {
		return nil, nil
	}
	limits := a.loginLimits(ctx)
	keys := newThrottleKeys(NormalizeLoginIdentifier(identifier), types.NetworkKey(types.ClientInfoFromContext(ctx).IP))
	left, busy := a.throttle.reserve(ctx, keys, limits)
	if busy {
		return nil, &LoginBusyError{RetryAfter: loginBusyRetry}
	}
	if left > 0 {
		return nil, newLoginLockedError(left)
	}
	return &LoginAttempt{a: a, keys: keys, limits: limits}, nil
}

// Failed ends the attempt as a failure (user nil when no account has the
// identifier; reason "password" or "two_factor", audit only) and returns a
// LoginLockedError when this failure locked the identifier.
func (t *LoginAttempt) Failed(ctx context.Context, user *types.User, reason string) error {
	if t == nil || t.settled {
		return nil
	}
	t.settled = true
	a := t.a
	locked := a.throttle.failed(ctx, t.keys, t.limits)
	if user != nil {
		a.Audit(ctx, types.AuditActionAuthLoginFailed, user, types.AuditOutcomeFailed, map[string]any{"reason": reason})
	}
	if !locked.ip && !locked.account {
		return nil
	}
	if user != nil {
		// one row per scope locked (both when the failure reached both
		// budgets); one notice (deduplicated per hour anyway)
		for _, sc := range []struct {
			on       bool
			scope    string
			failures int
		}{{locked.ip, lockScopeIP, t.limits.pairMax}, {locked.account, lockScopeAccount, t.limits.accountMax}} {
			if sc.on {
				a.Audit(ctx, types.AuditActionAuthLoginLocked, user, types.AuditOutcomeDenied, map[string]any{
					"scope": sc.scope, "failures": sc.failures, "lock_minutes": lockMinutes(t.limits.lock),
				})
			}
		}
		a.Notify(ctx, user, types.UserNotificationLoginLocked, lockMinutes(t.limits.lock))
	}
	return newLoginLockedError(t.limits.lock)
}

// Succeeded ends the attempt as a sign-in: its counters are cleared and
// the sign-in audited.
func (t *LoginAttempt) Succeeded(ctx context.Context, user *types.User, method string) {
	if t == nil || t.settled {
		return
	}
	t.settled = true
	t.a.throttle.succeeded(ctx, t.keys)
	t.a.Audit(ctx, types.AuditActionAuthLoginSucceeded, user, types.AuditOutcomeSuccess, map[string]any{"method": method})
}

// Release gives the slot back: the attempt ended neither way.
func (t *LoginAttempt) Release(ctx context.Context) {
	if t == nil || t.settled {
		return
	}
	t.settled = true
	t.a.throttle.release(ctx, t.keys)
}

// LoginSucceeded audits a sign-in that did not go through the password
// form (OIDC, browser device login).
func (a *AuthSecurity) LoginSucceeded(ctx context.Context, user *types.User, method string) {
	if a == nil {
		return
	}
	a.Audit(ctx, types.AuditActionAuthLoginSucceeded, user, types.AuditOutcomeSuccess, map[string]any{"method": method})
}

// ClearLoginFailures lifts every lock and count of the identifier, from
// every network (a mailed or SuperAdmin password reset).
func (a *AuthSecurity) ClearLoginFailures(ctx context.Context, identifier string) {
	if a == nil || strings.TrimSpace(identifier) == "" {
		return
	}
	a.throttle.clearIdentifier(ctx, NormalizeLoginIdentifier(identifier))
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
		DedupeKey: securityNoticeKey(kind, user.ID, now),
		CreatedAt: now,
	}
	if _, err := a.notifications.Create(ctx, n); err != nil {
		logger.Warnf(ctx, "[auth-security] notice %s for %s: %v", kind, user.ID, err)
	}
}

// securityNoticeKey is unique per event, except the sign-in lock: at most
// one notice per account and clock hour, however many networks or rounds
// lock it (a guessing attack must not flood the owner's bell).
func securityNoticeKey(kind, userID string, now time.Time) string {
	if kind == types.UserNotificationLoginLocked {
		return fmt.Sprintf("%s:%s:h%d", kind, userID, now.Unix()/3600)
	}
	return fmt.Sprintf("%s:%s:%d", kind, userID, now.UnixNano())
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
	// of random identifiers; idle entries are dropped past it.
	loginThrottleMaxEntries = 20000
	lockScopeIP             = "ip"
	lockScopeAccount        = "account"
)

// throttleKeys are the two counters of an attempt: the identifier from one
// network (pair) and the identifier from anywhere (account). Both are
// hashes: the store never holds an address.
type throttleKeys struct {
	id, pair, account string
}

func throttleHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

func newThrottleKeys(identifier, network string) throttleKeys {
	id := throttleHash(identifier)
	return throttleKeys{id: id, pair: id + ":p:" + throttleHash(network)[:16], account: id + ":a"}
}

// redisKeys: pair count, pair lock, account count, account lock, and the
// set of the identifier's pair keys (what a reset deletes).
func (k throttleKeys) redisKeys() []string {
	p := loginThrottleKeyPrefix
	return []string{p + k.pair + ":n", p + k.pair + ":lock", p + k.account + ":n", p + k.account + ":lock", p + k.id + ":pairs"}
}

// loginReserveScript: refuse while either key is locked (returns the lock's
// ms left); else count the attempt in both and, when that passes either
// budget (attempts in flight hold it), take it back and refuse with -1
// (busy, nothing locked). 0 = reserved; the pair's keys join the
// identifier's set (KEYS[5]) for a reset, kept twice the window (a lock
// set at the end of the window outlives it by a window).
// KEYS: pair n, pair lock, account n, account lock, pair set; ARGV: pair
// max, account max, window ms.
var loginReserveScript = redis.NewScript(`
local t = redis.call('PTTL', KEYS[2])
if t > 0 then return t end
t = redis.call('PTTL', KEYS[4])
if t > 0 then return t end
local p = redis.call('INCR', KEYS[1])
if p == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[3]) end
local a = redis.call('INCR', KEYS[3])
if a == 1 then redis.call('PEXPIRE', KEYS[3], ARGV[3]) end
if p > tonumber(ARGV[1]) or a > tonumber(ARGV[2]) then
  redis.call('DECR', KEYS[1])
  redis.call('DECR', KEYS[3])
  return -1
end
redis.call('SADD', KEYS[5], KEYS[1], KEYS[2])
redis.call('PEXPIRE', KEYS[5], tonumber(ARGV[3]) * 2)
return 0
`)

// loginFailedScript: the attempt failed (its count stays); lock the pair
// and/or the account when its count reached the budget. Returns a bit
// mask: 1 = pair locked, 2 = account locked.
// KEYS as above; ARGV: pair max, account max, lock ms.
var loginFailedScript = redis.NewScript(`
local r = 0
local p = tonumber(redis.call('GET', KEYS[1]) or '0')
if p >= tonumber(ARGV[1]) then
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[3])
  redis.call('DEL', KEYS[1])
  r = r + 1
end
local a = tonumber(redis.call('GET', KEYS[3]) or '0')
if a >= tonumber(ARGV[2]) then
  redis.call('SET', KEYS[4], '1', 'PX', ARGV[3])
  redis.call('DEL', KEYS[3])
  r = r + 2
end
return r
`)

// loginReleaseScript gives an attempt's slot back in both counters.
var loginReleaseScript = redis.NewScript(`
for i = 1, 2 do
  local k = KEYS[i * 2 - 1]
  if tonumber(redis.call('GET', k) or '0') > 0 then redis.call('DECR', k) end
end
return 0
`)

type throttleCounter struct {
	n           int
	windowEnds  time.Time
	lockedUntil time.Time
}

func (c *throttleCounter) idle(now time.Time) bool {
	return !now.Before(c.windowEnds) && !now.Before(c.lockedUntil)
}

// loginThrottle keeps the counters and locks, in Redis when there is one
// (shared, survives restarts), else in process. A Redis error falls back
// to the in-process store for that call.
type loginThrottle struct {
	rdb      *redis.Client
	now      func() time.Time
	mu       sync.Mutex
	counters map[string]*throttleCounter
}

func newLoginThrottle(rdb *redis.Client, now func() time.Time) *loginThrottle {
	if now == nil {
		now = time.Now
	}
	return &loginThrottle{rdb: rdb, now: now, counters: map[string]*throttleCounter{}}
}

func (t *loginThrottle) redisFailed(ctx context.Context, op string, err error) {
	logger.Warnf(ctx, "[auth-security] login throttle %s (redis) failed, in-process: %v", op, err)
}

// counterLocked returns key's live counter (a new window when idle).
// t.mu must be held.
func (t *loginThrottle) counterLocked(key string, now time.Time, window time.Duration) *throttleCounter {
	c := t.counters[key]
	if c == nil || c.idle(now) {
		if c == nil && len(t.counters) >= loginThrottleMaxEntries {
			for k, old := range t.counters {
				if old.idle(now) {
					delete(t.counters, k)
				}
			}
		}
		c = &throttleCounter{windowEnds: now.Add(window)}
		t.counters[key] = c
	}
	return c
}

// throttleLocks says which scopes a failure locked.
type throttleLocks struct{ ip, account bool }

// reserve counts an attempt. Refused: left > 0 (locked for that long) or
// busy (the budget is held by attempts in flight, nothing locked).
func (t *loginThrottle) reserve(ctx context.Context, k throttleKeys, l loginLimits) (left time.Duration, busy bool) {
	if t.rdb != nil {
		ms, err := loginReserveScript.Run(ctx, t.rdb, k.redisKeys(), l.pairMax, l.accountMax, l.lock.Milliseconds()).Int64()
		if err == nil {
			if ms < 0 {
				return 0, true
			}
			return time.Duration(ms) * time.Millisecond, false
		}
		t.redisFailed(ctx, "reserve", err)
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	pair := t.counterLocked(k.pair, now, l.lock)
	account := t.counterLocked(k.account, now, l.lock)
	for _, c := range []*throttleCounter{pair, account} {
		if left := c.lockedUntil.Sub(now); left > 0 {
			return left, false
		}
	}
	if pair.n >= l.pairMax || account.n >= l.accountMax {
		return 0, true
	}
	pair.n++
	account.n++
	return 0, false
}

// failed keeps the failed attempt counted and locks each scope whose
// budget it reached.
func (t *loginThrottle) failed(ctx context.Context, k throttleKeys, l loginLimits) throttleLocks {
	if t.rdb != nil {
		n, err := loginFailedScript.Run(ctx, t.rdb, k.redisKeys()[:4], l.pairMax, l.accountMax, l.lock.Milliseconds()).Int()
		if err == nil {
			return throttleLocks{ip: n&1 != 0, account: n&2 != 0}
		}
		t.redisFailed(ctx, "failed", err)
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	pair := t.counterLocked(k.pair, now, l.lock)
	account := t.counterLocked(k.account, now, l.lock)
	lock := func(c *throttleCounter) {
		c.n = 0
		c.lockedUntil = now.Add(l.lock)
		c.windowEnds = c.lockedUntil
	}
	var out throttleLocks
	if pair.n >= l.pairMax {
		lock(pair)
		out.ip = true
	}
	if account.n >= l.accountMax {
		lock(account)
		out.account = true
	}
	return out
}

// release gives a slot back.
func (t *loginThrottle) release(ctx context.Context, k throttleKeys) {
	if t.rdb != nil {
		keys := k.redisKeys()
		if err := loginReleaseScript.Run(ctx, t.rdb, []string{keys[0], keys[1], keys[2]}).Err(); err == nil {
			return
		} else {
			t.redisFailed(ctx, "release", err)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, key := range []string{k.pair, k.account} {
		if c := t.counters[key]; c != nil && c.n > 0 {
			c.n--
		}
	}
}

// succeeded clears the pair (count and lock) and the account count.
func (t *loginThrottle) succeeded(ctx context.Context, k throttleKeys) {
	if t.rdb != nil {
		keys := k.redisKeys()
		if err := t.rdb.Del(ctx, keys[0], keys[1], keys[2]).Err(); err != nil {
			t.redisFailed(ctx, "clear", err)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.counters, k.pair)
	if c := t.counters[k.account]; c != nil {
		c.n = 0
	}
}

// clearIdentifier removes every counter and lock of the identifier, from
// every network.
func (t *loginThrottle) clearIdentifier(ctx context.Context, identifier string) {
	id := throttleHash(identifier)
	if t.rdb != nil {
		// the pair keys the identifier's reservations recorded, its
		// account keys and the set itself: no keyspace scan
		p := loginThrottleKeyPrefix
		set := p + id + ":pairs"
		keys, err := t.rdb.SMembers(ctx, set).Result()
		if err != nil {
			t.redisFailed(ctx, "pairs", err)
		}
		keys = append(keys, p+id+":a:n", p+id+":a:lock", set)
		if err := t.rdb.Del(ctx, keys...).Err(); err != nil {
			t.redisFailed(ctx, "clear", err)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for key := range t.counters {
		if strings.HasPrefix(key, id+":") {
			delete(t.counters, key)
		}
	}
}
