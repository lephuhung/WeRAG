// Package mcpserver hosts WeKnora's own MCP server surface: the Streamable
// HTTP endpoint that external MCP clients (Claude Desktop, Cursor, VS Code
// Copilot, ...) connect to. Every request is authenticated by
// middleware.MCPEndpointAuth against a workspace MCPEndpoint row, and the
// endpoint's tool allowlist and knowledge-base scope decide what the client
// can see and call.
//
// A single mcp-go server instance is registered with the full tool catalog;
// per-endpoint visibility is applied through a tool filter (tools/list) and a
// handler middleware (tools/call), both keyed off the endpoint on the request
// context. The transport runs stateless so any replica can answer any call.
package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/ratelimit"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	serverName    = "weknora"
	serverVersion = "1.0.0"

	rateLimitKeyPrefix = "mcp:endpoint:ratelimit:"
	lastUsedTouchEvery = time.Minute
)

var errNoEndpoint = errors.New("mcp endpoint missing from request context")

// Server wires the tool catalog onto an mcp-go server and exposes it as an
// http.Handler.
type Server struct {
	kbService            interfaces.KnowledgeBaseService
	knowledgeService     interfaces.KnowledgeService
	chunkService         interfaces.ChunkService
	wikiService          interfaces.WikiPageService
	sessionService       interfaces.SessionService
	messageService       interfaces.MessageService
	agentService         interfaces.CustomAgentService
	kbAccessGrantService interfaces.KBAccessGrantService
	tenantService        interfaces.TenantService
	// usageGuard refuses an ask the workspace's usage package does not cover.
	usageGuard          interfaces.UsageGuard
	abbreviationService interfaces.AbbreviationService
	// legalCatalogService / legalReviewService back the read-only legal
	// tool group (tools_legal.go); nil when the catalogue is not wired.
	legalCatalogService interfaces.LegalCatalogService
	legalReviewService  interfaces.LegalReviewService
	// wikiCatalogue rebuilds catalogue-mode wikis (legal_wiki_rebuild);
	// vbplHTTP fetches documents from vbpl.vn (nil = default client).
	wikiCatalogue *service.WikiCatalogueOverviewService
	vbplHTTP      *http.Client
	// legalFeed ingests from vbpl.vn (shared with the SuperAdmin request
	// queue); legalRequests lists that queue (legal_list_requests). Set by
	// SetLegalFeed; nil builds the feed from db and knowledgeService.
	legalFeed     *service.LegalFeedService
	legalRequests interfaces.LegalRequestRepository
	// legalDrafts fetches scanned PDFs into reviewed OCR drafts
	// (legal_fetch_draft) and summarizes them on request rows.
	legalDrafts  interfaces.LegalDraftService
	endpointRepo interfaces.MCPEndpointRepository
	// userTokens records last use of personal tokens (/mcp); set by
	// SetUserTokens.
	userTokens interfaces.MCPUserTokenService
	// connectGrants records last use of OAuth-connected apps (/mcp with an
	// access token); set by SetConnectGrants.
	connectGrants interfaces.MCPConnectGrantToucher
	// usageMeter charges personal-token calls (usage.go); set by
	// SetUsageMeter, nil charges nothing.
	usageMeter interfaces.UsageMeter
	db         *gorm.DB
	cfg        *config.Config

	limiter   *ratelimit.Limiter
	lastTouch sync.Map // endpoint or token key -> time.Time of the last last_used_at write

	mcp     *server.MCPServer
	handler http.Handler
}

