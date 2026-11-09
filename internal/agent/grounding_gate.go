package agent

import (
	"context"
	"strings"

	agenttools "github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/models/chat"
	"github.com/Tencent/WeKnora/internal/types"
)

// A turn marked types.WithGroundingRequired (a question the open document
// does not answer) may not be answered from the model's memory. The
// grounding guidance in the system prompt asks for that already, and Qwen
// ignored it: "iPhone 18 Pro" came back as "not released yet, the latest
// is iPhone 15" with no tool call. So until a tool has returned evidence,
// a round is not streamed: a tool call goes ahead as usual, a plain answer
// is replaced by ungroundedAnswer.

// ungroundedAnswer is what the user gets instead of an answer from memory.
const ungroundedAnswer = "Tôi không tìm thấy căn cứ cho câu hỏi này trong kho tri thức, " +
	"nên không trả lời theo hiểu biết riêng của mô hình (có thể đã cũ hoặc sai). " +
	"Bạn có thể bổ sung tài liệu liên quan vào kho tri thức hoặc nêu rõ số hiệu văn bản cần tra " +
	"để hệ thống ghi nhận đề nghị bổ sung."

// upstreamUngroundedAnswer replaces ungroundedAnswer when the turn found
// no evidence AND an attempt to reach the upstream (central) legal store
// failed without a successful retry (upstreamAttemptsLeftGap): "nothing found" would then be a false statement about the
// law.
const upstreamUngroundedAnswer = agenttools.UpstreamUngroundedAnswer

// ungroundedAnswerFor is ungroundedAnswer (upstreamUngroundedAnswer when
// the round's ctx was marked with an unreachable upstream), plus a note
// when the turn recorded a request to add the document it names
// (types.WithLegalRequestRecorded).
func ungroundedAnswerFor(ctx context.Context) string {
	answer := ungroundedAnswer
	if st, _ := ctx.Value(ungroundedKey{}).(ungroundedState); st.upstreamDown {
		answer = upstreamUngroundedAnswer
	}
	if number := types.LegalRequestRecordedFromContext(ctx); number != "" {
		return answer + " Đã ghi nhận đề nghị bổ sung văn bản " + number + " tới quản trị viên."
	}
	return answer
}

// isUngroundedAnswer reports a code-written "no evidence" answer (either
// sentence): notices for the model's own text are not added to it.
func isUngroundedAnswer(answer string) bool {
	return strings.HasPrefix(answer, ungroundedAnswer) || strings.HasPrefix(answer, upstreamUngroundedAnswer)
}

// countedEvidenceTools report their hits in Data["count"].
var countedEvidenceTools = map[string]bool{
	agenttools.ToolSearchKnowledge: true,
	agenttools.ToolWebSearch:       true,
}

// readerEvidenceTools return source text whenever they succeed.
var readerEvidenceTools = map[string]bool{
	agenttools.ToolReadDocument:          true,
	agenttools.ToolSearchDocumentSection: true,
	agenttools.ToolQueryKnowledgeGraph:   true,
	agenttools.ToolWebFetch:              true,
}

type ungroundedKey struct{}

// ungroundedState is the value under ungroundedKey.
type ungroundedState struct {
	// upstreamDown: an upstream attempt of the turn failed and was not
	// superseded (upstreamAttemptsLeftGap).
	upstreamDown bool
}

// markUngrounded flags the round's ctx when no plain answer of the model
// may be shown yet: the turn needs grounding and no tool has returned
// evidence, or the upstream (central) legal store was unreachable and the
// turn has found nothing in the knowledge bases (upstreamGapUngrounded).
func markUngrounded(ctx context.Context, steps []types.AgentStep) context.Context {
	required := types.GroundingRequiredFromContext(ctx) && !hasEvidence(steps)
	gap := upstreamGapUngrounded(steps)
	if !required && !gap {
		return ctx
	}
	// a format check of the open document is answered from its tool's
	// report, not from the knowledge base (see format_intent.go)
	if isFormatCheckRequest(types.UserQueryFromContext(ctx)) {
		return ctx
	}
	return context.WithValue(ctx, ungroundedKey{}, ungroundedState{upstreamDown: gap || upstreamAttemptsLeftGap(steps)})
}

