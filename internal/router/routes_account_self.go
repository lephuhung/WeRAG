package router

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/middleware"
)

// RegisterAccountSelfRoutes mounts the self-service rights over one's own
// account (Decree 13/2023/NĐ-CP) and the SuperAdmin deletion of an account.
//
//   - GET  /auth/me/export, POST /auth/me/delete, POST /auth/me/email: the
//     signed-in person (identity from the token; tenant-optional, so a
//     Guest reaches them). Not declared to the API-key gate, which
//     therefore refuses every API key.
//   - POST /auth/email/change/confirm: public (the link mailed to the new
//     address), behind the shared IP limit of the mailed-link endpoints.
//   - DELETE /system/admin/users/:user_id: SuperAdmin only. Kept out of
//     RegisterSystemAdminRoutes so that function's signature stays stable;
//     the /system/admin group guard is the same.
func RegisterAccountSelfRoutes(r *gin.RouterGroup, h *handler.AccountSelfHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	r.GET("/auth/me/export", h.ExportMyData)
	r.POST("/auth/me/delete", h.DeleteMyAccount)
	r.POST("/auth/me/email", h.RequestEmailChange)
	r.POST("/auth/email/change/confirm", middleware.PublicAuthRateLimit(), h.ConfirmEmailChange)
	r.Group("/system/admin", g.SystemAdmin()).DELETE("/users/:user_id", h.AdminDeleteUser)
}
