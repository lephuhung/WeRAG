// Package federation holds the province-side client of the federation API
// (interfaces.FederationUpstream).
package federation

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// NewUpstream returns the upstream client. Placeholder until the HTTP
// client lands: it reports "no upstream configured".
func NewUpstream() interfaces.FederationUpstream { return disabledUpstream{} }

type disabledUpstream struct{}

func (disabledUpstream) Enabled(context.Context) bool { return false }

func (disabledUpstream) Search(context.Context, *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) ReadDocument(context.Context, string, types.FederationReadParams) (*types.FederationDocumentResponse, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) CatalogueDocuments(context.Context, string, int) (*types.FederationDocumentsPage, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) CatalogueRelations(context.Context, string, int) (*types.FederationRelationsPage, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) CatalogueHoldings(context.Context, string, int) (*types.FederationHoldingsPage, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) Health(context.Context) (*types.FederationHealth, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) FileRequest(context.Context, *types.FederationDocumentRequest) (*types.FederationDocumentRequestResult, error) {
	return nil, types.ErrFederationUpstreamDisabled
}

func (disabledUpstream) Status(context.Context) types.FederationUpstreamStatus {
	return types.FederationUpstreamStatus{}
}
