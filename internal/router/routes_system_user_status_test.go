package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/types"
)

// The account-state routes sit next to /users/reset-password and
// /users/create (static segments) and are SuperAdmin-only: a Tenant Admin
// gets 403 before any handler runs.
func TestSystemUserStatusRoutesForbidNonSuperAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	g := &rbacGuards{cfg: &config.Config{}}
	RegisterSystemAdminRoutes(engine.Group("/api/v1"), &handler.SystemHandler{}, nil, nil, nil, g)

	cases := []struct{ method, path string }{
		{http.MethodPut, "/api/v1/system/admin/users/u-1/active"},
		{http.MethodPost, "/api/v1/system/admin/users/u-1/verify-email"},
		{http.MethodPost, "/api/v1/system/admin/users/u-1/resend-verification"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"is_active":false}`))
		req.Header.Set("Content-Type", "application/json")
		ctx := types.WithCaller(req.Context(), types.Caller{TenantID: 1, UserID: "tenant-admin", Role: types.TenantRoleAdmin})
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req.WithContext(ctx))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s as tenant admin = %d, want 403", tc.method, tc.path, w.Code)
		}
	}
}

// No API-key policy is declared for the account-state routes: the /api/v1
// gate refuses every key — organization and platform, full access — before
// the SuperAdmin guard (which would let a platform key through).
func TestSystemUserStatusRoutesRefuseAPIKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	scopes := []types.TenantAPIKeyScope{
		{KeyID: 1, FullAccess: true},
		{KeyID: 2, FullAccess: true, ScopeType: types.APIKeyScopePlatform},
	}
	for _, scope := range scopes {
		g := &rbacGuards{cfg: &config.Config{}}
		gate := g.ensureAPIKeyAuthorizer()
		engine := gin.New()
		engine.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(types.WithTenantAPIKeyScope(c.Request.Context(), scope))
			c.Next()
		})
		v1 := engine.Group("/api/v1", gate.Middleware())
		RegisterSystemAdminRoutes(v1, &handler.SystemHandler{}, nil, nil, nil, g)
		for _, tc := range []struct{ method, path string }{
			{http.MethodPut, "/api/v1/system/admin/users/u-1/active"},
			{http.MethodPost, "/api/v1/system/admin/users/u-1/verify-email"},
			{http.MethodPost, "/api/v1/system/admin/users/u-1/resend-verification"},
		} {
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"is_active":false}`)))
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s %s with API key %+v = %d, want 403", tc.method, tc.path, scope, w.Code)
			}
		}
	}
}
