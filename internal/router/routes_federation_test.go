package router

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/types"
)

func TestFederationRoutesDeclareFederationCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &rbacGuards{}
	v1 := gin.New().Group("/api/v1")
	RegisterFederationRoutes(v1, handler.NewFederationHandler(nil, nil), g)

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/federation/search"},
		{http.MethodGet, "/api/v1/federation/documents/:id"},
		{http.MethodGet, "/api/v1/federation/catalogue/documents"},
		{http.MethodGet, "/api/v1/federation/catalogue/relations"},
		{http.MethodGet, "/api/v1/federation/catalogue/holdings"},
		{http.MethodGet, "/api/v1/federation/health"},
		{http.MethodPost, "/api/v1/federation/requests"},
	} {
		policy := mustLookupAPIKeyPolicy(t, g, tc.method, tc.path)
		if !policy.RequireFullAccess || policy.PlatformOnly {
			t.Fatalf("%s %s: policy %+v, want full access or federation (organization checked by the guard)",
				tc.method, tc.path, policy)
		}
		if !policyHasCapability(policy, types.APIKeyCapabilityFederation) || len(policy.Capabilities) != 1 {
			t.Fatalf("%s %s: capabilities %v, want only federation", tc.method, tc.path, policy.Capabilities)
		}
	}
}
