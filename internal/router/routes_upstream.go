package router

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// RegisterUpstreamRoutes wires the province side's reads of the upstream
// (central) legal store for the web UI: the browser opens an upstream
// document through this server, never the upstream itself (plan §4.3).
// JWT sessions only: no API-key policy is declared, so API keys are denied
// (default-deny), as for every route not opened to keys. The handler checks
// the caller may read platform public knowledge bases.
func RegisterUpstreamRoutes(r *gin.RouterGroup, upstream interfaces.FederationUpstream) {
	if upstream == nil {
		return
	}
	h := handler.NewUpstreamDocumentHandler(upstream)
	r.GET("/upstream/documents/:id", h.GetUpstreamDocument)
	r.GET("/upstream/status", h.GetUpstreamStatus)
}
