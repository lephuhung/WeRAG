package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type userStatusService struct {
	interfaces.UserService
	users     map[string]*types.User
	setErr    error
	getErr    error
	setCalls  int
	updated   int
	gotActor  string
	gotActive bool
}

func (s *userStatusService) SetUserActive(_ context.Context, userID, actorID string, active bool) (*types.User, bool, error) {
	s.setCalls++
	s.gotActor, s.gotActive = actorID, active
	if s.setErr != nil {
		return nil, false, s.setErr
	}
	u, ok := s.users[userID]
	if !ok {
		return nil, false, repository.ErrUserNotFound
	}
	changed := u.IsActive != active
	u.IsActive = active
	return u, changed, nil
}

func (s *userStatusService) MarkEmailVerified(_ context.Context, userID string) (*types.User, bool, error) {
	u, ok := s.users[userID]
	if !ok {
		return nil, false, repository.ErrUserNotFound
	}
	if u.EmailVerifiedAt != nil {
		return u, false, nil
	}
	now := time.Now()
	u.EmailVerifiedAt = &now
	return u, true, nil
}

func (s *userStatusService) GetUserByID(_ context.Context, id string) (*types.User, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	u, ok := s.users[id]
	if !ok {
		return nil, repository.ErrUserNotFound
	}
	return u, nil
}

func (s *userStatusService) PromoteSystemAdmin(_ context.Context, userID, _ string) (*types.User, bool, error) {
	u, ok := s.users[userID]
	if !ok {
		return nil, false, repository.ErrUserNotFound
	}
	if u.IsSystemAdmin {
		return u, false, nil
	}
	if !u.IsActive {
		return nil, false, repository.ErrUserLocked
	}
	s.updated++
	u.IsSystemAdmin = true
	return u, true, nil
}

func (s *userStatusService) BuildLoginMemberships(context.Context, *types.User, *types.Tenant) []types.Membership {
	return nil
}

type fakeVerificationMailer struct {
	err   error
	calls int
}

func (f *fakeVerificationMailer) SendVerification(context.Context, *types.User) error {
	f.calls++
	return f.err
}

func userStatusRouter(h *SystemHandler, actorID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.UserIDContextKey, actorID)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.PUT("/system/admin/users/:user_id/active", h.SetUserActive)
	r.POST("/system/admin/users/:user_id/verify-email", h.VerifySystemUserEmail)
	r.POST("/system/admin/users/:user_id/resend-verification", h.ResendSystemUserVerification)
	return r
}

func doStatusJSON(t *testing.T, r *gin.Engine, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func newStatusUsers() map[string]*types.User {
	return map[string]*types.User{
		"u-1": {ID: "u-1", Username: "alice", Email: "alice@example.com", IsActive: true},
	}
}

func TestSetUserActiveLocksAndAuditsReason(t *testing.T) {
	users := &userStatusService{users: newStatusUsers()}
	audits := &capturingAuditService{}
	h := &SystemHandler{userSvc: users, auditSvc: audits}

	w, body := doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPut, "/system/admin/users/u-1/active",
		map[string]any{"is_active": false, "reason": "  nghỉ việc  "})
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if body["is_active"] != false || users.gotActor != "admin" || users.gotActive {
		t.Fatalf("body=%v actor=%q active=%v", body, users.gotActor, users.gotActive)
	}
	if _, ok := body["email_verified_at"]; !ok {
		t.Fatalf("response lacks email_verified_at: %v", body)
	}
	if len(audits.entries) != 1 || audits.entries[0].Action != types.AuditActionSystemUserDisabled {
		t.Fatalf("audit = %+v", audits.entries)
	}
	var details map[string]any
	_ = json.Unmarshal(audits.entries[0].Details, &details)
	if details["reason"] != "nghỉ việc" || details["changed"] != true || details["sessions_revoked"] != true {
		t.Fatalf("details = %v", details)
	}

	// unlock → system.user_enabled
	w, _ = doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPut, "/system/admin/users/u-1/active",
		map[string]any{"is_active": true})
	if w.Code != http.StatusOK || audits.entries[1].Action != types.AuditActionSystemUserEnabled {
		t.Fatalf("unlock status=%d audit=%+v", w.Code, audits.entries)
	}
	var unlockDetails map[string]any
	_ = json.Unmarshal(audits.entries[1].Details, &unlockDetails)
	if unlockDetails["changed"] != true || unlockDetails["sessions_revoked"] != nil {
		t.Fatalf("unlock details = %v", unlockDetails)
	}

	// unlocking an active account: no change, still audited (changed=false)
	w, _ = doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPut, "/system/admin/users/u-1/active",
		map[string]any{"is_active": true})
	if w.Code != http.StatusOK || len(audits.entries) != 3 {
		t.Fatalf("noop unlock status=%d audits=%d", w.Code, len(audits.entries))
	}
	var noop map[string]any
	_ = json.Unmarshal(audits.entries[2].Details, &noop)
	if audits.entries[2].Action != types.AuditActionSystemUserEnabled || noop["changed"] != false {
		t.Fatalf("noop audit = %+v %v", audits.entries[2], noop)
	}
}

