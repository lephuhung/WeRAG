package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type stubSessionsUserService struct {
	interfaces.UserService
	loginErr      error
	revokedFor    string
	revokedID     string
	currentByAuth map[string]string
}

func (s *stubSessionsUserService) Login(context.Context, *types.LoginRequest) (*types.LoginResponse, error) {
	return nil, s.loginErr
}
func (s *stubSessionsUserService) GetCurrentUser(context.Context) (*types.User, error) {
	return &types.User{ID: "u1"}, nil
}
func (s *stubSessionsUserService) CurrentSessionKey(_ context.Context, _ string, token string) string {
	return s.currentByAuth[token]
}
func (s *stubSessionsUserService) RevokeSession(_ context.Context, u *types.User, id string) error {
	if id != "mine" {
		return service.ErrSessionNotFound
	}
	s.revokedFor, s.revokedID = u.ID, id
	return nil
}

// A locked sign-in answers 429 with the lock fields the login page reads.
func TestLoginLockedAnswers429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{userService: &stubSessionsUserService{loginErr: &service.LoginLockedError{RetryAfter: 14 * time.Minute, LockMinutes: 15}}}
	r := gin.New()
	r.POST("/auth/login", h.Login)
	body, _ := json.Marshal(map[string]string{"email": "an@example.com", "password": "whatever"})
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "840", w.Header().Get("Retry-After"))
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, true, got["login_locked"])
	require.Equal(t, "LOGIN_LOCKED", got["code"])
	require.Equal(t, float64(15), got["lock_minutes"])
}

// A double submit refused while the first is still checked: 429
// LOGIN_BUSY with a short retry, no lock fields.
func TestLoginBusyAnswersShortRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{userService: &stubSessionsUserService{loginErr: &service.LoginBusyError{RetryAfter: 3 * time.Second}}}
	r := gin.New()
	r.POST("/auth/login", h.Login)
	body, _ := json.Marshal(map[string]string{"email": "an@example.com", "password": "whatever"})
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "3", w.Header().Get("Retry-After"))
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, "LOGIN_BUSY", got["code"])
	require.Nil(t, got["login_locked"])
}

// A sign-in the server could not judge (database down) is a 500, never a
// 401 "wrong password".
func TestLoginServerErrorIs500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{userService: &stubSessionsUserService{loginErr: errors.New("look up account: connection refused")}}
	r := gin.New()
	r.Use(changePasswordErrorCapture())
	r.POST("/auth/login", h.Login)
	body, _ := json.Marshal(map[string]string{"email": "an@example.com", "password": "whatever"})
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.NotContains(t, w.Body.String(), "connection refused")
}

// DELETE /auth/sessions/:id: the caller's identity comes from the token;
// an id the service does not find for them is a 404.
func TestRevokeSessionOwnOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &stubSessionsUserService{currentByAuth: map[string]string{"tok": "mine"}}
	h := &AuthHandler{userService: stub}
	r := gin.New()
	r.Use(changePasswordErrorCapture())
	r.DELETE("/auth/sessions/:id", h.RevokeSession)
	do := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/auth/sessions/"+id, nil)
		req.Header.Set("Authorization", "Bearer tok")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, http.StatusNotFound, do("someone-else").Code)
	w := do("mine")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"current":true`)
	require.Equal(t, "u1", stub.revokedFor)
}