// NewServer builds the MCP server and its Streamable HTTP transport.
func NewServer(
	kbService interfaces.KnowledgeBaseService,
	knowledgeService interfaces.KnowledgeService,
	chunkService interfaces.ChunkService,
	wikiService interfaces.WikiPageService,
	sessionService interfaces.SessionService,
	messageService interfaces.MessageService,
	agentService interfaces.CustomAgentService,
	kbAccessGrantService interfaces.KBAccessGrantService,
	tenantService interfaces.TenantService,
	abbreviationService interfaces.AbbreviationService,
	endpointRepo interfaces.MCPEndpointRepository,
	db *gorm.DB,
	cfg *config.Config,
	redisClient *redis.Client,
	usageGuard interfaces.UsageGuard,
	legalCatalogService interfaces.LegalCatalogService,
	legalReviewService interfaces.LegalReviewService,
	wikiCatalogue *service.WikiCatalogueOverviewService,
) *Server {
	s := &Server{
		kbService:            kbService,
		knowledgeService:     knowledgeService,
		chunkService:         chunkService,
		wikiService:          wikiService,
		sessionService:       sessionService,
		messageService:       messageService,
		agentService:         agentService,
		kbAccessGrantService: kbAccessGrantService,
		tenantService:        tenantService,
		usageGuard:           usageGuard,
		abbreviationService:  abbreviationService,
		legalCatalogService:  legalCatalogService,
		legalReviewService:   legalReviewService,
		wikiCatalogue:        wikiCatalogue,
		endpointRepo:         endpointRepo,
		db:                   db,
		cfg:                  cfg,
		limiter:              ratelimit.New(redisClient, rateLimitKeyPrefix, time.Minute, ""),
	}
	// The local fallback map only grows without periodic eviction; the server
	// lives for the whole process so the cleanup goroutine never stops.
	go s.limiter.StartCleanup(make(chan struct{}))
	// One stateless server serves both surfaces, so the personal text is
	// swapped in per request: the hook sees the HTTP request context and the
	// result is serialised after it runs.
	hooks := &server.Hooks{}
	hooks.AddAfterInitialize(personalInstructionsHook)
	s.mcp = server.NewMCPServer(
		serverName,
		serverVersion,
		server.WithToolCapabilities(false),
		server.WithRecovery(),
		server.WithToolFilter(s.filterTools),
		server.WithToolHandlerMiddleware(s.guardTool),
		server.WithInstructions(serverInstructions),
		server.WithHooks(hooks),
	)
	s.mcp.AddTools(s.toolCatalog()...)
	s.handler = server.NewStreamableHTTPServer(
		s.mcp,
		server.WithStateLess(true),
	)
	return s
}

// Handler returns the http.Handler to mount under /mcp/:endpoint_id. The
// caller must run MCPEndpointAuth first; the handler trusts the context.
func (s *Server) Handler() http.Handler {
	return s.handler
}

const serverInstructions = "WeKnora knowledge server for one organization. Start with list_knowledge_bases to see what is in scope, " +
	"then use search_knowledge for semantic questions, grep_chunks for exact keywords, read_document to read " +
	"a whole document, and ask to get a synthesized answer with citations. Wiki tools browse the generated " +
	"wiki when a knowledge base has one. Write tools (add/update/delete_document) exist only on endpoints " +
	"that enabled them. Legal tools (legal_*) read the platform legal catalogue: legal_check_status for the " +
	"validity of one Vietnamese legal document, legal_find_related for guiding/amending/replacing documents, " +
	"legal_catalog_search to find catalogue rows, legal_list_ingested and legal_expiry_audit to compare the " +
	"public legal knowledge bases with the catalogue, legal_list_missing for in-scope documents not yet " +
	"ingested (with the knowledge base to feed them into), legal_list_requests for the documents users asked for that the system lacks, legal_catalog_sync_status for the catalogue's freshness. " +
	"Legal write tools (legal_ingest_document, legal_fetch_draft, legal_remove_document, legal_apply_expiry_audit, " +
	"legal_review_scan, legal_wiki_rebuild) feed the public legal knowledge bases from vbpl.vn and exist only on endpoints " +
	"that enabled them; a document vbpl.vn has only as a scanned PDF goes through legal_fetch_draft (an OCR draft a " +
	"SuperAdmin reviews), never straight into a knowledge base."

// personalServerInstructions is what /mcp (personal or OAuth token) gets: the
// organization text names ask, wiki and write tools a personal caller never sees.
const personalServerInstructions = "WeKnora knowledge server, retrieval only: it returns passages and documents, " +
	"your own model writes the answer. Start with list_knowledge_bases to see the knowledge bases you can read. " +
	"Use search_knowledge for questions by meaning and grep_chunks for exact terms, numbers or codes; " +
	"list_documents lists a knowledge base's documents and read_document reads one (pass query to get only the " +
	"chunks containing a phrase). Legal tools read the platform catalogue of Vietnamese legal documents: " +
	"legal_check_status tells whether a document is still in force, legal_find_related finds the documents that " +
	"guide, amend or replace it, legal_catalog_search finds catalogue rows by số ký hiệu or title. " +
	"When you answer, cite the document title and the Điều/khoản from the returned text. Each call is charged by " +
	"the tokens of the data it returns, so prefer a precise search over reading whole documents."

