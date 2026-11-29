package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// ctxUserService answers GetCurrentUser with a fixed account, as the auth
// middleware would from the token.
type ctxUserService struct {
	interfaces.UserService
	user *types.User
}

func (s *ctxUserService) GetCurrentUser(context.Context) (*types.User, error) { return s.user, nil }

func newAccountSelfTestRouter(t *testing.T, caller *types.User) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{},
		&types.Session{}, &types.Message{}))
	hash, _ := bcrypt.GenerateFromPassword([]byte("Passw0rd!"), bcrypt.MinCost)
	caller.PasswordHash = string(hash)
	caller.IsActive = true
	require.NoError(t, db.Omit("tenant_id").Create(caller).Error)
	h := NewAccountSelfHandler(&ctxUserService{user: caller}, nil,
		service.NewAccountDeletionService(db, nil, nil, nil, nil), service.NewAccountExportService(db), nil, nil)
	r := gin.New()
	r.Use(errorCapture())
	r.POST("/auth/me/delete", h.DeleteMyAccount)
	r.DELETE("/system/admin/users/:user_id", h.AdminDeleteUser)
	r.GET("/auth/me/export", h.ExportMyData)
	r.GET("/auth/me/delete/preview", h.PreviewMyAccountDeletion)
	return r, db
}

func post(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestDeleteMyAccountNeedsPasswordAndSecondFactor(t *testing.T) {
	r, db := newAccountSelfTestRouter(t, &types.User{ID: "u1", Username: "an", Email: "an@example.com",
		TwoFactorEnabled: true, TOTPSecret: "JBSWY3DPEHPK3PXP"})

	w := post(r, http.MethodPost, "/auth/me/delete", `{"password":"wrong"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	w = post(r, http.MethodPost, "/auth/me/delete", `{"password":"Passw0rd!"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, "2FA on: a code is required")
	require.Contains(t, w.Body.String(), "two-factor")
	w = post(r, http.MethodPost, "/auth/me/delete", `{"password":"Passw0rd!","totp_code":"000000"}`)
	require.Equal(t, http.StatusBadRequest, w.Code)

	var n int64
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", "u1").Count(&n).Error)
	require.Equal(t, int64(1), n, "nothing deleted")
}

func TestDeleteMyAccountSucceedsWithPassword(t *testing.T) {
	r, db := newAccountSelfTestRouter(t, &types.User{ID: "u1", Username: "an", Email: "an@example.com"})
	w := post(r, http.MethodPost, "/auth/me/delete", `{"password":"Passw0rd!"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var n int64
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", "u1").Count(&n).Error)
	require.Zero(t, n)
}

func TestAdminDeleteRefusesSelfAndSuperAdmin(t *testing.T) {
	r, db := newAccountSelfTestRouter(t, &types.User{ID: "root", Username: "root", Email: "root@example.com", IsSystemAdmin: true})
	w := post(r, http.MethodDelete, "/system/admin/users/root", "")
	require.Equal(t, http.StatusForbidden, w.Code)

	require.NoError(t, db.Create(&types.User{ID: "root2", Username: "root2", Email: "r2@example.com", PasswordHash: "x", IsActive: true, IsSystemAdmin: true}).Error)
	w = post(r, http.MethodDelete, "/system/admin/users/root2", "")
	require.Equal(t, http.StatusForbidden, w.Code, "revoke the SuperAdmin role first")

	require.NoError(t, db.Create(&types.User{ID: "u9", Username: "u9", Email: "u9@example.com", PasswordHash: "x", IsActive: true}).Error)
	w = post(r, http.MethodDelete, "/system/admin/users/u9", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = post(r, http.MethodDelete, "/system/admin/users/u9", "")
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestExportMyDataStreamsZipOncePerMinute(t *testing.T) {
	r, _ := newAccountSelfTestRouter(t, &types.User{ID: "u1", Username: "an", Email: "an@example.com"})
	w := post(r, http.MethodGet, "/auth/me/export", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "application/zip", w.Header().Get("Content-Type"))
	require.Contains(t, w.Header().Get("Content-Disposition"), ".zip")
	require.Equal(t, "PK", w.Body.String()[:2])
	w = post(r, http.MethodGet, "/auth/me/export", "")
	require.Equal(t, http.StatusTooManyRequests, w.Code)
}

func TestReauthLimitOnDelete(t *testing.T) {
	r, _ := newAccountSelfTestRouter(t, &types.User{ID: "u1", Username: "an", Email: "an@example.com"})
	for i := 0; i < reauthMaxFailures; i++ {
		w := post(r, http.MethodPost, "/auth/me/delete", `{"password":"wrong"}`)
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
	w := post(r, http.MethodPost, "/auth/me/delete", `{"password":"Passw0rd!"}`)
	require.Equal(t, http.StatusTooManyRequests, w.Code, "blocked even with the right password")
}

func TestReauthLimiterWindow(t *testing.T) {
	l := newReauthLimiter()
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	for i := 0; i < reauthMaxFailures; i++ {
		l.Fail("k")
	}
	require.True(t, l.Blocked("k"))
	require.False(t, l.Blocked("other"))
	now = now.Add(reauthWindow + time.Second)
	require.False(t, l.Blocked("k"), "failures expire")
	require.Empty(t, l.fails, "pruned")
}

func TestExportFailureDoesNotSpendCooldown(t *testing.T) {
	r, db := newAccountSelfTestRouter(t, &types.User{ID: "u1", Username: "an", Email: "an@example.com"})
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = 'u1'").Error) // Prepare fails before any byte
	w := post(r, http.MethodGet, "/auth/me/export", "")
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.NotEqual(t, "application/zip", w.Header().Get("Content-Type"))
	w = post(r, http.MethodGet, "/auth/me/export", "")
	require.NotEqual(t, http.StatusTooManyRequests, w.Code, "a failed export is not counted")
}

func TestPreviewMyAccountDeletion(t *testing.T) {
	r, _ := newAccountSelfTestRouter(t, &types.User{ID: "u1", Username: "an", Email: "an@example.com"})
	w := post(r, http.MethodGet, "/auth/me/delete/preview", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"has_password":true`)
}
