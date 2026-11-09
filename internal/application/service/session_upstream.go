package service

// Federated search on the quick-answer path (block C2 of
// docs/plans/2026-11-09-multi-server-federation-plan.md): the session side
// decides whether a turn asks the upstream (central) server and appends the
// fixed "upstream unavailable" warning to the answer; the search itself is
// chat_pipeline/search_upstream.go.

import (
	"context"
	"strings"
	"sync"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// SetFederationUpstream gives the quick-answer path the federation client
// (province side); nil = never ask an upstream.
func (s *sessionService) SetFederationUpstream(up interfaces.FederationUpstream) {
	s.upstream = up
}

// upstreamCoversTurn reports whether this turn asks the upstream: its
// scope covers the platform public bases as a class (coversPlatformPublicClass,
// the same rule as the assistant path) and an upstream is configured. It
// must run before resolveKnowledgeBases rewrites the request.
func (s *sessionService) upstreamCoversTurn(ctx context.Context, req *types.QARequest) bool {
	return s.upstream != nil && coversPlatformPublicClass(ctx, req) && s.upstream.Enabled(ctx)
}

// upstreamWarningBus appends tools.UpstreamUnavailableWarningBlock to the
// quick answer when the turn's upstream search failed: it collects each
// final-answer stream and, when the stream ends, emits the block on the
// same answer id before the terminal event, so the stream, the stored
// message and the history carry it exactly once (as legalHistoryBus does
// for the amendment history). Fallback answers pass as is: the no-evidence
// reply of such a turn says it in its own words.
type upstreamWarningBus struct {
	types.EventBusInterface
	unavailable func() bool

	mu      sync.Mutex
	answers map[string]*strings.Builder
}

func newUpstreamWarningBus(inner types.EventBusInterface, unavailable func() bool) types.EventBusInterface {
	if inner == nil || unavailable == nil {
		return inner
	}
	return &upstreamWarningBus{EventBusInterface: inner, unavailable: unavailable, answers: map[string]*strings.Builder{}}
}

func (b *upstreamWarningBus) Emit(ctx context.Context, evt types.Event) error {
	data, ok := evt.Data.(event.AgentFinalAnswerData)
	if evt.Type != types.EventType(event.EventAgentFinalAnswer) || !ok || data.IsFallback {
		return b.EventBusInterface.Emit(ctx, evt)
	}
	b.mu.Lock()
	acc := b.answers[evt.ID]
	if acc == nil {
		acc = &strings.Builder{}
		b.answers[evt.ID] = acc
	}
	acc.WriteString(data.Content)
	answer := acc.String()
	if data.Done {
		delete(b.answers, evt.ID)
	}
	b.mu.Unlock()
	if !data.Done || strings.TrimSpace(answer) == "" || ctx.Err() != nil ||
		strings.Contains(answer, tools.UpstreamUnavailableWarning) || !b.unavailable() {
		return b.EventBusInterface.Emit(ctx, evt)
	}
	logger.Infof(ctx, "[KnowledgeQA] Appending the upstream-unavailable warning")
	emit := func(d event.AgentFinalAnswerData) {
		e := evt
		e.Data = d
		_ = b.EventBusInterface.Emit(ctx, e)
	}
	if data.Content != "" {
		emit(event.AgentFinalAnswerData{Content: data.Content})
	}
	emit(event.AgentFinalAnswerData{Content: tools.UpstreamUnavailableWarningBlock})
	data.Content = ""
	e := evt
	e.Data = data
	return b.EventBusInterface.Emit(ctx, e)
}
