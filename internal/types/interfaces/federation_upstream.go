package interfaces

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// FederationUpstream is the province-side client of the upstream (central)
// server's federation API (types.FederationContractVersion). Every method
// returns types.ErrFederationUpstreamDisabled when no upstream is
// configured and an error matching types.ErrFederationUpstreamUnavailable
// (errors.Is) when the upstream cannot answer; a 4xx answer of the upstream
// (bad request, not found) comes back as a plain error that matches
// neither. Implementations are safe for concurrent use and read the
// settings live.
type FederationUpstream interface {
	// Enabled reports whether an upstream URL and key are set.
	Enabled(ctx context.Context) bool
	// Search asks the upstream for passages. Only the query, mode and
	// limit travel; ids in the answer are the upstream's own (no prefix).
	Search(ctx context.Context, req *types.FederationSearchRequest) (*types.FederationSearchResponse, error)
	// ReadDocument reads an upstream document; id is the upstream's own id
	// (knowledge or chunk), without the local prefix.
	ReadDocument(ctx context.Context, id string, params types.FederationReadParams) (*types.FederationDocumentResponse, error)
	CatalogueDocuments(ctx context.Context, after string, limit int) (*types.FederationDocumentsPage, error)
	CatalogueRelations(ctx context.Context, after string, limit int) (*types.FederationRelationsPage, error)
	CatalogueHoldings(ctx context.Context, after string, limit int) (*types.FederationHoldingsPage, error)
	Health(ctx context.Context) (*types.FederationHealth, error)
	// FileRequest reports a national document number this server lacks.
	FileRequest(ctx context.Context, req *types.FederationDocumentRequest) (*types.FederationDocumentRequestResult, error)
	// Status returns the link state without calling the upstream.
	Status(ctx context.Context) types.FederationUpstreamStatus
}
