package service

import (
	"context"
	"encoding/json"
	"errors"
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

// The in-process store: failures expire with the window, the lock ends on
// time, reset clears everything.
func TestLoginThrottleMemoryTiming(t *testing.T) {
	clock := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	th := newLoginThrottle(nil, func() time.Time { return clock })
	ctx := context.Background()
	lock := 15 * time.Minute
	for i := 0; i < 4; i++ {
		require.False(t, th.fail(ctx, "a", 5, lock))
	}
	clock = clock.Add(16 * time.Minute) // the 4 failures are forgotten
	for i := 0; i < 4; i++ {
		require.False(t, th.fail(ctx, "a", 5, lock))
	}
	require.True(t, th.fail(ctx, "a", 5, lock))
	require.Equal(t, lock, th.lockedFor(ctx, "a"))
	require.Zero(t, th.lockedFor(ctx, "b"))
	clock = clock.Add(10 * time.Minute)
	require.Equal(t, 5*time.Minute, th.lockedFor(ctx, "a"))
	clock = clock.Add(5 * time.Minute)
	require.Zero(t, th.lockedFor(ctx, "a"))
	require.False(t, th.fail(ctx, "a", 5, lock), "a new window starts after the lock")
	th.reset(ctx, "a")
	require.Empty(t, th.entries)
}

// The Redis store behaves the same and keeps no address in its keys.
func TestLoginThrottleRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	th := newLoginThrottle(rdb, nil)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		require.False(t, th.fail(ctx, "an@example.com", 5, 15*time.Minute))
	}
	require.True(t, th.fail(ctx, "an@example.com", 5, 15*time.Minute))
	require.Greater(t, th.lockedFor(ctx, "an@example.com"), 14*time.Minute)
	for _, k := range mr.Keys() {
		require.NotContains(t, k, "example")
	}
	mr.FastForward(15*time.Minute + time.Second)
	require.Zero(t, th.lockedFor(ctx, "an@example.com"))
	require.False(t, th.fail(ctx, "an@example.com", 5, 15*time.Minute))
	th.reset(ctx, "an@example.com")
	require.Empty(t, mr.Keys())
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
	require.Error(t, f.sec.CheckLogin(ctx, "binh@example.com"))
	require.NoError(t, f.svc.AdminResetPassword(ctx, "u2", "Reset12345"))
	require.NoError(t, f.sec.CheckLogin(ctx, "binh@example.com"))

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
