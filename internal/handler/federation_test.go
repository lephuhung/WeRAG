package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
)

// fakeFederationService records calls; only what the handler tests need.
type fakeFederationService struct {
	rateLimit int
	searches  int
	peer      types.FederationPeer
}

func (f *fakeFederationService) Search(context.Context, *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	f.searches++
	return &types.FederationSearchResponse{ContractVersion: types.FederationContractVersion, Count: 0}, nil
}
func (f *fakeFederationService) ReadDocument(context.Context, string, types.FederationReadParams) (*types.FederationDocumentResponse, error) {
	return &types.FederationDocumentResponse{}, nil
}
func (f *fakeFederationService) CatalogueDocuments(context.Context, string, int) (*types.FederationDocumentsPage, error) {
	return &types.FederationDocumentsPage{}, nil
}
func (f *fakeFederationService) CatalogueRelations(context.Context, string, int) (*types.FederationRelationsPage, error) {
	return &types.FederationRelationsPage{}, nil
}
func (f *fakeFederationService) CatalogueHoldings(context.Context, string, int) (*types.FederationHoldingsPage, error) {
	return &types.FederationHoldingsPage{}, nil
}
func (f *fakeFederationService) Health(context.Context) (*types.FederationHealth, error) {
	return &types.FederationHealth{ContractVersion: types.FederationContractVersion}, nil
}
func (f *fakeFederationService) FileRequest(_ context.Context, peer types.FederationPeer, _ *types.FederationDocumentRequest) (*types.FederationDocumentRequestResult, error) {
	f.peer = peer
	return &types.FederationDocumentRequestResult{Status: types.FederationRequestRecorded}, nil
}
func (f *fakeFederationService) RateLimitPerMinute(context.Context) int { return f.rateLimit }

// federationEngine mounts the guarded routes behind a fake auth step that
// puts the given key scope (nil = a JWT session) and caller tenant on the
// request context.
func federationEngine(svc *fakeFederationService, scope *types.TenantAPIKeyScope, tenantID uint64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewFederationHandler(svc, nil)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		ctx := types.WithCaller(c.Request.Context(), types.Caller{TenantID: tenantID, UserID: "system-1"})
		if scope != nil {
			ctx = types.WithTenantAPIKeyScope(ctx, *scope)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	g := engine.Group("/api/v1/federation", h.Guard())
	g.POST("/search", h.Search)
	g.GET("/health", h.Health)
	g.POST("/requests", h.FileRequest)
	return engine
}

func federationPost(engine *gin.Engine, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(w, req)
	return w
}

func federationKey(caps ...types.APIKeyCapability) *types.TenantAPIKeyScope {
	s := &types.TenantAPIKeyScope{KeyID: 42, Name: "Hà Tĩnh"}
	for _, c := range caps {
		s.Capabilities = append(s.Capabilities, string(c))
	}
	return s
}

func TestFederationGuardAdmitsPlatformFederationKey(t *testing.T) {
	svc := &fakeFederationService{rateLimit: 100}
	w := federationPost(federationEngine(svc, federationKey(types.APIKeyCapabilityFederation), types.PlatformTenantID),
		"/api/v1/federation/search", `{"query":"thuế khoán"}`)
	if w.Code != http.StatusOK || svc.searches != 1 {
		t.Fatalf("status=%d searches=%d body=%s", w.Code, svc.searches, w.Body)
	}
	var out struct {
		Data types.FederationSearchResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.ContractVersion != types.FederationContractVersion {
		t.Fatalf("contract_version missing: %s", w.Body)
	}
}

func TestFederationGuardAdmitsFullAccessPlatformKey(t *testing.T) {
	svc := &fakeFederationService{}
	full := &types.TenantAPIKeyScope{KeyID: 1, FullAccess: true}
	w := federationPost(federationEngine(svc, full, types.PlatformTenantID), "/api/v1/federation/search", `{"query":"x"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("full-access platform key: status=%d", w.Code)
	}
}

func TestFederationGuardRefusals(t *testing.T) {
	cases := []struct {
		name   string
		scope  *types.TenantAPIKeyScope
		tenant uint64
	}{
		{"other organization's federation key", federationKey(types.APIKeyCapabilityFederation), 10003},
		{"other organization's full-access key", &types.TenantAPIKeyScope{KeyID: 2, FullAccess: true}, 10003},
		{"platform key without the capability", federationKey(types.APIKeyCapabilityRetrieve), types.PlatformTenantID},
		{"JWT session (SuperAdmin user)", nil, types.PlatformTenantID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeFederationService{}
			w := federationPost(federationEngine(svc, tc.scope, tc.tenant), "/api/v1/federation/search", `{"query":"x"}`)
			if w.Code != http.StatusForbidden || svc.searches != 0 {
				t.Fatalf("status=%d searches=%d, want 403 and no search", w.Code, svc.searches)
			}
		})
	}
}

func TestFederationGuardRateLimitsPerKey(t *testing.T) {
	svc := &fakeFederationService{rateLimit: 2}
	engine := federationEngine(svc, federationKey(types.APIKeyCapabilityFederation), types.PlatformTenantID)
	for i := 0; i < 2; i++ {
		if w := federationPost(engine, "/api/v1/federation/search", `{"query":"x"}`); w.Code != http.StatusOK {
			t.Fatalf("call %d: status %d", i, w.Code)
		}
	}
	if w := federationPost(engine, "/api/v1/federation/search", `{"query":"x"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third call: status %d, want 429", w.Code)
	}
}

func TestFederationFileRequestPassesThePeer(t *testing.T) {
	svc := &fakeFederationService{}
	engine := federationEngine(svc, federationKey(types.APIKeyCapabilityFederation), types.PlatformTenantID)
	w := federationPost(engine, "/api/v1/federation/requests", `{"document_number":"53/2022/NĐ-CP"}`)
	if w.Code != http.StatusOK || svc.peer.KeyID != 42 || svc.peer.Name != "Hà Tĩnh" {
		t.Fatalf("status=%d peer=%+v", w.Code, svc.peer)
	}
}

func TestValidateTenantAPIKeyRequestFederation(t *testing.T) {
	ctx := context.Background()
	ok := tenantAPIKeyCreateRequest{Name: "tỉnh", Capabilities: []string{"federation"}}
	if err := validateTenantAPIKeyRequest(ctx, nil, types.PlatformTenantID, ok); err != nil {
		t.Fatalf("platform organization federation key: %v", err)
	}
	if err := validateTenantAPIKeyRequest(ctx, nil, 10003, ok); err == nil {
		t.Fatal("another organization must not mint a federation key")
	}
	mixed := tenantAPIKeyCreateRequest{Name: "tỉnh", Capabilities: []string{"federation", "retrieve"}}
	if err := validateTenantAPIKeyRequest(ctx, nil, types.PlatformTenantID, mixed); err == nil {
		t.Fatal("federation combined with another capability must be refused")
	}
}

// The Guard's line names a failed call by status, code and message; the
// app error's details (often the request's own text) stay out.
func TestFederationErrorOutcome(t *testing.T) {
	err := apperrors.NewNotFoundError("không tìm thấy văn bản").WithDetails("query=bí-mật")
	got := federationErrorOutcome(err)
	if !strings.Contains(got, "status=404") || !strings.Contains(got, "không tìm thấy văn bản") ||
		strings.Contains(got, "bí-mật") || strings.Contains(got, "error: error") {
		t.Fatalf("outcome = %q", got)
	}
	if got := federationErrorOutcome(nil); got != "failed" {
		t.Fatalf("nil outcome = %q", got)
	}
}
