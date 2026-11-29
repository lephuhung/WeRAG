package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
)

// A sign-up without the consent checkbox is refused before an account is
// made, and with it the request reaches the service carrying the consent.
func TestRegister_RequiresAcceptTerms(t *testing.T) {
	var got *types.RegisterRequest
	us := &stubRegisterUserService{
		register: func(_ context.Context, req *types.RegisterRequest) (*types.User, error) {
			got = req
			return &types.User{ID: "u1", Email: req.Email}, nil
		},
	}
	h := NewAuthHandler(&config.Config{
		Auth: &config.AuthConfig{RegistrationMode: config.AuthRegistrationModeSelfServe},
	}, us, nil, nil, nil, nil)
	r := newRegisterTestRouter(h)

	for _, accept := range []any{nil, false} {
		body := validRegisterBody()
		if accept == nil {
			delete(body, "accept_terms")
		} else {
			body["accept_terms"] = accept
		}
		w := doRegister(t, r, body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("accept_terms=%v: want 400, got %d body=%s", accept, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "accept the terms") {
			t.Fatalf("the error must name the terms: %s", w.Body.String())
		}
		if got != nil {
			t.Fatal("no account may be made without consent")
		}
	}

	w := doRegister(t, r, validRegisterBody())
	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d body=%s", w.Code, w.Body.String())
	}
	if got == nil || !got.AcceptTerms {
		t.Fatalf("the consent must reach the service: %+v", got)
	}
}

func TestRegisterByInvite_RequiresAcceptTerms(t *testing.T) {
	gin.SetMode(gin.TestMode)
	users := &invitedRegistrationUserService{}
	h := &AuthHandler{userService: users, invitationSvc: &invitedRegistrationInvitationService{}}
	r := gin.New()
	r.Use(errorCapture())
	r.POST("/auth/register-by-invite", h.RegisterByInvite)

	body := []byte(`{"token":"invite-token","email":"alice@example.com","username":"alice","password":"supersecret1"}`)
	req := httptest.NewRequest(http.MethodPost, "/auth/register-by-invite", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d body=%s", w.Code, w.Body.String())
	}
	if users.registered {
		t.Fatal("Register must not be called without consent")
	}
}
