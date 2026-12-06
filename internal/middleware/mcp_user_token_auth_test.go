package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/access"
	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// mcpTokenTenants: 7 and 9 are organizations, 8 is disabled, 12 a
// configuration profile, plus the public portal.
func mcpTokenTenants() *portalTenantService {
	return &portalTenantService{tenants: map[uint64]*types.Tenant{
		7:            {ID: 7, Name: "Sở Tư pháp", Kind: types.TenantKindWorkspace},
		8:            {ID: 8, Name: "Đã khoá", Kind: types.TenantKindWorkspace, Status: "disabled"},
		9:            {ID: 9, Name: "Phòng khác", Kind: types.TenantKindWorkspace},
		12:           {ID: 12, Name: "Hồ sơ cấu hình", Kind: types.TenantKindConfigProfile},
		testPortalID: {ID: testPortalID, Name: "Tra cứu công khai", Kind: types.TenantKindPublicPortal},
	}}
}

func TestResolveMCPUserTokenSession(t *testing.T) {
	active := func(id string, superAdmin bool) *types.User {
		return &types.User{ID: id, IsActive: true, IsSystemAdmin: superAdmin, CanUploadLegalDocuments: superAdmin,
			CanAccessAllTenants: superAdmin}
	}
	cases := []struct {
		name     string
		user     *types.User
		tokenTen uint64
		seed     func(m *fakeMemberService)
		wantErr  error
		wantTen  uint64
		wantRole types.TenantRole
	}{
		{
			name: "member in the token's organization", user: active("u1", false), tokenTen: 7,
			seed:    func(m *fakeMemberService) { m.seedActive("u1", 7, types.TenantRoleMember) },
			wantTen: 7, wantRole: types.TenantRoleMember,
		},
		{
			name: "admin keeps the admin role", user: active("u1", false), tokenTen: 7,
			seed:    func(m *fakeMemberService) { m.seedActive("u1", 7, types.TenantRoleAdmin) },
			wantTen: 7, wantRole: types.TenantRoleAdmin,
		},
		{
			name: "guest token runs in the portal", user: active("g1", false), tokenTen: 0,
			seed: func(*fakeMemberService) {}, wantTen: testPortalID,
		},
		{
			name: "removed member with no membership left becomes a guest", user: active("u1", false), tokenTen: 7,
			seed: func(*fakeMemberService) {}, wantTen: testPortalID,
		},
		{
			name: "removed member who is a member elsewhere must make a new token", user: active("u1", false), tokenTen: 7,
			seed:    func(m *fakeMemberService) { m.seedActive("u1", 9, types.TenantRoleMember) },
			wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "suspended membership does not count", user: active("u1", false), tokenTen: 7,
			seed: func(m *fakeMemberService) {
				m.seedActive("u1", 7, types.TenantRoleMember)
				m.members[memberKey("u1", 7)].Status = types.TenantMemberStatusSuspended
				m.seedActive("u1", 9, types.TenantRoleMember)
			},
			wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "disabled organization", user: active("u1", false), tokenTen: 8,
			seed: func(m *fakeMemberService) {
				m.seedActive("u1", 8, types.TenantRoleMember)
				m.seedActive("u1", 9, types.TenantRoleMember)
			},
			wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "hidden tenant is never an organization", user: active("u1", false), tokenTen: 12,
			seed: func(m *fakeMemberService) {
				m.seedActive("u1", 12, types.TenantRoleMember)
				m.seedActive("u1", 9, types.TenantRoleMember)
			},
			wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "deleted organization of a member elsewhere", user: active("u1", false), tokenTen: 11,
			seed: func(m *fakeMemberService) {
				m.seedActive("u1", 11, types.TenantRoleMember)
				m.seedActive("u1", 9, types.TenantRoleMember)
			},
			wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "superadmin member gets the member role only", user: active("sa", true), tokenTen: 7,
			seed:    func(m *fakeMemberService) { m.seedActive("sa", 7, types.TenantRoleMember) },
			wantTen: 7, wantRole: types.TenantRoleMember,
		},
		{
			name: "superadmin without membership is refused, never a guest", user: active("sa", true), tokenTen: 7,
			seed: func(*fakeMemberService) {}, wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "superadmin guest-style token is refused", user: active("sa", true), tokenTen: 0,
			seed: func(*fakeMemberService) {}, wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "disabled user", user: &types.User{ID: "u1", IsActive: false}, tokenTen: 7,
			seed:    func(m *fakeMemberService) { m.seedActive("u1", 7, types.TenantRoleMember) },
			wantErr: errMCPTokenUserInactive,
		},
		{
			name: "synthetic user", user: &types.User{ID: "system-7", IsActive: true}, tokenTen: 7,
			seed: func(*fakeMemberService) {}, wantErr: errMCPTokenUserInactive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			members := newFakeMemberService()
			tc.seed(members)
			tok := &types.MCPUserToken{ID: "tok-1", UserID: tc.user.ID, TenantID: tc.tokenTen}
			s, err := resolveMCPUserTokenSession(context.Background(), mcpTokenTenants(), members, tok, tc.user)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if s.TenantID != tc.wantTen || s.Tenant == nil || s.Tenant.ID != tc.wantTen || s.Role != tc.wantRole {
				t.Fatalf("session tenant=%d role=%q, want %d %q", s.TenantID, s.Role, tc.wantTen, tc.wantRole)
			}
			if s.Principal.Type != types.PrincipalWebUser || s.Principal.ID != tc.user.ID || s.User.ID != tc.user.ID {
				t.Fatalf("not a human session of the person: %+v", s.Principal)
			}
			if s.APIKeyScope != nil {
				t.Fatal("a personal token session must carry no API-key scope")
			}
			if s.SystemAdmin || s.LegalUploader || s.User.IsSystemAdmin || s.User.CanAccessAllTenants ||
				s.User.CanUploadLegalDocuments {
				t.Fatalf("platform authority leaked: %+v", s)
			}
		})
	}
}

