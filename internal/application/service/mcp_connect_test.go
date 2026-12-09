package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const testOrigin = "https://werag.example"

// newMCPConnectTestService runs the real repository on in-memory SQLite
// with a movable clock.
func newMCPConnectTestService(t *testing.T) (*mcpConnectService, *gorm.DB, *time.Time) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&types.MCPConnectClient{}, &types.MCPConnectCode{}, &types.MCPConnectGrant{},
		&types.MCPConnectToken{}, &types.MCPUserToken{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	svc := NewMCPConnectService(repository.NewMCPConnectRepository(db),
		&config.Config{FrontendBaseURL: testOrigin + "/"}).(*mcpConnectService)
	svc.now = func() time.Time { return now }
	return svc, db, &now
}

func pkcePair(seed string) (verifier, challenge string) {
	verifier = strings.Repeat(seed, 64)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func registerTestClient(t *testing.T, svc *mcpConnectService, uris ...string) string {
	t.Helper()
	c, err := svc.Register(context.Background(), types.MCPConnectRegisterRequest{ClientName: "Claude Code", RedirectURIs: uris})
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func authorizeReq(clientID, redirect, challenge string) types.MCPConnectAuthorizeRequest {
	return types.MCPConnectAuthorizeRequest{
		ResponseType: "code", ClientID: clientID, RedirectURI: redirect, State: "st-1",
		Scope: "mcp:read", CodeChallenge: challenge, CodeChallengeMethod: "S256",
		Resource: []string{testOrigin + "/mcp"},
	}
}

func oauthCode(t *testing.T, err error) string {
	t.Helper()
	var oe *types.OAuthError
	if !errors.As(err, &oe) {
		t.Fatalf("want an OAuth error, got %v", err)
	}
	return oe.Code
}

func isFatal(err error) bool {
	var oe *types.OAuthError
	return errors.As(err, &oe) && oe.Fatal
}

// ---- origin resolver ----

func TestMCPPublicOriginPrefersConfiguredBaseURL(t *testing.T) {
	t.Setenv("FRONTEND_BASE_URL", "")
	cfg := &config.Config{FrontendBaseURL: "https://AI.Example.vn/"}
	r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	r.Host = "evil.example"
	r.Header.Set("X-Forwarded-Host", "evil.example")
	r.Header.Set("X-Forwarded-Proto", "http")
	if got := MCPPublicOrigin(cfg, r); got != "https://ai.example.vn" {
		t.Fatalf("origin = %q; a hostile Host must not move it", got)
	}
	t.Setenv("FRONTEND_BASE_URL", "https://env.example")
	if got := MCPPublicOrigin(&config.Config{}, r); got != "https://env.example" {
		t.Fatalf("env origin = %q", got)
	}
	if got := MCPPublicOrigin(&config.Config{FrontendBaseURL: "javascript:alert(1)"}, r); got != "" {
		t.Fatalf("a misconfigured base URL must give no origin, got %q", got)
	}
}

func TestMCPPublicOriginFallbackChecksHost(t *testing.T) {
	t.Setenv("FRONTEND_BASE_URL", "")
	r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	r.Host = "10.0.0.5:18000"
	if got := MCPPublicOrigin(nil, r); got != "http://10.0.0.5:18000" {
		t.Fatalf("fallback = %q", got)
	}
	r.Header.Set("X-Forwarded-Proto", "https")
	if got := MCPPublicOrigin(nil, r); got != "https://10.0.0.5:18000" {
		t.Fatalf("forwarded proto = %q", got)
	}
	for _, host := range []string{`evil.example", x="`, "evil.example/path", "user@evil.example", "evil example", ""} {
		r.Host = host
		if got := MCPPublicOrigin(nil, r); got != "" {
			t.Errorf("Host %q gave origin %q", host, got)
		}
	}
}

// ---- redirect URIs ----

func TestValidateRedirectURI(t *testing.T) {
	ok := []string{
		"https://claude.ai/api/mcp/auth_callback",
		"http://127.0.0.1:33418/callback", "http://localhost/cb", "http://[::1]:8080/cb",
		"cursor://anysphere.cursor-retrieval/oauth/user-werag/callback",
		"vscode://vscode.github-authentication/did-authenticate",
		"com.example.app:/oauth2redirect",
	}
	for _, u := range ok {
		if msg := validateRedirectURI(u); msg != "" {
			t.Errorf("%s refused: %s", u, msg)
		}
	}
	bad := []string{
		"javascript:alert(1)", "JAVASCRIPT:alert(1)", "data:text/html,x", "file:///etc/passwd",
		"about:blank", "blob:https://x/1", "http://evil.example/cb", "http://10.0.0.5/cb",
		"https://claude.ai/cb#frag", "https://user:pw@claude.ai/cb", "https:///nohost", "/relative",
		"", "https://x.example/" + strings.Repeat("a", 2000), "vbscript:x", "https://x.example/a b",
	}
	for _, u := range bad {
		if msg := validateRedirectURI(u); msg == "" {
			t.Errorf("%q accepted", u)
		}
	}
}

func TestRedirectURIMatches(t *testing.T) {
	cases := []struct {
		reg, req string
		want     bool
	}{
		{"https://claude.ai/cb", "https://claude.ai/cb", true},
		{"https://claude.ai/cb", "https://claude.ai/cb/", false},
		{"https://claude.ai/cb", "https://claude.ai:8443/cb", false},
		{"http://127.0.0.1:33418/callback", "http://127.0.0.1:5555/callback", true},
		{"http://127.0.0.1/callback", "http://127.0.0.1:5555/callback", true},
		{"http://localhost:1/callback", "http://localhost:2/callback", true},
		{"http://[::1]:1/cb", "http://[::1]:9/cb", true},
		{"http://127.0.0.1:1/callback", "http://localhost:1/callback", false},
		{"http://127.0.0.1:1/callback", "http://127.0.0.1:1/other", false},
		{"http://127.0.0.1:1/callback", "http://127.0.0.1:2/callback#x", false},
		{"cursor://a/b", "cursor://a/b", true},
		{"cursor://a/b", "cursor://a/c", false},
	}
	for _, c := range cases {
		if got := redirectURIMatches(c.reg, c.req); got != c.want {
			t.Errorf("%s vs %s = %v", c.reg, c.req, got)
		}
	}
}

// ---- registration ----

func TestRegisterValidation(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("http://127.0.0.1:%d/cb", 1000+i)
	}
	cases := []struct {
		name string
		req  types.MCPConnectRegisterRequest
		code string
	}{
		{"no redirect", types.MCPConnectRegisterRequest{}, "invalid_redirect_uri"},
		{"too many redirects", types.MCPConnectRegisterRequest{RedirectURIs: tooMany}, "invalid_redirect_uri"},
		{"javascript", types.MCPConnectRegisterRequest{RedirectURIs: []string{"javascript:alert(1)"}}, "invalid_redirect_uri"},
		{"data", types.MCPConnectRegisterRequest{RedirectURIs: []string{"data:text/html,x"}}, "invalid_redirect_uri"},
		{"file", types.MCPConnectRegisterRequest{RedirectURIs: []string{"file:///x"}}, "invalid_redirect_uri"},
		{"about", types.MCPConnectRegisterRequest{RedirectURIs: []string{"about:blank"}}, "invalid_redirect_uri"},
		{"blob", types.MCPConnectRegisterRequest{RedirectURIs: []string{"blob:https://a/b"}}, "invalid_redirect_uri"},
		{"remote http", types.MCPConnectRegisterRequest{RedirectURIs: []string{"http://evil.example/cb"}}, "invalid_redirect_uri"},
		{"fragment", types.MCPConnectRegisterRequest{RedirectURIs: []string{"https://a.example/cb#x"}}, "invalid_redirect_uri"},
		{"long name", types.MCPConnectRegisterRequest{ClientName: strings.Repeat("n", 201),
			RedirectURIs: []string{"https://a.example/cb"}}, "invalid_client_metadata"},
		{"confidential", types.MCPConnectRegisterRequest{TokenEndpointAuthMethod: "client_secret_basic",
			RedirectURIs: []string{"https://a.example/cb"}}, "invalid_client_metadata"},
		{"implicit", types.MCPConnectRegisterRequest{GrantTypes: []string{"implicit"},
			RedirectURIs: []string{"https://a.example/cb"}}, "invalid_client_metadata"},
	}
	for _, c := range cases {
		_, err := svc.Register(ctx, c.req)
		if got := oauthCode(t, err); got != c.code {
			t.Errorf("%s: %s, want %s", c.name, got, c.code)
		}
	}
	c, err := svc.Register(ctx, types.MCPConnectRegisterRequest{RedirectURIs: []string{"https://a.example/cb"},
		TokenEndpointAuthMethod: "none", GrantTypes: []string{"authorization_code", "refresh_token"}})
	if err != nil || !strings.HasPrefix(c.ID, types.MCPConnectClientIDPrefix) || c.ClientName != mcpConnectDefaultClientName {
		t.Fatalf("register = %+v, %v", c, err)
	}
}

func TestRegisterPrunesUnusedClients(t *testing.T) {
	svc, db, now := newMCPConnectTestService(t)
	old := registerTestClient(t, svc, "https://a.example/cb")
	used := registerTestClient(t, svc, "https://a.example/cb")
	db.Model(&types.MCPConnectClient{}).Where("id = ?", used).Update("first_grant_at", *now)
	*now = now.Add(8 * 24 * time.Hour)
	registerTestClient(t, svc, "https://a.example/cb")
	var ids []string
	db.Model(&types.MCPConnectClient{}).Pluck("id", &ids)
	for _, id := range ids {
		if id == old {
			t.Fatal("an unused registration older than 7 days must be pruned")
		}
	}
	if len(ids) != 2 {
		t.Fatalf("clients = %v", ids)
	}
}

// ---- authorization request ----

func TestValidateAuthorize(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	id := registerTestClient(t, svc, "http://127.0.0.1:33418/callback", "https://app.example/cb")
	_, challenge := pkcePair("a")

	a, err := svc.ValidateAuthorize(ctx, testOrigin, authorizeReq(id, "http://127.0.0.1:5555/callback", challenge))
	if err != nil {
		t.Fatalf("loopback port variance must be accepted: %v", err)
	}
	if a.ClientName != "Claude Code" || a.RedirectHost != "127.0.0.1:5555" || a.Scope != types.MCPConnectScope ||
		a.Resource != testOrigin+"/mcp" {
		t.Fatalf("authorization = %+v", a)
	}

	// fatal: never redirect
	for name, req := range map[string]types.MCPConnectAuthorizeRequest{
		"unknown client":        authorizeReq("mcpc_nope", "https://app.example/cb", challenge),
		"no client":             authorizeReq("", "https://app.example/cb", challenge),
		"redirect mismatch":     authorizeReq(id, "https://evil.example/cb", challenge),
		"redirect path differs": authorizeReq(id, "https://app.example/cb2", challenge),
		"no redirect":           authorizeReq(id, "", challenge),
	} {
		_, err := svc.ValidateAuthorize(ctx, testOrigin, req)
		if !isFatal(err) {
			t.Errorf("%s: want a fatal error, got %v", name, err)
		}
		if to := svc.ErrorRedirect(testOrigin, req, err); to != "" {
			t.Errorf("%s: redirected to %s", name, to)
		}
	}

	// redirectable
	plain := authorizeReq(id, "https://app.example/cb", challenge)
	plain.CodeChallengeMethod = "plain"
	noPKCE := authorizeReq(id, "https://app.example/cb", "")
	noPKCE.CodeChallengeMethod = ""
	token := authorizeReq(id, "https://app.example/cb", challenge)
	token.ResponseType = "token"
	otherResource := authorizeReq(id, "https://app.example/cb", challenge)
	otherResource.Resource = []string{"https://other.example/mcp"}
	for name, c := range map[string]struct {
		req  types.MCPConnectAuthorizeRequest
		code string
	}{
		"plain PKCE":     {plain, "invalid_request"},
		"missing PKCE":   {noPKCE, "invalid_request"},
		"implicit":       {token, "unsupported_response_type"},
		"other resource": {otherResource, "invalid_target"},
	} {
		_, err := svc.ValidateAuthorize(ctx, testOrigin, c.req)
		if got := oauthCode(t, err); got != c.code || isFatal(err) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		to, _ := url.Parse(svc.ErrorRedirect(testOrigin, c.req, err))
		if to == nil || to.Host != "app.example" || to.Query().Get("error") != c.code ||
			to.Query().Get("state") != "st-1" || to.Query().Get("iss") != testOrigin {
			t.Errorf("%s: redirect %v", name, to)
		}
	}

	// a resource with a trailing slash or upper-case host is the same one
	same := authorizeReq(id, "https://app.example/cb", challenge)
	same.Resource = []string{"https://WERAG.example/mcp/"}
	if _, err := svc.ValidateAuthorize(ctx, testOrigin, same); err != nil {
		t.Fatalf("canonical resource refused: %v", err)
	}
	// no resource at all is ours
	same.Resource = nil
	if _, err := svc.ValidateAuthorize(ctx, testOrigin, same); err != nil {
		t.Fatalf("absent resource refused: %v", err)
	}
}

// ---- code, token, refresh, revoke ----

type issued struct {
	clientID, redirect, verifier string
	resp                         *types.MCPConnectTokenResponse
}

func approveAndExchange(t *testing.T, svc *mcpConnectService, userID string, tenantID uint64) issued {
	t.Helper()
	ctx := context.Background()
	id := registerTestClient(t, svc, "http://127.0.0.1:33418/callback")
	redirect := "http://127.0.0.1:40000/callback"
	verifier, challenge := pkcePair("v")
	to, err := svc.Approve(ctx, testOrigin, authorizeReq(id, redirect, challenge), userID, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	code := u.Query().Get("code")
	if code == "" || u.Query().Get("state") != "st-1" || u.Query().Get("iss") != testOrigin || u.Port() != "40000" {
		t.Fatalf("approve redirect = %s", to)
	}
	resp, err := svc.ExchangeCode(ctx, testOrigin, code, id, redirect, verifier, []string{testOrigin + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	return issued{clientID: id, redirect: redirect, verifier: verifier + "|" + code, resp: resp}
}

func TestExchangeIssuesTokensActingAsPerson(t *testing.T) {
	svc, db, _ := newMCPConnectTestService(t)
	got := approveAndExchange(t, svc, "u1", 7)
	if !strings.HasPrefix(got.resp.AccessToken, types.MCPConnectAccessPrefix) ||
		!strings.HasPrefix(got.resp.RefreshToken, types.MCPConnectRefreshPrefix) ||
		got.resp.ExpiresIn != 3600 || got.resp.TokenType != "Bearer" || got.resp.Scope != "mcp:read" {
		t.Fatalf("token response = %+v", got.resp)
	}
	tok, err := svc.AuthenticateAccess(context.Background(), got.resp.AccessToken, testOrigin+"/mcp")
	if err != nil || tok.UserID != "u1" || tok.TenantID != 7 || tok.OAuthGrantID == "" || tok.Name != "Claude Code" {
		t.Fatalf("access = %+v, %v", tok, err)
	}
	// stored hashed only
	var n int64
	db.Model(&types.MCPConnectToken{}).Where("token_hash = ?", got.resp.AccessToken).Count(&n)
	if n != 0 {
		t.Fatal("plaintext token stored")
	}
	// the refresh token is not an access token
	if _, err := svc.AuthenticateAccess(context.Background(), got.resp.RefreshToken, testOrigin+"/mcp"); err == nil {
		t.Fatal("refresh token accepted on /mcp")
	}
}

func TestExchangeChecks(t *testing.T) {
	ctx := context.Background()
	type tc struct {
		name   string
		mutate func(code, client, redirect, verifier *string, resources *[]string, now *time.Time)
		want   string
	}
	cases := []tc{
		{"wrong verifier", func(_, _, _, v *string, _ *[]string, _ *time.Time) { *v = strings.Repeat("x", 64) }, "invalid_grant"},
		{"wrong redirect", func(_, _, r *string, _ *string, _ *[]string, _ *time.Time) { *r = "http://127.0.0.1:40001/callback" }, "invalid_grant"},
		{"wrong client", func(_, c, _, _ *string, _ *[]string, _ *time.Time) { *c = "mcpc_other" }, "invalid_grant"},
		{"expired", func(_, _, _, _ *string, _ *[]string, now *time.Time) { *now = now.Add(6 * time.Minute) }, "invalid_grant"},
		{"other resource", func(_, _, _, _ *string, res *[]string, _ *time.Time) { *res = []string{"https://x.example/mcp"} }, "invalid_target"},
		{"unknown code", func(code, _, _, _ *string, _ *[]string, _ *time.Time) { *code = "nope" }, "invalid_grant"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, _, now := newMCPConnectTestService(t)
			id := registerTestClient(t, svc, "http://127.0.0.1:33418/callback")
			redirect := "http://127.0.0.1:40000/callback"
			verifier, challenge := pkcePair("q")
			to, err := svc.Approve(ctx, testOrigin, authorizeReq(id, redirect, challenge), "u1", 7)
			if err != nil {
				t.Fatal(err)
			}
			u, _ := url.Parse(to)
			code := u.Query().Get("code")
			resources := []string{testOrigin + "/mcp"}
			c.mutate(&code, &id, &redirect, &verifier, &resources, now)
			_, err = svc.ExchangeCode(ctx, testOrigin, code, id, redirect, verifier, resources)
			if got := oauthCode(t, err); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestCodeReplayRevokesFirstIssue(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 7)
	parts := strings.SplitN(got.verifier, "|", 2)
	_, err := svc.ExchangeCode(ctx, testOrigin, parts[1], got.clientID, got.redirect, parts[0], nil)
	if oauthCode(t, err) != "invalid_grant" {
		t.Fatal("second use must fail")
	}
	if _, err := svc.AuthenticateAccess(ctx, got.resp.AccessToken, testOrigin+"/mcp"); !errors.Is(err, ErrMCPConnectTokenInvalid) {
		t.Fatalf("access token after replay: %v", err)
	}
	if _, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("refresh token must die with the replay")
	}
}

func TestRefreshRotatesAndReuseRevokesGrant(t *testing.T) {
	svc, _, now := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 7)
	*now = now.Add(2 * time.Hour) // access token expired
	if _, err := svc.AuthenticateAccess(ctx, got.resp.AccessToken, testOrigin+"/mcp"); !errors.Is(err, ErrMCPConnectTokenExpired) {
		t.Fatalf("expired access: %v", err)
	}
	if _, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, "mcpc_other", nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("refresh by another client must fail")
	}
	next, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, []string{testOrigin + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if next.RefreshToken == got.resp.RefreshToken || next.AccessToken == got.resp.AccessToken {
		t.Fatal("refresh must rotate both tokens")
	}
	tok, err := svc.AuthenticateAccess(ctx, next.AccessToken, testOrigin+"/mcp")
	if err != nil || tok.UserID != "u1" || tok.TenantID != 7 {
		t.Fatalf("new access keeps the grant's person and organization: %+v %v", tok, err)
	}
	// the rotated refresh token comes back after the grace: the whole grant ends
	*now = now.Add(types.MCPConnectRefreshReuseGrace + time.Second)
	if _, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("reuse must fail")
	}
	if _, err := svc.AuthenticateAccess(ctx, next.AccessToken, testOrigin+"/mcp"); !errors.Is(err, ErrMCPConnectTokenInvalid) {
		t.Fatalf("access after reuse: %v", err)
	}
	if _, err := svc.Refresh(ctx, testOrigin, next.RefreshToken, got.clientID, nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("the newest refresh token must die too")
	}
}

func TestRefreshExpires(t *testing.T) {
	svc, _, now := newMCPConnectTestService(t)
	got := approveAndExchange(t, svc, "u1", 7)
	*now = now.Add(91 * 24 * time.Hour)
	if _, err := svc.Refresh(context.Background(), testOrigin, got.resp.RefreshToken, got.clientID, nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("expired refresh token accepted")
	}
}

func TestRevokeToken(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 7)
	if err := svc.RevokeToken(ctx, "mcpa_unknown", ""); err != nil {
		t.Fatalf("unknown token: %v", err)
	}
	if err := svc.RevokeToken(ctx, got.resp.AccessToken, "mcpc_other"); oauthCode(t, err) != "invalid_client" {
		t.Fatal("another client's revoke must be refused")
	}
	// revoking the access token leaves the grant
	if err := svc.RevokeToken(ctx, got.resp.AccessToken, got.clientID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateAccess(ctx, got.resp.AccessToken, testOrigin+"/mcp"); err == nil {
		t.Fatal("revoked access token accepted")
	}
	next, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil)
	if err != nil {
		t.Fatal(err)
	}
	// revoking the refresh token ends the grant
	if err := svc.RevokeToken(ctx, next.RefreshToken, got.clientID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateAccess(ctx, next.AccessToken, testOrigin+"/mcp"); err == nil {
		t.Fatal("access token outlived its revoked grant")
	}
	if grants, _ := svc.ListGrants(ctx, "u1"); len(grants) != 0 {
		t.Fatalf("grants = %d", len(grants))
	}
}

func TestAccessTokenAudience(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	got := approveAndExchange(t, svc, "u1", 7)
	for _, aud := range []string{"https://other.example/mcp", "", testOrigin + "/mcp/x"} {
		if _, err := svc.AuthenticateAccess(context.Background(), got.resp.AccessToken, aud); !errors.Is(err, ErrMCPConnectTokenInvalid) {
			t.Errorf("audience %q accepted: %v", aud, err)
		}
	}
}

func TestConnectedAppsListAndRevoke(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 0)
	grants, err := svc.ListGrants(ctx, "u1")
	if err != nil || len(grants) != 1 || grants[0].ClientName != "Claude Code" || grants[0].TenantID != 0 {
		t.Fatalf("grants = %+v %v", grants, err)
	}
	if err := svc.RevokeGrant(ctx, "someone-else", grants[0].ID); !errors.Is(err, ErrMCPConnectGrantNotFound) {
		t.Fatalf("another person's revoke: %v", err)
	}
	if err := svc.RevokeGrant(ctx, "u1", grants[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateAccess(ctx, got.resp.AccessToken, testOrigin+"/mcp"); err == nil {
		t.Fatal("access after disconnect")
	}
	if err := svc.RevokeGrant(ctx, "u1", grants[0].ID); !errors.Is(err, ErrMCPConnectGrantNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
}

func TestPasswordChangeRevokesConnectedApps(t *testing.T) {
	svc, db, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 7)
	other := approveAndExchange(t, svc, "u2", 7)
	personal := NewMCPUserTokenService(repository.NewMCPUserTokenRepository(db))
	revokers := MCPUserTokenRevokers{personal, svc}
	// the user service calls exactly this on a password change or reset
	us := &userService{}
	us.SetMCPUserTokenRevoker(revokers)
	us.revokeMCPUserTokens(ctx, "u1")
	if _, err := svc.AuthenticateAccess(ctx, got.resp.AccessToken, testOrigin+"/mcp"); err == nil {
		t.Fatal("access token survived the password change")
	}
	if _, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil); err == nil {
		t.Fatal("refresh token survived the password change")
	}
	if _, err := svc.AuthenticateAccess(ctx, other.resp.AccessToken, testOrigin+"/mcp"); err != nil {
		t.Fatalf("another person's app must stay: %v", err)
	}
}

func TestConnectedAppsDoNotCountTowardPersonalTokens(t *testing.T) {
	svc, db, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	personal := NewMCPUserTokenService(repository.NewMCPUserTokenRepository(db))
	for i := 0; i < types.MaxLiveMCPUserTokens; i++ {
		if _, _, err := personal.Create(ctx, "u1", 7, fmt.Sprintf("t%d", i), 0); err != nil {
			t.Fatal(err)
		}
	}
	approveAndExchange(t, svc, "u1", 7) // still possible at the personal limit
	if _, _, err := personal.Create(ctx, "u2", 7, "x", 0); err != nil {
		t.Fatal(err)
	}
	approveAndExchange(t, svc, "u2", 7)
	approveAndExchange(t, svc, "u2", 7)
	// and connected apps never block a personal token
	if _, _, err := personal.Create(ctx, "u2", 7, "y", 0); err != nil {
		t.Fatalf("personal token refused after connected apps: %v", err)
	}
	if _, _, err := personal.Create(ctx, "u1", 7, "over", 0); err == nil {
		t.Fatal("the personal limit itself must still hold")
	}
}

func TestApproveCapsConnectedApps(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	id := registerTestClient(t, svc, "https://app.example/cb")
	_, challenge := pkcePair("c")
	for i := 0; i < types.MaxLiveMCPConnectGrants; i++ {
		approveAndExchange(t, svc, "u1", 7)
	}
	if _, err := svc.Approve(ctx, testOrigin, authorizeReq(id, "https://app.example/cb", challenge), "u1", 7); err == nil {
		t.Fatal("approve beyond the connected-app cap")
	}
}

// ---- client metadata documents ----

type cimdTransport struct {
	calls int
	body  string
	code  int
}

func (f *cimdTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls++
	code := f.code
	if code == 0 {
		code = http.StatusOK
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(f.body)),
		Header: http.Header{"Content-Type": {"application/json"}}, Request: req}, nil
}

const cimdURL = "https://client.example.test/oauth/metadata.json"

func cimdDoc(clientID string, redirects ...string) string {
	return fmt.Sprintf(`{"client_id":%q,"client_name":"Example Agent","redirect_uris":["%s"],"token_endpoint_auth_method":"none"}`,
		clientID, strings.Join(redirects, `","`))
}

// withCIMDHost whitelists the test host so the SSRF check skips DNS; the
// fake transport still sits under the SSRF-validating round tripper.
func withCIMDHost(t *testing.T) {
	t.Helper()
	secutils.SetSSRFWhitelistFromRaw("client.example.test")
	t.Cleanup(secutils.ResetSSRFWhitelistForTest)
}

func TestCIMDClient(t *testing.T) {
	withCIMDHost(t)
	svc, _, _ := newMCPConnectTestService(t)
	tr := &cimdTransport{body: cimdDoc(cimdURL, "http://127.0.0.1:9999/cb")}
	svc.cimd.transport = tr
	_, challenge := pkcePair("m")
	a, err := svc.ValidateAuthorize(context.Background(), testOrigin, authorizeReq(cimdURL, "http://127.0.0.1:1234/cb", challenge))
	if err != nil {
		t.Fatal(err)
	}
	if a.ClientName != "Example Agent" || a.ClientIDHost != "client.example.test" || !a.LocalhostRedirect {
		t.Fatalf("authorization = %+v", a)
	}
	// cached
	if _, err := svc.ValidateAuthorize(context.Background(), testOrigin, authorizeReq(cimdURL, "http://127.0.0.1:1234/cb", challenge)); err != nil || tr.calls != 1 {
		t.Fatalf("calls = %d, %v", tr.calls, err)
	}
}

func TestCIMDRefusals(t *testing.T) {
	withCIMDHost(t)
	_, challenge := pkcePair("m")
	cases := map[string]struct {
		clientID string
		tr       *cimdTransport
	}{
		"mismatched client_id": {cimdURL, &cimdTransport{body: cimdDoc("https://client.example.test/other.json", "https://a.example/cb")}},
		"oversize":             {cimdURL, &cimdTransport{body: `{"client_id":"` + cimdURL + `","pad":"` + strings.Repeat("x", 17<<10) + `"}`}},
		"not json":             {cimdURL, &cimdTransport{body: "<html>"}},
		"http 404":             {cimdURL, &cimdTransport{code: 404, body: "{}"}},
		"bad redirect in doc":  {cimdURL, &cimdTransport{body: cimdDoc(cimdURL, "javascript:alert(1)")}},
		"confidential":         {cimdURL, &cimdTransport{body: `{"client_id":"` + cimdURL + `","client_name":"x","redirect_uris":["https://a.example/cb"],"token_endpoint_auth_method":"private_key_jwt"}`}},
		"non-https":            {"http://client.example.test/meta.json", &cimdTransport{body: cimdDoc("http://client.example.test/meta.json", "https://a.example/cb")}},
		"no path":              {"https://client.example.test/", &cimdTransport{body: cimdDoc("https://client.example.test/", "https://a.example/cb")}},
		"ssrf loopback":        {"https://127.0.0.1/meta.json", &cimdTransport{body: cimdDoc("https://127.0.0.1/meta.json", "https://a.example/cb")}},
		"ssrf metadata ip":     {"https://169.254.169.254/latest/meta.json", &cimdTransport{body: "{}"}},
		"ssrf localhost":       {"https://localhost/meta.json", &cimdTransport{body: cimdDoc("https://localhost/meta.json", "https://a.example/cb")}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			svc, _, _ := newMCPConnectTestService(t)
			svc.cimd.transport = c.tr
			_, err := svc.ValidateAuthorize(context.Background(), testOrigin, authorizeReq(c.clientID, "https://a.example/cb", challenge))
			if !isFatal(err) {
				t.Fatalf("want a fatal refusal, got %v", err)
			}
			if strings.HasPrefix(name, "ssrf") && c.tr.calls != 0 {
				t.Fatal("an SSRF-blocked target reached the transport")
			}
		})
	}
}

func TestMCPUserTokenRevokersRunsAll(t *testing.T) {
	a := &countingRevoker{err: errors.New("down")}
	b := &countingRevoker{}
	n, err := MCPUserTokenRevokers{a, nil, b}.RevokeAllForUser(context.Background(), "u1")
	if err == nil || a.calls != 1 || b.calls != 1 || n != 1 {
		t.Fatalf("n=%d err=%v calls=%d,%d", n, err, a.calls, b.calls)
	}
}

type countingRevoker struct {
	calls int
	err   error
}

func (c *countingRevoker) RevokeAllForUser(context.Context, string) (int64, error) {
	c.calls++
	if c.err != nil {
		return 0, c.err
	}
	return 1, nil
}

// Within the grace an honest double refresh (two processes, a retry after a
// lost response) is refused without ending the grant.
func TestRefreshReuseWithinGraceKeepsGrant(t *testing.T) {
	svc, _, now := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 7)
	next, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(types.MCPConnectRefreshReuseGrace - time.Second)
	if _, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("reuse within the grace must still be refused")
	}
	if _, err := svc.AuthenticateAccess(ctx, next.AccessToken, testOrigin+"/mcp"); err != nil {
		t.Fatalf("grant ended by a reuse within the grace: %v", err)
	}
	if _, err := svc.Refresh(ctx, testOrigin, next.RefreshToken, got.clientID, nil); err != nil {
		t.Fatalf("the newest refresh token must keep working: %v", err)
	}
}

