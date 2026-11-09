package session

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type guestUpstream struct {
	interfaces.FederationUpstream
	enabled bool
}

func (u guestUpstream) Enabled(context.Context) bool { return u.enabled }

// A province whose portal has no public base of its own: a Guest's turn is
// refused without an upstream and runs against the upstream alone with one.
func TestPublicLookupWithoutKnowledgeUsesUpstream(t *testing.T) {
	agent := enforcePublicLookupConfig(&types.CustomAgent{ID: types.BuiltinPublicLookupID})
	portal := context.WithValue(context.Background(), types.TenantInfoContextKey,
		&types.Tenant{ID: 10012, Kind: types.TenantKindPublicPortal})
	guest := types.WithCaller(portal, types.Caller{TenantID: 10012, UserID: "guest-1"})
	refused := func(h *Handler, ctx context.Context) {
		t.Helper()
		var appErr *errors.AppError
		require.True(t, stderrors.As(h.publicLookupWithoutKnowledge(ctx, agent), &appErr))
		require.Equal(t, errors.ErrPublicLookupUnavailable, appErr.Code)
	}

	refused(&Handler{knowledgebaseService: &publicKBListStub{}}, guest)
	refused(&Handler{knowledgebaseService: &publicKBListStub{}, upstream: guestUpstream{enabled: false}}, guest)
	require.NoError(t, (&Handler{knowledgebaseService: &publicKBListStub{}, upstream: guestUpstream{enabled: true}}).
		publicLookupWithoutKnowledge(guest, agent))
	// nothing wider: an API key, an anonymous caller or an MCP turn is still refused
	h := &Handler{knowledgebaseService: &publicKBListStub{}, upstream: guestUpstream{enabled: true}}
	refused(h, types.WithTenantAPIKeyScope(guest, types.TenantAPIKeyScope{KeyID: 1}))
	refused(h, portal)
	refused(h, types.WithNoUpstreamFanOut(guest))
	// a listing error stays a refusal
	refused(&Handler{knowledgebaseService: &publicKBListStub{err: stderrors.New("db down")}, upstream: guestUpstream{enabled: true}}, guest)
}
