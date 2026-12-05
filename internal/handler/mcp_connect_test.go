package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const connectOrigin = "https://werag.example"

// ---- fakes for the /mcp middleware ----

type connectUsers struct{ interfaces.UserService }

func (connectUsers) GetUserByID(_ context.Context, id string) (*types.User, error) {
	return &types.User{ID: id, IsActive: true}, nil
}

type connectTenants struct{ interfaces.TenantService }

func (connectTenants) GetTenantByID(_ context.Context, id uint64) (*types.Tenant, error) {
	return &types.Tenant{ID: id, Name: "Sở Tư pháp", Kind: types.TenantKindWorkspace}, nil
}

type connectMembers struct{ interfaces.TenantMemberService }

func (connectMembers) GetMembership(_ context.Context, userID string, tenantID uint64) (*types.TenantMember, error) {
	return &types.TenantMember{UserID: userID, TenantID: tenantID, Role: types.TenantRoleMember,
		Status: types.TenantMemberStatusActive}, nil
}

// as is the identity a test request runs under (what Auth would attach).
type as func(ctx context.Context) context.Context

func member(userID string, tenantID uint64) as {
	return func(ctx context.Context) context.Context {
		ctx = types.WithCaller(ctx, types.Caller{UserID: userID, TenantID: tenantID, Role: types.TenantRoleMember})
		ctx = types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: userID})
		return context.WithValue(ctx, types.TenantInfoContextKey,
			&types.Tenant{ID: tenantID, Name: "Sở Tư pháp", Kind: types.TenantKindWorkspace})
	}
}

func guest(userID string) as {
	return func(ctx context.Context) context.Context {
		ctx = types.WithCaller(ctx, types.Caller{UserID: userID, TenantID: 99})
		ctx = types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: userID})
		return context.WithValue(ctx, types.TenantInfoContextKey,
			&types.Tenant{ID: 99, Name: "Tra cứu công khai", Kind: types.TenantKindPublicPortal})
	}
}

type connectEnv struct {
	t      *testing.T
	engine *gin.Engine
	svc    interfaces.MCPConnectService
	cfg    *config.Config
	db     *gorm.DB
	who    as
}

func newConnectEnv(t *testing.T) *connectEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_BASE_URL", "")
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&types.MCPConnectClient{}, &types.MCPConnectCode{}, &types.MCPConnectGrant{},
		&types.MCPConnectToken{}); err != nil {
		t.Fatal(err)
	}
	env := &connectEnv{t: t, cfg: &config.Config{FrontendBaseURL: connectOrigin}, db: db, who: member("u1", 7)}
	env.svc = service.NewMCPConnectService(repository.NewMCPConnectRepository(db), env.cfg)
	h := NewMCPConnectHandler(env.svc)
	r := gin.New()
	// stands in for the error middleware: app errors become JSON
	r.Use(func(c *gin.Context) {
		c.Next()
		if len(c.Errors) > 0 && !c.Writer.Written() {
			status := http.StatusInternalServerError
			if ae, ok := apperrors.IsAppError(c.Errors.Last().Err); ok {
				status = ae.HTTPCode
			}
			c.JSON(status, gin.H{"error": c.Errors.Last().Error()})
		}
	})
	r.GET("/.well-known/oauth-protected-resource", h.ProtectedResourceMetadata)
	r.GET("/.well-known/oauth-protected-resource/mcp", h.ProtectedResourceMetadata)
	r.GET("/.well-known/oauth-authorization-server", h.AuthorizationServerMetadata)
	r.POST(MCPConnectRegisterPath, h.Register)
	r.POST(MCPConnectTokenPath, h.Token)
	r.POST(MCPConnectRevokePath, h.Revoke)
	signedIn := r.Group("/api/v1", func(c *gin.Context) {
		c.Request = c.Request.WithContext(env.who(c.Request.Context()))
		c.Next()
	})
	signedIn.POST("/oauth/authorize/validate", h.ValidateAuthorize)
	signedIn.POST("/oauth/authorize/approve", h.ApproveAuthorize)
	signedIn.POST("/oauth/authorize/deny", h.DenyAuthorize)
	signedIn.GET("/me/mcp-connections", h.ListMyMCPConnections)
	signedIn.DELETE("/me/mcp-connections/:id", h.RevokeMyMCPConnection)
	r.POST(MCPUserTokenPath, middleware.MCPPersonalAuth(nil, env.svc, connectUsers{}, connectTenants{}, connectMembers{}),
		func(c *gin.Context) {
			ctx := c.Request.Context()
			tok, _ := types.MCPUserTokenFromContext(ctx)
			ep, _ := middleware.MCPEndpointFromContext(ctx)
			caller := types.CallerFromContext(ctx)
			c.JSON(http.StatusOK, gin.H{"user": tok.UserID, "grant": tok.OAuthGrantID, "tenant": caller.TenantID,
				"endpoint": ep.ID, "tools": len(ep.Tools), "rate": ep.RateLimitPerMinute})
		})
	env.engine = r
	return env
}