// failingTenants fails GetTenantByID / GetTenantsByIDs with the given errors.
type failingTenants struct {
	*portalTenantService
	getErr  error
	listErr error
}

func (f *failingTenants) GetTenantByID(ctx context.Context, id uint64) (*types.Tenant, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.portalTenantService.GetTenantByID(ctx, id)
}

func (f *failingTenants) GetTenantsByIDs(ctx context.Context, ids []uint64) (map[uint64]*types.Tenant, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.portalTenantService.GetTenantsByIDs(ctx, ids)
}

// withoutTenant drops a tenant, as a deleted one is missing from every lookup.
func withoutTenant(f *portalTenantService, id uint64) *portalTenantService {
	delete(f.tenants, id)
	return f
}

type failingMemberList struct {
	*fakeMemberService
	err error
}

func (f *failingMemberList) ListByUser(context.Context, string) ([]*types.TenantMember, error) {
	return nil, f.err
}

// Only a missing organization falls through to the Guest check; a failed
// lookup surfaces as an error (500), never as "create a new token" (403).
func TestResolveMCPUserTokenSessionLookupFailures(t *testing.T) {
	dbDown := errors.New("connection refused")
	user := &types.User{ID: "u1", IsActive: true}
	cases := []struct {
		name      string
		tenantID  uint64
		tenants   interfaces.TenantService
		members   func() interfaces.TenantMemberService
		wantErr   error // nil: success expected
		wantOther bool  // an error that is none of the sentinels
		wantTen   uint64
	}{
		{
			name: "organization lookup fails for an active member", tenantID: 7,
			tenants: &failingTenants{portalTenantService: mcpTokenTenants(), getErr: dbDown},
			members: func() interfaces.TenantMemberService {
				m := newFakeMemberService()
				m.seedActive("u1", 7, types.TenantRoleMember)
				return m
			},
			wantOther: true,
		},
		{
			name: "organization not found falls through to the Guest check", tenantID: 7,
			tenants: &failingTenants{portalTenantService: withoutTenant(mcpTokenTenants(), 7), getErr: apprepo.ErrTenantNotFound},
			members: func() interfaces.TenantMemberService {
				m := newFakeMemberService()
				m.seedActive("u1", 7, types.TenantRoleMember)
				return m
			},
			wantTen: testPortalID,
		},
		{
			name: "organization not found, member elsewhere", tenantID: 7,
			tenants: &failingTenants{portalTenantService: mcpTokenTenants(), getErr: apprepo.ErrTenantNotFound},
			members: func() interfaces.TenantMemberService {
				m := newFakeMemberService()
				m.seedActive("u1", 7, types.TenantRoleMember)
				m.seedActive("u1", 9, types.TenantRoleMember)
				return m
			},
			wantErr: errMCPTokenOrgUnavailable,
		},
		{
			name: "membership lookup fails", tenantID: 7, tenants: mcpTokenTenants(),
			members: func() interfaces.TenantMemberService {
				m := newFakeMemberService()
				m.failGet = dbDown
				return m
			},
			wantOther: true,
		},
		{
			name: "guest check cannot list memberships", tenantID: 0, tenants: mcpTokenTenants(),
			members: func() interfaces.TenantMemberService {
				return &failingMemberList{fakeMemberService: newFakeMemberService(), err: dbDown}
			},
			wantOther: true,
		},
		{
			name: "guest check cannot load tenants", tenantID: 0,
			tenants: &failingTenants{portalTenantService: mcpTokenTenants(), listErr: dbDown},
			members: func() interfaces.TenantMemberService {
				m := newFakeMemberService()
				m.seedActive("u1", 9, types.TenantRoleMember)
				return m
			},
			wantOther: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := &types.MCPUserToken{ID: "t", UserID: "u1", TenantID: tc.tenantID}
			s, err := resolveMCPUserTokenSession(context.Background(), tc.tenants, tc.members(), tok, user)
			switch {
			case tc.wantOther:
				if err == nil || errors.Is(err, errMCPTokenOrgUnavailable) || errors.Is(err, errMCPTokenUserInactive) ||
					errors.Is(err, errMCPTokenPortalUnavailable) {
					t.Fatalf("err = %v, want a lookup error (500 path)", err)
				}
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			default:
				if err != nil || s.TenantID != tc.wantTen {
					t.Fatalf("session tenant=%d err=%v, want %d", s.TenantID, err, tc.wantTen)
				}
			}
		})
	}
}

