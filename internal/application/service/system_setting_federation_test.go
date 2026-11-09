package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func newFederationSettingSvc() (*systemSettingService, *memAudit, *memSettingRepo) {
	audit := &memAudit{}
	repo := &memSettingRepo{rows: map[string]*types.SystemSetting{}}
	return &systemSettingService{repo: repo, audit: audit, cache: map[string]*types.SystemSetting{}}, audit, repo
}

func TestFederationUpstreamKeyIsMasked(t *testing.T) {
	svc, audit, _ := newFederationSettingSvc()
	ctx := context.Background()
	const key = "fed-0123456789-abcdefXYZ9"
	updated, err := svc.Update(ctx, types.FederationUpstreamKeySetting, key)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := settingString(t, updated); got != "••••••••XYZ9" || !updated.IsSecret {
		t.Fatalf("Update returned %q", got)
	}
	if svc.GetString(ctx, types.FederationUpstreamKeySetting, "", "") != key {
		t.Fatal("server cannot read the key")
	}
	rows, _ := svc.List(ctx)
	for _, r := range rows {
		if strings.Contains(string(r.Value), key) {
			t.Fatalf("List leaks the key in %s", r.Key)
		}
	}
	for _, e := range audit.entries {
		if strings.Contains(string(e.Details), key) {
			t.Fatal("audit carries the key")
		}
	}
	if _, err := svc.Update(ctx, types.FederationUpstreamKeySetting, "••••••••XYZ9"); err == nil {
		t.Fatal("masked value saved back")
	}
	if _, err := svc.Update(ctx, types.FederationUpstreamKeySetting, "a b"); err == nil {
		t.Fatal("key with a space accepted")
	}
}

func TestFederationSettingsValidation(t *testing.T) {
	svc, _, _ := newFederationSettingSvc()
	ctx := context.Background()
	for _, ok := range []string{"", "https://10.0.0.5:8080", "http://central.vpn/werag"} {
		if _, err := svc.Update(ctx, types.FederationUpstreamURLSetting, ok); err != nil {
			t.Errorf("url %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x", "http://u:p@x", "https://x/?q=1", "central.vpn"} {
		if _, err := svc.Update(ctx, types.FederationUpstreamURLSetting, bad); err == nil {
			t.Errorf("url %q accepted", bad)
		}
	}
	if _, err := svc.Update(ctx, types.FederationUpstreamTimeoutSetting, float64(100)); err == nil {
		t.Error("timeout 100 ms accepted")
	}
	if _, err := svc.Update(ctx, types.FederationUpstreamTimeoutSetting, float64(4000)); err != nil {
		t.Errorf("timeout 4000 refused: %v", err)
	}
	for _, bad := range []string{"4h", "25:00", "4:00"} {
		if _, err := svc.Update(ctx, types.FederationSyncTimeSetting, bad); err == nil {
			t.Errorf("sync time %q accepted", bad)
		}
	}
	if _, err := svc.Update(ctx, types.FederationSyncTimeSetting, "04:30"); err != nil {
		t.Errorf("04:30 refused: %v", err)
	}
	if got := svc.GetInt(ctx, "federation.unset_probe", "", 1); got != 1 {
		t.Fatal("sanity")
	}
}

func TestFederationSyncStateRowIsHiddenAndReadOnly(t *testing.T) {
	svc, _, repo := newFederationSettingSvc()
	ctx := context.Background()
	repo.rows[types.FederationSyncStateKey] = &types.SystemSetting{Key: types.FederationSyncStateKey,
		Value: types.JSON(`{"last_run":null}`), ValueType: "json"}
	rows, _ := svc.List(ctx)
	for _, r := range rows {
		if r.Key == types.FederationSyncStateKey {
			t.Fatal("internal sync state listed")
		}
	}
	if _, err := svc.Update(ctx, types.FederationSyncStateKey, "{}"); err == nil {
		t.Fatal("internal sync state writable through the settings API")
	}
	// defaults of the registry
	if got := svc.GetInt(ctx, types.FederationUpstreamTimeoutSetting, "", types.FederationUpstreamTimeoutDefaultMS); got != 10000 {
		t.Fatalf("timeout default %d", got)
	}
}
