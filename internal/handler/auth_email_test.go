package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/mailer"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type emailTestSettings struct {
	interfaces.SystemSettingService
	values map[string]any
}

func (s *emailTestSettings) GetBool(_ context.Context, key, _ string, def bool) bool {
	if v, ok := s.values[key].(bool); ok {
		return v
	}
	return def
}
func (s *emailTestSettings) GetString(_ context.Context, key, _ string, def string) string {
	if v, ok := s.values[key].(string); ok {
		return v
	}
	return def
}
func (s *emailTestSettings) GetInt(_ context.Context, key, _ string, def int64) int64 {
	if v, ok := s.values[key].(int64); ok {
		return v
	}
	return def
}

// recordingSender keeps the mails instead of talking SMTP.
type recordingSender struct{ sent []mailer.Message }

func (r *recordingSender) Send(_ context.Context, _ mailer.Config, msg mailer.Message) error {
	r.sent = append(r.sent, msg)
	return nil
}

func newAccountEmailTestRouter(t *testing.T) (*gin.Engine, *gorm.DB, *recordingSender) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.UserEmailToken{}, &types.AuthToken{}))
	settings := &emailTestSettings{values: map[string]any{
		types.SMTPEnabledSettingKey:     true,
		types.SMTPHostSettingKey:        "smtp.example.com",
		types.SMTPFromAddressSettingKey: "no-reply@example.com",
	}}
	users := repository.NewUserRepository(db)
	notifier := service.NewEmailNotifier(&config.Config{FrontendBaseURL: "https://ai.example.vn"}, settings, users, nil, nil, nil, nil)
	sender := &recordingSender{}
	notifier.SetSenderForTest(sender)
	notifier.SetAsyncForTest(func(fn func()) { fn() })
	svc := service.NewAccountEmailService(users, repository.NewUserEmailTokenRepository(db), repository.NewAuthTokenRepository(db), settings, notifier)
	h := NewAccountEmailHandler(svc, &config.Config{}, settings)
	r := gin.New()
	r.Use(errorCapture())
	r.POST("/auth/email/verify", h.VerifyEmail)
	r.POST("/auth/email/resend", h.ResendVerification)
	r.POST("/auth/password/forgot", h.ForgotPassword)
	r.POST("/auth/password/reset", h.ResetPassword)
	return r, db, sender
}

func postJSON(t *testing.T, r *gin.Engine, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func tokenOf(t *testing.T, m mailer.Message) string {
	t.Helper()
	i := strings.Index(m.Text, "?token=")
	require.GreaterOrEqual(t, i, 0)
	return strings.Fields(m.Text[i+len("?token="):])[0]
}

func TestAccountEmailHandlerFlows(t *testing.T) {
	r, db, sender := newAccountEmailTestRouter(t)
	require.NoError(t, db.Omit("tenant_id").Create(&types.User{ID: "u1", Username: "u1", Email: "an@example.com", PasswordHash: "x", IsActive: true}).Error)

	// resend: same 200 for a stranger and for the account, one mail only
	require.Equal(t, http.StatusOK, postJSON(t, r, "/auth/email/resend", map[string]string{"email": "nobody@example.com"}).Code)
	require.Empty(t, sender.sent)
	require.Equal(t, http.StatusOK, postJSON(t, r, "/auth/email/resend", map[string]string{"email": "an@example.com"}).Code)
	require.Len(t, sender.sent, 1)
	// too soon → same 200, no second mail (no account enumeration)
	require.Equal(t, http.StatusOK, postJSON(t, r, "/auth/email/resend", map[string]string{"email": "an@example.com"}).Code)
	require.Len(t, sender.sent, 1)
	// bad address → 400
	require.Equal(t, http.StatusBadRequest, postJSON(t, r, "/auth/email/resend", map[string]string{"email": "not-an-email"}).Code)

	// verify: bad token 400, good token 200, reuse 400
	require.Equal(t, http.StatusBadRequest, postJSON(t, r, "/auth/email/verify", map[string]string{"token": "nope"}).Code)
	w := postJSON(t, r, "/auth/email/verify", map[string]string{"token": tokenOf(t, sender.sent[0])})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"email":"an@example.com"`)
	require.Equal(t, http.StatusBadRequest, postJSON(t, r, "/auth/email/verify", map[string]string{"token": tokenOf(t, sender.sent[0])}).Code)
	var u types.User
	require.NoError(t, db.Where("id = ?", "u1").Take(&u).Error)
	require.NotNil(t, u.EmailVerifiedAt)

	// forgot: silent for a stranger, mail for the account
	require.Equal(t, http.StatusOK, postJSON(t, r, "/auth/password/forgot", map[string]string{"email": "nobody@example.com"}).Code)
	require.Equal(t, http.StatusOK, postJSON(t, r, "/auth/password/forgot", map[string]string{"email": "an@example.com"}).Code)
	require.Len(t, sender.sent, 2)
	require.Contains(t, sender.sent[1].Text, "/reset-password?token=")
	tok := tokenOf(t, sender.sent[1])

	// reset: weak password 400 (link kept), then OK, then spent
	w = postJSON(t, r, "/auth/password/reset", map[string]string{"token": tok, "new_password": "short"})
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "password must")
	w = postJSON(t, r, "/auth/password/reset", map[string]string{"token": tok, "new_password": "NewPassw0rd"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, http.StatusBadRequest, postJSON(t, r, "/auth/password/reset", map[string]string{"token": tok, "new_password": "NewPassw0rd"}).Code)
	require.NoError(t, db.Where("id = ?", "u1").Take(&u).Error)
	require.NotEqual(t, "x", u.PasswordHash)
	_ = time.Now
}
