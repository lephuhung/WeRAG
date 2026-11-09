package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestUpstreamDocumentRoute(t *testing.T) {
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
		{"reads through this server", &stubUpstream{enabled: true, resp: doc}, human, false, "/api/v1/upstream/documents/tw-k1-ok", http.StatusOK},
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
			if tc.up.reads[0] != "k1-ok" {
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
