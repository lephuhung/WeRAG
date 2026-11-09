package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type federationRepository struct {
	db *gorm.DB
}

// NewFederationRepository creates the federation snapshot repository.
func NewFederationRepository(db *gorm.DB) interfaces.FederationRepository {
	return &federationRepository{db: db}
}

// federationDocumentColumns are the catalogue columns a snapshot carries
// (everything but source_pending, the reviewer's private worklist).
var federationDocumentColumns = []string{
	"id", "source", "document_number", "number_key", "title", "doc_type", "issuer", "signer",
	"signer_title", "field", "issued_on", "effective_on", "expired_on", "status", "source_updated_at",
	"reviewed_by", "reviewed_at", "created_at", "updated_at",
}

func (r *federationRepository) ListDocuments(
	ctx context.Context, after string, limit int,
) ([]*types.LegalDocument, error) {
	var rows []*types.LegalDocument
	q := r.db.WithContext(ctx).Model(&types.LegalDocument{}).Select(federationDocumentColumns)
	if after != "" {
		q = q.Where("id > ?", after)
	}
	err := q.Order("id").Limit(limit).Find(&rows).Error
	return rows, err
}

func (r *federationRepository) ListRelations(
	ctx context.Context, after *types.FederationRelationCursor, limit int,
) ([]*types.LegalDocumentRelation, error) {
	var rows []*types.LegalDocumentRelation
	q := r.db.WithContext(ctx).Model(&types.LegalDocumentRelation{})
	if after != nil {
		// (from_id, to_id, relation) > cursor, spelled out for every dialect
		q = q.Where("from_id > ? OR (from_id = ? AND (to_id > ? OR (to_id = ? AND relation > ?)))",
			after.FromID, after.FromID, after.ToID, after.ToID, after.Relation)
	}
	err := q.Order("from_id").Order("to_id").Order("relation").Limit(limit).Find(&rows).Error
	return rows, err
}

// publicHoldings selects approved links of live knowledge in live,
// non-temporary platform public KBs (owner 0, visibility public, as
// access.IsPlatformPublicKB).
func (r *federationRepository) publicHoldings(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).Table("legal_document_links AS l").
		Joins("JOIN knowledges k ON k.id = l.knowledge_id AND k.deleted_at IS NULL").
		Joins("JOIN knowledge_bases kb ON kb.id = l.knowledge_base_id AND kb.deleted_at IS NULL").
		Where("l.review_status = ? AND l.legal_document_id <> ''", types.LegalReviewApproved).
		Where("k.knowledge_base_id = l.knowledge_base_id").
		Where("kb.owner_tenant_id = 0 AND kb.visibility = ? AND kb.is_temporary = ?",
			string(types.KBVisibilityPublic), false)
}

func (r *federationRepository) ListHoldings(
	ctx context.Context, after string, limit int,
) ([]types.FederationHolding, error) {
	var rows []types.FederationHolding
	q := r.publicHoldings(ctx).
		Select("l.legal_document_id, l.knowledge_id, l.knowledge_base_id, kb.name AS knowledge_base_name, k.title")
	if after != "" {
		q = q.Where("l.knowledge_id > ?", after)
	}
	err := q.Order("l.knowledge_id").Limit(limit).Scan(&rows).Error
	return rows, err
}

func (r *federationRepository) Counts(ctx context.Context) (*types.FederationCatalogueCounts, error) {
	out := &types.FederationCatalogueCounts{}
	db := r.db.WithContext(ctx)
	if err := db.Model(&types.LegalDocument{}).Count(&out.Documents).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&types.LegalDocumentRelation{}).Count(&out.Relations).Error; err != nil {
		return nil, err
	}
	if err := r.publicHoldings(ctx).Count(&out.Holdings).Error; err != nil {
		return nil, err
	}
	var newest []*types.LegalDocument
	if err := db.Model(&types.LegalDocument{}).Select("source_updated_at").
		Where("source_updated_at IS NOT NULL").Order("source_updated_at DESC").Limit(1).
		Find(&newest).Error; err != nil {
		return nil, err
	}
	if len(newest) == 1 {
		out.CatalogueUpdatedAt = newest[0].SourceUpdatedAt
	}
	return out, nil
}
