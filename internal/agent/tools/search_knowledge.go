package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/models/rerank"
	"github.com/Tencent/WeKnora/internal/searchutil"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Retrieval modes accepted by search_knowledge.
const (
	SearchModeHybrid   = "hybrid"
	SearchModeSemantic = "semantic"
	SearchModeKeyword  = "keyword"
)

const (
	searchKnowledgeDefaultLimit = 10
	// searchKnowledgeMaxLimit caps the chunks one call returns to the model.
	// Raising limit to 15-20 multiplied each result's size without finding
	// more: the next call reads further with read_document instead.
	searchKnowledgeMaxLimit = 10
	// searchKnowledgeCandidatePool is the retrieval pool when the config
	// sets none, and the pool a pattern filter (grep_chunks) narrows.
	searchKnowledgeCandidatePool = 30
)

// defaultSearchFullContentTop is how many top-ranked chunks carry their full
// text to the model. Lower-ranked chunks carry the match snippet and the
// first searchHeadMaxRunes characters; read_document fetches the rest. The
// structured rows the UI shows as references keep the full content.
const (
	defaultSearchFullContentTop = 5
	searchHeadMaxRunes          = 240
)

// searchSnippetOnlyNote tells the model how to read a shortened result.
const searchSnippetOnlyNote = "Results ranked %d+ show a snippet only; " +
	"use read_document(id, query) for their full text."

