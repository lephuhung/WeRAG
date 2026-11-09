package agent

import (
	"context"
	"strings"

	agenttools "github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// When the upstream (central) legal store could not be reached, an answer
// rests on this server's documents only. The model is not trusted to say so
// (prompt rules are ignored), so code appends a fixed warning, the same way
// the amendment history and the wiki caveat are appended: on the answer's
// own event, so the stream, the stored message and the history carry it
// exactly once. The fact is read from the turn's own tool results
// (Data["upstream"], set by search_knowledge, read_document and
// search_document_section), so a regenerated answer computes it afresh
// from its own turn and never inherits it.

// upstreamWarningBlock is what is appended to the answer.
const upstreamWarningBlock = "\n\n---\n_" + agenttools.UpstreamUnavailableWarning + "_\n"

// upstreamAttemptsLeftGap reports whether part of the turn's evidence may
// have been gathered without the upstream (central) legal store. It is
// conservative:
//   - search attempts (search_knowledge): ANY failed attempt counts, unless a
//     later attempt with the same effective query and mode succeeded (a
//     successful retry supersedes the failed one). A later success of a
//     different search does not: the failed one's local-only rows may still
//     be what the answer rests on. The key is the result's own "query" (the
//     effective query, after the abbreviation gate) and "requested_mode"
//     (else "mode");
//   - read attempts (read_document, search_document_section): the last
//     attempt per document decides; a failed read of a document that was
//     later read successfully does not count, one never retried does. The
//     document is the call's id / knowledge_id argument (normalized), else
//     the result's knowledge_id.
//
// Calls without Data["upstream"], or that did not ask the upstream, are
// ignored; a turn that never asked it reports false. The warning and the
// grounding gate's "central store unreachable" sentence both use it.
func upstreamAttemptsLeftGap(steps []types.AgentStep) bool {
	var failedSearches []string
	readOK := map[string]bool{}
	for _, step := range steps {
		for _, call := range step.ToolCalls {
			if call.Result == nil {
				continue
			}
			st, isMap := call.Result.Data["upstream"].(map[string]interface{})
			if !isMap {
				continue
			}
			if asked, _ := st["asked"].(bool); !asked {
				continue
			}
			ok, _ := st["ok"].(bool)
			if call.ExecutionName() == agenttools.ToolSearchKnowledge {
				key := upstreamSearchKey(call.Result.Data)
				if !ok {
					failedSearches = append(failedSearches, key)
					continue
				}
				kept := failedSearches[:0]
				for _, k := range failedSearches {
					if k != key {
						kept = append(kept, k)
					}
				}
				failedSearches = kept
				continue
			}
			readOK[upstreamReadKey(call)] = ok
		}
	}
	if len(failedSearches) > 0 {
		return true
	}
	for _, ok := range readOK {
		if !ok {
			return true
		}
	}
	return false
}

// upstreamSearchKey is the effective query and mode of a search result.
func upstreamSearchKey(data map[string]interface{}) string {
	query, _ := data["query"].(string)
	mode, _ := data["requested_mode"].(string)
	if mode == "" {
		mode, _ = data["mode"].(string)
	}
	return strings.TrimSpace(mode) + "\x00" + strings.TrimSpace(query)
}

// upstreamReadKey is the document a read attempt targeted.
func upstreamReadKey(call types.ToolCall) string {
	args := call.ExecutionArgs()
	for _, k := range []string{"id", "knowledge_id"} {
		if v, _ := args[k].(string); strings.TrimSpace(v) != "" {
			if id, ok := agenttools.NormalizeUpstreamID(v); ok {
				return id
			}
			return strings.TrimSpace(v)
		}
	}
	id, _ := call.Result.Data["knowledge_id"].(string)
	return id
}

// appendUpstreamWarning appends the warning when part of the turn's
// evidence may lack the upstream (upstreamAttemptsLeftGap). The code-written "no
// evidence" answers say it in their own words and get none.
func (e *AgentEngine) appendUpstreamWarning(ctx context.Context, state *types.AgentState, sessionID, answerID string) {
	if e.eventBus == nil || answerID == "" || state == nil || strings.TrimSpace(state.FinalAnswer) == "" ||
		isUngroundedAnswer(state.FinalAnswer) || strings.Contains(state.FinalAnswer, agenttools.UpstreamUnavailableWarning) {
		return
	}
	if !upstreamAttemptsLeftGap(state.RoundSteps) {
		return
	}
	logger.Infof(ctx, "[Agent] Appending the upstream-unavailable warning")
	_ = e.eventBus.Emit(ctx, event.Event{
		ID:        answerID,
		Type:      event.EventAgentFinalAnswer,
		SessionID: sessionID,
		Data:      event.AgentFinalAnswerData{Content: upstreamWarningBlock},
	})
	state.FinalAnswer += upstreamWarningBlock
}
