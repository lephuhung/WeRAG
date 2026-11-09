package repository

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// legalUpstreamBatch bounds every statement of the upstream sync: ids per
// IN list, rows per INSERT (18 columns × 1000 stays far below Postgres'
// 65535 parameters).
const legalUpstreamBatch = 1000

// legalUpstreamLockKey serialises two snapshot applies on Postgres
// (pg_advisory_xact_lock, released at commit). Arbitrary constant.
const legalUpstreamLockKey int64 = 193_000_193

// legalUpstreamDocColumns are the columns a snapshot writes on an upstream
// document; created_at stays as first inserted, source_pending is a
// reviewer's work queue of the server that owns the row (always empty
// here).
var legalUpstreamDocColumns = []string{
	"source", "document_number", "number_key", "title", "doc_type", "issuer",
	"signer", "signer_title", "field", "issued_on", "effective_on", "expired_on",
	"status", "source_updated_at", "reviewed_by", "reviewed_at", "updated_at",
}

func whereOrigin(table, origin string) clause.Where {
	return clause.Where{Exprs: []clause.Expression{
		clause.Expr{SQL: table + ".origin = ?", Vars: []interface{}{origin}},
	}}
}

func (r *legalCatalogRepository) ClaimUpstreamDocuments(ctx context.Context, ids []string) (int64, error) {
	ids = uniqueNonEmpty(ids)
	if len(ids) == 0 {
		return 0, nil
	}
	var claimed int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		for start := 0; start < len(ids); start += legalUpstreamBatch {
			batch := ids[start:min(start+legalUpstreamBatch, len(ids))]
			res := tx.Model(&types.LegalDocument{}).
				Where("origin = ? AND id IN ?", types.LegalOriginUpstream, batch).
				Updates(map[string]interface{}{"origin": types.LegalOriginLocal, "updated_at": now})
			if res.Error != nil {
				return res.Error
			}
			claimed += res.RowsAffected
			// the edges of a claimed document belong to the province's
			// import from now on; left upstream, the next sync would
			// delete them under the import's feet
			if err := tx.Model(&types.LegalDocumentRelation{}).
				Where("origin = ? AND (from_id IN ? OR to_id IN ?)", types.LegalOriginUpstream, batch, batch).
				Update("origin", types.LegalOriginLocal).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return claimed, err
}

func (r *legalCatalogRepository) ApplyUpstreamSnapshot(
	ctx context.Context, docs []*types.LegalDocument, rels []*types.LegalDocumentRelation,
	holdings []*types.LegalUpstreamHolding,
) (*types.LegalUpstreamApplyStats, error) {
	if len(docs) == 0 {
		return nil, errors.New("upstream snapshot has no document: refusing to clear the upstream catalogue")
	}
	stats := &types.LegalUpstreamApplyStats{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", legalUpstreamLockKey).Error; err != nil {
				return err
			}
		}
		now := time.Now()
		upstream, local, err := applyUpstreamDocuments(tx, docs, now, &stats.Documents)
		if err != nil {
			return err
		}
		if err := applyUpstreamRelations(tx, rels, upstream, local, now, &stats.Relations); err != nil {
			return err
		}
		return applyUpstreamHoldings(tx, holdings, now, &stats.Holdings)
	})
	if err != nil {
		return nil, err
	}
	return stats, nil
}

