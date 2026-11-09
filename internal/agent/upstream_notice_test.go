package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agenttools "github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/types"
)

// upstreamCall is a tool call whose result carries Data["upstream"].
func upstreamCall(name string, asked, ok bool, count int) types.ToolCall {
	data := map[string]interface{}{
		"count":    count,
		"upstream": agenttools.UpstreamStatus{Asked: asked, OK: ok, Unavailable: asked && !ok}.Map(),
	}
	return types.ToolCall{Name: name, Result: &types.ToolResult{Success: true, Data: data}}
}

// upstreamSearch is a search_knowledge call with its effective query/mode.
func upstreamSearch(query string, ok bool) types.ToolCall {
	c := upstreamCall(agenttools.ToolSearchKnowledge, true, ok, 1)
	c.Result.Data["query"] = query
	c.Result.Data["mode"] = "hybrid"
	c.Result.Data["requested_mode"] = "hybrid"
	return c
}

// upstreamRead is a read call of document id (as the model passed it).
func upstreamRead(name, key, id string, ok bool) types.ToolCall {
	c := upstreamCall(name, true, ok, 0)
	c.Result.Success = ok
	c.Args = map[string]interface{}{key: id}
	return c
}

func TestUpstreamAttemptsLeftGap(t *testing.T) {
	read, section := agenttools.ToolReadDocument, agenttools.ToolSearchDocumentSection
	cases := []struct {
		name  string
		calls []types.ToolCall
		want  bool
	}{
		{"(a) failed search, then a different query succeeded", []types.ToolCall{
			upstreamSearch("thuế suất", false), upstreamSearch("lệ phí trước bạ", true)}, true},
		{"(b) failed search, then the same query succeeded", []types.ToolCall{
			upstreamSearch("thuế suất", false), upstreamSearch("thuế suất", true)}, false},
		{"(b') same query but another mode is no retry", []types.ToolCall{
			upstreamSearch("thuế suất", false), func() types.ToolCall {
				c := upstreamSearch("thuế suất", true)
				c.Result.Data["requested_mode"] = "keyword"
				return c
			}()}, true},
		{"(c) successful search, then a failed one", []types.ToolCall{
			upstreamSearch("thuế suất", true), upstreamSearch("lệ phí", false)}, true},
		{"(d) failed read, same document read later", []types.ToolCall{
			upstreamSearch("thuế suất", true),
			upstreamRead(read, "id", "tw-k1", false), upstreamRead(section, "knowledge_id", "TW-k1", true)}, false},
		{"(e) failed read never retried", []types.ToolCall{
			upstreamSearch("thuế suất", true),
			upstreamRead(read, "id", "tw-k1", false), upstreamRead(read, "id", "tw-k2", true)}, true},
		{"(e') read ok, then the same document fails", []types.ToolCall{
			upstreamRead(read, "id", "tw-k1", true), upstreamRead(read, "id", "tw-k1", false)}, true},
		{"(f) no upstream attempt", []types.ToolCall{
			{Name: agenttools.ToolSearchKnowledge, Result: &types.ToolResult{Success: true, Data: map[string]interface{}{"count": 2}}},
			upstreamCall(agenttools.ToolSearchKnowledge, false, false, 1)}, false},
		{"only successes", []types.ToolCall{upstreamSearch("a", true), upstreamRead(read, "id", "tw-k1", true)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// split over rounds: the order across steps counts, not the step
			steps := make([]types.AgentStep, 0, len(tc.calls))
			for _, c := range tc.calls {
				steps = append(steps, types.AgentStep{ToolCalls: []types.ToolCall{c}})
			}
			assert.Equal(t, tc.want, upstreamAttemptsLeftGap(steps))
		})
	}
}

// collectUpstreamAnswer records the final-answer content events of an engine.
func collectUpstreamAnswer(engine *AgentEngine) func() string {
	var mu sync.Mutex
	var b strings.Builder
	engine.eventBus.On(event.EventAgentFinalAnswer, func(_ context.Context, evt event.Event) error {
		if d, ok := evt.Data.(event.AgentFinalAnswerData); ok {
			mu.Lock()
			b.WriteString(d.Content)
			mu.Unlock()
		}
		return nil
	})
	return func() string { mu.Lock(); defer mu.Unlock(); return b.String() }
}