// upstreamGapUngrounded: the upstream (central) legal store could not be
// reached (upstreamAttemptsLeftGap), no search_knowledge call of the turn
// returned a hit, no upstream read succeeded and the web (when the user
// enabled it) gave nothing: a web_search with hits or a web_fetch with
// text lifts the gate like a knowledge hit (the answer then carries the
// outage warning, as any gap turn does). A national-law question
// on a provincial server then has nothing to rest on, whether or not the
// turn was marked grounding-required, and a successful read of an
// unrelated LOCAL document does not change that: Qwen read the only local
// law (Luật Cư trú) after four empty searches and cited an invented
// "Điều 8 Luật 67/2017/QH14" (federation browser test, 2026-11). Tool
// calls go on as usual; only a plain answer is replaced (ungroundedRound,
// synthesizeFinalAnswer). Cards are tool results, shown either way.
func upstreamGapUngrounded(steps []types.AgentStep) bool {
	if !upstreamAttemptsLeftGap(steps) {
		return false
	}
	for _, s := range steps {
		for _, tc := range s.ToolCalls {
			r := tc.Result
			if r == nil || !r.Success {
				continue
			}
			name := tc.ExecutionName()
			if (name == agenttools.ToolSearchKnowledge || name == agenttools.ToolWebSearch) && evidenceCount(r.Data) > 0 {
				return false
			}
			if name == agenttools.ToolWebFetch && strings.TrimSpace(r.Output) != "" {
				return false
			}
			if readerEvidenceTools[name] && strings.TrimSpace(r.Output) != "" && upstreamAnswered(r.Data) {
				return false
			}
		}
	}
	return true
}

// upstreamAnswered: the result came from the upstream (Data["upstream"]
// asked and ok).
func upstreamAnswered(data map[string]interface{}) bool {
	st, _ := data["upstream"].(map[string]interface{})
	asked, _ := st["asked"].(bool)
	ok, _ := st["ok"].(bool)
	return asked && ok
}

func isUngrounded(ctx context.Context) bool {
	_, ok := ctx.Value(ungroundedKey{}).(ungroundedState)
	return ok
}

// hasEvidence reports whether a tool of this turn returned source content.
func hasEvidence(steps []types.AgentStep) bool {
	for _, s := range steps {
		for _, tc := range s.ToolCalls {
			r := tc.Result
			if r == nil || !r.Success {
				continue
			}
			name := tc.ExecutionName()
			if countedEvidenceTools[name] && evidenceCount(r.Data) > 0 {
				return true
			}
			if readerEvidenceTools[name] && strings.TrimSpace(r.Output) != "" {
				return true
			}
		}
	}
	return false
}

func evidenceCount(data map[string]interface{}) int {
	switch n := data["count"].(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

// ungroundedRound runs the round without streaming: tool calls are kept
// (shown as pending, as a streamed round does), a plain answer becomes
// ungroundedAnswer. analyzeResponse emits that content, since it was not
// streamed.
func (e *AgentEngine) ungroundedRound(
	ctx context.Context, messages []chat.Message, opts *chat.ChatOptions, iteration int, sessionID string,
) (*types.ChatResponse, error) {
	messages = e.modelContext.EncodeMessages(messages)
	reportModelContextLeaks(ctx, "Agent", e.modelContext, messages)
	callCtx := types.WithLLMCallMetadata(ctx, "agent_round_ungrounded", chat.PromptPrefixFingerprint(messages, opts))
	resp, err := e.roundChat(callCtx, messages, opts)
	if err != nil {
		return nil, err
	}
	if len(resp.ToolCalls) > 0 {
		resp.Content = ""
		e.emitForcedToolCalls(ctx, resp.ToolCalls, iteration, sessionID)
		return resp, nil
	}
	logger.Warnf(ctx, "[Agent][Grounding] Round %d answered without evidence (%d chars); replaced",
		iteration+1, len(resp.Content))
	resp.Content = ungroundedAnswerFor(ctx)
	resp.ReasoningContent = ""
	resp.AnswerStreamed = false
	resp.AnswerEventID = ""
	return resp, nil
}
