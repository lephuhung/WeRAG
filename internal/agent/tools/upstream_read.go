package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Reading upstream documents (plan §4.3): read_document and
// search_document_section given a "tw-" id ask the upstream server's
// GET /federation/documents/:id and return its tool's output with every id
// re-prefixed.

const (
	// upstreamDocCacheTTL is short on purpose: the upstream's updated_at
	// does not move when an amendment changes a provision's current
	// wording, so a cached page may only lag by minutes.
	upstreamDocCacheTTL = 3 * time.Minute
	// upstreamDocCacheMax bounds the cached readings.
	upstreamDocCacheMax = 256
)

// upstreamReadUnavailable is the tool error of a reading the upstream
// could not serve.
const upstreamReadUnavailable = "Chưa kết nối được " + UpstreamOriginLabel +
	" nên chưa đọc được văn bản này; hãy trả lời từ các kết quả đã có và báo người dùng thử lại sau."

// upstreamIDRefusal is what every other tool answers a "tw-" id with.
const upstreamIDRefusal = "Mã %q là văn bản của " + UpstreamOriginLabel + " (máy chủ cấp trên); công cụ %s " +
	"không đọc được văn bản ở máy chủ cấp trên. Hãy dùng read_document(id=...) hoặc " +
	"search_document_section(knowledge_id=..., section=...) với mã này."

// upstreamDocCache caches upstream readings in process, keyed by tool,
// id and parameters.
type upstreamDocCache struct {
	mu      sync.Mutex
	entries map[string]upstreamDocEntry
	ttl     time.Duration
	max     int
	now     func() time.Time
}

type upstreamDocEntry struct {
	resp    *types.FederationDocumentResponse
	expires time.Time
}

func newUpstreamDocCache(ttl time.Duration, max int) *upstreamDocCache {
	return &upstreamDocCache{entries: map[string]upstreamDocEntry{}, ttl: ttl, max: max, now: time.Now}
}

// defaultUpstreamDocCache is shared by every tool of the process: the
// documents are public law, the same for every caller.
var defaultUpstreamDocCache = newUpstreamDocCache(upstreamDocCacheTTL, upstreamDocCacheMax)

func upstreamDocCacheKey(remoteID string, p types.FederationReadParams) string {
	return fmt.Sprintf("%s|o=%d|l=%d|c=%d|q=%s|s=%s", remoteID, p.Offset, p.Limit, p.Context,
		strings.TrimSpace(p.Query), strings.TrimSpace(p.Section))
}

func (c *upstreamDocCache) get(key string) *types.FederationDocumentResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil
	}
	if !c.now().Before(e.expires) {
		delete(c.entries, key)
		return nil
	}
	return e.resp
}

func (c *upstreamDocCache) put(key string, resp *types.FederationDocumentResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= c.max {
		// drop the expired, then the entry closest to expiry
		oldestKey, oldest := "", time.Time{}
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
				continue
			}
			if oldestKey == "" || e.expires.Before(oldest) {
				oldestKey, oldest = k, e.expires
			}
		}
		if len(c.entries) >= c.max && oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = upstreamDocEntry{resp: resp, expires: now.Add(c.ttl)}
}

// upstreamReader is the part read_document and search_document_section
// share: the client, whether this turn's scope includes it, the cache.
type upstreamReader struct {
	up      interfaces.FederationUpstream
	inScope bool
	cache   *upstreamDocCache
}

// admits reports whether a "tw-" id may be read in this turn: only when
// the turn's scope includes the upstream (the rule search_knowledge uses
// to ask it) and an upstream is configured.
func (r upstreamReader) admits(ctx context.Context, id string) bool {
	return authorizeUpstreamID(r.up != nil && r.inScope && !types.NoUpstreamFanOut(ctx) && r.up.Enabled(ctx), id) == nil
}

// enabled reports whether this turn may read the upstream at all (admits
// for any id).
func (r upstreamReader) enabled(ctx context.Context) bool {
	return r.up != nil && r.inScope && !types.NoUpstreamFanOut(ctx) && r.up.Enabled(ctx)
}

// FetchUpstreamDocument reads an upstream document (id with or without
// the prefix) through the shared short-lived cache and returns a copy whose
// ids (Document and every id key of Data) carry the prefix, plus the
// unprefixed ids it rewrote (for text output). The read_document /
// search_document_section tools and the web route GET
// /api/v1/upstream/documents/:id both use it; the non-agent chat pipeline
// can too.
func FetchUpstreamDocument(
	ctx context.Context, up interfaces.FederationUpstream, id string, params types.FederationReadParams,
) (*types.FederationDocumentResponse, []string, error) {
	return fetchUpstreamDocument(ctx, up, defaultUpstreamDocCache, id, params)
}

