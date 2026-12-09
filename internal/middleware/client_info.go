package middleware

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

// ClientInfo puts the request's device (User-Agent, client IP as gin's
// trusted-proxy rules resolve it) on the request context, so the code that
// mints sign-in tokens or audits an account event can record it
// (types.ClientInfoFromContext).
func ClientInfo() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := types.WithClientInfo(c.Request.Context(), types.ClientInfo{
			UserAgent: c.Request.UserAgent(),
			IP:        c.ClientIP(),
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
