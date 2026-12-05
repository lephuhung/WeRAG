package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/config"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// mcpConnectUnusedClientTTL: a registration never used for a grant within
// this time is deleted at the next registration.
const mcpConnectUnusedClientTTL = 7 * 24 * time.Hour

var (
	// ErrMCPConnectGrantNotFound: no live grant of the caller has this id.
	ErrMCPConnectGrantNotFound = errors.New("connected app not found")
	// ErrMCPConnectTokenInvalid / ErrMCPConnectTokenExpired: an access
	// token presented on /mcp is unknown, revoked, for another audience,
	// or past its expiry.
	ErrMCPConnectTokenInvalid = errors.New("access token invalid")
	ErrMCPConnectTokenExpired = errors.New("access token expired")
)

func oauthErr(code, desc string) *types.OAuthError {
	return &types.OAuthError{Code: code, Description: desc}
}

func oauthFatal(code, desc string) *types.OAuthError {
	return &types.OAuthError{Code: code, Description: desc, Fatal: true}
}

type mcpConnectService struct {
	repo interfaces.MCPConnectRepository
	cfg  *config.Config
	cimd *cimdResolver
	now  func() time.Time
}

// NewMCPConnectService creates the OAuth 2.1 authorization server of /mcp.
func NewMCPConnectService(repo interfaces.MCPConnectRepository, cfg *config.Config) interfaces.MCPConnectService {
	return &mcpConnectService{repo: repo, cfg: cfg, cimd: newCIMDResolver(), now: time.Now}
}

func (s *mcpConnectService) PublicOrigin(r *http.Request) string { return MCPPublicOrigin(s.cfg, r) }

func (s *mcpConnectService) Resource(r *http.Request) string {
	return mcpResourceFor(s.PublicOrigin(r))
}

