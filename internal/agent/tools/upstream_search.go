package tools

// Federated search, province side (docs/plans/2026-11-09-multi-server-federation-plan.md
// §4.2–4.4): every knowledge search whose scope covers the platform public
// knowledge bases as a class also asks the upstream (central) server, in
// parallel, and merges its passages into one ranking. The helpers here work
// on *types.SearchResult so the non-agent chat pipeline (block C2) can reuse
// them; SearchKnowledgeTool wires them in search_knowledge.go.
//
// Upstream ids carry types.FederationUpstreamIDPrefix ("tw-") from the
// moment they are converted, so no local lookup (chunk, knowledge, KB,
// tenant, current wording, legal catalogue) is ever made with them: every
// helper that would look one up skips ids for which
// types.IsFederationUpstreamID is true.

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/searchutil"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	// UpstreamOrigin marks a row, reference or tool result that came from
	// the upstream server ("origin" key).
	UpstreamOrigin = "upstream"
	// UpstreamOriginLabel is the user-facing name of the upstream corpus
	// ("origin_label" key).
	UpstreamOriginLabel = "Kho pháp luật trung ương"
	// UpstreamUnavailableWarning is the fixed sentence code appends to an
	// answer when an upstream attempt of the turn failed without a successful
	// retry (agent.upstreamAttemptsLeftGap).
	UpstreamUnavailableWarning = "Lưu ý: hiện chưa kết nối được Kho pháp luật trung ương, nên nội dung trên " +
		"chỉ dựa trên tài liệu tại máy chủ này và có thể thiếu quy định của trung ương."
	// upstreamSourceNote is what the model reads in a row's metadata: it
	// names the source so the answer can say where a provision came from.
	upstreamSourceNote = "Nguồn: " + UpstreamOriginLabel + " (máy chủ cấp trên)"
	// upstreamWaitCap bounds the wait for the upstream answer even when a
	// client ignores its own timeout. It is a floor: when the client reports
	// its configured timeout (upstreamCallTimeouter), the wait is at least
	// that timeout plus upstreamWaitSlack, so an admin who raises
	// federation.upstream_timeout_ms (default 10 s, max 60 s) is followed.
	upstreamWaitCap = 15 * time.Second
	// upstreamWaitSlack lets the client time out first (its error says why)
	// before the wait gives up on it.
	upstreamWaitSlack = 2 * time.Second
	// rrfK is the reciprocal-rank-fusion constant (Cormack et al.).
	rrfK = 60
)

// Reasons of a failed upstream attempt (UpstreamStatus.Reason).
const (
	UpstreamReasonUnavailable = "unavailable" // timeout, transport, 5xx, open circuit
	UpstreamReasonRejected    = "rejected"    // the upstream answered 4xx
	UpstreamReasonCanceled    = "canceled"    // the turn was canceled
	UpstreamReasonDisabled    = "disabled"    // switched off between Enabled and the call
)

// UpstreamStatus is what one search or read knows about its upstream call;
// tool results carry it as Data["upstream"] (Map).
type UpstreamStatus struct {
	// Asked: the upstream was called.
	Asked bool
	// OK: it answered.
	OK bool
	// Count: ranked passages it returned (expansion rows not counted);
	// Kept: how many of them made the final cut.
	Count int
	Kept  int
	// Unavailable: the call failed; Reason says how.
	Unavailable bool
	Reason      string
}

// Map is the JSON shape of the status (Data["upstream"]).
func (s UpstreamStatus) Map() map[string]interface{} {
	m := map[string]interface{}{
		"asked":       s.Asked,
		"ok":          s.OK,
		"count":       s.Count,
		"kept":        s.Kept,
		"unavailable": s.Unavailable,
	}
	if s.Reason != "" {
		m["reason"] = s.Reason
	}
	return m
}

// UpstreamFailureReason classifies an upstream error; "" for nil.
func UpstreamFailureReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, types.ErrFederationUpstreamDisabled):
		return UpstreamReasonDisabled
	case errors.Is(err, context.Canceled):
		return UpstreamReasonCanceled
	case errors.Is(err, types.ErrFederationUpstreamUnavailable), errors.Is(err, context.DeadlineExceeded):
		return UpstreamReasonUnavailable
	default:
		return UpstreamReasonRejected
	}
}

