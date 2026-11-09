package chatpipeline

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/models/rerank"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pipeUpstream is a FederationUpstream with a canned search answer.
type pipeUpstream struct {
	interfaces.FederationUpstream
	enabled bool
	resp    *types.FederationSearchResponse
	err     error

	mu       sync.Mutex
	searches []types.FederationSearchRequest
}

func (f *pipeUpstream) Enabled(context.Context) bool { return f.enabled }

func (f *pipeUpstream) Search(_ context.Context, req *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, *req)
	return f.resp, f.err
}

func (f *pipeUpstream) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.searches)
}

// pipeKBService answers every local search with fixed rows.
type pipeKBService struct {
	interfaces.KnowledgeBaseService
	rows []*types.SearchResult
}

func (s *pipeKBService) GetKnowledgeBasesByIDsOnly(context.Context, []string) ([]*types.KnowledgeBase, error) {
	return []*types.KnowledgeBase{{ID: "kb-local", Type: types.KnowledgeBaseTypeDocument,
		IndexingStrategy: types.DefaultIndexingStrategy()}}, nil
}

func (s *pipeKBService) ResolveEmbeddingModelKeys(context.Context, []*types.KnowledgeBase) map[string]string {
	return map[string]string{}
}

func (s *pipeKBService) HybridSearch(context.Context, string, types.SearchParams) ([]*types.SearchResult, error) {
	out := make([]*types.SearchResult, 0, len(s.rows))
	for _, r := range s.rows {
		cp := *r
		out = append(out, &cp)
	}
	return out, nil
}

// strictPipeChunkRepo fails the test when a local chunk lookup gets an
// upstream id; it records the local lookups.
type strictPipeChunkRepo struct {
	interfaces.ChunkRepository
	t      *testing.T
	mu     sync.Mutex
	lookup [][]string
}

func (r *strictPipeChunkRepo) ListChunksByID(_ context.Context, _ uint64, ids []string) ([]*types.Chunk, error) {
	r.mu.Lock()
	r.lookup = append(r.lookup, append([]string(nil), ids...))
	r.mu.Unlock()
	for _, id := range ids {
		if types.IsFederationUpstreamID(id) {
			r.t.Errorf("ListChunksByID called with upstream id %q", id)
		}
	}
	return nil, nil
}

// strictPipeChunkService fails on any lookup with an upstream id.
type strictPipeChunkService struct {
	interfaces.ChunkService
	t *testing.T
}

func (s *strictPipeChunkService) GetChunkByID(_ context.Context, id string) (*types.Chunk, error) {
	if types.IsFederationUpstreamID(id) {
		s.t.Errorf("GetChunkByID(%q)", id)
	}
	return nil, nil
}

func (s *strictPipeChunkService) GetChunkByIDOnly(_ context.Context, id string) (*types.Chunk, error) {
	if types.IsFederationUpstreamID(id) {
		s.t.Errorf("GetChunkByIDOnly(%q)", id)
	}
	return nil, nil
}

// pipeReranker scores passages by a keyword table.
type pipeReranker struct {
	scores map[string]float64
	seen   []string
}

func (r *pipeReranker) Rerank(_ context.Context, _ string, docs []string) ([]rerank.RankResult, error) {
	r.seen = append(r.seen, docs...)
	out := make([]rerank.RankResult, 0, len(docs))
	for i, d := range docs {
		score := 0.0
		for k, v := range r.scores {
			if strings.Contains(d, k) {
				score = v
			}
		}
		out = append(out, rerank.RankResult{Index: i, RelevanceScore: score})
	}
	// best first, as the providers answer
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].RelevanceScore > out[i].RelevanceScore {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}
func (r *pipeReranker) GetModelName() string { return "fake-rerank" }
func (r *pipeReranker) GetModelID() string   { return "fake-rerank" }

type pipeRerankModels struct {
	interfaces.ModelService
	reranker rerank.Reranker
}

func (m *pipeRerankModels) GetRerankModel(context.Context, string) (rerank.Reranker, error) {
	return m.reranker, nil
}

// upstreamRow is one ranked upstream passage (ids as the upstream knows them).
func upstreamRow(id, content string, rank int, score float64) types.FederationSearchResult {
	return types.FederationSearchResult{
		SearchResult: &types.SearchResult{
			ID: id, KnowledgeID: "k-" + id, KnowledgeBaseID: "kb-central", KnowledgeTitle: "Luật Thuế " + id,
			Content: content, Score: score, ChunkType: string(types.ChunkTypeText), ChunkIndex: rank,
			ParentChunkID:           "p-" + id,
			KnowledgeCustomMetadata: "Hiệu lực: còn hiệu lực",
		},
		Rank: rank, KnowledgeBaseName: "Văn bản trung ương", ModelContent: "LỜI VĂN HIỆN HÀNH " + id,
		LegalDocumentID: "vb-" + id, LegalCite: "Điều " + id, SourceURL: "https://vbpl.vn/" + id,
	}
}

