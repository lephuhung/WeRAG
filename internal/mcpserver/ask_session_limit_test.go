package mcpserver

import (
	"context"
	"strings"
	"testing"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/types"
)

type cappedGuard struct{ err error }

func (g cappedGuard) CheckTurn(context.Context, uint64, string, string, types.SessionCapMode) (*types.UsageTurnGrant, error) {
	return nil, g.err
}
func (g cappedGuard) Entitlement(context.Context, uint64, string) (*types.UsageEntitlement, error) {
	return nil, nil
}
func (g cappedGuard) Enforced(context.Context) bool { return true }
func (g cappedGuard) CheckMCPCall(context.Context, uint64, string) (*types.UsageMCPGrant, error) {
	return &types.UsageMCPGrant{Multiplier: 1}, nil
}
func (g cappedGuard) MCPTokenMultiplier(context.Context) int64 { return 1 }
func (g cappedGuard) PreviewSession(
	context.Context, uint64, string, string, types.SessionCapMode,
) (*types.UsageSessionPreview, error) {
	return &types.UsageSessionPreview{}, nil
}

// A used-up session tells the MCP client to start a new one: there is no
// button to press, so the error says to call ask without session_id.
func TestAskSessionLimitTellsClientToStartANewSession(t *testing.T) {
	denial := apperrors.NewTooManyRequestsError("session limit reached: 15 questions per session").
		WithDetails(types.UsageDenial{Reason: types.UsageDenialSessionLimit, SessionID: "s1"})
	s := &Server{usageGuard: cappedGuard{err: denial}}
	_, _, err := s.runQA(context.Background(), &types.Session{ID: "s1", TenantID: 1}, nil, "q", nil)
	if err == nil || !strings.Contains(err.Error(), "without session_id") {
		t.Fatalf("want a new-session hint, got %v", err)
	}

	other := apperrors.NewTooManyRequestsError("usage limit reached").
		WithDetails(types.UsageDenial{Reason: types.UsageDenialLimit})
	s = &Server{usageGuard: cappedGuard{err: other}}
	_, _, err = s.runQA(context.Background(), &types.Session{ID: "s1", TenantID: 1}, nil, "q", nil)
	if err == nil || strings.Contains(err.Error(), "session_id") {
		t.Fatalf("other refusals keep their own message, got %v", err)
	}
}

type grantingGuard struct {
	cappedGuard
	grant *types.UsageTurnGrant
}

func (g grantingGuard) CheckTurn(context.Context, uint64, string, string, types.SessionCapMode) (*types.UsageTurnGrant, error) {
	return g.grant, nil
}

// usageSavingMessages records whether the turn's tokens were still held
// when its assistant message was saved with usage.
type usageSavingMessages struct {
	lastMessageService
	tokens         *int
	heldAtSave     bool
	savedWithUsage bool
}

func (m *usageSavingMessages) UpdateMessage(ctx context.Context, msg *types.Message) error {
	if msg.Usage != nil {
		m.savedWithUsage = true
		m.heldAtSave = *m.tokens == 0
	}
	return m.lastMessageService.UpdateMessage(ctx, msg)
}

// ask runs its turn synchronously: the place held for the turn's tokens is
// released when runQA returns, after the usage was saved.
func TestAskReleasesTheTokensAtTheTurnEnd(t *testing.T) {
	tokens := 0
	messages := &usageSavingMessages{tokens: &tokens}
	s := &Server{
		usageGuard:     grantingGuard{grant: &types.UsageTurnGrant{ReleaseTokens: func() { tokens++ }}},
		messageService: messages,
		sessionService: &scriptedSessionService{events: []event.Event{{Type: event.EventAgentFinalAnswer,
			Data: event.AgentFinalAnswerData{Content: "ok", Done: true, Usage: &types.TokenUsage{TotalTokens: 10}}}}},
	}
	if _, _, err := s.runQA(context.Background(), &types.Session{ID: "s1", TenantID: 1}, &types.CustomAgent{}, "q", nil); err != nil {
		t.Fatalf("runQA: %v", err)
	}
	if !messages.savedWithUsage || !messages.heldAtSave || tokens != 1 {
		t.Fatalf("saved with usage %v, held at save %v, released %d", messages.savedWithUsage, messages.heldAtSave, tokens)
	}
}
