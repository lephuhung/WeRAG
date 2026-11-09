package router

import (
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/federation"
)

func TestRegisterUpstreamRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterUpstreamRoutes(engine.Group("/api/v1"), nil)
	if len(engine.Routes()) != 0 {
		t.Fatalf("routes without an upstream client: %v", engine.Routes())
	}
	engine = gin.New()
	RegisterUpstreamRoutes(engine.Group("/api/v1"), federation.NewUpstream(nil))
	got := map[string]bool{}
	for _, r := range engine.Routes() {
		got[r.Method+" "+r.Path] = true
	}
	for _, want := range []string{"GET /api/v1/upstream/documents/:id", "GET /api/v1/upstream/status"} {
		if !got[want] {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	// JWT only: RegisterUpstreamRoutes takes no rbacGuards, so it cannot
	// declare an API-key policy and the API-key gate denies keys by default.
}