// personalInstructionsHook replaces the initialize instructions for personal
// calls; organization endpoints keep serverInstructions.
func personalInstructionsHook(ctx context.Context, _ any, _ *mcp.InitializeRequest, result *mcp.InitializeResult) {
	if result == nil {
		return
	}
	if tok, ok := types.MCPUserTokenFromContext(ctx); ok && tok != nil {
		result.Instructions = personalServerInstructions
	}
}

// SetLegalFeed wires the shared vbpl.vn ingest and the legal document
// request queue.
func (s *Server) SetLegalFeed(feed *service.LegalFeedService, requests interfaces.LegalRequestRepository) {
	s.legalFeed, s.legalRequests = feed, requests
}

// SetLegalDrafts wires the OCR drafts of scanned legal documents.
func (s *Server) SetLegalDrafts(drafts interfaces.LegalDraftService) {
	s.legalDrafts = drafts
}

// SetConnectGrants wires the OAuth-connected apps (last-use tracking).
func (s *Server) SetConnectGrants(grants interfaces.MCPConnectGrantToucher) {
	s.connectGrants = grants
}

// SetUserTokens wires the personal MCP tokens (last-use tracking).
func (s *Server) SetUserTokens(tokens interfaces.MCPUserTokenService) {
	s.userTokens = tokens
}

// SetUsageMeter wires the meter personal-token calls are charged to.
func (s *Server) SetUsageMeter(meter interfaces.UsageMeter) {
	s.usageMeter = meter
}

// endpointFromContext returns the endpoint authenticated for this call.
func endpointFromContext(ctx context.Context) (*types.MCPEndpoint, error) {
	ep, ok := ctx.Value(types.MCPEndpointContextKey).(*types.MCPEndpoint)
	if !ok || ep == nil {
		return nil, errNoEndpoint
	}
	return ep, nil
}

// filterTools hides catalog entries the endpoint did not enable.
func (s *Server) filterTools(ctx context.Context, all []mcp.Tool) []mcp.Tool {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return nil
	}
	out := make([]mcp.Tool, 0, len(all))
	for _, t := range all {
		if toolAllowed(ctx, ep, t.Name) {
			out = append(out, t)
		}
	}
	return out
}

// toolAllowed is the endpoint allowlist, intersected with the personal
// read-only set when the call came in with a personal token (the synthetic
// endpoint already lists only those; this keeps it true whatever it lists).
func toolAllowed(ctx context.Context, ep *types.MCPEndpoint, name string) bool {
	if !ep.HasTool(name) {
		return false
	}
	if _, personal := types.MCPUserTokenFromContext(ctx); personal {
		return types.IsMCPPersonalTool(name)
	}
	return true
}

// guardTool enforces the allowlist and rate limit on every tools/call, so a
// client cannot invoke a hidden tool by name. It is the single choke point
// of every tool call: a personal-token call carries its token here
// (types.MCPUserTokenFromContext) and is checked against, then charged to,
// the person's usage package (runCharged); organization endpoints are not.
func (s *Server) guardTool(next server.ToolHandlerFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ep, err := endpointFromContext(ctx)
		if err != nil {
			return mcp.NewToolResultError("unauthorized"), nil
		}
		if !toolAllowed(ctx, ep, req.Params.Name) {
			return mcp.NewToolResultErrorf("tool %q is not enabled on this endpoint", req.Params.Name), nil
		}
		if !s.limiter.Allow(ctx, ep.ID, ep.RateLimitPerMinute) {
			return mcp.NewToolResultError("rate limit exceeded for this endpoint, retry shortly"), nil
		}
		tok, personal := types.MCPUserTokenFromContext(ctx)
		if !personal {
			// organization endpoints: the organization's own tooling, never charged
			s.touchLastUsed(ctx, ep.ID)
			return next(ctx, req)
		}
		if tok.OAuthGrantID != "" {
			s.touchGrantLastUsed(ctx, tok.OAuthGrantID)
		} else {
			s.touchUserTokenLastUsed(ctx, tok.ID)
		}
		return s.runCharged(ctx, req, next)
	}
}

// touchLastUsed records activity at most once a minute per endpoint.
func (s *Server) touchLastUsed(ctx context.Context, endpointID string) {
	if s.endpointRepo == nil {
		return
	}
	s.touchOnce(ctx, endpointID, func(bg context.Context) error {
		return s.endpointRepo.TouchLastUsed(bg, endpointID)
	})
}

// touchUserTokenLastUsed records activity at most once a minute per personal
// token; the synthetic endpoint id never reaches the endpoint table.
func (s *Server) touchUserTokenLastUsed(ctx context.Context, tokenID string) {
	if s.userTokens == nil {
		return
	}
	s.touchOnce(ctx, "user-token:"+tokenID, func(bg context.Context) error {
		return s.userTokens.TouchLastUsed(bg, tokenID)
	})
}

