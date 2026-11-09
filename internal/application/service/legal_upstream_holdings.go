package service

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// LegalUpstreamHoldings answers "does the upstream (central) server hold
// the full text of this catalogue document" from the holdings snapshot the
// catalogue sync copies down (legal_upstream_holdings). Only documents
// copied from the upstream (origin upstream) count, and only while an
// upstream is configured: without one the text cannot be read, and a
// standalone server never queries the table. A nil *LegalUpstreamHoldings
// holds nothing.
type LegalUpstreamHoldings struct {
	repo     interfaces.LegalCatalogRepository
	upstream interfaces.FederationUpstream
}

// NewLegalUpstreamHoldings creates the holdings reader.
func NewLegalUpstreamHoldings(
	repo interfaces.LegalCatalogRepository, upstream interfaces.FederationUpstream,
) *LegalUpstreamHoldings {
	return &LegalUpstreamHoldings{repo: repo, upstream: upstream}
}

// Active reports whether upstream holdings can count at all (an upstream
// is configured).
func (h *LegalUpstreamHoldings) Active(ctx context.Context) bool {
	return h != nil && h.repo != nil && h.upstream != nil && h.upstream.Enabled(ctx)
}

// Refs returns the upstream copies of the upstream documents among docs,
// keyed by document id: knowledge and KB ids carry the upstream prefix
// (types.FederationUpstreamID), Upstream is set. Nil when none.
func (h *LegalUpstreamHoldings) Refs(
	ctx context.Context, docs []*types.LegalDocument,
) (map[string][]types.LegalKnowledgeRef, error) {
	if h == nil || h.repo == nil || h.upstream == nil {
		return nil, nil
	}
	var ids []string
	for _, d := range docs {
		if d.IsUpstream() {
			ids = append(ids, d.ID)
		}
	}
	if len(ids) == 0 || !h.upstream.Enabled(ctx) {
		return nil, nil
	}
	rows, err := h.repo.ListUpstreamHoldings(ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make(map[string][]types.LegalKnowledgeRef, len(rows))
	for id, hs := range rows {
		for _, r := range hs {
			out[id] = append(out[id], types.LegalKnowledgeRef{
				KnowledgeID:       types.FederationUpstreamID(r.KnowledgeID),
				KnowledgeBaseID:   types.FederationUpstreamID(r.KnowledgeBaseID),
				KnowledgeBaseName: r.KnowledgeBaseName,
				Title:             r.Title,
				Upstream:          true,
			})
		}
	}
	return out, nil
}

// Held reports which of docs the upstream holds.
func (h *LegalUpstreamHoldings) Held(ctx context.Context, docs []*types.LegalDocument) (map[string]bool, error) {
	refs, err := h.Refs(ctx, docs)
	if err != nil || len(refs) == 0 {
		return nil, err
	}
	out := make(map[string]bool, len(refs))
	for id := range refs {
		out[id] = true
	}
	return out, nil
}