func TestSetUserActiveRequiresIsActive(t *testing.T) {
	users := &userStatusService{users: newStatusUsers()}
	h := &SystemHandler{userSvc: users}
	w, _ := doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPut, "/system/admin/users/u-1/active",
		map[string]any{"reason": "x"})
	if w.Code != http.StatusBadRequest || users.setCalls != 0 {
		t.Fatalf("status=%d calls=%d", w.Code, users.setCalls)
	}
	w, _ = doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPut, "/system/admin/users/u-1/active",
		map[string]any{"is_active": false, "reason": strings.Repeat("a", 501)})
	if w.Code != http.StatusBadRequest || users.setCalls != 0 {
		t.Fatalf("long reason status=%d calls=%d", w.Code, users.setCalls)
	}
}

func TestSetUserActiveMapsGuards(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{repository.ErrCannotDisableSelf, http.StatusBadRequest, codeCannotLockSelf},
		{repository.ErrLastActiveSystemAdmin, http.StatusBadRequest, codeLastActiveSuperAdmin},
		{repository.ErrUserNotFound, http.StatusNotFound, codeUserNotFound},
		{repository.ErrActorNotActiveSystemAdmin, http.StatusForbidden, ""},
	}
	for _, tc := range cases {
		audits := &capturingAuditService{}
		h := &SystemHandler{userSvc: &userStatusService{users: newStatusUsers(), setErr: tc.err}, auditSvc: audits}
		w, body := doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPut, "/system/admin/users/admin/active",
			map[string]any{"is_active": false})
		if w.Code != tc.status || (tc.code != "" && body["code"] != tc.code) {
			t.Fatalf("%v: status=%d body=%v", tc.err, w.Code, body)
		}
		refusal := !errors.Is(tc.err, repository.ErrUserNotFound)
		if refusal {
			if len(audits.entries) != 1 || audits.entries[0].Action != types.AuditActionSystemUserLockRefused ||
				audits.entries[0].Outcome != types.AuditOutcomeDenied || audits.entries[0].TargetUserID != "admin" {
				t.Fatalf("%v: refusal audit = %+v", tc.err, audits.entries)
			}
		} else if len(audits.entries) != 0 {
			t.Fatalf("%v: unknown user wrote audit %+v", tc.err, audits.entries)
		}
	}
}

func TestVerifySystemUserEmail(t *testing.T) {
	users := &userStatusService{users: newStatusUsers()}
	audits := &capturingAuditService{}
	h := &SystemHandler{userSvc: users, auditSvc: audits}
	r := userStatusRouter(h, "admin")

	w, body := doStatusJSON(t, r, http.MethodPost, "/system/admin/users/u-1/verify-email", nil)
	if w.Code != http.StatusOK || body["email_verified_at"] == nil {
		t.Fatalf("status=%d body=%v", w.Code, body)
	}
	if len(audits.entries) != 1 || audits.entries[0].Action != types.AuditActionSystemUserEmailVerified {
		t.Fatalf("audit = %+v", audits.entries)
	}
	if w, _ := doStatusJSON(t, r, http.MethodPost, "/system/admin/users/nope/verify-email", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown user status=%d", w.Code)
	}
}

