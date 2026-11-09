package tools

import (
	"context"
	"sort"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// federatedSearch is the upstream half of one search_knowledge call.
type federatedSearch struct {
	status UpstreamStatus
	// ranked: the upstream's relevance-ranked rows minus duplicates of
	// local rows; expansions: its legal-expansion rows.
	ranked     []*searchResultWithMeta
	expansions []*searchResultWithMeta
	note       string
	dropped    int
}

// collectUpstream waits for the upstream answer and converts it; nil when
// the upstream turned out to be switched off (nothing was asked).
func (t *SearchKnowledgeTool) collectUpstream(
	ctx context.Context, call *UpstreamSearchCall, local []*searchResultWithMeta,
) *federatedSearch {
	resp, err := call.Wait(ctx)
	status := NewUpstreamStatus(resp, err)
	if !status.Asked {
		return nil
	}
	fed := &federatedSearch{status: status}
	if !status.OK {
		logger.Warnf(ctx, "[Tool][SearchKnowledge] Upstream search failed (%s): %v", status.Reason, err)
		return fed
	}
	ranked, expansions := UpstreamCandidates(resp)
	localRows := make([]*types.SearchResult, 0, len(local))
	for _, r := range local {
		localRows = append(localRows, r.SearchResult)
	}
	kept, dropped := DropUpstreamDuplicates(localRows, ranked)
	fed.dropped = dropped
	for _, c := range kept {
		fed.ranked = append(fed.ranked, upstreamMeta(c, resp.Mode))
	}
	for _, c := range expansions {
		m := upstreamMeta(c, resp.Mode)
		m.LegalExpansionRelation = strings.TrimSpace(c.Source.LegalExpansionRelation)
		if m.LegalExpansionRelation == "" {
			m.LegalExpansionRelation = "văn bản liên quan"
		}
		fed.expansions = append(fed.expansions, m)
	}
	fed.note = resp.LegalRelatedNote
	logger.Infof(ctx, "[Tool][SearchKnowledge] Upstream returned %d ranked (%d duplicates of local rows dropped), %d expansion",
		len(ranked), dropped, len(expansions))
	return fed
}

func upstreamMeta(c UpstreamCandidate, mode string) *searchResultWithMeta {
	queryType := c.Source.QueryType
	if queryType == "" {
		queryType = mode
	}
	return &searchResultWithMeta{
		SearchResult:    c.Result,
		QueryType:       queryType,
		KnowledgeBaseID: c.Result.KnowledgeBaseID,
		Upstream:        c.Source,
	}
}

// rankFederated ranks local and upstream candidates together. With a
// rerank model every candidate is scored by it (upstream rows on the model
// score alone, see applyModelRerankScores); without one, or when it fails,
// the two lists are interleaved by rank (ReciprocalRankFusion), never by
// their raw scores, which are not comparable.
func (t *SearchKnowledgeTool) rankFederated(
	ctx context.Context, query string, local, upstream []*searchResultWithMeta,
) ([]*searchResultWithMeta, int) {
	combined := make([]*searchResultWithMeta, 0, len(local)+len(upstream))
	combined = append(combined, local...)
	combined = append(combined, upstream...)
	if t.rerankModel != nil {
		scores, err := t.rerankScores(ctx, query, combined)
		if err == nil {
			out := t.applyModelRerankScores(combined, scores, t.rerankThreshold(),
				t.searchTargets.HasRecallThresholdOverride())
			logger.Infof(ctx, "[Tool][SearchKnowledge] Joint rerank kept %d/%d (%d upstream candidates)",
				len(out), len(combined), len(upstream))
			if len(out) == 0 {
				return out, len(combined)
			}
			return out, 0
		}
		logger.Warnf(ctx, "[Tool][SearchKnowledge] Joint rerank failed, interleaving by rank: %v", err)
	}
	return fuseByRank(local, upstream), 0
}

// fuseByRank interleaves the local rows (by their score) and the upstream
// rows (in the upstream's order) with reciprocal-rank fusion.
func fuseByRank(local, upstream []*searchResultWithMeta) []*searchResultWithMeta {
	sortedLocal := append([]*searchResultWithMeta(nil), local...)
	sort.SliceStable(sortedLocal, func(i, j int) bool {
		if sortedLocal[i].Score != sortedLocal[j].Score {
			return sortedLocal[i].Score > sortedLocal[j].Score
		}
		return sortedLocal[i].KnowledgeID < sortedLocal[j].KnowledgeID
	})
	metaByID := make(map[string]*searchResultWithMeta, len(local)+len(upstream))
	rows := func(list []*searchResultWithMeta) []*types.SearchResult {
		out := make([]*types.SearchResult, 0, len(list))
		for _, m := range list {
			if _, dup := metaByID[m.ID]; dup {
				continue
			}
			metaByID[m.ID] = m
			out = append(out, m.SearchResult)
		}
		return out
	}
	fused := ReciprocalRankFusion(rows(sortedLocal), rows(upstream))
	out := make([]*searchResultWithMeta, 0, len(fused))
	for _, r := range fused {
		m := *metaByID[r.ID]
		m.SearchResult = r
		out = append(out, &m)
	}
	return out
}

// expandFederated runs local legal expansion on the local hits only (the
// catalogue lookup takes local knowledge ids) and appends the upstream's
// expansion rows when at least one upstream ranked row survived the cut;
// both together stay within legalExpansionMaxResults, local first. The
// upstream's related-documents note is merged under the same condition.
func (t *SearchKnowledgeTool) expandFederated(
	ctx context.Context, fed *federatedSearch, query, mode string, kbModes map[string]kbSearchMode,
	kbList []*types.KnowledgeBase, kbTypeMap map[string]string, searchTargets types.SearchTargets,
	final []*searchResultWithMeta, topK int, vectorThreshold, keywordThreshold float64,
) ([]*searchResultWithMeta, string) {
	var localFinal []*searchResultWithMeta
	upKept := 0
	for _, r := range final {
		if r.Upstream != nil {
			upKept++
		} else {
			localFinal = append(localFinal, r)
		}
	}
	out := append([]*searchResultWithMeta(nil), final...)
	var note string
	localExp := 0
	if len(localFinal) > 0 {
		expanded, localNote := t.expandLegalRelations(ctx, query, mode, kbModes, kbList, kbTypeMap,
			searchTargets, localFinal, topK, vectorThreshold, keywordThreshold)
		if len(expanded) > len(localFinal) {
			added := expanded[len(localFinal):]
			localExp = len(added)
			out = append(out, added...)
		}
		note = localNote
	}
	if upKept == 0 {
		return out, note
	}
	room := legalExpansionMaxResults - localExp
	if room > 0 && len(fed.expansions) > 0 {
		present := make([]*types.SearchResult, 0, len(out))
		heldKnowledge := make(map[string]bool, len(out))
		for _, r := range out {
			present = append(present, r.SearchResult)
			heldKnowledge[r.KnowledgeID] = true
		}
		candidates := make([]UpstreamCandidate, 0, len(fed.expansions))
		byID := make(map[string]*searchResultWithMeta, len(fed.expansions))
		for _, m := range fed.expansions {
			if heldKnowledge[m.KnowledgeID] {
				continue
			}
			candidates = append(candidates, UpstreamCandidate{Result: m.SearchResult, Source: m.Upstream})
			byID[m.ID] = m
		}
		kept, _ := DropUpstreamDuplicates(present, candidates)
		for _, c := range kept {
			if room == 0 {
				break
			}
			out = append(out, byID[c.Result.ID])
			room--
		}
	}
	return out, MergeLegalRelatedNotes(note, fed.note)
}

// annotate records the upstream status in the tool data: Data["upstream"]
// always, Data["upstream_unavailable"] when the call failed.
func (f *federatedSearch) annotate(data map[string]interface{}, final []*searchResultWithMeta) {
	if f == nil || data == nil {
		return
	}
	st := f.status
	for _, r := range final {
		if r.Upstream != nil && !r.Upstream.LegalExpansion {
			st.Kept++
		}
	}
	data["upstream"] = st.Map()
	if st.Unavailable {
		data["upstream_unavailable"] = true
	}
}

// markUpstreamRow adds the upstream origin and what the upstream reported
// (KB name, catalogue id, citation, current wording) to an output row; the
// row keeps the local rows' keys.
func markUpstreamRow(row map[string]interface{}, src *types.FederationSearchResult, queries []string) {
	row["origin"] = UpstreamOrigin
	row["origin_label"] = UpstreamOriginLabel
	row["knowledge_base_name"] = src.KnowledgeBaseName
	if src.LegalDocumentID != "" {
		row["legal_document_id"] = src.LegalDocumentID
	}
	if _, ok := row["legal_cite"]; !ok && src.LegalCite != "" {
		row["legal_cite"] = src.LegalCite
	}
	if _, ok := row["source_url"]; !ok && src.SourceURL != "" {
		row["source_url"] = src.SourceURL
	}
	if text := strings.TrimSpace(src.ModelContent); text != "" {
		row["model_content"] = src.ModelContent
		if _, snippet := row["match_snippet"]; snippet && len(queries) > 0 {
			row["model_match"] = extractSnippetForQueries(src.ModelContent, queries)
		}
		if _, short := row["content_head"]; short {
			row["content_head"] = searchContentHead(src.ModelContent, searchHeadMaxRunes)
		}
	}
	existing, _ := row["knowledge_metadata"].(string)
	row["knowledge_metadata"] = upstreamRowNote(src.KnowledgeBaseName, existing)
}

// upstreamEmptyStatement extends the empty-search statement with what the
// upstream did, so "nothing found" never reads as "the law says nothing"
// when the central store could not be asked.
func upstreamEmptyStatement(data map[string]interface{}) string {
	st, _ := data["upstream"].(map[string]interface{})
	if st == nil {
		return ""
	}
	if unavailable, _ := st["unavailable"].(bool); unavailable {
		return " The central legal store (" + UpstreamOriginLabel + ") could not be reached, so national " +
			"legal documents were NOT searched: this empty result does not mean the law says nothing on the " +
			"question. Tell the user the central store is unavailable right now and to try again later."
	}
	if ok, _ := st["ok"].(bool); ok {
		return " The central legal store (" + UpstreamOriginLabel + ") was searched too and returned nothing relevant."
	}
	return ""
}
