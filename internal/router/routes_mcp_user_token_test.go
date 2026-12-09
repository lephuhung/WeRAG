package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/mcpserver"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type recordingEndpointAuthService struct {
	interfaces.MCPEndpointService
	calls int
}

func (s *recordingEndpointAuthService) Authenticate(context.Context, string, string) (*types.MCPEndpoint, error) {
	s.calls++
	return nil, service.ErrMCPEndpointTokenInvalid
}

type recordingUserTokenService struct {
	interfaces.MCPUserTokenService
	authCalls int
	created   []uint64 // tenant of each create
}

func (s *recordingUserTokenService) Authenticate(context.Context, string) (*types.MCPUserToken, error) {
	s.authCalls++
	return nil, service.ErrMCPUserTokenInvalid
}

func (s *recordingUserTokenService) List(context.Context, string) ([]*types.MCPUserToken, error) {
	return []*types.MCPUserToken{}, nil
}

func (s *recordingUserTokenService) Create(
	_ context.Context, userID string, tenantID uint64, name string, _ int,
) (*types.MCPUserToken, string, error) {
	s.created = append(s.created, tenantID)
	return &types.MCPUserToken{ID: "t1", UserID: userID, TenantID: tenantID, Name: name, CreatedAt: time.Now()},
		"mcpu_plain", nil
}

func (s *recordingUserTokenService) Revoke(context.Context, string, string) error {
	return service.ErrMCPUserTokenNotFound
}

func (s *recordingUserTokenService) GetOrgMemberKBAccess(context.Context, uint64) (bool, error) {
	return false, nil
}

func (s *recordingUserTokenService) SetOrgMemberKBAccess(context.Context, uint64, bool) error {
	return nil
}

type stubUserServiceForRoutes struct{ interfaces.UserService }

// /mcp (personal tokens) and /mcp/:endpoint_id (organization endpoints) are
// both mounted, each reaching its own auth only.
func TestMCPUserTokenRouteSitsBesideEndpointRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	srv := mcpserver.NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	endpoints := &recordingEndpointAuthService{}
	tokens := &recordingUserTokenService{}
	RegisterMCPServerRoutes(engine, srv, endpoints, nil)
	RegisterMCPUserTokenServerRoutes(engine, srv, tokens, nil, &stubUserServiceForRoutes{}, nil, nil)

	routes := map[string]bool{}
	for _, r := range engine.Routes() {
		routes[r.Method+" "+r.Path] = true
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		require.Truef(t, routes[method+" /mcp/:endpoint_id"], "%s /mcp/:endpoint_id", method)
		require.Truef(t, routes[method+" /mcp"], "%s /mcp", method)
	}

	serve := func(path, auth string) int {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusUnauthorized, serve("/mcp", "Bearer mcpu_abc"))
	require.Equal(t, 1, tokens.authCalls)
	require.Equal(t, 0, endpoints.calls)

	require.Equal(t, http.StatusUnauthorized, serve("/mcp/ep-1", "Bearer mcp_abc"))
	require.Equal(t, 1, endpoints.calls)
	require.Equal(t, 1, tokens.authCalls)

	// an endpoint token on /mcp is refused before any lookup
	require.Equal(t, http.StatusUnauthorized, serve("/mcp", "Bearer mcp_abc"))
	require.Equal(t, 1, tokens.authCalls)
}

func TestMCPUserTokenServerRoutesNeedTheirServices(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	srv := mcpserver.NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	RegisterMCPUserTokenServerRoutes(engine, srv, nil, nil, &stubUserServiceForRoutes{}, nil, nil)
	require.Empty(t, engine.Routes())
}

// newMCPTokenRoutesEngine mounts the token management routes behind a fixed
// auth context (like newGuestChatEngine).
func newMCPTokenRoutesEngine(t *testing.T, tenant *types.Tenant, role types.TenantRole, apiKey bool,
	svc *recordingUserTokenService,
) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	enabled := true
	guards := &rbacGuards{cfg: &config.Config{Tenant: &config.TenantConfig{EnableRBAC: &enabled}}}
	r := gin.New()
	r.Use(middleware.ErrorHandler())
	r.Use(func(c *gin.Context) {
		ctx := types.WithCaller(c.Request.Context(), types.Caller{TenantID: tenant.ID, UserID: "u1", Role: role})
		ctx = context.WithValue(ctx, types.UserIDContextKey, "u1")
		ctx = context.WithValue(ctx, types.TenantIDContextKey, tenant.ID)
		ctx = context.WithValue(ctx, types.TenantInfoContextKey, tenant)
		ctx = types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: "u1"})
		if apiKey {
			ctx = types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{FullAccess: true})
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterMCPUserTokenRoutes(r.Group("/api/v1"), handler.NewMCPUserTokenHandler(svc), guards)
	return r
}

