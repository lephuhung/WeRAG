package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

const (
	personalOrgID    uint64 = 7
	personalOtherID  uint64 = 9
	personalPortalID uint64 = 10050
)

// personalKBs is what the readable listing returns for a member of org 7
// (ListReadableKnowledgeBases for a human): platform public, the org's own
// KBs, a foreign published KB and a foreign KB shared with org 7.
func personalKBs() []*types.KnowledgeBase {
	return []*types.KnowledgeBase{
		{ID: "kb-public", Name: "Luật", TenantID: types.PlatformTenantID, OwnerTenantID: 0, Visibility: types.KBVisibilityPublic},
		{ID: "kb-org", Name: "Nội bộ", TenantID: personalOrgID, OwnerTenantID: personalOrgID,
			Visibility: types.KBVisibilityTenant, MemberDefault: types.KBMemberDefaultView},
		{ID: "kb-org-restricted", Name: "Hạn chế", TenantID: personalOrgID, OwnerTenantID: personalOrgID,
			Visibility: types.KBVisibilityRestricted},
		{ID: "kb-foreign-published", Name: "Công bố", TenantID: personalOtherID, OwnerTenantID: personalOtherID,
			Visibility: types.KBVisibilityPublished},
		{ID: "kb-foreign-shared", Name: "Chia sẻ", TenantID: personalOtherID, OwnerTenantID: personalOtherID,
			Visibility: types.KBVisibilityTenant},
	}
}

// listingKBService returns the fixed readable listing and serves by id.
type listingKBService struct {
	interfaces.KnowledgeBaseService
	kbs []*types.KnowledgeBase
}

func (s *listingKBService) ListKnowledgeBases(context.Context) ([]*types.KnowledgeBase, error) {
	return s.kbs, nil
}

func (s *listingKBService) GetKnowledgeBaseByIDOnly(_ context.Context, id string) (*types.KnowledgeBase, error) {
	for _, kb := range s.kbs {
		if kb.ID == id {
			return kb, nil
		}
	}
	return nil, errors.New("not found")
}

func newPersonalScopeServer() *Server {
	kbs := personalKBs()
	docs := map[string]*types.Knowledge{}
	for _, kb := range kbs {
		docs["doc-"+kb.ID] = &types.Knowledge{ID: "doc-" + kb.ID, TenantID: kb.TenantID, KnowledgeBaseID: kb.ID}
	}
	return &Server{
		kbService:            &listingKBService{kbs: kbs},
		knowledgeService:     &stubKnowledgeService{docs: docs},
		kbAccessGrantService: &stubKBGrantService{shared: map[string]types.KBPermission{"kb-foreign-shared": types.KBPermissionViewer}},
		tenantService: &stubTenantService{tenants: map[uint64]*types.Tenant{
			types.PlatformTenantID: {ID: types.PlatformTenantID, Name: "SuperAdmin"},
			personalOrgID:          {ID: personalOrgID, Name: "Org"},
			personalOtherID:        {ID: personalOtherID, Name: "Other"},
		}},
	}
}

// personalCallContext is what MCPUserTokenAuth attaches: a human session
// (web principal, no API-key scope), the token and the synthetic endpoint.
func personalCallContext(tenant *types.Tenant, role types.TenantRole) (context.Context, *types.MCPEndpoint) {
	tok := &types.MCPUserToken{ID: "tok-1", UserID: "u1", TenantID: tenant.ID}
	ep := types.MCPUserTokenEndpoint(tok, tenant.ID)
	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, tenant.ID)
	ctx = context.WithValue(ctx, types.TenantInfoContextKey, tenant)
	ctx = context.WithValue(ctx, types.UserIDContextKey, "u1")
	ctx = context.WithValue(ctx, types.SystemAdminContextKey, false)
	ctx = context.WithValue(ctx, types.MCPUserTokenContextKey, tok)
	ctx = context.WithValue(ctx, types.MCPEndpointContextKey, ep)
	ctx = types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: "u1"})
	ctx = types.WithCaller(ctx, types.Caller{TenantID: tenant.ID, UserID: "u1", Role: role})
	return ctx, ep
}

