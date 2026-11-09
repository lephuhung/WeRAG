package federation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

const testKey = "fed-secret-key-0123456789"

type fakeSettings struct {
	mu sync.Mutex
	s  map[string]string
	i  map[string]int64
}

func newFakeSettings(url string) *fakeSettings {
	return &fakeSettings{
		s: map[string]string{types.FederationUpstreamURLSetting: url, types.FederationUpstreamKeySetting: testKey},
		i: map[string]int64{},
	}
}

func (f *fakeSettings) GetString(_ context.Context, key, _ string, def string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.s[key]; ok {
		return v
	}
	return def
}

func (f *fakeSettings) GetInt(_ context.Context, key, _ string, def int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.i[key]; ok {
		return v
	}
	return def
}

func (f *fakeSettings) set(key, v string) {
	f.mu.Lock()
	f.s[key] = v
	f.mu.Unlock()
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func okHealth(w http.ResponseWriter) {
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
		"contract_version": 1, "server_version": "v9", "documents": 3, "relations": 2, "holdings": 1,
	}})
}

func newTestUpstream(t *testing.T, h http.HandlerFunc) (*Upstream, *fakeSettings, *clock, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	st := newFakeSettings(srv.URL)
	c := &clock{t: time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)}
	return newUpstream(st, c.now), st, c, srv
}

func TestUpstreamDisabledWithoutURLOrKey(t *testing.T) {
	u := newUpstream(&fakeSettings{s: map[string]string{}, i: map[string]int64{}}, time.Now)
	if u.Enabled(context.Background()) {
		t.Fatal("enabled without settings")
	}
	if _, err := u.Health(context.Background()); !errors.Is(err, types.ErrFederationUpstreamDisabled) {
		t.Fatalf("want disabled, got %v", err)
	}
	st := newFakeSettings("http://x.example")
	st.set(types.FederationUpstreamKeySetting, "")
	if newUpstream(st, time.Now).Enabled(context.Background()) {
		t.Fatal("enabled without key")
	}
}

func TestUpstreamHealthSendsKeyAndDecodes(t *testing.T) {
	var gotKey, gotPath string
	u, _, _, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath = r.Header.Get("X-API-Key"), r.URL.Path
		okHealth(w)
	})
	h, err := u.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotKey != testKey || gotPath != "/api/v1/federation/health" {
		t.Fatalf("key=%q path=%q", gotKey, gotPath)
	}
	if h.Documents != 3 || h.ServerVersion != "v9" {
		t.Fatalf("decoded %+v", h)
	}
	st := u.Status(context.Background())
	if !st.Configured || st.LastOKAt == nil || st.ContractVersion != 1 || st.ServerVersion != "v9" || st.CircuitOpen {
		t.Fatalf("status %+v", st)
	}
}

func TestUpstreamBasePathAndQuery(t *testing.T) {
	var got string
	u, st, _, srv := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
			"contract_version": 1, "items": []any{}, "count": 0, "next_after": ""}})
	})
	st.set(types.FederationUpstreamURLSetting, srv.URL+"/werag/")
	if _, err := u.CatalogueDocuments(context.Background(), "abc", 5000); err != nil {
		t.Fatal(err)
	}
	if got != "/werag/api/v1/federation/catalogue/documents?after=abc&limit=5000" {
		t.Fatalf("uri %q", got)
	}
}

func TestUpstreamErrorMapping(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		kind        string
		unavailable bool
	}{
		{"5xx", 502, `{"success":false,"error":"bad gateway"}`, types.FederationErrServer, true},
		{"429", 429, `{"success":false,"error":"vượt giới hạn"}`, types.FederationErrRateLimited, true},
		{"401", 401, `{"success":false,"error":{"code":1,"message":"unauthorized"}}`, types.FederationErrKeyRejected, true},
		{"403", 403, `{"success":false,"error":"khoá API thiếu quyền federation"}`, types.FederationErrKeyRejected, true},
		{"404", 404, `{"success":false,"error":{"code":2,"message":"không tìm thấy văn bản"}}`, types.FederationErrClient, false},
		{"400", 400, `{"success":false,"error":"thân yêu cầu không hợp lệ"}`, types.FederationErrClient, false},
		{"not json", 200, `<html>proxy</html>`, types.FederationErrBadResponse, true},
		{"no envelope", 200, `{"contract_version":1}`, types.FederationErrBadResponse, true},
		{"echoed key", 400, `{"success":false,"error":"không nhận khoá ` + testKey + `"}`, types.FederationErrClient, false},
		{"no contract", 200, `{"success":true,"data":{"documents":1}}`, types.FederationErrBadResponse, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, _, _, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := u.Health(context.Background())
			var fe *types.FederationUpstreamError
			if !errors.As(err, &fe) || fe.Kind != tc.kind {
				t.Fatalf("want kind %s, got %v", tc.kind, err)
			}
			if errors.Is(err, types.ErrFederationUpstreamUnavailable) != tc.unavailable {
				t.Fatalf("unavailable=%v for %v", !tc.unavailable, err)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Fatal("key leaked into the error")
			}
			if tc.kind == types.FederationErrClient && !strings.Contains(err.Error(), "không") {
				t.Fatalf("upstream message lost: %v", err)
			}
			st := u.Status(context.Background())
			if tc.unavailable && st.LastErrorKind != tc.kind {
				t.Fatalf("status kind %q", st.LastErrorKind)
			}
		})
	}
}