// NewUpstreamStatus summarizes a finished search call. A call that found
// the upstream switched off in the meantime counts as not asked.
func NewUpstreamStatus(resp *types.FederationSearchResponse, err error) UpstreamStatus {
	if errors.Is(err, types.ErrFederationUpstreamDisabled) {
		return UpstreamStatus{}
	}
	st := UpstreamStatus{Asked: true}
	if err != nil || resp == nil {
		st.Unavailable = true
		st.Reason = UpstreamFailureReason(err)
		if st.Reason == "" {
			st.Reason = UpstreamReasonUnavailable
		}
		return st
	}
	st.OK = true
	for _, r := range resp.Results {
		if r.SearchResult != nil && !r.LegalExpansion {
			st.Count++
		}
	}
	return st
}

// UpstreamSearchCall is an upstream search running in the background.
type UpstreamSearchCall struct {
	done chan struct{}
	resp *types.FederationSearchResponse
	err  error
	// limit bounds Wait (upstreamWaitLimit); zero = upstreamWaitCap.
	limit time.Duration
}

// upstreamCallTimeouter is implemented by the federation client: the
// timeout one search or read is given (federation.upstream_timeout_ms).
type upstreamCallTimeouter interface {
	CallTimeout(ctx context.Context) time.Duration
}

// upstreamWaitLimit is how long Wait may block: upstreamWaitCap, or the
// client's configured timeout plus upstreamWaitSlack when that is longer.
func upstreamWaitLimit(ctx context.Context, up interfaces.FederationUpstream) time.Duration {
	limit := upstreamWaitCap
	if t, ok := up.(upstreamCallTimeouter); ok {
		if d := t.CallTimeout(ctx) + upstreamWaitSlack; d > limit {
			limit = d
		}
	}
	return limit
}

// StartUpstreamSearch starts the upstream search at once and returns
// without waiting; Wait collects the answer. query must be the resolved
// query (abbreviations expanded): the upstream searches it literally.
func StartUpstreamSearch(
	ctx context.Context, up interfaces.FederationUpstream, query, mode string, limit int,
) *UpstreamSearchCall {
	call := &UpstreamSearchCall{done: make(chan struct{}), limit: upstreamWaitLimit(ctx, up)}
	go func() {
		defer close(call.done)
		defer func() {
			if p := recover(); p != nil {
				call.resp, call.err = nil, types.ErrFederationUpstreamUnavailable
			}
		}()
		call.resp, call.err = up.Search(ctx, &types.FederationSearchRequest{Query: query, Mode: mode, Limit: limit})
	}()
	return call
}

// Wait returns the upstream answer. It never blocks past ctx or the
// call's wait limit (upstreamWaitLimit: never shorter than the client's
// configured timeout); a call still running then counts as unavailable.
func (c *UpstreamSearchCall) Wait(ctx context.Context) (*types.FederationSearchResponse, error) {
	if c == nil {
		return nil, types.ErrFederationUpstreamDisabled
	}
	limit := c.limit
	if limit <= 0 {
		limit = upstreamWaitCap
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-c.done:
		return c.resp, c.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, types.ErrFederationUpstreamUnavailable
	}
}

// UpstreamCandidate is one upstream passage converted for local ranking:
// Result has prefixed ids and is never shared with the response; Source
// keeps what only the upstream knows (current wording, catalogue identity,
// KB name, expansion relation).
type UpstreamCandidate struct {
	Result *types.SearchResult
	Source *types.FederationSearchResult
}

// UpstreamSearchResult converts an upstream row into a local search row:
// ids prefixed, origin marked in Metadata, image info dropped (its URLs are
// the upstream's own storage, which the browser cannot reach).
func UpstreamSearchResult(src *types.FederationSearchResult) *types.SearchResult {
	if src == nil || src.SearchResult == nil {
		return nil
	}
	r := *src.SearchResult
	r.ID = types.FederationUpstreamID(r.ID)
	r.KnowledgeID = types.FederationUpstreamID(r.KnowledgeID)
	r.KnowledgeBaseID = types.FederationUpstreamID(r.KnowledgeBaseID)
	r.ParentChunkID = types.FederationUpstreamID(r.ParentChunkID)
	if len(r.SubChunkID) > 0 {
		subs := make([]string, len(r.SubChunkID))
		for i, id := range r.SubChunkID {
			subs[i] = types.FederationUpstreamID(id)
		}
		r.SubChunkID = subs
	}
	r.ImageInfo = ""
	meta := make(map[string]string, len(r.Metadata)+4)
	for k, v := range r.Metadata {
		meta[k] = v
	}
	meta["origin"] = UpstreamOrigin
	meta["origin_label"] = UpstreamOriginLabel
	if src.KnowledgeBaseName != "" {
		meta["knowledge_base_name"] = src.KnowledgeBaseName
	}
	if src.LegalDocumentID != "" {
		meta["legal_document_id"] = src.LegalDocumentID
	}
	if src.SourceURL != "" {
		meta["source_url"] = src.SourceURL
	}
	r.Metadata = meta
	return &r
}

