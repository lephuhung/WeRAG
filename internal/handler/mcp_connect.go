package handler

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/application/service"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"github.com/gin-gonic/gin"
)

// OAuth 2.1 sign-in for the personal /mcp surface. Public, unauthenticated
// endpoints: the discovery documents, registration, token and revocation.
// Signed-in endpoints (human web sessions only): validating, approving and
// refusing an authorization request on the consent page, and the person's
// connected apps.

const (
	// MCPConnectAuthorizePagePath is the consent page (frontend-next).
	MCPConnectAuthorizePagePath = "/oauth/authorize"
	MCPConnectTokenPath         = "/api/v1/oauth/token"
	MCPConnectRegisterPath      = "/api/v1/oauth/register"
	MCPConnectRevokePath        = "/api/v1/oauth/revoke"

	mcpConnectMaxBody = 16 << 10
)

// MCPConnectHandler serves the /mcp authorization server.
type MCPConnectHandler struct {
	svc interfaces.MCPConnectService
}

// NewMCPConnectHandler creates the handler.
func NewMCPConnectHandler(svc interfaces.MCPConnectService) *MCPConnectHandler {
	return &MCPConnectHandler{svc: svc}
}

func (h *MCPConnectHandler) origin(c *gin.Context) (string, bool) {
	origin := h.svc.PublicOrigin(c.Request)
	if origin == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "server_error", "error_description": "the public address of this site is not configured",
		})
		return "", false
	}
	return origin, true
}

// ProtectedResourceMetadata serves RFC 9728 metadata of /mcp, at both
// /.well-known/oauth-protected-resource/mcp and the root form.
func (h *MCPConnectHandler) ProtectedResourceMetadata(c *gin.Context) {
	origin, ok := h.origin(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"resource":                 origin + MCPUserTokenPath,
		"authorization_servers":    []string{origin},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{types.MCPConnectScope},
	})
}

