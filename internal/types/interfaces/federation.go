package interfaces

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// FederationRepository reads the keyset-paginated snapshots of the legal
// catalogue a central server serves to provincial servers.
type FederationRepository interface {
	// ListDocuments returns up to limit catalogue rows with id > after,
	// ordered by id (source_pending is not loaded).
	ListDocuments(ctx context.Context, after string, limit int) ([]*types.LegalDocument, error)
	// ListRelations returns up to limit relation rows after the cursor (nil
	// = from the start), ordered by (from_id, to_id, relation).
	ListRelations(ctx context.Context, after *types.FederationRelationCursor, limit int) ([]*types.LegalDocumentRelation, error)
	// ListHoldings returns up to limit approved legal links of live
	// knowledge in live platform public KBs with knowledge_id > after,
	// ordered by knowledge_id.
	ListHoldings(ctx context.Context, after string, limit int) ([]types.FederationHolding, error)
	// Counts returns the row count of each snapshot and the newest
	// source_updated_at of the catalogue.
	Counts(ctx context.Context) (*types.FederationCatalogueCounts, error)
}

// FederationService answers the federation API of a central server
// (types.FederationContractVersion): search and read of the platform
// public knowledge bases, catalogue snapshots and missing-document
// requests from peer servers.
type FederationService interface {
	Search(ctx context.Context, req *types.FederationSearchRequest) (*types.FederationSearchResponse, error)
	ReadDocument(ctx context.Context, id string, params types.FederationReadParams) (*types.FederationDocumentResponse, error)
	CatalogueDocuments(ctx context.Context, after string, limit int) (*types.FederationDocumentsPage, error)
	CatalogueRelations(ctx context.Context, after string, limit int) (*types.FederationRelationsPage, error)
	CatalogueHoldings(ctx context.Context, after string, limit int) (*types.FederationHoldingsPage, error)
	// Health fills everything but the server version, which the caller
	// knows.
	Health(ctx context.Context) (*types.FederationHealth, error)
	FileRequest(ctx context.Context, peer types.FederationPeer, req *types.FederationDocumentRequest) (*types.FederationDocumentRequestResult, error)
	// RateLimitPerMinute is the per-peer request budget (system setting
	// types.FederationRateLimitSetting); 0 = unlimited.
	RateLimitPerMinute(ctx context.Context) int
}
