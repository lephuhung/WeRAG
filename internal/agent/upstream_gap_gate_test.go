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

// emptyFailedSearch is a search_knowledge call that found nothing locally
// and could not reach the upstream.
func emptyFailedSearch(query string) types.ToolCall {
	c := upstreamSearch(query, false)
	c.Result.Data["count"] = 0
	c.Result.Data["upstream_unavailable"] = true
	c.Result.Output = "Không tìm thấy nội dung phù hợp"
	return c
}

// localRead is a successful read_document of a document of this server.
func localRead() types.ToolCall {
	return types.ToolCall{Name: agenttools.ToolReadDocument, Args: map[string]interface{}{"id": "k-cu-tru"},
		Result: &types.ToolResult{Success: true, Output: "Luật Cư trú … 1 kết quả khớp",
			Data: map[string]interface{}{"knowledge_id": "k-cu-tru"}}}
}

func legalStatusCall() types.ToolCall {
	return types.ToolCall{Name: "check_legal_status",
		Result: &types.ToolResult{Success: true, Output: "Luật Trợ giúp pháp lý: còn hiệu lực"}}
}

// transcriptSteps is the browser-test turn: four empty searches with the
// upstream down, a read of the only local document, two status checks.
func transcriptSteps() []types.AgentStep {
	return []types.AgentStep{
		{ToolCalls: []types.ToolCall{emptyFailedSearch("trợ giúp pháp lý hộ nghèo")}},
		{ToolCalls: []types.ToolCall{emptyFailedSearch("người được trợ giúp pháp lý")}},
		{ToolCalls: []types.ToolCall{emptyFailedSearch("Luật Trợ giúp pháp lý")}},
		{ToolCalls: []types.ToolCall{emptyFailedSearch("hộ nghèo")}},
		{ToolCalls: []types.ToolCall{localRead()}},
		{ToolCalls: []types.ToolCall{legalStatusCall(), legalStatusCall()}},
	}
}

const inventedAnswer = "Có. Theo **Điều 8** Luật Trợ giúp pháp lý số **67/2017/QH14**, người thuộc hộ nghèo được trợ giúp pháp lý."

func TestUpstreamGapUngrounded(t *testing.T) {
	assert.True(t, upstreamGapUngrounded(transcriptSteps()), "transcript")
	assert.True(t, hasEvidence(transcriptSteps()), "the local read is evidence for the old gate")

	withLocalHits := append(transcriptSteps(), types.AgentStep{ToolCalls: []types.ToolCall{func() types.ToolCall {
		c := emptyFailedSearch("trợ giúp pháp lý")
		c.Result.Data["count"] = 2
		return c
	}()}})
	assert.False(t, upstreamGapUngrounded(withLocalHits), "a search with local hits")

	upRead := upstreamRead(agenttools.ToolReadDocument, "id", "tw-k9", true)
	upRead.Result.Output = "Điều 7. Người được trợ giúp pháp lý …"
	assert.False(t, upstreamGapUngrounded(append(transcriptSteps(), types.AgentStep{ToolCalls: []types.ToolCall{upRead}})),
		"a later successful upstream read")

	noGap := []types.AgentStep{
		{ToolCalls: []types.ToolCall{func() types.ToolCall {
			c := upstreamSearch("hộ nghèo", true)
			c.Result.Data["count"] = 0
			return c
		}()}},
		{ToolCalls: []types.ToolCall{localRead()}},
	}
	assert.False(t, upstreamGapUngrounded(noGap), "no gap")
	assert.False(t, isUngrounded(markUngrounded(context.Background(), noGap)), "no gap, not required: untouched")

	marked := markUngrounded(context.Background(), transcriptSteps())
	require.True(t, isUngrounded(marked), "not grounding-required, still gated")
	assert.Equal(t, upstreamUngroundedAnswer, ungroundedAnswerFor(marked))
	rec := types.WithLegalRequestRecorded(context.Background(), "11/2017/QH14")
	assert.Equal(t, upstreamUngroundedAnswer+" Đã ghi nhận đề nghị bổ sung văn bản 11/2017/QH14 tới quản trị viên.",
		ungroundedAnswerFor(markUngrounded(rec, transcriptSteps())))
}

// webSearch is a successful web_search with n hits.
func webSearch(n int) types.ToolCall {
	return types.ToolCall{Name: agenttools.ToolWebSearch, Args: map[string]interface{}{"query": "trợ giúp pháp lý hộ nghèo"},
		Result: &types.ToolResult{Success: true, Output: "Web search results",
			Data: map[string]interface{}{"count": n}}}
}