func TestUpstreamWarningAppendedOnce(t *testing.T) {
	failedSteps := func() []types.AgentStep {
		return []types.AgentStep{{ToolCalls: []types.ToolCall{upstreamCall(agenttools.ToolSearchKnowledge, true, false, 2)}}}
	}
	t.Run("synthesis", func(t *testing.T) {
		model := &mockChat{responses: []mockResponse{{chunks: []types.StreamResponse{
			{ResponseType: types.ResponseTypeAnswer, Content: "Theo Điều 5…"},
			{ResponseType: types.ResponseTypeAnswer, Done: true, FinishReason: "stop"},
		}}}}
		engine := newTestEngine(t, model)
		streamed := collectUpstreamAnswer(engine)
		state := &types.AgentState{RoundSteps: failedSteps()}
		require.NoError(t, engine.streamFinalAnswerToEventBus(context.Background(), "thuế suất?", state, "sess", emptyMessages()))
		assert.Equal(t, "Theo Điều 5…"+upstreamWarningBlock, state.FinalAnswer)
		assert.Equal(t, 1, strings.Count(streamed(), agenttools.UpstreamUnavailableWarning), "streamed once")
		// a second pass over the same answer (e.g. a later appender run) adds nothing
		engine.appendUpstreamWarning(context.Background(), state, "sess", "a1")
		assert.Equal(t, 1, strings.Count(state.FinalAnswer, agenttools.UpstreamUnavailableWarning))
	})
	t.Run("natural stop", func(t *testing.T) {
		model := &mockChat{responses: []mockResponse{{chunks: []types.StreamResponse{
			{ResponseType: types.ResponseTypeAnswer, Content: "Theo tài liệu tỉnh…", Done: true, FinishReason: "stop"},
		}}}}
		engine := newTestEngine(t, model)
		engine.toolRegistry = agentRegistryForTest(t, "counting_tool")
		state := &types.AgentState{RoundSteps: failedSteps()}
		_, err := engine.executeLoop(context.Background(), state, "q", emptyMessages(), engine.buildToolsForLLM(), "sess", "msg")
		require.NoError(t, err)
		assert.Equal(t, "Theo tài liệu tỉnh…"+upstreamWarningBlock, state.FinalAnswer)
	})
	t.Run("working upstream adds nothing", func(t *testing.T) {
		engine := newTestEngine(t, &mockChat{})
		state := &types.AgentState{FinalAnswer: "x", RoundSteps: []types.AgentStep{{ToolCalls: []types.ToolCall{
			upstreamCall(agenttools.ToolSearchKnowledge, true, true, 1)}}}}
		engine.appendUpstreamWarning(context.Background(), state, "sess", "a1")
		assert.Equal(t, "x", state.FinalAnswer)
	})
	t.Run("code-written no-evidence answer adds nothing", func(t *testing.T) {
		engine := newTestEngine(t, &mockChat{})
		state := &types.AgentState{FinalAnswer: upstreamUngroundedAnswer, RoundSteps: failedSteps()}
		engine.appendUpstreamWarning(context.Background(), state, "sess", "a1")
		assert.Equal(t, upstreamUngroundedAnswer, state.FinalAnswer)
	})
}

