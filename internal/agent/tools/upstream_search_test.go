package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/models/rerank"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// fakeUpstream is a FederationUpstream with canned answers.
type fakeUpstream struct {
	mu         sync.Mutex
	enabled    bool
	searchResp *types.FederationSearchResponse
	searchErr  error
	readResp   *types.FederationDocumentResponse
	readErr    error
	searches   []types.FederationSearchRequest
	reads      []string
	readParams []types.FederationReadParams
}

var _ interfaces.FederationUpstream = (*fakeUpstream)(nil)

func (f *fakeUpstream) Enabled(context.Context) bool { return f.enabled }

func (f *fakeUpstream) Search(_ context.Context, req *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, *req)
	return f.searchResp, f.searchErr
}

func (f *fakeUpstream) ReadDocument(_ context.Context, id string, p types.FederationReadParams) (*types.FederationDocumentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, id)
	f.readParams = append(f.readParams, p)
	return f.readResp, f.readErr
}

func (f *fakeUpstream) CatalogueDocuments(context.Context, string, int) (*types.FederationDocumentsPage, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (f *fakeUpstream) CatalogueRelations(context.Context, string, int) (*types.FederationRelationsPage, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (f *fakeUpstream) CatalogueHoldings(context.Context, string, int) (*types.FederationHoldingsPage, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (f *fakeUpstream) Health(context.Context) (*types.FederationHealth, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (f *fakeUpstream) FileRequest(context.Context, *types.FederationDocumentRequest) (*types.FederationDocumentRequestResult, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (f *fakeUpstream) Status(context.Context) types.FederationUpstreamStatus {
	return types.FederationUpstreamStatus{Configured: f.enabled}
}

// fedKBService answers the whole-KB search with fixed local rows.
type fedKBService struct {
	fakeKBServiceForAbbreviation
	rows []*types.SearchResult
}

func (f *fedKBService) HybridSearch(_ context.Context, _ string, p types.SearchParams) ([]*types.SearchResult, error) {
	f.searchParams = append(f.searchParams, p)
	if len(p.KnowledgeIDs) > 0 {
		return nil, nil
	}
	out := make([]*types.SearchResult, 0, len(f.rows))
	for _, r := range f.rows {
		cp := *r
		out = append(out, &cp)
	}
	return out, nil
}

// strictChunkService fails the test when a local lookup gets an upstream id.
type strictChunkService struct {
	interfaces.ChunkService
	t    *testing.T
	repo *strictChunkRepo
}

func (s *strictChunkService) GetRepository() interfaces.ChunkRepository { return s.repo }

func (s *strictChunkService) GetChunkByID(_ context.Context, id string) (*types.Chunk, error) {
	s.t.Errorf("GetChunkByID(%q) called", id)
	return nil, fmt.Errorf("not found")
}

func (s *strictChunkService) GetChunkByIDOnly(_ context.Context, id string) (*types.Chunk, error) {
	s.t.Errorf("GetChunkByIDOnly(%q) called", id)
	return nil, fmt.Errorf("not found")
}

type strictChunkRepo struct {
	interfaces.ChunkRepository
	t   *testing.T
	ids []string
}

func (r *strictChunkRepo) ListChunksByParentIDs(_ context.Context, _ uint64, ids []string) ([]*types.Chunk, error) {
	for _, id := range ids {
		if types.IsFederationUpstreamID(id) {
			r.t.Errorf("image enrichment looked up upstream id %q", id)
		}
	}
	r.ids = append(r.ids, ids...)
	return nil, nil
}

// keyedReranker scores a passage by the first key it contains.
type keyedReranker struct {
	scores map[string]float64
	err    error
}

func (k *keyedReranker) Rerank(_ context.Context, _ string, docs []string) ([]rerank.RankResult, error) {
	if k.err != nil {
		return nil, k.err
	}
	out := make([]rerank.RankResult, 0, len(docs))
	for i, d := range docs {
		score := 0.0
		for key, s := range k.scores {
			if strings.Contains(d, key) {
				score = s
				break
			}
		}
		out = append(out, rerank.RankResult{Index: i, RelevanceScore: score})
	}
	return out, nil
}

func (k *keyedReranker) GetModelName() string { return "keyed" }
func (k *keyedReranker) GetModelID() string   { return "keyed" }

func localRow(id, content string, score float64) *types.SearchResult {
	return &types.SearchResult{ID: "c-" + id, KnowledgeID: "k-" + id, KnowledgeBaseID: "kb-1",
		KnowledgeTitle: id + ".html", Content: content, Score: score}
}

func upstreamRow(id, content string, rank int) types.FederationSearchResult {
	return types.FederationSearchResult{
		SearchResult: &types.SearchResult{ID: "c-" + id, KnowledgeID: "k-" + id, KnowledgeBaseID: "kb-up",
			KnowledgeTitle: id + ".html", Content: content, Score: 0.99},
		Rank: rank, KnowledgeBaseName: "Luật",
	}
}

func fedTool(t *testing.T, kb *fedKBService, up *fakeUpstream, inScope bool, rr rerank.Reranker) *SearchKnowledgeTool {
	targets := types.SearchTargets{{Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb-1", TenantID: 1}}
	return NewSearchKnowledgeTool(kb, nil, &strictChunkService{t: t, repo: &strictChunkRepo{t: t}}, targets, rr,
		&config.Config{Conversation: &config.ConversationConfig{RerankThreshold: 0.3}}).
		WithUpstream(up, inScope).
		WithCurrentWording(func(_ context.Context, ids []string) map[string]string {
			for _, id := range ids {
				if types.IsFederationUpstreamID(id) {
					t.Errorf("current wording looked up upstream id %q", id)
				}
			}
			return nil
		})
}

func resultRows(t *testing.T, res *types.ToolResult) []map[string]interface{} {
	t.Helper()
	rows, ok := res.Data["results"].([]map[string]interface{})
	if !ok {
		t.Fatalf("results missing: %#v", res.Data["results"])
	}
	return rows
}

func rowIDs(rows []map[string]interface{}) string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r["chunk_id"].(string))
	}
	return strings.Join(ids, ",")
}

func TestFederatedSearchRanking(t *testing.T) {
	cases := []struct {
		name     string
		reranker rerank.Reranker
		local    []*types.SearchResult
		upstream []types.FederationSearchResult
		want     string
	}{
		{
			name: "joint rerank on the province model",
			reranker: &keyedReranker{scores: map[string]float64{
				"alpha": 0.5, "bravo": 0.4, "charlie": 0.95, "delta": 0.35,
			}},
			local: []*types.SearchResult{localRow("l1", "alpha thuế", 0.9), localRow("l2", "bravo phí", 0.8)},
			upstream: []types.FederationSearchResult{
				upstreamRow("u1", "charlie lệ phí", 1), upstreamRow("u2", "delta hải quan", 2),
			},
			want: "tw-c-u1,c-l1,c-l2,tw-c-u2",
		},
		{
			name:     "no reranker: interleave by rank, local first on ties",
			local:    []*types.SearchResult{localRow("l1", "alpha thuế", 0.9), localRow("l2", "bravo phí", 0.5)},
			upstream: []types.FederationSearchResult{upstreamRow("u1", "charlie lệ phí", 1), upstreamRow("u2", "delta hải quan", 2)},
			want:     "c-l1,tw-c-u1,c-l2,tw-c-u2",
		},
		{
			name:     "rerank failure falls back to interleaving",
			reranker: &keyedReranker{err: fmt.Errorf("down")},
			local:    []*types.SearchResult{localRow("l1", "alpha thuế", 0.9)},
			upstream: []types.FederationSearchResult{upstreamRow("u1", "charlie lệ phí", 1)},
			want:     "c-l1,tw-c-u1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := &fakeUpstream{enabled: true, searchResp: &types.FederationSearchResponse{
				Mode: "hybrid", Results: tc.upstream}}
			tool := fedTool(t, &fedKBService{rows: tc.local}, up, true, tc.reranker)
			res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"thuế phí"}`))
			if err != nil || !res.Success {
				t.Fatalf("res=%+v err=%v", res, err)
			}
			rows := resultRows(t, res)
			if got := rowIDs(rows); got != tc.want {
				t.Fatalf("order = %s, want %s", got, tc.want)
			}
			if len(up.searches) != 1 || up.searches[0].Query != "thuế phí" || up.searches[0].Mode != "hybrid" ||
				up.searches[0].Limit != searchKnowledgeDefaultLimit {
				t.Fatalf("upstream requests = %+v", up.searches)
			}
			st, _ := res.Data["upstream"].(map[string]interface{})
			if st["asked"] != true || st["ok"] != true || st["count"] != len(tc.upstream) || st["kept"] != len(tc.upstream) {
				t.Fatalf("upstream status = %v", st)
			}
			if _, bad := res.Data["upstream_unavailable"]; bad {
				t.Fatal("upstream_unavailable set on success")
			}
		})
	}
}

func TestFederatedSearchUpstreamRowShape(t *testing.T) {
	src := upstreamRow("u1", "Điều 5. Thuế suất cũ", 1)
	src.ModelContent = "Điều 5. Thuế suất mới"
	src.LegalDocumentID = "12345"
	src.LegalCite = "Điều 5"
	src.SourceURL = "https://vbpl.vn/12345"
	src.ParentChunkID = "c-parent"
	up := &fakeUpstream{enabled: true, searchResp: &types.FederationSearchResponse{Results: []types.FederationSearchResult{src}}}
	tool := fedTool(t, &fedKBService{}, up, true, nil)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"thuế suất"}`))
	if err != nil || !res.Success {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	rows := resultRows(t, res)
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	row := rows[0]
	want := map[string]interface{}{
		"chunk_id": "tw-c-u1", "knowledge_id": "tw-k-u1", "knowledge_base_id": "tw-kb-up",
		"origin": UpstreamOrigin, "origin_label": UpstreamOriginLabel, "knowledge_base_name": "Luật",
		"legal_document_id": "12345", "legal_cite": "Điều 5", "source_url": "https://vbpl.vn/12345",
		"model_content": "Điều 5. Thuế suất mới", "content": "Điều 5. Thuế suất cũ",
	}
	for k, v := range want {
		if row[k] != v {
			t.Errorf("row[%s] = %v, want %v", k, row[k], v)
		}
	}
	if meta, _ := row["knowledge_metadata"].(string); !strings.HasPrefix(meta, "Nguồn: Kho pháp luật trung ương") {
		t.Errorf("knowledge_metadata = %q", meta)
	}
	if !strings.Contains(res.Output, `origin="upstream"`) {
		t.Errorf("output lacks the origin: %s", res.Output)
	}
	if src.SearchResult.ID != "c-u1" {
		t.Errorf("the upstream response was mutated: %q", src.SearchResult.ID)
	}
	b, _ := json.Marshal(row)
	t.Logf("upstream row: %s", b)
}

func TestFederatedSearchPrefersLocalDuplicates(t *testing.T) {
	legalMeta := func(doc, article string) types.JSON {
		b, _ := json.Marshal(map[string]interface{}{"legal": map[string]interface{}{
			"source_doc_id": doc, "article_nos": []string{article}, "heading_path": []string{"Điều " + article},
		}})
		return types.JSON(b)
	}
	sameText := localRow("l1", "Điều 9. Đối tượng chịu thuế", 0.9)
	sameProvision := localRow("l2", "Điều 7. Căn cứ tính thuế (bản tỉnh tách đoạn khác)", 0.8)
	sameProvision.ChunkMetadata = legalMeta("777", "7")

	u1 := upstreamRow("u1", "Điều 9.  đối tượng chịu thuế", 1) // same text, other spacing/case
	u2 := upstreamRow("u2", "Điều 7. Căn cứ tính thuế", 2)
	u2.LegalDocumentID, u2.LegalCite = "777", "Điều 7"
	u3 := upstreamRow("u3", "Điều 11. Hoàn thuế", 3)
	up := &fakeUpstream{enabled: true, searchResp: &types.FederationSearchResponse{
		Results: []types.FederationSearchResult{u1, u2, u3}}}
	tool := fedTool(t, &fedKBService{rows: []*types.SearchResult{sameText, sameProvision}}, up, true, nil)
	res, _ := tool.Execute(context.Background(), json.RawMessage(`{"query":"thuế"}`))
	rows := resultRows(t, res)
	got := rowIDs(rows)
	if strings.Contains(got, "tw-c-u1") || strings.Contains(got, "tw-c-u2") || !strings.Contains(got, "tw-c-u3") ||
		!strings.Contains(got, "c-l1") || !strings.Contains(got, "c-l2") {
		t.Fatalf("rows = %s", got)
	}
	st := res.Data["upstream"].(map[string]interface{})
	if st["count"] != 3 || st["kept"] != 1 {
		t.Fatalf("status = %v", st)
	}
}

func TestFederatedSearchScope(t *testing.T) {
	upResp := &types.FederationSearchResponse{Results: []types.FederationSearchResult{upstreamRow("u1", "Điều 1", 1)}}
	t.Run("upstream alone when the province holds no public base", func(t *testing.T) {
		up := &fakeUpstream{enabled: true, searchResp: upResp}
		kb := &fedKBService{}
		tool := NewSearchKnowledgeTool(kb, nil, nil, nil, nil, nil).WithUpstream(up, true)
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"điều 1"}`))
		if err != nil || !res.Success {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if got := rowIDs(resultRows(t, res)); got != "tw-c-u1" {
			t.Fatalf("rows = %s", got)
		}
		if len(kb.searchParams) != 0 {
			t.Fatalf("local search ran: %v", kb.searchParams)
		}
	})
	t.Run("no base and no upstream keeps the old refusal", func(t *testing.T) {
		up := &fakeUpstream{enabled: false, searchResp: upResp}
		tool := NewSearchKnowledgeTool(&fedKBService{}, nil, nil, nil, nil, nil).WithUpstream(up, true)
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"điều 1"}`))
		if err == nil || res.Success || res.Error != "no knowledge base is in scope for this search" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if len(up.searches) != 0 {
			t.Fatal("disabled upstream was asked")
		}
	})
	for _, tc := range []struct {
		name  string
		build func(*SearchKnowledgeTool) *SearchKnowledgeTool
		ctx   context.Context
	}{
		{"hand-picked scope", func(t *SearchKnowledgeTool) *SearchKnowledgeTool { return t }, context.Background()},
		{"federation peer query", func(t *SearchKnowledgeTool) *SearchKnowledgeTool { return t.WithResolvedQuery() }, context.Background()},
		{"MCP endpoint", func(t *SearchKnowledgeTool) *SearchKnowledgeTool { return t }, types.WithNoUpstreamFanOut(context.Background())},
	} {
		t.Run(tc.name+" never asks the upstream", func(t *testing.T) {
			up := &fakeUpstream{enabled: true, searchResp: upResp}
			inScope := tc.name != "hand-picked scope"
			tool := tc.build(fedTool(t, &fedKBService{rows: []*types.SearchResult{localRow("l1", "a", 0.9)}}, up, inScope, nil))
			res, _ := tool.Execute(tc.ctx, json.RawMessage(`{"query":"a"}`))
			if len(up.searches) != 0 {
				t.Fatalf("upstream asked: %v", up.searches)
			}
			if _, ok := res.Data["upstream"]; ok {
				t.Fatalf("upstream status set: %v", res.Data["upstream"])
			}
		})
	}
}