func TestPersonalTokenKnowledgeBaseScope(t *testing.T) {
	org := func(on bool) *types.Tenant {
		return &types.Tenant{ID: personalOrgID, Name: "Org", Kind: types.TenantKindWorkspace, MCPMemberKBAccess: on}
	}
	portal := &types.Tenant{ID: personalPortalID, Kind: types.TenantKindPublicPortal, MCPMemberKBAccess: true}
	cases := []struct {
		name   string
		tenant *types.Tenant
		role   types.TenantRole
		want   []string
		owner  bool // token owner is a SuperAdmin
	}{
		{"member, switch off: public only", org(false), types.TenantRoleMember, []string{"kb-public"}, false},
		{"member, switch on: public + readable org KBs", org(true), types.TenantRoleMember, []string{"kb-org", "kb-public"}, false},
		{"admin, switch on: restricted org KB too (readable on the web)", org(true), types.TenantRoleAdmin,
			[]string{"kb-org", "kb-org-restricted", "kb-public"}, false},
		{"admin, switch off: public only", org(false), types.TenantRoleAdmin, []string{"kb-public"}, false},
		{"guest in the portal: public only", portal, "", []string{"kb-public"}, false},
		// a SuperAdmin's token reads its organization's KBs as on the web,
		// whatever the members' switch says; still never other orgs' KBs
		{"SuperAdmin owner, admin, switch on: as any admin", org(true), types.TenantRoleAdmin,
			[]string{"kb-org", "kb-org-restricted", "kb-public"}, true},
		{"SuperAdmin owner, admin, switch off: org KBs too", org(false), types.TenantRoleAdmin,
			[]string{"kb-org", "kb-org-restricted", "kb-public"}, true},
		{"SuperAdmin owner, member role, switch off: what the role reads", org(false), types.TenantRoleMember,
			[]string{"kb-org", "kb-public"}, true},
		{"SuperAdmin owner in the portal: public only", portal, "", []string{"kb-public"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newPersonalScopeServer()
			ctx, ep := personalCallContext(tc.tenant, tc.role)
			if tok, ok := types.MCPUserTokenFromContext(ctx); ok {
				tok.OwnerIsSystemAdmin = tc.owner
			}
			kbs, err := srv.allowedKnowledgeBases(ctx, ep)
			if err != nil {
				t.Fatal(err)
			}
			got := knowledgeBaseIDs(kbs)
			sort.Strings(got)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("scope = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPersonalTokenRefusesOutOfScopeKBsOnEveryPath(t *testing.T) {
	srv := newPersonalScopeServer()
	tenant := &types.Tenant{ID: personalOrgID, Name: "Org", Kind: types.TenantKindWorkspace, MCPMemberKBAccess: true}
	ctx, ep := personalCallContext(tenant, types.TenantRoleMember)

	for _, kbID := range []string{"kb-foreign-published", "kb-foreign-shared"} {
		if _, err := srv.selectKnowledgeBases(ctx, ep, []string{kbID}); err == nil {
			t.Errorf("select %s must be refused", kbID)
		}
		if _, _, err := srv.knowledgeInScope(ctx, ep, "doc-"+kbID); err == nil ||
			!strings.Contains(err.Error(), "outside") {
			t.Errorf("read_document on %s = %v, want outside scope", kbID, err)
		}
	}
	// in scope: public and the org's own KB
	for _, kbID := range []string{"kb-public", "kb-org"} {
		if _, kb, err := srv.knowledgeInScope(ctx, ep, "doc-"+kbID); err != nil || kb.ID != kbID {
			t.Errorf("read_document on %s = %v", kbID, err)
		}
	}
	// the search targets are built from the same allowed set
	all, err := srv.selectKnowledgeBases(ctx, ep, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range searchTargetsFor(all) {
		if strings.HasPrefix(target.KnowledgeBaseID, "kb-foreign") {
			t.Fatalf("search target %s escaped the personal scope", target.KnowledgeBaseID)
		}
	}

	// switch off: the org's own KB is out of reach as well
	tenant.MCPMemberKBAccess = false
	ctx, ep = personalCallContext(tenant, types.TenantRoleMember)
	if _, _, err := srv.knowledgeInScope(ctx, ep, "doc-kb-org"); err == nil {
		t.Fatal("org document must be refused while the switch is off")
	}
	if _, err := srv.selectKnowledgeBases(ctx, ep, []string{"Nội bộ"}); err == nil {
		t.Fatal("org KB by name must be refused while the switch is off")
	}
}

// A SuperAdmin owner lifts only the members' switch: with it off, other
// organizations' KBs stay refused on every path, and a session whose caller
// is not a member of the tenant (mismatch or no role) gets no org KBs.
func TestPersonalTokenSuperAdminOwnerStaysInOwnOrg(t *testing.T) {
	srv := newPersonalScopeServer()
	tenant := &types.Tenant{ID: personalOrgID, Name: "Org", Kind: types.TenantKindWorkspace}
	superCtx := func(caller types.Caller) (context.Context, *types.MCPEndpoint) {
		ctx, ep := personalCallContext(tenant, types.TenantRoleAdmin)
		tok, _ := types.MCPUserTokenFromContext(ctx)
		tok.OwnerIsSystemAdmin = true
		return types.WithCaller(ctx, caller), ep
	}

	ctx, ep := superCtx(types.Caller{TenantID: personalOrgID, UserID: "u1", Role: types.TenantRoleAdmin})
	for _, kbID := range []string{"kb-foreign-published", "kb-foreign-shared"} {
		if _, err := srv.selectKnowledgeBases(ctx, ep, []string{kbID}); err == nil {
			t.Errorf("select %s must be refused", kbID)
		}
		if _, _, err := srv.knowledgeInScope(ctx, ep, "doc-"+kbID); err == nil {
			t.Errorf("read_document on %s must be refused", kbID)
		}
	}
	if _, kb, err := srv.knowledgeInScope(ctx, ep, "doc-kb-org"); err != nil || kb.ID != "kb-org" {
		t.Errorf("read_document on the own org KB = %v", err)
	}

	for name, caller := range map[string]types.Caller{
		"caller in another tenant": {TenantID: personalOtherID, UserID: "u1", Role: types.TenantRoleAdmin},
		"caller without a role":    {TenantID: personalOrgID, UserID: "u1"},
	} {
		ctx, ep := superCtx(caller)
		kbs, err := srv.allowedKnowledgeBases(ctx, ep)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range knowledgeBaseIDs(kbs) {
			if strings.HasPrefix(id, "kb-org") {
				t.Errorf("%s: org KB %s must stay out", name, id)
			}
		}
	}
}

// The org-endpoint path keeps its own rule: an unrestricted endpoint still
// sees its organization's KBs from the listing, with no personal narrowing.
func TestOrgEndpointScopeUnchangedByPersonalRule(t *testing.T) {
	srv := newScopeTestServer(
		&types.KnowledgeBase{ID: "kb-own", TenantID: 1, OwnerTenantID: 1, Visibility: types.KBVisibilityTenant},
	)
	ep := &types.MCPEndpoint{ID: "ep", TenantID: 1}
	kbs, err := srv.allowedKnowledgeBases(mcpCallContext(1, ep), ep)
	if err != nil || len(kbs) != 1 || kbs[0].ID != "kb-own" {
		t.Fatalf("org endpoint scope = %v %v", knowledgeBaseIDs(kbs), err)
	}
}

// --- tool allowlist over the transport ---------------------------------

type recordingTokenService struct {
	interfaces.MCPUserTokenService
	touched chan string
}

func (r *recordingTokenService) TouchLastUsed(_ context.Context, id string) error {
	r.touched <- id
	return nil
}

func newPersonalEngine(t *testing.T, ep *types.MCPEndpoint) (*gin.Engine, *recordingEndpointRepo, *recordingTokenService) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &recordingEndpointRepo{touched: make(chan string, 8)}
	tokens := &recordingTokenService{touched: make(chan string, 8)}
	srv := NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, repo, nil, nil, nil, nil, nil, nil, nil)
	srv.SetUserTokens(tokens)
	tok := &types.MCPUserToken{ID: "tok-1", UserID: "u1", TenantID: 7}
	r := gin.New()
	r.POST("/mcp", func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.MCPEndpointContextKey, ep)
		ctx = context.WithValue(ctx, types.MCPUserTokenContextKey, tok)
		ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(7))
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}, gin.WrapH(srv.Handler()))
	return r, repo, tokens
}