// touchGrantLastUsed is touchUserTokenLastUsed for a connected app.
func (s *Server) touchGrantLastUsed(ctx context.Context, grantID string) {
	if s.connectGrants == nil {
		return
	}
	s.touchOnce(ctx, "oauth-grant:"+grantID, func(bg context.Context) error {
		return s.connectGrants.TouchGrant(bg, grantID)
	})
}

func (s *Server) touchOnce(ctx context.Context, key string, write func(context.Context) error) {
	now := time.Now()
	if prev, ok := s.lastTouch.Load(key); ok {
		if last, ok := prev.(time.Time); ok && now.Sub(last) < lastUsedTouchEvery {
			return
		}
	}
	s.lastTouch.Store(key, now)
	go func() {
		bg, cancel := context.WithTimeout(logger.CloneContext(ctx), 5*time.Second)
		defer cancel()
		if err := write(bg); err != nil {
			logger.Warnf(bg, "[mcpserver] touch last_used failed for %s: %v", key, err)
		}
	}()
}

// toolCatalog lists every tool with its handler. Order matches the settings
// catalog so tools/list is stable.
func (s *Server) toolCatalog() []server.ServerTool {
	return []server.ServerTool{
		{Tool: listKnowledgeBasesTool(), Handler: s.handleListKnowledgeBases},
		{Tool: searchKnowledgeTool(), Handler: s.handleSearchKnowledge},
		{Tool: grepChunksTool(), Handler: s.handleGrepChunks},
		{Tool: listDocumentsTool(), Handler: s.handleListDocuments},
		{Tool: readDocumentTool(), Handler: s.handleReadDocument},
		{Tool: askTool(), Handler: s.handleAsk},
		{Tool: wikiSearchTool(), Handler: s.handleWikiSearch},
		{Tool: wikiReadPageTool(), Handler: s.handleWikiReadPage},
		{Tool: wikiIndexTool(), Handler: s.handleWikiIndex},
		{Tool: addDocumentTool(), Handler: s.handleAddDocument},
		{Tool: updateDocumentTool(), Handler: s.handleUpdateDocument},
		{Tool: deleteDocumentTool(), Handler: s.handleDeleteDocument},
		{Tool: legalCheckStatusTool(), Handler: s.handleLegalCheckStatus},
		{Tool: legalFindRelatedTool(), Handler: s.handleLegalFindRelated},
		{Tool: legalCatalogSearchTool(), Handler: s.handleLegalCatalogSearch},
		{Tool: legalListIngestedTool(), Handler: s.handleLegalListIngested},
		{Tool: legalExpiryAuditTool(), Handler: s.handleLegalExpiryAudit},
		{Tool: legalSyncStatusTool(), Handler: s.handleLegalSyncStatus},
		{Tool: legalListMissingTool(), Handler: s.handleLegalListMissing},
		{Tool: legalListRequestsTool(), Handler: s.handleLegalListRequests},
		{Tool: legalIngestTool(), Handler: s.handleLegalIngest},
		{Tool: legalFetchDraftTool(), Handler: s.handleLegalFetchDraft},
		{Tool: legalRemoveTool(), Handler: s.handleLegalRemove},
		{Tool: legalApplyExpiryTool(), Handler: s.handleLegalApplyExpiry},
		{Tool: legalReviewScanTool(), Handler: s.handleLegalReviewScan},
		{Tool: legalWikiRebuildTool(), Handler: s.handleLegalWikiRebuild},
	}
}

// toolResultFromAgentTool converts an agent tool result into an MCP result.
// Agent tools already format their Output for a model reader, so the text
// is passed through; Data is attached as structured content when present.
func toolResultFromAgentTool(res *types.ToolResult, err error) *mcp.CallToolResult {
	if err != nil && (res == nil || res.Error == "") {
		return mcp.NewToolResultError(err.Error())
	}
	if res == nil {
		return mcp.NewToolResultError("tool returned no result")
	}
	if !res.Success {
		msg := res.Error
		if msg == "" {
			msg = res.Output
		}
		if msg == "" {
			msg = "tool failed"
		}
		return mcp.NewToolResultError(msg)
	}
	if len(res.Data) > 0 {
		return mcp.NewToolResultStructured(res.Data, res.Output)
	}
	return mcp.NewToolResultText(res.Output)
}