func TestFederatedSearchUpstreamUnavailable(t *testing.T) {
	failure := fmt.Errorf("timeout: %w", types.ErrFederationUpstreamUnavailable)
	t.Run("local results stand, flags set", func(t *testing.T) {
		up := &fakeUpstream{enabled: true, searchErr: failure}
		tool := fedTool(t, &fedKBService{rows: []*types.SearchResult{localRow("l1", "a", 0.9)}}, up, true, nil)
		res, _ := tool.Execute(context.Background(), json.RawMessage(`{"query":"a"}`))
		if got := rowIDs(resultRows(t, res)); got != "c-l1" || res.Data["count"] != 1 {
			t.Fatalf("rows = %s count=%v", got, res.Data["count"])
		}
		st := res.Data["upstream"].(map[string]interface{})
		if res.Data["upstream_unavailable"] != true || st["unavailable"] != true || st["ok"] != false ||
			st["reason"] != UpstreamReasonUnavailable {
			t.Fatalf("data = %v", res.Data)
		}
	})
	t.Run("empty statement says the central store was not searched", func(t *testing.T) {
		up := &fakeUpstream{enabled: true, searchErr: failure}
		tool := fedTool(t, &fedKBService{}, up, true, nil)
		res, _ := tool.Execute(context.Background(), json.RawMessage(`{"query":"a"}`))
		if res.Data["count"] != 0 || !strings.Contains(res.Output, "could not be reached") ||
			!strings.Contains(res.Output, "does not mean the law says nothing") {
			t.Fatalf("output = %s", res.Output)
		}
	})
	t.Run("empty after a working upstream says both were searched", func(t *testing.T) {
		up := &fakeUpstream{enabled: true, searchResp: &types.FederationSearchResponse{}}
		tool := fedTool(t, &fedKBService{}, up, true, nil)
		res, _ := tool.Execute(context.Background(), json.RawMessage(`{"query":"a"}`))
		if !strings.Contains(res.Output, "was searched too and returned nothing") {
			t.Fatalf("output = %s", res.Output)
		}
	})
	t.Run("4xx answer is a failed attempt too", func(t *testing.T) {
		up := &fakeUpstream{enabled: true, searchErr: fmt.Errorf("upstream: 400 bad request")}
		tool := fedTool(t, &fedKBService{}, up, true, nil)
		res, _ := tool.Execute(context.Background(), json.RawMessage(`{"query":"a"}`))
		st := res.Data["upstream"].(map[string]interface{})
		if st["reason"] != UpstreamReasonRejected || res.Data["upstream_unavailable"] != true {
			t.Fatalf("status = %v", st)
		}
	})
}

