package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const legalCatalogBatchSize = 500

type legalCatalogRepository struct {
	db *gorm.DB
}

// NewLegalCatalogRepository creates the legal catalogue repository.
func NewLegalCatalogRepository(db *gorm.DB) interfaces.LegalCatalogRepository {
	return &legalCatalogRepository{db: db}
}

func (r *legalCatalogRepository) UpsertDocuments(ctx context.Context, docs []*types.LegalDocument) error {
	if len(docs) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"source", "document_number", "number_key", "title", "doc_type", "issuer",
			"signer", "signer_title", "field", "issued_on", "effective_on", "expired_on",
			"status", "source_updated_at", "updated_at",
		}),
	}).CreateInBatches(docs, legalCatalogBatchSize).Error
}

// LegalCatalogSourceVBPL is legal_documents.source of the rows the vbpl.vn
// import owns (the column's default).
const LegalCatalogSourceVBPL = "vbpl"

func (r *legalCatalogRepository) ReplaceRelations(ctx context.Context, rels []*types.LegalDocumentRelation) error {
	_, err := r.SyncRelations(ctx, rels, types.LegalRelationSyncOptions{AllowMassRemoval: true})
	return err
}

// legalRelationKeyBatch bounds the rows of one row-value IN (3 parameters
// each, well under Postgres' 65,535 and SQLite's 32,766).
const legalRelationKeyBatch = 1000

// LegalRelationRemovalLimit is how many of owned vbpl.vn relations one
// import may remove without AllowMassRemoval: 10 %, at least 1,000. More
// is taken for a broken or partial crawl file, not a night's changes.
func LegalRelationRemovalLimit(owned int) int { return max(1000, owned/10) }

// ErrLegalRelationMassRemoval: the import would remove more relations than
// LegalRelationRemovalLimit allows; nothing was written.
type ErrLegalRelationMassRemoval struct{ Remove, Owned, Limit int }

func (e *ErrLegalRelationMassRemoval) Error() string {
	return fmt.Sprintf("refusing to remove %d of %d vbpl.vn relations (limit %d): broken or partial crawl? "+
		"rerun the import with -allow-relation-removal if the removal is real", e.Remove, e.Owned, e.Limit)
}

type legalRelationKey struct {
	from, to string
	rel      types.LegalRelation
}

func (k legalRelationKey) values() []any { return []any{k.from, k.to, string(k.rel)} }

// SyncRelations brings the relations the vbpl.vn import owns to rels by
// difference, in one transaction. Owned: every edge not read from a
// document's text and not leaving a document of another source (a Party,
// TVPL or hand-entered document is not on vbpl.vn, so the import has
// nothing to put back); an edge whose source document is gone (pruned) is
// owned and, absent from rels, removed. An owned edge rels no longer lists
// is deleted, a new one inserted (a key already held by a text or
// other-source edge stays theirs), a changed label rewritten; unchanged
// rows keep their created_at. Repeated keys in rels count once (the first).
func (r *legalCatalogRepository) SyncRelations(ctx context.Context, rels []*types.LegalDocumentRelation,
	opts types.LegalRelationSyncOptions,
) (types.LegalRelationSyncStats, error) {
	var stats types.LegalRelationSyncStats
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		stats = types.LegalRelationSyncStats{}
		var owned []types.LegalDocumentRelation
		if err := tx.Model(&types.LegalDocumentRelation{}).Select("from_id", "to_id", "relation", "source_label").
			Where("source_label <> ?", types.LegalRelationSourceText).
			Where("from_id NOT IN (?)", tx.Model(&types.LegalDocument{}).Select("id").Where("source <> ?", LegalCatalogSourceVBPL)).
			Find(&owned).Error; err != nil {
			return err
		}
		have := make(map[legalRelationKey]string, len(owned))
		for _, o := range owned {
			have[legalRelationKey{o.FromID, o.ToID, o.Relation}] = o.SourceLabel
		}
		want := make(map[legalRelationKey]bool, len(rels))
		var insert []*types.LegalDocumentRelation
		relabel := map[string][]legalRelationKey{}
		for _, rel := range rels {
			k := legalRelationKey{rel.FromID, rel.ToID, rel.Relation}
			if want[k] {
				continue
			}
			want[k] = true
			label, ok := have[k]
			switch {
			case !ok:
				insert = append(insert, rel)
			case label != rel.SourceLabel:
				relabel[rel.SourceLabel] = append(relabel[rel.SourceLabel], k)
			default:
				stats.Unchanged++
			}
		}
		var remove []legalRelationKey
		for k := range have {
			if !want[k] {
				remove = append(remove, k)
			}
		}
		if limit := LegalRelationRemovalLimit(len(owned)); !opts.AllowMassRemoval && len(remove) > limit {
			return &ErrLegalRelationMassRemoval{Remove: len(remove), Owned: len(owned), Limit: limit}
		}
		for start := 0; start < len(remove); start += legalRelationKeyBatch {
			batch := remove[start:min(start+legalRelationKeyBatch, len(remove))]
			res := tx.Where("(from_id, to_id, relation) IN ?", legalRelationKeyValues(batch)).
				Delete(&types.LegalDocumentRelation{})
			if res.Error != nil {
				return res.Error
			}
			stats.Removed += int(res.RowsAffected)
		}
		for label, keys := range relabel {
			for start := 0; start < len(keys); start += legalRelationKeyBatch {
				batch := keys[start:min(start+legalRelationKeyBatch, len(keys))]
				res := tx.Model(&types.LegalDocumentRelation{}).
					Where("(from_id, to_id, relation) IN ?", legalRelationKeyValues(batch)).
					Update("source_label", label)
				if res.Error != nil {
					return res.Error
				}
				stats.Relabelled += int(res.RowsAffected)
			}
		}
		for start := 0; start < len(insert); start += legalCatalogBatchSize {
			batch := insert[start:min(start+legalCatalogBatchSize, len(insert))]
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&batch)
			if res.Error != nil {
				return res.Error
			}
			stats.Added += int(res.RowsAffected)
		}
		stats.HeldElsewhere = len(insert) - stats.Added
		return nil
	})
	if err != nil {
		return types.LegalRelationSyncStats{}, err
	}
	return stats, nil
}

