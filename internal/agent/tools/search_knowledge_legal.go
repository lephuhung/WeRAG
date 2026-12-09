package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	// legalExpansionMaxResults caps the chunks added from related documents.
	legalExpansionMaxResults = 4
	// legalExpansionMaxNotes caps the catalogue-only lines.
	legalExpansionMaxNotes = 10
	// legalExpiredStatus is the portal status of a document no longer in force.
	legalExpiredStatus = "Hết hiệu lực toàn bộ"
)

// WithLegalCatalog enables legal expansion: hits on catalogued legal
// documents pull in the documents that guide or amend them.
func (t *SearchKnowledgeTool) WithLegalCatalog(svc interfaces.LegalCatalogService) *SearchKnowledgeTool {
	t.legalCatalog = svc
	return t
}

// WithNamedLegalOnly uses the catalogue for documents the query names by
// số hiệu (their copy is searched and kept, a missing one is noted) but not
// for legal expansion: the MCP tools, whose callers pay per returned token
// and look related documents up themselves (legal_find_related).
func (t *SearchKnowledgeTool) WithNamedLegalOnly(svc interfaces.LegalCatalogService) *SearchKnowledgeTool {
	t.legalCatalog = svc
	t.noLegalExpansion = true
	return t
}

// WithNamedLegalSource adds text the named số hiệu are read from, besides
// the query: grep_chunks passes its raw pattern, since the keyword query it
// searches with has split "02/2026/NQ-HĐND" into words.
func (t *SearchKnowledgeTool) WithNamedLegalSource(text string) *SearchKnowledgeTool {
	t.namedLegalSource = text
	return t
}

// WithCurrentWording sets the lookup that returns, by chunk id, the text of
// legal chunks with in-place phrase amendments applied; the model reads that
// text, the references keep the stored one.
func (t *SearchKnowledgeTool) WithCurrentWording(fn CurrentWordingFunc) *SearchKnowledgeTool {
	t.currentWording = fn
	return t
}

// CurrentWordingFunc returns, by chunk id, the text of legal chunks with
// in-place phrase amendments applied (chunks without any left out).
type CurrentWordingFunc func(ctx context.Context, chunkIDs []string) map[string]string

// applyCurrentWording gives each result row whose provision was amended in
// place a "model_content" with the current wording (and a matching head
// for snippet rows, and the match snippet taken from it).
func (t *SearchKnowledgeTool) applyCurrentWording(ctx context.Context, data map[string]interface{}) {
	rows, _ := data["results"].([]map[string]interface{})
	q, _ := data["query"].(string)
	if n := applyCurrentWordingRows(ctx, t.currentWording, rows, q); n > 0 {
		logger.Infof(ctx, "[Tool][SearchKnowledge] Current wording applied to %d chunk(s)", n)
	}
}