func TestFederatedSearchLegalExpansion(t *testing.T) {
	law := &types.LegalDocument{ID: "law", DocType: "Luật", DocumentNumber: "109/2025/QH15",
		Title: "Luật Thuế thu nhập cá nhân số 109/2025/QH15", Status: "Còn hiệu lực"}
	expiredDecree := &types.LegalDocument{ID: "nd-old", DocType: "Nghị định", DocumentNumber: "65/2013/NĐ-CP",
		Title: "Nghị định 65/2013/NĐ-CP", Status: "Hết hiệu lực toàn bộ"}
	catalog := func() *fakeLegalCatalog {
		return &fakeLegalCatalog{expansions: []types.LegalExpansion{
			{Anchor: law, AnchorKnowledgeID: "k-law", Related: types.LegalRelatedDocument{
				Document: &types.LegalDocument{ID: "nd", DocType: "Nghị định", DocumentNumber: "12/2026/NĐ-CP",
					Title: "Nghị định 12/2026/NĐ-CP", Status: "Còn hiệu lực"},
				Depth: 1, ParentID: "law", Relation: types.LegalRelationGuides, Incoming: true,
				Knowledge: []types.LegalKnowledgeRef{{KnowledgeID: "k-nd", KnowledgeBaseID: "kb-1"}}}},
			{Anchor: law, AnchorKnowledgeID: "k-law", Related: types.LegalRelatedDocument{
				Document: expiredDecree, Depth: 1, ParentID: "law", Relation: types.LegalRelationGuides, Incoming: true}},
		}}
	}
	localNoteLine := "- Nghị định 65/2013/NĐ-CP (Hết hiệu lực toàn bộ) — quy định chi tiết, hướng dẫn Luật Thuế thu " +
		"nhập cá nhân số 109/2025/QH15: đã hết hiệu lực toàn bộ, không dùng nội dung"
	upstreamResp := func() *types.FederationSearchResponse {
		results := []types.FederationSearchResult{upstreamRow("u1", "zulu Điều 2 thuế", 1)}
		for i := 0; i < 5; i++ {
			e := upstreamRow(fmt.Sprintf("x%d", i), fmt.Sprintf("expansion %d", i), 0)
			e.LegalExpansion = true
			e.LegalExpansionRelation = "hướng dẫn Luật X"
			results = append(results, e)
		}
		return &types.FederationSearchResponse{Results: results,
			LegalRelatedNote: "Văn bản liên quan theo quan hệ pháp lý (chỉ thông tin danh mục, không có nội dung):\n" +
				localNoteLine + "\n- Thông tư 80/2021/TT-BTC (Còn hiệu lực) — hướng dẫn Luật Quản lý thuế: chưa có trong kho tài liệu"}
	}
	newTool := func(cat *fakeLegalCatalog, rr rerank.Reranker) (*SearchKnowledgeTool, *fakeUpstream) {
		up := &fakeUpstream{enabled: true, searchResp: upstreamResp()}
		kb := &fakeKBServiceForLegal{}
		tool := NewSearchKnowledgeTool(kb, nil, nil, types.SearchTargets{{
			Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb-1", TenantID: 1,
		}}, rr, &config.Config{Conversation: &config.ConversationConfig{RerankThreshold: 0.3}}).
			WithLegalCatalog(cat).WithUpstream(up, true)
		return tool, up
	}

	t.Run("cap shared, note merged once", func(t *testing.T) {
		cat := catalog()
		tool, _ := newTool(cat, nil)
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"giảm trừ gia cảnh"}`))
		if err != nil || !res.Success {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		for _, id := range cat.gotHits {
			if types.IsFederationUpstreamID(id) {
				t.Fatalf("legal catalogue got upstream id %q", id)
			}
		}
		rows := resultRows(t, res)
		// ranked: c-law + tw-c-u1; expansions: local c-k-nd, then 3 upstream (cap 4)
		if got := rowIDs(rows); got != "c-law,tw-c-u1,c-k-nd,tw-c-x0,tw-c-x1,tw-c-x2" {
			t.Fatalf("rows = %s", got)
		}
		note, _ := res.Data["legal_related_note"].(string)
		if strings.Count(note, "Văn bản liên quan theo quan hệ pháp lý") != 1 ||
			strings.Count(note, localNoteLine) != 1 || !strings.Contains(note, "Thông tư 80/2021/TT-BTC") {
			t.Fatalf("note = %s", note)
		}
		st := res.Data["upstream"].(map[string]interface{})
		if st["kept"] != 1 {
			t.Fatalf("kept = %v", st["kept"])
		}
		results, hits, _ := tool.SearchResults(context.Background(), json.RawMessage(`{"query":"thu nhập vãng lai"}`))
		if results == nil || len(hits) != 6 || !hits[5].LegalExpansion || hits[1].LegalExpansion {
			t.Fatalf("hits = %+v", hits)
		}
	})
	t.Run("no upstream expansion when no upstream row survives", func(t *testing.T) {
		rr := &keyedReranker{scores: map[string]float64{"Thuế thu nhập": 0.9, "zulu": 0.01, "Giảm trừ": 0.8}}
		tool, _ := newTool(catalog(), rr)
		res, _ := tool.Execute(context.Background(), json.RawMessage(`{"query":"giảm trừ gia cảnh"}`))
		got := rowIDs(resultRows(t, res))
		if strings.Contains(got, "tw-") {
			t.Fatalf("rows = %s", got)
		}
		note, _ := res.Data["legal_related_note"].(string)
		if strings.Contains(note, "Thông tư 80/2021/TT-BTC") {
			t.Fatalf("upstream note merged without an upstream row: %s", note)
		}
	})
}

func TestUpstreamRowsNeverLookedUpLocally(t *testing.T) {
	faqKB := &fedKBService{rows: []*types.SearchResult{localRow("l1", "local", 0.9)}}
	src := upstreamRow("u1", "upstream text", 1)
	src.ChunkType = string(types.ChunkTypeFAQ)
	src.ImageInfo = `[{"url":"local://upstream/img.png","caption":"x"}]`
	up := &fakeUpstream{enabled: true, searchResp: &types.FederationSearchResponse{Results: []types.FederationSearchResult{src}}}
	cs := &strictChunkService{t: t, repo: &strictChunkRepo{t: t}}
	tool := NewSearchKnowledgeTool(faqKB, nil, cs, types.SearchTargets{{
		Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb-1", TenantID: 1,
	}}, nil, nil).WithUpstream(up, true).WithLegalCatalog(&fakeLegalCatalog{})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"text"}`))
	if err != nil || !res.Success {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if strings.Join(cs.repo.ids, ",") != "c-l1" {
		t.Fatalf("image enrichment ids = %v", cs.repo.ids)
	}
	for _, row := range resultRows(t, res) {
		if row["chunk_id"] == "tw-c-u1" {
			if _, ok := row["images"]; ok {
				t.Fatalf("upstream image urls leaked: %v", row["images"])
			}
		}
	}
}

