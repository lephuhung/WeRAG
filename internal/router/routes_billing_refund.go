package router

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/types"
)

// RegisterRefundRoutes mounts the refunds of paid orders: the buyer side
// under /billing (signed-in people, API keys default-denied like the rest
// of billing) and the SuperAdmin queue under /system/admin/usage. Who may
// see or move a refund is checked by the refund service as well.
func RegisterRefundRoutes(r *gin.RouterGroup, h *handler.UsageRefundHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	// refund requests and answers carry bank accounts and free text: the
	// access log keeps neither body
	private := func(c *gin.Context) {
		c.Set(types.LogOmitRequestBodyContextKey.String(), true)
		c.Set(types.LogOmitResponseBodyContextKey.String(), true)
		c.Next()
	}
	billing := r.Group("/billing", g.GuestChat(), private)
	billing.GET("/refunds", h.ListMine)
	billing.GET("/refunds/:id", h.Get)
	billing.POST("/refunds/:id/messages", h.PostMessage)
	billing.POST("/refunds/:id/cancel", h.Cancel)
	billing.GET("/orders/:code/refund-quote", h.QuoteOrder)
	billing.POST("/orders/:code/refund", h.RequestOrder)

	admin := r.Group("/system/admin/usage", g.SystemAdmin(), private)
	admin.GET("/refunds", h.AdminList)
	admin.GET("/refunds/summary", h.AdminSummary)
	admin.GET("/refunds/:id", h.Get)
	admin.POST("/refunds/:id/approve", h.AdminApprove)
	admin.POST("/refunds/:id/reject", h.AdminReject)
	admin.POST("/refunds/:id/paid", h.AdminMarkPaid)
	admin.POST("/refunds/:id/cancel", h.Cancel)
	admin.POST("/refunds/:id/messages", h.PostMessage)
	admin.GET("/orders/:id/refund-quote", h.AdminQuoteOrder)
	admin.POST("/orders/:id/refund", h.AdminRequestOrder)
}
