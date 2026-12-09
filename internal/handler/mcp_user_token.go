package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/application/service"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"github.com/gin-gonic/gin"
)

// MCPUserTokenPath is where personal tokens connect (beside /mcp/:endpoint_id).
const MCPUserTokenPath = "/mcp"

// MCPUserTokenHandler serves a person's own MCP tokens (/me/mcp-tokens) and
// the organization switch for members' MCP access (/tenant/mcp-access).
type MCPUserTokenHandler struct {
	svc interfaces.MCPUserTokenService
}

// NewMCPUserTokenHandler creates the handler.
func NewMCPUserTokenHandler(svc interfaces.MCPUserTokenService) *MCPUserTokenHandler {
	return &MCPUserTokenHandler{svc: svc}
}

// mcpTokenOwner admits only a human web session: never an API key, an embed
// or IM session, an MCP token or a synthetic user, so no machine credential
// can mint a personal one. Returns the user id or writes the error.
func mcpTokenOwner(c *gin.Context) (string, bool) {
	ctx := c.Request.Context()
	caller := types.CallerFromContext(ctx)
	_, isKey := types.TenantAPIKeyScopeFromContext(ctx)
	_, viaMCP := types.MCPUserTokenFromContext(ctx)
	principal, hasPrincipal := types.PrincipalFromContext(ctx)
	if isKey || viaMCP || !hasPrincipal || principal.Type != types.PrincipalWebUser ||
		!access.IsAuthenticatedHuman(ctx, caller) {
		c.Error(apperrors.NewForbiddenError("sign in on the web with a personal account to manage MCP tokens"))
		return "", false
	}
	return caller.UserID, true
}

type createMCPUserTokenRequest struct {
	Name          string `json:"name"`
	ExpiresInDays int    `json:"expires_in_days"`
}

// ListMyMCPTokens godoc
// @Summary      My personal MCP tokens (never the token itself)
// @Tags         MCP cá nhân
// @Produce      json
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/mcp-tokens [get]
func (h *MCPUserTokenHandler) ListMyMCPTokens(c *gin.Context) {
	uid, ok := mcpTokenOwner(c)
	if !ok {
		return
	}
	rows, err := h.svc.List(c.Request.Context(), uid)
	if err != nil {
		c.Error(apperrors.NewInternalServerError("could not list MCP tokens"))
		return
	}
	now := time.Now()
	out := make([]gin.H, 0, len(rows))
	for _, t := range rows {
		out = append(out, mcpUserTokenResponse(t, "", now))
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// CreateMyMCPToken godoc
// @Summary      Create a personal MCP token (shown once)
// @Description  The token acts as you on /mcp with read-only retrieval tools, bound to the current organization (none for a Guest). At most 5 active tokens.
// @Tags         MCP cá nhân
// @Accept       json
// @Produce      json
// @Param        request body object true "name, expires_in_days (optional, 0 = no expiry)"
// @Success      201 {object} map[string]interface{}
// @Failure      409 {object} map[string]interface{} "Token limit reached"
// @Security     Bearer
// @Router       /me/mcp-tokens [post]
func (h *MCPUserTokenHandler) CreateMyMCPToken(c *gin.Context) {
	uid, ok := mcpTokenOwner(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	caller := types.CallerFromContext(ctx)
	// A Guest (public portal, no role) gets tenant 0; anyone else must act
	// inside an organization they are a member of. A SuperAdmin browsing an
	// organization without membership is refused: the token would never
	// resolve (it carries no platform authority).
	var tenantID uint64
	switch {
	case access.IsPublicPortalGuest(ctx, caller):
		tenantID = 0
	case caller.TenantID != 0 && caller.HasTenantRole():
		tenantID = caller.TenantID
	default:
		c.Error(apperrors.NewForbiddenError(
			"create the token inside an organization you are a member of"))
		return
	}
	var req createMCPUserTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid request body"))
		return
	}
	tok, plain, err := h.svc.Create(ctx, uid, tenantID, req.Name, req.ExpiresInDays)
	if err != nil {
		writeMCPUserTokenError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": mcpUserTokenResponse(tok, plain, time.Now())})
}

// RevokeMyMCPToken godoc
// @Summary      Revoke one of my personal MCP tokens
// @Tags         MCP cá nhân
// @Param        id path string true "token id"
// @Success      200 {object} map[string]interface{}
// @Failure      404 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/mcp-tokens/{id} [delete]
func (h *MCPUserTokenHandler) RevokeMyMCPToken(c *gin.Context) {
	uid, ok := mcpTokenOwner(c)
	if !ok {
		return
	}
	id := secutils.SanitizeForLog(c.Param("id"))
	if err := h.svc.Revoke(c.Request.Context(), uid, id); err != nil {
		writeMCPUserTokenError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

type mcpAccessRequest struct {
	MemberKBAccess *bool `json:"member_kb_access"`
}

// GetOrgMCPAccess godoc
// @Summary      Whether members may read this organization's knowledge bases through personal MCP tokens
// @Tags         MCP cá nhân
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /tenant/mcp-access [get]
func (h *MCPUserTokenHandler) GetOrgMCPAccess(c *gin.Context) {
	tenantID, ok := mcpAccessTenant(c)
	if !ok {
		return
	}
	on, err := h.svc.GetOrgMemberKBAccess(c.Request.Context(), tenantID)
	if err != nil {
		writeMCPUserTokenError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"member_kb_access": on}})
}

// UpdateOrgMCPAccess godoc
// @Summary      Switch members' MCP access to this organization's knowledge bases
// @Tags         MCP cá nhân
// @Accept       json
// @Param        request body object true "member_kb_access (bool)"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /tenant/mcp-access [put]
func (h *MCPUserTokenHandler) UpdateOrgMCPAccess(c *gin.Context) {
	tenantID, ok := mcpAccessTenant(c)
	if !ok {
		return
	}
	var req mcpAccessRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.MemberKBAccess == nil {
		c.Error(apperrors.NewBadRequestError("member_kb_access (true or false) is required"))
		return
	}
	if err := h.svc.SetOrgMemberKBAccess(c.Request.Context(), tenantID, *req.MemberKBAccess); err != nil {
		writeMCPUserTokenError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"member_kb_access": *req.MemberKBAccess}})
}

// mcpAccessTenant is the organization of the session; hidden tenants
// (profiles, the public portal) have no such setting.
func mcpAccessTenant(c *gin.Context) (uint64, bool) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	if tenant, ok := types.TenantInfoFromContext(ctx); tenantID == 0 || (ok && tenant.IsHiddenTenant()) {
		c.Error(apperrors.NewBadRequestError("organization required"))
		return 0, false
	}
	return tenantID, true
}

func mcpUserTokenResponse(t *types.MCPUserToken, plain string, now time.Time) gin.H {
	row := gin.H{
		"id":           t.ID,
		"name":         t.Name,
		"tenant_id":    t.TenantID,
		"token_hint":   t.TokenHint,
		"last_used_at": t.LastUsedAt,
		"expires_at":   t.ExpiresAt,
		"expired":      t.Expired(now),
		"created_at":   t.CreatedAt,
		"path":         MCPUserTokenPath,
	}
	if plain != "" {
		row["token"] = plain
	}
	return row
}

func writeMCPUserTokenError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrMCPUserTokenNotFound) {
		c.Error(apperrors.NewNotFoundError("mcp token not found"))
		return
	}
	if _, ok := apperrors.IsAppError(err); ok {
		c.Error(err)
		return
	}
	c.Error(apperrors.NewInternalServerError("mcp token operation failed"))
}
