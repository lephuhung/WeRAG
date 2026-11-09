package chatpipeline

// Federated search on the quick-answer pipeline (block C2 of
// docs/plans/2026-11-09-multi-server-federation-plan.md, §4.2–4.4). It
// behaves like the assistant path (agent/tools/search_knowledge_federated.go)
// and reuses its helpers:
//
//   - PluginSearch asks the upstream (central) server in parallel with the
//     local targets, once, with the turn's retrieval query (RewriteQuery:
//     after rewrite and abbreviation resolution), when the turn's scope
//     covers the platform public bases as a class (ChatManage.UpstreamInScope).
//   - Its rows join SearchResult with "tw-" ids; duplicates of local rows are
//     dropped (the local copy wins). Legal-expansion rows are left out: this
//     pipeline has no legal expansion of its own.
//   - The rerank stage ranks the union; an upstream row ranks on the model
//     score alone (its upstream score is not comparable). Without a rerank
//     model, or when it fails, local and upstream rows are interleaved by
//     rank (ReciprocalRankFusion), never by raw scores.
//   - No later stage looks a "tw-" id up in this server's database; the
//     upstream row carries its current wording, legal identity, validity note
//     and source URL (ChatManage.Upstream.Sources).

import (
	"context"
	"sort"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/types"
)

// upstreamAsked reports whether this turn's search asks the upstream.
// MCP turns (types.NoUpstreamFanOut) never do: a server never forwards a
// request it serves for another server.
func (p *PluginSearch) upstreamAsked(ctx context.Context, chatManage *types.ChatManage) bool {
	return p.upstream != nil && chatManage.UpstreamInScope && !types.NoUpstreamFanOut(ctx) &&
		p.upstream.Enabled(ctx)
}

// upstreamSearchLimit is the number of upstream passages asked for: the
// turn's final top-k (the union is cut to it after rerank), within the
// federation contract's 1..FederationSearchMaxLimit.
func upstreamSearchLimit(chatManage *types.ChatManage) int {
	n := chatManage.RerankTopK
	if n <= 0 || n > types.FederationSearchMaxLimit {
		n = types.FederationSearchMaxLimit
	}
	return n
}

// mergeUpstream waits for the upstream answer and adds its ranked rows to
// SearchResult; it records the turn's upstream state either way.
func (p *PluginSearch) mergeUpstream(ctx context.Context, chatManage *types.ChatManage, call *tools.UpstreamSearchCall) {
	resp, err := call.Wait(ctx)
	st := tools.NewUpstreamStatus(resp, err)
	if !st.Asked {
		return // switched off in the meantime
	}
	turn := &types.UpstreamTurn{
		Asked: true, OK: st.OK, Unavailable: st.Unavailable, Reason: st.Reason, Count: st.Count,
		Sources: map[string]*types.FederationSearchResult{},
	}
	chatManage.Upstream = turn
	if !st.OK {
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		pipelineWarn(ctx, "Search", "upstream_unavailable", map[string]interface{}{
			"reason": st.Reason,
			"error":  errText,
		})
		return
	}
	ranked, expansions := tools.UpstreamCandidates(resp)
	kept, dropped := tools.DropUpstreamDuplicates(chatManage.SearchResult, ranked)
	turn.Dropped = dropped
	turn.ExpansionDropped = len(expansions)
	for _, c := range kept {
		turn.Sources[c.Result.ID] = c.Source
		chatManage.SearchResult = append(chatManage.SearchResult, c.Result)
	}
	pipelineInfo(ctx, "Search", "upstream_result", map[string]interface{}{
		"ranked":             len(ranked),
		"kept":               len(kept),
		"duplicates_dropped": dropped,
		"expansion_dropped":  len(expansions),
	})
}

// isUpstreamRow reports a row of the upstream server ("tw-" id), from this
// turn's search or an earlier turn's references.
func isUpstreamRow(r *types.SearchResult) bool {
	return r != nil && types.IsFederationUpstreamID(r.ID)
}

// hasUpstreamRows reports whether results hold an upstream row.
func hasUpstreamRows(results []*types.SearchResult) bool {
	for _, r := range results {
		if isUpstreamRow(r) {
			return true
		}
	}
	return false
}

// splitUpstreamRows separates upstream rows from local ones, order kept.
func splitUpstreamRows(results []*types.SearchResult) (local, upstream []*types.SearchResult) {
	for _, r := range results {
		if isUpstreamRow(r) {
			upstream = append(upstream, r)
		} else {
			local = append(local, r)
		}
	}
	return local, upstream
}

// localIDs drops the upstream ids: they never reach a local lookup.
func localIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !types.IsFederationUpstreamID(id) {
			out = append(out, id)
		}
	}
	return out
}

// fuseUpstreamByRank interleaves local and upstream rows by rank when no
// rerank model scored them: local rows by their own score, upstream rows
// in the upstream's order (their order in results). Results without an
// upstream row come back unchanged.
func fuseUpstreamByRank(results []*types.SearchResult) []*types.SearchResult {
	if !hasUpstreamRows(results) {
		return results
	}
	local, upstream := splitUpstreamRows(results)
	sort.SliceStable(local, func(i, j int) bool {
		if local[i].Score != local[j].Score {
			return local[i].Score > local[j].Score
		}
		return local[i].KnowledgeID < local[j].KnowledgeID
	})
	return tools.ReciprocalRankFusion(local, upstream)
}

// upstreamPromptRow adds to a model-context row what the model must read
// for an upstream row: the source label (and the upstream's validity note)
// as metadata, and the provision citation.
func upstreamPromptRow(row map[string]interface{}, r *types.SearchResult, src *types.FederationSearchResult) {
	ref := tools.UpstreamReference(r, src)
	kbName := ref.Metadata["knowledge_base_name"]
	row["knowledge_metadata"] = tools.UpstreamRowNote(kbName, r.KnowledgeCustomMetadata)
	if cite := ref.Metadata["legal_cite"]; cite != "" {
		row["legal_cite"] = cite
	}
}

// PipelineReferences is what a turn emits and stores as its references:
// the merged results, upstream rows in the assistant path's reference
// shape (tools.UpstreamReference).
func PipelineReferences(chatManage *types.ChatManage) []*types.SearchResult {
	if chatManage == nil {
		return nil
	}
	if !hasUpstreamRows(chatManage.MergeResult) {
		return chatManage.MergeResult
	}
	out := make([]*types.SearchResult, 0, len(chatManage.MergeResult))
	for _, r := range chatManage.MergeResult {
		if isUpstreamRow(r) {
			out = append(out, tools.UpstreamReference(r, chatManage.Upstream.Source(r.ID)))
			continue
		}
		out = append(out, r)
	}
	return out
}

// upstreamStatusData is the turn's upstream status in the assistant
// tools' JSON shape (Data["upstream"], Data["upstream_unavailable"]); nil
// when the upstream was not asked.
func upstreamStatusData(chatManage *types.ChatManage) (map[string]interface{}, bool) {
	if chatManage == nil || chatManage.Upstream == nil || !chatManage.Upstream.Asked {
		return nil, false
	}
	u := chatManage.Upstream
	st := tools.UpstreamStatus{Asked: true, OK: u.OK, Count: u.Count, Unavailable: u.Unavailable, Reason: u.Reason}
	for _, r := range chatManage.MergeResult {
		if u.Sources[r.ID] != nil {
			st.Kept++
		}
	}
	return st.Map(), u.Unavailable
}