var searchKnowledgeTool = BaseTool{
	name: ToolSearchKnowledge,
	description: "Search every bound knowledge base in one call and return the most relevant chunks. mode \"hybrid\" (default) " +
		"combines semantic and keyword retrieval; \"semantic\" ranks by meaning and tolerates paraphrase; \"keyword\" " +
		"matches literal terms (identifiers, error codes, exact names). A base without the requested index is searched " +
		"with the one it has (reported as a mode fallback).\n" +
		"In hybrid and semantic mode write query as one complete natural-language question that names the subject and " +
		"what you want to know (\"Why does Echo use open-weight models to cut cost?\"), not a keyword list: a relevance " +
		"model ranks by meaning. When nothing passes the relevance check, rephrase with the documents' own terms " +
		"(the same query in another mode rarely helps); for identifiers retry with mode=keyword.\n" +
		"Each chunk has a cN handle in a dN document: read_document(id=dN) reads around it. Retrieval matches chunk " +
		"text, so find a document by title or file name with list_documents(keyword=...).",
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {
      "type": "string",
      "description": "A complete natural-language question, not a keyword list; exact terms when mode is keyword",
      "minLength": 1
    },
    "mode": {
      "type": "string",
      "enum": ["hybrid", "semantic", "keyword"],
      "description": "Retrieval mode (default hybrid)"
    },
    "limit": {
      "type": "integer",
      "description": "Maximum chunks to return (at most 10, the default); read further with read_document",
      "minimum": 1,
      "maximum": 10
    },
    "abbreviation_meaning_ids": {
      "type": "object",
      "description": "Optional short form → meaning ID reported by the resolver; ignored inside a resolved QA turn",
      "additionalProperties": { "type": "string" }
    },
    "literal_abbreviations": {
      "type": "boolean",
      "description": "Leave known multi-meaning abbreviations unexpanded; unknown ones still block the search"
    }
  },
  "required": ["query"]
}`),
}

// SearchKnowledgeInput defines the input parameters for search_knowledge.
type SearchKnowledgeInput struct {
	Query string `json:"query"`
	Mode  string `json:"mode,omitempty"`
	Limit int    `json:"limit,omitempty"`
	// AbbreviationMeaningIDs and LiteralAbbreviations steer standalone
	// resolution only; inside a sealed QA turn the validated mapping always
	// wins and these fields are ignored.
	AbbreviationMeaningIDs map[string]string `json:"abbreviation_meaning_ids,omitempty"`
	LiteralAbbreviations   bool              `json:"literal_abbreviations,omitempty"`
}

// searchResultWithMeta wraps search result with metadata about which query matched it
type searchResultWithMeta struct {
	*types.SearchResult
	SourceQuery       string
	QueryType         string // retrieval path that produced the row
	KnowledgeBaseID   string // ID of the knowledge base this result came from
	KnowledgeBaseType string // Type of the knowledge base (document, faq, etc.)
	// LegalExpansionRelation is set on a row expandLegalRelations appended
	// after the ranked hits: how its document relates to a hit.
	LegalExpansionRelation string
	// Upstream is set on a row of the upstream server (federated search):
	// what only the upstream knows about it. Its ids carry the "tw-"
	// prefix and are never looked up locally.
	Upstream *types.FederationSearchResult
}

// SearchHit is one final row of a search as SearchResults returns it.
type SearchHit struct {
	Result *types.SearchResult
	// LegalExpansion marks a passage of a related document added after the
	// relevance-ranked hits by legal expansion; LegalExpansionRelation says
	// how it relates ("quy định chi tiết, hướng dẫn Luật …").
	LegalExpansion         bool
	LegalExpansionRelation string
}

// SearchKnowledgeTool searches chunk-indexed knowledge bases in semantic,
// keyword or hybrid mode and returns reranked, de-duplicated chunks.
type SearchKnowledgeTool struct {
	BaseTool
	knowledgeBaseService interfaces.KnowledgeBaseService
	knowledgeService     interfaces.KnowledgeService
	chunkService         interfaces.ChunkService
	searchTargets        types.SearchTargets // Pre-computed unified search targets
	rerankModel          rerank.Reranker
	config               *config.Config // Global config for fallback values
	// patternFilter, when set, keeps only results whose text matches it.
	// It is not exposed to the model; the MCP grep_chunks endpoint uses it
	// to keep grep semantics on top of index-backed retrieval.
	patternFilter       *regexp.Regexp
	abbreviationService interfaces.AbbreviationService
	legalCatalog        interfaces.LegalCatalogService
	// currentWording returns legal chunks with in-place amendments applied.
	currentWording func(ctx context.Context, chunkIDs []string) map[string]string
	// fullContentTop is how many top-ranked results carry their full text;
	// 0 means defaultSearchFullContentTop.
	fullContentTop int
	// history holds the turn's completed searches for the repeat guard.
	history searchHistory
	// queryResolved skips the abbreviation gate: the caller already
	// resolved the query (a federation peer ran ResolveToolQuery before
	// asking), so it is searched literally and never answered with a card.
	queryResolved bool
	// upstream / upstreamInScope: federated search (WithUpstream).
	upstream        interfaces.FederationUpstream
	upstreamInScope bool
}

// WithUpstream makes the search ask the upstream (central) server too, in
// parallel with the local bases, when inScope (the turn's scope covers the
// platform public knowledge bases as a class) and the upstream is enabled.
// Only the agent path sets it. The federation API (WithResolvedQuery) and
// the MCP endpoint never do: a server answering a peer must not fan out
// to its own upstream (no loops between servers), so upstreamAsked also
// refuses when queryResolved is set.
func (t *SearchKnowledgeTool) WithUpstream(up interfaces.FederationUpstream, inScope bool) *SearchKnowledgeTool {
	t.upstream = up
	t.upstreamInScope = inScope
	return t
}

// upstreamAsked reports whether this search asks the upstream server.
func (t *SearchKnowledgeTool) upstreamAsked(ctx context.Context) bool {
	return t.upstream != nil && t.upstreamInScope && !t.queryResolved && t.patternFilter == nil &&
		!types.NoUpstreamFanOut(ctx) && t.upstream.Enabled(ctx)
}

// WithResolvedQuery searches every query literally, without the abbreviation
// gate. Only for callers that resolved abbreviations themselves (the
// federation API: the asking server ran ResolveToolQuery); the agent and MCP
// paths never set it. abbreviation_meaning_ids / literal_abbreviations are
// then ignored.
func (t *SearchKnowledgeTool) WithResolvedQuery() *SearchKnowledgeTool {
	t.queryResolved = true
	return t
}

// WithFullContentTop sets how many top-ranked results carry their full text
// to the model; n <= 0 restores the default.
func (t *SearchKnowledgeTool) WithFullContentTop(n int) *SearchKnowledgeTool {
	t.fullContentTop = n
	return t
}

// effectiveFullContentTop resolves the setter, then the config knob, then
// the package default.
func (t *SearchKnowledgeTool) effectiveFullContentTop() int {
	if t.fullContentTop > 0 {
		return t.fullContentTop
	}
	if t.config != nil && t.config.Conversation != nil && t.config.Conversation.SearchFullContentTop > 0 {
		return t.config.Conversation.SearchFullContentTop
	}
	return defaultSearchFullContentTop
}

// searchContentHead returns the first maxRunes characters of content with
// whitespace collapsed, cut at a word boundary and marked with "…".
func searchContentHead(content string, maxRunes int) string {
	text := strings.Join(strings.Fields(content), " ")
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	cut := runes[:maxRunes]
	if i := lastSpaceRune(cut); i > maxRunes/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(string(cut), " ,;:.") + "…"
}

func lastSpaceRune(runes []rune) int {
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] == ' ' {
			return i
		}
	}
	return -1
}

// writeSearchResultBody writes a result's text: the match snippet, then the
// full content, or for a shortened result a <head> instead of <content>.
func writeSearchResultBody(ob *strings.Builder, snippet, content string, shortened bool) {
	if snippet != "" {
		fmt.Fprintf(ob, "<match_snippet>%s</match_snippet>\n", xmlEscape(snippet))
	}
	if shortened {
		fmt.Fprintf(ob, "<head>%s</head>\n", xmlEscape(searchContentHead(content, searchHeadMaxRunes)))
		return
	}
	fmt.Fprintf(ob, "<content>%s</content>\n", content)
}

func (t *SearchKnowledgeTool) WithAbbreviationService(
	svc interfaces.AbbreviationService,
) *SearchKnowledgeTool {
	t.abbreviationService = svc
	return t
}

// WithPatternFilter restricts results to chunks whose text matches re. The
// candidate pool is widened to the maximum limit before filtering.
func (t *SearchKnowledgeTool) WithPatternFilter(re *regexp.Regexp) *SearchKnowledgeTool {
	t.patternFilter = re
	return t
}

// NewSearchKnowledgeTool creates a new search_knowledge tool.
func NewSearchKnowledgeTool(
	knowledgeBaseService interfaces.KnowledgeBaseService,
	knowledgeService interfaces.KnowledgeService,
	chunkService interfaces.ChunkService,
	searchTargets types.SearchTargets,
	rerankModel rerank.Reranker,
	cfg *config.Config,
) *SearchKnowledgeTool {
	return &SearchKnowledgeTool{
		BaseTool:             searchKnowledgeTool,
		knowledgeBaseService: knowledgeBaseService,
		knowledgeService:     knowledgeService,
		chunkService:         chunkService,
		searchTargets:        searchTargets,
		rerankModel:          rerankModel,
		config:               cfg,
	}
}

// normalizeSearchMode validates the mode argument and applies the default.
func normalizeSearchMode(mode string) (string, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "":
		return SearchModeHybrid, nil
	case SearchModeHybrid, SearchModeSemantic, SearchModeKeyword:
		return mode, nil
	default:
		return "", fmt.Errorf("mode must be one of hybrid, semantic, keyword (got %q)", mode)
	}
}

// clampSearchLimit applies the default and upper bound for limit.
func clampSearchLimit(limit int) int {
	if limit <= 0 {
		return searchKnowledgeDefaultLimit
	}
	if limit > searchKnowledgeMaxLimit {
		return searchKnowledgeMaxLimit
	}
	return limit
}

// Execute executes the search.
func (t *SearchKnowledgeTool) Execute(ctx context.Context, args json.RawMessage) (*types.ToolResult, error) {
	result, _, err := t.run(ctx, args)
	return result, err
}

// SearchResults runs the same pipeline as Execute and also returns the final
// rows behind result.Data["results"], in the same order (one per row; the
// legal-expansion rows, marked, after the relevance-ranked ones). The
// federation API serves them as structured candidates the caller merges and
// reranks with its own results. The slice is nil when the search did not run
// (bad input, repeat guard, abbreviation gate).
func (t *SearchKnowledgeTool) SearchResults(
	ctx context.Context, args json.RawMessage,
) (*types.ToolResult, []SearchHit, error) {
	result, final, err := t.run(ctx, args)
	var out []SearchHit
	if len(final) > 0 {
		out = make([]SearchHit, 0, len(final))
		for _, r := range final {
			out = append(out, SearchHit{
				Result:                 r.SearchResult,
				LegalExpansion:         r.LegalExpansionRelation != "",
				LegalExpansionRelation: r.LegalExpansionRelation,
			})
		}
	}
	return result, out, err
}

// run is Execute's pipeline; it also returns the final ranked results.
func (t *SearchKnowledgeTool) run(
	ctx context.Context, args json.RawMessage,
) (*types.ToolResult, []*searchResultWithMeta, error) {
	var input SearchKnowledgeInput
	if err := json.Unmarshal(args, &input); err != nil {
		return &types.ToolResult{Success: false, Error: fmt.Sprintf("Failed to parse args: %v", err)}, nil, err
	}
	if t.queryResolved {
		// a federation peer's query: its text is logged at debug level only,
		// here and down the retrieval stack (types.LoggableQuery)
		ctx = types.WithQueryLogRedacted(ctx)
		logger.Debugf(ctx, "[Tool][SearchKnowledge] federation query=%q", input.Query)
	}

	query := strings.TrimSpace(input.Query)
	if query == "" {
		return &types.ToolResult{Success: false, Error: "query is required"}, nil, fmt.Errorf("no query provided")
	}
	mode, err := normalizeSearchMode(input.Mode)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil, err
	}
	limit := clampSearchLimit(input.Limit)

	// A near-identical query of an earlier round returns the same chunks:
	// the long turns ended on three such calls hunting for text the
	// knowledge base does not hold, each costing a full result.
	// It runs before the abbreviation gate: the same raw query under the same
	// meaning selection resolves to the same effective query within a turn.
	turnMessageID, turnRound, inTurn := searchTurnPosition(ctx)
	repeatKey := searchRepeatKey(mode, input.AbbreviationMeaningIDs, input.LiteralAbbreviations)
	if inTurn {
		if prev, repeat := t.history.findRepeat(turnMessageID, turnRound, repeatKey, query); repeat {
			logger.Infof(ctx, "[Tool][SearchKnowledge] query=%q mode=%s repeats round %d; not run",
				types.LoggableQuery(ctx, query), mode, prev.round)
			return &types.ToolResult{
				Success: true,
				Output:  searchRepeatOutput(query, mode, prev),
				Data: map[string]interface{}{
					"repeat_of_round": prev.round,
					"query":           query,
					"mode":            mode,
				},
			}, nil, nil
		}
	}

	originalQuery := query
	if !t.queryResolved {
		resolved, blocked, resolveErr := ResolveToolQuery(ctx, query, t.abbreviationService,
			input.AbbreviationMeaningIDs, input.LiteralAbbreviations)
		if blocked != nil {
			logger.Warnf(ctx, "[Tool][SearchKnowledge] Abbreviation gate blocked retrieval: %v", resolveErr)
			return blocked, nil, resolveErr
		}
		query = resolved
	}

	// The whole scope, always: the model guessing a base from its profile
	// missed the newer law held by another one. The bases share one query
	// per index, so the extra bases cost little.
	searchTargets := t.searchTargets
	// The upstream is asked with the resolved query, before the local bases
	// are even loaded, so its network hop overlaps the whole local search.
	// A province may hold no public base of its own: the upstream alone is
	// then the scope.
	var upCall *UpstreamSearchCall
	if t.upstreamAsked(ctx) {
		upCall = StartUpstreamSearch(ctx, t.upstream, query, mode, limit)
	}
	if len(searchTargets) == 0 && upCall == nil {
		return &types.ToolResult{
			Success: false,
			Error:   "no knowledge base is in scope for this search",
		}, nil, fmt.Errorf("no search targets available")
	}

	var kbIDs []string
	var kbList []*types.KnowledgeBase
	var kbModes map[string]kbSearchMode
	kbTypeMap := map[string]string{}
	localSearchable := len(searchTargets) > 0
	if localSearchable {
		kbIDs = searchTargets.GetAllKnowledgeBaseIDs()
		var err error
		kbList, err = t.knowledgeBaseService.GetKnowledgeBasesByIDsOnly(ctx, kbIDs)
		if err != nil {
			logger.Warnf(ctx, "[Tool][SearchKnowledge] Failed to load knowledge bases %v: %v", kbIDs, err)
		}
		var msg string
		kbModes, msg = resolveKBSearchModes(mode, kbList)
		if msg != "" {
			if upCall == nil {
				return &types.ToolResult{Success: false, Error: msg}, nil, fmt.Errorf("%s", msg)
			}
			// no local base can be searched: the upstream still can
			localSearchable = false
		}
		for _, kb := range kbList {
			if kb != nil {
				kbTypeMap[kb.ID] = kb.Type
			}
		}
	}

	retrievalLimit := limit
	if t.patternFilter != nil {
		retrievalLimit = searchKnowledgeCandidatePool
	}
	topK, vectorThreshold, keywordThreshold := t.retrievalParams(retrievalLimit)
	logger.Infof(ctx,
		"[Tool][SearchKnowledge] query=%q mode=%s limit=%d top_k=%d targets=%d kbs=%d upstream=%v",
		types.LoggableQuery(ctx, query), mode, limit, topK, len(searchTargets), len(kbIDs), upCall != nil)

	var allResults []*searchResultWithMeta
	if localSearchable {
		allResults = t.concurrentSearchByTargets(ctx, query, mode, kbModes, searchTargets, kbList,
			topK, vectorThreshold, keywordThreshold, kbTypeMap)
	}

	deduplicated := t.deduplicateResults(allResults)

	// The upstream answer joins here; its rows are ranked with the local
	// ones (federated.go).
	var fed *federatedSearch
	if upCall != nil {
		fed = t.collectUpstream(ctx, upCall, deduplicated)
	}

	ranked := deduplicated
	rerankRejected := 0
	if fed != nil && len(fed.ranked) > 0 {
		ranked, rerankRejected = t.rankFederated(ctx, query, deduplicated, fed.ranked)
	} else if t.rerankModel != nil && len(deduplicated) > 0 {
		reranked, err := t.rerankResults(ctx, query, deduplicated)
		if err != nil {
			logger.Warnf(ctx, "[Tool][SearchKnowledge] Rerank failed, using retrieval order: %v", err)
		} else {
			ranked = reranked
			if len(reranked) == 0 {
				rerankRejected = len(deduplicated)
			}
		}
	}

	if len(ranked) > 0 {
		mmrK := len(ranked)
		if mmrK > retrievalLimit {
			mmrK = retrievalLimit
		}
		if selected := t.applyMMR(ctx, ranked, mmrK, 0.7); len(selected) > 0 {
			ranked = selected
		}
	}

	final := t.deduplicateResults(ranked)
	sort.Slice(final, func(i, j int) bool {
		if final[i].Score != final[j].Score {
			return final[i].Score > final[j].Score
		}
		return final[i].KnowledgeID < final[j].KnowledgeID
	})
	if t.patternFilter != nil {
		matched := final[:0]
		for _, r := range final {
			if t.patternFilter.MatchString(t.getEnrichedPassage(ctx, r.SearchResult)) {
				matched = append(matched, r)
			}
		}
		final = matched
	}
	if len(final) > limit {
		final = final[:limit]
	}

	var legalNote string
	if fed == nil {
		final, legalNote = t.expandLegalRelations(ctx, query, mode, kbModes, kbList, kbTypeMap,
			searchTargets, final, topK, vectorThreshold, keywordThreshold)
	} else {
		final, legalNote = t.expandFederated(ctx, fed, query, mode, kbModes, kbList, kbTypeMap,
			searchTargets, final, topK, vectorThreshold, keywordThreshold)
	}

	// Enrich image info for search results (lazy-loaded from child image chunks)
	if t.chunkService != nil && len(final) > 0 {
		byTenant := make(map[uint64][]*types.SearchResult)
		for _, r := range final {
			if r.Upstream != nil {
				continue // the upstream's chunks are not in this database
			}
			tid := t.searchTargets.GetTenantIDForKB(r.KnowledgeBaseID)
			if tid == 0 {
				continue
			}
			byTenant[tid] = append(byTenant[tid], r.SearchResult)
		}
		for tid, batch := range byTenant {
			searchutil.EnrichSearchResultsImageInfo(ctx, t.chunkService.GetRepository(), tid, batch)
		}
	}

	result := t.formatOutput(ctx, final, kbIDs, query, mode)
	t.applyCurrentWording(ctx, result.Data)
	annotateModeFallback(result.Data, mode, kbModes)
	if rerankRejected > 0 {
		result.Data["rerank_rejected"] = rerankRejected
	}
	if fed != nil {
		fed.annotate(result.Data, final)
	}
	if len(final) == 0 {
		result.Output = emptySearchStatement(query, result.Data, len(kbIDs))
	}
	if legalNote != "" {
		// The model reads Data, not Output: the renderer appends this note.
		result.Data["legal_related_note"] = legalNote
		result.Output += "\n" + legalNote
	}
	annotateAbbreviationResolution(result, originalQuery, query)
	if inTurn {
		t.history.record(turnMessageID, turnRound, repeatKey, originalQuery, len(final))
	}
	return result, final, nil
}

// annotateAbbreviationResolution records the raw query the model supplied
// and, when the gate rewrote it, the validated effective query. The block is
// descriptive only — nothing in it grants resolution authority to model
// output.
func annotateAbbreviationResolution(
	result *types.ToolResult, originalQuery, effectiveQuery string,
) {
	if result == nil {
		return
	}
	if result.Data == nil {
		result.Data = map[string]interface{}{}
	}
	result.Data["original_query"] = originalQuery
	if effectiveQuery == originalQuery {
		return
	}
	result.Data["abbreviation_resolution"] = map[string]interface{}{
		"effective_query": effectiveQuery,
	}
	result.Output = "<abbreviation_resolution>\n<effective_query>" +
		xmlEscape(effectiveQuery) + "</effective_query>\n</abbreviation_resolution>\n" + result.Output
}

// emptySearchStatement describes an empty result, including any mode
// fallback, so the model does not read "no semantic neighbours" as "the
// exact term does not occur". When retrieval found candidates and the rerank
// model rejected all of them, it says so: repeating the same query in
// another mode is usually wasted, but keyword mode can still surface a
// different candidate set for identifiers and exact terms.
func emptySearchStatement(query string, data map[string]interface{}, kbCount int) string {
	mode, _ := data["mode"].(string)
	msg := fmt.Sprintf("No matching chunks for %q (mode=%s) in %d knowledge base(s).", query, mode, kbCount)
	if rejected, _ := data["rerank_rejected"].(int); rejected > 0 {
		msg = fmt.Sprintf("No chunk passed the relevance check for %q (mode=%s) in %d knowledge base(s): "+
			"retrieval found %d candidate chunks but the relevance model scored none of them as answering the "+
			"query. Repeating the same query in another mode usually will not help; rephrase with terms the "+
			"documents would use. For identifiers, error codes or exact names retry with mode=keyword.",
			query, mode, kbCount, rejected)
	}
	fallbacks, _ := data["mode_fallbacks"].([]map[string]interface{})
	for _, fb := range fallbacks {
		msg += fmt.Sprintf(" Knowledge base %v was searched with mode=%v (%v).",
			fb["knowledge_base_id"], fb["mode"], fb["reason"])
	}
	return msg + upstreamEmptyStatement(data)
}

// kbSearchMode is the retrieval path used for one knowledge base.
type kbSearchMode struct {
	mode     string
	fallback bool   // mode differs from the requested one
	reason   string // why the requested mode could not be served
}

// resolveKBSearchModes decides, per knowledge base, which retrieval path
// serves the requested mode. A base that lacks the requested index falls
// back to the one it has (FAQ bases have no keyword index; vector-only bases
// have no keyword index; keyword-only bases have no vector index) instead of
// failing the whole call. Bases with no chunk index at all (wiki-only /
// graph-only) are left out. The call is refused only when no base in scope
// can be searched. An empty kbs list (lookup failed) resolves to nil, which
// callers treat as "use the requested mode everywhere".
func resolveKBSearchModes(mode string, kbs []*types.KnowledgeBase) (map[string]kbSearchMode, string) {
	if len(kbs) == 0 {
		return nil, ""
	}
	modes := make(map[string]kbSearchMode, len(kbs))
	for _, kb := range kbs {
		if kb == nil {
			continue
		}
		hasVector := kb.IsVectorEnabled()
		hasKeyword := kb.IsKeywordEnabled() && kb.Type != types.KnowledgeBaseTypeFAQ
		switch {
		case !hasVector && !hasKeyword:
			continue
		case mode == SearchModeKeyword && !hasKeyword:
			reason := "no keyword index"
			if kb.Type == types.KnowledgeBaseTypeFAQ {
				reason = "FAQ bases are indexed for semantic search only"
			}
			modes[kb.ID] = kbSearchMode{mode: SearchModeSemantic, fallback: true, reason: reason}
		case mode == SearchModeSemantic && !hasVector:
			modes[kb.ID] = kbSearchMode{mode: SearchModeKeyword, fallback: true, reason: "no vector index"}
		default:
			modes[kb.ID] = kbSearchMode{mode: mode}
		}
	}
	if len(modes) == 0 {
		return nil, "none of the selected knowledge bases has a chunk index; use a wiki or graph tool for this scope"
	}
	return modes, ""
}

// annotateModeFallback records in the result which bases were searched with
// a different mode than requested, so neither the model nor the UI mistakes
// a semantic fallback for literal keyword matches.
func annotateModeFallback(data map[string]interface{}, requested string, kbModes map[string]kbSearchMode) {
	if data == nil {
		return
	}
	data["requested_mode"] = requested
	var fallbacks []map[string]interface{}
	used := make(map[string]bool)
	ids := make([]string, 0, len(kbModes))
	for kbID := range kbModes {
		ids = append(ids, kbID)
	}
	sort.Strings(ids)
	for _, kbID := range ids {
		m := kbModes[kbID]
		used[m.mode] = true
		if m.fallback {
			fallbacks = append(fallbacks, map[string]interface{}{
				"knowledge_base_id": kbID, "mode": m.mode, "reason": m.reason,
			})
		}
	}
	if len(fallbacks) == 0 {
		return
	}
	data["mode_fallbacks"] = fallbacks
	if len(used) == 1 {
		for effective := range used {
			data["mode"] = effective
		}
	}
}

// retrievalParams resolves the candidate pool size and recall thresholds from
// the global configuration, with hard-coded fallbacks.
func (t *SearchKnowledgeTool) retrievalParams(limit int) (topK int, vectorThreshold, keywordThreshold float64) {
	if t.config != nil && t.config.Conversation != nil {
		topK = t.config.Conversation.EmbeddingTopK
		vectorThreshold = t.config.Conversation.VectorThreshold
		keywordThreshold = t.config.Conversation.KeywordThreshold
	}
	if topK <= 0 {
		topK = searchKnowledgeCandidatePool
	}
	if topK < limit {
		topK = limit
	}
	if vectorThreshold == 0 {
		vectorThreshold = 0.6
	}
	if keywordThreshold == 0 {
		keywordThreshold = 0.5
	}
	return topK, vectorThreshold, keywordThreshold
}

// concurrentSearchByTargets executes retrieval using pre-computed search targets.
// Targets sharing the same underlying embedding model (identified by model name + endpoint)
// are grouped so the query embedding is computed once per model, and all
// full-KB targets in a group are combined into a single retrieval call.
func (t *SearchKnowledgeTool) concurrentSearchByTargets(
	ctx context.Context,
	query string,
	mode string,
	kbModes map[string]kbSearchMode,
	searchTargets types.SearchTargets,
	kbList []*types.KnowledgeBase,
	topK int,
	vectorThreshold, keywordThreshold float64,
	kbTypeMap map[string]string,
) []*searchResultWithMeta {
	// Filter out non-searchable KBs (wiki-only / graph-only). Feeding a
	// wiki-only KB into HybridSearch causes spurious "model ID cannot be
	// empty" errors because such KBs have no EmbeddingModelID configured.
	// KBs that we couldn't fetch (not in kbList) are kept so the downstream
	// HybridSearch path can still surface the real error.
	knownKBs := make(map[string]bool, len(kbList))
	for _, kb := range kbList {
		if kb != nil {
			knownKBs[kb.ID] = true
		}
	}
	modeFor := func(kbID string) (string, bool) {
		if m, ok := kbModes[kbID]; ok {
			return m.mode, true
		}
		// Unknown to the lookup: keep it so HybridSearch surfaces the real error.
		return mode, !knownKBs[kbID]
	}
	filteredTargets := make(types.SearchTargets, 0, len(searchTargets))
	for _, st := range searchTargets {
		if st == nil || st.KnowledgeBaseID == "" {
			continue
		}
		if _, ok := modeFor(st.KnowledgeBaseID); ok {
			filteredTargets = append(filteredTargets, st)
			continue
		}
		logger.Infof(ctx, "[Tool][SearchKnowledge] Skipping non-searchable KB %s (no vector/keyword index)",
			st.KnowledgeBaseID)
	}
	if len(filteredTargets) == 0 {
		return nil
	}
	searchTargets = filteredTargets

	// Resolve actual model identities (name + endpoint) for cross-tenant grouping
	modelKeyMap := t.knowledgeBaseService.ResolveEmbeddingModelKeys(ctx, kbList)

	groups := make(map[string][]*types.SearchTarget)
	for _, st := range searchTargets {
		key := modelKeyMap[st.KnowledgeBaseID]
		groups[key] = append(groups[key], st)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	allResults := make([]*searchResultWithMeta, 0)
	collect := func(rows []*types.SearchResult, usedMode string) {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range rows {
			allResults = append(allResults, &searchResultWithMeta{
				SearchResult:      r,
				SourceQuery:       query,
				QueryType:         usedMode,
				KnowledgeBaseID:   r.KnowledgeBaseID,
				KnowledgeBaseType: kbTypeMap[r.KnowledgeBaseID],
			})
		}
	}

	for modelKey, targets := range groups {
		wg.Add(1)
		go func(modelKey string, targets []*types.SearchTarget) {
			defer wg.Done()

			needsEmbedding := false
			for _, st := range targets {
				if m, _ := modeFor(st.KnowledgeBaseID); m != SearchModeKeyword {
					needsEmbedding = true
					break
				}
			}
			// Compute embedding once for this (model, query) pair
			var queryEmbedding []float32
			if modelKey != "" && needsEmbedding {
				emb, err := t.knowledgeBaseService.GetQueryEmbedding(ctx, targets[0].KnowledgeBaseID, query)
				if err != nil {
					logger.Warnf(ctx, "[Tool][SearchKnowledge] Failed to pre-compute embedding for model %s: %v",
						modelKey, err)
				} else {
					queryEmbedding = emb
				}
			}

			// Separate full-KB targets (combinable per retrieval mode) from
			// specific-knowledge targets.
			fullKBIDsByMode := make(map[string][]string)
			var knowledgeTargets []*types.SearchTarget
			for _, st := range targets {
				if st.Type == types.SearchTargetTypeKnowledgeBase && len(st.TagIDs) == 0 {
					m, _ := modeFor(st.KnowledgeBaseID)
					fullKBIDsByMode[m] = append(fullKBIDsByMode[m], st.KnowledgeBaseID)
				} else {
					knowledgeTargets = append(knowledgeTargets, st)
				}
			}

			var innerWg sync.WaitGroup
			for usedMode, fullKBIDs := range fullKBIDsByMode {
				innerWg.Add(1)
				go func(usedMode string, fullKBIDs []string) {
					defer innerWg.Done()
					kbResults, err := t.knowledgeBaseService.HybridSearch(ctx, fullKBIDs[0], types.SearchParams{
						QueryText:            query,
						QueryEmbedding:       queryEmbedding,
						KnowledgeBaseIDs:     fullKBIDs,
						MatchCount:           topK,
						VectorThreshold:      vectorThreshold,
						KeywordThreshold:     keywordThreshold,
						DisableVectorMatch:   usedMode == SearchModeKeyword,
						DisableKeywordsMatch: usedMode == SearchModeSemantic,
					})
					if err != nil {
						logger.Warnf(ctx, "[Tool][SearchKnowledge] Combined search failed for KBs %v: %v",
							fullKBIDs, err)
						return
					}
					collect(kbResults, usedMode)
				}(usedMode, fullKBIDs)
			}

			for _, target := range knowledgeTargets {
				st := target
				innerWg.Add(1)
				go func() {
					defer innerWg.Done()
					usedMode, _ := modeFor(st.KnowledgeBaseID)
					stVectorThreshold, stKeywordThreshold := st.RecallThresholds(vectorThreshold, keywordThreshold)
					kbResults, err := t.knowledgeBaseService.HybridSearch(ctx, st.KnowledgeBaseID, types.SearchParams{
						QueryText:            query,
						QueryEmbedding:       queryEmbedding,
						MatchCount:           topK,
						VectorThreshold:      stVectorThreshold,
						KeywordThreshold:     stKeywordThreshold,
						KnowledgeIDs:         st.KnowledgeIDs,
						TagIDs:               st.TagIDs,
						ScopeTagIDs:          st.ScopeTagIDs,
						DisableVectorMatch:   usedMode == SearchModeKeyword,
						DisableKeywordsMatch: usedMode == SearchModeSemantic,
					})
					if err != nil {
						logger.Warnf(ctx, "[Tool][SearchKnowledge] Failed to search KB %s: %v", st.KnowledgeBaseID, err)
						return
					}
					collect(kbResults, usedMode)
				}()
			}
			innerWg.Wait()
		}(modelKey, targets)
	}
	wg.Wait()
	return allResults
}

// rerankResults applies reranking to all search results (including FAQ entries)
// using the configured rerank model, then filters by threshold and applies
// composite scoring so MMR/sorting uses a single score scale.
//
// A failed rerank call degrades to the raw retrieval order. An empty result
// after threshold filtering is kept empty: filterRerankRankResults already
// preserves the top candidate down to agentRerankFallbackMinScore, so reaching
// zero means even the best match is below that floor.
func (t *SearchKnowledgeTool) rerankResults(
	ctx context.Context,
	query string,
	results []*searchResultWithMeta,
) ([]*searchResultWithMeta, error) {
	if len(results) == 0 || t.rerankModel == nil {
		return results, nil
	}

	rankResults, err := t.rerankScores(ctx, query, results)
	if err != nil {
		logger.Warnf(ctx, "[Tool][SearchKnowledge] Rerank model failed, using raw retrieval results: %v", err)
		return results, nil
	}

	threshold := t.rerankThreshold()
	reranked := t.applyModelRerankScores(
		results,
		rankResults,
		threshold,
		t.searchTargets.HasRecallThresholdOverride(),
	)
	logger.Infof(ctx, "[Tool][SearchKnowledge] Reranked %d/%d results above threshold %.2f",
		len(reranked), len(results), threshold)
	return reranked, nil
}

func (t *SearchKnowledgeTool) getFAQMetadata(
	ctx context.Context,
	chunkID string,
	cache map[string]*types.FAQChunkMetadata,
) (*types.FAQChunkMetadata, error) {
	if chunkID == "" || t.chunkService == nil {
		return nil, nil
	}
	if meta, ok := cache[chunkID]; ok {
		return meta, nil
	}
	chunk, err := t.chunkService.GetChunkByID(ctx, chunkID)
	if err != nil {
		cache[chunkID] = nil
		return nil, err
	}
	if chunk == nil {
		cache[chunkID] = nil
		return nil, nil
	}
	meta, err := chunk.FAQMetadata()
	if err != nil {
		cache[chunkID] = nil
		return nil, err
	}
	cache[chunkID] = meta
	return meta, nil
}

// rerankScores scores the candidates with the configured rerank model and
// returns the raw relevance scores, leaving threshold filtering and composite
// scoring to the caller.
func (t *SearchKnowledgeTool) rerankScores(
	ctx context.Context,
	query string,
	results []*searchResultWithMeta,
) ([]rerank.RankResult, error) {
	passages := make([]string, len(results))
	for i, result := range results {
		passages[i] = t.rerankPassage(ctx, result.SearchResult)
	}
	rerankResp, err := t.rerankModel.Rerank(ctx, query, passages)
	if err != nil {
		return nil, fmt.Errorf("rerank call failed: %w", err)
	}
	return rerankResp, nil
}

// rerankPassage is the text the rerank model scores: the document title
// followed by the enriched chunk. A chunk rarely restates what its document
// is about, so without the title a passage from "Show HN: Echo - ... using
// open-weight models" scored 0.002 against "Echo open-weight models reduce
// cost" and 0.45 with it. FAQ entries carry their own question instead.
func (t *SearchKnowledgeTool) rerankPassage(ctx context.Context, result *types.SearchResult) string {
	passage := t.getEnrichedPassage(ctx, result)
	title := strings.TrimSpace(result.KnowledgeTitle)
	if title == "" || result.ChunkType == string(types.ChunkTypeFAQ) {
		return passage
	}
	return title + "\n\n" + passage
}

func (t *SearchKnowledgeTool) rerankThreshold() float64 {
	if t.config != nil && t.config.Conversation != nil && t.config.Conversation.RerankThreshold > 0 {
		return t.config.Conversation.RerankThreshold
	}
	return 0.3
}

const agentRerankFallbackMinScore = 0.15

func filterRerankRankResults(
	rankResults []rerank.RankResult,
	threshold float64,
	preserveTop bool,
) []rerank.RankResult {
	if len(rankResults) == 0 {
		return nil
	}
	filtered := make([]rerank.RankResult, 0, len(rankResults))
	for _, r := range rankResults {
		if r.RelevanceScore >= threshold {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) == 0 {
		top := rankResults[0]
		for _, r := range rankResults[1:] {
			if r.RelevanceScore > top.RelevanceScore {
				top = r
			}
		}
		if preserveTop || top.RelevanceScore >= agentRerankFallbackMinScore {
			return []rerank.RankResult{top}
		}
	}
	return filtered
}

func (t *SearchKnowledgeTool) applyModelRerankScores(
	originals []*searchResultWithMeta,
	rankResults []rerank.RankResult,
	threshold float64,
	preserveTop bool,
) []*searchResultWithMeta {
	filtered := filterRerankRankResults(rankResults, threshold, preserveTop)
	out := make([]*searchResultWithMeta, 0, len(filtered))
	for _, rr := range filtered {
		if rr.Index < 0 || rr.Index >= len(originals) {
			continue
		}
		newResult := *originals[rr.Index]
		baseScore := newResult.Score
		modelScore := rr.RelevanceScore
		if newResult.Upstream != nil {
			// the upstream's score is its own composite, not comparable with
			// a local retrieval score: its row ranks on this server's model
			baseScore = modelScore
		}
		newResult.Score = t.compositeScore(&newResult, modelScore, baseScore)
		out = append(out, &newResult)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	return out
}

// deduplicateResults removes duplicate chunks, keeping the first occurrence.
// Uses multiple keys (ID, parent chunk ID, knowledge+index) and a content
// signature for near-duplicate detection. Input order is preserved.
func (t *SearchKnowledgeTool) deduplicateResults(results []*searchResultWithMeta) []*searchResultWithMeta {
	seen := make(map[string]bool)
	contentSig := make(map[string]bool)
	uniqueResults := make([]*searchResultWithMeta, 0, len(results))

	for _, r := range results {
		if r == nil || r.SearchResult == nil {
			continue
		}
		keys := []string{r.ID}
		if r.ParentChunkID != "" {
			keys = append(keys, "parent:"+r.ParentChunkID)
		}
		if r.KnowledgeID != "" {
			keys = append(keys, fmt.Sprintf("kb:%s#%d", r.KnowledgeID, r.ChunkIndex))
		}
		dup := false
		for _, k := range keys {
			if seen[k] {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		sig := searchutil.BuildContentSignature(r.Content)
		if sig != "" {
			if contentSig[sig] {
				continue
			}
			contentSig[sig] = true
		}
		for _, k := range keys {
			seen[k] = true
		}
		uniqueResults = append(uniqueResults, r)
	}
	return uniqueResults
}

// writeKnowledgeMetadataHeader emits document-scoped metadata once per
// knowledge item. Chunk entries keep only chunk-specific content so repeated
// results from the same document do not waste context.
func writeKnowledgeMetadataHeader(ob *strings.Builder, results []*searchResultWithMeta) {
	seen := make(map[string]struct{}, len(results))
	hasMetadata := false
	var documents strings.Builder
	for _, result := range results {
		if result == nil || result.SearchResult == nil || result.KnowledgeID == "" ||
			result.KnowledgeCustomMetadata == "" {
			continue
		}
		if _, ok := seen[result.KnowledgeID]; ok {
			continue
		}
		seen[result.KnowledgeID] = struct{}{}
		hasMetadata = true
		fmt.Fprintf(&documents,
			"<document knowledge_id=\"%s\" knowledge_base_id=\"%s\" title=\"%s\">\n",
			xmlEscape(result.KnowledgeID),
			xmlEscape(result.KnowledgeBaseID),
			xmlEscape(result.KnowledgeTitle),
		)
		fmt.Fprintf(&documents, "<metadata>%s</metadata>\n", xmlEscape(result.KnowledgeCustomMetadata))
		documents.WriteString("</document>\n")
	}
	if !hasMetadata {
		return
	}
	ob.WriteString("<documents>\n")
	ob.WriteString(documents.String())
	ob.WriteString("</documents>\n")
}

// formatOutput builds the structured Data (the source of truth for the UI and
// the model rendering) and a compact XML Output for logs.
func (t *SearchKnowledgeTool) formatOutput(
	ctx context.Context,
	results []*searchResultWithMeta,
	kbsToSearch []string,
	query string,
	mode string,
) *types.ToolResult {
	data := map[string]interface{}{
		"knowledge_base_ids": kbsToSearch,
		"query":              query,
		"queries":            []string{query}, // legacy alias for older frontends
		"mode":               mode,
		"results":            []interface{}{},
		"count":              0,
		"display_type":       "search_results",
	}
	if len(results) == 0 {
		return &types.ToolResult{
			Success: true,
			Output: fmt.Sprintf("No matching chunks for %q (mode=%s) in %d knowledge base(s).",
				query, mode, len(kbsToSearch)),
			Data: data,
		}
	}

	kbCounts := make(map[string]int)
	for _, r := range results {
		kbCounts[r.KnowledgeBaseID]++
	}

	var ob strings.Builder
	fmt.Fprintf(&ob, "<search_results count=\"%d\" mode=\"%s\">\n", len(results), xmlEscape(mode))
	fmt.Fprintf(&ob, "<query>%s</query>\n", xmlEscape(query))
	writeKnowledgeMetadataHeader(&ob, results)

	formattedResults := make([]map[string]interface{}, 0, len(results))
	faqMetadataCache := make(map[string]*types.FAQChunkMetadata)
	queries := []string{query}
	fullTop := t.effectiveFullContentTop()
	shortenedCount := 0

	for i, result := range results {
		var faqMeta *types.FAQChunkMetadata
		if result.KnowledgeBaseType == types.KnowledgeBaseTypeFAQ && result.Upstream == nil {
			meta, err := t.getFAQMetadata(ctx, result.ID, faqMetadataCache)
			if err != nil {
				logger.Warnf(ctx, "[Tool][SearchKnowledge] Failed to load FAQ metadata for chunk %s: %v",
					result.ID, err)
			} else {
				faqMeta = meta
			}
		}
		isFAQ := faqMeta != nil

		snippet := ""
		if isFAQ {
			snippet = faqMatchSnippetFromQueries(faqMeta, queries)
		}
		if snippet == "" && t.patternFilter != nil {
			snippet = extractSnippetRegex(result.Content, []*regexp.Regexp{t.patternFilter})
		}
		if snippet == "" {
			snippet = extractSnippetForQueries(result.Content, queries)
		}

		tag := "chunk"
		idAttr := fmt.Sprintf("chunk_id=\"%s\" chunk_index=\"%d\" knowledge_id=\"%s\"",
			xmlEscape(result.ID), result.ChunkIndex, xmlEscape(result.KnowledgeID))
		if isFAQ {
			tag = "faq"
			idAttr = fmt.Sprintf("faq_id=\"%s\" index=\"%d\"", xmlEscape(result.ID), result.ChunkIndex)
		}
		if result.Upstream != nil {
			idAttr += fmt.Sprintf(" origin=\"%s\"", UpstreamOrigin)
		}
		fmt.Fprintf(&ob, "<%s rank=\"%d\" %s knowledge_base_id=\"%s\" knowledge_title=\"%s\" score=\"%.3f\">\n",
			tag, i+1, idAttr, xmlEscape(result.KnowledgeBaseID), xmlEscape(result.KnowledgeTitle), result.Score)
		// FAQ pairs are short and always carry their full fields.
		shortened := !isFAQ && i >= fullTop
		if shortened {
			shortenedCount++
		}
		writeSearchResultBody(&ob, snippet, result.Content, shortened)
		if result.ImageInfo != "" {
			var imageInfos []types.ImageInfo
			if err := json.Unmarshal([]byte(result.ImageInfo), &imageInfos); err == nil {
				for _, img := range imageInfos {
					if md := searchutil.BuildImageInfoMarkdownWithURL(img.URL, &img); md != "" {
						ob.WriteString(md)
						ob.WriteString("\n")
					}
				}
			}
		}
		if isFAQ {
			writeFAQFieldsXML(&ob, faqMeta)
		}
		fmt.Fprintf(&ob, "</%s>\n", tag)

		row := map[string]interface{}{
			"result_index":        i + 1,
			"content":             result.Content,
			"knowledge_id":        result.KnowledgeID,
			"knowledge_base_id":   result.KnowledgeBaseID,
			"knowledge_title":     result.KnowledgeTitle,
			"knowledge_metadata":  result.KnowledgeCustomMetadata,
			"match_type":          result.MatchType,
			"match_snippet":       snippet,
			"score":               result.Score,
			"source_query":        result.SourceQuery,
			"query_type":          result.QueryType,
			"knowledge_base_type": result.KnowledgeBaseType,
		}
		if images := chunkImageList(result.ImageInfo); len(images) > 0 {
			row["images"] = images
		}
		if shortened {
			// Read by the model renderer only (modelcontext); "content"
			// stays full for the references drawer and stored messages.
			row["model_view"] = "snippet"
			row["content_head"] = searchContentHead(result.Content, searchHeadMaxRunes)
		}
		if isFAQ {
			row["faq_id"] = result.ID
			row["index"] = result.ChunkIndex
			if faqMeta.StandardQuestion != "" {
				row["faq_standard_question"] = faqMeta.StandardQuestion
			}
			appendSimilarQuestionsToChunkData(row, faqMeta.SimilarQuestions)
			if len(faqMeta.Answers) > 0 {
				row["faq_answers"] = faqMeta.Answers
			}
		} else {
			row["chunk_id"] = result.ID
			row["chunk_index"] = result.ChunkIndex
			addLegalCitation(row, legalMetadataFromJSON(result.ChunkMetadata))
		}
		if result.Upstream != nil {
			markUpstreamRow(row, result.Upstream, queries)
		}
		formattedResults = append(formattedResults, row)
	}
	if shortenedCount > 0 {
		fmt.Fprintf(&ob, "<note>%s</note>\n", fmt.Sprintf(searchSnippetOnlyNote, fullTop+1))
	}
	ob.WriteString("</search_results>")

	data["results"] = formattedResults
	data["count"] = len(formattedResults)
	data["kb_counts"] = kbCounts
	return &types.ToolResult{Success: true, Output: ob.String(), Data: data}
}

// getEnrichedPassage merges chunk content with image captions / OCR text so
// the reranker and MMR see the same evidence the model will.
func (t *SearchKnowledgeTool) getEnrichedPassage(ctx context.Context, result *types.SearchResult) string {
	if result.ImageInfo == "" {
		return result.Content
	}
	var imageInfos []types.ImageInfo
	if err := json.Unmarshal([]byte(result.ImageInfo), &imageInfos); err != nil {
		logger.Warnf(ctx, "[Tool][SearchKnowledge] Failed to parse image info: %v", err)
		return result.Content
	}
	if len(imageInfos) == 0 {
		return result.Content
	}
	var imageTexts []string
	for _, img := range imageInfos {
		if img.Caption != "" {
			imageTexts = append(imageTexts, fmt.Sprintf("Image Caption: %s", img.Caption))
		}
		if img.OCRText != "" {
			imageTexts = append(imageTexts, fmt.Sprintf("Image Text: %s", img.OCRText))
		}
	}
	if len(imageTexts) == 0 {
		return result.Content
	}
	combinedText := result.Content
	if combinedText != "" {
		combinedText += "\n\n"
	}
	return combinedText + strings.Join(imageTexts, "\n")
}

// compositeScore calculates a composite score considering multiple factors
func (t *SearchKnowledgeTool) compositeScore(
	result *searchResultWithMeta,
	modelScore, baseScore float64,
) float64 {
	// Source weight: web_search results get slightly lower weight
	sourceWeight := 1.0
	if strings.ToLower(result.KnowledgeSource) == "web_search" {
		sourceWeight = 0.95
	}

	// Position prior: slightly favor chunks earlier in the document
	positionPrior := 1.0
	if result.StartAt >= 0 && result.EndAt > result.StartAt {
		positionRatio := 1.0 - float64(result.StartAt)/float64(result.EndAt+1)
		positionPrior += t.clampFloat(positionRatio, -0.05, 0.05)
	}

	composite := 0.6*modelScore + 0.3*baseScore + 0.1*sourceWeight
	composite *= positionPrior
	if result.LegalSuperseded {
		composite *= types.LegalSupersededScoreFactor
	}
	if composite < 0 {
		composite = 0
	}
	if composite > 1 {
		composite = 1
	}
	return composite
}

func (t *SearchKnowledgeTool) clampFloat(v, minV, maxV float64) float64 {
	return searchutil.ClampFloat(v, minV, maxV)
}

// applyMMR applies Maximal Marginal Relevance to reduce redundancy.
func (t *SearchKnowledgeTool) applyMMR(
	ctx context.Context,
	results []*searchResultWithMeta,
	k int,
	lambda float64,
) []*searchResultWithMeta {
	if k <= 0 || len(results) == 0 {
		return nil
	}

	selected := make([]*searchResultWithMeta, 0, k)
	candidates := make([]*searchResultWithMeta, len(results))
	copy(candidates, results)

	tokenSets := make([]map[string]struct{}, len(candidates))
	for i, r := range candidates {
		tokenSets[i] = t.tokenizeSimple(t.getEnrichedPassage(ctx, r.SearchResult))
	}

	// Incremental form: maxRedundancy[i] caches candidate i's maximum jaccard
	// against everything selected so far, so each round only needs one
	// comparison per remaining candidate. Selection output is identical to
	// the naive form, including tie-breaking.
	maxRedundancy := make([]float64, len(candidates))
	for len(selected) < k && len(candidates) > 0 {
		bestIdx := 0
		bestScore := -1.0
		for i, r := range candidates {
			mmr := lambda*r.Score - (1.0-lambda)*maxRedundancy[i]
			if mmr > bestScore {
				bestScore = mmr
				bestIdx = i
			}
		}
		selected = append(selected, candidates[bestIdx])
		chosenTokens := tokenSets[bestIdx]
		candidates = append(candidates[:bestIdx], candidates[bestIdx+1:]...)
		tokenSets = append(tokenSets[:bestIdx], tokenSets[bestIdx+1:]...)
		maxRedundancy = append(maxRedundancy[:bestIdx], maxRedundancy[bestIdx+1:]...)
		for i := range candidates {
			maxRedundancy[i] = math.Max(maxRedundancy[i], t.jaccard(tokenSets[i], chosenTokens))
		}
	}
	return selected
}

func (t *SearchKnowledgeTool) tokenizeSimple(text string) map[string]struct{} {
	return searchutil.TokenizeSimple(text)
}

func (t *SearchKnowledgeTool) jaccard(a, b map[string]struct{}) float64 {
	return searchutil.Jaccard(a, b)
}
