package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/ratelimit"
)

func TestAuthRouteRateLimitPerIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limit := AuthRouteLimit{Name: "login", Max: 3, Window: time.Minute}
	r := gin.New()
	r.Use(ErrorHandler())
	r.POST("/login", authRouteRateLimit(ratelimit.New(nil, "t:", limit.Window, ""), limit), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	do := func(ip string) int {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = ip + ":1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	for i := 0; i < 3; i++ {
		if code := do("10.0.0.1"); code != http.StatusOK {
			t.Fatalf("request %d: got %d", i, code)
		}
	}
	if code := do("10.0.0.1"); code != http.StatusTooManyRequests {
		t.Fatalf("4th request: got %d, want 429", code)
	}
	if code := do("10.0.0.2"); code != http.StatusOK {
		t.Fatalf("other IP: got %d", code)
	}
}