func randomSecret(prefix string) (string, error) {
	buf := make([]byte, mcpEndpointTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// ---- registration (RFC 7591) ----

func (s *mcpConnectService) Register(
	ctx context.Context, req types.MCPConnectRegisterRequest,
) (*types.MCPConnectClient, error) {
	if m := req.TokenEndpointAuthMethod; m != "" && m != "none" {
		return nil, oauthErr("invalid_client_metadata", "only public clients are supported (token_endpoint_auth_method none)")
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			return nil, oauthErr("invalid_client_metadata", "unsupported grant type "+g)
		}
	}
	for _, rt := range req.ResponseTypes {
		if rt != "code" {
			return nil, oauthErr("invalid_client_metadata", "unsupported response type "+rt)
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if len(name) > mcpConnectMaxClientNameLen {
		return nil, oauthErr("invalid_client_metadata", "client_name is too long")
	}
	if name == "" {
		name = mcpConnectDefaultClientName
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > mcpConnectMaxRedirectURIs {
		return nil, oauthErr("invalid_redirect_uri", fmt.Sprintf("1 to %d redirect_uris are required", mcpConnectMaxRedirectURIs))
	}
	for _, u := range req.RedirectURIs {
		if msg := validateRedirectURI(u); msg != "" {
			return nil, oauthErr("invalid_redirect_uri", msg)
		}
	}
	now := s.now()
	if n, err := s.repo.PruneUnusedClients(ctx, now.Add(-mcpConnectUnusedClientTTL)); err != nil {
		logger.Warnf(ctx, "[mcp-connect] pruning unused clients failed: %v", err)
	} else if n > 0 {
		logger.Infof(ctx, "[mcp-connect] pruned %d unused client registrations", n)
	}
	id, err := randomSecret(types.MCPConnectClientIDPrefix)
	if err != nil {
		return nil, err
	}
	c := &types.MCPConnectClient{
		ID:           id,
		ClientName:   name,
		RedirectURIs: types.StringArray(req.RedirectURIs),
		CreatedAt:    now,
	}
	if err := s.repo.CreateClient(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

// ---- authorization request ----

type resolvedClient struct {
	ID           string
	Name         string
	RedirectURIs []string
	Document     bool // metadata-document client
}

func (s *mcpConnectService) resolveClient(ctx context.Context, clientID string) (*resolvedClient, error) {
	if isCIMDClientID(clientID) {
		doc, err := s.cimd.resolve(ctx, clientID)
		if err != nil {
			logger.Infof(ctx, "[mcp-connect] client metadata %q refused: %v", clientID, err)
			return nil, oauthFatal("invalid_client", "client metadata document refused: "+err.Error())
		}
		return &resolvedClient{ID: doc.ClientID, Name: doc.ClientName, RedirectURIs: doc.RedirectURIs, Document: true}, nil
	}
	if !strings.HasPrefix(clientID, types.MCPConnectClientIDPrefix) || len(clientID) > 64 {
		return nil, oauthFatal("invalid_client", "unknown client")
	}
	c, err := s.repo.GetClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, oauthFatal("invalid_client", "unknown client")
	}
	return &resolvedClient{ID: c.ID, Name: c.ClientName, RedirectURIs: c.RedirectURIs}, nil
}

func (s *mcpConnectService) ValidateAuthorize(
	ctx context.Context, origin string, req types.MCPConnectAuthorizeRequest,
) (*types.MCPConnectAuthorization, error) {
	resource := mcpResourceFor(origin)
	if resource == "" {
		return nil, oauthFatal("server_error", "the public address of this site is not configured")
	}
	// Until the client and redirect URI are known good, nothing redirects.
	if req.ClientID == "" {
		return nil, oauthFatal("invalid_request", "client_id is required")
	}
	client, err := s.resolveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if req.RedirectURI == "" {
		return nil, oauthFatal("invalid_request", "redirect_uri is required")
	}
	if !redirectRegistered(client.RedirectURIs, req.RedirectURI) {
		return nil, oauthFatal("invalid_request", "redirect_uri is not registered for this client")
	}
	if len(req.State) > mcpConnectMaxStateLen {
		return nil, oauthFatal("invalid_request", "state is too long")
	}
	// From here errors go back to the client.
	if req.ResponseType != "code" {
		return nil, oauthErr("unsupported_response_type", "response_type must be code")
	}
	if req.CodeChallenge == "" {
		return nil, oauthErr("invalid_request", "PKCE code_challenge is required")
	}
	if req.CodeChallengeMethod != "S256" {
		return nil, oauthErr("invalid_request", "code_challenge_method must be S256")
	}
	if !codeChallengeRe.MatchString(req.CodeChallenge) {
		return nil, oauthErr("invalid_request", "code_challenge is malformed")
	}
	if !resourcesMatch(req.Resource, resource) {
		return nil, oauthErr("invalid_target", "resource must be "+resource)
	}
	if len(req.Scope) > mcpConnectMaxScopeLen {
		return nil, oauthErr("invalid_scope", "scope is too long")
	}
	localOnly := true
	for _, u := range client.RedirectURIs {
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme != "http" || !isLoopbackHost(pu.Hostname()) {
			localOnly = false
		}
	}
	out := &types.MCPConnectAuthorization{
		ClientID:          client.ID,
		ClientName:        client.Name,
		RedirectURI:       req.RedirectURI,
		RedirectHost:      redirectHost(req.RedirectURI),
		LocalhostRedirect: client.Document && localOnly,
		// Whatever was asked, the grant is the one read-only scope.
		Scope:         types.MCPConnectScope,
		Resource:      resource,
		State:         req.State,
		CodeChallenge: req.CodeChallenge,
	}
	if client.Document {
		if u, err := url.Parse(client.ID); err == nil {
			out.ClientIDHost = u.Host
		}
	}
	return out, nil
}

func (s *mcpConnectService) authorizeRedirect(origin string, a *types.MCPConnectAuthorization, params url.Values) string {
	params.Set("state", a.State)
	// RFC 9207: tells the client which server answered (mix-up defence).
	params.Set("iss", origin)
	return appendQuery(a.RedirectURI, params)
}

func (s *mcpConnectService) Approve(
	ctx context.Context, origin string, req types.MCPConnectAuthorizeRequest, userID string, tenantID uint64,
) (string, error) {
	a, err := s.ValidateAuthorize(ctx, origin, req)
	if err != nil {
		return "", err
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || types.IsSyntheticUserID(userID) {
		return "", apperrors.NewForbiddenError("sign in with a personal account to connect an app")
	}
	now := s.now()
	n, err := s.repo.CountLiveGrants(ctx, userID, now)
	if err != nil {
		return "", err
	}
	if n >= types.MaxLiveMCPConnectGrants {
		return "", apperrors.NewConflictError(fmt.Sprintf(
			"you already have %d connected apps; disconnect one on the MCP page first", types.MaxLiveMCPConnectGrants))
	}
	code, err := randomSecret("")
	if err != nil {
		return "", err
	}
	if err := s.repo.PruneCodes(ctx, now.Add(-time.Hour)); err != nil {
		logger.Warnf(ctx, "[mcp-connect] pruning codes failed: %v", err)
	}
	row := &types.MCPConnectCode{
		CodeHash:      HashMCPEndpointToken(code),
		ClientID:      a.ClientID,
		ClientName:    a.ClientName,
		RedirectURI:   a.RedirectURI,
		CodeChallenge: a.CodeChallenge,
		Resource:      a.Resource,
		Scope:         a.Scope,
		UserID:        userID,
		TenantID:      tenantID,
		ExpiresAt:     now.Add(types.MCPConnectCodeTTL),
		CreatedAt:     now,
	}
	if err := s.repo.CreateCode(ctx, row); err != nil {
		return "", err
	}
	logger.Infof(ctx, "[mcp-connect] %s approved client %q (organization %d)", userID, a.ClientID, tenantID)
	return s.authorizeRedirect(origin, a, url.Values{"code": {code}}), nil
}

func (s *mcpConnectService) Deny(ctx context.Context, origin string, req types.MCPConnectAuthorizeRequest) (string, error) {
	a, err := s.ValidateAuthorize(ctx, origin, req)
	if err != nil {
		return "", err
	}
	return s.authorizeRedirect(origin, a, url.Values{"error": {"access_denied"}}), nil
}

// ErrorRedirect is where a non-fatal authorization error goes: the
// client's redirect URI with error=, error_description, state and iss.
// ValidateAuthorize returns a non-fatal error only after the client and
// the redirect URI passed, so req.RedirectURI is trusted then; a fatal
// error (or any other error) gives "".
func (s *mcpConnectService) ErrorRedirect(origin string, req types.MCPConnectAuthorizeRequest, err error) string {
	var oe *types.OAuthError
	if !errors.As(err, &oe) || oe.Fatal || req.RedirectURI == "" {
		return ""
	}
	a := &types.MCPConnectAuthorization{RedirectURI: req.RedirectURI, State: req.State}
	return s.authorizeRedirect(origin, a, url.Values{"error": {oe.Code}, "error_description": {oe.Description}})
}

// ---- token endpoint ----

func (s *mcpConnectService) newTokenPair(resource string, now time.Time) (
	access, refresh *types.MCPConnectToken, accessPlain, refreshPlain string, err error,
) {
	if accessPlain, err = randomSecret(types.MCPConnectAccessPrefix); err != nil {
		return
	}
	if refreshPlain, err = randomSecret(types.MCPConnectRefreshPrefix); err != nil {
		return
	}
	access = &types.MCPConnectToken{
		TokenHash: HashMCPEndpointToken(accessPlain), Kind: types.MCPConnectTokenKindAccess,
		Audience: resource, ExpiresAt: now.Add(types.MCPConnectAccessTTL), CreatedAt: now,
	}
	refresh = &types.MCPConnectToken{
		TokenHash: HashMCPEndpointToken(refreshPlain), Kind: types.MCPConnectTokenKindRefresh,
		Audience: resource, ExpiresAt: now.Add(types.MCPConnectRefreshTTL), CreatedAt: now,
	}
	return
}

func tokenResponse(access, refresh string, scope string) *types.MCPConnectTokenResponse {
	return &types.MCPConnectTokenResponse{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int64(types.MCPConnectAccessTTL / time.Second),
		RefreshToken: refresh,
		Scope:        scope,
	}
}

func (s *mcpConnectService) ExchangeCode(
	ctx context.Context, origin, code, clientID, redirectURI, verifier string, resources []string,
) (*types.MCPConnectTokenResponse, error) {
	if code == "" || clientID == "" || redirectURI == "" || verifier == "" {
		return nil, oauthErr("invalid_request", "code, client_id, redirect_uri and code_verifier are required")
	}
	now := s.now()
	row, first, err := s.repo.ConsumeCode(ctx, HashMCPEndpointToken(code), now)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, oauthErr("invalid_grant", "unknown authorization code")
	}
	if !first {
		// A second use: whatever the first use issued may be in the wrong
		// hands (RFC 6749 §4.1.2), so it is revoked.
		grantID, err := s.repo.MarkCodeReplayed(ctx, row.ID, now)
		if err != nil {
			return nil, err
		}
		if grantID != "" {
			if err := s.repo.RevokeGrant(ctx, grantID, "code_replay", now); err != nil {
				return nil, err
			}
			logger.Warnf(ctx, "[mcp-connect] authorization code replayed; grant %s revoked", grantID)
		}
		return nil, oauthErr("invalid_grant", "authorization code already used")
	}
	// The code is spent now, whatever the checks below decide.
	switch {
	case !now.Before(row.ExpiresAt):
		return nil, oauthErr("invalid_grant", "authorization code expired")
	case row.ClientID != clientID:
		return nil, oauthErr("invalid_grant", "authorization code was issued to another client")
	case row.RedirectURI != redirectURI:
		return nil, oauthErr("invalid_grant", "redirect_uri does not match the authorization request")
	case !pkceS256Matches(verifier, row.CodeChallenge):
		return nil, oauthErr("invalid_grant", "code_verifier does not match")
	case !resourcesMatch(resources, row.Resource) || mcpResourceFor(origin) != row.Resource:
		return nil, oauthErr("invalid_target", "resource does not match the authorization request")
	}
	access, refresh, accessPlain, refreshPlain, err := s.newTokenPair(row.Resource, now)
	if err != nil {
		return nil, err
	}
	grant := &types.MCPConnectGrant{
		UserID:      row.UserID,
		TenantID:    row.TenantID,
		ClientID:    row.ClientID,
		ClientName:  row.ClientName,
		RedirectURI: row.RedirectURI,
		Resource:    row.Resource,
		Scope:       row.Scope,
		ExpiresAt:   refresh.ExpiresAt,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	ok, err := s.repo.CreateGrantFromCode(ctx, row.ID, grant, access, refresh, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, oauthErr("invalid_grant", "authorization code already used")
	}
	logger.Infof(ctx, "[mcp-connect] grant %s issued to client %q for %s", grant.ID, grant.ClientID, grant.UserID)
	return tokenResponse(accessPlain, refreshPlain, grant.Scope), nil
}

func (s *mcpConnectService) Refresh(
	ctx context.Context, origin, refreshToken, clientID string, resources []string,
) (*types.MCPConnectTokenResponse, error) {
	if refreshToken == "" || clientID == "" {
		return nil, oauthErr("invalid_request", "refresh_token and client_id are required")
	}
	if !strings.HasPrefix(refreshToken, types.MCPConnectRefreshPrefix) {
		return nil, oauthErr("invalid_grant", "unknown refresh token")
	}
	now := s.now()
	tg, err := s.repo.GetTokenWithGrant(ctx, HashMCPEndpointToken(refreshToken))
	if err != nil {
		return nil, err
	}
	if tg == nil || tg.Token.Kind != types.MCPConnectTokenKindRefresh {
		return nil, oauthErr("invalid_grant", "unknown refresh token")
	}
	if tg.Grant.ClientID != clientID {
		return nil, oauthErr("invalid_grant", "refresh token was issued to another client")
	}
	if tg.Token.RevokedAt != nil || tg.Grant.RevokedAt != nil {
		return nil, oauthErr("invalid_grant", "refresh token revoked")
	}
	if tg.Token.RotatedAt != nil {
		if now.Sub(*tg.Token.RotatedAt) < types.MCPConnectRefreshReuseGrace {
			return nil, oauthErr("invalid_grant", "refresh token already used")
		}
		return nil, s.refreshReused(ctx, tg.Grant.ID, now)
	}
	if !now.Before(tg.Token.ExpiresAt) || !now.Before(tg.Grant.ExpiresAt) {
		return nil, oauthErr("invalid_grant", "refresh token expired")
	}
	if !resourcesMatch(resources, tg.Grant.Resource) || mcpResourceFor(origin) != tg.Grant.Resource {
		return nil, oauthErr("invalid_target", "resource does not match the grant")
	}
	access, refresh, accessPlain, refreshPlain, err := s.newTokenPair(tg.Grant.Resource, now)
	if err != nil {
		return nil, err
	}
	ok, err := s.repo.RotateRefresh(ctx, tg.Token.ID, &tg.Grant, access, refresh, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Rotated by a concurrent request a moment ago (or revoked, or the
		// grant expired meanwhile): refused, but within the reuse grace, so
		// the grant stays.
		return nil, oauthErr("invalid_grant", "refresh token already used")
	}
	return tokenResponse(accessPlain, refreshPlain, tg.Grant.Scope), nil
}

// refreshReused revokes the whole grant: a rotated refresh token came back,
// so either the client or a thief holds a stale copy (OAuth 2.1 §4.3.1).
func (s *mcpConnectService) refreshReused(ctx context.Context, grantID string, now time.Time) error {
	if err := s.repo.RevokeGrant(ctx, grantID, "refresh_reuse", now); err != nil {
		return err
	}
	logger.Warnf(ctx, "[mcp-connect] rotated refresh token reused; grant %s revoked", grantID)
	return oauthErr("invalid_grant", "refresh token already used")
}

func (s *mcpConnectService) RevokeToken(ctx context.Context, token, clientID string) error {
	if !strings.HasPrefix(token, types.MCPConnectAccessPrefix) && !strings.HasPrefix(token, types.MCPConnectRefreshPrefix) {
		return nil
	}
	tg, err := s.repo.GetTokenWithGrant(ctx, HashMCPEndpointToken(token))
	if err != nil {
		return err
	}
	if tg == nil {
		return nil
	}
	// A public client proves nothing but possession; a client_id that is
	// sent must still be the token's own.
	if clientID != "" && clientID != tg.Grant.ClientID {
		return oauthErr("invalid_client", "token was issued to another client")
	}
	now := s.now()
	if tg.Token.Kind == types.MCPConnectTokenKindRefresh {
		// RFC 7009 §2.1: revoking a refresh token ends the grant.
		return s.repo.RevokeGrant(ctx, tg.Grant.ID, "client_revoked", now)
	}
	return s.repo.RevokeToken(ctx, tg.Token.ID, now)
}

// ---- /mcp ----

func (s *mcpConnectService) AuthenticateAccess(ctx context.Context, token, resource string) (*types.MCPUserToken, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, types.MCPConnectAccessPrefix) || len(token) <= len(types.MCPConnectAccessPrefix) {
		return nil, ErrMCPConnectTokenInvalid
	}
	tg, err := s.repo.GetTokenWithGrant(ctx, HashMCPEndpointToken(token))
	if err != nil {
		return nil, err
	}
	if tg == nil || tg.Token.Kind != types.MCPConnectTokenKindAccess ||
		tg.Token.RevokedAt != nil || tg.Grant.RevokedAt != nil {
		return nil, ErrMCPConnectTokenInvalid
	}
	// Audience: only tokens issued for this resource are accepted.
	if resource == "" || tg.Token.Audience != resource {
		return nil, ErrMCPConnectTokenInvalid
	}
	if !s.now().Before(tg.Token.ExpiresAt) {
		return nil, ErrMCPConnectTokenExpired
	}
	return types.MCPUserTokenFromGrant(&tg.Grant), nil
}

func (s *mcpConnectService) TouchGrant(ctx context.Context, grantID string) error {
	return s.repo.TouchGrant(ctx, grantID, s.now())
}

// ---- connected apps ----

func (s *mcpConnectService) ListGrants(ctx context.Context, userID string) ([]*types.MCPConnectGrant, error) {
	return s.repo.ListLiveGrants(ctx, strings.TrimSpace(userID), s.now())
}

func (s *mcpConnectService) RevokeGrant(ctx context.Context, userID, grantID string) error {
	ok, err := s.repo.RevokeGrantOfUser(ctx, strings.TrimSpace(userID), strings.TrimSpace(grantID), s.now())
	if err != nil {
		return err
	}
	if !ok {
		return ErrMCPConnectGrantNotFound
	}
	return nil
}

// RevokeAllForUser ends every connected app of the person (password change
// or reset); it makes the service an MCPUserTokenRevoker.
func (s *mcpConnectService) RevokeAllForUser(ctx context.Context, userID string) (int64, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, nil
	}
	return s.repo.RevokeAllGrantsOfUser(ctx, userID, "password", s.now())
}

// MCPUserTokenRevokers revokes through each revoker in turn: the personal
// tokens and the connected apps go together on a password change.
type MCPUserTokenRevokers []interfaces.MCPUserTokenRevoker

// RevokeAllForUser runs every revoker even when one fails, and reports the
// first failure.
func (rs MCPUserTokenRevokers) RevokeAllForUser(ctx context.Context, userID string) (int64, error) {
	var total int64
	var first error
	for _, r := range rs {
		if r == nil {
			continue
		}
		n, err := r.RevokeAllForUser(ctx, userID)
		total += n
		if err != nil && first == nil {
			first = err
		}
	}
	return total, first
}