func TestUpstreamTimeoutAndNetwork(t *testing.T) {
	block := make(chan struct{})
	u, st, _, srv := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	st.i[types.FederationUpstreamTimeoutSetting] = 50
	_, err := u.Search(context.Background(), &types.FederationSearchRequest{Query: "q"})
	var fe *types.FederationUpstreamError
	if !errors.As(err, &fe) || fe.Kind != types.FederationErrTimeout || !errors.Is(err, types.ErrFederationUpstreamUnavailable) {
		t.Fatalf("want timeout, got %v", err)
	}
	close(block) // a POST handler does not see the client go away
	srv.Close()
	_, err = u.Search(context.Background(), &types.FederationSearchRequest{Query: "q"})
	if !errors.As(err, &fe) || fe.Kind != types.FederationErrNetwork || !errors.Is(err, types.ErrFederationUpstreamUnavailable) {
		t.Fatalf("want network, got %v", err)
	}
}

func TestUpstreamHonoursCallerContext(t *testing.T) {
	u, _, _, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := u.Health(ctx)
	if !errors.Is(err, types.ErrFederationUpstreamUnavailable) || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
}

func TestUpstreamBreaker(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	u, _, clk, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		okHealth(w)
	})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := u.Health(ctx); err == nil {
			t.Fatal("want failure")
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("calls %d", calls.Load())
	}
	// open: fails fast without calling
	_, err := u.Health(ctx)
	var fe *types.FederationUpstreamError
	if !errors.As(err, &fe) || fe.Kind != types.FederationErrCircuitOpen || !errors.Is(err, types.ErrFederationUpstreamUnavailable) {
		t.Fatalf("want circuit open, got %v", err)
	}
	if calls.Load() != 3 {
		t.Fatal("open circuit let a call through")
	}
	if st := u.Status(ctx); !st.CircuitOpen || st.RetryAt == nil {
		t.Fatalf("status %+v", st)
	}
	// bypass: the call goes out even while open
	if _, err := u.Health(WithBreakerBypass(ctx)); err == nil || calls.Load() != 4 {
		t.Fatalf("bypass: err=%v calls=%d", err, calls.Load())
	}
	// after 30 s one probe; it fails → open again
	clk.add(31 * time.Second)
	if _, err := u.Health(ctx); err == nil || calls.Load() != 5 {
		t.Fatalf("probe: err=%v calls=%d", err, calls.Load())
	}
	if _, err := u.Health(ctx); !errors.As(err, &fe) || fe.Kind != types.FederationErrCircuitOpen {
		t.Fatalf("want reopened, got %v", err)
	}
	// probe succeeds → closed
	clk.add(31 * time.Second)
	fail.Store(false)
	if _, err := u.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(ctx); st.CircuitOpen {
		t.Fatal("circuit still open after a successful probe")
	}
	if _, err := u.Health(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestUpstreamBreakerOneProbeAtATime(t *testing.T) {
	u, _, clk, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		_, _ = u.Health(ctx)
	}
	clk.add(31 * time.Second)
	probe, err := u.admit(ctx, u.stateURL)
	if !probe || err != nil {
		t.Fatalf("first probe refused: %v", err)
	}
	if _, err := u.admit(ctx, u.stateURL); err == nil {
		t.Fatal("second concurrent probe admitted")
	}
}

func TestUpstreamClientErrorKeepsCircuitClosed(t *testing.T) {
	u, _, _, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"success":false,"error":"không có"}`))
	})
	for i := 0; i < 5; i++ {
		_, err := u.ReadDocument(context.Background(), "tw-abc", types.FederationReadParams{})
		var fe *types.FederationUpstreamError
		if !errors.As(err, &fe) || fe.Kind != types.FederationErrClient {
			t.Fatalf("got %v", err)
		}
	}
}

func TestUpstreamSettingsReadLive(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hitsA.Add(1); okHealth(w) }))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		if r.Header.Get("X-API-Key") != "other-key" {
			w.WriteHeader(401)
			return
		}
		okHealth(w)
	}))
	defer b.Close()
	st := newFakeSettings(a.URL)
	u := newUpstream(st, time.Now)
	if _, err := u.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	st.set(types.FederationUpstreamURLSetting, b.URL)
	st.set(types.FederationUpstreamKeySetting, "other-key")
	if _, err := u.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("hits a=%d b=%d", hitsA.Load(), hitsB.Load())
	}
	st.set(types.FederationUpstreamURLSetting, "")
	if u.Enabled(context.Background()) {
		t.Fatal("still enabled after the URL was cleared")
	}
}

func TestUpstreamRefusesCrossHostRedirect(t *testing.T) {
	var otherHit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHit.Store(true)
		okHealth(w)
	}))
	defer other.Close()
	u, _, _, _ := newTestUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/api/v1/federation/health", http.StatusFound)
	})
	_, err := u.Health(context.Background())
	var fe *types.FederationUpstreamError
	if !errors.As(err, &fe) || fe.Kind != types.FederationErrBadResponse {
		t.Fatalf("want bad response, got %v", err)
	}
	if otherHit.Load() {
		t.Fatal("redirect to another host was followed")
	}
}

func TestParseUpstreamURL(t *testing.T) {
	for _, ok := range []string{"http://10.0.0.5:8080", "https://central.example", "https://central.example/werag/"} {
		if _, err := ParseUpstreamURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x", "file:///etc/passwd", "http://user:pw@x", "https://x/?a=1", "x.example",
		"http://", "https://x/api/v1/federation"} {
		if _, err := ParseUpstreamURL(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