// applyUpstreamDocuments writes the snapshot's documents and deletes the
// upstream ones it no longer lists. It returns the ids that are upstream
// documents after the apply and the snapshot ids held locally.
func applyUpstreamDocuments(tx *gorm.DB, docs []*types.LegalDocument, now time.Time,
	count *types.LegalUpstreamApplyCount) (upstream, local map[string]bool, err error) {
	byID := make(map[string]*types.LegalDocument, len(docs))
	for _, d := range docs {
		if d == nil || strings.TrimSpace(d.ID) == "" {
			count.SkippedMissing++
			continue
		}
		byID[strings.TrimSpace(d.ID)] = normalizeUpstreamDocument(d)
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	upstream = make(map[string]bool, len(ids))
	local = map[string]bool{}
	for start := 0; start < len(ids); start += legalUpstreamBatch {
		batch := ids[start:min(start+legalUpstreamBatch, len(ids))]
		var current []*types.LegalDocument
		if err := tx.Where("id IN ?", batch).Find(&current).Error; err != nil {
			return nil, nil, err
		}
		have := make(map[string]*types.LegalDocument, len(current))
		for _, c := range current {
			have[c.ID] = c
		}
		var inserts, updates []*types.LegalDocument
		for _, id := range batch {
			d, cur := byID[id], have[id]
			switch {
			case cur == nil:
				d.CreatedAt, d.UpdatedAt = now, now
				inserts = append(inserts, d)
			case cur.Origin != types.LegalOriginUpstream:
				local[id] = true
				count.SkippedLocal++
				continue
			case legalUpstreamDocumentDiffers(cur, d):
				d.CreatedAt, d.UpdatedAt = cur.CreatedAt, now
				updates = append(updates, d)
			default:
				count.Unchanged++
			}
			upstream[id] = true
		}
		if len(inserts) > 0 {
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&inserts)
			if res.Error != nil {
				return nil, nil, res.Error
			}
			count.Inserted += int(res.RowsAffected)
		}
		if len(updates) > 0 {
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoUpdates: clause.AssignmentColumns(legalUpstreamDocColumns),
				Where:     whereOrigin("legal_documents", types.LegalOriginUpstream),
			}).Create(&updates)
			if res.Error != nil {
				return nil, nil, res.Error
			}
			count.Updated += int(res.RowsAffected)
		}
	}

	var stored []string
	if err := tx.Model(&types.LegalDocument{}).Where("origin = ?", types.LegalOriginUpstream).
		Pluck("id", &stored).Error; err != nil {
		return nil, nil, err
	}
	var gone []string
	for _, id := range stored {
		if byID[id] == nil {
			gone = append(gone, id)
		}
	}
	for start := 0; start < len(gone); start += legalUpstreamBatch {
		batch := gone[start:min(start+legalUpstreamBatch, len(gone))]
		res := tx.Where("origin = ? AND id IN ?", types.LegalOriginUpstream, batch).Delete(&types.LegalDocument{})
		if res.Error != nil {
			return nil, nil, res.Error
		}
		count.Deleted += int(res.RowsAffected)
	}
	return upstream, local, nil
}

// normalizeUpstreamDocument copies a snapshot row into the form it is
// stored and compared in: upstream origin, dates as UTC calendar days,
// timestamps at Postgres' microsecond precision, no parked review values.
func normalizeUpstreamDocument(d *types.LegalDocument) *types.LegalDocument {
	n := *d
	n.ID = strings.TrimSpace(d.ID)
	n.Origin = types.LegalOriginUpstream
	n.SourcePending = nil
	if n.Source == "" {
		n.Source = types.LegalDocumentSourceVBPL
	}
	n.IssuedOn, n.EffectiveOn, n.ExpiredOn = upstreamDay(d.IssuedOn), upstreamDay(d.EffectiveOn), upstreamDay(d.ExpiredOn)
	n.SourceUpdatedAt, n.ReviewedAt = upstreamInstant(d.SourceUpdatedAt), upstreamInstant(d.ReviewedAt)
	return &n
}

func upstreamDay(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return &d
}

func upstreamInstant(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}

// legalUpstreamDocumentDiffers compares the columns a snapshot writes
// (legalUpstreamDocColumns minus updated_at).
func legalUpstreamDocumentDiffers(cur, d *types.LegalDocument) bool {
	if cur.Source != d.Source || cur.DocumentNumber != d.DocumentNumber || cur.NumberKey != d.NumberKey ||
		cur.Title != d.Title || cur.DocType != d.DocType || cur.Issuer != d.Issuer || cur.Signer != d.Signer ||
		cur.SignerTitle != d.SignerTitle || cur.Field != d.Field || cur.Status != d.Status ||
		cur.ReviewedBy != d.ReviewedBy {
		return true
	}
	return !sameDay(cur.IssuedOn, d.IssuedOn) || !sameDay(cur.EffectiveOn, d.EffectiveOn) ||
		!sameDay(cur.ExpiredOn, d.ExpiredOn) || !sameInstant(cur.SourceUpdatedAt, d.SourceUpdatedAt) ||
		!sameInstant(cur.ReviewedAt, d.ReviewedAt)
}

func sameDay(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.UTC().Truncate(time.Microsecond).Equal(b.UTC().Truncate(time.Microsecond))
}

type legalEdgeKey struct{ from, to, rel string }

