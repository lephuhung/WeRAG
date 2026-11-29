package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// captureAudit keeps the audit rows written.
type captureAudit struct {
	interfaces.AuditLogService
	mu   sync.Mutex
	rows []*types.AuditLog
}

func (a *captureAudit) Log(_ context.Context, e *types.AuditLog) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows = append(a.rows, e)
	return nil
}

func (a *captureAudit) actions() []types.AuditAction {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]types.AuditAction, 0, len(a.rows))
	for _, r := range a.rows {
		out = append(out, r.Action)
	}
	return out
}

type securityFixture struct {
	db     *gorm.DB
	svc    *userService
	sec    *AuthSecurity
	audit  *captureAudit
	notifs interfaces.UserNotificationRepository
	clock  time.Time
}

func (f *securityFixture) advance(d time.Duration) { f.clock = f.clock.Add(d) }

func newSecurityFixture(t *testing.T, name string) *securityFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.AuthToken{}, &types.UserNotification{}))
	hash, _ := bcrypt.GenerateFromPassword([]byte("Passw0rd!"), bcrypt.MinCost)
	now := time.Now()
	for _, u := range []*types.User{
		{ID: "u1", Username: "an", Email: "an@example.com", PasswordHash: string(hash), IsActive: true, EmailVerifiedAt: &now},
		{ID: "u2", Username: "binh", Email: "binh@example.com", PasswordHash: string(hash), IsActive: true, EmailVerifiedAt: &now},
		{ID: "u3", Username: "off", Email: "off@example.com", PasswordHash: string(hash), IsActive: true, EmailVerifiedAt: &now},
	} {
		require.NoError(t, db.Omit("tenant_id").Create(u).Error)
	}
	// gorm skips a false bool on insert (default true): disable u3 afterwards
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", "u3").Update("is_active", false).Error)
	f := &securityFixture{db: db, audit: &captureAudit{}, notifs: repository.NewUserNotificationRepository(db), clock: now}
	f.sec = NewAuthSecurity(nil, f.audit, f.notifs, nil)
	f.sec.now = func() time.Time { return f.clock }
	f.svc = &userService{
		userRepo:         repository.NewUserRepository(db),
		tokenRepo:        repository.NewAuthTokenRepository(db),
		systemSettingSvc: &mailSettings{values: map[string]any{}},
		security:         f.sec,
	}
	return f
}

func (f *securityFixture) kinds(t *testing.T, userID string) []string {
	t.Helper()
	rows, err := f.notifs.List(context.Background(), userID, false, nil, 50)
	require.NoError(t, err)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Kind)
	}
	return out
}

// An address without an account, an active account and a disabled account
// get exactly the same answers, attempt by attempt: invalid ×4, locked on
// the 5th, locked again even with the right password.
func TestLoginThrottleSameForUnknownActiveAndDisabled(t *testing.T) {
	f := newSecurityFixture(t, "throttle_same")
	ctx := context.Background()
	type step struct {
		message string
		locked  int // lock minutes, 0 = not locked
	}
	run := func(email string) []step {
		var out []step
		for i := 0; i < 6; i++ {
			pw := "wrong-pass"
			if i == 5 {
				pw = "Passw0rd!"
			}
			resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: email, Password: pw})
			var lock *LoginLockedError
			switch {
			case errors.As(err, &lock):
				out = append(out, step{locked: lock.LockMinutes})
			case err != nil:
				t.Fatalf("%s attempt %d: %v", email, i, err)
			default:
				out = append(out, step{message: resp.Message})
			}
		}
		return out
	}
	unknown := run("nobody@example.com")
	known := run("An@Example.com ")
	disabled := run("off@example.com")
	require.Equal(t, unknown, known)
	require.Equal(t, unknown, disabled)
	require.Equal(t, step{message: "Invalid email or password"}, unknown[0])
	require.Equal(t, step{locked: 15}, unknown[4])
	require.Equal(t, step{locked: 15}, unknown[5])

	// the owner of the real account is told once; audit has its failures
	require.Equal(t, []string{types.UserNotificationLoginLocked}, f.kinds(t, "u1"))
	var failed, locked int
	for _, r := range f.audit.rows {
		require.Equal(t, uint64(0), r.TenantID)
		require.NotEqual(t, "", r.TargetUserID, "no row for an address without account")
		require.NotContains(t, string(r.Details), "wrong-pass")
		switch r.Action {
		case types.AuditActionAuthLoginFailed:
			failed++
		case types.AuditActionAuthLoginLocked:
			locked++
		}
	}
	require.Equal(t, 10, failed) // 5 + 5 (active, disabled)
	require.Equal(t, 2, locked)

	// 15 minutes later the lock is over and failures count from zero
	f.advance(15*time.Minute + time.Second)
	for i := 0; i < 4; i++ {
		resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "nobody@example.com", Password: "x"})
		require.NoError(t, err)
		require.Equal(t, "Invalid email or password", resp.Message)
	}
}