// AuthorizationServerMetadata serves RFC 8414 metadata.
func (h *MCPConnectHandler) AuthorizationServerMetadata(c *gin.Context) {
	origin, ok := h.origin(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"issuer":                                         origin,
		"authorization_endpoint":                         origin + MCPConnectAuthorizePagePath,
		"token_endpoint":                                 origin + MCPConnectTokenPath,
		"registration_endpoint":                          origin + MCPConnectRegisterPath,
		"revocation_endpoint":                            origin + MCPConnectRevokePath,
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"scopes_supported":                               []string{types.MCPConnectScope},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

func oauthJSONError(c *gin.Context, status int, code, desc string) {
	c.JSON(status, gin.H{"error": code, "error_description": desc})
}

// writeOAuthError answers an OAuth error per RFC 6749 §5.2; anything that
// is not an OAuth error is a server error and is logged, not shown.
func writeOAuthError(c *gin.Context, err error) {
	var oe *types.OAuthError
	if errors.As(err, &oe) {
		status := http.StatusBadRequest
		if oe.Code == "invalid_client" {
			status = http.StatusUnauthorized
		}
		oauthJSONError(c, status, oe.Code, oe.Description)
		return
	}
	logger.Errorf(c.Request.Context(), "[mcp-connect] %s failed: %v", c.FullPath(), err)
	oauthJSONError(c, http.StatusInternalServerError, "server_error", "internal error")
}

// Register is dynamic client registration (RFC 7591), public clients only.
func (h *MCPConnectHandler) Register(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, mcpConnectMaxBody+1))
	if err != nil || len(body) > mcpConnectMaxBody {
		oauthJSONError(c, http.StatusBadRequest, "invalid_client_metadata", "request body too large")
		return
	}
	var req types.MCPConnectRegisterRequest
	if err := json.Unmarshal(body, &req); err != nil {
		oauthJSONError(c, http.StatusBadRequest, "invalid_client_metadata", "body must be a JSON object")
		return
	}
	client, err := h.svc.Register(c.Request.Context(), req)
	if err != nil {
		writeOAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"client_id":                  client.ID,
		"client_id_issued_at":        client.CreatedAt.Unix(),
		"client_name":                client.ClientName,
		"redirect_uris":              []string(client.RedirectURIs),
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// parseOAuthForm reads an application/x-www-form-urlencoded body; a
// parameter other than resource may appear once (RFC 6749 §3.2).
func parseOAuthForm(c *gin.Context) (map[string][]string, bool) {
	mt, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if mt != "application/x-www-form-urlencoded" {
		oauthJSONError(c, http.StatusBadRequest, "invalid_request", "body must be application/x-www-form-urlencoded")
		return nil, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, mcpConnectMaxBody)
	if err := c.Request.ParseForm(); err != nil {
		oauthJSONError(c, http.StatusBadRequest, "invalid_request", "malformed or oversized body")
		return nil, false
	}
	form := c.Request.PostForm
	for k, v := range form {
		if len(v) > 1 && k != "resource" {
			oauthJSONError(c, http.StatusBadRequest, "invalid_request", "parameter "+secutils.SanitizeForLog(k)+" repeated")
			return nil, false
		}
	}
	return form, true
}

func formValue(form map[string][]string, key string) string {
	if v := form[key]; len(v) > 0 {
		return strings.TrimSpace(v[0])
	}
	return ""
}

// Token is the token endpoint: authorization_code (with PKCE) and
// refresh_token, public clients only.
func (h *MCPConnectHandler) Token(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	if c.GetHeader("Authorization") != "" {
		c.Header("WWW-Authenticate", `Basic realm="weknora-oauth"`)
		oauthJSONError(c, http.StatusUnauthorized, "invalid_client", "only public clients (no client authentication) are supported")
		return
	}
	origin, ok := h.origin(c)
	if !ok {
		return
	}
	form, ok := parseOAuthForm(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var (
		resp *types.MCPConnectTokenResponse
		err  error
	)
	switch formValue(form, "grant_type") {
	case "authorization_code":
		resp, err = h.svc.ExchangeCode(ctx, origin, formValue(form, "code"), formValue(form, "client_id"),
			formValue(form, "redirect_uri"), formValue(form, "code_verifier"), form["resource"])
	case "refresh_token":
		resp, err = h.svc.Refresh(ctx, origin, formValue(form, "refresh_token"), formValue(form, "client_id"), form["resource"])
	case "":
		oauthJSONError(c, http.StatusBadRequest, "invalid_request", "grant_type is required")
		return
	default:
		oauthJSONError(c, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
		return
	}
	if err != nil {
		writeOAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// Revoke is token revocation (RFC 7009) for access and refresh tokens.
func (h *MCPConnectHandler) Revoke(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	form, ok := parseOAuthForm(c)
	if !ok {
		return
	}
	token := formValue(form, "token")
	if token == "" {
		oauthJSONError(c, http.StatusBadRequest, "invalid_request", "token is required")
		return
	}
	if err := h.svc.RevokeToken(c.Request.Context(), token, formValue(form, "client_id")); err != nil {
		writeOAuthError(c, err)
		return
	}
	c.Status(http.StatusOK)
}

// ---- consent page (signed in) ----

// mcpConnectBinding is the organization a grant approved now is bound to,
// by the rule personal tokens use: a Guest binds none (0); anyone else
// the current organization they are a member of. Writes the error.
func mcpConnectBinding(c *gin.Context) (tenantID uint64, org gin.H, ok bool) {
	ctx := c.Request.Context()
	caller := types.CallerFromContext(ctx)
	switch {
	case access.IsPublicPortalGuest(ctx, caller):
		return 0, nil, true
	case caller.TenantID != 0 && caller.HasTenantRole():
		name := ""
		if t, ok := types.TenantInfoFromContext(ctx); ok && t != nil {
			name = t.Name
		}
		return caller.TenantID, gin.H{"id": caller.TenantID, "name": name}, true
	default:
		c.Error(apperrors.NewForbiddenError("switch to an organization you are a member of to connect an app"))
		return 0, nil, false
	}
}

func bindAuthorizeRequest(c *gin.Context) (types.MCPConnectAuthorizeRequest, bool) {
	var req types.MCPConnectAuthorizeRequest
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, mcpConnectMaxBody+1))
	if err != nil || len(body) > mcpConnectMaxBody || json.Unmarshal(body, &req) != nil {
		c.Error(apperrors.NewBadRequestError("invalid authorization request"))
		return req, false
	}
	return req, true
}

// authorizeOutcome answers an OAuth error of the consent page: fatal ones
// carry no redirect (the page shows them); others carry the client
// redirect with error= and state.
func (h *MCPConnectHandler) authorizeOutcome(c *gin.Context, origin string, req types.MCPConnectAuthorizeRequest, err error) {
	var oe *types.OAuthError
	if !errors.As(err, &oe) {
		writeMCPConnectError(c, err)
		return
	}
	data := gin.H{"valid": false, "error": oe.Code, "error_description": oe.Description}
	if to := h.svc.ErrorRedirect(origin, req, err); to != "" {
		data["redirect_to"] = to
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

// ValidateAuthorize godoc
// @Summary      Check an MCP app's sign-in request before showing the consent page
// @Tags         MCP cá nhân
// @Accept       json
// @Produce      json
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /oauth/authorize/validate [post]
func (h *MCPConnectHandler) ValidateAuthorize(c *gin.Context) {
	if _, ok := mcpTokenOwner(c); !ok {
		return
	}
	origin, ok := h.origin(c)
	if !ok {
		return
	}
	req, ok := bindAuthorizeRequest(c)
	if !ok {
		return
	}
	a, err := h.svc.ValidateAuthorize(c.Request.Context(), origin, req)
	if err != nil {
		h.authorizeOutcome(c, origin, req, err)
		return
	}
	_, org, ok := mcpConnectBinding(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"valid":         true,
		"authorization": a,
		"organization":  org,
	}})
}

// ApproveAuthorize godoc
// @Summary      Allow an MCP app to act as me on /mcp (read-only); returns the redirect with the code
// @Tags         MCP cá nhân
// @Accept       json
// @Produce      json
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /oauth/authorize/approve [post]
func (h *MCPConnectHandler) ApproveAuthorize(c *gin.Context) {
	uid, ok := mcpTokenOwner(c)
	if !ok {
		return
	}
	origin, ok := h.origin(c)
	if !ok {
		return
	}
	req, ok := bindAuthorizeRequest(c)
	if !ok {
		return
	}
	tenantID, _, ok := mcpConnectBinding(c)
	if !ok {
		return
	}
	to, err := h.svc.Approve(c.Request.Context(), origin, req, uid, tenantID)
	if err != nil {
		h.authorizeOutcome(c, origin, req, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"valid": true, "redirect_to": to}})
}

// DenyAuthorize godoc
// @Summary      Refuse an MCP app's sign-in request; returns the redirect with error=access_denied
// @Tags         MCP cá nhân
// @Accept       json
// @Produce      json
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /oauth/authorize/deny [post]
func (h *MCPConnectHandler) DenyAuthorize(c *gin.Context) {
	if _, ok := mcpTokenOwner(c); !ok {
		return
	}
	origin, ok := h.origin(c)
	if !ok {
		return
	}
	req, ok := bindAuthorizeRequest(c)
	if !ok {
		return
	}
	to, err := h.svc.Deny(c.Request.Context(), origin, req)
	if err != nil {
		h.authorizeOutcome(c, origin, req, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"valid": true, "redirect_to": to}})
}

// ---- connected apps ----

// ListMyMCPConnections godoc
// @Summary      My connected MCP apps (signed in with OAuth)
// @Tags         MCP cá nhân
// @Produce      json
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/mcp-connections [get]
func (h *MCPConnectHandler) ListMyMCPConnections(c *gin.Context) {
	uid, ok := mcpTokenOwner(c)
	if !ok {
		return
	}
	rows, err := h.svc.ListGrants(c.Request.Context(), uid)
	if err != nil {
		writeMCPConnectError(c, err)
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, g := range rows {
		out = append(out, gin.H{
			"id":           g.ID,
			"client_name":  g.ClientName,
			"client_id":    g.ClientID,
			"tenant_id":    g.TenantID,
			"created_at":   g.CreatedAt,
			"last_used_at": g.LastUsedAt,
			"expires_at":   g.ExpiresAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// RevokeMyMCPConnection godoc
// @Summary      Disconnect one of my MCP apps (ends all its tokens)
// @Tags         MCP cá nhân
// @Param        id path string true "connection id"
// @Success      200 {object} map[string]interface{}
// @Failure      404 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/mcp-connections/{id} [delete]
func (h *MCPConnectHandler) RevokeMyMCPConnection(c *gin.Context) {
	uid, ok := mcpTokenOwner(c)
	if !ok {
		return
	}
	if err := h.svc.RevokeGrant(c.Request.Context(), uid, c.Param("id")); err != nil {
		writeMCPConnectError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func writeMCPConnectError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrMCPConnectGrantNotFound) {
		c.Error(apperrors.NewNotFoundError("connected app not found"))
		return
	}
	if _, ok := apperrors.IsAppError(err); ok {
		c.Error(err)
		return
	}
	logger.Errorf(c.Request.Context(), "[mcp-connect] %s failed: %v", c.FullPath(), err)
	c.Error(apperrors.NewInternalServerError("connected app operation failed"))
}