func fedChatManage(inScope bool) *types.ChatManage {
	return &types.ChatManage{
		PipelineRequest: types.PipelineRequest{
			SessionID:       "s-1",
			TenantID:        7,
			SearchTargets:   types.SearchTargets{{Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb-local"}},
			EmbeddingTopK:   10,
			RerankTopK:      3,
			RerankThreshold: 0.1,
			UpstreamInScope: inScope,
			SummaryConfig:   types.SummaryConfig{ContextTemplate: "{{query}}\n{{contexts}}"},
		},
		PipelineState: types.PipelineState{RewriteQuery: "thuế suất thu nhập", Intent: types.IntentKBSearch},
	}
}

func localRows() []*types.SearchResult {
	return []*types.SearchResult{
		{ID: "c-local-1", KnowledgeID: "k-local", KnowledgeBaseID: "kb-local", KnowledgeTitle: "Quy định tỉnh",
			Content: "Văn bản tỉnh về thuế suất địa phương", Score: 0.9, ChunkType: string(types.ChunkTypeText),
			ParentChunkID: "p-local-1"},
		{ID: "c-local-2", KnowledgeID: "k-local", KnowledgeBaseID: "kb-local", KnowledgeTitle: "Quy định tỉnh",
			Content: "Bản sao điều luật trung ương số năm", Score: 0.8, ChunkType: string(types.ChunkTypeText), ChunkIndex: 4},
	}
}

func fedResponse() *types.FederationSearchResponse {
	expansion := upstreamRow("x9", "Văn bản hướng dẫn liên quan", 0, 0.5)
	expansion.LegalExpansion = true
	expansion.LegalExpansionRelation = "hướng dẫn"
	return &types.FederationSearchResponse{Mode: "hybrid", Results: []types.FederationSearchResult{
		upstreamRow("u1", "Điều u1. Thuế suất trung ương áp dụng chung", 1, 50), // raw score far above local ones
		upstreamRow("u2", "Bản sao điều luật trung ương số năm", 2, 40),         // same text as c-local-2
		expansion,
	}, LegalRelatedNote: "Văn bản liên quan:\n- NĐ 1"}
}

func runSearch(t *testing.T, ctx context.Context, p *PluginSearch, cm *types.ChatManage) *PluginError {
	t.Helper()
	return p.OnEvent(ctx, types.CHUNK_SEARCH, cm, func() *PluginError { return nil })
}

// The whole retrieval: local + upstream merged, duplicates go to the local
// copy, the real rerank plugin ranks the union (upstream on the model score,
// not its raw 50), merge never looks up a "tw-" id, top-k is unchanged, the
// prompt shows the current wording and the source label, and references
// carry the assistant path's shape.
func TestFederatedSearchThroughRerankMergePrompt(t *testing.T) {
	up := &pipeUpstream{enabled: true, resp: fedResponse()}
	repo := &strictPipeChunkRepo{t: t}
	search := &PluginSearch{knowledgeBaseService: &pipeKBService{rows: localRows()}, upstream: up}
	cm := fedChatManage(true)
	cm.RerankModelID = "rr"

	require.Nil(t, runSearch(t, context.Background(), search, cm))
	require.Equal(t, 1, up.calls())
	assert.Equal(t, "thuế suất thu nhập", up.searches[0].Query, "the pipeline's retrieval query")
	assert.Equal(t, 3, up.searches[0].Limit)
	require.NotNil(t, cm.Upstream)
	assert.True(t, cm.Upstream.OK)
	assert.Equal(t, 1, cm.Upstream.Dropped, "u2 duplicates c-local-2: the local copy wins")
	assert.Equal(t, 1, cm.Upstream.ExpansionDropped, "no legal expansion on this path")
	ids := map[string]bool{}
	for _, r := range cm.SearchResult {
		ids[r.ID] = true
	}
	assert.Equal(t, map[string]bool{"c-local-1": true, "c-local-2": true, "tw-u1": true}, ids)

	reranker := &pipeReranker{scores: map[string]float64{"tỉnh": 0.5, "trung ương áp dụng": 0.9, "Bản sao": 0.3}}
	rr := &PluginRerank{modelService: &pipeRerankModels{reranker: reranker}}
	require.Nil(t, rr.OnEvent(context.Background(), types.CHUNK_RERANK, cm, func() *PluginError { return nil }))
	require.NotEmpty(t, cm.RerankResult)
	assert.Equal(t, "tw-u1", cm.RerankResult[0].ID, "the model ranks the upstream row first")
	assert.Equal(t, "0.9000", cm.RerankResult[0].Metadata["base_score"], "upstream base = model score, not its raw 50")
	assert.LessOrEqual(t, cm.RerankResult[0].Score, 1.0)

	merge := &PluginMerge{chunkRepo: repo, chunkService: &strictPipeChunkService{t: t}}
	require.Nil(t, merge.OnEvent(context.Background(), types.CHUNK_MERGE, cm, func() *PluginError { return nil }))
	require.NotEmpty(t, repo.lookup, "local rows still go through parent resolution")
	(&PluginFilterTopK{}).OnEvent(context.Background(), types.FILTER_TOP_K, cm, func() *PluginError { return nil })
	assert.LessOrEqual(t, len(cm.MergeResult), cm.RerankTopK, "top-k cut unchanged")

	cm.LegalCurrentWording = func(_ context.Context, ids []string) map[string]string {
		for _, id := range ids {
			if types.IsFederationUpstreamID(id) {
				t.Errorf("current wording looked up with %q", id)
			}
		}
		return nil
	}
	require.Nil(t, (&PluginIntoChatMessage{}).OnEvent(context.Background(), types.INTO_CHAT_MESSAGE, cm,
		func() *PluginError { return nil }))
	assert.Equal(t, "LỜI VĂN HIỆN HÀNH u1", cm.CurrentWording["tw-u1"])
	assert.Contains(t, cm.UserContent, tools.UpstreamOriginLabel)

	msgs, _ := prepareMessagesWithModelContext(context.Background(), cm)
	prompt := msgs[len(msgs)-1].Content
	assert.Contains(t, prompt, "LỜI VĂN HIỆN HÀNH u1", "the model reads the upstream's current wording")
	assert.Contains(t, prompt, tools.UpstreamOriginLabel, "the model reads the source label")
	assert.NotContains(t, prompt, "tw-u1", "ids stay behind model handles")

	refs := PipelineReferences(cm)
	var up1 *types.SearchResult
	for _, r := range refs {
		if r.ID == "tw-u1" {
			up1 = r
		}
	}
	require.NotNil(t, up1)
	assert.Equal(t, "upstream", up1.KnowledgeSource)
	assert.Equal(t, map[string]string{
		"origin": "upstream", "origin_label": "Kho pháp luật trung ương", "knowledge_base_name": "Văn bản trung ương",
		"legal_document_id": "vb-u1", "legal_cite": "Điều u1", "source_url": "https://vbpl.vn/u1",
	}, up1.Metadata)
	assert.Equal(t, "Điều u1. Thuế suất trung ương áp dụng chung", up1.Content, "references keep the stored text")
	assert.Equal(t, "tw-k-u1", up1.KnowledgeID)
}

// Without a rerank model the two lists are interleaved by rank: the
// upstream's raw scores (50, 40) never outrank local rows by value.
func TestFederatedSearchNoRerankerInterleaves(t *testing.T) {
	resp := &types.FederationSearchResponse{Results: []types.FederationSearchResult{
		upstreamRow("u1", "Điều u1 trung ương một", 1, 50),
		upstreamRow("u2", "Điều u2 trung ương hai", 2, 40),
	}}
	up := &pipeUpstream{enabled: true, resp: resp}
	search := &PluginSearch{knowledgeBaseService: &pipeKBService{rows: localRows()}, upstream: up}
	cm := fedChatManage(true)
	require.Nil(t, runSearch(t, context.Background(), search, cm))
	require.Nil(t, (&PluginRerank{}).OnEvent(context.Background(), types.CHUNK_RERANK, cm, func() *PluginError { return nil }))
	merge := &PluginMerge{chunkRepo: &strictPipeChunkRepo{t: t}}
	require.Nil(t, merge.OnEvent(context.Background(), types.CHUNK_MERGE, cm, func() *PluginError { return nil }))
	cm.RerankTopK = 10
	(&PluginFilterTopK{}).OnEvent(context.Background(), types.FILTER_TOP_K, cm, func() *PluginError { return nil })
	var order []string
	for _, r := range cm.MergeResult {
		order = append(order, r.ID)
		assert.LessOrEqual(t, r.Score, 1.0)
	}
	assert.Equal(t, []string{"c-local-1", "tw-u1", "c-local-2", "tw-u2"}, order)
}

// The upstream is asked only when the scope covers the class, and never on
// an MCP turn (types.NoUpstreamFanOut); the turn then behaves as before.
func TestFederatedSearchNotAsked(t *testing.T) {
	for name, tc := range map[string]struct {
		inScope bool
		ctx     context.Context
		enabled bool
	}{
		"scope not the class": {false, context.Background(), true},
		"mcp turn":            {true, types.WithNoUpstreamFanOut(context.Background()), true},
		"upstream disabled":   {true, context.Background(), false},
	} {
		t.Run(name, func(t *testing.T) {
			up := &pipeUpstream{enabled: tc.enabled, resp: fedResponse()}
			search := &PluginSearch{knowledgeBaseService: &pipeKBService{rows: localRows()}, upstream: up}
			cm := fedChatManage(tc.inScope)
			require.Nil(t, runSearch(t, tc.ctx, search, cm))
			assert.Zero(t, up.calls())
			assert.Nil(t, cm.Upstream)
			assert.Len(t, cm.SearchResult, 2)
		})
	}
}

// An unreachable upstream: local rows go on, the turn is marked, and the
// retrieval progress result carries the flag in the assistant tools' keys.
func TestFederatedSearchUnavailable(t *testing.T) {
	up := &pipeUpstream{enabled: true, err: types.ErrFederationUpstreamUnavailable}
	search := &PluginSearch{knowledgeBaseService: &pipeKBService{rows: localRows()}, upstream: up}
	cm := fedChatManage(true)
	require.Nil(t, runSearch(t, context.Background(), search, cm))
	assert.Len(t, cm.SearchResult, 2)
	assert.True(t, cm.UpstreamUnavailable())

	bus := &syncEventBus{}
	cm.EventBus = bus
	cm.MergeResult = cm.SearchResult
	progress := BeginRetrievalProgress(context.Background(), cm)
	EndRetrievalProgress(context.Background(), cm, progress, progress0(), nil)
	var data map[string]interface{}
	for _, evt := range bus.events {
		if d, ok := evt.Data.(event.AgentToolResultData); ok {
			data = d.Data
		}
	}
	require.NotNil(t, data)
	assert.Equal(t, true, data["upstream_unavailable"])
	st := data["upstream"].(map[string]interface{})
	assert.Equal(t, true, st["asked"])
	assert.Equal(t, false, st["ok"])
	assert.Equal(t, "unavailable", st["reason"])
}

// Nothing found locally and an unreachable upstream: the stage ends in
// ErrSearchNothing with the turn marked, which sends the session to the
// fixed "central store unreachable" reply (handleFallbackResponse), the
// same outcome as the agent's upstream gap gate.
func TestFederatedSearchUnavailableAndNothingLocal(t *testing.T) {
	up := &pipeUpstream{enabled: true, err: types.ErrFederationUpstreamUnavailable}
	search := &PluginSearch{knowledgeBaseService: &pipeKBService{}, upstream: up}
	cm := fedChatManage(true)
	assert.Equal(t, ErrSearchNothing, runSearch(t, context.Background(), search, cm))
	assert.Empty(t, cm.SearchResult)
	assert.True(t, cm.UpstreamUnavailable())
}

// No local base in scope but the upstream is: the search still runs.
func TestFederatedSearchZeroLocalBases(t *testing.T) {
	up := &pipeUpstream{enabled: true, resp: fedResponse()}
	search := &PluginSearch{knowledgeBaseService: &pipeKBService{}, upstream: up}
	cm := fedChatManage(true)
	cm.SearchTargets = nil
	called := false
	err := search.OnEvent(context.Background(), types.CHUNK_SEARCH, cm, func() *PluginError { called = true; return nil })
	require.Nil(t, err)
	assert.True(t, called)
	require.Len(t, cm.SearchResult, 2)
	assert.True(t, types.IsFederationUpstreamID(cm.SearchResult[0].ID))

	// and through the parallel plugin, whose clone carries the state back
	par := &PluginSearchParallel{searchPlugin: search, searchEntityPlugin: &PluginSearchEntity{}}
	cm2 := fedChatManage(true)
	cm2.SearchTargets = nil
	require.Nil(t, par.OnEvent(context.Background(), types.CHUNK_SEARCH_PARALLEL, cm2, func() *PluginError { return nil }))
	require.NotNil(t, cm2.Upstream)
	assert.Len(t, cm2.Upstream.Sources, 2)

	// without the upstream the same turn finds nothing to search
	search.upstream = nil
	cm3 := fedChatManage(true)
	cm3.SearchTargets = nil
	called = false
	require.Nil(t, search.OnEvent(context.Background(), types.CHUNK_SEARCH, cm3, func() *PluginError { called = true; return nil }))
	assert.False(t, called)
}

func progress0() (t0 time.Time) { return time.Now() }
