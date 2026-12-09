package router

import (
	"net/http"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

// The host's rebuild runner claims and reports jobs like the syncs record
// runs: an API key of the platform organization with ingest, or a human
// SuperAdmin; never another organization's key or a key without ingest.
func TestImageRebuildRunnerRoutesAuth(t *testing.T) {
	platform := types.Caller{TenantID: types.PlatformTenantID, UserID: "system-key"}
	ingest := &types.TenantAPIKeyScope{KeyID: 1, Capabilities: types.StringArray{string(types.APIKeyCapabilityIngest)}}
	retrieve := &types.TenantAPIKeyScope{KeyID: 2, Capabilities: types.StringArray{string(types.APIKeyCapabilityRetrieve)}}
	const claim = "/api/v1/system/image-rebuilds/claim"
	const finish = "/api/v1/system/image-rebuilds/5/finish"
	finishBody := `{"status":"ok","commit":"d9eacf88b","importer_revision":9,"log":"done"}`

	ok := legalSyncReportEngine(t, platform, false, false, ingest)
	if w := legalSyncReport(ok, http.MethodPost, claim, ""); w.Code != http.StatusNoContent {
		t.Fatalf("platform ingest key claim = %d (%s), want 204 (no job)", w.Code, w.Body.String())
	}
	if w := legalSyncReport(ok, http.MethodPost, finish, finishBody); w.Code != http.StatusNotFound {
		t.Fatalf("finish of no running job = %d (%s), want 404", w.Code, w.Body.String())
	}
	if w := legalSyncReport(ok, http.MethodPost, "/api/v1/system/image-rebuilds/x/finish", finishBody); w.Code != http.StatusBadRequest {
		t.Fatalf("finish with a bad id = %d, want 400", w.Code)
	}
	if w := legalSyncReport(ok, http.MethodPost, finish, `{"status":"maybe"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("finish with a bad status = %d, want 400", w.Code)
	}
	admin := legalSyncReportEngine(t, types.Caller{TenantID: types.PlatformTenantID, UserID: "u-admin"}, true, false, nil)
	if w := legalSyncReport(admin, http.MethodPost, claim, ""); w.Code != http.StatusNoContent {
		t.Fatalf("SuperAdmin claim = %d, want 204", w.Code)
	}
	for name, e := range map[string]struct {
		caller types.Caller
		scope  *types.TenantAPIKeyScope
	}{
		"other organization's ingest key": {types.Caller{TenantID: 7, UserID: "system-key"}, ingest},
		"platform key without ingest":     {platform, retrieve},
		"organization admin":              {types.Caller{TenantID: 7, UserID: "u-member", Role: types.TenantRoleAdmin}, nil},
	} {
		engine := legalSyncReportEngine(t, e.caller, false, false, e.scope)
		for _, p := range []string{claim, finish} {
			if w := legalSyncReport(engine, http.MethodPost, p, finishBody); w.Code != http.StatusForbidden {
				t.Fatalf("%s POST %s = %d, want 403", name, p, w.Code)
			}
		}
	}
}
