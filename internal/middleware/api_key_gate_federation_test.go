package middleware

import (
	"net/http"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func newFederationTestAuthorizer() *APIKeyRouteAuthorizer {
	a := newTestAuthorizer()
	a.Register(http.MethodPost, "/api/v1/federation/search",
		APIKeyRoutePolicy{RequireFullAccess: true}.WithCapability(types.APIKeyCapabilityFederation))
	return a
}

func TestGateFederationKeyReachesFederationRoutesOnly(t *testing.T) {
	a := newFederationTestAuthorizer()
	peer := &types.TenantAPIKeyScope{KeyID: 7, Capabilities: types.StringArray{string(types.APIKeyCapabilityFederation)}}
	if !runGate(t, a, peer, http.MethodPost, "/api/v1/federation/search") {
		t.Fatal("a federation key must reach /federation/search")
	}
	// /auth/me is open to any key, but federation is exclusive.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/auth/me"},
		{http.MethodGet, "/api/v1/models"},
		{http.MethodPost, "/api/v1/knowledge-bases/:id/knowledge/file"},
	} {
		if runGate(t, a, peer, tc.method, tc.path) {
			t.Fatalf("a federation-only key must not reach %s %s", tc.method, tc.path)
		}
	}
}

func TestGateFederationRouteRefusesOtherScopedKeys(t *testing.T) {
	a := newFederationTestAuthorizer()
	retrieve := &types.TenantAPIKeyScope{Capabilities: types.StringArray{string(types.APIKeyCapabilityRetrieve)}}
	if runGate(t, a, retrieve, http.MethodPost, "/api/v1/federation/search") {
		t.Fatal("a retrieve key must not reach /federation/search")
	}
	full := &types.TenantAPIKeyScope{FullAccess: true}
	if !runGate(t, a, full, http.MethodPost, "/api/v1/federation/search") {
		t.Fatal("a full-access key passes the gate (the handler guard checks the organization)")
	}
}

func TestFederationCapabilityIsKnownAndExclusive(t *testing.T) {
	if types.NormalizeAPIKeyCapability("Federation ") != types.APIKeyCapabilityFederation {
		t.Fatal("federation must normalize")
	}
	if !types.FederationCapabilityMixed(types.StringArray{"federation", "retrieve"}) {
		t.Fatal("federation + retrieve is mixed")
	}
	if types.FederationCapabilityMixed(types.StringArray{"federation"}) ||
		types.FederationCapabilityMixed(types.StringArray{"retrieve", "chat"}) {
		t.Fatal("federation alone or no federation is not mixed")
	}
}