// applyCurrentWordingRows sets "model_content" on the legal rows (those
// with a legal_cite: a provision) whose wording fn changes; the model reads
// it, "content" stays as stored for the UI. With query set, a row with a
// match snippet gets "model_match" from the new text. One lookup for all
// rows; it returns how many changed.
func applyCurrentWordingRows(ctx context.Context, fn CurrentWordingFunc, rows []map[string]interface{}, query string) int {
	if fn == nil || len(rows) == 0 {
		return 0
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if id, _ := row["chunk_id"].(string); id != "" {
			if _, legal := row["legal_cite"]; legal {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return 0
	}
	current := fn(ctx, ids)
	if len(current) == 0 {
		return 0
	}
	for _, row := range rows {
		id, _ := row["chunk_id"].(string)
		text, ok := current[id]
		if !ok {
			continue
		}
		row["model_content"] = text
		if _, snippet := row["match_snippet"]; snippet && query != "" {
			row["model_match"] = extractSnippetForQueries(text, []string{query})
		}
		if _, short := row["content_head"]; short {
			row["content_head"] = searchContentHead(text, searchHeadMaxRunes)
		}
	}
	return len(current)
}

// expandLegalRelations follows the legal catalogue from the hits on
// catalogued documents to the documents replacing, guiding (two hops) or
// amending them. A related document in force, held by a KB the search covers
// whole, is searched with the same query and its best chunk is added after
// the hits.
// The others — expired, not held, or outside the search scope — are only
// named in the returned note: their content is not current law here.
func (t *SearchKnowledgeTool) expandLegalRelations(
	ctx context.Context, query, mode string, kbModes map[string]kbSearchMode,
	kbList []*types.KnowledgeBase, kbTypeMap map[string]string, searchTargets types.SearchTargets,
	final []*searchResultWithMeta, topK int, vectorThreshold, keywordThreshold float64,
) ([]*searchResultWithMeta, string) {
	if t.legalCatalog == nil || t.noLegalExpansion || len(final) == 0 {
		return final, ""
	}
	held := make(map[string]bool, len(final))
	hitIDs := make([]string, 0, len(final))
	for _, r := range final {
		if r.KnowledgeID != "" && !held[r.KnowledgeID] {
			held[r.KnowledgeID] = true
			hitIDs = append(hitIDs, r.KnowledgeID)
		}
	}
	expansions, err := t.legalCatalog.ExpandRelated(ctx, hitIDs)
	if err != nil {
		logger.Warnf(ctx, "[Tool][SearchKnowledge] Legal expansion failed: %v", err)
		return final, ""
	}
	if len(expansions) == 0 {
		return final, ""
	}
	// Only whole-KB targets: a search the user narrowed to files or tags
	// must not reach other documents of the KB.
	wholeKB := map[string]*types.SearchTarget{}
	for _, st := range searchTargets {
		if st != nil && st.Type == types.SearchTargetTypeKnowledgeBase && len(st.TagIDs) == 0 {
			wholeKB[st.KnowledgeBaseID] = st
		}
	}
	byKB := map[string][]string{}
	relatedOf := map[string]types.LegalExpansion{}
	var notes []string
	for _, e := range expansions {
		r := e.Related
		var reason string
		switch {
		case r.Document.Status == legalExpiredStatus:
			reason = "đã hết hiệu lực toàn bộ, không dùng nội dung"
		case len(r.Knowledge) == 0:
			reason = "chưa có trong kho tài liệu"
		default:
			ref, hit := searchableLegalCopy(r.Knowledge, held, wholeKB)
			switch {
			case hit:
				continue // already among the hits
			case ref == nil:
				reason = "ngoài phạm vi tìm kiếm"
			default:
				byKB[ref.KnowledgeBaseID] = append(byKB[ref.KnowledgeBaseID], ref.KnowledgeID)
				relatedOf[ref.KnowledgeID] = e
				continue
			}
		}
		if len(notes) < legalExpansionMaxNotes {
			notes = append(notes, fmt.Sprintf("- %s (%s) — %s: %s",
				legalDocLabel(r.Document), legalOr(r.Document.Status, "chưa rõ tình trạng"),
				legalExpansionRelation(e), reason))
		}
	}

	if len(byKB) > 0 {
		targets := make(types.SearchTargets, 0, len(byKB))
		for kbID, ids := range byKB {
			targets = append(targets, &types.SearchTarget{
				Type: types.SearchTargetTypeKnowledge, KnowledgeBaseID: kbID,
				TenantID: wholeKB[kbID].TenantID, KnowledgeIDs: ids,
			})
		}
		found := t.concurrentSearchByTargets(ctx, query, mode, kbModes, targets, kbList,
			topK, vectorThreshold, keywordThreshold, kbTypeMap)
		sort.SliceStable(found, func(i, j int) bool { return found[i].Score > found[j].Score })
		added := 0
		for _, r := range found {
			e, ok := relatedOf[r.KnowledgeID]
			if !ok || held[r.KnowledgeID] || added == legalExpansionMaxResults {
				continue
			}
			held[r.KnowledgeID] = true // best chunk per related document
			note := "Văn bản liên quan: " + legalExpansionRelation(e)
			if r.KnowledgeCustomMetadata != "" {
				note += "\n" + r.KnowledgeCustomMetadata
			}
			r.KnowledgeCustomMetadata = note
			final = append(final, r)
			added++
		}
	}
	if len(notes) == 0 {
		return final, ""
	}
	return final, "Văn bản liên quan theo quan hệ pháp lý (chỉ thông tin danh mục, không có nội dung):\n" +
		strings.Join(notes, "\n")
}

// searchableLegalCopy picks the copy of a related document to search: one
// in a KB the search covers whole. hit reports a copy already among the hits.
func searchableLegalCopy(
	refs []types.LegalKnowledgeRef, held map[string]bool, wholeKB map[string]*types.SearchTarget,
) (ref *types.LegalKnowledgeRef, hit bool) {
	for i := range refs {
		if held[refs[i].KnowledgeID] {
			return nil, true
		}
	}
	for i := range refs {
		if wholeKB[refs[i].KnowledgeBaseID] != nil {
			return &refs[i], false
		}
	}
	return nil, false
}

// legalExpansionRelation words how a related document stands to the hit.
func legalExpansionRelation(e types.LegalExpansion) string {
	r := e.Related
	verb := legalRelatedLabels[r.Relation][1]
	if !r.Incoming {
		verb = legalRelatedLabels[r.Relation][0]
	}
	anchor := legalDocLabel(e.Anchor)
	if r.Depth > 1 {
		return verb + " văn bản hướng dẫn " + anchor
	}
	return verb + " " + anchor
}