func personalRPC(t *testing.T, r *gin.Engine, method string, params any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: status %d body %s", method, w.Code, w.Body.String())
	}
	raw := strings.TrimSpace(w.Body.String())
	if strings.HasPrefix(raw, "event:") || strings.HasPrefix(raw, "data:") {
		for _, line := range strings.Split(raw, "\n") {
			if strings.HasPrefix(line, "data:") {
				raw = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				break
			}
		}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%s: bad json %q: %v", method, raw, err)
	}
	return out
}

func TestPersonalTokenToolsListIsThePersonalSet(t *testing.T) {
	ep := types.MCPUserTokenEndpoint(&types.MCPUserToken{ID: "tok-1"}, 7)
	r, _, _ := newPersonalEngine(t, ep)
	names := toolNames(t, personalRPC(t, r, "tools/list", map[string]any{}))
	sort.Strings(names)
	want := types.MCPPersonalTools()
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, hidden := range []string{
		types.MCPEndpointToolAsk, types.MCPEndpointToolWikiSearch, types.MCPEndpointToolAddDocument,
		types.MCPEndpointToolLegalIngest, types.MCPEndpointToolLegalListIngested, types.MCPEndpointToolLegalExpiryAudit,
		types.MCPEndpointToolLegalListMissing, types.MCPEndpointToolLegalListRequests, types.MCPEndpointToolLegalSyncStatus,
	} {
		for _, n := range names {
			if n == hidden {
				t.Fatalf("%s must not be listed for a personal token", hidden)
			}
		}
	}
}

