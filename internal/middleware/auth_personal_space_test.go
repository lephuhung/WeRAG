package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

// personalSpaceHarness is guestChatHarness with X-Personal-Space: 1 (and an
// optional X-Tenant-ID next to it).
func personalSpaceHarness(t *testing.T, user *types.User, members *fakeMemberService, method, path, tenantHeader string) personalSpaceResult {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tenants := &portalTenantService{tenants: map[uint64]*types.Tenant{
		7:            {ID: 7, Name: "Sở Tư pháp", Kind: types.TenantKindWorkspace},
		testPortalID: {ID: testPortalID, Name: "Tra cứu công khai", Kind: types.TenantKindPublicPortal},
	}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if authenticateJWTUser(c, tenants, members, cfgWithRBAC(true), user, user.TenantID) {
			c.Next()
		}
	})
	r.Handle(method, path, func(c *gin.Context) {
		ctx := c.Request.Context()
		tid, _ := types.TenantIDFromContext(ctx)
		if tid == testPortalID && !types.InPersonalSpace(ctx) {
			c.JSON(http.StatusTeapot, gin.H{"code": "NOT_MARKED"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"tenant_id": tid, "role": string(types.CallerFromContext(ctx).Role)})
	})
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set(PersonalSpaceHeader, "1")
	if tenantHeader != "" {
		req.Header.Set("X-Tenant-ID", tenantHeader)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body struct {
		TenantID uint64 `json:"tenant_id"`
		Role     string `json:"role"`
		Code     string `json:"code"`
		Reason   string `json:"reason"`
		Error    string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return personalSpaceResult{
		guestChatResult: guestChatResult{code: w.Code, tenantID: body.TenantID, role: body.Role, errCode: body.Code},
		reason:          body.Reason, message: body.Error,
	}
}

type personalSpaceResult struct {
	guestChatResult
	reason, message string
}

// A member who picks "Cá nhân" reaches their Guest chats in the portal with
// no tenant role, even with an organization in the JWT and X-Tenant-ID.
func TestPersonalSpaceMemberChatsInPortal(t *testing.T) {
	user := &types.User{ID: "user-1", IsActive: true, TenantID: 7}
	members := newFakeMemberService()
	members.seedActive("user-1", 7, types.TenantRoleAdmin)
	for _, rt := range guestChatPaths {
		for _, header := range []string{"", "7"} {
			got := personalSpaceHarness(t, user, members, rt.method, rt.path, header)
			if got.code != http.StatusOK || got.tenantID != testPortalID || got.role != "" {
				t.Errorf("%s %s (X-Tenant-ID %q) = %+v, want 200 in portal with no role", rt.method, rt.path, header, got)
			}
		}
	}
}

// Identity routes run tenantless; organization routes are refused instead
// of silently running in the organization.
func TestPersonalSpaceOtherRoutes(t *testing.T) {
	user := &types.User{ID: "user-1", IsActive: true, TenantID: 7}
	members := newFakeMemberService()
	members.seedActive("user-1", 7, types.TenantRoleMember)

	if got := personalSpaceHarness(t, user, members, http.MethodGet, "/api/v1/auth/me", ""); got.code != http.StatusOK || got.tenantID != 0 {
		t.Errorf("/auth/me = %+v, want 200 tenantless", got)
	}
	got := personalSpaceHarness(t, user, members, http.MethodGet, "/api/v1/knowledge-bases", "7")
	if got.code != http.StatusConflict || got.errCode != "TENANT_REQUIRED" {
		t.Errorf("organization route = %+v, want 409 TENANT_REQUIRED (as for a Guest)", got)
	}
	if got.reason != PersonalSpaceRouteReason || !strings.Contains(got.message, "/api/v1/knowledge-bases") {
		t.Errorf("refusal does not say what was refused or why: %+v", got)
	}
}

// The header changes nothing for a SuperAdmin (no personal space) or a
// disabled account.
func TestPersonalSpaceIgnoredWithoutAPersonalSpace(t *testing.T) {
	admin := &types.User{ID: "super", IsActive: true, IsSystemAdmin: true}
	if got := personalSpaceHarness(t, admin, newFakeMemberService(), http.MethodGet, "/api/v1/sessions", ""); got.tenantID == testPortalID {
		t.Errorf("SuperAdmin put in the portal: %+v", got)
	}
	disabled := &types.User{ID: "off", IsActive: false, TenantID: 7}
	members := newFakeMemberService()
	members.seedActive("off", 7, types.TenantRoleMember)
	if got := personalSpaceHarness(t, disabled, members, http.MethodGet, "/api/v1/sessions", ""); got.tenantID == testPortalID {
		t.Errorf("disabled account put in the portal: %+v", got)
	}
}
