package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/Tencent/WeKnora/internal/ratelimit"
	"github.com/Tencent/WeKnora/internal/types"
)

// auth_route_ratelimit.go — per-IP budgets of the public sign-in surface
// (POST /auth/login, /auth/register, /auth/refresh, /auth/device/poll).
// Each route has its own bucket so a busy refresh loop of many tabs never
// eats the login budget. The budgets are sized for an office NAT (many
// people behind one address); guessing one account's password is stopped
// by the per-account throttle of the login service, not here — this only
// bounds how fast one address can spray many accounts.
//
// Redis-backed (shared by every backend instance) with the in-memory
// fallback of internal/ratelimit when Redis is absent.

// AuthRouteLimit is one route's budget per client IP and window.
type AuthRouteLimit struct {
	Name   string
	Max    int
	Window time.Duration
}

// The budgets of the sign-in routes.
var (
	// One address can be a whole office (hairpin NAT, the docker gateway
	// for LAN users on the direct port): 60 sign-ins a minute covers it
	// starting the day; a password spray from it is capped at one guess a
	// second, and the per-account throttle stops guessing one account.
	AuthLoginRateLimit = AuthRouteLimit{Name: "login", Max: 60, Window: time.Minute}
	// Sign-up: a few colleagues registering together, not a bot farm.
	AuthRegisterRateLimit = AuthRouteLimit{Name: "register", Max: 10, Window: time.Minute}
	// Every open tab and add-in pane refreshes on its own.
	AuthRefreshRateLimit = AuthRouteLimit{Name: "refresh", Max: 120, Window: time.Minute}
	// An add-in polls every 3 s (20 a minute) while one person approves.
	AuthDevicePollRateLimit = AuthRouteLimit{Name: "device_poll", Max: 120, Window: time.Minute}
	// MCP sign-in (OAuth): a client registers once per connection, but
	// hosted clients (Claude.ai, ChatGPT) register every user's connection
	// from a few shared server addresses, so registration gets 120/hour
	// (unused registrations are pruned after 7 days anyway); the
	// token endpoint sees one exchange per sign-in plus one refresh an
	// hour per connected app; the consent page a few calls per sign-in.
	OAuthRegisterRateLimit  = AuthRouteLimit{Name: "oauth_register", Max: 120, Window: time.Hour}
	OAuthTokenRateLimit     = AuthRouteLimit{Name: "oauth_token", Max: 60, Window: time.Minute}
	OAuthRevokeRateLimit    = AuthRouteLimit{Name: "oauth_revoke", Max: 60, Window: time.Minute}
	OAuthAuthorizeRateLimit = AuthRouteLimit{Name: "oauth_authorize", Max: 60, Window: time.Minute}
)

const authRouteRateKeyPrefix = "auth:ratelimit:"

// AuthRouteRateLimit returns the IP limiter of one sign-in route.
func AuthRouteRateLimit(redisClient *redis.Client, limit AuthRouteLimit) gin.HandlerFunc {
	limiter := ratelimit.New(redisClient, authRouteRateKeyPrefix+limit.Name+":", limit.Window, "")
	go limiter.StartCleanup(make(chan struct{}))
	return authRouteRateLimit(limiter, limit)
}

func authRouteRateLimit(limiter *ratelimit.Limiter, limit AuthRouteLimit) gin.HandlerFunc {
	return func(c *gin.Context) {
		// IPv6 clients are counted per /64 (types.NetworkKey)
		ip := types.NetworkKey(c.ClientIP())
		if ip == "" {
			ip = "_unknown_"
		}
		if !limiter.Allow(c.Request.Context(), ip, limit.Max) {
			tooManyRequests(c, limit.Window, "too many requests; please retry shortly")
			return
		}
		c.Next()
	}
}
