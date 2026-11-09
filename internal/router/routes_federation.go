package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
)

// apiKeyFederation admits full-access keys and keys carrying the federation
// capability; FederationHandler.Guard then requires the platform
// organization. The gate keeps federation-only keys off every other route.
func apiKeyFederation() middleware.APIKeyRoutePolicy {
	return apiKeyFullAccess().WithCapability(types.APIKeyCapabilityFederation)
}

// RegisterFederationRoutes wires the read-only API this server offers to
// provincial servers (docs/plans/2026-11-09-multi-server-federation-plan.md
// §3). Machine peers only: an API key of the platform organization with the
// federation capability (or full access); JWT sessions are refused by the
// guard. Nothing here writes to the catalogue or a knowledge base; the only
// write is a missing-document request into the SuperAdmin's queue.
func RegisterFederationRoutes(r *gin.RouterGroup, h *handler.FederationHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	policy := apiKeyFederation()
	guard := h.Guard()
	g.apiKeyRoute(r, http.MethodPost, "/federation/search", policy, guard, h.Search)
	g.apiKeyRoute(r, http.MethodGet, "/federation/documents/:id", policy, guard, h.ReadDocument)
	g.apiKeyRoute(r, http.MethodGet, "/federation/catalogue/documents", policy, guard, h.CatalogueDocuments)
	g.apiKeyRoute(r, http.MethodGet, "/federation/catalogue/relations", policy, guard, h.CatalogueRelations)
	g.apiKeyRoute(r, http.MethodGet, "/federation/catalogue/holdings", policy, guard, h.CatalogueHoldings)
	g.apiKeyRoute(r, http.MethodGet, "/federation/health", policy, guard, h.Health)
	g.apiKeyRoute(r, http.MethodPost, "/federation/requests", policy, guard, h.FileRequest)
}

// RegisterFederationAdminRoutes wires the SuperAdmin side of this server's
// link to its upstream server: status, connection test, catalogue sync.
// Human SuperAdmin only, never an API key (PlatformSuperAdmin).
func RegisterFederationAdminRoutes(r *gin.RouterGroup, h *handler.FederationAdminHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	fed := r.Group("/system/admin/federation", g.PlatformSuperAdmin())
	fed.GET("/status", h.Status)
	fed.POST("/test", h.Test)
	fed.POST("/sync", h.Sync)
}
