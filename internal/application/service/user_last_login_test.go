package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

func lastLoginOf(t *testing.T, f *securityFixture, userID string) *time.Time {
	t.Helper()
	var row types.User
	require.NoError(t, f.db.Where("id = ?", userID).Take(&row).Error)
	return row.LastLoginAt
}

// A password sign-in stamps last_login_at; a wrong password, a disabled
// account and a refresh of the token pair do not.
func TestLoginRecordsLastLoginNotRefresh(t *testing.T) {
	f := newSecurityFixture(t, "last_login_password")
	ctx := context.Background()

	_, err := f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	require.NoError(t, err)
	require.Nil(t, lastLoginOf(t, f, "u1"), "a wrong password is not a sign-in")
	_, err = f.svc.Login(ctx, &types.LoginRequest{Email: "off@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.Nil(t, lastLoginOf(t, f, "u3"), "a disabled account does not sign in")

	before := time.Now().Add(-time.Second)
	resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Message)
	at := lastLoginOf(t, f, "u1")
	require.NotNil(t, at)
	require.True(t, at.After(before))
	require.NotNil(t, resp.User.LastLoginAt, "the returned user carries it too")

	// a refresh continues the sign-in: the time stays
	past := time.Now().Add(-48 * time.Hour)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "u1").UpdateColumn("last_login_at", past).Error)
	_, _, err = f.svc.RefreshToken(ctx, resp.RefreshToken)
	require.NoError(t, err)
	require.WithinDuration(t, past, *lastLoginOf(t, f, "u1"), time.Second, "refresh is not a sign-in")
}

// With two-factor on, the first step (password only) and a wrong code are
// not sign-ins; the step with the right code is.
func TestLoginTwoFactorStepRecordsLastLogin(t *testing.T) {
	f := newSecurityFixture(t, "last_login_2fa")
	ctx := context.Background()
	secret, err := generateTOTPSecret()
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "u2").Updates(map[string]any{"two_factor_enabled": true, "totp_secret": secret}).Error)

	resp, err := f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.True(t, resp.TwoFactorRequired)
	require.Nil(t, lastLoginOf(t, f, "u2"))
	_, err = f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!", TwoFactorCode: "000000x"})
	require.NoError(t, err)
	require.Nil(t, lastLoginOf(t, f, "u2"))

	code, err := hotp(secret, uint64(time.Now().Unix()/int64(totpPeriod.Seconds())))
	require.NoError(t, err)
	resp, err = f.svc.Login(ctx, &types.LoginRequest{Email: "binh@example.com", Password: "Passw0rd!", TwoFactorCode: code})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Message)
	require.NotNil(t, lastLoginOf(t, f, "u2"))
}

// UpdateUser saves a whole row loaded earlier: it must not move
// last_login_at back (nor clear it), since RecordLogin is its only writer.
// RecordLogin itself only moves forward.
func TestLastLoginSurvivesStaleUpdateUser(t *testing.T) {
	f := newSecurityFixture(t, "last_login_stale_save")
	ctx := context.Background()
	stale, err := f.svc.userRepo.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	require.Nil(t, stale.LastLoginAt)

	f.svc.RecordSignIn(ctx, &types.User{ID: "u1"})
	at := lastLoginOf(t, f, "u1")
	require.NotNil(t, at)

	stale.Username = "an-renamed"
	require.NoError(t, f.svc.userRepo.UpdateUser(ctx, stale))
	got := lastLoginOf(t, f, "u1")
	require.NotNil(t, got, "the stale copy did not clear it")
	require.WithinDuration(t, *at, *got, time.Millisecond)
	var row types.User
	require.NoError(t, f.db.Where("id = ?", "u1").Take(&row).Error)
	require.Equal(t, "an-renamed", row.Username, "the save itself went through")

	// a stale copy carrying an old time does not write it either
	old := time.Now().Add(-240 * time.Hour)
	stale.LastLoginAt = &old
	require.NoError(t, f.svc.userRepo.UpdateUser(ctx, stale))
	require.WithinDuration(t, *at, *lastLoginOf(t, f, "u1"), time.Millisecond)

	// forward only
	require.NoError(t, f.svc.userRepo.RecordLogin(ctx, "u1", old))
	require.WithinDuration(t, *at, *lastLoginOf(t, f, "u1"), time.Millisecond)
}

// The "idle" filter of the SuperAdmin list: not locked and no sign-in for
// 90 days; a never-signed-in account counts from its creation.
func TestListUsersIdleFilter(t *testing.T) {
	f := newSecurityFixture(t, "last_login_idle")
	ctx := context.Background()
	long := time.Now().AddDate(0, 0, -(types.UserIdleDays + 5))
	// u1 signed in long ago; u2 never signed in and is old; u3 is locked and old
	require.NoError(t, f.db.Model(&types.User{}).Where("id IN ?", []string{"u1", "u2", "u3"}).UpdateColumn("created_at", long).Error)
	require.NoError(t, f.svc.userRepo.RecordLogin(ctx, "u1", long))
	// a fresh account that never signed in is not idle yet
	require.NoError(t, f.db.Omit("tenant_id").Create(&types.User{ID: "u4", Username: "moi", Email: "moi@example.com", PasswordHash: "x", IsActive: true}).Error)

	ids := func() []string {
		users, total, err := f.svc.userRepo.ListUsers(ctx, 0, 50, "", types.UserStatusIdle)
		require.NoError(t, err)
		out := make([]string, 0, len(users))
		for _, u := range users {
			out = append(out, u.ID)
		}
		require.Equal(t, int64(len(out)), total)
		return out
	}
	require.ElementsMatch(t, []string{"u1", "u2"}, ids())

	f.svc.RecordSignIn(ctx, &types.User{ID: "u1"})
	require.ElementsMatch(t, []string{"u2"}, ids(), "a fresh sign-in leaves the idle list")
}

// The stamp is written even when the request's context ends right after
// the tokens were issued (the client disconnected).
func TestRecordSignInSurvivesCanceledRequest(t *testing.T) {
	f := newSecurityFixture(t, "last_login_canceled")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	user := &types.User{ID: "u1"}
	f.svc.RecordSignIn(ctx, user)
	require.NotNil(t, lastLoginOf(t, f, "u1"))
	require.NotNil(t, user.LastLoginAt)
}