func legalRelationKeyValues(keys []legalRelationKey) [][]any {
	out := make([][]any, len(keys))
	for i, k := range keys {
		out[i] = k.values()
	}
	return out
}

func (r *legalCatalogRepository) FindByNumberKey(
	ctx context.Context, key string, limit int,
) ([]*types.LegalDocument, error) {
	var docs []*types.LegalDocument
	if strings.TrimSpace(key) == "" {
		return docs, nil
	}
	err := r.db.WithContext(ctx).Where("number_key = ?", key).
		Order("issued_on DESC").Limit(limit).Find(&docs).Error
	if err != nil || len(docs) > 0 {
		return docs, err
	}
	err = r.db.WithContext(ctx).Where("number_key LIKE ? ESCAPE ?", escapeLikeKeyword(key)+"/%", likeEscapeChar).
		Order("issued_on DESC").Limit(limit).Find(&docs).Error
	return docs, err
}

func (r *legalCatalogRepository) HasNumberKey(ctx context.Context, key string) (bool, error) {
	if strings.TrimSpace(key) == "" {
		return false, nil
	}
	var n int64
	err := r.db.WithContext(ctx).Model(&types.LegalDocument{}).Where("number_key = ?", key).Limit(1).Count(&n).Error
	return n > 0, err
}

func (r *legalCatalogRepository) FindByNumberPrefix(
	ctx context.Context, key string, limit int,
) ([]*types.LegalDocument, error) {
	var docs []*types.LegalDocument
	if strings.TrimSpace(key) == "" {
		return docs, nil
	}
	err := r.db.WithContext(ctx).Where("number_key LIKE ? ESCAPE ?", escapeLikeKeyword(key)+"/%", likeEscapeChar).
		Order("issued_on DESC").Limit(limit).Find(&docs).Error
	return docs, err
}

func (r *legalCatalogRepository) FindByNumberPrefixTypes(
	ctx context.Context, key string, docTypes []string, limit int,
) ([]*types.LegalDocument, error) {
	var docs []*types.LegalDocument
	if strings.TrimSpace(key) == "" || len(docTypes) == 0 {
		return docs, nil
	}
	lowered := make([]string, len(docTypes))
	for i, t := range docTypes {
		lowered[i] = strings.ToLower(strings.TrimSpace(t))
	}
	// lower(): the catalogue keeps the portal's spelling of the type
	err := r.db.WithContext(ctx).Where("number_key LIKE ? ESCAPE ? AND lower(doc_type) IN ?", escapeLikeKeyword(key)+"/%", likeEscapeChar, lowered).
		Order("issued_on DESC").Limit(limit).Find(&docs).Error
	return docs, err
}