// lostRaceRepo makes RotateRefresh lose to a concurrent rotation.
type lostRaceRepo struct {
	interfaces.MCPConnectRepository
}

func (lostRaceRepo) RotateRefresh(context.Context, string, *types.MCPConnectGrant,
	*types.MCPConnectToken, *types.MCPConnectToken, time.Time) (bool, error) {
	return false, nil
}

func TestRefreshLostRaceKeepsGrant(t *testing.T) {
	svc, _, _ := newMCPConnectTestService(t)
	ctx := context.Background()
	got := approveAndExchange(t, svc, "u1", 7)
	real := svc.repo
	svc.repo = lostRaceRepo{real}
	if _, err := svc.Refresh(ctx, testOrigin, got.resp.RefreshToken, got.clientID, nil); oauthCode(t, err) != "invalid_grant" {
		t.Fatal("a lost race must be refused")
	}
	svc.repo = real
	if _, err := svc.AuthenticateAccess(ctx, got.resp.AccessToken, testOrigin+"/mcp"); err != nil {
		t.Fatalf("a lost race must not revoke the grant: %v", err)
	}
}

func TestRedirectHost(t *testing.T) {
	cases := map[string]string{
		"https://claude.ai/api/mcp/auth_callback":                       "claude.ai",
		"http://127.0.0.1:5555/callback":                                "127.0.0.1:5555",
		"https://chatgpt.com:8443/cb":                                   "chatgpt.com:8443",
		"cursor://anysphere.cursor-retrieval/oauth/user-werag/callback": "cursor://anysphere.cursor-retrieval",
		"vscode://vscode.github-authentication/did-authenticate":        "vscode://vscode.github-authentication",
		"com.example.app:/oauth2redirect":                               "com.example.app:",
	}
	for in, want := range cases {
		if got := redirectHost(in); got != want {
			t.Errorf("redirectHost(%q) = %q, want %q", in, got, want)
		}
	}
}
