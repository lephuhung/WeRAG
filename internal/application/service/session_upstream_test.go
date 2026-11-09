package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/types"
)

func finalContents(events []types.Event) (string, int) {
	var b strings.Builder
	done := 0
	for _, e := range events {
		d, ok := e.Data.(event.AgentFinalAnswerData)
		if !ok {
			continue
		}
		b.WriteString(d.Content)
		if d.Done {
			done++
		}
	}
	return b.String(), done
}

// An answer of a turn whose upstream search failed gets the fixed warning
// once, after the amendment history, before the terminal event; the stored
// message (built from the same events) carries it the same way.
func TestUpstreamWarningAppendedOnceAfterHistory(t *testing.T) {
	inner := &recordBus{}
	cm := &types.ChatManage{PipelineState: types.PipelineState{Upstream: &types.UpstreamTurn{Asked: true, Unavailable: true}}}
	bus := newUpstreamWarningBus(inner, cm.UpstreamUnavailable)
	bus = newLegalHistoryBus(bus, func(context.Context, []string, string) string {
		return "\n\n---\n**Lịch sử sửa đổi**\n- x"
	}, func() []string { return nil })

	_ = bus.Emit(context.Background(), answerEvent("Thuế suất là ", false))
	_ = bus.Emit(context.Background(), answerEvent("10%.", true))
	text, done := finalContents(inner.events)
	assert.Equal(t, 1, done)
	assert.Equal(t, 1, strings.Count(text, tools.UpstreamUnavailableWarning))
	assert.Less(t, strings.Index(text, "Lịch sử sửa đổi"), strings.Index(text, tools.UpstreamUnavailableWarning))
	assert.True(t, strings.HasSuffix(text, tools.UpstreamUnavailableWarningBlock))
	last := inner.events[len(inner.events)-1].Data.(event.AgentFinalAnswerData)
	assert.True(t, last.Done)
	assert.Empty(t, last.Content)

	// a working upstream: nothing appended; a fallback answer: passes as is
	inner = &recordBus{}
	ok := &types.ChatManage{PipelineState: types.PipelineState{Upstream: &types.UpstreamTurn{Asked: true, OK: true}}}
	bus = newUpstreamWarningBus(inner, ok.UpstreamUnavailable)
	_ = bus.Emit(context.Background(), answerEvent("Có.", true))
	text, _ = finalContents(inner.events)
	assert.Equal(t, "Có.", text)

	inner = &recordBus{}
	bus = newUpstreamWarningBus(inner, cm.UpstreamUnavailable)
	fallback := answerEvent(tools.UpstreamUngroundedAnswer, true)
	fallback.Data = event.AgentFinalAnswerData{Content: tools.UpstreamUngroundedAnswer, Done: true, IsFallback: true}
	_ = bus.Emit(context.Background(), fallback)
	text, _ = finalContents(inner.events)
	assert.Equal(t, tools.UpstreamUngroundedAnswer, text)
}

// No evidence and an unreachable upstream: the fixed reply says the central
// store could not be reached, whatever the agent's fallback strategy.
func TestFallbackWithUnavailableUpstream(t *testing.T) {
	s := &sessionService{}
	for _, strategy := range []types.FallbackStrategy{types.FallbackStrategyFixed, types.FallbackStrategyModel} {
		inner := &recordBus{}
		cm := &types.ChatManage{
			PipelineRequest: types.PipelineRequest{FallbackStrategy: strategy, FallbackResponse: "Xin lỗi.", FallbackPrompt: "p"},
			PipelineState:   types.PipelineState{Upstream: &types.UpstreamTurn{Asked: true, Unavailable: true}},
			PipelineContext: types.PipelineContext{EventBus: inner},
		}
		s.handleFallbackResponse(context.Background(), cm)
		text, done := finalContents(inner.events)
		assert.Equal(t, tools.UpstreamUngroundedAnswer, text, strategy)
		assert.Equal(t, 1, done)
		assert.NotContains(t, text, "không tìm thấy căn cứ")
	}
	// a reachable upstream keeps the configured reply
	inner := &recordBus{}
	cm := &types.ChatManage{
		PipelineRequest: types.PipelineRequest{FallbackStrategy: types.FallbackStrategyFixed, FallbackResponse: "Xin lỗi."},
		PipelineState:   types.PipelineState{Upstream: &types.UpstreamTurn{Asked: true, OK: true}},
		PipelineContext: types.PipelineContext{EventBus: inner},
	}
	s.handleFallbackResponse(context.Background(), cm)
	text, _ := finalContents(inner.events)
	assert.Equal(t, "Xin lỗi.", text)
}