func TestReciprocalRankFusionAndNotes(t *testing.T) {
	a := []*types.SearchResult{{ID: "a1", Score: 0.9}, {ID: "a2", Score: 0.1}}
	b := []*types.SearchResult{{ID: "b1", Score: 5}, {ID: "b2", Score: 4}, {ID: "b3", Score: 3}}
	fused := ReciprocalRankFusion(a, b)
	var ids []string
	for _, r := range fused {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, ",") != "a1,b1,a2,b2,b3" || fused[0].Score != 1 || a[0].Score != 0.9 {
		t.Fatalf("fused = %v (score %v)", ids, fused[0].Score)
	}
	if got := MergeLegalRelatedNotes("", "H:\n- x"); got != "H:\n- x" {
		t.Fatalf("got %q", got)
	}
	if got := MergeLegalRelatedNotes("H:\n- x\n- y", "H:\n- y\n- z"); got != "H:\n- x\n- y\n- z" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeUpstreamID(t *testing.T) {
	const uuid = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"tw-" + uuid, "tw-" + uuid, true},
		{"  TW-" + uuid + " ", "tw-" + uuid, true},
		{"Tw-" + strings.ToUpper(uuid), "tw-" + uuid, true},
		{"tw" + uuid, "tw-" + uuid, true},
		{"tw_" + uuid, "tw-" + uuid, true},
		{"tw:" + uuid, "tw-" + uuid, true},
		{"tw " + uuid, "tw-" + uuid, true},
		{"tw–" + uuid, "tw-" + uuid, true},
		{`"tw-` + uuid + `"`, "tw-" + uuid, true},
		{"tw-c-u1", "tw-c-u1", true},
		{uuid, uuid, false},
		{"twelve", "twelve", false},
		{"tw", "tw", false},
		{"tw-", "tw-", false},
		{"d12", "d12", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeUpstreamID(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("NormalizeUpstreamID(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// upstreamDocResponse is what the central read_document returns, decoded
// from JSON as the HTTP client does.
func upstreamDocResponse(t *testing.T) *types.FederationDocumentResponse {
	raw := `{"display_type":"knowledge_chunks_list","knowledge_id":"k9","knowledge_title":"Luật Thuế",
	  "total_chunks":2,"fetched_chunks":1,"chunks":[{"seq":1,"chunk_id":"c9","knowledge_id":"k9",
	  "knowledge_base":"kb9","parent_chunk_id":"","content":"Điều 1","legal_cite":"Điều 1"}],
	  "document":{"knowledge_id":"k9","title":"Luật Thuế"}}`
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	return &types.FederationDocumentResponse{
		Document: types.FederationDocumentSummary{KnowledgeID: "k9", KnowledgeBaseID: "kb9",
			KnowledgeBaseName: "Luật", Title: "Luật Thuế", LegalDocumentID: "555"},
		Tool: ToolReadDocument, Success: true,
		Output: `<document knowledge_id="k9" title="Luật Thuế"><chunk chunk_id="c9">Điều 1</chunk></document>`,
		Data:   data,
	}
}

func TestReadDocumentReadsUpstream(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: upstreamDocResponse(t)}
	cache := newUpstreamDocCache(time.Minute, 4)
	now := time.Unix(1000, 0)
	cache.now = func() time.Time { return now }
	tool := NewReadDocumentTool(nil, nil, nil).WithUpstream(up, true)
	tool.upstream.cache = cache

	args := json.RawMessage(`{"id":"TW-k9","offset":2,"limit":500,"query":"thuế","context":9}`)
	res, err := tool.Execute(context.Background(), args)
	if err != nil || !res.Success {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(up.reads) != 1 || up.reads[0] != "k9" {
		t.Fatalf("reads = %v", up.reads)
	}
	if p := up.readParams[0]; p.Offset != 2 || p.Limit != readDocumentMaxLimit || p.Query != "thuế" ||
		p.Context != readDocumentMaxContext || p.Section != "" {
		t.Fatalf("params = %+v", p)
	}
	chunk := res.Data["chunks"].([]interface{})[0].(map[string]interface{})
	if chunk["chunk_id"] != "tw-c9" || chunk["knowledge_id"] != "tw-k9" || chunk["knowledge_base"] != "tw-kb9" ||
		chunk["parent_chunk_id"] != "" || chunk["origin"] != UpstreamOrigin {
		t.Fatalf("chunk = %v", chunk)
	}
	if res.Data["knowledge_id"] != "tw-k9" || res.Data["document"].(map[string]interface{})["knowledge_id"] != "tw-k9" ||
		res.Data["origin"] != UpstreamOrigin || res.Data["knowledge_base_name"] != "Luật" ||
		res.Data["legal_document_id"] != "555" {
		t.Fatalf("data = %v", res.Data)
	}
	if !strings.Contains(res.Output, `knowledge_id="tw-k9"`) || !strings.Contains(res.Output, `chunk_id="tw-c9"`) {
		t.Fatalf("output = %s", res.Output)
	}
	// the cached response is not modified by the prefixing
	if up.readResp.Data["knowledge_id"] != "k9" {
		t.Fatal("cached response mutated")
	}

	if _, err := tool.Execute(context.Background(), args); err != nil || len(up.reads) != 1 {
		t.Fatalf("second read not cached: reads=%v", up.reads)
	}
	now = now.Add(2 * time.Minute)
	if _, err := tool.Execute(context.Background(), args); err != nil || len(up.reads) != 2 {
		t.Fatalf("expired entry served: reads=%v", up.reads)
	}
}

func TestSearchDocumentSectionReadsUpstream(t *testing.T) {
	resp := upstreamDocResponse(t)
	resp.Tool = ToolSearchDocumentSection
	up := &fakeUpstream{enabled: true, readResp: resp}
	tool := NewSearchDocumentSectionTool(nil, nil, nil).WithUpstream(up, true)
	tool.upstream.cache = newUpstreamDocCache(time.Minute, 4)
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"khoản 2 Điều 1","knowledge_id":"tw-k9"}`))
	if err != nil || !res.Success {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if up.reads[0] != "k9" || up.readParams[0].Section != "khoản 2 Điều 1" {
		t.Fatalf("read %v %+v", up.reads, up.readParams)
	}
	if res.Data["knowledge_id"] != "tw-k9" {
		t.Fatalf("data = %v", res.Data)
	}
}

func TestUpstreamIDAuthorization(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		up      *fakeUpstream
		inScope bool
		admit   bool
	}{
		{"in scope", &fakeUpstream{enabled: true}, true, true},
		{"scope without the upstream", &fakeUpstream{enabled: true}, false, false},
		{"no upstream configured", &fakeUpstream{enabled: false}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.up.readErr = fmt.Errorf("x: %w", types.ErrFederationUpstreamUnavailable)
			read := NewReadDocumentTool(nil, nil, nil).WithUpstream(tc.up, tc.inScope)
			read.upstream.cache = newUpstreamDocCache(time.Minute, 4)
			res, _ := read.Execute(ctx, json.RawMessage(`{"id":"tw-k1"}`))
			section := NewSearchDocumentSectionTool(nil, nil, nil).WithUpstream(tc.up, tc.inScope)
			section.upstream.cache = newUpstreamDocCache(time.Minute, 4)
			sres, _ := section.Execute(ctx, json.RawMessage(`{"section":"Điều 1","knowledge_id":"tw-k1"}`))
			if tc.admit {
				// admitted: the upstream was asked (and failed here)
				if len(tc.up.reads) != 2 || res.Data["upstream_unavailable"] != true ||
					res.Error != upstreamReadUnavailable || sres.Data["upstream_unavailable"] != true {
					t.Fatalf("reads=%v res=%+v", tc.up.reads, res)
				}
				return
			}
			if len(tc.up.reads) != 0 ||
				res.Error != "id tw-k1 is neither a document (dN) nor a chunk (cN) in the current scope" ||
				sres.Error != "knowledge_id tw-k1 is not a document in the current scope" {
				t.Fatalf("reads=%v res=%q sres=%q", tc.up.reads, res.Error, sres.Error)
			}
		})
	}
	// the local authorization boundary never admits one, and never looks it up
	if _, err := authorizeKnowledgeInSearchTargets(ctx, nil, "tw-k1", nil); err == nil ||
		!strings.Contains(err.Error(), "not within the current Agent scope") {
		t.Fatalf("knowledge err = %v", err)
	}
	if _, err := authorizeChunkInSearchTargets(ctx, nil, "TW_0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", nil, nil); err == nil ||
		!strings.Contains(err.Error(), "not within the current Agent scope") {
		t.Fatalf("chunk err = %v", err)
	}
}

// failingTool fails the test when executed: the registry must refuse first.
type failingTool struct {
	mockTool
	t *testing.T
}

func (f *failingTool) Execute(context.Context, json.RawMessage) (*types.ToolResult, error) {
	f.t.Errorf("%s executed with an upstream id", f.name)
	return &types.ToolResult{Success: true}, nil
}

func TestOtherToolsRefuseUpstreamIDs(t *testing.T) {
	r := NewToolRegistry()
	for _, name := range []string{ToolListDocuments, ToolDataSchema, ToolQueryKnowledgeGraph, ToolDataAnalysis} {
		r.RegisterTool(&failingTool{mockTool: mockTool{name: name, parameters: json.RawMessage(`{"type":"object"}`)}, t: t})
	}
	for _, tc := range []struct{ tool, args string }{
		{ToolListDocuments, `{"knowledge_base_id":"tw-kb1"}`},
		{ToolDataSchema, `{"knowledge_id":"TW-k1"}`},
		{ToolQueryKnowledgeGraph, `{"knowledge_base_ids":["kb-1","tw-kb2"],"query":"x"}`},
		{ToolDataAnalysis, `{"knowledge_id":"tw_0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","sql":"select 1"}`},
	} {
		res, err := r.ExecuteTool(context.Background(), tc.tool, json.RawMessage(tc.args))
		if err != nil || res.Success || !strings.Contains(res.Error, "Kho pháp luật trung ương") ||
			!strings.Contains(res.Error, "read_document") || !strings.Contains(res.Error, tc.tool) {
			t.Errorf("%s: res=%+v err=%v", tc.tool, res, err)
		}
	}
	// local ids pass; the upstream-aware tools take theirs
	ok := &mockTool{name: "plain", parameters: json.RawMessage(`{"type":"object"}`)}
	r.RegisterTool(ok)
	if res, _ := r.ExecuteTool(context.Background(), "plain", json.RawMessage(`{"knowledge_id":"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d","id":"twelve"}`)); !res.Success {
		t.Fatalf("local id refused: %+v", res)
	}
	up := &fakeUpstream{enabled: true, readErr: types.ErrFederationUpstreamUnavailable}
	read := NewReadDocumentTool(nil, nil, nil).WithUpstream(up, true)
	read.upstream.cache = newUpstreamDocCache(time.Minute, 4)
	r.RegisterTool(read)
	if _, _ = r.ExecuteTool(context.Background(), ToolReadDocument, json.RawMessage(`{"id":"tw-k1"}`)); len(up.reads) != 1 {
		t.Fatalf("read_document did not reach the upstream: %v", up.reads)
	}
}

func TestPrefixUpstreamIDs(t *testing.T) {
	in := map[string]interface{}{
		"knowledge_id":       "k1",
		"chunks":             []map[string]interface{}{{"chunk_id": "c1", "content": "k1 c1"}},
		"candidates":         []interface{}{map[string]interface{}{"knowledge_id": "k2", "knowledge_ids": []string{"k3"}}},
		"knowledge_base_ids": []interface{}{"kb1", ""},
		"title":              "k1",
	}
	out, ids := PrefixUpstreamIDs(in)
	if out["knowledge_id"] != "tw-k1" || out["title"] != "k1" ||
		out["chunks"].([]map[string]interface{})[0]["chunk_id"] != "tw-c1" ||
		out["chunks"].([]map[string]interface{})[0]["content"] != "k1 c1" {
		t.Fatalf("out = %v", out)
	}
	cand := out["candidates"].([]interface{})[0].(map[string]interface{})
	if cand["knowledge_id"] != "tw-k2" || cand["knowledge_ids"].([]string)[0] != "tw-k3" {
		t.Fatalf("candidates = %v", cand)
	}
	if kbs := out["knowledge_base_ids"].([]interface{}); kbs[0] != "tw-kb1" || kbs[1] != "" {
		t.Fatalf("kbs = %v", kbs)
	}
	if in["knowledge_id"] != "k1" || len(ids) != 5 {
		t.Fatalf("input mutated or ids = %v", ids)
	}
}