// The disabled state shows only after the right password.
func TestLoginDisabledOnlyAfterRightPassword(t *testing.T) {
	f := newSecurityFixture(t, "login_disabled_order")
	ctx := context.Background()
	resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "off@example.com", Password: "wrong-pass"})
	require.NoError(t, err)
	require.Equal(t, "Invalid email or password", resp.Message)
	resp, err = f.svc.Login(ctx, &types.LoginRequest{Email: "off@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.Equal(t, ErrUserDisabled.Error(), resp.Message)
	require.Empty(t, resp.Token)
}

// A successful sign-in clears the count; it records the device.
func TestLoginSuccessResetsFailuresAndRecordsDevice(t *testing.T) {
	f := newSecurityFixture(t, "login_success_reset")
	ctx := types.WithClientInfo(context.Background(), types.ClientInfo{UserAgent: "Mozilla/5.0 Firefox/140.0", IP: "203.0.113.7"})
	for i := 0; i < 4; i++ {
		_, err := f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
		require.NoError(t, err)
	}
	resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Message)
	for i := 0; i < 4; i++ {
		_, err := f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
		require.NoError(t, err, "attempt %d after a success must not lock", i)
	}
	var rows []types.AuthToken
	require.NoError(t, f.db.Where("user_id = ?", "u1").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, rows[0].SessionID, rows[1].SessionID)
	require.NotEmpty(t, rows[0].SessionID)
	require.Equal(t, "203.0.113.7", rows[0].IPAddress)
	require.Equal(t, "Mozilla/5.0 Firefox/140.0", rows[0].UserAgent)
	require.Contains(t, f.audit.actions(), types.AuditActionAuthLoginSucceeded)
}

// A wrong two-factor code counts like a wrong password; the first step
// without a code does not.
func TestLoginWrongTwoFactorCodeCounts(t *testing.T) {
	f := newSecurityFixture(t, "login_2fa_count")
	ctx := context.Background()
	secret, err := generateTOTPSecret()
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "u2").Updates(map[string]any{"two_factor_enabled": true, "totp_secret": secret}).Error)
	for i := 0; i < 10; i++ {
		resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!"})
		require.NoError(t, err)
		require.True(t, resp.TwoFactorRequired)
	}
	for i := 0; i < 4; i++ {
		resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!", TwoFactorCode: "000000x"})
		require.NoError(t, err)
		require.True(t, resp.TwoFactorRequired)
	}
	_, err = f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!", TwoFactorCode: "000000x"})
	var lock *LoginLockedError
	require.ErrorAs(t, err, &lock)
}

var testLimits = loginLimits{pairMax: 5, accountMax: 12, lock: 15 * time.Minute}

// reserveState is a reservation's outcome in one word: "ok", "busy" or
// "locked".
func reserveState(th *loginThrottle, k throttleKeys) string {
	left, busy := th.reserve(context.Background(), k, testLimits)
	switch {
	case busy:
		return "busy"
	case left > 0:
		return "locked"
	}
	return "ok"
}

func lockLeft(t *testing.T, th *loginThrottle, k throttleKeys) time.Duration {
	t.Helper()
	left, busy := th.reserve(context.Background(), k, testLimits)
	require.False(t, busy)
	return left
}

// The in-process store: attempts are reserved before they are judged,
// failures expire with the window, the lock ends on time, a clear removes
// everything.
func TestLoginThrottleMemoryTiming(t *testing.T) {
	clock := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	th := newLoginThrottle(nil, func() time.Time { return clock })
	ctx := context.Background()
	k := newThrottleKeys("a", "10.0.0.1")
	fail := func() throttleLocks {
		require.Equal(t, "ok", reserveState(th, k))
		return th.failed(ctx, k, testLimits)
	}
	for i := 0; i < 4; i++ {
		require.Equal(t, throttleLocks{}, fail())
	}
	clock = clock.Add(16 * time.Minute) // the 4 failures are forgotten
	for i := 0; i < 4; i++ {
		require.Equal(t, throttleLocks{}, fail())
	}
	require.Equal(t, throttleLocks{ip: true}, fail())
	require.Equal(t, 15*time.Minute, lockLeft(t, th, k))
	require.Equal(t, "ok", reserveState(th, newThrottleKeys("b", "10.0.0.1")))
	clock = clock.Add(10 * time.Minute)
	require.Equal(t, 5*time.Minute, lockLeft(t, th, k))
	clock = clock.Add(5 * time.Minute)
	require.Equal(t, throttleLocks{}, fail(), "a new window starts after the lock")
	th.clearIdentifier(ctx, "a")
	for key := range th.counters {
		require.False(t, strings.HasPrefix(key, k.id+":"))
	}
}

