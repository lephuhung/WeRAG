package service

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// auth_sessions.go — the sign-in sessions (devices) of an account. A login
// (password, OIDC, browser device login, invitation sign-up) mints a token
// pair with a new session id; a refresh or an organization switch mints the
// next pair in the same session. A session is listed while it has a live
// refresh token; revoking it revokes every live token it holds.

// LogoutSession signs out the session of the presented token (access or
// refresh, expired allowed): other devices stay signed in. A token from
// before sessions were recorded takes the user's other pre-session tokens
// with it (its pair cannot be told apart); an unknown token signs out
// every session, as logout did before sessions.
func (s *userService) LogoutSession(ctx context.Context, tokenString string) error {
	userID, err := userIDFromSignedToken(tokenString)
	if err != nil {
		return err
	}
	rec, err := s.tokenRepo.GetTokenByValue(ctx, tokenString)
	if err != nil || rec == nil || rec.UserID != userID {
		return s.tokenRepo.RevokeTokensByUserID(ctx, userID)
	}
	if rec.SessionID == "" {
		if _, err := s.tokenRepo.RevokeSession(ctx, userID, rec.ID); err != nil {
			return err
		}
		_, err := s.tokenRepo.RevokeLegacyTokens(ctx, userID)
		return err
	}
	_, err = s.tokenRepo.RevokeSession(ctx, userID, rec.SessionID)
	return err
}

// ErrSessionNotFound: no live session of the caller has this id.
var ErrSessionNotFound = errors.New("session not found")

// accessTokenTouchEvery: how stale an access token's last_used_at may get
// before a request writes it again (the "last active" of the sessions list).
const accessTokenTouchEvery = 5 * time.Minute

type continuedSessionKey struct{}

// withContinuedSession makes the tokens minted with ctx join sessionID.
func withContinuedSession(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, continuedSessionKey{}, sessionID)
}

func continuedSessionFromContext(ctx context.Context) string {
	v, _ := ctx.Value(continuedSessionKey{}).(string)
	return v
}

type currentSessionKey struct{}

// WithCurrentSession names the caller's own session on ctx (the one
// ChangePassword keeps signed in).
func WithCurrentSession(ctx context.Context, sessionKey string) context.Context {
	return context.WithValue(ctx, currentSessionKey{}, sessionKey)
}

func currentSessionFromContext(ctx context.Context) string {
	v, _ := ctx.Value(currentSessionKey{}).(string)
	return v
}

// dummyPasswordHash is compared against when the sign-in address has no
// account, so that answer costs the same bcrypt time as a wrong password.
var dummyPasswordHash = sync.OnceValue(func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("werag-no-such-account"), bcrypt.DefaultCost)
	if err != nil {
		return []byte("$2a$10$invalidinvalidinvalidinvalidinvalidinvalidinvalidinva")
	}
	return h
})

// tokenTouches remembers which access tokens this process touched lately,
// so the parallel requests of one page do not each queue the same UPDATE
// (the row read before the write cannot tell them it is in flight).
var tokenTouches = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// tokenTouchesMax bounds the cache; past it entries older than the window
// are dropped.
const tokenTouchesMax = 50000

// claimTokenTouch reports whether this request should write token id's
// last_used_at now (false: touched within the window).
func claimTokenTouch(id string, now time.Time) bool {
	tokenTouches.Lock()
	defer tokenTouches.Unlock()
	if last, ok := tokenTouches.at[id]; ok && now.Sub(last) < accessTokenTouchEvery {
		return false
	}
	if len(tokenTouches.at) >= tokenTouchesMax {
		for k, last := range tokenTouches.at {
			if now.Sub(last) >= accessTokenTouchEvery {
				delete(tokenTouches.at, k)
			}
		}
	}
	tokenTouches.at[id] = now
	return true
}

// touchAccessToken records a request on the access token row, at most once
// every accessTokenTouchEvery. Best effort: a failed write never fails the
// request.
func (s *userService) touchAccessToken(ctx context.Context, rec *types.AuthToken) {
	if s.tokenRepo == nil || rec == nil {
		return
	}
	now := time.Now()
	stale := now.Add(-accessTokenTouchEvery)
	if rec.LastUsedAt != nil && rec.LastUsedAt.After(stale) {
		return
	}
	if !claimTokenTouch(rec.ID, now) {
		return
	}
	if err := s.tokenRepo.TouchToken(ctx, rec.ID, now, stale); err != nil {
		logger.Debugf(ctx, "[auth] touch token %s: %v", rec.ID, err)
	}
}