// Even if the synthetic endpoint listed more, a personal token still gets
// only the personal set, in tools/list and in tools/call.
func TestPersonalTokenRefusesHiddenToolByName(t *testing.T) {
	ep := types.MCPUserTokenEndpoint(&types.MCPUserToken{ID: "tok-1"}, 7)
	ep.Tools = append(ep.Tools, types.MCPEndpointToolAsk, types.MCPEndpointToolDeleteDocument)
	r, repo, tokens := newPersonalEngine(t, ep)
	names := toolNames(t, personalRPC(t, r, "tools/list", map[string]any{}))
	if len(names) != len(types.MCPPersonalTools()) {
		t.Fatalf("tools/list = %v", names)
	}
	for _, name := range []string{types.MCPEndpointToolAsk, types.MCPEndpointToolDeleteDocument, types.MCPEndpointToolLegalExpiryAudit} {
		resp := personalRPC(t, r, "tools/call", map[string]any{"name": name, "arguments": map[string]any{"question": "x"}})
		result, _ := resp["result"].(map[string]any)
		if isErr, _ := result["isError"].(bool); !isErr {
			t.Fatalf("%s must be refused, got %v", name, resp)
		}
		content, _ := result["content"].([]any)
		first, _ := content[0].(map[string]any)
		if text, _ := first["text"].(string); !strings.Contains(text, "not enabled") {
			t.Fatalf("%s refusal = %q", name, text)
		}
	}
	select {
	case id := <-tokens.touched:
		t.Fatalf("a refused call touched token %s", id)
	case id := <-repo.touched:
		t.Fatalf("a refused call touched endpoint %s", id)
	case <-time.After(50 * time.Millisecond):
	}
}