func (e *connectEnv) do(method, path string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range header {
		if k == "Host" {
			req.Host = v // net/http takes Host from here, not the header map
			continue
		}
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func (e *connectEnv) form(path string, v url.Values) (int, map[string]any) {
	w := e.do(http.MethodPost, path, []byte(v.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if path == MCPConnectTokenPath && w.Header().Get("Cache-Control") != "no-store" {
		e.t.Errorf("token endpoint without Cache-Control: no-store")
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *connectEnv) jsonPost(path string, body any) (int, map[string]any) {
	b, _ := json.Marshal(body)
	w := e.do(http.MethodPost, path, b, map[string]string{"Content-Type": "application/json"})
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *connectEnv) mcp(token string) (int, map[string]any, string) {
	w := e.do(http.MethodPost, MCPUserTokenPath, []byte(`{}`), map[string]string{"Authorization": "Bearer " + token})
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Header().Get("WWW-Authenticate")
}

func s256(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func authorizeBody(clientID, redirect, challenge string) map[string]any {
	return map[string]any{
		"response_type": "code", "client_id": clientID, "redirect_uri": redirect, "state": "xyz",
		"code_challenge": challenge, "code_challenge_method": "S256", "scope": "mcp:read",
		"resource": []string{connectOrigin + "/mcp"},
	}
}

func data(out map[string]any) map[string]any {
	d, _ := out["data"].(map[string]any)
	return d
}

// ---- discovery ----

func TestConnectMetadata(t *testing.T) {
	env := newConnectEnv(t)
	hostile := map[string]string{"Host": "evil.example", "X-Forwarded-Host": "evil.example", "X-Forwarded-Proto": "http"}
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		w := env.do(http.MethodGet, path, nil, hostile)
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		want := map[string]any{
			"resource":                 connectOrigin + "/mcp",
			"authorization_servers":    []any{connectOrigin},
			"bearer_methods_supported": []any{"header"},
			"scopes_supported":         []any{"mcp:read"},
		}
		if w.Code != 200 || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s = %d %v", path, w.Code, got)
		}
	}
	w := env.do(http.MethodGet, "/.well-known/oauth-authorization-server", nil, hostile)
	var got map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	want := map[string]any{
		"issuer":                                         connectOrigin,
		"authorization_endpoint":                         connectOrigin + "/oauth/authorize",
		"token_endpoint":                                 connectOrigin + "/api/v1/oauth/token",
		"registration_endpoint":                          connectOrigin + "/api/v1/oauth/register",
		"revocation_endpoint":                            connectOrigin + "/api/v1/oauth/revoke",
		"response_types_supported":                       []any{"code"},
		"grant_types_supported":                          []any{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []any{"S256"},
		"token_endpoint_auth_methods_supported":          []any{"none"},
		"revocation_endpoint_auth_methods_supported":     []any{"none"},
		"scopes_supported":                               []any{"mcp:read"},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	}
	if w.Code != 200 || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("AS metadata = %d %v", w.Code, got)
	}

	// no base URL: a hostile Host is refused rather than echoed
	env.cfg.FrontendBaseURL = ""
	w = env.do(http.MethodGet, "/.well-known/oauth-authorization-server", nil, map[string]string{"Host": `evil.example"`})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("hostile Host without base URL = %d %s", w.Code, w.Body.String())
	}
}

func TestConnectMCPChallenge(t *testing.T) {
	env := newConnectEnv(t)
	code, _, www := env.mcp("")
	want := `Bearer realm="weknora-mcp", resource_metadata="` + connectOrigin +
		`/.well-known/oauth-protected-resource/mcp", scope="mcp:read"`
	if code != 401 || www != want {
		t.Fatalf("401 challenge = %d %q", code, www)
	}
	code, out, www := env.mcp("mcpa_bogus")
	if code != 401 || !strings.HasSuffix(www, `error="invalid_token"`) || out["error"] == nil {
		t.Fatalf("bad token = %d %q %v", code, www, out)
	}
}

// ---- registration endpoint ----

func TestConnectRegisterEndpoint(t *testing.T) {
	env := newConnectEnv(t)
	code, out := env.jsonPost(MCPConnectRegisterPath, map[string]any{
		"client_name": "Claude Code", "redirect_uris": []string{"http://localhost:33418/callback"},
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "logo_uri": "https://ignored.example/x.png",
	})
	if code != 201 || !strings.HasPrefix(fmt.Sprint(out["client_id"]), "mcpc_") || out["token_endpoint_auth_method"] != "none" {
		t.Fatalf("register = %d %v", code, out)
	}
	code, out = env.jsonPost(MCPConnectRegisterPath, map[string]any{"redirect_uris": []string{"javascript:alert(1)"}})
	if code != 400 || out["error"] != "invalid_redirect_uri" {
		t.Fatalf("bad register = %d %v", code, out)
	}
	big := bytes.Repeat([]byte("a"), 20<<10)
	w := env.do(http.MethodPost, MCPConnectRegisterPath, append(append([]byte(`{"client_name":"`), big...), []byte(`"}`)...),
		map[string]string{"Content-Type": "application/json"})
	if w.Code != 400 {
		t.Fatalf("oversize register = %d", w.Code)
	}
}

// ---- the whole path ----

func (e *connectEnv) register(redirect string) string {
	code, out := e.jsonPost(MCPConnectRegisterPath, map[string]any{"client_name": "Claude Code", "redirect_uris": []string{redirect}})
	if code != 201 {
		e.t.Fatalf("register = %d %v", code, out)
	}
	return out["client_id"].(string)
}

func (e *connectEnv) approve(clientID, redirect, challenge string) string {
	code, out := e.jsonPost("/api/v1/oauth/authorize/approve", authorizeBody(clientID, redirect, challenge))
	to, _ := data(out)["redirect_to"].(string)
	if code != 200 || to == "" {
		e.t.Fatalf("approve = %d %v", code, out)
	}
	u, _ := url.Parse(to)
	if u.Query().Get("state") != "xyz" || u.Query().Get("iss") != connectOrigin {
		e.t.Fatalf("approve redirect = %s", to)
	}
	return u.Query().Get("code")
}

func TestConnectFullPath(t *testing.T) {
	env := newConnectEnv(t)
	clientID := env.register("http://127.0.0.1:33418/callback")
	redirect := "http://127.0.0.1:51000/callback"
	verifier := strings.Repeat("v", 50)

	// the consent page validates first and sees client, redirect host, organization
	code, out := env.jsonPost("/api/v1/oauth/authorize/validate", authorizeBody(clientID, redirect, s256(verifier)))
	d := data(out)
	authz, _ := d["authorization"].(map[string]any)
	org, _ := d["organization"].(map[string]any)
	if code != 200 || d["valid"] != true || authz["client_name"] != "Claude Code" ||
		authz["redirect_host"] != "127.0.0.1:51000" || org["name"] != "Sở Tư pháp" {
		t.Fatalf("validate = %d %v", code, out)
	}

	authCode := env.approve(clientID, redirect, s256(verifier))
	status, tok := env.form(MCPConnectTokenPath, url.Values{
		"grant_type": {"authorization_code"}, "code": {authCode}, "client_id": {clientID},
		"redirect_uri": {redirect}, "code_verifier": {verifier}, "resource": {connectOrigin + "/mcp"},
	})
	access, _ := tok["access_token"].(string)
	refresh, _ := tok["refresh_token"].(string)
	if status != 200 || access == "" || refresh == "" || tok["token_type"] != "Bearer" {
		t.Fatalf("token = %d %v", status, tok)
	}

	// /mcp runs as the person, like a personal token
	status, echo, _ := env.mcp(access)
	if status != 200 || echo["user"] != "u1" || echo["tenant"] != float64(7) || echo["endpoint"] != "user-token:u1" ||
		echo["rate"] != float64(types.MCPUserTokenRateLimitPerMinute) || echo["tools"] != float64(len(types.MCPPersonalTools())) ||
		echo["grant"] == "" {
		t.Fatalf("/mcp = %d %v", status, echo)
	}

	// connected apps list it
	w := env.do(http.MethodGet, "/api/v1/me/mcp-connections", nil, nil)
	var list struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if w.Code != 200 || len(list.Data) != 1 || list.Data[0]["client_name"] != "Claude Code" {
		t.Fatalf("connections = %d %s", w.Code, w.Body.String())
	}

	// refresh rotates
	status, next := env.form(MCPConnectTokenPath, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID},
	})
	if status != 200 || next["refresh_token"] == refresh {
		t.Fatalf("refresh = %d %v", status, next)
	}
	if status, _, _ := env.mcp(next["access_token"].(string)); status != 200 {
		t.Fatalf("/mcp with refreshed token = %d", status)
	}

	// revocation endpoint: the refresh token ends the grant
	status, _ = env.form(MCPConnectRevokePath, url.Values{"token": {next["refresh_token"].(string)}, "client_id": {clientID}})
	if status != 200 {
		t.Fatalf("revoke = %d", status)
	}
	if status, _, _ := env.mcp(next["access_token"].(string)); status != 401 {
		t.Fatalf("/mcp after revoke = %d", status)
	}
	// unknown tokens revoke fine (RFC 7009)
	if status, _ := env.form(MCPConnectRevokePath, url.Values{"token": {"mcpr_unknown"}}); status != 200 {
		t.Fatalf("revoke unknown = %d", status)
	}
}

func TestConnectTokenEndpointErrors(t *testing.T) {
	env := newConnectEnv(t)
	clientID := env.register("https://app.example/cb")
	verifier := strings.Repeat("w", 50)
	authCode := env.approve(clientID, "https://app.example/cb", s256(verifier))
	exchange := url.Values{
		"grant_type": {"authorization_code"}, "code": {authCode}, "client_id": {clientID},
		"redirect_uri": {"https://app.example/cb"}, "code_verifier": {verifier},
	}
	if status, out := env.form(MCPConnectTokenPath, url.Values{"grant_type": {"password"}}); status != 400 || out["error"] != "unsupported_grant_type" {
		t.Fatalf("password grant = %d %v", status, out)
	}
	w := env.do(http.MethodPost, MCPConnectTokenPath, []byte(`{"grant_type":"authorization_code"}`), map[string]string{"Content-Type": "application/json"})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_request") {
		t.Fatalf("json body = %d %s", w.Code, w.Body.String())
	}
	dup := url.Values{"grant_type": {"authorization_code", "refresh_token"}}
	if status, out := env.form(MCPConnectTokenPath, dup); status != 400 || out["error"] != "invalid_request" {
		t.Fatalf("repeated grant_type = %d %v", status, out)
	}
	w = env.do(http.MethodPost, MCPConnectTokenPath, []byte(exchange.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Authorization": "Basic eDp5"})
	if w.Code != 401 || !strings.Contains(w.Body.String(), "invalid_client") {
		t.Fatalf("client authentication = %d %s", w.Code, w.Body.String())
	}
	// first use works, the replay fails and kills what the first issued
	status, tok := env.form(MCPConnectTokenPath, exchange)
	if status != 200 {
		t.Fatalf("exchange = %d %v", status, tok)
	}
	if status, out := env.form(MCPConnectTokenPath, exchange); status != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("replay = %d %v", status, out)
	}
	if status, _, _ := env.mcp(tok["access_token"].(string)); status != 401 {
		t.Fatalf("/mcp after code replay = %d", status)
	}
}

func TestConnectAudienceOnMCP(t *testing.T) {
	env := newConnectEnv(t)
	clientID := env.register("https://app.example/cb")
	verifier := strings.Repeat("a", 50)
	authCode := env.approve(clientID, "https://app.example/cb", s256(verifier))
	_, tok := env.form(MCPConnectTokenPath, url.Values{
		"grant_type": {"authorization_code"}, "code": {authCode}, "client_id": {clientID},
		"redirect_uri": {"https://app.example/cb"}, "code_verifier": {verifier},
	})
	env.cfg.FrontendBaseURL = "https://other.example" // the resource is now another one
	if status, _, _ := env.mcp(tok["access_token"].(string)); status != 401 {
		t.Fatalf("token for another audience = %d", status)
	}
}

func TestConnectAuthorizeErrorsOnPage(t *testing.T) {
	env := newConnectEnv(t)
	clientID := env.register("https://app.example/cb")
	// unknown client / redirect mismatch: shown, never redirected
	for _, body := range []map[string]any{
		authorizeBody("mcpc_unknown", "https://app.example/cb", s256(strings.Repeat("b", 50))),
		authorizeBody(clientID, "https://evil.example/cb", s256(strings.Repeat("b", 50))),
	} {
		for _, path := range []string{"validate", "approve", "deny"} {
			code, out := env.jsonPost("/api/v1/oauth/authorize/"+path, body)
			d := data(out)
			if code != 200 || d["valid"] != false || d["redirect_to"] != nil {
				t.Fatalf("%s %v = %d %v", path, body["client_id"], code, out)
			}
		}
	}
	// plain PKCE: back to the client with error= and state
	body := authorizeBody(clientID, "https://app.example/cb", "short")
	body["code_challenge_method"] = "plain"
	_, out := env.jsonPost("/api/v1/oauth/authorize/approve", body)
	to, _ := data(out)["redirect_to"].(string)
	u, _ := url.Parse(to)
	if u == nil || u.Host != "app.example" || u.Query().Get("error") != "invalid_request" || u.Query().Get("code") != "" {
		t.Fatalf("plain PKCE = %v", out)
	}
	// refuse
	_, out = env.jsonPost("/api/v1/oauth/authorize/deny", authorizeBody(clientID, "https://app.example/cb", s256(strings.Repeat("b", 50))))
	to, _ = data(out)["redirect_to"].(string)
	u, _ = url.Parse(to)
	if u == nil || u.Query().Get("error") != "access_denied" || u.Query().Get("state") != "xyz" {
		t.Fatalf("deny = %v", out)
	}
}

func TestConnectApproveIsHumanOnly(t *testing.T) {
	env := newConnectEnv(t)
	clientID := env.register("https://app.example/cb")
	body := authorizeBody(clientID, "https://app.example/cb", s256(strings.Repeat("h", 50)))
	machine := map[string]as{
		"api key": func(ctx context.Context) context.Context {
			return types.WithTenantAPIKeyScope(member("u1", 7)(ctx), types.TenantAPIKeyScope{KeyID: 3, FullAccess: true})
		},
		"embed session": func(ctx context.Context) context.Context {
			ctx = types.WithCaller(ctx, types.Caller{UserID: "embed_session:7:ch:s", TenantID: 7})
			return types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalEmbedSession, ID: "7:ch:s"})
		},
		"mcp token": func(ctx context.Context) context.Context {
			return context.WithValue(member("u1", 7)(ctx), types.MCPUserTokenContextKey,
				&types.MCPUserToken{ID: "t", UserID: "u1", TenantID: 7})
		},
	}
	for name, who := range machine {
		env.who = who
		for _, path := range []string{"validate", "approve", "deny"} {
			if code, out := env.jsonPost("/api/v1/oauth/authorize/"+path, body); code != http.StatusForbidden {
				t.Errorf("%s %s = %d %v", name, path, code, out)
			}
		}
		if w := env.do(http.MethodGet, "/api/v1/me/mcp-connections", nil, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s list = %d", name, w.Code)
		}
	}
}