func TestMCPUserTokenManagementRoutes(t *testing.T) {
	org := &types.Tenant{ID: 5, Name: "Org", Kind: types.TenantKindWorkspace}
	body := `{"name":"Claude Code"}`
	cases := []struct {
		name       string
		tenant     *types.Tenant
		role       types.TenantRole
		apiKey     bool
		method     string
		path       string
		want       int
		wantTenant *uint64
	}{
		{"member lists", org, types.TenantRoleMember, false, http.MethodGet, "/api/v1/me/mcp-tokens", http.StatusOK, nil},
		{"member creates in the org", org, types.TenantRoleMember, false, http.MethodPost, "/api/v1/me/mcp-tokens",
			http.StatusCreated, ptrUint64(5)},
		{"portal guest creates with tenant 0", portalTenant(), "", false, http.MethodPost, "/api/v1/me/mcp-tokens",
			http.StatusCreated, ptrUint64(0)},
		{"portal guest lists", portalTenant(), "", false, http.MethodGet, "/api/v1/me/mcp-tokens", http.StatusOK, nil},
		{"someone else's id is 404", org, types.TenantRoleMember, false, http.MethodDelete, "/api/v1/me/mcp-tokens/x",
			http.StatusNotFound, nil},
		{"roleless outside the portal is refused", org, "", false, http.MethodGet, "/api/v1/me/mcp-tokens",
			http.StatusForbidden, nil},
		{"an API key cannot list", org, types.TenantRoleMember, true, http.MethodGet, "/api/v1/me/mcp-tokens",
			http.StatusForbidden, nil},
		{"an API key cannot create", org, types.TenantRoleMember, true, http.MethodPost, "/api/v1/me/mcp-tokens",
			http.StatusForbidden, nil},
		{"member cannot read the org switch", org, types.TenantRoleMember, false, http.MethodGet,
			"/api/v1/tenant/mcp-access", http.StatusForbidden, nil},
		{"member cannot flip the org switch", org, types.TenantRoleMember, false, http.MethodPut,
			"/api/v1/tenant/mcp-access", http.StatusForbidden, nil},
		{"admin reads the org switch", org, types.TenantRoleAdmin, false, http.MethodGet,
			"/api/v1/tenant/mcp-access", http.StatusOK, nil},
		{"guest cannot touch the org switch", portalTenant(), "", false, http.MethodGet,
			"/api/v1/tenant/mcp-access", http.StatusForbidden, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &recordingUserTokenService{}
			engine := newMCPTokenRoutesEngine(t, tc.tenant, tc.role, tc.apiKey, svc)
			reqBody := ""
			if tc.method == http.MethodPost {
				reqBody = body
			}
			rec := serveGuest(engine, tc.method, tc.path, reqBody)
			require.Equalf(t, tc.want, rec.Code, "body=%s", rec.Body.String())
			if tc.wantTenant != nil {
				require.Equal(t, []uint64{*tc.wantTenant}, svc.created)
				require.Contains(t, rec.Body.String(), `"token":"mcpu_plain"`)
			}
		})
	}
	// the admin flips the switch with an explicit boolean only
	svc := &recordingUserTokenService{}
	engine := newMCPTokenRoutesEngine(t, org, types.TenantRoleAdmin, false, svc)
	require.Equal(t, http.StatusOK, serveGuest(engine, http.MethodPut, "/api/v1/tenant/mcp-access",
		`{"member_kb_access":true}`).Code)
	require.Equal(t, http.StatusBadRequest, serveGuest(engine, http.MethodPut, "/api/v1/tenant/mcp-access", `{}`).Code)
}

// Every /me/mcp-tokens route is in auth's guest list, so a Guest is placed
// in the portal for them.
func TestMCPUserTokenRoutesAreGuestChatRoutes(t *testing.T) {
	engine := newMCPTokenRoutesEngine(t, portalTenant(), "", false, &recordingUserTokenService{})
	seen := 0
	for _, route := range engine.Routes() {
		path := route.Path
		if path == "/api/v1/me/mcp-tokens/:id" {
			path = "/api/v1/me/mcp-tokens/t1"
		}
		isGuestRoute := path == "/api/v1/me/mcp-tokens" || path == "/api/v1/me/mcp-tokens/t1"
		require.Equalf(t, isGuestRoute, middleware.IsGuestChatAPI(path, route.Method), "%s %s", route.Method, route.Path)
		if isGuestRoute {
			seen++
		}
	}
	require.Equal(t, 3, seen)
}

func ptrUint64(v uint64) *uint64 { return &v }