// keepSessionKeys are the sessions "sign out the others" must keep: the
// caller's, and when the caller's token predates sessions (its session is
// the access row alone, unlinked to its refresh row) also the user's
// newest pre-session refresh row — most likely the same device — so the
// device the user is on can still refresh. Empty when current is "".
func (s *userService) keepSessionKeys(ctx context.Context, userID, current string) []string {
	if current == "" {
		return nil
	}
	keep := []string{current}
	rec, err := s.tokenRepo.GetTokenByID(ctx, current)
	if err != nil || rec == nil || rec.UserID != userID || rec.SessionID != "" || rec.TokenType != "access_token" {
		return keep
	}
	rows, err := s.tokenRepo.ListLiveTokens(ctx, userID, time.Now())
	if err != nil {
		return keep
	}
	for _, r := range rows { // newest first
		if r.SessionID == "" && r.TokenType == "refresh_token" {
			return append(keep, r.ID)
		}
	}
	return keep
}

// CurrentSessionKey returns the session of the presented access token, ""
// when it is unknown or not the caller's.
func (s *userService) CurrentSessionKey(ctx context.Context, userID, accessToken string) string {
	if accessToken == "" || s.tokenRepo == nil {
		return ""
	}
	rec, err := s.tokenRepo.GetTokenByValue(ctx, accessToken)
	if err != nil || rec == nil || rec.UserID != userID {
		return ""
	}
	return rec.SessionKey()
}

// ListSessions returns the caller's live sessions, the current one first,
// then by last activity.
func (s *userService) ListSessions(ctx context.Context, userID, currentSessionKey string) ([]types.AuthSession, error) {
	now := time.Now()
	rows, err := s.tokenRepo.ListLiveTokens(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	return groupSessions(rows, currentSessionKey), nil
}

// groupSessions folds token rows (newest first) into sessions: the ones
// holding a live refresh token, device from their newest row that has one.
func groupSessions(rows []*types.AuthToken, currentSessionKey string) []types.AuthSession {
	byKey := map[string]*types.AuthSession{}
	hasRefresh := map[string]bool{}
	var order []string
	for _, r := range rows {
		if r == nil {
			continue
		}
		key := r.SessionKey()
		sess := byKey[key]
		if sess == nil {
			sess = &types.AuthSession{ID: key, CreatedAt: r.CreatedAt, Current: key == currentSessionKey}
			byKey[key] = sess
			order = append(order, key)
		}
		if sess.UserAgent == "" && r.UserAgent != "" {
			sess.UserAgent = r.UserAgent
		}
		if sess.IPAddress == "" && r.IPAddress != "" {
			sess.IPAddress = r.IPAddress
		}
		if r.CreatedAt.Before(sess.CreatedAt) {
			sess.CreatedAt = r.CreatedAt
		}
		last := r.CreatedAt
		if r.LastUsedAt != nil && r.LastUsedAt.After(last) {
			last = *r.LastUsedAt
		}
		if last.After(sess.LastActiveAt) {
			sess.LastActiveAt = last
		}
		if r.TokenType == "refresh_token" {
			hasRefresh[key] = true
			if r.ExpiresAt.After(sess.ExpiresAt) {
				sess.ExpiresAt = r.ExpiresAt
			}
		}
	}
	out := make([]types.AuthSession, 0, len(order))
	for _, key := range order {
		if hasRefresh[key] {
			out = append(out, *byKey[key])
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return out[i].Current
		}
		return out[i].LastActiveAt.After(out[j].LastActiveAt)
	})
	return out
}

// RevokeSession signs the caller's session sessionID out everywhere it is
// used (ErrSessionNotFound when the caller has no live session of that id).
func (s *userService) RevokeSession(ctx context.Context, user *types.User, sessionID string) error {
	if user == nil || sessionID == "" {
		return ErrSessionNotFound
	}
	n, err := s.tokenRepo.RevokeSession(ctx, user.ID, sessionID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrSessionNotFound
	}
	s.security.Audit(ctx, types.AuditActionAuthSessionsRevoked, user, types.AuditOutcomeSuccess, map[string]any{
		"scope": "one", "session_id": sessionID, "tokens": n,
	})
	return nil
}

// RevokeOtherSessions signs out every session of the caller but
// currentSessionKey; returns how many tokens were revoked.
func (s *userService) RevokeOtherSessions(ctx context.Context, user *types.User, currentSessionKey string) (int64, error) {
	if user == nil {
		return 0, errors.New("user is required")
	}
	if currentSessionKey == "" {
		// without the caller's own session this would sign them out too
		return 0, ErrSessionNotFound
	}
	n, err := s.tokenRepo.RevokeOtherSessions(ctx, user.ID, s.keepSessionKeys(ctx, user.ID, currentSessionKey)...)
	if err != nil {
		return 0, err
	}
	s.security.Audit(ctx, types.AuditActionAuthSessionsRevoked, user, types.AuditOutcomeSuccess, map[string]any{
		"scope": "others", "tokens": n,
	})
	return n, nil
}