func fetchUpstreamDocument(
	ctx context.Context, up interfaces.FederationUpstream, cache *upstreamDocCache, id string,
	params types.FederationReadParams,
) (*types.FederationDocumentResponse, []string, error) {
	if up == nil {
		return nil, nil, types.ErrFederationUpstreamDisabled
	}
	if cache == nil {
		cache = defaultUpstreamDocCache
	}
	remote := types.FederationRemoteID(id)
	key := upstreamDocCacheKey(remote, params)
	resp := cache.get(key)
	if resp == nil {
		var err error
		resp, err = up.ReadDocument(ctx, remote, params)
		if err != nil {
			return nil, nil, err
		}
		if resp == nil {
			return nil, nil, types.ErrFederationUpstreamUnavailable
		}
		cache.put(key, resp)
	}
	data, ids := PrefixUpstreamIDs(resp.Data)
	out := *resp
	out.Data = data
	doc := resp.Document
	if doc.KnowledgeID != "" {
		ids = append(ids, doc.KnowledgeID)
	}
	if doc.KnowledgeBaseID != "" {
		ids = append(ids, doc.KnowledgeBaseID)
	}
	doc.KnowledgeID = types.FederationUpstreamID(doc.KnowledgeID)
	doc.KnowledgeBaseID = types.FederationUpstreamID(doc.KnowledgeBaseID)
	out.Document = doc
	ids = nonEmpty(ids)
	out.Output = prefixIDsInText(resp.Output, ids)
	return &out, ids, nil
}

// read serves one upstream reading as a tool result. id is the prefixed id.
func (r upstreamReader) read(
	ctx context.Context, toolName, id string, params types.FederationReadParams,
) *types.ToolResult {
	resp, _, err := fetchUpstreamDocument(ctx, r.up, r.cache, id, params)
	if err != nil {
		reason := UpstreamFailureReason(err)
		if reason == "" {
			reason = UpstreamReasonUnavailable
		}
		logger.Warnf(ctx, "[Tool][Upstream] %s of %s failed (%s): %v", toolName, id, reason, err)
		st := UpstreamStatus{Asked: true, Unavailable: true, Reason: reason}
		msg := upstreamReadUnavailable
		if reason == UpstreamReasonRejected {
			// the upstream answered: the document is not there
			msg = fmt.Sprintf("id %s is neither a document (dN) nor a chunk (cN) of %s", id, UpstreamOriginLabel)
			st = UpstreamStatus{Asked: true, OK: true}
		}
		data := map[string]interface{}{
			"origin":       UpstreamOrigin,
			"origin_label": UpstreamOriginLabel,
			"upstream":     st.Map(),
		}
		if st.Unavailable {
			data["upstream_unavailable"] = true
		}
		return &types.ToolResult{Success: false, Error: msg, Data: data}
	}
	data := resp.Data
	data["origin"] = UpstreamOrigin
	data["origin_label"] = UpstreamOriginLabel
	data["knowledge_base_name"] = resp.Document.KnowledgeBaseName
	if resp.Document.LegalDocumentID != "" {
		data["legal_document_id"] = resp.Document.LegalDocumentID
	}
	st := UpstreamStatus{Asked: true, OK: true}
	data["upstream"] = st.Map()
	markUpstreamChunks(data, resp.Document.KnowledgeBaseName)
	result := &types.ToolResult{Success: resp.Success, Output: resp.Output, Error: resp.Error, Data: data}
	if !resp.Success && result.Error == "" {
		result.Error = "văn bản ở " + UpstreamOriginLabel + " không đọc được với các tham số này"
	}
	return result
}

// markUpstreamChunks names the source in the metadata the model reads with
// each chunk (knowledge_metadata, rendered as the document's metadata).
func markUpstreamChunks(data map[string]interface{}, kbName string) {
	mark := func(row map[string]interface{}) {
		existing, _ := row["knowledge_metadata"].(string)
		row["knowledge_metadata"] = upstreamRowNote(kbName, existing)
		row["origin"] = UpstreamOrigin
	}
	switch rows := data["chunks"].(type) {
	case []interface{}:
		for _, r := range rows {
			if m, ok := r.(map[string]interface{}); ok {
				mark(m)
			}
		}
	case []map[string]interface{}:
		for _, m := range rows {
			mark(m)
		}
	}
}

func nonEmpty(ids []string) []string {
	out := ids[:0:0]
	for _, id := range ids {
		if strings.TrimSpace(id) != "" && !types.IsFederationUpstreamID(id) {
			out = append(out, id)
		}
	}
	return out
}

// upstreamIDArgKeys are the argument keys of a tool call that carry a
// knowledge, chunk or knowledge-base id.
var upstreamIDArgKeys = map[string]bool{
	"id": true, "ids": true,
	"knowledge_id": true, "knowledge_ids": true,
	"chunk_id": true, "chunk_ids": true,
	"knowledge_base_id": true, "knowledge_base_ids": true,
	"kb_id": true, "kb_ids": true,
	"document_id": true, "document_ids": true,
}

// upstreamAwareTool is implemented by the tools that read "tw-" ids
// themselves (search_knowledge, read_document, search_document_section).
type upstreamAwareTool interface {
	acceptsUpstreamIDs()
}

func (*SearchKnowledgeTool) acceptsUpstreamIDs()       {}
func (*ReadDocumentTool) acceptsUpstreamIDs()          {}
func (*SearchDocumentSectionTool) acceptsUpstreamIDs() {}

// upstreamIDInArgs returns the first upstream id under an id key of a
// tool call's arguments (top level or one array deep), "" when none.
func upstreamIDInArgs(args map[string]interface{}) string {
	for key, v := range args {
		if !upstreamIDArgKeys[key] {
			continue
		}
		switch t := v.(type) {
		case string:
			if id, ok := NormalizeUpstreamID(t); ok {
				return id
			}
		case []interface{}:
			for _, item := range t {
				if s, ok := item.(string); ok {
					if id, ok := NormalizeUpstreamID(s); ok {
						return id
					}
				}
			}
		}
	}
	return ""
}