// An allowed call updates the token's last_used_at, never the endpoint
// table with the synthetic id.
func TestPersonalTokenCallTouchesTokenNotEndpoint(t *testing.T) {
	ep := types.MCPUserTokenEndpoint(&types.MCPUserToken{ID: "tok-1"}, 7)
	r, repo, tokens := newPersonalEngine(t, ep)
	// legal_catalog_search fails fast without a catalogue, after the guard ran
	personalRPC(t, r, "tools/call", map[string]any{"name": types.MCPEndpointToolLegalCatalogSearch,
		"arguments": map[string]any{"q": "30/2020"}})
	select {
	case id := <-tokens.touched:
		if id != "tok-1" {
			t.Fatalf("touched token %s", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("token last_used_at not touched")
	}
	select {
	case id := <-repo.touched:
		t.Fatalf("endpoint repo touched with %s", id)
	case <-time.After(50 * time.Millisecond):
	}
}

// The rate limit is per person: two tokens of one user share one budget,
// another user has their own.
func TestPersonalTokenRateLimitIsPerPerson(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv := NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	tokens := map[string]*types.MCPUserToken{
		"a1": {ID: "a1", UserID: "alice", TenantID: 7},
		"a2": {ID: "a2", UserID: "alice", TenantID: 7},
		"b1": {ID: "b1", UserID: "bob", TenantID: 7},
	}
	r := gin.New()
	r.POST("/mcp", func(c *gin.Context) {
		tok := tokens[c.GetHeader("X-Test-Token")]
		ctx := context.WithValue(c.Request.Context(), types.MCPEndpointContextKey, types.MCPUserTokenEndpoint(tok, 7))
		ctx = context.WithValue(ctx, types.MCPUserTokenContextKey, tok)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}, gin.WrapH(srv.Handler()))

	limited := func(token string) bool {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": types.MCPEndpointToolLegalCatalogSearch, "arguments": map[string]any{"q": "x"}}})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("X-Test-Token", token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return strings.Contains(w.Body.String(), "rate limit exceeded")
	}
	for i := 0; i < types.MCPUserTokenRateLimitPerMinute; i++ {
		tok := "a1"
		if i%2 == 1 {
			tok = "a2"
		}
		if limited(tok) {
			t.Fatalf("call %d of alice limited too early", i+1)
		}
	}
	if !limited("a1") || !limited("a2") {
		t.Fatal("alice's two tokens must share one budget")
	}
	if limited("b1") {
		t.Fatal("bob must have his own budget")
	}
}

type recordingGrants struct{ touched chan string }

func (r *recordingGrants) TouchGrant(_ context.Context, id string) error {
	r.touched <- id
	return nil
}

// A call with an OAuth access token runs the same guard and charge path but
// records last use on its grant (the connected app), not on a personal
// token row.
func TestOAuthCallTouchesGrantNotToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tokens := &recordingTokenService{touched: make(chan string, 8)}
	grants := &recordingGrants{touched: make(chan string, 8)}
	srv := NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv.SetUserTokens(tokens)
	srv.SetConnectGrants(grants)
	tok := types.MCPUserTokenFromGrant(&types.MCPConnectGrant{ID: "grant-1", UserID: "u1", TenantID: 7, ClientName: "Claude"})
	ep := types.MCPUserTokenEndpoint(tok, 7)
	r := gin.New()
	r.POST("/mcp", func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.MCPEndpointContextKey, ep)
		ctx = context.WithValue(ctx, types.MCPUserTokenContextKey, tok)
		ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(7))
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}, gin.WrapH(srv.Handler()))
	personalRPC(t, r, "tools/call", map[string]any{"name": types.MCPEndpointToolLegalCatalogSearch,
		"arguments": map[string]any{"q": "30/2020"}})
	select {
	case id := <-grants.touched:
		if id != "grant-1" {
			t.Fatalf("touched grant %s", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("grant last_used_at not touched")
	}
	select {
	case id := <-tokens.touched:
		t.Fatalf("personal token touched with %s", id)
	case <-time.After(50 * time.Millisecond):
	}
	if ep.ID != "user-token:u1" {
		t.Fatalf("rate-limit key = %s; must be per person like a personal token", ep.ID)
	}
}