// isGuestUser keeps failing closed for its existing caller (tryGuestChat).
func TestIsGuestUserStillFailsClosed(t *testing.T) {
	members := &failingMemberList{fakeMemberService: newFakeMemberService(), err: errors.New("down")}
	if isGuestUser(context.Background(), &types.User{ID: "u1", IsActive: true}, members, mcpTokenTenants()) {
		t.Fatal("a lookup failure must not make a Guest")
	}
}

func TestResolveMCPUserTokenSessionNoPortal(t *testing.T) {
	tenants := mcpTokenTenants()
	tenants.noPortal = true
	tok := &types.MCPUserToken{ID: "t", UserID: "g1"}
	_, err := resolveMCPUserTokenSession(context.Background(), tenants, newFakeMemberService(), tok,
		&types.User{ID: "g1", IsActive: true})
	if !errors.Is(err, errMCPTokenPortalUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveMCPUserTokenSessionKeepsUserRow(t *testing.T) {
	members := newFakeMemberService()
	members.seedActive("sa", 7, types.TenantRoleAdmin)
	user := &types.User{ID: "sa", IsActive: true, IsSystemAdmin: true}
	if _, err := resolveMCPUserTokenSession(context.Background(), mcpTokenTenants(), members,
		&types.MCPUserToken{UserID: "sa", TenantID: 7}, user); err != nil {
		t.Fatal(err)
	}
	if !user.IsSystemAdmin {
		t.Fatal("the caller's user row must not be modified")
	}
}

// --- the gin middleware -----------------------------------------------

type fakeMCPUserTokens struct {
	interfaces.MCPUserTokenService
	tokens map[string]*types.MCPUserToken
	err    map[string]error
}

func (f *fakeMCPUserTokens) Authenticate(_ context.Context, token string) (*types.MCPUserToken, error) {
	if err, ok := f.err[token]; ok {
		return nil, err
	}
	if tok, ok := f.tokens[token]; ok {
		return tok, nil
	}
	return nil, service.ErrMCPUserTokenInvalid
}

type fakeMCPUsers struct {
	interfaces.UserService
	users map[string]*types.User
}

func (f *fakeMCPUsers) GetUserByID(_ context.Context, id string) (*types.User, error) {
	if u, ok := f.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, errors.New("user not found")
}

type mcpAuthEcho struct {
	TenantID   uint64 `json:"tenant_id"`
	Role       string `json:"role"`
	EndpointID string `json:"endpoint_id"`
	Tools      int    `json:"tools"`
	Rate       int    `json:"rate"`
	TokenID    string `json:"token_id"`
	Human      bool   `json:"human"`
	SuperAdmin bool   `json:"superadmin"`
	PortalGst  bool   `json:"portal_guest"`
	Error      string `json:"error"`
}

func runMCPUserTokenAuth(t *testing.T, authHeader string, members *fakeMemberService) (int, mcpAuthEcho, http.Header) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tokens := &fakeMCPUserTokens{
		tokens: map[string]*types.MCPUserToken{
			"mcpu_member":   {ID: "t-member", UserID: "u1", TenantID: 7},
			"mcpu_guest":    {ID: "t-guest", UserID: "g1"},
			"mcpu_disabled": {ID: "t-dis", UserID: "off", TenantID: 7},
			"mcpu_deleted":  {ID: "t-del", UserID: "gone", TenantID: 7},
			"mcpu_sa":       {ID: "t-sa", UserID: "sa", TenantID: 7},
		},
		err: map[string]error{"mcpu_expired": service.ErrMCPUserTokenExpired},
	}
	users := &fakeMCPUsers{users: map[string]*types.User{
		"u1":  {ID: "u1", IsActive: true},
		"g1":  {ID: "g1", IsActive: true},
		"off": {ID: "off", IsActive: false},
		"sa":  {ID: "sa", IsActive: true, IsSystemAdmin: true},
	}}
	r := gin.New()
	r.POST("/mcp", MCPUserTokenAuth(tokens, users, mcpTokenTenants(), members), func(c *gin.Context) {
		ctx := c.Request.Context()
		caller := types.CallerFromContext(ctx)
		out := mcpAuthEcho{TenantID: caller.TenantID, Role: string(caller.Role)}
		if ep, ok := MCPEndpointFromContext(ctx); ok {
			out.EndpointID, out.Tools, out.Rate = ep.ID, len(ep.Tools), ep.RateLimitPerMinute
		}
		if tok, ok := types.MCPUserTokenFromContext(ctx); ok {
			out.TokenID = tok.ID
		}
		out.Human = access.IsAuthenticatedHuman(ctx, caller)
		out.SuperAdmin = access.IsExplicitHumanSuperAdmin(ctx, caller)
		out.PortalGst = access.IsPublicPortalGuest(ctx, caller)
		c.JSON(http.StatusOK, out)
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body mcpAuthEcho
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body, w.Header()
}

func TestMCPUserTokenAuthRejectsBadCredentials(t *testing.T) {
	for _, h := range []string{
		"", "Bearer ", "Bearer mcp_endpointtoken", "Bearer sk-key", "Basic mcpu_member",
		"Bearer mcpu_unknown", "Bearer mcpu_expired", "Bearer mcpu_disabled", "Bearer mcpu_deleted",
	} {
		code, body, hdr := runMCPUserTokenAuth(t, h, newFakeMemberService())
		if code != http.StatusUnauthorized || !strings.HasPrefix(hdr.Get("WWW-Authenticate"), `Bearer realm="weknora-mcp"`) || body.Error == "" {
			t.Errorf("%q: code=%d www=%q body=%+v, want 401 with challenge", h, code, hdr.Get("WWW-Authenticate"), body)
		}
	}
}

func TestMCPUserTokenAuthMemberSession(t *testing.T) {
	members := newFakeMemberService()
	members.seedActive("u1", 7, types.TenantRoleMember)
	code, body, _ := runMCPUserTokenAuth(t, "Bearer mcpu_member", members)
	if code != http.StatusOK {
		t.Fatalf("code %d %+v", code, body)
	}
	if body.TenantID != 7 || body.Role != string(types.TenantRoleMember) || !body.Human || body.SuperAdmin {
		t.Fatalf("session = %+v", body)
	}
	if body.EndpointID != "user-token:u1" || body.TokenID != "t-member" ||
		body.Tools != len(types.MCPPersonalTools()) || body.Rate != types.MCPUserTokenRateLimitPerMinute {
		t.Fatalf("synthetic endpoint = %+v", body)
	}
}

func TestMCPUserTokenAuthGuestAndRefusals(t *testing.T) {
	code, body, _ := runMCPUserTokenAuth(t, "Bearer mcpu_guest", newFakeMemberService())
	if code != http.StatusOK || body.TenantID != testPortalID || body.Role != "" || !body.PortalGst {
		t.Fatalf("guest = %d %+v", code, body)
	}
	// a SuperAdmin with no membership: 403, never platform authority
	code, body, _ = runMCPUserTokenAuth(t, "Bearer mcpu_sa", newFakeMemberService())
	if code != http.StatusForbidden || body.Error != mcpTokenOrgUnavailableMessage {
		t.Fatalf("superadmin without membership = %d %+v", code, body)
	}
	members := newFakeMemberService()
	members.seedActive("sa", 7, types.TenantRoleAdmin)
	code, body, _ = runMCPUserTokenAuth(t, "Bearer mcpu_sa", members)
	if code != http.StatusOK || body.SuperAdmin || body.Role != string(types.TenantRoleAdmin) {
		t.Fatalf("superadmin member = %d %+v", code, body)
	}
	// removed from 7 but a member of 9: a new token is needed
	members = newFakeMemberService()
	members.seedActive("u1", 9, types.TenantRoleMember)
	code, body, _ = runMCPUserTokenAuth(t, "Bearer mcpu_member", members)
	if code != http.StatusForbidden {
		t.Fatalf("removed member = %d %+v", code, body)
	}
}

// --- OAuth access tokens ----------------------------------------------

type fakeMCPConnect struct {
	interfaces.MCPConnectService
	grants map[string]*types.MCPConnectGrant
}

func (f *fakeMCPConnect) PublicOrigin(*http.Request) string { return "https://werag.example" }
func (f *fakeMCPConnect) Resource(*http.Request) string     { return "https://werag.example/mcp" }
func (f *fakeMCPConnect) AuthenticateAccess(_ context.Context, token, _ string) (*types.MCPUserToken, error) {
	if g, ok := f.grants[token]; ok {
		return types.MCPUserTokenFromGrant(g), nil
	}
	return nil, service.ErrMCPConnectTokenInvalid
}

func runMCPPersonalAuth(t *testing.T, authHeader string, members *fakeMemberService) (int, mcpAuthEcho, http.Header) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tokens := &fakeMCPUserTokens{tokens: map[string]*types.MCPUserToken{
		"mcpu_member": {ID: "t-member", UserID: "u1", TenantID: 7},
	}}
	connect := &fakeMCPConnect{grants: map[string]*types.MCPConnectGrant{
		"mcpa_member": {ID: "g-member", UserID: "u1", TenantID: 7, ClientName: "Claude"},
	}}
	users := &fakeMCPUsers{users: map[string]*types.User{"u1": {ID: "u1", IsActive: true}}}
	r := gin.New()
	r.POST("/mcp", MCPPersonalAuth(tokens, connect, users, mcpTokenTenants(), members), func(c *gin.Context) {
		ctx := c.Request.Context()
		out := mcpAuthEcho{TenantID: types.CallerFromContext(ctx).TenantID}
		if tok, ok := types.MCPUserTokenFromContext(ctx); ok {
			out.TokenID = tok.ID
		}
		c.JSON(http.StatusOK, out)
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", authHeader)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body mcpAuthEcho
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body, w.Header()
}

func TestMCPPersonalAuthOAuthToken(t *testing.T) {
	members := newFakeMemberService()
	members.seedActive("u1", 7, types.TenantRoleMember)
	code, body, _ := runMCPPersonalAuth(t, "Bearer mcpa_member", members)
	if code != http.StatusOK || body.TenantID != 7 || body.TokenID != "g-member" {
		t.Fatalf("oauth token = %d %+v", code, body)
	}
}

// The organization is gone (the person is no Guest either): a personal token
// keeps the 403 that tells them to create a new token; an OAuth token gets
// 401 invalid_token, the only answer that makes its client sign in again.
func TestMCPPersonalAuthOrgUnavailable(t *testing.T) {
	members := newFakeMemberService()
	members.seedActive("u1", 9, types.TenantRoleMember) // a member elsewhere: not a Guest
	code, body, _ := runMCPPersonalAuth(t, "Bearer mcpu_member", members)
	if code != http.StatusForbidden || body.Error != mcpTokenOrgUnavailableMessage {
		t.Fatalf("personal token = %d %+v", code, body)
	}
	code, body, hdr := runMCPPersonalAuth(t, "Bearer mcpa_member", members)
	www := hdr.Get("WWW-Authenticate")
	if code != http.StatusUnauthorized || body.Error != mcpGrantOrgUnavailableMessage ||
		!strings.Contains(www, `error="invalid_token"`) || !strings.Contains(www, "resource_metadata=") {
		t.Fatalf("oauth token = %d %+v %q", code, body, www)
	}
}

// The token carries the owner's SuperAdmin role for billing, read from the
// current user row on every call (both credential kinds), while the session
// keeps no platform authority. The stored token value is never changed.
func TestMCPPersonalAuthOwnerSystemAdminForBillingOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stored := &types.MCPUserToken{ID: "t-sa", UserID: "sa", TenantID: 7}
	tokens := &fakeMCPUserTokens{tokens: map[string]*types.MCPUserToken{"mcpu_sa": stored}}
	connect := &fakeMCPConnect{grants: map[string]*types.MCPConnectGrant{
		"mcpa_sa": {ID: "g-sa", UserID: "sa", TenantID: 7, ClientName: "Claude"},
	}}
	users := &fakeMCPUsers{users: map[string]*types.User{"sa": {ID: "sa", IsActive: true, IsSystemAdmin: true}}}
	members := newFakeMemberService()
	members.seedActive("sa", 7, types.TenantRoleAdmin)
	type echo struct {
		Owner, SessionSA, ExplicitSA, UserRowSA bool
		Role                                    string
	}
	r := gin.New()
	r.POST("/mcp", MCPPersonalAuth(tokens, connect, users, mcpTokenTenants(), members), func(c *gin.Context) {
		ctx := c.Request.Context()
		caller := types.CallerFromContext(ctx)
		out := echo{Role: string(caller.Role)}
		if tok, ok := types.MCPUserTokenFromContext(ctx); ok {
			out.Owner = tok.OwnerIsSystemAdmin
		}
		out.SessionSA = types.IsSystemAdminFromContext(ctx)
		out.ExplicitSA = access.IsExplicitHumanSuperAdmin(ctx, caller)
		if u, ok := ctx.Value(types.UserContextKey).(*types.User); ok && u != nil {
			out.UserRowSA = u.IsSystemAdmin
		}
		c.JSON(http.StatusOK, out)
	})
	call := func(token string) echo {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: code %d %s", token, w.Code, w.Body.String())
		}
		var out echo
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	for _, token := range []string{"mcpu_sa", "mcpa_sa"} {
		users.users["sa"].IsSystemAdmin = true
		got := call(token)
		if !got.Owner || got.SessionSA || got.ExplicitSA || got.UserRowSA || got.Role != string(types.TenantRoleAdmin) {
			t.Fatalf("%s as SuperAdmin = %+v", token, got)
		}
		users.users["sa"].IsSystemAdmin = false
		if got := call(token); got.Owner || got.SessionSA {
			t.Fatalf("%s after losing the role = %+v", token, got)
		}
	}
	if stored.OwnerIsSystemAdmin {
		t.Fatal("the stored token value was changed")
	}
}
