package router

import (
	"net/http"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/mcpserver"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

// RegisterMCPEndpointRoutes registers the management API for workspace MCP
// endpoints. Endpoints are tenant-wide integration surfaces like embed
// channels: reads for every member, mutations for admins, and API keys need
// the manage_channels capability.
func RegisterMCPEndpointRoutes(r *gin.RouterGroup, h *handler.MCPEndpointHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	grp := g.apiKeyGroup(r.Group("/mcp-endpoints"), apiKeyManageChannels(apiKeyFullAccess()))
	grp.GET("", g.SystemAdmin(), h.ListMCPEndpoints)
	grp.GET("/tools", g.SystemAdmin(), h.ListToolCatalog)
	grp.POST("", g.SystemAdmin(), h.CreateMCPEndpoint)
	grp.GET("/:endpoint_id", g.SystemAdmin(), h.GetMCPEndpoint)
	grp.PUT("/:endpoint_id", g.SystemAdmin(), h.UpdateMCPEndpoint)
	grp.DELETE("/:endpoint_id", g.SystemAdmin(), h.DeleteMCPEndpoint)
	grp.POST("/:endpoint_id/rotate-token", g.SystemAdmin(), h.RotateMCPEndpointToken)
}

// RegisterMCPServerRoutes mounts the public MCP server surface at
// /mcp/:endpoint_id. It carries its own bearer-token auth and is registered
// before the global Auth middleware, like the embed public routes.
func RegisterMCPServerRoutes(
	r *gin.Engine,
	srv *mcpserver.Server,
	endpointService interfaces.MCPEndpointService,
	tenantService interfaces.TenantService,
) {
	if srv == nil || endpointService == nil {
		return
	}
	h := gin.WrapH(srv.Handler())
	auth := middleware.MCPEndpointAuth(endpointService, tenantService)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		r.Handle(method, handler.MCPEndpointPath+":endpoint_id", auth, h)
	}
}

// RegisterMCPUserTokenServerRoutes mounts the same MCP server at the fixed
// path /mcp for personal tokens (Bearer mcpu_...) and, when connect is set,
// OAuth access tokens (Bearer mcpa_...); its 401 then carries the OAuth
// discovery challenge. Like /mcp/:endpoint_id
// it precedes the global Auth middleware. Gin keeps the static /mcp and the
// parameterized /mcp/:endpoint_id apart (the parameter never matches an
// empty segment), so neither shadows the other.
func RegisterMCPUserTokenServerRoutes(
	r *gin.Engine,
	srv *mcpserver.Server,
	tokenService interfaces.MCPUserTokenService,
	connect interfaces.MCPConnectService,
	userService interfaces.UserService,
	tenantService interfaces.TenantService,
	memberService interfaces.TenantMemberService,
) {
	if srv == nil || tokenService == nil || userService == nil {
		return
	}
	h := gin.WrapH(srv.Handler())
	auth := middleware.MCPPersonalAuth(tokenService, connect, userService, tenantService, memberService)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		r.Handle(method, handler.MCPUserTokenPath, auth, h)
	}
}

// RegisterMCPUserTokenRoutes mounts a person's own MCP tokens and the
// organization switch for members' MCP access. Neither is declared for API
// keys (the APIKeyGate denies them); the handler also refuses every machine
// session. /me/mcp-tokens is in the guest chat list, so Guests manage their
// tokens from the public portal. /tenant/mcp-access sits beside
// /tenant/agency-profile: current-organization settings an Admin edits.
func RegisterMCPUserTokenRoutes(r *gin.RouterGroup, h *handler.MCPUserTokenHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	me := r.Group("/me/mcp-tokens", g.GuestChat())
	me.GET("", h.ListMyMCPTokens)
	me.POST("", h.CreateMyMCPToken)
	me.DELETE("/:id", h.RevokeMyMCPToken)

	org := r.Group("/tenant/mcp-access", g.TenantAdmin())
	org.GET("", h.GetOrgMCPAccess)
	org.PUT("", h.UpdateOrgMCPAccess)
}

// RegisterMCPConnectPublicRoutes mounts the unauthenticated part of OAuth
// sign-in for /mcp, before the global Auth middleware: the discovery
// documents (RFC 9728 at the path-inserted and root forms, RFC 8414) and
// the registration, token and revocation endpoints. Cross-origin calls
// without credentials are already allowed for every path by the global
// CORS middleware (AllowOrigins "*", header-only auth).
func RegisterMCPConnectPublicRoutes(r *gin.Engine, h *handler.MCPConnectHandler, redisClient *redis.Client) {
	if h == nil {
		return
	}
	r.GET("/.well-known/oauth-protected-resource", h.ProtectedResourceMetadata)
	r.GET("/.well-known/oauth-protected-resource"+handler.MCPUserTokenPath, h.ProtectedResourceMetadata)
	r.GET("/.well-known/oauth-authorization-server", h.AuthorizationServerMetadata)
	r.POST(handler.MCPConnectRegisterPath, middleware.AuthRouteRateLimit(redisClient, middleware.OAuthRegisterRateLimit), h.Register)
	r.POST(handler.MCPConnectTokenPath, middleware.AuthRouteRateLimit(redisClient, middleware.OAuthTokenRateLimit), h.Token)
	r.POST(handler.MCPConnectRevokePath, middleware.AuthRouteRateLimit(redisClient, middleware.OAuthRevokeRateLimit), h.Revoke)
}

// RegisterMCPConnectRoutes mounts the signed-in part: the consent page's
// validate / approve / deny calls and the person's connected apps. Like
// /me/mcp-tokens they are in the guest chat list and the handler admits
// human web sessions only (no API key, embed, IM or MCP token).
func RegisterMCPConnectRoutes(r *gin.RouterGroup, h *handler.MCPConnectHandler, g *rbacGuards, redisClient *redis.Client) {
	if h == nil {
		return
	}
	authz := r.Group("/oauth/authorize", g.GuestChat(),
		middleware.AuthRouteRateLimit(redisClient, middleware.OAuthAuthorizeRateLimit))
	authz.POST("/validate", h.ValidateAuthorize)
	authz.POST("/approve", h.ApproveAuthorize)
	authz.POST("/deny", h.DenyAuthorize)

	me := r.Group("/me/mcp-connections", g.GuestChat())
	me.GET("", h.ListMyMCPConnections)
	me.DELETE("/:id", h.RevokeMyMCPConnection)
}