// Attempts in flight hold the budget: a parallel burst gets at most
// pairMax verifications, the rest are told "busy" (nothing is locked); a
// released slot is free again.
func TestLoginThrottleReservesBeforeVerifying(t *testing.T) {
	th := newLoginThrottle(nil, nil)
	ctx := context.Background()
	k := newThrottleKeys("a", "10.0.0.1")
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted, busy := 0, 0
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := reserveState(th, k)
			mu.Lock()
			defer mu.Unlock()
			switch st {
			case "ok":
				granted++
			case "busy":
				busy++
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 5, granted)
	require.Equal(t, 35, busy)
	th.release(ctx, k)
	require.Equal(t, "ok", reserveState(th, k))
	th.succeeded(ctx, k)
	for i := 0; i < 5; i++ {
		require.Equal(t, "ok", reserveState(th, k), "a success frees the pair")
	}
}

// The Redis store behaves the same, keeps no address in its keys, and a
// reset deletes the identifier's keys through its pair set (no scan).
func TestLoginThrottleRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	th := newLoginThrottle(rdb, nil)
	ctx := context.Background()
	k := newThrottleKeys("an@example.com", "10.0.0.1")
	other := newThrottleKeys("an@example.com", "10.0.0.2")
	for i := 0; i < 5; i++ {
		require.Equal(t, "ok", reserveState(th, k))
	}
	require.Equal(t, "busy", reserveState(th, k), "in-flight attempts hold the budget")
	for i := 0; i < 5; i++ {
		th.release(ctx, k)
	}
	for i := 0; i < 4; i++ {
		require.Equal(t, "ok", reserveState(th, k))
		require.Equal(t, throttleLocks{}, th.failed(ctx, k, testLimits))
	}
	require.Equal(t, "ok", reserveState(th, k))
	require.Equal(t, throttleLocks{ip: true}, th.failed(ctx, k, testLimits))
	require.Greater(t, lockLeft(t, th, k), 14*time.Minute)
	require.Equal(t, "ok", reserveState(th, other), "another network is not locked")
	th.release(ctx, other)
	for _, key := range mr.Keys() {
		require.NotContains(t, key, "example")
		require.NotContains(t, key, "10.0.0")
	}
	mr.FastForward(15*time.Minute + time.Second)
	require.Equal(t, "ok", reserveState(th, k))
	// lock a pair again, then reset: every key of the identifier goes
	for i := 0; i < 4; i++ {
		require.Equal(t, throttleLocks{}, th.failed(ctx, k, testLimits))
		require.Equal(t, "ok", reserveState(th, k))
	}
	require.Equal(t, throttleLocks{ip: true}, th.failed(ctx, k, testLimits))
	th.clearIdentifier(ctx, "an@example.com")
	require.Empty(t, mr.Keys())
	require.Equal(t, "ok", reserveState(th, k))
	th.release(ctx, k)

	// the account ceiling locks every network
	for i := 0; i < 12; i++ {
		kk := newThrottleKeys("an@example.com", fmt.Sprintf("10.1.0.%d", i))
		require.Equal(t, "ok", reserveState(th, kk), "attempt %d", i)
		got := th.failed(ctx, kk, testLimits)
		if i < 11 {
			require.Equal(t, throttleLocks{}, got)
		} else {
			require.Equal(t, throttleLocks{account: true}, got)
		}
	}
	require.Equal(t, "locked", reserveState(th, newThrottleKeys("an@example.com", "192.0.2.1")))
}

