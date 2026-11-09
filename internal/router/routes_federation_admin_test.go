package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type adminFedUpstream struct {
	interfaces.FederationUpstream
	healthErr error
}

func (u *adminFedUpstream) Health(ctx context.Context) (*types.FederationHealth, error) {
	if u.healthErr != nil {
		return nil, u.healthErr
	}
	return &types.FederationHealth{ContractVersion: 1, ServerVersion: "v9", Documents: 47541}, nil
}

func (u *adminFedUpstream) Status(context.Context) types.FederationUpstreamStatus {
	return types.FederationUpstreamStatus{Configured: true, URL: "https://central.vpn", ContractVersion: 1}
}

type adminFedSync struct {
	interfaces.FederationSyncService
	startErr error
	forced   *bool
}

func (s *adminFedSync) State(context.Context) (*types.FederationSyncState, error) {
	return &types.FederationSyncState{LastRun: &types.FederationSyncRun{Outcome: types.FederationSyncSucceeded}}, nil
}

func (s *adminFedSync) Start(_ context.Context, force bool) (*types.FederationSyncState, error) {
	if s.startErr != nil {
		return nil, s.startErr
	}
	s.forced = &force
	return &types.FederationSyncState{Running: true}, nil
}

type adminFedCatalog struct {
	interfaces.LegalCatalogRepository
}

func (adminFedCatalog) CountByOrigin(context.Context) (*types.LegalOriginCounts, error) {
	return &types.LegalOriginCounts{UpstreamDocuments: 47541, LocalDocuments: 120}, nil
}

const adminFedKey = "fed-secret-0123456789-WXYZ"

type adminFedSettings struct {
	interfaces.SystemSettingService
}

func (adminFedSettings) GetString(_ context.Context, key, _ string, def string) string {
	switch key {
	case types.FederationUpstreamURLSetting:
		return "https://central.vpn"
	case types.FederationUpstreamKeySetting:
		return adminFedKey
	}
	return def
}
func (adminFedSettings) GetInt(_ context.Context, _, _ string, def int64) int64 { return def }
func (adminFedSettings) Get(_ context.Context, key string) (*types.SystemSetting, error) {
	v, _ := json.Marshal("••••••••WXYZ")
	return &types.SystemSetting{Key: key, Value: v, IsSecret: true}, nil
}

type fedCaller struct {
	super, apiKey bool
}

func serveFederationAdmin(t *testing.T, up *adminFedUpstream, sync *adminFedSync, who fedCaller, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.ErrorHandler())
	h := handler.NewFederationAdminHandler(up, sync, adminFedCatalog{}, adminFedSettings{})
	RegisterFederationAdminRoutes(engine.Group("/api/v1"), h, &rbacGuards{cfg: &config.Config{}})
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := types.WithCaller(req.Context(), types.Caller{TenantID: 10000, UserID: "u-super", Role: types.TenantRoleMember})
	ctx = context.WithValue(ctx, types.UserIDContextKey, "u-super")
	if who.super {
		ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
	}
	if who.apiKey {
		ctx = types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{KeyID: 7, FullAccess: true})
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

func TestFederationAdminRoutesSuperAdminOnly(t *testing.T) {
	for _, path := range []string{"/api/v1/system/admin/federation/status"} {
		if rec := serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{}, fedCaller{}, http.MethodGet, path, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin got %d", rec.Code)
		}
		if rec := serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{}, fedCaller{super: true, apiKey: true}, http.MethodGet, path, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("API key got %d", rec.Code)
		}
	}
	for _, path := range []string{"/api/v1/system/admin/federation/sync", "/api/v1/system/admin/federation/test"} {
		if rec := serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{}, fedCaller{super: true, apiKey: true}, http.MethodPost, path, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("API key got %d on %s", rec.Code, path)
		}
	}
}

func TestFederationAdminStatusMasksKey(t *testing.T) {
	rec := serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{}, fedCaller{super: true}, http.MethodGet,
		"/api/v1/system/admin/federation/status?probe=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if strings.Contains(body, adminFedKey) {
		t.Fatal("status leaks the key")
	}
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Upstream  types.FederationUpstreamStatus `json:"upstream"`
			Probe     *struct{ OK bool }             `json:"probe"`
			Sync      types.FederationSyncState      `json:"sync"`
			Catalogue types.LegalOriginCounts        `json:"catalogue"`
			Settings  map[string]any                 `json:"settings"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	d := resp.Data
	if !resp.Success || !d.Upstream.Configured || d.Probe == nil || !d.Probe.OK || d.Catalogue.UpstreamDocuments != 47541 ||
		d.Sync.LastRun == nil || d.Settings["upstream_key"] != "••••••••WXYZ" || d.Settings["upstream_key_set"] != true ||
		d.Settings["sync_time"] != types.FederationSyncTimeDefault {
		t.Fatalf("status %s", body)
	}
	// without probe=1 no live call
	rec = serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{}, fedCaller{super: true}, http.MethodGet,
		"/api/v1/system/admin/federation/status", "")
	if strings.Contains(rec.Body.String(), `"probe"`) {
		t.Fatalf("probe without asking: %s", rec.Body)
	}
}

func TestFederationAdminSyncAndTest(t *testing.T) {
	sync := &adminFedSync{}
	rec := serveFederationAdmin(t, &adminFedUpstream{}, sync, fedCaller{super: true}, http.MethodPost,
		"/api/v1/system/admin/federation/sync", `{"force":true}`)
	if rec.Code != http.StatusOK || sync.forced == nil || !*sync.forced || !strings.Contains(rec.Body.String(), `"running":true`) {
		t.Fatalf("sync %d %s", rec.Code, rec.Body)
	}
	sync = &adminFedSync{}
	rec = serveFederationAdmin(t, &adminFedUpstream{}, sync, fedCaller{super: true}, http.MethodPost,
		"/api/v1/system/admin/federation/sync", "")
	if rec.Code != http.StatusOK || sync.forced == nil || *sync.forced {
		t.Fatalf("sync without body %d %s", rec.Code, rec.Body)
	}
	rec = serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{startErr: types.ErrFederationSyncRunning},
		fedCaller{super: true}, http.MethodPost, "/api/v1/system/admin/federation/sync", "{}")
	if rec.Code != http.StatusConflict {
		t.Fatalf("running: %d %s", rec.Code, rec.Body)
	}
	rec = serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{startErr: types.ErrFederationUpstreamDisabled},
		fedCaller{super: true}, http.MethodPost, "/api/v1/system/admin/federation/sync", "{}")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("disabled: %d %s", rec.Code, rec.Body)
	}

	up := &adminFedUpstream{healthErr: &types.FederationUpstreamError{Kind: types.FederationErrKeyRejected, Status: 401,
		Message: "máy chủ cấp trên từ chối khoá API"}}
	rec = serveFederationAdmin(t, up, &adminFedSync{}, fedCaller{super: true}, http.MethodPost,
		"/api/v1/system/admin/federation/test", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"error_kind":"key_rejected"`) ||
		!strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("test %d %s", rec.Code, rec.Body)
	}
	rec = serveFederationAdmin(t, &adminFedUpstream{}, &adminFedSync{}, fedCaller{super: true}, http.MethodPost,
		"/api/v1/system/admin/federation/test", "")
	if !strings.Contains(rec.Body.String(), `"ok":true`) || !strings.Contains(rec.Body.String(), `"documents":47541`) {
		t.Fatalf("test ok %s", rec.Body)
	}
}