// UpstreamCandidates splits an upstream answer into its relevance-ranked
// passages (in the upstream's rank order) and the legal-expansion passages
// it appended after them.
func UpstreamCandidates(resp *types.FederationSearchResponse) (ranked, expansions []UpstreamCandidate) {
	if resp == nil {
		return nil, nil
	}
	rows := make([]*types.FederationSearchResult, 0, len(resp.Results))
	for i := range resp.Results {
		if resp.Results[i].SearchResult != nil {
			rows = append(rows, &resp.Results[i])
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].LegalExpansion != rows[j].LegalExpansion {
			return !rows[i].LegalExpansion
		}
		if rows[i].Rank > 0 && rows[j].Rank > 0 {
			return rows[i].Rank < rows[j].Rank
		}
		return false
	})
	for _, src := range rows {
		c := UpstreamCandidate{Result: UpstreamSearchResult(src), Source: src}
		if src.LegalExpansion {
			expansions = append(expansions, c)
		} else {
			ranked = append(ranked, c)
		}
	}
	return ranked, expansions
}

// FederatedDedupKeys are the keys under which a local row and an upstream
// row count as the same passage (a province may hold its own copy of a
// national document):
//   - "sig:<hash>": the same normalized text (searchutil.BuildContentSignature,
//     the key the local dedupe already uses);
//   - "legal:<vbpl id>|<citation>": the same provision of the same catalogue
//     document, when both sides know it. Chunk boundaries differ between two
//     ingests of one document, so this catches copies whose text does not
//     hash alike. Appendix chunks and chunks without a citation never get it
//     (their citation does not identify one provision).
//
// legalDocID / cite override what the row's chunk metadata says (the
// upstream reports both explicitly); "" falls back to the metadata.
func FederatedDedupKeys(r *types.SearchResult, legalDocID, cite string) []string {
	if r == nil {
		return nil
	}
	var keys []string
	if sig := searchutil.BuildContentSignature(r.Content); sig != "" {
		keys = append(keys, "sig:"+sig)
	}
	meta := legalMetadataFromJSON(r.ChunkMetadata)
	if meta != nil && meta.Appendix != "" {
		return keys
	}
	if legalDocID == "" && meta != nil {
		legalDocID = meta.SourceDocID
	}
	if cite == "" && meta != nil {
		cite = meta.Citation()
	}
	legalDocID = strings.TrimSpace(legalDocID)
	cite = strings.ToLower(strings.Join(strings.Fields(cite), " "))
	if legalDocID != "" && cite != "" {
		keys = append(keys, "legal:"+legalDocID+"|"+cite)
	}
	return keys
}

// DropUpstreamDuplicates removes the upstream candidates that duplicate a
// local row (FederatedDedupKeys) or an earlier upstream candidate: on a
// duplicate the LOCAL row wins, it is the province's own reviewed copy and
// reads without a network hop. It returns the candidates kept, in order,
// and how many were dropped.
func DropUpstreamDuplicates(local []*types.SearchResult, upstream []UpstreamCandidate) ([]UpstreamCandidate, int) {
	seen := make(map[string]bool, 2*len(local))
	for _, r := range local {
		for _, k := range FederatedDedupKeys(r, "", "") {
			seen[k] = true
		}
	}
	kept := make([]UpstreamCandidate, 0, len(upstream))
	dropped := 0
	for _, c := range upstream {
		if c.Result == nil {
			continue
		}
		var legalID, cite string
		if c.Source != nil {
			legalID, cite = c.Source.LegalDocumentID, c.Source.LegalCite
		}
		keys := FederatedDedupKeys(c.Result, legalID, cite)
		dup := false
		for _, k := range keys {
			if seen[k] {
				dup = true
				break
			}
		}
		if dup {
			dropped++
			continue
		}
		for _, k := range keys {
			seen[k] = true
		}
		kept = append(kept, c)
	}
	return kept, dropped
}