// A failure that reaches both budgets locks both scopes, audited per scope.
func TestLoginFailureLocksBothScopes(t *testing.T) {
	f := newSecurityFixture(t, "lock_both_scopes")
	settings := &mailSettings{values: map[string]any{LoginMaxFailuresAccountSettingKey: int64(5)}}
	f.svc.systemSettingSvc, f.sec.settings = settings, settings
	ctx := ipCtx("198.51.100.1")
	var err error
	for i := 0; i < 5; i++ {
		_, err = f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	}
	var lock *LoginLockedError
	require.ErrorAs(t, err, &lock)
	_, err = f.svc.Login(ipCtx("203.0.113.1"), &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.ErrorAs(t, err, &lock, "the account lock holds on every network")
	var scopes []string
	for _, r := range f.audit.rows {
		if r.Action == types.AuditActionAuthLoginLocked {
			var d map[string]any
			require.NoError(t, json.Unmarshal(r.Details, &d))
			scopes = append(scopes, d["scope"].(string))
		}
	}
	require.ElementsMatch(t, []string{lockScopeIP, lockScopeAccount}, scopes)
	require.Equal(t, []string{types.UserNotificationLoginLocked}, f.kinds(t, "u1"))
}

// A second submit while the first is still checked, with 4 failures
// counted, is told "busy", not "locked".
func TestLoginDoubleSubmitIsBusyNotLocked(t *testing.T) {
	f := newSecurityFixture(t, "login_busy")
	ctx := ipCtx("198.51.100.1")
	for i := 0; i < 4; i++ {
		_, _ = f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	}
	inFlight, err := f.sec.BeginLogin(ctx, "an@example.com")
	require.NoError(t, err)
	_, err = f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	var busy *LoginBusyError
	require.ErrorAs(t, err, &busy)
	var lock *LoginLockedError
	require.False(t, errors.As(err, &lock))
	inFlight.Release(ctx)
	resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

// flakyRotateRepo fails the rotation's transaction while fail is set.
type flakyRotateRepo struct {
	interfaces.AuthTokenRepository
	fail bool
}

func (r *flakyRotateRepo) RotateRefreshToken(ctx context.Context, oldID string, rows ...*types.AuthToken) (bool, error) {
	if r.fail {
		return false, errors.New("db blip")
	}
	return r.AuthTokenRepository.RotateRefreshToken(ctx, oldID, rows...)
}

// A refresh whose new pair cannot be stored leaves the old refresh token
// usable: a transient error does not sign the device out.
func TestRefreshKeepsOldTokenWhenMintFails(t *testing.T) {
	f := newSecurityFixture(t, "refresh_mint_fails")
	_, refresh := mint(t, f, "u1", "Firefox", "10.0.0.1")
	flaky := &flakyRotateRepo{AuthTokenRepository: f.svc.tokenRepo, fail: true}
	f.svc.tokenRepo = flaky
	ctx := context.Background()
	_, _, err := f.svc.RefreshToken(ctx, refresh)
	require.Error(t, err)
	var old types.AuthToken
	require.NoError(t, f.db.Where("token = ?", refresh).First(&old).Error)
	require.False(t, old.IsRevoked, "the failed rotation left the old token live")
	flaky.fail = false
	_, newRefresh, err := f.svc.RefreshToken(ctx, refresh)
	require.NoError(t, err, "the old refresh token still works")
	_, _, err = f.svc.RefreshToken(ctx, newRefresh)
	require.NoError(t, err)
}

func ipCtx(ip string) context.Context {
	return types.WithClientInfo(context.Background(), types.ClientInfo{IP: ip, UserAgent: "test"})
}

// A stranger locks the address only from their own network: the owner
// elsewhere signs in. Many networks together hit the account ceiling,
// which locks everywhere; the owner hears of it once an hour.
func TestLoginLockPerNetworkAndAccountCeiling(t *testing.T) {
	f := newSecurityFixture(t, "lock_per_network")
	f.svc.systemSettingSvc = &mailSettings{values: map[string]any{LoginMaxFailuresAccountSettingKey: int64(10)}}
	f.sec.settings = f.svc.systemSettingSvc
	attacker := ipCtx("198.51.100.1")
	for i := 0; i < 5; i++ {
		_, _ = f.svc.Login(attacker, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	}
	_, err := f.svc.Login(attacker, &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	var lock *LoginLockedError
	require.ErrorAs(t, err, &lock)
	resp, err := f.svc.Login(ipCtx("203.0.113.9"), &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.True(t, resp.Success, "the owner's network is not locked")

	// a second network locks too: still one notice this hour
	for i := 0; i < 4; i++ {
		_, _ = f.svc.Login(ipCtx("198.51.100.2"), &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	}
	_, err = f.svc.Login(ipCtx("198.51.100.2"), &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	require.ErrorAs(t, err, &lock)
	require.Equal(t, []string{types.UserNotificationLoginLocked}, f.kinds(t, "u1"))

	// spread guessing: 10 failures in all lock the address everywhere
	for i := 0; i < 10; i++ {
		_, err = f.svc.Login(ipCtx(fmt.Sprintf("192.0.2.%d", i)), &types.LoginRequest{Email: "binh@example.com", Password: "nope"})
		if i < 9 {
			require.NoError(t, err)
		}
	}
	require.ErrorAs(t, err, &lock)
	_, err = f.svc.Login(ipCtx("203.0.113.50"), &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!"})
	require.ErrorAs(t, err, &lock)
	// the lock message counts the time left
	f.advance(10 * time.Minute)
	_, err = f.svc.Login(ipCtx("203.0.113.50"), &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!"})
	require.ErrorAs(t, err, &lock)
	require.Equal(t, 5, lock.LockMinutes)
}

// failingUserRepo fails every lookup like a database outage.
type failingUserRepo struct{ interfaces.UserRepository }

func (failingUserRepo) GetUserByEmail(context.Context, string) (*types.User, error) {
	return nil, errors.New("connection refused")
}

// A database error is not a wrong password: it fails the sign-in as an
// error and counts nothing.
func TestLoginLookupErrorCountsNothing(t *testing.T) {
	f := newSecurityFixture(t, "lookup_error")
	real := f.svc.userRepo
	f.svc.userRepo = failingUserRepo{real}
	for i := 0; i < 8; i++ {
		resp, err := f.svc.Login(ipCtx("10.0.0.1"), &types.LoginRequest{Email: "an@example.com", Password: "nope"})
		require.Error(t, err)
		require.Nil(t, resp)
		var lock *LoginLockedError
		require.False(t, errors.As(err, &lock))
	}
	f.svc.userRepo = real
	resp, err := f.svc.Login(ipCtx("10.0.0.1"), &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.True(t, resp.Success)
}

// failingCreateRepo cannot store tokens.
type failingCreateRepo struct{ interfaces.AuthTokenRepository }

func (failingCreateRepo) CreateToken(context.Context, *types.AuthToken) error {
	return errors.New("disk full")
}

// Tokens whose rows could not be stored are not handed out.
func TestLoginFailsWhenTokensCannotBeStored(t *testing.T) {
	f := newSecurityFixture(t, "token_store_error")
	f.svc.tokenRepo = failingCreateRepo{f.svc.tokenRepo}
	resp, err := f.svc.Login(context.Background(), &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.Error(t, err)
	require.Nil(t, resp)
}

func mint(t *testing.T, f *securityFixture, userID, ua, ip string) (access, refresh string) {
	t.Helper()
	user, err := f.svc.userRepo.GetUserByID(context.Background(), userID)
	require.NoError(t, err)
	ctx := types.WithClientInfo(context.Background(), types.ClientInfo{UserAgent: ua, IP: ip})
	access, refresh, err = f.svc.generateTokensForTenant(ctx, user, 0)
	require.NoError(t, err)
	return access, refresh
}

// Sessions: a refresh stays in its session; a caller lists and revokes
// only their own sessions.
func TestSessionsListAndRevokeOwnOnly(t *testing.T) {
	f := newSecurityFixture(t, "sessions_own")
	ctx := context.Background()
	laptopAccess, laptopRefresh := mint(t, f, "u1", "Firefox laptop", "10.0.0.1")
	_, _ = mint(t, f, "u1", "Word add-in", "10.0.0.2")
	_, _ = mint(t, f, "u2", "Chrome", "10.0.0.3")

	// a refresh continues the laptop session
	newAccess, _, err := f.svc.RefreshToken(types.WithClientInfo(ctx, types.ClientInfo{UserAgent: "Firefox laptop", IP: "10.0.0.9"}), laptopRefresh)
	require.NoError(t, err)
	current := f.svc.CurrentSessionKey(ctx, "u1", newAccess)
	require.NotEmpty(t, current)
	require.Equal(t, current, f.svc.CurrentSessionKey(ctx, "u1", laptopAccess))
	require.Empty(t, f.svc.CurrentSessionKey(ctx, "u2", newAccess), "not another user's token")

	sessions, err := f.svc.ListSessions(ctx, "u1", current)
	require.NoError(t, err)
	require.Len(t, sessions, 2)
	require.True(t, sessions[0].Current)
	require.Equal(t, current, sessions[0].ID)
	require.Equal(t, "Firefox laptop", sessions[0].UserAgent)
	require.False(t, sessions[1].Current)
	require.Equal(t, "Word add-in", sessions[1].UserAgent)

	otherSessions, err := f.svc.ListSessions(ctx, "u2", "")
	require.NoError(t, err)
	require.Len(t, otherSessions, 1)

	u1, _ := f.svc.userRepo.GetUserByID(ctx, "u1")
	// someone else's session id matches nothing
	require.ErrorIs(t, f.svc.RevokeSession(ctx, u1, otherSessions[0].ID), ErrSessionNotFound)
	still, _ := f.svc.ListSessions(ctx, "u2", "")
	require.Len(t, still, 1)

	require.NoError(t, f.svc.RevokeSession(ctx, u1, sessions[1].ID))
	left, _ := f.svc.ListSessions(ctx, "u1", current)
	require.Len(t, left, 1)
	require.True(t, left[0].Current)

	// revoke-others keeps the current session, needs to know it
	_, _ = mint(t, f, "u1", "Phone", "10.0.0.4")
	_, err = f.svc.RevokeOtherSessions(ctx, u1, "")
	require.ErrorIs(t, err, ErrSessionNotFound)
	n, err := f.svc.RevokeOtherSessions(ctx, u1, current)
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	left, _ = f.svc.ListSessions(ctx, "u1", current)
	require.Len(t, left, 1)
	_, _, err = f.svc.ValidateToken(ctx, newAccess)
	require.NoError(t, err, "the current session still works")
	require.Contains(t, f.audit.actions(), types.AuditActionAuthSessionsRevoked)
}

// ChangePassword keeps the caller's session, signs out the others, audits
// and notifies.
func TestChangePasswordRevokesOtherSessionsOnly(t *testing.T) {
	f := newSecurityFixture(t, "change_pw_others")
	ctx := context.Background()
	access, _ := mint(t, f, "u1", "Firefox", "10.0.0.1")
	otherAccess, _ := mint(t, f, "u1", "Chrome", "10.0.0.2")
	current := f.svc.CurrentSessionKey(ctx, "u1", access)

	require.NoError(t, f.svc.ChangePassword(WithCurrentSession(ctx, current), "u1", "Passw0rd!", "NewPassw0rd9"))
	_, _, err := f.svc.ValidateToken(ctx, access)
	require.NoError(t, err)
	_, _, err = f.svc.ValidateToken(ctx, otherAccess)
	require.Error(t, err)
	require.Equal(t, []string{types.UserNotificationPasswordChanged}, f.kinds(t, "u1"))
	require.Contains(t, f.audit.actions(), types.AuditActionAuthPasswordChanged)

	rows, _ := f.notifs.List(ctx, "u1", false, nil, 5)
	var p types.UserNotificationSecurityPayload
	require.NoError(t, json.Unmarshal(rows[0].Payload, &p))
	require.False(t, p.At.IsZero())
	require.Contains(t, rows[0].Body, " - ")
}

// A SuperAdmin reset and turning 2FA off notify the owner; a reset lifts a
// sign-in lock.
func TestSecurityNoticesAdminResetAndTwoFactorOff(t *testing.T) {
	f := newSecurityFixture(t, "notices_reset_2fa")
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, _ = f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "nope"})
	}
	var lock *LoginLockedError
	_, err := f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "nope"})
	require.ErrorAs(t, err, &lock)
	require.NoError(t, f.svc.AdminResetPassword(ctx, "u2", "Reset12345"))
	resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Reset12345"})
	require.NoError(t, err)
	require.True(t, resp.Success, "the reset lifted the lock")

	secret, err := generateTOTPSecret()
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "u2").Updates(map[string]any{"two_factor_enabled": true, "totp_secret": secret}).Error)
	code, err := hotp(secret, uint64(time.Now().Unix()/int64(totpPeriod.Seconds())))
	require.NoError(t, err)
	require.NoError(t, f.svc.DisableTwoFactor(ctx, "u2", code))

	require.ElementsMatch(t, []string{
		types.UserNotificationLoginLocked,
		types.UserNotificationPasswordResetAdmin,
		types.UserNotificationTwoFactorDisabled,
	}, f.kinds(t, "u2"))
	require.Contains(t, f.audit.actions(), types.AuditActionAuth2FADisabled)
}

func TestGroupSessionsNeedsRefreshToken(t *testing.T) {
	now := time.Now()
	rows := []*types.AuthToken{
		{ID: "a1", SessionID: "s1", TokenType: "access_token", CreatedAt: now, UserAgent: "UA"},
		{ID: "legacy-access", TokenType: "access_token", CreatedAt: now},
		{ID: "r1", SessionID: "s1", TokenType: "refresh_token", CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)},
		{ID: "legacy-refresh", TokenType: "refresh_token", CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(time.Hour)},
	}
	out := groupSessions(rows, "s1")
	require.Len(t, out, 2)
	require.Equal(t, "s1", out[0].ID)
	require.True(t, out[0].Current)
	require.Equal(t, "UA", out[0].UserAgent)
	require.Equal(t, now.Add(-time.Hour), out[0].CreatedAt)
	require.Equal(t, "legacy-refresh", out[1].ID)
}

func sessionOf(t *testing.T, f *securityFixture, token string) string {
	t.Helper()
	var row types.AuthToken
	require.NoError(t, f.db.Where("token = ?", token).First(&row).Error)
	return row.SessionKey()
}

func liveIDs(t *testing.T, f *securityFixture, userID string) map[string]bool {
	t.Helper()
	rows, err := f.svc.tokenRepo.ListLiveTokens(context.Background(), userID, time.Now())
	require.NoError(t, err)
	out := map[string]bool{}
	for _, r := range rows {
		out[r.ID] = true
	}
	return out
}

// A token from before sessions: "sign out the others" keeps the caller's
// access row and the newest pre-session refresh row (the device the user
// is on), and signs out older pre-session rows and new sessions.
func TestRevokeOthersKeepsPreSessionDevice(t *testing.T) {
	f := newSecurityFixture(t, "revoke_others_legacy")
	ctx := context.Background()
	now := time.Now()
	legacy := []types.AuthToken{
		{ID: "old-refresh", UserID: "u1", Token: "t-old-r", TokenType: "refresh_token", ExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "cur-access", UserID: "u1", Token: "t-cur-a", TokenType: "access_token", ExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(-time.Hour)},
		{ID: "cur-refresh", UserID: "u1", Token: "t-cur-r", TokenType: "refresh_token", ExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(-time.Hour)},
	}
	for i := range legacy {
		require.NoError(t, f.db.Create(&legacy[i]).Error)
	}
	newAccess, _ := mint(t, f, "u1", "Chrome", "10.0.0.2")
	u1, _ := f.svc.userRepo.GetUserByID(ctx, "u1")
	_, err := f.svc.RevokeOtherSessions(ctx, u1, "cur-access")
	require.NoError(t, err)
	live := liveIDs(t, f, "u1")
	require.True(t, live["cur-access"])
	require.True(t, live["cur-refresh"], "the device in use can still refresh")
	require.False(t, live["old-refresh"])
	require.False(t, live[sessionOf(t, f, newAccess)])
	require.Len(t, live, 2)
}

// Logout ends the presented token's session only.
func TestLogoutEndsOnlyItsSession(t *testing.T) {
	f := newSecurityFixture(t, "logout_one_session")
	ctx := context.Background()
	laptop, laptopRefresh := mint(t, f, "u1", "Firefox", "10.0.0.1")
	phone, _ := mint(t, f, "u1", "Safari", "10.0.0.2")
	require.NoError(t, f.svc.Logout(ctx, laptop))
	_, _, err := f.svc.ValidateToken(ctx, laptop)
	require.Error(t, err)
	_, _, err = f.svc.RefreshToken(ctx, laptopRefresh)
	require.Error(t, err, "the session's refresh token is revoked too")
	_, _, err = f.svc.ValidateToken(ctx, phone)
	require.NoError(t, err, "the other device stays signed in")
}

// An organization switch without a refresh token continues the bearer's
// session instead of starting one.
func TestSwitchTenantContinuesBearerSession(t *testing.T) {
	f := newSecurityFixture(t, "switch_bearer_session")
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "u1").Update("is_system_admin", true).Error)
	f.svc.tenantService = &provisioningTenantService{}
	ctx := context.Background()
	access, _ := mint(t, f, "u1", "Firefox", "10.0.0.1")
	sid := sessionOf(t, f, access)
	u1, _ := f.svc.userRepo.GetUserByID(ctx, "u1")
	resp, err := f.svc.SwitchTenant(WithCurrentSession(ctx, f.svc.CurrentSessionKey(ctx, "u1", access)), u1, 42, "")
	require.NoError(t, err)
	require.Equal(t, sid, sessionOf(t, f, resp.Token))
	require.Equal(t, sid, sessionOf(t, f, resp.RefreshToken))
	sessions, err := f.svc.ListSessions(ctx, "u1", sid)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
}

// Parallel requests of one token write last_used_at once per window.
func TestClaimTokenTouchOncePerWindow(t *testing.T) {
	now := time.Now()
	id := "touch-" + now.String()
	var wg sync.WaitGroup
	var mu sync.Mutex
	claims := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if claimTokenTouch(id, now) {
				mu.Lock()
				claims++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, claims)
	require.True(t, claimTokenTouch(id, now.Add(accessTokenTouchEvery)))
}

// failingRevokeRepo cannot revoke sessions.
type failingRevokeRepo struct{ interfaces.AuthTokenRepository }

func (failingRevokeRepo) RevokeOtherSessions(context.Context, string, ...string) (int64, error) {
	return 0, errors.New("db down")
}

// The password is saved before the other sessions are revoked: a failed
// revocation is logged, the change still reported done.
func TestChangePasswordSucceedsWhenRevokeFails(t *testing.T) {
	f := newSecurityFixture(t, "change_pw_revoke_fails")
	f.svc.tokenRepo = failingRevokeRepo{f.svc.tokenRepo}
	require.NoError(t, f.svc.ChangePassword(context.Background(), "u1", "Passw0rd!", "NewPassw0rd9"))
	u, _ := f.svc.userRepo.GetUserByID(context.Background(), "u1")
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte("NewPassw0rd9")))
}