func (r *legalCatalogRepository) SearchByTitle(
	ctx context.Context, words []string, limit int,
) ([]*types.LegalDocument, error) {
	var docs []*types.LegalDocument
	query := r.db.WithContext(ctx).Model(&types.LegalDocument{})
	postgres := query.Dialector.Name() == "postgres"
	var kept []string
	for _, w := range words {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		like := "%" + escapeLikeKeyword(w) + "%"
		if postgres {
			query = query.Where("title ILIKE ? ESCAPE ?", like, likeEscapeChar)
		} else {
			query = query.Where("lower(title) LIKE lower(?) ESCAPE ?", like, likeEscapeChar)
		}
		kept = append(kept, w)
	}
	if len(kept) == 0 {
		return docs, nil
	}
	// Rank the title that IS the words before titles that only mention
	// them: "Luật Đất đai" must find "Luật Đất đai số 31/2024/QH15" ahead
	// of the newer documents that guide or amend it. Catalogue titles read
	// "<loại> số <số hiệu> <trích yếu>", so the first "số <số hiệu>" is
	// dropped before comparing (Postgres; SQLite only backs the tests).
	phrase := escapeLikeKeyword(strings.Join(kept, " "))
	var rank clause.Expr
	if postgres {
		rank = gorm.Expr(`CASE
			WHEN regexp_replace(title, '\s+số\s+\S+', '') ILIKE ? ESCAPE ? THEN 0
			WHEN regexp_replace(title, '\s+số\s+\S+', '') ILIKE ? ESCAPE ? THEN 1
			WHEN title ILIKE ? ESCAPE ? THEN 2
			ELSE 3 END`,
			phrase, likeEscapeChar, phrase+"%", likeEscapeChar, "%"+phrase+"%", likeEscapeChar)
	} else {
		rank = gorm.Expr(`CASE
			WHEN lower(title) LIKE lower(?) ESCAPE ? THEN 1
			WHEN lower(title) LIKE lower(?) ESCAPE ? THEN 2
			ELSE 3 END`,
			phrase+"%", likeEscapeChar, "%"+phrase+"%", likeEscapeChar)
	}
	err := query.Clauses(clause.OrderBy{Expression: clause.Expr{
		SQL: "? , issued_on DESC", Vars: []interface{}{rank}, WithoutParentheses: true,
	}}).Limit(limit).Find(&docs).Error
	return docs, err
}

func (r *legalCatalogRepository) ListLinks(
	ctx context.Context, id string, outgoing, incoming []types.LegalRelation,
) ([]types.LegalRelationLink, error) {
	var links []types.LegalRelationLink
	for _, dir := range []struct {
		rels     []types.LegalRelation
		self     string
		other    string
		incoming bool
	}{
		{outgoing, "from_id", "to_id", false},
		{incoming, "to_id", "from_id", true},
	} {
		if len(dir.rels) == 0 {
			continue
		}
		var rows []types.LegalDocumentRelation
		if err := r.db.WithContext(ctx).
			Where(dir.self+" = ? AND relation IN ?", id, dir.rels).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			continue
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			if dir.incoming {
				ids = append(ids, row.FromID)
			} else {
				ids = append(ids, row.ToID)
			}
		}
		var others []*types.LegalDocument
		if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&others).Error; err != nil {
			return nil, err
		}
		byID := make(map[string]*types.LegalDocument, len(others))
		for _, o := range others {
			byID[o.ID] = o
		}
		for _, row := range rows {
			otherID := row.ToID
			if dir.incoming {
				otherID = row.FromID
			}
			if o := byID[otherID]; o != nil {
				links = append(links, types.LegalRelationLink{
					Relation: row.Relation, Incoming: dir.incoming, Other: o,
				})
			}
		}
	}
	return links, nil
}

func (r *legalCatalogRepository) ListEdges(
	ctx context.Context, ids []string, rels []types.LegalRelation, incoming bool,
) ([]types.LegalDocumentRelation, error) {
	var rows []types.LegalDocumentRelation
	if len(ids) == 0 || len(rels) == 0 {
		return rows, nil
	}
	col := "from_id"
	if incoming {
		col = "to_id"
	}
	err := r.db.WithContext(ctx).Where(col+" IN ? AND relation IN ?", ids, rels).Find(&rows).Error
	return rows, err
}

