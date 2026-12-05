package router

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
)

// RegisterPublicReferralRoutes runs before global Auth (next to the public
// billing catalogue): whether a referral code can be used, no names.
func RegisterPublicReferralRoutes(r *gin.Engine, h *handler.ReferralHandler) {
	if h != nil {
		r.GET("/api/v1/public/referral/check", h.PublicCheck)
	}
}

// RegisterReferralRoutes mounts the referral pages for signed-in people
// (the /billing guard: members and Guests, API keys default-denied) and the
// SuperAdmin side under /system/admin/usage.
func RegisterReferralRoutes(r *gin.RouterGroup, h *handler.ReferralHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	me := r.Group("/me/referral", g.GuestChat())
	me.GET("", h.Me)
	me.GET("/ledger", h.MyLedger)
	me.GET("/referees", h.MyReferees)
	me.POST("/bind", h.Bind)

	admin := r.Group("/system/admin/usage", g.SystemAdmin())
	admin.GET("/referrals", h.AdminList)
	admin.GET("/referrals/:user_id/ledger", h.AdminLedger)
	admin.POST("/referrals/:user_id/adjust", h.AdminAdjust)
}