// ReciprocalRankFusion interleaves ranked lists whose scores are not
// comparable (local retrieval scores vs the upstream's own composite): each
// row scores Σ 1/(rrfK + rank) over the lists it is in, ties go to the
// earlier list (local first). It returns copies in fused order whose Score
// is the fused score rescaled to (0, 1], best = 1, so later steps (MMR,
// sorting) keep working on one scale. Rows are matched across lists by ID.
func ReciprocalRankFusion(lists ...[]*types.SearchResult) []*types.SearchResult {
	type fused struct {
		row   *types.SearchResult
		score float64
		list  int
		rank  int
	}
	byID := map[string]*fused{}
	var order []*fused
	for li, list := range lists {
		for rank, r := range list {
			if r == nil {
				continue
			}
			f := byID[r.ID]
			if f == nil {
				cp := *r
				f = &fused{row: &cp, list: li, rank: rank}
				byID[r.ID] = f
				order = append(order, f)
			}
			f.score += 1.0 / float64(rrfK+rank+1)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].score != order[j].score {
			return order[i].score > order[j].score
		}
		if order[i].rank != order[j].rank {
			return order[i].rank < order[j].rank
		}
		return order[i].list < order[j].list
	})
	out := make([]*types.SearchResult, len(order))
	for i, f := range order {
		f.row.Score = f.score / order[0].score
		out[i] = f.row
	}
	return out
}