func (r *legalCatalogRepository) FilterDocuments(
	ctx context.Context, f types.LegalCatalogFilter,
) ([]*types.LegalDocument, error) {
	var docs []*types.LegalDocument
	pg := r.db.Dialector.Name() == "postgres"
	q := r.db.WithContext(ctx).Model(&types.LegalDocument{})
	n := 0
	if k := strings.TrimSpace(f.NumberKey); k != "" {
		q = q.Where("number_key = ?", k)
		n++
	}
	if k := strings.TrimSpace(f.NumberPrefix); k != "" {
		q = q.Where("number_key LIKE ? ESCAPE ?", escapeLikeKeyword(k)+"/%", likeEscapeChar)
		n++
	}
	for _, w := range f.TitleWords {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		// Postgres: lower(title) LIKE <pattern lower-cased in Go>, so an
		// index on lower(title) (trigram) can serve it. SQLite (unit tests)
		// folds ASCII only, so both sides go through its lower().
		if pg {
			q = q.Where("lower(title) LIKE ? ESCAPE ?", "%"+escapeLikeKeyword(strings.ToLower(w))+"%", likeEscapeChar)
		} else {
			q = q.Where("lower(title) LIKE lower(?) ESCAPE ?", "%"+escapeLikeKeyword(w)+"%", likeEscapeChar)
		}
		n++
	}
	if len(f.DocTypes) > 0 {
		// SQLite's lower() folds ASCII only: match the spellings instead
		var lowered, spellings []string
		for _, t := range f.DocTypes {
			t = strings.Join(strings.Fields(t), " ")
			if t == "" {
				continue
			}
			l := strings.ToLower(t)
			lowered = append(lowered, l)
			r := []rune(l)
			spellings = append(spellings, l, strings.ToUpper(string(r[:1]))+string(r[1:]))
		}
		if pg {
			q = q.Where("lower(doc_type) IN ?", lowered)
		} else {
			q = q.Where("doc_type IN ?", spellings)
		}
	}
	if f.IssuedYear > 0 {
		// a date range keeps an index on issued_on usable; the bounds are
		// date strings, so no time zone shifts a 1 January document
		from := fmt.Sprintf("%04d-01-01", f.IssuedYear)
		to := fmt.Sprintf("%04d-01-01", f.IssuedYear+1)
		q = q.Where("((issued_on >= ? AND issued_on < ?) OR number_key LIKE ? ESCAPE ?)",
			from, to, fmt.Sprintf("%%/%04d/%%", f.IssuedYear), likeEscapeChar)
	}
	if n == 0 && f.IssuedYear == 0 {
		return docs, nil // a type alone would list the whole catalogue
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 10
	}
	err := q.Order("issued_on DESC NULLS LAST").Order("id").Limit(limit).Find(&docs).Error
	return docs, err
}

func (r *legalCatalogRepository) ExternalCopies(
	ctx context.Context, documentIDs, kbIDs []string,
) (map[string][]types.LegalKnowledgeRef, error) {
	out := map[string][]types.LegalKnowledgeRef{}
	if len(documentIDs) == 0 || len(kbIDs) == 0 {
		return out, nil
	}
	ext, src := "k.metadata->>'external_id'", "k.metadata->>'source'"
	if r.db.Dialector.Name() != "postgres" {
		ext, src = "json_extract(k.metadata, '$.external_id')", "json_extract(k.metadata, '$.source')"
	}
	var rows []struct {
		ExternalID        string
		KnowledgeID       string
		KnowledgeBaseID   string
		KnowledgeBaseName string
		Title             string
	}
	err := r.db.WithContext(ctx).Table("knowledges AS k").
		Select(ext+" AS external_id, k.id AS knowledge_id, k.knowledge_base_id, kb.name AS knowledge_base_name, k.title").
		Joins("JOIN knowledge_bases kb ON kb.id = k.knowledge_base_id AND kb.deleted_at IS NULL").
		Joins("LEFT JOIN legal_document_links l ON l.knowledge_id = k.id").
		Where("k.knowledge_base_id IN ? AND k.deleted_at IS NULL AND "+ext+" IN ?", kbIDs, documentIDs).
		Where(src+" = ?", types.LegalDocumentSourceVBPL).
		Where("k.parse_status IN ?", []string{types.ParseStatusCompleted, types.ParseStatusFinalizing}).
		Where("(l.knowledge_id IS NULL OR l.review_status = ?)", types.LegalReviewApproved).
		Order("k.created_at").Order("k.id").Scan(&rows).Error
	for _, row := range rows {
		out[row.ExternalID] = append(out[row.ExternalID], types.LegalKnowledgeRef{
			KnowledgeID: row.KnowledgeID, KnowledgeBaseID: row.KnowledgeBaseID,
			KnowledgeBaseName: row.KnowledgeBaseName, Title: row.Title,
		})
	}
	return out, err
}

func (r *legalCatalogRepository) LatestSnapshot(ctx context.Context) (*time.Time, error) {
	// ORDER BY … LIMIT 1 rather than MAX(): SQLite (unit tests) loses the
	// column type on an aggregate and returns text.
	var docs []types.LegalDocument
	err := r.db.WithContext(ctx).Select("source_updated_at").
		Where("source = ? AND source_updated_at IS NOT NULL", types.LegalDocumentSourceVBPL).
		Order("source_updated_at DESC").Limit(1).Find(&docs).Error
	if err != nil || len(docs) == 0 {
		return nil, err
	}
	return docs[0].SourceUpdatedAt, nil
}