func webFetch(output string) types.ToolCall {
	return types.ToolCall{Name: agenttools.ToolWebFetch,
		Result: &types.ToolResult{Success: true, Output: output, Data: map[string]interface{}{}}}
}

func TestUpstreamGapWebEvidence(t *testing.T) {
	with := func(c types.ToolCall) []types.AgentStep {
		return append(transcriptSteps(), types.AgentStep{ToolCalls: []types.ToolCall{c}})
	}
	assert.False(t, upstreamGapUngrounded(with(webSearch(3))), "web_search with hits lifts the gate")
	assert.True(t, upstreamGapUngrounded(with(webSearch(0))), "web_search without hits does not")
	assert.False(t, upstreamGapUngrounded(with(webFetch("Điều 7. Người được trợ giúp pháp lý …"))), "web_fetch with text lifts the gate")
	assert.True(t, upstreamGapUngrounded(with(webFetch("  "))), "empty web_fetch does not")
	failed := webSearch(3)
	failed.Result.Success = false
	assert.True(t, upstreamGapUngrounded(with(failed)), "a failed web_search does not")
	section := types.ToolCall{Name: agenttools.ToolSearchDocumentSection,
		Result: &types.ToolResult{Success: true, Output: "Điều 1 Luật Cư trú", Data: map[string]interface{}{}}}
	assert.True(t, upstreamGapUngrounded(with(section)), "a local section read does not")
	assert.True(t, upstreamGapUngrounded(transcriptSteps()), "transcript (local read only) still gated")
}

// collectTurn records the final-answer text and the tool results of an engine.
func collectTurn(engine *AgentEngine) (answer func() string, toolData func() []map[string]interface{}) {
	var mu sync.Mutex
	var b strings.Builder
	var data []map[string]interface{}
	engine.eventBus.On(event.EventAgentFinalAnswer, func(_ context.Context, evt event.Event) error {
		if d, ok := evt.Data.(event.AgentFinalAnswerData); ok {
			mu.Lock()
			b.WriteString(d.Content)
			mu.Unlock()
		}
		return nil
	})
	engine.eventBus.On(event.EventAgentToolResult, func(_ context.Context, evt event.Event) error {
		if d, ok := evt.Data.(event.AgentToolResultData); ok {
			mu.Lock()
			data = append(data, d.Data)
			mu.Unlock()
		}
		return nil
	})
	return func() string { mu.Lock(); defer mu.Unlock(); return b.String() },
		func() []map[string]interface{} { mu.Lock(); defer mu.Unlock(); return data }
}

