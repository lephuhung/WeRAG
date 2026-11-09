package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// stubUpstream overrides the disabled placeholder where a test needs it.
type stubUpstream struct {
	interfaces.FederationUpstream
	enabled bool
	resp    *types.FederationDocumentResponse
	err     error
	status  types.FederationUpstreamStatus
	reads   []string
}

func (s *stubUpstream) Enabled(context.Context) bool { return s.enabled }
func (s *stubUpstream) ReadDocument(_ context.Context, id string, _ types.FederationReadParams) (*types.FederationDocumentResponse, error) {
	s.reads = append(s.reads, id)
	return s.resp, s.err
}
func (s *stubUpstream) Status(context.Context) types.FederationUpstreamStatus { return s.status }

func upstreamEngine(up interfaces.FederationUpstream, caller *types.Caller, key bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewUpstreamDocumentHandler(up)
	r := gin.New()
	r.Use(middleware.ErrorHandler(), func(c *gin.Context) {
		ctx := c.Request.Context()
		if caller != nil {
			ctx = types.WithCaller(ctx, *caller)
		}
		if key {
			ctx = types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{KeyID: 3})
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.GET("/api/v1/upstream/documents/:id", h.GetUpstreamDocument)
	r.GET("/api/v1/upstream/status", h.GetUpstreamStatus)
	return r
}

func upstreamGet(r *gin.Engine, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// upstreamRouteRun makes the readable id unique per run: readings land in
// the process-wide tools cache (3-minute TTL), so a repeated run (-count=N)
// with a fixed id would be answered from it and never reach the stub.
var upstreamRouteRun atomic.Int64

func TestUpstreamDocumentRoute(t *testing.T) {
	okID := fmt.Sprintf("k1-ok-%d", upstreamRouteRun.Add(1))
	human := &types.Caller{TenantID: 7, UserID: "u-1", Role: types.TenantRoleMember}
	doc := &types.FederationDocumentResponse{
		ContractVersion: 1, Tool: "read_document", Success: true, Output: `<chunk chunk_id="c1">x</chunk>`,
		Document: types.FederationDocumentSummary{KnowledgeID: "k1", KnowledgeBaseID: "kb1", KnowledgeBaseName: "Luật", Title: "Luật Thuế"},
		Data:     map[string]interface{}{"knowledge_id": "k1", "chunks": []interface{}{map[string]interface{}{"chunk_id": "c1"}}},
	}
	cases := []struct {
		name   string
		up     *stubUpstream
		caller *types.Caller
		key    bool
		path   string
		code   int
	}{
		{"reads through this server", &stubUpstream{enabled: true, resp: doc}, human, false, "/api/v1/upstream/documents/tw-" + okID, http.StatusOK},
		{"anonymous", &stubUpstream{enabled: true, resp: doc}, nil, false, "/api/v1/upstream/documents/tw-k1", http.StatusForbidden},
		{"tenant API key", &stubUpstream{enabled: true, resp: doc}, human, true, "/api/v1/upstream/documents/tw-k1", http.StatusForbidden},
		{"local id", &stubUpstream{enabled: true, resp: doc}, human, false, "/api/v1/upstream/documents/0a1b2c3d", http.StatusBadRequest},
		{"no upstream", &stubUpstream{enabled: false}, human, false, "/api/v1/upstream/documents/tw-k1", http.StatusNotFound},
		{"unreachable", &stubUpstream{enabled: true, err: fmt.Errorf("x: %w", types.ErrFederationUpstreamUnavailable)}, human, false,
			"/api/v1/upstream/documents/tw-k1-down", http.StatusServiceUnavailable},
		{"not found upstream", &stubUpstream{enabled: true, err: fmt.Errorf("upstream: 404")}, human, false,
			"/api/v1/upstream/documents/tw-k1-gone", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := upstreamGet(upstreamEngine(tc.up, tc.caller, tc.key), tc.path)
			if w.Code != tc.code {
				t.Fatalf("code = %d, body %s", w.Code, w.Body.String())
			}
			if tc.code != http.StatusOK {
				return
			}
			t.Logf("body: %s", w.Body.String())
			var body struct {
				Data struct {
					Document    types.FederationDocumentSummary `json:"document"`
					Data        map[string]interface{}          `json:"data"`
					Output      string                          `json:"output"`
					Origin      string                          `json:"origin"`
					OriginLabel string                          `json:"origin_label"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			d := body.Data
			if d.Document.KnowledgeID != "tw-k1" || d.Document.KnowledgeBaseID != "tw-kb1" || d.Data["knowledge_id"] != "tw-k1" ||
				d.Origin != "upstream" || d.OriginLabel != "Kho pháp luật trung ương" || d.Output != `<chunk chunk_id="tw-c1">x</chunk>` {
				t.Fatalf("data = %+v", d)
			}
			if len(tc.up.reads) != 1 || tc.up.reads[0] != okID {
				t.Fatalf("reads = %v", tc.up.reads)
			}
		})
	}
}

func TestUpstreamStatusRoute(t *testing.T) {
	now := time.Now()
	earlier := now.Add(-time.Minute)
	human := &types.Caller{TenantID: 7, UserID: "u-1"}
	cases := []struct {
		name string
		up   interfaces.FederationUpstream
		want string
	}{
		{"standalone server", federation.NewUpstream(nil), `{"enabled":false,"available":false}`},
		{"fresh link", &stubUpstream{enabled: true}, `{"enabled":true,"available":true}`},
		{"last call failed", &stubUpstream{enabled: true, status: types.FederationUpstreamStatus{LastOKAt: &earlier, LastErrorAt: &now}},
			`{"enabled":true,"available":false}`},
		{"recovered", &stubUpstream{enabled: true, status: types.FederationUpstreamStatus{LastOKAt: &now, LastErrorAt: &earlier}},
			`{"enabled":true,"available":true}`},
		{"circuit open", &stubUpstream{enabled: true, status: types.FederationUpstreamStatus{CircuitOpen: true}},
			`{"enabled":true,"available":false}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := upstreamGet(upstreamEngine(tc.up, human, false), "/api/v1/upstream/status")
			var body struct {
				Data json.RawMessage `json:"data"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != http.StatusOK || string(body.Data) != tc.want {
				t.Fatalf("code=%d data=%s", w.Code, body.Data)
			}
		})
	}
}

// probingUpstream is down until its health call succeeds; it counts probes.
type probingUpstream struct {
	stubUpstream
	mu      sync.Mutex
	probes  int
	now     func() time.Time
	release chan struct{} // Health blocks until closed
}

func (p *probingUpstream) Status(context.Context) types.FederationUpstreamStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *probingUpstream) Health(context.Context) (*types.FederationHealth, error) {
	<-p.release
	p.mu.Lock()
	defer p.mu.Unlock()
	p.probes++
	ok := p.now()
	p.status.LastOKAt = &ok
	return &types.FederationHealth{}, nil
}

func (p *probingUpstream) probeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.probes
}

// After a failure older than the breaker window, a status call starts one
// background probe (never more than one per window, even under concurrent
// calls) and the next status call reflects the recovery.
func TestUpstreamStatusProbesAfterStaleFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }

	failedAt := now()
	up := &probingUpstream{stubUpstream: stubUpstream{enabled: true,
		status: types.FederationUpstreamStatus{LastErrorAt: &failedAt}}, now: now, release: make(chan struct{})}
	h := NewUpstreamDocumentHandler(up)
	h.now = now
	var probes sync.WaitGroup
	h.probeDone = probes.Done
	r := gin.New()
	r.GET("/api/v1/upstream/status", h.GetUpstreamStatus)
	status := func() string {
		w := upstreamGet(r, "/api/v1/upstream/status")
		var body struct{ Data json.RawMessage }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return string(body.Data)
	}
	const down, upJSON = `{"enabled":true,"available":false}`, `{"enabled":true,"available":true}`

	// within the window: no probe
	advance(10 * time.Second)
	if got := status(); got != down || up.probeCount() != 0 {
		t.Fatalf("fresh failure: status %s, probes %d", got, up.probeCount())
	}

	// past the window: concurrent status calls start exactly one probe
	advance(25 * time.Second)
	probes.Add(1)
	var calls sync.WaitGroup
	for i := 0; i < 8; i++ {
		calls.Add(1)
		go func() {
			defer calls.Done()
			if got := status(); got != down {
				t.Errorf("the status answer must not wait for the probe: %s", got)
			}
		}()
	}
	calls.Wait() // every answer came back while the probe was still blocked
	close(up.release)
	probes.Wait()
	if n := up.probeCount(); n != 1 {
		t.Fatalf("probes = %d, want 1", n)
	}
	if got := status(); got != upJSON {
		t.Fatalf("after the probe the status should be available: %s", got)
	}
}

// A probe that fails is not retried within the window; no probe at all when
// the upstream is not configured or is available.
func TestUpstreamStatusProbeRateAndScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	old := clock.Add(-time.Minute)
	h := NewUpstreamDocumentHandler(&stubUpstream{enabled: true})
	h.now = now
	var probes sync.WaitGroup
	h.probeDone = probes.Done
	failing := &failingHealthUpstream{stubUpstream: stubUpstream{enabled: true,
		status: types.FederationUpstreamStatus{LastErrorAt: &old}}}
	h.upstream = failing
	r := gin.New()
	r.GET("/api/v1/upstream/status", h.GetUpstreamStatus)

	probes.Add(1)
	upstreamGet(r, "/api/v1/upstream/status")
	probes.Wait()
	clock = clock.Add(20 * time.Second)
	upstreamGet(r, "/api/v1/upstream/status")
	if n := failing.count(); n != 1 {
		t.Fatalf("probes within the window = %d, want 1", n)
	}
	clock = clock.Add(11 * time.Second)
	probes.Add(1)
	upstreamGet(r, "/api/v1/upstream/status")
	probes.Wait()
	if n := failing.count(); n != 2 {
		t.Fatalf("probes after the window = %d, want 2", n)
	}

	// not enabled / available: the embedded nil interface would panic on Health
	for _, up := range []*stubUpstream{
		{enabled: false, status: types.FederationUpstreamStatus{LastErrorAt: &old}},
		{enabled: true, status: types.FederationUpstreamStatus{LastErrorAt: &old, LastOKAt: &clock}},
	} {
		h2 := NewUpstreamDocumentHandler(up)
		h2.now = now
		r2 := gin.New()
		r2.GET("/api/v1/upstream/status", h2.GetUpstreamStatus)
		upstreamGet(r2, "/api/v1/upstream/status")
		h2.probeMu.Lock()
		started := !h2.lastProbe.IsZero()
		h2.probeMu.Unlock()
		if started {
			t.Fatalf("probe started for %+v", up)
		}
	}
}

type failingHealthUpstream struct {
	stubUpstream
	mu sync.Mutex
	n  int
}

func (f *failingHealthUpstream) Health(context.Context) (*types.FederationHealth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return nil, fmt.Errorf("connection refused")
}

func (f *failingHealthUpstream) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}