func (r *legalCatalogRepository) GetByIDs(ctx context.Context, ids []string) ([]*types.LegalDocument, error) {
	var docs []*types.LegalDocument
	if len(ids) == 0 {
		return docs, nil
	}
	err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&docs).Error
	return docs, err
}

func (r *legalCatalogRepository) SaveDocument(ctx context.Context, doc *types.LegalDocument) error {
	return r.db.WithContext(ctx).Save(doc).Error
}

func (r *legalCatalogRepository) SetSourcePending(ctx context.Context, id string, pending types.JSON) error {
	var value interface{}
	if len(pending) > 0 {
		value = pending
	}
	return r.db.WithContext(ctx).Model(&types.LegalDocument{}).
		Where("id = ?", id).UpdateColumn("source_pending", value).Error
}

func (r *legalCatalogRepository) NamedCopies(
	ctx context.Context, keys, kbIDs []string, limit int,
) ([]types.LegalNamedCopy, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	// per key: a number shared by many provinces must not crowd out another
	var docs []*types.LegalDocument
	for _, k := range keys {
		var part []*types.LegalDocument
		if err := r.db.WithContext(ctx).Where("number_key = ?", k).Order("issued_on DESC NULLS LAST, id").
			Limit(limit).Find(&part).Error; err != nil {
			return nil, err
		}
		docs = append(docs, part...)
	}
	if len(docs) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(docs))
	for _, d := range docs {
		ids = append(ids, d.ID)
	}
	type copyRow struct {
		ID              string
		KnowledgeBaseID string
		ExternalID      string
	}
	var copies []copyRow
	if len(kbIDs) > 0 {
		ext := "metadata->>'external_id'"
		if r.db.Dialector.Name() != "postgres" {
			ext = "json_extract(metadata, '$.external_id')"
		}
		// knowledge_base_id first: the partial index on (kb, external_id)
		if err := r.db.WithContext(ctx).Table("knowledges").
			Select("id, knowledge_base_id, "+ext+" AS external_id").
			Where("knowledge_base_id IN ? AND deleted_at IS NULL AND "+ext+" IN ?", kbIDs, ids).
			Where("parse_status IN ?", []string{types.ParseStatusCompleted, types.ParseStatusFinalizing}).
			Order("created_at, id").Scan(&copies).Error; err != nil {
			return nil, err
		}
	}
	byDoc := map[string][]copyRow{}
	for _, c := range copies {
		byDoc[c.ExternalID] = append(byDoc[c.ExternalID], c)
	}
	var out []types.LegalNamedCopy
	for _, d := range docs {
		if len(byDoc[d.ID]) == 0 {
			out = append(out, types.LegalNamedCopy{Document: d})
			continue
		}
		for _, c := range byDoc[d.ID] {
			out = append(out, types.LegalNamedCopy{Document: d, KnowledgeID: c.ID, KnowledgeBaseID: c.KnowledgeBaseID})
		}
	}
	return out, nil
}

func (r *legalCatalogRepository) ArticleChunkIDs(
	ctx context.Context, knowledgeIDs, articles []string, perArticle int,
) (map[string][]string, error) {
	out := map[string][]string{}
	if len(knowledgeIDs) == 0 || len(articles) == 0 {
		return out, nil
	}
	has := "jsonb_exists(metadata->'legal'->'article_nos', ?)"
	if r.db.Dialector.Name() != "postgres" {
		has = "EXISTS (SELECT 1 FROM json_each(metadata, '$.legal.article_nos') WHERE value = ?)"
	}
	for _, a := range articles {
		var rows []struct {
			ID          string
			KnowledgeID string
		}
		if err := r.db.WithContext(ctx).Table("chunks").Select("id, knowledge_id").
			Where("knowledge_id IN ? AND deleted_at IS NULL AND is_enabled AND chunk_type = ?", knowledgeIDs, types.ChunkTypeText).
			// an edit whose index is not synchronized yet is not shown (isSearchableChunk)
			Where("(index_status IS NULL OR index_status NOT IN ?)", []string{"processing", "failed"}).
			Where(has, a).Order("knowledge_id, chunk_index").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			k := row.KnowledgeID + "\x00" + a
			if len(out[k]) < perArticle {
				out[k] = append(out[k], row.ID)
			}
		}
	}
	return out, nil
}