func TestConnectGuestApproveBindsNoOrganization(t *testing.T) {
	env := newConnectEnv(t)
	env.who = guest("g1")
	clientID := env.register("https://app.example/cb")
	verifier := strings.Repeat("g", 50)
	code, out := env.jsonPost("/api/v1/oauth/authorize/validate", authorizeBody(clientID, "https://app.example/cb", s256(verifier)))
	if code != 200 || data(out)["organization"] != nil {
		t.Fatalf("guest validate = %d %v", code, out)
	}
	authCode := env.approve(clientID, "https://app.example/cb", s256(verifier))
	if _, tok := env.form(MCPConnectTokenPath, url.Values{
		"grant_type": {"authorization_code"}, "code": {authCode}, "client_id": {clientID},
		"redirect_uri": {"https://app.example/cb"}, "code_verifier": {verifier},
	}); tok["access_token"] == nil {
		t.Fatalf("guest exchange = %v", tok)
	}
	var g types.MCPConnectGrant
	if err := env.db.First(&g).Error; err != nil || g.UserID != "g1" || g.TenantID != 0 {
		t.Fatalf("guest grant = %+v %v", g, err)
	}
}

func TestConnectNonMemberCannotApprove(t *testing.T) {
	env := newConnectEnv(t)
	clientID := env.register("https://app.example/cb")
	// a SuperAdmin browsing an organization without membership has no role
	env.who = func(ctx context.Context) context.Context {
		ctx = types.WithCaller(ctx, types.Caller{UserID: "sa", TenantID: 7})
		ctx = types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: "sa"})
		return context.WithValue(ctx, types.TenantInfoContextKey, &types.Tenant{ID: 7, Kind: types.TenantKindWorkspace})
	}
	if code, out := env.jsonPost("/api/v1/oauth/authorize/approve",
		authorizeBody(clientID, "https://app.example/cb", s256(strings.Repeat("s", 50)))); code != http.StatusForbidden {
		t.Fatalf("non-member approve = %d %v", code, out)
	}
}
