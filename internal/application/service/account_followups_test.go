package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

// lockLogin fails sign-ins of addr until the throttle locks it.
func lockLogin(t *testing.T, sec *AuthSecurity, addr string) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		attempt, err := sec.BeginLogin(ctx, addr)
		if err != nil {
			var lock *LoginLockedError
			require.ErrorAs(t, err, &lock)
			return
		}
		_ = attempt.Failed(ctx, nil, "password")
	}
	t.Fatalf("%s never locked", addr)
}

func loginLocked(t *testing.T, sec *AuthSecurity, addr string) bool {
	t.Helper()
	attempt, err := sec.BeginLogin(context.Background(), addr)
	if err != nil {
		var lock *LoginLockedError
		require.True(t, errors.As(err, &lock), "unexpected %v", err)
		return true
	}
	attempt.Release(context.Background())
	return false
}

type eraseCall struct {
	userIDs, sessionIDs []string
}

type fakeTraceEraser struct {
	calls []eraseCall
	err   error
}

func (f *fakeTraceEraser) EraseAccountTraces(ctx context.Context, userIDs, sessionIDs []string) (int, int, error) {
	f.calls = append(f.calls, eraseCall{userIDs, sessionIDs})
	return len(userIDs) + len(sessionIDs), len(userIDs) + len(sessionIDs), f.err
}

// The deleted account's address is freed with its sign-in lock lifted, and
// its traces (user id, the label of the organization deleted with it, its
// chats) are erased after the commit.
func TestAccountDeleteClearsThrottleAndErasesTraces(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	f.user(t, "u1", "An@Example.com")
	f.user(t, "u2", "other@example.com")
	f.tenant(t, 10, "Phòng Pháp chế")
	f.member(t, 10, "u1", types.TenantRoleMember)
	f.member(t, 10, "u2", types.TenantRoleAdmin)
	f.tenant(t, 20, "Cá nhân An")
	f.member(t, 20, "u1", types.TenantRoleAdmin)
	s1 := &types.Session{TenantID: 10, UserID: "u1", Title: "của An"}
	s2 := &types.Session{TenantID: 20, UserID: "u1", Title: "riêng"}
	other := &types.Session{TenantID: 10, UserID: "u2", Title: "của người khác"}
	for _, s := range []*types.Session{s1, s2, other} {
		require.NoError(t, f.db.Create(s).Error)
	}

	sec := NewAuthSecurity(nil, nil, nil, nil)
	lockLogin(t, sec, "an@example.com")
	lockLogin(t, sec, "other@example.com")
	f.svc.UseAuthSecurity(sec)
	eraser := &fakeTraceEraser{err: errors.New("langfuse down")}
	f.svc.UseTraceEraser(eraser)
	f.svc.traceDelay = 0
	var queued []func()
	f.svc.background = func(fn func()) { queued = append(queued, fn) }

	_, err := f.svc.DeleteAccount(ctx, "u1")
	require.NoError(t, err)
	require.False(t, loginLocked(t, sec, "AN@example.com"), "the freed address carries no lock")
	require.True(t, loginLocked(t, sec, "other@example.com"), "other addresses keep theirs")

	require.Len(t, queued, 1, "the erase runs in the background, after the commit")
	require.Empty(t, eraser.calls)
	queued[0]() // an eraser error is only logged
	require.Len(t, eraser.calls, 1)
	require.Equal(t, []string{"u1", "tenant:20"}, eraser.calls[0].userIDs)
	require.ElementsMatch(t, []string{s1.ID, s2.ID}, eraser.calls[0].sessionIDs)
}

// A refused deletion erases nothing; without an eraser (Langfuse off)
// nothing is queued.
func TestAccountDeleteTraceEraseSkipped(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	f.user(t, "u1", "a@example.com")
	f.user(t, "admin", "admin@example.com")
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", "admin").Update("is_system_admin", true).Error)
	var queued int
	f.svc.background = func(fn func()) { queued++ }

	_, err := f.svc.DeleteAccount(ctx, "u1") // no eraser
	require.NoError(t, err)
	require.Zero(t, queued)

	eraser := &fakeTraceEraser{}
	f.svc.UseTraceEraser(eraser)
	_, err = f.svc.DeleteAccount(ctx, "admin")
	require.ErrorIs(t, err, ErrAccountDeleteSystemAdmin)
	require.Zero(t, queued)
}

// Moving an account off an address lifts that address's sign-in lock, on
// the change and on the revert (the address being left each time).
func TestEmailChangeClearsThrottleOfLeftAddress(t *testing.T) {
	ctx := context.Background()
	f := newAccountEmailFixture(t, smtpOn())
	sec := NewAuthSecurity(nil, nil, nil, nil)
	f.svc.UseAuthSecurity(sec)
	u := f.addUser(t, "u1", "old@example.com", true)

	_, err := f.svc.RequestEmailChange(ctx, u.ID, "new@example.com", "OldPassw0rd", "")
	require.NoError(t, err)
	lockLogin(t, sec, "old@example.com")
	_, err = f.svc.ConfirmEmailChange(ctx, f.tokens(t)[0], "OldPassw0rd")
	require.NoError(t, err)
	require.False(t, loginLocked(t, sec, "old@example.com"))

	lockLogin(t, sec, "new@example.com")
	revert := f.tokens(t)[len(f.sender.sent)-1]
	_, err = f.svc.RevertEmailChange(ctx, revert)
	require.NoError(t, err)
	require.False(t, loginLocked(t, sec, "new@example.com"), "the address the revert leaves is freed")
}