func TestResendSystemUserVerification(t *testing.T) {
	cases := []struct {
		name    string
		mailer  verificationMailer
		user    string
		locked  bool
		status  int
		code    string
		audited bool
	}{
		{"sent", &fakeVerificationMailer{}, "u-1", false, http.StatusOK, "", true},
		{"no mailer wired", nil, "u-1", false, http.StatusServiceUnavailable, codeEmailNotConfigured, false},
		{"smtp not configured", &fakeVerificationMailer{err: service.ErrEmailNotConfigured}, "u-1", false, http.StatusServiceUnavailable, codeEmailNotConfigured, false},
		{"cooldown", &fakeVerificationMailer{err: service.ErrEmailResendTooSoon}, "u-1", false, http.StatusTooManyRequests, codeEmailResendTooSoon, false},
		{"already verified", &fakeVerificationMailer{err: service.ErrEmailAlreadyVerified}, "u-1", false, http.StatusBadRequest, codeEmailAlreadyVerified, false},
		{"locked account", &fakeVerificationMailer{}, "u-1", true, http.StatusBadRequest, codeAccountLocked, false},
		{"unknown user", &fakeVerificationMailer{}, "nope", false, http.StatusNotFound, codeUserNotFound, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			users := newStatusUsers()
			users["u-1"].IsActive = !tc.locked
			audits := &capturingAuditService{}
			h := &SystemHandler{userSvc: &userStatusService{users: users}, auditSvc: audits, verificationMailer: tc.mailer}
			w, body := doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPost,
				"/system/admin/users/"+tc.user+"/resend-verification", nil)
			if w.Code != tc.status {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.code != "" && body["code"] != tc.code {
				t.Fatalf("code=%v want %s", body["code"], tc.code)
			}
			if got := len(audits.entries) == 1 && audits.entries[0].Action == types.AuditActionSystemUserVerificationSent; got != tc.audited {
				t.Fatalf("audited=%v want %v (%+v)", got, tc.audited, audits.entries)
			}
		})
	}
}

// A database failure while loading the user is a 500, not "user not found".
func TestResendSystemUserVerificationDBErrorIs500(t *testing.T) {
	h := &SystemHandler{
		userSvc:            &userStatusService{users: newStatusUsers(), getErr: errors.New("connection reset")},
		verificationMailer: &fakeVerificationMailer{},
	}
	w, _ := doStatusJSON(t, userStatusRouter(h, "admin"), http.MethodPost, "/system/admin/users/u-1/resend-verification", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestPromoteRefusesLockedAccount(t *testing.T) {
	users := newStatusUsers()
	users["u-1"].IsActive = false
	svc := &userStatusService{users: users}
	audits := &capturingAuditService{}
	h := &SystemHandler{userSvc: svc, auditSvc: audits}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/system/admin/promote", h.PromoteUserToSystemAdmin)
	w, body := doStatusJSON(t, r, http.MethodPost, "/system/admin/promote", map[string]string{"user_id": "u-1"})
	if w.Code != http.StatusBadRequest || body["code"] != codeAccountLocked {
		t.Fatalf("status=%d body=%v", w.Code, body)
	}
	if svc.updated != 0 || users["u-1"].IsSystemAdmin || len(audits.entries) != 0 {
		t.Fatalf("locked account promoted: updated=%d audits=%d", svc.updated, len(audits.entries))
	}
}

func TestPromoteUsesTargetedWriteAndAudits(t *testing.T) {
	svc := &userStatusService{users: newStatusUsers()}
	audits := &capturingAuditService{}
	h := &SystemHandler{userSvc: svc, auditSvc: audits}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/system/admin/promote", h.PromoteUserToSystemAdmin)
	for i, wantIdempotent := range []bool{false, true} {
		w, body := doStatusJSON(t, r, http.MethodPost, "/system/admin/promote", map[string]string{"user_id": "u-1"})
		if w.Code != http.StatusOK || body["is_system_admin"] != true {
			t.Fatalf("#%d status=%d body=%v", i, w.Code, body)
		}
		var d map[string]any
		_ = json.Unmarshal(audits.entries[i].Details, &d)
		if audits.entries[i].Action != types.AuditActionSystemAdminPromoted || d["idempotent"] != wantIdempotent {
			t.Fatalf("#%d audit=%+v %v", i, audits.entries[i], d)
		}
	}
	if svc.updated != 1 {
		t.Fatalf("promote writes = %d, want 1", svc.updated)
	}
}