// A refresh token is claimed once: a second rotation of it stores nothing.
func TestRotateRefreshTokenClaimsOnce(t *testing.T) {
	f := newSecurityFixture(t, "rotate_claims_once")
	ctx := context.Background()
	_, refresh := mint(t, f, "u1", "Firefox", "10.0.0.1")
	var old types.AuthToken
	require.NoError(t, f.db.Where("token = ?", refresh).First(&old).Error)
	u1, _ := f.svc.userRepo.GetUserByID(ctx, "u1")
	_, _, rowsA, err := f.svc.mintTokenPair(ctx, u1, 0)
	require.NoError(t, err)
	_, _, rowsB, err := f.svc.mintTokenPair(ctx, u1, 0)
	require.NoError(t, err)
	ok, err := f.svc.tokenRepo.RotateRefreshToken(ctx, old.ID, rowsA...)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = f.svc.tokenRepo.RotateRefreshToken(ctx, old.ID, rowsB...)
	require.NoError(t, err)
	require.False(t, ok, "the token was already used")
	var n int64
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("id IN ?", []string{rowsB[0].ID, rowsB[1].ID}).Count(&n).Error)
	require.Zero(t, n, "the losing pair is not stored")
}

// Two tabs refreshing with the same token: the later one gets the pair the
// first minted (one chain, nobody signed out); after the grace, or once
// the session was signed out, the used token is refused.
func TestRefreshReuseWithinGraceReturnsSuccessor(t *testing.T) {
	f := newSecurityFixture(t, "refresh_reuse_grace")
	ctx := context.Background()
	_, refresh := mint(t, f, "u1", "Firefox", "10.0.0.1")
	accessA, refreshA, err := f.svc.RefreshToken(ctx, refresh)
	require.NoError(t, err)
	accessB, refreshB, err := f.svc.RefreshToken(ctx, refresh)
	require.NoError(t, err)
	require.Equal(t, accessA, accessB)
	require.Equal(t, refreshA, refreshB)
	var live int64
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("user_id = ? AND token_type = ? AND is_revoked = ?", "u1", "refresh_token", false).Count(&live).Error)
	require.Equal(t, int64(1), live, "one chain")

	// past the grace the used token is refused
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("token = ?", refresh).Update("updated_at", time.Now().Add(-time.Minute)).Error)
	_, _, err = f.svc.RefreshToken(ctx, refresh)
	require.ErrorIs(t, err, ErrRefreshTokenRevoked)

	// a signed-out session yields no successor, even within the grace
	_, refresh2 := mint(t, f, "u2", "Chrome", "10.0.0.2")
	_, _, err = f.svc.RefreshToken(ctx, refresh2)
	require.NoError(t, err)
	u2, _ := f.svc.userRepo.GetUserByID(ctx, "u2")
	sessions, _ := f.svc.ListSessions(ctx, "u2", "")
	require.Len(t, sessions, 1)
	require.NoError(t, f.svc.RevokeSession(ctx, u2, sessions[0].ID))
	_, _, err = f.svc.RefreshToken(ctx, refresh2)
	require.ErrorIs(t, err, ErrRefreshTokenRevoked)
}