// applyUpstreamRelations makes the upstream edges equal to the snapshot's
// edges between upstream documents. An edge touching a local document
// belongs to this server's import and is skipped; so is an edge whose key
// a local edge holds already.
func applyUpstreamRelations(tx *gorm.DB, rels []*types.LegalDocumentRelation, upstream, local map[string]bool,
	now time.Time, count *types.LegalUpstreamApplyCount) error {
	want := map[legalEdgeKey]*types.LegalDocumentRelation{}
	for _, r := range rels {
		if r == nil {
			count.SkippedMissing++
			continue
		}
		from, to := strings.TrimSpace(r.FromID), strings.TrimSpace(r.ToID)
		k := legalEdgeKey{from, to, string(r.Relation)}
		switch {
		case from == "" || to == "" || r.Relation == "":
			count.SkippedMissing++
		case local[from] || local[to]:
			count.SkippedLocal++
		case !upstream[from] || !upstream[to]:
			count.SkippedMissing++
		case want[k] != nil:
			// a repeat in the snapshot
		default:
			want[k] = &types.LegalDocumentRelation{FromID: from, ToID: to, Relation: r.Relation,
				SourceLabel: r.SourceLabel, Origin: types.LegalOriginUpstream, CreatedAt: now}
		}
	}

	var stored []types.LegalDocumentRelation
	if err := tx.Select("from_id", "to_id", "relation", "source_label").
		Where("origin = ?", types.LegalOriginUpstream).Find(&stored).Error; err != nil {
		return err
	}
	have := make(map[legalEdgeKey]string, len(stored))
	var gone [][]interface{}
	for _, s := range stored {
		k := legalEdgeKey{s.FromID, s.ToID, string(s.Relation)}
		have[k] = s.SourceLabel
		if want[k] == nil {
			gone = append(gone, []interface{}{s.FromID, s.ToID, string(s.Relation)})
		}
	}
	for start := 0; start < len(gone); start += legalUpstreamBatch {
		batch := gone[start:min(start+legalUpstreamBatch, len(gone))]
		sql, vars := rowValuesIn("(from_id, to_id, relation)", batch)
		res := tx.Where("origin = ?", types.LegalOriginUpstream).Where(sql, vars...).
			Delete(&types.LegalDocumentRelation{})
		if res.Error != nil {
			return res.Error
		}
		count.Deleted += int(res.RowsAffected)
	}

	keys := make([]legalEdgeKey, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.from != b.from {
			return a.from < b.from
		}
		if a.to != b.to {
			return a.to < b.to
		}
		return a.rel < b.rel
	})
	var inserts, updates []*types.LegalDocumentRelation
	for _, k := range keys {
		label, ok := have[k]
		switch {
		case !ok:
			inserts = append(inserts, want[k])
		case label != want[k].SourceLabel:
			updates = append(updates, want[k])
		default:
			count.Unchanged++
		}
	}
	for start := 0; start < len(inserts); start += legalUpstreamBatch {
		batch := inserts[start:min(start+legalUpstreamBatch, len(inserts))]
		// a conflict here is a local edge under the same key: it stays
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&batch)
		if res.Error != nil {
			return res.Error
		}
		count.Inserted += int(res.RowsAffected)
		count.SkippedLocal += len(batch) - int(res.RowsAffected)
	}
	for start := 0; start < len(updates); start += legalUpstreamBatch {
		batch := updates[start:min(start+legalUpstreamBatch, len(updates))]
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "from_id"}, {Name: "to_id"}, {Name: "relation"}},
			DoUpdates: clause.AssignmentColumns([]string{"source_label"}),
			Where:     whereOrigin("legal_document_relations", types.LegalOriginUpstream),
		}).Create(&batch)
		if res.Error != nil {
			return res.Error
		}
		count.Updated += int(res.RowsAffected)
	}
	return nil
}

type legalHoldingKey struct{ doc, knowledge string }