func TestUpstreamGapGateOnNaturalStop(t *testing.T) {
	t.Run("transcript: fixed sentence, no model text, no warning", func(t *testing.T) {
		model := &scriptedChat{id: "gap", replies: []*types.ChatResponse{
			{Content: inventedAnswer, FinishReason: "stop"},
		}}
		engine := newTestEngine(t, model)
		engine.toolRegistry = agentRegistryForTest(t, "counting_tool")
		streamed, _ := collectTurn(engine)
		state := &types.AgentState{RoundSteps: transcriptSteps()}
		_, err := engine.executeLoop(context.Background(), state, "Người thuộc hộ nghèo có được trợ giúp pháp lý không? Căn cứ điều nào?",
			emptyMessages(), engine.buildToolsForLLM(), "sess", "msg")
		require.NoError(t, err)
		assert.Equal(t, upstreamUngroundedAnswer, state.FinalAnswer)
		assert.Equal(t, upstreamUngroundedAnswer, streamed())
		assert.NotContains(t, streamed(), "Điều 8")
		assert.NotContains(t, streamed(), agenttools.UpstreamUnavailableWarning)
		require.Len(t, model.opts, 1)
	})
	t.Run("gap + local hits: answer + warning as today", func(t *testing.T) {
		model := &mockChat{responses: []mockResponse{{chunks: []types.StreamResponse{
			{ResponseType: types.ResponseTypeAnswer, Content: "Theo tài liệu tỉnh…", Done: true, FinishReason: "stop"},
		}}}}
		engine := newTestEngine(t, model)
		engine.toolRegistry = agentRegistryForTest(t, "counting_tool")
		steps := append(transcriptSteps(), types.AgentStep{ToolCalls: []types.ToolCall{upstreamSearch("hộ nghèo", false)}})
		state := &types.AgentState{RoundSteps: steps}
		_, err := engine.executeLoop(context.Background(), state, "q", emptyMessages(), engine.buildToolsForLLM(), "sess", "msg")
		require.NoError(t, err)
		assert.Equal(t, "Theo tài liệu tỉnh…"+upstreamWarningBlock, state.FinalAnswer)
	})
	t.Run("gap + empty knowledge searches + web hits: answer + warning", func(t *testing.T) {
		model := &mockChat{responses: []mockResponse{{chunks: []types.StreamResponse{
			{ResponseType: types.ResponseTypeAnswer, Content: "Theo kết quả tìm kiếm web…", Done: true, FinishReason: "stop"},
		}}}}
		engine := newTestEngine(t, model)
		engine.toolRegistry = agentRegistryForTest(t, "counting_tool")
		steps := append(transcriptSteps(), types.AgentStep{ToolCalls: []types.ToolCall{webSearch(4)}})
		state := &types.AgentState{RoundSteps: steps}
		_, err := engine.executeLoop(context.Background(), state, "q", emptyMessages(), engine.buildToolsForLLM(), "sess", "msg")
		require.NoError(t, err)
		assert.Equal(t, "Theo kết quả tìm kiếm web…"+upstreamWarningBlock, state.FinalAnswer)
	})
	t.Run("gap + web search without hits: fixed sentence", func(t *testing.T) {
		model := &scriptedChat{id: "gap-web0", replies: []*types.ChatResponse{
			{Content: inventedAnswer, FinishReason: "stop"},
		}}
		engine := newTestEngine(t, model)
		engine.toolRegistry = agentRegistryForTest(t, "counting_tool")
		steps := append(transcriptSteps(), types.AgentStep{ToolCalls: []types.ToolCall{webSearch(0)}})
		state := &types.AgentState{RoundSteps: steps}
		_, err := engine.executeLoop(context.Background(), state, "q", emptyMessages(), engine.buildToolsForLLM(), "sess", "msg")
		require.NoError(t, err)
		assert.Equal(t, upstreamUngroundedAnswer, state.FinalAnswer)
	})
	t.Run("a card tool call goes ahead and its card is emitted", func(t *testing.T) {
		call := types.LLMToolCall{ID: "c1", Type: "function",
			Function: types.FunctionCall{Name: "card_tool", Arguments: "{}"}}
		model := &scriptedChat{id: "gap-card", replies: []*types.ChatResponse{
			{ToolCalls: []types.LLMToolCall{call}, FinishReason: "tool_calls"},
			{Content: "Bạn chọn văn bản nào? Theo Điều 8 …", FinishReason: "stop"},
		}}
		engine := newTestEngine(t, model)
		registry := agenttools.NewToolRegistry()
		registry.RegisterTool(&cardTool{BaseTool: agenttools.NewBaseTool("card_tool", "test", json.RawMessage(`{"type":"object"}`))})
		engine.toolRegistry = registry
		streamed, toolData := collectTurn(engine)
		state := &types.AgentState{RoundSteps: transcriptSteps()}
		_, err := engine.executeLoop(context.Background(), state, "q", emptyMessages(), engine.buildToolsForLLM(), "sess", "msg")
		require.NoError(t, err)
		var cards int
		for _, d := range toolData() {
			if d["display_type"] == agenttools.LegalCandidatesType {
				cards++
			}
		}
		assert.Equal(t, 1, cards, "the card reached the client")
		assert.Equal(t, upstreamUngroundedAnswer, state.FinalAnswer)
		assert.NotContains(t, streamed(), "Điều 8")
	})
}

func TestUpstreamGapGateOnSynthesis(t *testing.T) {
	engine := newTestEngine(t, &mockChat{})
	streamed, _ := collectTurn(engine)
	state := &types.AgentState{RoundSteps: transcriptSteps()}
	require.NoError(t, engine.streamFinalAnswerToEventBus(context.Background(), "q", state, "sess", emptyMessages()))
	assert.Equal(t, upstreamUngroundedAnswer, state.FinalAnswer)
	assert.Equal(t, upstreamUngroundedAnswer, streamed(), "no model call, no warning")
}

// cardTool returns a code-built choice card (legal_candidates).
type cardTool struct{ agenttools.BaseTool }

func (t *cardTool) Execute(context.Context, json.RawMessage) (*types.ToolResult, error) {
	return &types.ToolResult{Success: true, Output: "candidates",
		Data: map[string]interface{}{"display_type": agenttools.LegalCandidatesType, "candidates": []interface{}{"53/2022/NĐ-CP"}}}, nil
}