func TestGroundingGateNamesTheUnreachableUpstream(t *testing.T) {
	req := types.WithGroundingRequired(context.Background())
	empty := []types.AgentStep{{ToolCalls: []types.ToolCall{upstreamCall(agenttools.ToolSearchKnowledge, true, false, 0)}}}
	marked := markUngrounded(req, empty)
	require.True(t, isUngrounded(marked))
	require.Equal(t, upstreamUngroundedAnswer, ungroundedAnswerFor(marked))
	require.NotContains(t, upstreamUngroundedAnswer, "không tìm thấy căn cứ")

	// a later, different search that worked does not hide the failed one
	noHits := func(c types.ToolCall) types.ToolCall { c.Result.Data["count"] = 0; return c }
	mixed := []types.AgentStep{{ToolCalls: []types.ToolCall{
		noHits(upstreamSearch("a", false)), noHits(upstreamSearch("b", true))}}}
	require.Equal(t, upstreamUngroundedAnswer, ungroundedAnswerFor(markUngrounded(req, mixed)))

	// a working upstream that found nothing keeps the usual sentence
	ok := []types.AgentStep{{ToolCalls: []types.ToolCall{upstreamCall(agenttools.ToolSearchKnowledge, true, true, 0)}}}
	require.Equal(t, ungroundedAnswer, ungroundedAnswerFor(markUngrounded(req, ok)))

	// the synthesis path uses the marked ctx too
	engine := newTestEngine(t, &mockChat{})
	state := &types.AgentState{RoundSteps: empty}
	require.NoError(t, engine.streamFinalAnswerToEventBus(req, "q", state, "sess", emptyMessages()))
	require.Equal(t, upstreamUngroundedAnswer, state.FinalAnswer)
}

func TestUpstreamRowsAsReferencesAndHistory(t *testing.T) {
	data := map[string]interface{}{"results": []map[string]interface{}{
		{"chunk_id": "c-local", "knowledge_id": "k-local", "content": "a", "score": 0.8},
		{"chunk_id": "tw-c-u1", "knowledge_id": "tw-k-u1", "knowledge_base_id": "tw-kb-up", "knowledge_title": "Luật Thuế",
			"content": "Điều 5. Thuế suất cũ", "score": 1.0, "chunk_index": 3,
			"origin": "upstream", "origin_label": "Kho pháp luật trung ương", "knowledge_base_name": "Luật",
			"legal_document_id": "12345", "legal_cite": "Điều 5", "source_url": "https://vbpl.vn/12345"},
	}}
	refs := chunkRowsAsReferences(data)
	require.Len(t, refs, 2)
	assert.Empty(t, refs[0].KnowledgeSource)
	assert.Nil(t, refs[0].Metadata)
	up := refs[1]
	assert.Equal(t, "tw-c-u1", up.ID)
	assert.Equal(t, "upstream", up.KnowledgeSource)
	assert.Equal(t, map[string]string{
		"origin": "upstream", "origin_label": "Kho pháp luật trung ương", "knowledge_base_name": "Luật",
		"legal_document_id": "12345", "legal_cite": "Điều 5", "source_url": "https://vbpl.vn/12345",
	}, up.Metadata)
	b, _ := json.Marshal(up)
	t.Logf("upstream reference: %s", b)

	steps := []types.AgentStep{{ToolCalls: []types.ToolCall{{Result: &types.ToolResult{Success: true, Data: data}}}}}
	assert.Equal(t, []string{"c-local"}, toolResultChunkIDs(steps), "no history lookup with upstream ids")
}

// A section read by số hiệu carries no id argument: the resolved upstream
// copy (Data["knowledge_id"]) keys it, so a failed attempt counts and a
// later successful read of that copy by its tw- id supersedes it.
func TestUpstreamAttemptsLeftGapByDocumentNumber(t *testing.T) {
	section := agenttools.ToolSearchDocumentSection
	byNumber := func(ok bool) types.ToolCall {
		c := upstreamRead(section, "document_number", "02/2011/QH13", ok)
		c.Args["section"] = "Điều 28"
		c.Result.Data["knowledge_id"] = "tw-0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
		return c
	}
	assert.True(t, upstreamAttemptsLeftGap([]types.AgentStep{{ToolCalls: []types.ToolCall{byNumber(false)}}}))
	assert.False(t, upstreamAttemptsLeftGap([]types.AgentStep{{ToolCalls: []types.ToolCall{byNumber(true)}}}))
	retried := upstreamRead(section, "knowledge_id", "TW-0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", true)
	assert.False(t, upstreamAttemptsLeftGap([]types.AgentStep{{ToolCalls: []types.ToolCall{byNumber(false), retried}}}))
}