// applyUpstreamHoldings replaces the holdings table with the snapshot's,
// writing only the rows that changed.
func applyUpstreamHoldings(tx *gorm.DB, holdings []*types.LegalUpstreamHolding, now time.Time,
	count *types.LegalUpstreamApplyCount) error {
	want := map[legalHoldingKey]*types.LegalUpstreamHolding{}
	for _, h := range holdings {
		if h == nil || strings.TrimSpace(h.LegalDocumentID) == "" || strings.TrimSpace(h.KnowledgeID) == "" {
			count.SkippedMissing++
			continue
		}
		n := *h
		n.LegalDocumentID, n.KnowledgeID = strings.TrimSpace(h.LegalDocumentID), strings.TrimSpace(h.KnowledgeID)
		n.SyncedAt = now
		want[legalHoldingKey{n.LegalDocumentID, n.KnowledgeID}] = &n
	}
	var stored []types.LegalUpstreamHolding
	if err := tx.Find(&stored).Error; err != nil {
		return err
	}
	have := make(map[legalHoldingKey]types.LegalUpstreamHolding, len(stored))
	var gone [][]interface{}
	for _, s := range stored {
		k := legalHoldingKey{s.LegalDocumentID, s.KnowledgeID}
		have[k] = s
		if want[k] == nil {
			gone = append(gone, []interface{}{s.LegalDocumentID, s.KnowledgeID})
		}
	}
	for start := 0; start < len(gone); start += legalUpstreamBatch {
		batch := gone[start:min(start+legalUpstreamBatch, len(gone))]
		sql, vars := rowValuesIn("(legal_document_id, knowledge_id)", batch)
		res := tx.Where(sql, vars...).Delete(&types.LegalUpstreamHolding{})
		if res.Error != nil {
			return res.Error
		}
		count.Deleted += int(res.RowsAffected)
	}
	keys := make([]legalHoldingKey, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].doc != keys[j].doc {
			return keys[i].doc < keys[j].doc
		}
		return keys[i].knowledge < keys[j].knowledge
	})
	var writes []*types.LegalUpstreamHolding
	for _, k := range keys {
		w := want[k]
		cur, ok := have[k]
		switch {
		case !ok:
			count.Inserted++
		case cur.KnowledgeBaseID != w.KnowledgeBaseID || cur.KnowledgeBaseName != w.KnowledgeBaseName || cur.Title != w.Title:
			count.Updated++
		default:
			count.Unchanged++
			continue
		}
		writes = append(writes, w)
	}
	for start := 0; start < len(writes); start += legalUpstreamBatch {
		batch := writes[start:min(start+legalUpstreamBatch, len(writes))]
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "legal_document_id"}, {Name: "knowledge_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"knowledge_base_id", "knowledge_base_name", "title", "synced_at"}),
		}).Create(&batch).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *legalCatalogRepository) ListUpstreamHoldings(
	ctx context.Context, ids []string,
) (map[string][]*types.LegalUpstreamHolding, error) {
	out := map[string][]*types.LegalUpstreamHolding{}
	ids = uniqueNonEmpty(ids)
	for start := 0; start < len(ids); start += legalUpstreamBatch {
		var rows []*types.LegalUpstreamHolding
		if err := r.db.WithContext(ctx).Where("legal_document_id IN ?", ids[start:min(start+legalUpstreamBatch, len(ids))]).
			Order("knowledge_base_name, title, knowledge_id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, h := range rows {
			out[h.LegalDocumentID] = append(out[h.LegalDocumentID], h)
		}
	}
	return out, nil
}

func (r *legalCatalogRepository) CountByOrigin(ctx context.Context) (*types.LegalOriginCounts, error) {
	out := &types.LegalOriginCounts{}
	type row struct {
		Origin string
		N      int64
	}
	for _, t := range []struct {
		model         interface{}
		local, remote *int64
	}{
		{&types.LegalDocument{}, &out.LocalDocuments, &out.UpstreamDocuments},
		{&types.LegalDocumentRelation{}, &out.LocalRelations, &out.UpstreamRelations},
	} {
		var rows []row
		if err := r.db.WithContext(ctx).Model(t.model).Select("origin, COUNT(*) AS n").
			Group("origin").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, rw := range rows {
			if rw.Origin == types.LegalOriginUpstream {
				*t.remote += rw.N
			} else {
				*t.local += rw.N
			}
		}
	}
	if err := r.db.WithContext(ctx).Model(&types.LegalUpstreamHolding{}).Count(&out.UpstreamHoldings).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// rowValuesIn builds "<cols> IN (VALUES (?, ?), …)": a row-value list
// both Postgres and SQLite (tests) accept — SQLite takes row values on
// the right of IN only as a subquery.
func rowValuesIn(cols string, rows [][]interface{}) (string, []interface{}) {
	var b strings.Builder
	vars := make([]interface{}, 0, len(rows)*3)
	b.WriteString(cols)
	b.WriteString(" IN (VALUES ")
	for i, row := range rows {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('(')
		for j, v := range row {
			if j > 0 {
				b.WriteString(", ")
			}
			b.WriteByte('?')
			vars = append(vars, v)
		}
		b.WriteByte(')')
	}
	b.WriteByte(')')
	return b.String(), vars
}

func uniqueNonEmpty(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