// The upstream rows' ids never reach the amendment-history lookup.
func TestMergedChunkIDsSkipUpstream(t *testing.T) {
	cm := &types.ChatManage{PipelineState: types.PipelineState{MergeResult: []*types.SearchResult{
		{ID: "c1"}, {ID: "tw-c2"}, {ID: "c1"},
	}}}
	assert.Equal(t, []string{"c1"}, mergedChunkIDs(cm)())
}

// A Guest's turn in the portal of a province with no public base of its
// own: refused without an upstream, read from the upstream alone with one.
func TestResolveKnowledgeBasesPortalUpstreamOnly(t *testing.T) {
	agent := &types.CustomAgent{Config: types.CustomAgentConfig{
		AgentMode: types.AgentModeSmartReasoning, KBSelectionMode: types.KBSelectionModePublic,
		AllowedTools: []string{"search_knowledge"},
	}}
	portal := context.WithValue(context.Background(), types.TenantInfoContextKey,
		&types.Tenant{ID: 10012, Kind: types.TenantKindPublicPortal})
	guest := types.WithCaller(portal, types.Caller{TenantID: 10012, UserID: "guest-1"})
	session := &types.Session{TenantID: 10012}

	svc := &sessionService{knowledgeBaseService: failingKBList{}}
	_, _, err := svc.resolveKnowledgeBases(guest, &types.QARequest{Session: session, CustomAgent: agent})
	var appErr *apperrors.AppError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, apperrors.ErrPublicLookupUnavailable, appErr.Code)

	svc.SetFederationUpstream(enabledUpstream{})
	kbIDs, _, err := svc.resolveKnowledgeBases(guest, &types.QARequest{Session: session, CustomAgent: agent})
	require.NoError(t, err)
	assert.Empty(t, kbIDs)
	assert.True(t, svc.upstreamCoversTurn(guest, &types.QARequest{Session: session, CustomAgent: agent}))

	// a caller who may not read public bases (anonymous) is still refused,
	// and so is an MCP turn (never forwarded upstream)
	_, _, err = svc.resolveKnowledgeBases(portal, &types.QARequest{Session: session, CustomAgent: agent})
	require.ErrorAs(t, err, &appErr)
	_, _, err = svc.resolveKnowledgeBases(types.WithNoUpstreamFanOut(guest), &types.QARequest{Session: session, CustomAgent: agent})
	require.ErrorAs(t, err, &appErr)
	// a listing error stays an error
	svc = &sessionService{knowledgeBaseService: failingKBList{err: assert.AnError}, upstream: enabledUpstream{}}
	_, _, err = svc.resolveKnowledgeBases(guest, &types.QARequest{Session: session, CustomAgent: agent})
	require.Error(t, err)
}

// Upstream citations ("tw-" ids) are not looked up as local KBs on history
// load: a reader of public bases keeps them, an API-key caller does not.
func TestHistoryKeepsUpstreamCitationsForReaders(t *testing.T) {
	grants, _ := restrictedReadFixture()
	svc := &messageService{kbAccessGrantService: grants, knowService: &citationKnowledgeService{}}
	load := func(ctx context.Context) []string {
		messages := []*types.Message{{Role: "assistant", KnowledgeReferences: types.References{
			{ID: "c-t", KnowledgeBaseID: "kb-t"},
			{ID: "tw-c-u1", KnowledgeID: "tw-k-u1", KnowledgeBaseID: "tw-kb-central", KnowledgeSource: "upstream"},
		}}}
		svc.hideUnreadableReferences(ctx, messages)
		ids := []string{}
		for _, ref := range messages[0].KnowledgeReferences {
			ids = append(ids, ref.ID)
		}
		return ids
	}
	ctx := restrictedMemberCtx()
	require.Equal(t, []string{"c-t", "tw-c-u1"}, load(ctx))
	keyCtx := types.WithTenantAPIKeyScope(ctx, types.TenantAPIKeyScope{KeyID: 1})
	require.NotContains(t, load(keyCtx), "tw-c-u1")
}