// MergeLegalRelatedNotes joins the local and the upstream "Văn bản liên
// quan …" notes: one header line, each catalogue line once.
func MergeLegalRelatedNotes(local, upstream string) string {
	local, upstream = strings.TrimSpace(local), strings.TrimSpace(upstream)
	if upstream == "" {
		return local
	}
	if local == "" {
		return upstream
	}
	split := func(note string) (string, []string) {
		lines := strings.Split(note, "\n")
		if len(lines) > 0 && !strings.HasPrefix(strings.TrimSpace(lines[0]), "-") {
			return lines[0], lines[1:]
		}
		return "", lines
	}
	header, lines := split(local)
	upHeader, upLines := split(upstream)
	if header == "" {
		header = upHeader
	}
	seen := map[string]bool{}
	var out []string
	if header != "" {
		out = append(out, header)
	}
	for _, l := range append(lines, upLines...) {
		key := strings.TrimSpace(l)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// upstreamIDKeys are the keys of an upstream tool result (read_document /
// search_document_section data, any depth) whose values are ids of the
// upstream server and get the prefix.
var upstreamIDKeys = map[string]bool{
	"id":                 true,
	"chunk_id":           true,
	"chunk_ids":          true,
	"faq_id":             true,
	"parent_chunk_id":    true,
	"knowledge_id":       true,
	"knowledge_ids":      true,
	"knowledge_base_id":  true,
	"knowledge_base_ids": true,
	"knowledge_base":     true,
	"kb_id":              true,
}

// PrefixUpstreamIDs returns a deep copy of an upstream tool result's data
// with every id under upstreamIDKeys prefixed, and the ids it prefixed
// (unprefixed, for rewriting the text output). The input is not modified
// (it may sit in the read cache).
func PrefixUpstreamIDs(data map[string]interface{}) (map[string]interface{}, []string) {
	seen := map[string]bool{}
	var ids []string
	prefix := func(v string) string {
		v = strings.TrimSpace(v)
		if v == "" || types.IsFederationUpstreamID(v) {
			return v
		}
		if !seen[v] {
			seen[v] = true
			ids = append(ids, v)
		}
		return types.FederationUpstreamID(v)
	}
	var walk func(key string, v interface{}) interface{}
	walk = func(key string, v interface{}) interface{} {
		switch t := v.(type) {
		case map[string]interface{}:
			out := make(map[string]interface{}, len(t))
			for k, val := range t {
				out[k] = walk(k, val)
			}
			return out
		case []map[string]interface{}:
			out := make([]map[string]interface{}, len(t))
			for i, val := range t {
				out[i], _ = walk(key, val).(map[string]interface{})
			}
			return out
		case []interface{}:
			out := make([]interface{}, len(t))
			for i, val := range t {
				out[i] = walk(key, val)
			}
			return out
		case []string:
			if !upstreamIDKeys[key] {
				return append([]string(nil), t...)
			}
			out := make([]string, len(t))
			for i, val := range t {
				out[i] = prefix(val)
			}
			return out
		case string:
			if upstreamIDKeys[key] {
				return prefix(t)
			}
			return t
		default:
			return v
		}
	}
	out, _ := walk("", data).(map[string]interface{})
	if out == nil {
		out = map[string]interface{}{}
	}
	return out, ids
}

// prefixIDsInText rewrites the upstream ids of a tool's text output.
func prefixIDsInText(text string, ids []string) string {
	if text == "" || len(ids) == 0 {
		return text
	}
	sorted := append([]string(nil), ids...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	pairs := make([]string, 0, 2*len(sorted))
	for _, id := range sorted {
		pairs = append(pairs, id, types.FederationUpstreamID(id))
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// upstreamRowNote is the metadata line the model reads for an upstream row.
func upstreamRowNote(kbName, existing string) string {
	note := upstreamSourceNote
	if kbName = strings.TrimSpace(kbName); kbName != "" {
		note += ", kho " + kbName
	}
	if existing = strings.TrimSpace(existing); existing != "" {
		note += "\n" + existing
	}
	return note
}

// Exported for the non-agent chat pipeline (block C2), which shares the
// assistant path's fixed texts and reference shape.
const (
	// UpstreamUnavailableWarningBlock is what code appends to an answer
	// when the turn's upstream search failed (UpstreamUnavailableWarning in
	// a separated, italic block).
	UpstreamUnavailableWarningBlock = "\n\n---\n_" + UpstreamUnavailableWarning + "_\n"
	// UpstreamUngroundedAnswer is the fixed "no evidence" reply of a turn
	// that found nothing AND could not reach the upstream: "nothing found"
	// would then be a false statement about the law.
	UpstreamUngroundedAnswer = "Hiện chưa kết nối được Kho pháp luật trung ương nên chưa tra được căn cứ " +
		"cho câu hỏi này; tài liệu tại máy chủ này cũng không có nội dung phù hợp. " +
		"Vui lòng thử lại sau ít phút."
)

// UpstreamRowNote is the metadata line the model reads for an upstream row
// (source label, KB name, then the row's own validity note).
func UpstreamRowNote(kbName, existing string) string { return upstreamRowNote(kbName, existing) }

// upstreamReferenceKeys are the metadata keys of an upstream reference.
var upstreamReferenceKeys = []string{"origin", "origin_label", "knowledge_base_name", "legal_document_id", "legal_cite", "source_url"}

// UpstreamReference is the reference (the chat's stored/streamed source)
// of an upstream row, in exactly the shape the assistant path gives it
// (search_knowledge row → agent.chunkRowsAsReferences): the same fields and
// metadata keys, so the frontend has one code path. r is the converted row
// (prefixed ids); src what the upstream reported about it, nil for a row
// taken from an earlier turn's references (its metadata is then reused).
func UpstreamReference(r *types.SearchResult, src *types.FederationSearchResult) *types.SearchResult {
	if r == nil {
		return nil
	}
	ref := &types.SearchResult{
		ID:              r.ID,
		Content:         r.Content,
		KnowledgeID:     r.KnowledgeID,
		KnowledgeBaseID: r.KnowledgeBaseID,
		KnowledgeTitle:  r.KnowledgeTitle,
		// no ChunkType: a search_knowledge row carries none either
		Score:           r.Score,
		ChunkIndex:      r.ChunkIndex,
		KnowledgeSource: UpstreamOrigin,
		Metadata:        map[string]string{"origin": UpstreamOrigin},
	}
	vals := map[string]string{"origin_label": UpstreamOriginLabel}
	if src != nil {
		vals["knowledge_base_name"] = src.KnowledgeBaseName
		vals["legal_document_id"] = src.LegalDocumentID
		// the row's own legal metadata first, then what the upstream said
		// (markUpstreamRow after addLegalCitation)
		if meta := legalMetadataFromJSON(r.ChunkMetadata); meta != nil {
			vals["legal_cite"] = meta.Citation()
			vals["source_url"] = meta.SourceURL()
		}
		if vals["legal_cite"] == "" {
			vals["legal_cite"] = src.LegalCite
		}
		if vals["source_url"] == "" {
			vals["source_url"] = src.SourceURL
		}
	} else {
		for _, k := range upstreamReferenceKeys[1:] {
			if v := r.Metadata[k]; v != "" {
				vals[k] = v
			}
		}
	}
	for _, k := range upstreamReferenceKeys[1:] {
		if v := strings.TrimSpace(vals[k]); v != "" {
			ref.Metadata[k] = vals[k]
		}
	}
	return ref
}
