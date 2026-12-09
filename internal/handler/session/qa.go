package session

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/storageurl"
	"github.com/Tencent/WeKnora/internal/stream"
	"github.com/Tencent/WeKnora/internal/tracing/langfuse"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	maxAttachmentUploadsPerRequest = 5
	maxAttachmentUploadTotalBytes  = int64(100 * 1024 * 1024)
)

// qaRequestContext holds all the common data needed for QA requests
type qaRequestContext struct {
	ctx                   context.Context
	c                     *gin.Context
	sessionID             string
	requestID             string
	receivedAt            time.Time // Wall-clock time the handler started processing the request
	query                 string
	session               *types.Session
	customAgent           *types.CustomAgent
	assistantMessage      *types.Message
	knowledgeBaseIDs      []string
	knowledgeIDs          []string
	tagScopes             []types.TagScope
	tagIDs                []string
	mcpServiceIDs         []string
	skillNames            []string
	summaryModelID        string
	localBrowserEnabled   bool
	webSearchEnabled      bool
	mentionedItems        types.MentionedItems
	effectiveTenantID     uint64                   // tenant ID for model/KB/MCP resolution when the run executes in another workspace (e.g. wiki fixer on a granted KB); 0 = use context tenant
	images                []ImageAttachment        // Uploaded images with analysis text
	userMessageID         string                   // Created user message ID (populated after createUserMessage)
	userCreatedAt         time.Time                // Persisted user message timestamp, echoed on agent_query
	channel               string                   // Source channel: "web", "api", "im", etc.
	attachments           types.MessageAttachments // Processed base64 file attachments (legacy inline uploads)
	attachmentIDs         []string                 // Pre-uploaded session-scoped document IDs, resolved after SSE starts
	attachmentMetas       types.MessageAttachments // Metadata-only view of attachmentIDs for the persisted user message
	suggestionAttribution *types.SuggestionAttribution
	questionOrigin        *types.QuestionOrigin
	// documentSelection is the editor passage the user highlighted (already
	// normalized: trimmed, capped); nil when none.
	documentSelection *types.DocumentSelection
	// documentTemplate is the turn's template request (normalized), nil
	// when none.
	documentTemplate *types.DocumentTemplateRequest
	// mentionedDocumentIDs are the editable documents (workspace IDs) the
	// user named with @ in this turn, checked against the session.
	mentionedDocumentIDs []string
	// documents is what the entry's one listing of the session documents
	// found (pinDocumentAssistantForTurn); unknown on paths that skip it.
	documents sessionDocuments
	// resourceRewriter turns internal storage references in the outbound stream
	// into directly loadable URLs when the caller asks for `resource_urls=public`.
	// Disabled (a pass-through) in the default handle mode.
	resourceRewriter *storageurl.StreamRewriter

	// steerSink bridges the engine's round-boundary drain to the steer
	// sub-list and user-row persistence. Set by setupSSEStream for agent
	// runs only.
	steerSink *steerSink

	// Snapshot of the request fields needed to persist the input-bar state
	// for session restoration. Kept verbatim from the request so we record
	// what the user had selected on the UI (not server-side resolutions).
	reqAgentEnabled bool
	reqAgentID      string

	// skipSSE is set for server-started follow-up runs (steer backlog after
	// the previous turn exits). Events still land in StreamManager so the
	// client can attach via continue-stream; nothing is written to gin.
	skipSSE bool
	// steerCarryOver is appended to this run's steer sub-list before the run
	// is published as live, so leftover inject / after messages from the
	// previous run are visible to this engine from round 1 and to any client
	// that reloads the queue.
	steerCarryOver []interfaces.StreamEvent

	// clarificationRequestID / clarificationVersion resume a waiting
	// abbreviation clarification turn. They are pointers only — the backend
	// gate re-validates the stored turn, owner scope and frozen snapshot.
	clarificationRequestID string
	abbreviationAskWords   []string
	clarificationVersion   *uint64
}

// buildQARequest converts the qaRequestContext into a types.QARequest for service invocation.
// steerSink rides along when the caller set one, so agent runs drain mid-run
// message injections at round boundaries.
func (rc *qaRequestContext) buildQARequest() *types.QARequest {
	imageURLs, imageDescription := extractImageURLsAndOCRText(rc.images)
	req := &types.QARequest{
		Session:                rc.session,
		Query:                  rc.query,
		AssistantMessageID:     rc.assistantMessage.ID,
		SummaryModelID:         rc.summaryModelID,
		CustomAgent:            rc.customAgent,
		KnowledgeBaseIDs:       rc.knowledgeBaseIDs,
		KnowledgeIDs:           rc.knowledgeIDs,
		TagScopes:              rc.tagScopes,
		MCPServiceIDs:          rc.mcpServiceIDs,
		SkillNames:             rc.skillNames,
		ImageURLs:              imageURLs,
		ImageDescription:       imageDescription,
		UserMessageID:          rc.userMessageID,
		WebSearchEnabled:       rc.webSearchEnabled,
		LocalBrowserEnabled:    rc.localBrowserEnabled,
		Attachments:            rc.attachments,
		QuestionOrigin:         rc.questionOrigin,
		DocumentSelection:      rc.documentSelection,
		DocumentTemplate:       rc.documentTemplate,
		Channel:                rc.channel,
		MentionedDocumentIDs:   rc.mentionedDocumentIDs,
		ClarificationRequestID: rc.clarificationRequestID,
		ClarificationVersion:   rc.clarificationVersion,
		AbbreviationAskWords:   rc.abbreviationAskWords,
	}
	if rc.steerSink != nil {
		req.SteerSink = rc.steerSink
	}
	return req
}

// parseQARequest parses and validates a QA request, returns the request context
func (h *Handler) parseQARequest(c *gin.Context, logPrefix string) (*qaRequestContext, *CreateKnowledgeQARequest, error) {
	receivedAt := time.Now()
	ctx := logger.CloneContext(c.Request.Context())
	requestID := secutils.SanitizeForLog(c.GetString(types.RequestIDContextKey.String()))
	logger.Infof(ctx, "[%s] TTFB:start request_id=%s received_at=%d",
		logPrefix, requestID, receivedAt.UnixMilli())

	// Get session ID from URL parameter
	sessionID := secutils.SanitizeForLog(c.Param("session_id"))
	if sessionID == "" {
		logger.Error(ctx, "Session ID is empty")
		return nil, nil, errors.NewBadRequestError(errors.ErrInvalidSessionID.Error())
	}

	// Parse request body
	var request CreateKnowledgeQARequest
	if err := c.ShouldBindJSON(&request); err != nil {
		logger.Error(ctx, "Failed to parse request data", err)
		return nil, nil, errors.NewBadRequestError(err.Error())
	}
	// A Guest in the public portal runs the basic agents (or a bought
	// add-on) over platform public knowledge and their own uploads.
	portal := types.InPublicPortal(ctx)
	if portal {
		restrictPublicPortalRequest(ctx, &request)
	}

	// Validate query content
	if request.Query == "" {
		logger.Error(ctx, "Query content is empty")
		return nil, nil, errors.NewBadRequestError("Query content cannot be empty")
	}
	if h.inputGate != nil {
		if err := h.inputGate.QuestionTooLong(ctx, request.Query); err != nil {
			return nil, nil, err
		}
	}

	// Resolve the storage-reference representation up front: once the SSE stream
	// has started an invalid value can no longer be reported as a 400.
	resourceRewriter, err := h.resolveStreamRewriter(c)
	if err != nil {
		logger.Warnf(ctx, "Rejected resource URL mode: %v", err)
		return nil, nil, err
	}
	if h.suggestionService != nil && request.SuggestionAttribution != nil {
		if err := h.suggestionService.ValidateAttribution(ctx, sessionID, request.Query, request.SuggestionAttribution); err != nil {
			return nil, nil, errors.NewBadRequestError("invalid suggestion attribution")
		}
	}

	// SSRF protection: strip client-supplied URL/Caption fields from image attachments.
	// The URL field must only be populated server-side by saveImageAttachments; an
	// attacker could inject internal network URLs to trigger SSRF via the LLM provider.
	for i := range request.Images {
		request.Images[i].URL = ""
		request.Images[i].Caption = ""
	}

	// Log request details
	if requestJSON, err := json.Marshal(request); err == nil {
		logger.Infof(ctx, "[%s] Request: session_id=%s, request=%s",
			logPrefix, sessionID, secutils.SanitizeForLog(secutils.CompactImageDataURLForLog(string(requestJSON))))
	}

	// Get session. QA writes new messages into the session, so use the strict
	// owner scope: a tenant admin may read an API-key session but must not be
	// able to post messages to it (which would otherwise fail later at message
	// creation with a 500 instead of a clean not-found).
	session, err := h.sessionService.GetOwnedSession(ctx, sessionID)
	if err != nil {
		logger.Errorf(ctx, "Failed to get session, session ID: %s, error: %v", sessionID, err)
		return nil, nil, errors.NewNotFoundError("Session not found")
	}

	// A session that holds an editable document belongs to the document
	// assistant: another agent has no tools for the document, so a request
	// from a stale tab or the API naming one is run by the assistant.
	// A Guest's session pins the same way (the portal has document routes).
	pinnedAgentID, documents := h.pinDocumentAssistantForTurn(ctx, session, request.AgentID)
	request.AgentID = pinnedAgentID

	// Get custom agent if agent_id is provided.
	customAgent, effectiveTenantID := h.resolveAgent(ctx, c, request.AgentID)
	if err := unavailableAgentError(request.AgentID, customAgent); err != nil {
		return nil, nil, h.explainEndedAddon(ctx, request.AgentID, err)
	}
	if portal {
		if err := portalAgentUnavailable(customAgent); err != nil {
			return nil, nil, err
		}
		customAgent = enforcePortalAgentConfig(customAgent)
	}

	// Merge @mentioned items into knowledge_base_ids and knowledge_ids
	kbIDs, knowledgeIDs := mergeKnowledgeTargets(request.KnowledgeBaseIDs, request.KnowledgeIds, request.MentionedItems)
	if err := types.AuthorizeTenantAPIKeyKnowledgeTargets(ctx, kbIDs, knowledgeIDs); err != nil {
		return nil, nil, err
	}

	// The built-in wiki fixer is invoked from a KB page, not from a tenant's
	// regular agent picker. When the KB is shared, run it in the source tenant
	// only if the caller has edit permission, so KB-scoped models/tools resolve
	// without granting viewers write capability.
	if customAgent != nil && customAgent.ID == types.BuiltinWikiFixerID {
		if scopedAgent, scopedTenantID := h.resolveWikiFixerTenantScope(
			ctx,
			customAgent,
			c.GetUint64(types.TenantIDContextKey.String()),
			types.TenantRoleFromContext(ctx),
			kbIDs,
		); scopedTenantID != 0 {
			customAgent = scopedAgent
			effectiveTenantID = scopedTenantID
		}
	}

	// A per-request model override resolves in the workspace the run executes
	// in. For a shared agent, or the wiki fixer moved into a shared KB's
	// workspace, that is the owner's, where it could select any of the owner's
	// models; it would also be stored as the message's model for follow-ups.
	if effectiveTenantID != 0 && effectiveTenantID != c.GetUint64(types.TenantIDContextKey.String()) {
		request.SummaryModelID = ""
	}

	// Response-mode models are platform-owned assignments: members and tenant
	// admins pick a mode in the composer, not a model. Only callers allowed to
	// manage model config (system admins, platform API keys) may override the
	// model a request runs on; everyone else's summary_model_id is dropped
	// before it can reach model resolution or the stored message.
	if !types.CanManageModelConfig(ctx) {
		request.SummaryModelID = ""
	}

	if request.LocalBrowserEnabled && (customAgent == nil || !customAgent.IsAgentMode()) {
		return nil, nil, errors.NewBadRequestError("Local browser requires an agent with tool calling enabled")
	}

	// Log merge results for debugging
	logger.Infof(ctx, "[%s] @mention merge: request.KnowledgeBaseIDs=%v, request.MentionedItems=%d, merged kbIDs=%v, merged knowledgeIDs=%v",
		logPrefix, request.KnowledgeBaseIDs, len(request.MentionedItems), kbIDs, knowledgeIDs)

	// Process inline base64 images: decode and save to storage.
	// VLM analysis for RAG paths is deferred to the pipeline rewrite step.
	// For pure chat paths with non-vision models, VLM analysis runs here as fallback.
	if len(request.Images) > 0 {
		if customAgent == nil || !customAgent.Config.ImageUploadEnabled {
			logger.Warnf(ctx, "[%s] Image upload is not enabled for this agent, rejecting %d images", logPrefix, len(request.Images))
			return nil, nil, errors.NewBadRequestError("Image upload is not enabled for this agent")
		}
		tenantID := c.GetUint64(types.TenantIDContextKey.String())
		agentStorageProvider := customAgent.Config.ImageStorageProvider
		if err := h.saveImageAttachments(ctx, request.Images, tenantID, agentStorageProvider); err != nil {
			logger.Errorf(ctx, "[%s] Failed to save images: %v", logPrefix, err)
			return nil, nil, errors.NewBadRequestError(fmt.Sprintf("Image save failed: %v", err))
		}

		// VLM analysis is always deferred to after SSE stream is up:
		// - Agent mode: runs in async execution flow with tool_call/tool_result events
		// - Normal RAG mode: runs in the pipeline rewrite step with progress events
		// - Normal pure-chat mode: runs in the async goroutine with progress events
	}

	// Process file attachments: decode and save to storage, extract content
	var processedAttachments types.MessageAttachments
	if len(request.AttachmentUploads) > 0 {
		logger.Infof(ctx, "[%s] processing %d attachment(s)", logPrefix, len(request.AttachmentUploads))

		// Decode first and validate actual bytes. Client-declared file_size is
		// metadata only and must not be trusted for memory or sandbox limits.
		maxSize := secutils.GetMaxFileSize()
		decodedAttachments, decodeErr := decodeAndValidateAttachmentUploads(
			request.AttachmentUploads,
			maxAttachmentUploadsPerRequest,
			maxSize,
			maxAttachmentUploadTotalBytes,
		)
		if decodeErr != nil {
			return nil, nil, errors.NewBadRequestError(decodeErr.Error())
		}

		tenantID := c.GetUint64(types.TenantIDContextKey.String())
		attachmentRuntimeCtx := ctx
		if effectiveTenantID != 0 {
			attachmentRuntimeCtx = types.WithExecutionTenant(ctx, effectiveTenantID)
		}

		// Use ASR only when the agent has audio upload enabled.
		asrModelID := ""
		if customAgent != nil && customAgent.Config.AudioUploadEnabled && customAgent.Config.ASRModelID != "" {
			asrModelID = customAgent.Config.ASRModelID
		}

		// Resolve the agent's chat parser engine from attachment file types
		if customAgent != nil {
			for _, att := range request.AttachmentUploads {
				ext := strings.ToLower(filepath.Ext(att.FileName))
				if engine := customAgent.Config.ResolveChatParserEngine(ext); engine != "" {
					attachmentRuntimeCtx = context.WithValue(attachmentRuntimeCtx, types.ChatParserEngineContextKey, engine)
					break
				}
			}
		}

		// Process all attachments concurrently.
		processedAttachments = make(types.MessageAttachments, len(request.AttachmentUploads))
		var wg sync.WaitGroup
		errChan := make(chan error, len(request.AttachmentUploads))

		for i, upload := range request.AttachmentUploads {
			wg.Add(1)
			go func(idx int, att AttachmentUpload) {
				defer wg.Done()

				processed, err := h.attachmentProcessor.ProcessAttachment(
					attachmentRuntimeCtx, decodedAttachments[idx], att.FileName, int64(len(decodedAttachments[idx])), tenantID, asrModelID,
				)
				if err != nil {
					errChan <- fmt.Errorf("attachment %d processing failed: %w", idx+1, err)
					return
				}

				processedAttachments[idx] = *processed
			}(i, upload)
		}

		wg.Wait()
		close(errChan)

		if len(errChan) > 0 {
			err := <-errChan
			logger.Errorf(ctx, "[%s] attachment processing failed: %v", logPrefix, err)
			return nil, nil, errors.NewBadRequestError(fmt.Sprintf("attachment processing failed: %v", err))
		}

		// Extraction failures are non-fatal by design (the attachment carries
		// ParseError so the model is told the file is unreadable) — but they
		// must still leave an audit trail.
		for i := range processedAttachments {
			att := &processedAttachments[i]
			if att.ParseError == "" {
				continue
			}
			h.auditAttachmentFailure(ctx, tenantID, sessionID, requestID, att, "processed", att.ParseError)
		}

		logger.Infof(ctx, "[%s] all attachments processed", logPrefix)
	}

	// Pre-uploaded documents may still be parsing. Only fetch their metadata
	// here (fast, available even while processing) to validate agent file-type
	// limits and to record the attachments on the persisted user message. The
	// heavy content selection happens after the SSE stream is up, so the send
	// is not blocked while parsing finishes (see resolveTemporaryAttachments).
	var attachmentIDs []string
	var attachmentMetas types.MessageAttachments
	if len(request.AttachmentIDs) > 0 {
		normalizedIDs, normErr := normalizeTemporaryAttachmentIDs(request.AttachmentIDs)
		if normErr != nil {
			return nil, nil, errors.NewBadRequestError(normErr.Error())
		}
		tenantID := session.TenantID
		attachmentMetas = make(types.MessageAttachments, 0, len(normalizedIDs))
		for _, id := range normalizedIDs {
			doc, getErr := h.temporaryDocuments.Get(ctx, tenantID, sessionID, id)
			if getErr != nil || doc == nil {
				return nil, nil, errors.NewBadRequestError(
					fmt.Sprintf("attachment %s was not found in this session", secutils.SanitizeForLog(id)))
			}
			if customAgent != nil && len(customAgent.Config.SupportedFileTypes) > 0 {
				ext := strings.TrimPrefix(strings.ToLower(doc.FileType), ".")
				if !containsFileType(customAgent.Config.SupportedFileTypes, ext) {
					return nil, nil, errors.NewBadRequestError(
						fmt.Sprintf("file type %s is not supported by this agent", ext))
				}
			}
			attachmentMetas = append(attachmentMetas, types.MessageAttachment{
				ID: doc.ID, URL: doc.ResourceRef, FileName: doc.FileName,
				FileType: doc.FileType, FileSize: doc.FileSize,
			})
		}
		attachmentIDs = normalizedIDs
	}

	mentionScopes := tagScopesFromMentionedItems(request.MentionedItems)
	requestTagIDs := dedupRequestStrings(request.TagIDs)
	if err := validateUnscopedTagIDs(orphanTagIDsForScope(requestTagIDs, mentionScopes), secutils.SanitizeForLogArray(kbIDs)); err != nil {
		return nil, nil, errors.NewBadRequestError(err.Error())
	}
	tagScopes := mergeTagScopesFromRequestIDs(mentionScopes, requestTagIDs, secutils.SanitizeForLogArray(kbIDs))
	tagIDs := dedupRequestStrings(append(request.TagIDs, mentionedIDsByType(request.MentionedItems, "tag")...))
	mcpServiceIDs := dedupRequestStrings(append(request.MCPServiceIDs, mentionedIDsByType(request.MentionedItems, "mcp")...))
	skillNames := dedupRequestStrings(append(request.SkillNames, mentionedIDsByType(request.MentionedItems, "skill")...))
	executionContext, agentID, agentTenantID, modelID := buildMessageExecutionContext(
		ctx,
		customAgent,
		effectiveTenantID,
		request.SummaryModelID,
		secutils.SanitizeForLogArray(kbIDs),
		secutils.SanitizeForLogArray(knowledgeIDs),
		secutils.SanitizeForLogArray(tagIDs),
		tagScopes,
		secutils.SanitizeForLogArray(mcpServiceIDs),
		secutils.SanitizeForLogArray(skillNames),
		request.WebSearchEnabled,
	)

	executionContext.LocalBrowserEnabled = request.LocalBrowserEnabled

	// Build request context
	reqCtx := &qaRequestContext{
		ctx:         ctx,
		c:           c,
		sessionID:   sessionID,
		requestID:   requestID,
		receivedAt:  receivedAt,
		query:       request.Query,
		session:     session,
		customAgent: customAgent,
		documents:   documents,
		assistantMessage: &types.Message{
			SessionID:        sessionID,
			Role:             "assistant",
			RequestID:        c.GetString(types.RequestIDContextKey.String()),
			IsCompleted:      false,
			Channel:          request.Channel,
			AgentID:          agentID,
			AgentTenantID:    agentTenantID,
			ModelID:          modelID,
			ExecutionContext: executionContext,
		},
		knowledgeBaseIDs:       secutils.SanitizeForLogArray(kbIDs),
		knowledgeIDs:           secutils.SanitizeForLogArray(knowledgeIDs),
		tagScopes:              tagScopes,
		tagIDs:                 secutils.SanitizeForLogArray(tagIDs),
		mcpServiceIDs:          secutils.SanitizeForLogArray(mcpServiceIDs),
		skillNames:             secutils.SanitizeForLogArray(skillNames),
		summaryModelID:         secutils.SanitizeForLog(request.SummaryModelID),
		webSearchEnabled:       request.WebSearchEnabled,
		localBrowserEnabled:    request.LocalBrowserEnabled,
		mentionedItems:         convertMentionedItems(request.MentionedItems),
		effectiveTenantID:      effectiveTenantID,
		images:                 request.Images,
		channel:                request.Channel,
		attachments:            processedAttachments,
		attachmentIDs:          attachmentIDs,
		attachmentMetas:        attachmentMetas,
		suggestionAttribution:  request.SuggestionAttribution,
		questionOrigin:         request.QuestionOrigin,
		reqAgentEnabled:        request.AgentEnabled,
		reqAgentID:             request.AgentID,
		resourceRewriter:       resourceRewriter,
		clarificationRequestID: secutils.SanitizeForLog(request.ClarificationRequestID),
		clarificationVersion:   request.ClarificationVersion,
		abbreviationAskWords:   limitAskWords(request.RecheckWords),
	}

	reqCtx.mentionedDocumentIDs, reqCtx.documentSelection = h.resolveDocumentReferences(
		ctx, session, request.MentionedItems, request.DocumentSelection.Normalized())
	reqCtx.documentTemplate = request.DocumentTemplateRequest.Normalized()

	return reqCtx, &request, nil
}

// resolveDocumentReferences checks the turn's references to the session's
// editable documents: the @-mentioned documents (type "document", ID = the
// workspace ID) and the document the selection was made in. References to a
// document the session does not hold are dropped; the selection gets the
// document's name for the prompt.
func (h *Handler) resolveDocumentReferences(
	ctx context.Context, session *types.Session, items []MentionedItemRequest, sel *types.DocumentSelection,
) ([]string, *types.DocumentSelection) {
	if sel != nil {
		sel.Document = ""
	}
	if session == nil || h.documentWorkspaces == nil || !h.documentWorkspaces.DocumentsEnabled() {
		if sel != nil {
			sel.DocumentID = ""
		}
		return nil, sel
	}
	wanted := mentionedIDsByType(items, types.MentionTypeDocument)
	if len(wanted) == 0 && (sel == nil || sel.DocumentID == "") {
		return nil, sel
	}
	docs, err := h.documentWorkspaces.List(ctx, session.TenantID, session.ID)
	if err != nil {
		logger.Warnf(ctx, "List documents of session %s for @mentions failed: %v", session.ID, err)
		docs = nil
	}
	byID := make(map[string]*types.DocumentWorkspace, len(docs))
	for _, d := range docs {
		byID[d.ID] = d
	}
	var ids []string
	seen := map[string]bool{}
	for _, id := range wanted {
		if byID[id] != nil && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if sel != nil && sel.DocumentID != "" {
		if d := byID[sel.DocumentID]; d != nil {
			sel.Document = d.Label()
		} else {
			sel.DocumentID = ""
		}
	}
	return ids, sel
}

func decodeAndValidateAttachmentUploads(
	uploads []AttachmentUpload,
	maxCount int,
	maxFileBytes, maxTotalBytes int64,
) ([][]byte, error) {
	if len(uploads) > maxCount {
		return nil, fmt.Errorf("at most %d attachments are allowed per request", maxCount)
	}
	decoded := make([][]byte, len(uploads))
	var total int64
	for i, upload := range uploads {
		data, err := DecodeBase64Attachment(upload.Data)
		if err != nil {
			return nil, fmt.Errorf("attachment %d decode failed: %w", i+1, err)
		}
		actualSize := int64(len(data))
		if actualSize > maxFileBytes {
			return nil, fmt.Errorf("attachment %d exceeds size limit of %d bytes", i+1, maxFileBytes)
		}
		total += actualSize
		if total > maxTotalBytes {
			return nil, fmt.Errorf("attachments exceed total request limit of %d bytes", maxTotalBytes)
		}
		decoded[i] = data
	}
	return decoded, nil
}

func buildMessageExecutionContext(
	ctx context.Context,
	agent *types.CustomAgent,
	effectiveTenantID uint64,
	modelOverride string,
	knowledgeBaseIDs []string,
	knowledgeIDs []string,
	tagIDs []string,
	tagScopes []types.TagScope,
	mcpServiceIDs []string,
	skillNames []string,
	webSearchEnabled bool,
) (types.MessageExecutionContext, string, uint64, string) {
	locale := types.LanguageFromContextOrDefault(ctx)

	snapshot := types.MessageExecutionContext{
		KnowledgeBaseIDs:    knowledgeBaseIDs,
		KnowledgeIDs:        knowledgeIDs,
		TagIDs:              tagIDs,
		TagScopes:           cloneTagScopes(tagScopes),
		MCPServiceIDs:       mcpServiceIDs,
		SkillNames:          skillNames,
		WebSearchEnabled:    webSearchEnabled,
		Locale:              locale,
		LangfuseTraceparent: langfuse.TraceparentFromContext(ctx),
	}
	if agent == nil {
		return snapshot, "", effectiveTenantID, modelOverride
	}

	modelID := modelOverride
	if modelID == "" {
		modelID = agent.Config.ModelID
	}
	agentTenantID := effectiveTenantID
	if agentTenantID == 0 {
		agentTenantID = agent.TenantID
	}

	// Marshal/unmarshal gives the snapshot independent backing slices, so a
	// later agent edit cannot mutate an in-flight message context.
	if agent.Config.QuestionSuggestions != nil {
		if encoded, err := json.Marshal(agent.Config.QuestionSuggestions); err == nil {
			var suggestions types.QuestionSuggestionConfig
			if json.Unmarshal(encoded, &suggestions) == nil {
				snapshot.QuestionSuggestions = &suggestions
			}
		}
	}
	hashInput := struct {
		QuestionSuggestions *types.QuestionSuggestionConfig `json:"question_suggestions,omitempty"`
		KnowledgeBaseIDs    []string                        `json:"knowledge_base_ids,omitempty"`
		KnowledgeIDs        []string                        `json:"knowledge_ids,omitempty"`
		TagIDs              []string                        `json:"tag_ids,omitempty"`
		TagScopes           []types.TagScope                `json:"tag_scopes,omitempty"`
		ModelID             string                          `json:"model_id,omitempty"`
	}{
		QuestionSuggestions: snapshot.QuestionSuggestions,
		KnowledgeBaseIDs:    knowledgeBaseIDs,
		KnowledgeIDs:        knowledgeIDs,
		TagIDs:              tagIDs,
		TagScopes:           snapshot.TagScopes,
		ModelID:             modelID,
	}
	if encoded, err := json.Marshal(hashInput); err == nil {
		hash := sha256.Sum256(encoded)
		snapshot.AgentConfigHash = fmt.Sprintf("%x", hash[:])
	}

	return snapshot, agent.ID, agentTenantID, modelID
}

func cloneTagScopes(scopes []types.TagScope) []types.TagScope {
	if len(scopes) == 0 {
		return nil
	}
	cloned := make([]types.TagScope, 0, len(scopes))
	for _, scope := range scopes {
		if scope.KnowledgeBaseID == "" || len(scope.TagIDs) == 0 {
			continue
		}
		cloned = append(cloned, types.TagScope{
			KnowledgeBaseID: scope.KnowledgeBaseID,
			TagIDs:          append([]string(nil), scope.TagIDs...),
		})
	}
	return cloned
}

// resolveAgent resolves the custom agent by ID: the caller's own agent only —
// cross-tenant agent sharing no longer exists. Returns (nil, 0) if agentID is
// empty or not found.
func (h *Handler) resolveAgent(
	ctx context.Context,
	c *gin.Context,
	agentID string,
) (*types.CustomAgent, uint64) {
	if agentID == "" {
		return nil, 0
	}

	logger.Infof(ctx, "Resolving agent, agent ID: %s", secutils.SanitizeForLog(agentID))

	agent, err := h.customAgentService.GetAgentByID(ctx, agentID)
	if err == nil && agent != nil {
		logger.Infof(ctx, "Using own agent: ID=%s, Name=%s, AgentMode=%s",
			agent.ID, agent.Name, agent.Config.AgentMode)
		return agent, 0
	}

	logger.Warnf(ctx, "Failed to get agent, agent ID: %s, "+
		"using default config", secutils.SanitizeForLog(agentID))
	return nil, 0
}

// agentUnavailableMessage answers a turn naming a custom agent the caller
// cannot use: deleted, never existed, or outside its "Tổ chức áp dụng" list.
// One message for all three so the answer never tells whether the agent
// exists; it also covers a conversation whose Tổ chức lost the agent after
// it started.
const agentUnavailableMessage = "Trợ lý này không tồn tại hoặc không áp dụng cho Tổ chức của bạn. " +
	"Hãy chọn trợ lý khác để tiếp tục cuộc trò chuyện."

// unavailableAgentError refuses a turn whose named custom agent did not
// resolve. Running it with the default configuration instead (the old
// behaviour) answered with a different assistant than the one the user
// picked. Built-in ids keep that fallback: they are never scoped and a
// switched-off built-in still answers as plain chat.
func unavailableAgentError(agentID string, agent *types.CustomAgent) error {
	if agentID == "" || agent != nil || types.IsReservedBuiltinAgentID(agentID) {
		return nil
	}
	return errors.NewAgentUnavailableError(agentUnavailableMessage)
}

// endedAddonLookup is the part of the usage guard that tells an add-on
// right that ran out from an agent the caller never had (the real guard
// implements it; test fakes need not).
type endedAddonLookup interface {
	EndedAddon(ctx context.Context, tenantID uint64, userID, agentID string) (*types.UsageSubscriptionAddon, error)
}

// agentAddonEndedMessage answers a turn whose specialist assistant was an
// add-on of the caller's package and its right has ended.
const agentAddonEndedMessage = "Quyền dùng trợ lý chuyên ngành %s đã hết hạn vào cuối ngày %s. " +
	"Quản trị Tổ chức (hoặc bạn, với gói cá nhân) có thể mua lại ở trang Mua gói; " +
	"trong lúc đó hãy chọn trợ lý khác để tiếp tục."

// explainEndedAddon turns the generic 2104 refusal into "the add-on right
// ended" (details.reason addon_expired, with agent_name and ends_at) when
// the caller's governing package held that agent and its right has run
// out. Anything else, or a lookup failure, keeps the generic refusal: it
// only names an agent the caller's own package once held.
func (h *Handler) explainEndedAddon(ctx context.Context, agentID string, generic error) error {
	lookup, ok := h.usageGuard.(endedAddonLookup)
	if !ok || h.usageGuard == nil {
		return generic
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	userID, _ := types.UserIDFromContext(ctx)
	ended, err := lookup.EndedAddon(ctx, tenantID, userID, agentID)
	if err != nil || ended == nil || ended.EndsAt == nil {
		return generic
	}
	name := ended.AgentName
	if name == "" {
		name = agentID
	}
	lastDay := ended.EndsAt.Add(-time.Nanosecond).In(types.UsageLocation()).Format("02/01/2006")
	return errors.NewAgentUnavailableError(fmt.Sprintf(agentAddonEndedMessage, name, lastDay)).
		WithDetails(map[string]any{
			"reason": "addon_expired", "agent_id": agentID, "agent_name": name, "ends_at": ended.EndsAt,
		})
}

// pinDocumentAssistant returns the document assistant's ID when the session
// holds a document workspace of either role (open or closed: a closed one
// reopens on the next editor load and its text is still injected), else
// agentID unchanged.
func (h *Handler) pinDocumentAssistant(ctx context.Context, session *types.Session, agentID string) string {
	pinned, _ := h.pinDocumentAssistantForTurn(ctx, session, agentID)
	return pinned
}

// sessionDocuments is what the QA entry learns about the session's documents
// with its one listing: whether one was opened from the Word add-in (the
// per-session cap only warns there, see sessionCapMode). known is false when
// the listing did not happen or failed.
type sessionDocuments struct {
	known bool
	word  bool
}

// pinDocumentAssistantForTurn is pinDocumentAssistant that also reports the
// session's documents, so the turn lists them once.
func (h *Handler) pinDocumentAssistantForTurn(
	ctx context.Context, session *types.Session, agentID string,
) (string, sessionDocuments) {
	if session == nil || h.documentWorkspaces == nil || !h.documentWorkspaces.DocumentsEnabled() {
		return agentID, sessionDocuments{known: true}
	}
	docs, err := h.documentWorkspaces.List(ctx, session.TenantID, session.ID)
	if err != nil {
		return agentID, sessionDocuments{}
	}
	info := sessionDocuments{known: true}
	for _, d := range docs {
		info.word = info.word || d.IsWordAddin()
	}
	if agentID == types.BuiltinDocumentAssistantID || len(docs) == 0 {
		return agentID, info
	}
	ws := docs[0]
	// the Word add-in also offers quick answer and reasoning: they run as
	// themselves (no tools / reading only), see tools.WordAgentCapabilities
	if types.IsWordGeneralAgent(agentID) && ws.IsWordAddin() {
		return agentID, info
	}
	logger.Infof(ctx, "Session %s holds document %q; agent %q replaced by the document assistant",
		session.ID, ws.FileName, secutils.SanitizeForLog(agentID))
	return types.BuiltinDocumentAssistantID, info
}

// mergeKnowledgeTargets merges request KB/knowledge IDs with @mentioned items into deduplicated slices.
func mergeKnowledgeTargets(requestKBIDs []string, requestKnowledgeIDs []string, mentionedItems []MentionedItemRequest) (kbIDs []string, knowledgeIDs []string) {
	kbIDSet := make(map[string]bool)
	kbIDs = make([]string, 0, len(requestKBIDs)+len(mentionedItems))
	for _, id := range requestKBIDs {
		if id != "" && !kbIDSet[id] {
			kbIDs = append(kbIDs, id)
			kbIDSet[id] = true
		}
	}

	knowledgeIDSet := make(map[string]bool)
	knowledgeIDs = make([]string, 0, len(requestKnowledgeIDs)+len(mentionedItems))
	for _, id := range requestKnowledgeIDs {
		if id != "" && !knowledgeIDSet[id] {
			knowledgeIDs = append(knowledgeIDs, id)
			knowledgeIDSet[id] = true
		}
	}

	for _, item := range mentionedItems {
		if item.ID == "" {
			continue
		}
		switch item.Type {
		case "kb":
			if !kbIDSet[item.ID] {
				kbIDs = append(kbIDs, item.ID)
				kbIDSet[item.ID] = true
			}
		case "file":
			if !knowledgeIDSet[item.ID] {
				knowledgeIDs = append(knowledgeIDs, item.ID)
				knowledgeIDSet[item.ID] = true
			}
		}
	}
	return kbIDs, knowledgeIDs
}

// sseStreamContext holds the context for SSE streaming
type sseStreamContext struct {
	eventBus         *event.EventBus
	asyncCtx         context.Context
	cancel           context.CancelFunc
	assistantMessage *types.Message
	// steerSink bridges the engine's round-boundary drain to the steer
	// sub-list and user-row persistence. Nil for non-agent modes.
	steerSink *steerSink
	// liveRunFailed is set when SetLiveRun failed. executeQA must not start
	// the engine: /steer would see no marker and the client would start a
	// second turn.
	liveRunFailed bool
	liveRunErr    error
}

// setupSSEStream sets up the SSE streaming context
func (h *Handler) setupSSEStream(reqCtx *qaRequestContext, generateTitle bool, mode qaMode) *sseStreamContext {
	// Base context for async work: when the run executes in another workspace
	// (e.g. wiki fixer on a granted KB), use that tenant for model/KB/MCP resolution
	baseCtx := reqCtx.ctx
	if reqCtx.effectiveTenantID != 0 && h.tenantService != nil {
		if tenant, err := h.tenantService.GetTenantByID(reqCtx.ctx, reqCtx.effectiveTenantID); err == nil && tenant != nil {
			baseCtx = types.WithExecutionTenant(reqCtx.ctx, reqCtx.effectiveTenantID)
			baseCtx = context.WithValue(baseCtx, types.TenantInfoContextKey, tenant)
			logger.Infof(
				reqCtx.ctx,
				"Using effective tenant %d for cross-organization run (model/KB/MCP)",
				reqCtx.effectiveTenantID,
			)
		}
	}
	// The session's sandbox stays bound to the session owner even when the
	// borrowed tenant above drives everything else, because DeleteSession tears
	// that sandbox down from a request that only knows the session's tenant.
	baseCtx = types.WithSandboxTenantID(baseCtx, reqCtx.session.TenantID)

	// An agent that opted out of long-term memory has to be opted out of the
	// write path too, not just recall. The two run from different contexts:
	// recall is marked inside the QA services, while extraction, the explicit
	// "remember this" route and document affinity are all kicked off from
	// completeAssistantMessage on a context descended from this one. Marking
	// the root of the async work is what keeps them from disagreeing — an
	// agent that cannot read the memory must not keep writing to it.
	if reqCtx.customAgent != nil {
		baseCtx = types.ApplyAgentMemoryPreference(baseCtx, reqCtx.customAgent.Config.MemoryEnabled)
	}

	eventBus := event.NewEventBus()
	asyncCtx, cancel := context.WithCancel(logger.CloneContext(baseCtx))

	streamCtx := &sseStreamContext{
		eventBus:         eventBus,
		asyncCtx:         asyncCtx,
		cancel:           cancel,
		assistantMessage: reqCtx.assistantMessage,
	}

	// Mid-run steering: only ReAct agent turns (qaModeAgent) have an engine
	// loop to drain at and a teardown that ClearLiveRun / kick / discard.
	// A custom agent configured as quick-answer still has customAgent != nil
	// but executeQA runs KnowledgeQA — publishing a sink there parks /steer
	// messages until the Redis TTL expires. The sink is also mirrored onto
	// reqCtx so the async goroutine's buildQARequest() picks it up — the
	// streamCtx copy alone is never read by the QA call path.
	//
	// SetLiveRun happens before SSE headers: a 409/503 after text/event-stream
	// has started cannot change the status, and the client would sit on a
	// stream nobody will write to.
	if mode == qaModeAgent && reqCtx.customAgent != nil {
		streamCtx.steerSink = newSteerSink(
			asyncCtx, reqCtx.sessionID, reqCtx.requestID, reqCtx.assistantMessage,
			h.messageService, h.streamManager,
		)
		reqCtx.steerSink = streamCtx.steerSink

		err := h.streamManager.SetLiveRun(
			logger.CloneContext(baseCtx), reqCtx.sessionID,
			reqCtx.assistantMessage.ID, reqCtx.requestID,
		)
		if stderrors.Is(err, stream.ErrLiveRunExists) && h.clearDeadLiveRun(baseCtx, reqCtx.sessionID) {
			err = h.streamManager.SetLiveRun(
				logger.CloneContext(baseCtx), reqCtx.sessionID,
				reqCtx.assistantMessage.ID, reqCtx.requestID,
			)
		}
		if err == nil {
			h.startLiveRunHeartbeat(baseCtx, reqCtx.sessionID, reqCtx.assistantMessage.ID)
		}
		if err != nil {
			logger.ErrorWithFields(reqCtx.ctx, err, map[string]interface{}{
				"session_id": reqCtx.sessionID,
			})
			streamCtx.liveRunFailed = true
			streamCtx.liveRunErr = err
			return streamCtx
		}
	}

	if !reqCtx.skipSSE {
		setSSEHeaders(reqCtx.c)
	}

	h.writeAgentQueryEvent(
		reqCtx.ctx,
		reqCtx.sessionID,
		reqCtx.userMessageID,
		reqCtx.userCreatedAt,
		reqCtx.assistantMessage,
	)

	// Setup stop event handler
	h.setupStopEventHandler(eventBus, reqCtx.sessionID, reqCtx.session.TenantID, reqCtx.assistantMessage, cancel)

	// Watch for stop events independently of the client SSE connection so a
	// user-requested stop reliably cancels generation even when the client
	// has already disconnected (e.g. API-Key callers that close the stream
	// before POSTing /stop). The watcher self-terminates on a terminal stream
	// event, so its lifetime is decoupled from when the QA service call
	// returns (KnowledgeQA returns immediately while streaming continues in a
	// background goroutine, whereas AgentQA blocks until done). Use a
	// connection-independent context derived from baseCtx so it survives the
	// client disconnect.
	h.startStopWatcher(logger.CloneContext(baseCtx), reqCtx.sessionID, reqCtx.assistantMessage.ID, eventBus)

	// Setup stream handler
	h.setupStreamHandler(asyncCtx, reqCtx.sessionID, reqCtx.assistantMessage.ID,
		reqCtx.requestID, reqCtx.session.TenantID, reqCtx.receivedAt, reqCtx.assistantMessage, eventBus)

	return streamCtx
}

// SearchKnowledge godoc
// @Summary      Tìm kiếm tài liệu
// @Description  Tìm kiếm trong kho tri thức (không dùng LLM tóm tắt)
// @Tags         Hỏi đáp
// @Accept       json
// @Produce      json
// @Param        request  body      SearchKnowledgeRequest  true  "Yêu cầu tìm kiếm"
// @Param        resource_urls  query     string  false  "Dạng tham chiếu tệp; public trả về liên kết tải trực tiếp"  Enums(handle, public)  default(handle)
// @Success      200      {object}  map[string]interface{}  "Kết quả tìm kiếm"
// @Failure      400      {object}  errors.AppError         "Tham số không hợp lệ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /knowledge-search [post]
func (h *Handler) SearchKnowledge(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	logger.Info(ctx, "Start processing knowledge search request")

	// Parse request body
	var request SearchKnowledgeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		logger.Error(ctx, "Failed to parse request data", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	// Validate request parameters
	if request.Query == "" {
		logger.Error(ctx, "Query content is empty")
		c.Error(errors.NewBadRequestError("Query content cannot be empty"))
		return
	}
	if h.inputGate != nil {
		if err := h.inputGate.QuestionTooLong(ctx, request.Query); err != nil {
			c.Error(err)
			return
		}
	}

	// Resolve the storage-reference representation before retrieving, so a typo
	// or a rejected scope costs nothing.
	rewriter, err := h.resolveResourceRewriter(c)
	if err != nil {
		logger.Warnf(ctx, "Rejected resource URL mode: %v", err)
		_ = c.Error(err)
		return
	}

	// Merge single knowledge_base_id into knowledge_base_ids for backward compatibility
	knowledgeBaseIDs := request.KnowledgeBaseIDs
	if request.KnowledgeBaseID != "" {
		// Check if it's already in the list to avoid duplicates
		found := false
		for _, id := range knowledgeBaseIDs {
			if id == request.KnowledgeBaseID {
				found = true
				break
			}
		}
		if !found {
			knowledgeBaseIDs = append(knowledgeBaseIDs, request.KnowledgeBaseID)
		}
	}

	mentionScopes := tagScopesFromMentionedItems(request.MentionedItems)
	requestTagIDs := dedupRequestStrings(request.TagIDs)
	if err := validateUnscopedTagIDs(orphanTagIDsForScope(requestTagIDs, mentionScopes), secutils.SanitizeForLogArray(knowledgeBaseIDs)); err != nil {
		logger.Error(ctx, err.Error())
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	tagScopes := mergeTagScopesFromRequestIDs(mentionScopes, requestTagIDs, secutils.SanitizeForLogArray(knowledgeBaseIDs))

	if len(knowledgeBaseIDs) == 0 && len(request.KnowledgeIDs) == 0 && len(tagScopes) == 0 {
		logger.Error(ctx, "No knowledge base IDs, knowledge IDs, or tag scopes provided")
		c.Error(errors.NewBadRequestError("At least one knowledge_base_id, knowledge_base_ids, knowledge_ids, or scoped tag must be provided"))
		return
	}
	if err := types.AuthorizeTenantAPIKeyKnowledgeTargets(ctx, knowledgeBaseIDs, request.KnowledgeIDs); err != nil {
		c.Error(err)
		return
	}

	logger.Infof(
		ctx,
		"Knowledge search request, knowledge base IDs: %v, knowledge IDs: %v, tag scopes: %d, query: %s",
		secutils.SanitizeForLogArray(knowledgeBaseIDs),
		secutils.SanitizeForLogArray(request.KnowledgeIDs),
		len(tagScopes),
		secutils.SanitizeForLog(request.Query),
	)

	// Directly call knowledge retrieval service without LLM summarization
	searchResults, err := h.sessionService.SearchKnowledge(ctx, knowledgeBaseIDs, request.KnowledgeIDs, tagScopes, request.Query)
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Knowledge search completed, found %d results", len(searchResults))
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    rewriter.CopyReferences(ctx, searchResults),
	})
}

// KnowledgeQA godoc
// @Summary      Hỏi đáp tài liệu
// @Description  Hỏi đáp dựa trên kho tri thức (dùng LLM tóm tắt), hỗ trợ phản hồi streaming SSE
// @Tags         Hỏi đáp
// @Accept       json
// @Produce      text/event-stream
// @Param        session_id  path      string                   true  "ID cuộc trò chuyện"
// @Param        request     body      CreateKnowledgeQARequest true  "Yêu cầu hỏi đáp"
// @Param        resource_urls  query     string  false  "Dạng tham chiếu tệp; public trả về liên kết tải trực tiếp"  Enums(handle, public)  default(handle)
// @Success      200         {object}  map[string]interface{}   "Kết quả hỏi đáp (luồng SSE)"
// @Failure      400         {object}  errors.AppError          "Tham số không hợp lệ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /knowledge-chat/{session_id} [post]
func (h *Handler) KnowledgeQA(c *gin.Context) {
	// The quick-answer pipeline does not run the public-lookup agent a
	// Guest is held to; auth never serves this route in the portal, and
	// this keeps it so should the allow-list ever drift.
	if types.InPublicPortal(c.Request.Context()) {
		_ = c.Error(errors.NewBadRequestError("guest chat runs on /agent-chat"))
		return
	}
	// Parse and validate request
	reqCtx, request, err := h.parseQARequest(c, "KnowledgeQA")
	if err != nil {
		c.Error(err)
		return
	}

	// Execute normal mode QA, generate title unless disabled
	if request.LocalBrowserEnabled {
		_ = c.Error(errors.NewBadRequestError("Local browser requests must use the agent endpoint"))
		return
	}
	h.executeQA(reqCtx, qaModeNormal, !request.DisableTitle)
}

// AgentQA godoc
// @Summary      Hỏi đáp với trợ lý
// @Description  Hỏi đáp thông minh dựa trên trợ lý, hỗ trợ hội thoại nhiều lượt và phản hồi streaming SSE
// @Tags         Hỏi đáp
// @Accept       json
// @Produce      text/event-stream
// @Param        session_id  path      string                   true  "ID cuộc trò chuyện"
// @Param        request     body      CreateKnowledgeQARequest true  "Yêu cầu hỏi đáp"
// @Param        resource_urls  query     string  false  "Dạng tham chiếu tệp; public trả về liên kết tải trực tiếp"  Enums(handle, public)  default(handle)
// @Success      200         {object}  map[string]interface{}   "Kết quả hỏi đáp (luồng SSE)"
// @Failure      400         {object}  errors.AppError          "Tham số không hợp lệ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /agent-chat/{session_id} [post]
func (h *Handler) AgentQA(c *gin.Context) {
	// Parse and validate request
	reqCtx, request, err := h.parseQARequest(c, "AgentQA")
	if err != nil {
		c.Error(err)
		return
	}

	// Determine if agent mode should be enabled
	// Priority: customAgent.IsAgentMode() > request.AgentEnabled
	agentModeEnabled := request.AgentEnabled
	if reqCtx.customAgent != nil {
		agentModeEnabled = reqCtx.customAgent.IsAgentMode()
		logger.Infof(reqCtx.ctx, "Agent mode determined by custom agent: %v (config.agent_mode=%s)",
			agentModeEnabled, reqCtx.customAgent.Config.AgentMode)
	}

	// Sanity gate: agent mode requires a resolved CustomAgent. If we got
	// here with agent_enabled=true but agent_id missing/unresolvable, the
	// AgentQA service will fail deep inside the async goroutine with a
	// generic "custom agent configuration is required" error and the user
	// just sees a broken stream. Reject early with a clear 400 so the
	// frontend can recover (e.g. fall back to quick-answer). Most likely
	// cause is a stale localStorage settings blob where selectedAgentId
	// got blanked but isAgentEnabled stayed true — usually after a
	// cross-tenant switch where the previously selected agent is no
	// longer visible.
	if agentModeEnabled && reqCtx.customAgent == nil {
		logger.Warnf(reqCtx.ctx,
			"Agent mode requested without a resolvable agent_id, rejecting; session=%s, request.AgentID=%q",
			reqCtx.sessionID, secutils.SanitizeForLog(request.AgentID))
		c.Error(errors.NewBadRequestError(
			"agent_id is required when agent mode is enabled"))
		return
	}

	// Route to appropriate handler based on agent mode
	if agentModeEnabled {
		h.executeQA(reqCtx, qaModeAgent, true)
	} else {
		logger.Infof(reqCtx.ctx, "Agent mode disabled, delegating to normal mode for session: %s", reqCtx.sessionID)
		h.executeQA(reqCtx, qaModeNormal, !request.DisableTitle)
	}
}

// qaMode determines which QA execution path to use.
type qaMode int

const (
	qaModeNormal qaMode = iota // KnowledgeQA pipeline (RAG / pure chat)
	qaModeAgent                // Agent engine with tool calling
)

// persistTurnMessages writes the user and assistant rows for this turn.
// Follow-up handoff calls it before SetLiveRun so POST /steer can verify the
// new assistant instead of seeing an empty session. executeQA skips work that
// is already done when those IDs are populated.
func (h *Handler) persistTurnMessages(ctx context.Context, reqCtx *qaRequestContext) error {
	createdUser := false
	if reqCtx.userMessageID == "" {
		userMessageAttachments := reqCtx.attachments
		if len(reqCtx.attachmentMetas) > 0 {
			userMessageAttachments = append(
				append(types.MessageAttachments{}, reqCtx.attachments...),
				reqCtx.attachmentMetas...,
			)
		}
		userMsg, err := h.createUserMessage(
			ctx,
			reqCtx.sessionID,
			reqCtx.query,
			reqCtx.requestID,
			reqCtx.mentionedItems,
			convertImageAttachments(reqCtx.images),
			userMessageAttachments,
			reqCtx.documentSelection,
			reqCtx.channel,
			reqCtx.suggestionAttribution,
		)
		if err != nil {
			return err
		}
		reqCtx.userMessageID = userMsg.ID
		reqCtx.userCreatedAt = userMsg.CreatedAt
		createdUser = true
	}
	if reqCtx.assistantMessage == nil {
		reqCtx.assistantMessage = &types.Message{
			SessionID:   reqCtx.sessionID,
			Role:        "assistant",
			IsCompleted: false,
			RequestID:   reqCtx.requestID,
			CreatedAt:   time.Now(),
		}
	}
	if reqCtx.assistantMessage.ID == "" {
		assistantMessagePtr, err := h.createAssistantMessage(ctx, reqCtx.assistantMessage)
		if err != nil {
			h.rollbackTurnMessages(ctx, reqCtx, createdUser, false)
			return err
		}
		reqCtx.assistantMessage = assistantMessagePtr
	}
	return nil
}

// rollbackTurnMessages deletes user/assistant rows this request just created
// so a failed SetLiveRun / ClaimLiveRun cannot leave an orphan turn in history.
func (h *Handler) rollbackTurnMessages(ctx context.Context, reqCtx *qaRequestContext, user, assistant bool) {
	if h.messageService == nil || reqCtx == nil {
		return
	}
	sessionID := reqCtx.sessionID
	if user && reqCtx.userMessageID != "" {
		if err := h.messageService.DeleteMessage(ctx, sessionID, reqCtx.userMessageID); err != nil {
			logger.Warnf(ctx, "turn rollback failed for user message %s: %v", reqCtx.userMessageID, err)
		} else {
			reqCtx.userMessageID = ""
		}
	}
	if assistant && reqCtx.assistantMessage != nil && reqCtx.assistantMessage.ID != "" {
		if err := h.messageService.DeleteMessage(ctx, sessionID, reqCtx.assistantMessage.ID); err != nil {
			logger.Warnf(ctx, "turn rollback failed for assistant message %s: %v", reqCtx.assistantMessage.ID, err)
		} else {
			reqCtx.assistantMessage.ID = ""
		}
	}
}

func (h *Handler) rejectIfOtherAgentRunLive(ctx context.Context, reqCtx *qaRequestContext) error {
	liveID, _, err := h.streamManager.GetLiveRun(ctx, reqCtx.sessionID)
	if err != nil {
		return errors.NewServiceUnavailableError("Failed to look up running turn")
	}
	if liveID == "" {
		return nil
	}
	self := ""
	if reqCtx.assistantMessage != nil {
		self = reqCtx.assistantMessage.ID
	}
	if liveID == self {
		return nil
	}
	// a turn whose process died leaves its marker behind
	if h.clearDeadLiveRun(ctx, reqCtx.sessionID) {
		return nil
	}
	return errors.NewConflictError("another turn is already running in this session")
}

// sessionCapMode is how the plan's per-session caps treat this turn. A
// session bound to a document — the document assistant's, or one opened from
// the Word add-in — cannot be swapped for a fresh one without losing its
// document, so a used-up cap only warns there; everywhere else the turn is
// refused and the user opens a new session that carries the summary.
func (h *Handler) sessionCapMode(ctx context.Context, reqCtx *qaRequestContext) types.SessionCapMode {
	if reqCtx.customAgent != nil && reqCtx.customAgent.ID == types.BuiltinDocumentAssistantID {
		return types.SessionCapSoft
	}
	// the entry already listed the session's documents (pinDocumentAssistant)
	if reqCtx.documents.known {
		if reqCtx.documents.word {
			return types.SessionCapSoft
		}
		return types.SessionCapHard
	}
	if reqCtx.session == nil || h.documentWorkspaces == nil || !h.documentWorkspaces.DocumentsEnabled() {
		return types.SessionCapHard
	}
	docs, err := h.documentWorkspaces.List(ctx, reqCtx.session.TenantID, reqCtx.session.ID)
	if err != nil {
		return types.SessionCapHard
	}
	for _, d := range docs {
		if d.IsWordAddin() {
			return types.SessionCapSoft
		}
	}
	return types.SessionCapHard
}

// executeQA is the unified execution flow for both KnowledgeQA and AgentQA modes.
// It handles message creation, SSE setup, VLM analysis, service invocation, and error handling.
func (h *Handler) executeQA(reqCtx *qaRequestContext, mode qaMode, generateTitle bool) {
	ctx := reqCtx.ctx
	sessionID := reqCtx.sessionID

	// Usage package pre-flight: refused turns create no messages.
	if h.usageGuard != nil {
		tenantID, _ := types.TenantIDFromContext(ctx)
		userID, _ := types.UserIDFromContext(ctx)
		grant, err := h.usageGuard.CheckTurn(ctx, tenantID, userID, sessionID, h.sessionCapMode(ctx, reqCtx))
		if err != nil {
			if reqCtx.c != nil && !reqCtx.skipSSE {
				_ = reqCtx.c.Error(err)
			} else {
				logger.ErrorWithFields(ctx, err, map[string]interface{}{"session_id": sessionID})
			}
			return
		}
		// the plan's per-turn caps travel with the turn to the chat service
		ctx = types.WithUsageTurnGrant(ctx, grant)
		reqCtx.ctx = ctx
	}

	// Persist the input-bar state used for this request so reopening the
	// session can rehydrate agent / model / KB / web-search / MCP selections.
	// This is a pure UI memo (no behavioural effect) and runs in a goroutine
	// to avoid adding a DB round-trip to TTFB. Use WithoutCancel so a fast
	// client disconnect doesn't drop the write.
	go h.persistLastRequestState(ctx, reqCtx, mode)

	if mode == qaModeAgent {
		if err := h.rejectIfOtherAgentRunLive(ctx, reqCtx); err != nil {
			// refused before its question was saved: free the reserved places
			types.UsageTurnGrantFromContext(ctx).ReleaseAll()
			if reqCtx.c != nil && !reqCtx.skipSSE {
				_ = reqCtx.c.Error(err)
			} else {
				logger.ErrorWithFields(ctx, err, map[string]interface{}{"session_id": sessionID})
			}
			return
		}
	}

	// Agent mode: emit agent query event before message creation
	if mode == qaModeAgent {
		if err := event.Emit(ctx, event.Event{
			Type:      event.EventAgentQuery,
			SessionID: sessionID,
			RequestID: reqCtx.requestID,
			Data: event.AgentQueryData{
				SessionID: sessionID,
				Query:     reqCtx.query,
				RequestID: reqCtx.requestID,
			},
		}); err != nil {
			logger.Errorf(ctx, "Failed to emit agent query event: %v", err)
			types.UsageTurnGrantFromContext(ctx).ReleaseAll()
			return
		}
	}

	createdUser := reqCtx.userMessageID == ""
	createdAssistant := reqCtx.assistantMessage == nil || reqCtx.assistantMessage.ID == ""

	// Create user message. Include pre-uploaded document metadata so history
	// reload shows the attachments even though their content is selected later.
	persistErr := h.persistTurnMessages(ctx, reqCtx)
	// A question saved above is in the counters (the meter released its
	// reservation); a turn that reused its user message or failed to save
	// it frees the place now rather than at the reservation's expiry.
	types.UsageTurnGrantFromContext(ctx).ReleaseReservation()
	if err := persistErr; err != nil {
		types.UsageTurnGrantFromContext(ctx).ReleaseTokenReservation()
		if reqCtx.c != nil && !reqCtx.skipSSE {
			_ = reqCtx.c.Error(errors.NewInternalServerError(err.Error()))
		} else {
			logger.ErrorWithFields(ctx, err, map[string]interface{}{"session_id": sessionID})
		}
		return
	}

	if mode == qaModeNormal {
		logger.Infof(ctx, "Using knowledge bases: %v", reqCtx.knowledgeBaseIDs)
	} else {
		logger.Infof(ctx, "Calling agent QA service, session ID: %s", sessionID)
	}

	// Move the previous run's leftovers onto this run's queue before the run
	// announces itself as live. The other order leaves a window where a
	// client that reloads the queue sees an empty one and drops messages the
	// user can still see in the composer.
	if len(reqCtx.steerCarryOver) > 0 && reqCtx.assistantMessage != nil {
		if err := h.streamManager.AppendSteerEvents(
			ctx, sessionID, reqCtx.assistantMessage.ID, reqCtx.steerCarryOver,
		); err != nil {
			logger.Warnf(ctx, "steer carry-over append failed for session %s: %v", sessionID, err)
		}
	}

	// Setup SSE stream
	streamCtx := h.setupSSEStream(reqCtx, generateTitle, mode)
	if streamCtx.liveRunFailed {
		types.UsageTurnGrantFromContext(ctx).ReleaseTokenReservation()
		if streamCtx.cancel != nil {
			streamCtx.cancel()
		}
		h.rollbackTurnMessages(ctx, reqCtx, createdUser, createdAssistant)
		if reqCtx.c != nil && !reqCtx.skipSSE {
			if stderrors.Is(streamCtx.liveRunErr, stream.ErrLiveRunExists) {
				_ = reqCtx.c.Error(errors.NewConflictError("another turn is already running in this session"))
			} else {
				_ = reqCtx.c.Error(errors.NewServiceUnavailableError("Failed to publish running turn"))
			}
		}
		return
	}

	// Normal mode: register completion handler on EventAgentFinalAnswer
	// (Agent mode handles completion in the defer block instead)
	if mode == qaModeNormal {
		var completionHandled bool

		// Persist the pipeline's retrieval/attachment stages so a reloaded
		// conversation redraws the timeline it showed while streaming, including
		// turns that searched and cited nothing.
		registerQuickAnswerTimelineRecorder(streamCtx.eventBus, streamCtx.assistantMessage)

		// Persist reasoning_content into agent_steps so historical reload can
		// reconstruct the thinking card (same shape as Agent-mode steps).
		// Accumulate on assistantMessage directly so user-initiated stop also
		// keeps whatever reasoning had streamed before the cancel.
		streamCtx.eventBus.On(event.EventAgentThought, func(ctx context.Context, evt event.Event) error {
			data, ok := evt.Data.(event.AgentThoughtData)
			if !ok || data.Content == "" {
				return nil
			}
			appendQuickAnswerReasoning(streamCtx.assistantMessage, data.Content)
			return nil
		})

		streamCtx.eventBus.On(event.EventAgentFinalAnswer, func(ctx context.Context, evt event.Event) error {
			data, ok := evt.Data.(event.AgentFinalAnswerData)
			if !ok {
				return nil
			}
			streamCtx.assistantMessage.Content += data.Content
			if data.IsFallback {
				streamCtx.assistantMessage.IsFallback = true
			}
			if data.Usage != nil {
				streamCtx.assistantMessage.Usage = data.Usage
			}
			if data.Done {
				if completionHandled {
					return nil
				}
				completionHandled = true

				logger.Infof(streamCtx.asyncCtx, "Knowledge QA service completed for session: %s", sessionID)
				updateCtx := context.WithValue(streamCtx.asyncCtx, types.TenantIDContextKey, reqCtx.session.TenantID)
				h.completeQuickAnswerTurn(updateCtx, streamCtx, reqCtx.query, reqCtx.userMessageID)
			}
			return nil
		})
	}

	// Execute QA asynchronously
	asyncDone := make(chan struct{})
	go func() {
		defer close(asyncDone)
		// the turn is over and its usage saved (the completion below, or
		// KnowledgeQA's final answer): free the place held for its tokens
		defer types.UsageTurnGrantFromContext(ctx).ReleaseTokenReservation()
		defer func() {
			if r := recover(); r != nil {
				buf := make([]byte, 10240)
				runtime.Stack(buf, true)
				stageName := "Knowledge QA"
				if mode == qaModeAgent {
					stageName = "Agent QA"
				}
				logger.ErrorWithFields(streamCtx.asyncCtx,
					errors.NewInternalServerError(fmt.Sprintf("%s service panicked: %v\n%s", stageName, r, string(buf))),
					map[string]interface{}{"session_id": sessionID})
			}
			// Agent mode: complete the assistant message in defer (normal mode does it via event handler)
			if mode == qaModeAgent {
				// Use WithoutCancel so a user-triggered stop (which cancels
				// asyncCtx) doesn't also cancel the GORM UPDATE that persists
				// AgentSteps/Content. Without this, cancelled-ctx makes
				// GORM skip the write and the agent's intermediate steps
				// (thinking / tool_call history) are lost on page refresh.
				updateCtx := context.WithValue(
					context.WithoutCancel(streamCtx.asyncCtx),
					types.TenantIDContextKey, reqCtx.session.TenantID,
				)

				// Claim any follow-up before completing this row. liveAgentRun
				// treats a completed assistant as idle and would ClearLiveRun
				// the old marker — exactly the new_run window. The follow-up
				// SetLiveRun's first; this run's CAS ClearLiveRun then no-ops.
				if streamCtx.asyncCtx.Err() != nil {
					// The turn was cancelled — a user stop. Stopping means
					// stopping: queued follow-ups are dropped rather than
					// fired off as a brand-new run the user did not ask for.
					injected := map[string]struct{}{}
					if streamCtx.steerSink != nil {
						injected = streamCtx.steerSink.InjectedIDs()
					}
					h.discardSteerBacklog(updateCtx, sessionID, streamCtx.assistantMessage.ID, injected)
					h.completeAssistantMessage(
						updateCtx, streamCtx.assistantMessage, reqCtx.query, reqCtx.userMessageID,
					)
				} else {
					// A follow-up kicked below runs its own usage check while
					// this run is still completing: free this run's tokens
					// place first, or near a limit the follow-up is refused
					// (limit_reserved) against the very run it follows and its
					// claimed rows are left without a run.
					types.UsageTurnGrantFromContext(ctx).ReleaseTokenReservation()
					kicked := h.kickNextRunFromSteerBacklog(updateCtx, reqCtx, streamCtx)
					h.completeAssistantMessage(
						updateCtx, streamCtx.assistantMessage, reqCtx.query, reqCtx.userMessageID,
					)
					// A /steer that landed while we were completing still sits
					// on this run. Claim it before ClearLiveRun so it is not
					// stranded on a list nobody will drain.
					if !kicked {
						h.kickNextRunFromSteerBacklog(updateCtx, reqCtx, streamCtx)
					}
				}
				if err := h.streamManager.ClearLiveRun(
					updateCtx, sessionID, streamCtx.assistantMessage.ID,
				); err != nil {
					logger.Warnf(updateCtx, "live run cleanup failed for session %s: %v", sessionID, err)
				}
				logger.Infof(streamCtx.asyncCtx, "Agent QA service completed for session: %s", sessionID)
			}
		}()

		// Build the QA request before any semantic work: the abbreviation gate
		// binds to the persisted user message and must see the same query the
		// service call will use.
		qaReq := reqCtx.buildQARequest()

		// Mandatory abbreviation-resolution gate: it runs after messages and
		// SSE are ready but before attachment hydration, VLM, retrieval and any
		// model call. A handled turn already emitted its terminal events; a
		// preparation error completes the turn with a controlled error. Only a
		// ready, sealed turn reaches downstream, and the service entry reuses
		// the exact binding instead of preparing again.
		preparedCtx, handled, prepErr := h.sessionService.PrepareAbbreviationTurn(
			streamCtx.asyncCtx, qaReq, streamCtx.eventBus)
		if handled {
			if generateTitle {
				h.writeProvisionalSessionTitle(streamCtx.asyncCtx, streamCtx.eventBus, reqCtx)
			}
			return
		}
		if prepErr != nil {
			h.emitAbbreviationPreparationError(streamCtx.asyncCtx, streamCtx.eventBus,
				reqCtx.sessionID, reqCtx.assistantMessage.ID, prepErr)
			return
		}
		streamCtx.asyncCtx = preparedCtx

		// Session title generation is itself a model call on the raw query, so
		// it runs only after the gate sealed a ready turn. A provisional raw
		// title written while the turn waited for clarification is replaced.
		if generateTitle {
			h.generateSessionTitle(streamCtx, reqCtx)
		}

		// Resolve pre-uploaded attachments (may still be parsing): waits with a
		// timeline step so the send is not blocked, then injects content/images.
		h.resolveTemporaryAttachments(streamCtx, reqCtx)

		// Run VLM image analysis if applicable
		h.runVLMAnalysisIfNeeded(streamCtx, reqCtx, mode)

		// qaReq was built before the gate; attachment hydration and VLM
		// analysis filled reqCtx since. Carry their results into the request
		// the service runs, or the model never sees the uploaded files.
		qaReq.Attachments = reqCtx.attachments
		qaReq.ImageURLs, qaReq.ImageDescription = extractImageURLsAndOCRText(reqCtx.images)

		var serviceErr error
		var stageName string
		if mode == qaModeNormal {
			stageName = "knowledge_qa_execution"
			serviceErr = h.sessionService.KnowledgeQA(streamCtx.asyncCtx, qaReq, streamCtx.eventBus)
		} else {
			stageName = "agent_execution"
			serviceErr = h.sessionService.AgentQA(streamCtx.asyncCtx, qaReq, streamCtx.eventBus)
		}

		if serviceErr != nil {
			// A user-requested stop cancels asyncCtx, which surfaces here as a
			// context cancellation. That is an expected outcome, not a failure:
			// the stop event already notifies the client, so don't emit a
			// spurious error event (which would otherwise show an error toast).
			if streamCtx.asyncCtx.Err() != nil {
				logger.Infof(streamCtx.asyncCtx, "QA cancelled by user stop for session: %s", sessionID)
			} else {
				logger.ErrorWithFields(streamCtx.asyncCtx, serviceErr, nil)
				streamCtx.eventBus.Emit(streamCtx.asyncCtx, event.Event{
					Type:      event.EventError,
					SessionID: sessionID,
					Data: event.ErrorData{
						Error:     serviceErr.Error(),
						Stage:     stageName,
						SessionID: sessionID,
					},
				})
				// The SSE loop only exits on a `complete` (or stop) event, so a
				// turn that fails before producing one must emit it explicitly —
				// otherwise the client connection stays open forever.
				if streamCtx.assistantMessage != nil {
					streamCtx.eventBus.Emit(streamCtx.asyncCtx, event.Event{
						Type:      event.EventAgentComplete,
						SessionID: sessionID,
						Data: event.AgentCompleteData{
							MessageID: streamCtx.assistantMessage.ID,
						},
					})
				}
			}
		}
	}()

	if reqCtx.skipSSE {
		<-asyncDone
		return
	}

	// Handle SSE events (blocking)
	shouldWaitForTitle := generateTitle && reqCtx.session.Title == ""
	h.handleAgentEventsForSSE(ctx, reqCtx.c, sessionID, reqCtx.assistantMessage.ID,
		reqCtx.requestID, streamCtx.eventBus, shouldWaitForTitle, reqCtx.resourceRewriter, asyncDone)
}

// runVLMAnalysisIfNeeded runs VLM image analysis within the async goroutine,
// emitting tool_call/tool_result events so the user can see progress.
// For normal mode, VLM only runs on the pure-chat path (no KB, no web search);
// RAG paths defer VLM to the pipeline rewrite step.
// For agent mode, VLM always runs when images and a VLM model are present.
func (h *Handler) runVLMAnalysisIfNeeded(streamCtx *sseStreamContext, reqCtx *qaRequestContext, mode qaMode) {
	if len(reqCtx.images) == 0 || reqCtx.customAgent == nil || reqCtx.customAgent.Config.VLMModelID == "" {
		return
	}

	sessionID := reqCtx.sessionID

	// In normal mode, only run VLM for pure-chat path
	if mode == qaModeNormal {
		hasRequestKBs := len(reqCtx.knowledgeBaseIDs) > 0 || len(reqCtx.knowledgeIDs) > 0
		agentWillResolveKBs := false
		if !hasRequestKBs && reqCtx.customAgent != nil && !reqCtx.customAgent.Config.RetrieveKBOnlyWhenMentioned {
			switch reqCtx.customAgent.Config.KBSelectionMode {
			case "all", types.KBSelectionModePublic:
				agentWillResolveKBs = true
			case "selected", "":
				agentWillResolveKBs = len(reqCtx.customAgent.Config.KnowledgeBases) > 0
			case "none":
				agentWillResolveKBs = false
			default:
				agentWillResolveKBs = len(reqCtx.customAgent.Config.KnowledgeBases) > 0
			}
		}
		if hasRequestKBs || agentWillResolveKBs || reqCtx.webSearchEnabled {
			return // VLM will be handled by the pipeline rewrite step
		}
	}

	// Emit VLM tool call/result events
	toolCallID := uuid.New().String()
	iteration := 0 // agent mode uses iteration field

	streamCtx.eventBus.Emit(streamCtx.asyncCtx, event.Event{
		Type:      event.EventAgentToolCall,
		SessionID: sessionID,
		Data: event.AgentToolCallData{
			ToolCallID: toolCallID,
			ToolName:   "image_analysis",
			Iteration:  iteration,
		},
	})

	vlmStart := time.Now()
	analyzed := h.analyzeImageAttachments(streamCtx.asyncCtx, reqCtx.images,
		reqCtx.customAgent.Config.VLMModelID, reqCtx.query)

	// Report what the VLM actually produced: an image the model cannot see and
	// that never got a caption must not be reported as analyzed.
	var outputMsg string
	success := analyzed > 0
	switch {
	case analyzed == 0:
		outputMsg = "Không phân tích được nội dung hình ảnh"
	case mode == qaModeAgent:
		outputMsg = fmt.Sprintf("Đã xem nội dung %d/%d hình ảnh", analyzed, len(reqCtx.images))
	default:
		outputMsg = fmt.Sprintf("Đã phân tích nội dung %d/%d hình ảnh", analyzed, len(reqCtx.images))
	}
	streamCtx.eventBus.Emit(streamCtx.asyncCtx, event.Event{
		Type:      event.EventAgentToolResult,
		SessionID: sessionID,
		Data: event.AgentToolResultData{
			ToolCallID: toolCallID,
			ToolName:   "image_analysis",
			Output:     outputMsg,
			Success:    success,
			Duration:   time.Since(vlmStart).Milliseconds(),
			Iteration:  iteration,
		},
	})
}

// defaultAttachmentParseWaitTimeout bounds how long a QA turn waits for
// still-parsing attachments before proceeding with only the finished ones.
// Large or scanned documents can exceed this; raise it via
// WEKNORA_CHAT_ATTACHMENT_WAIT_TIMEOUT_SEC when needed.
const defaultAttachmentParseWaitTimeout = 60 * time.Second

// attachmentParseWaitTimeout returns the configured wait timeout, honoring the
// WEKNORA_CHAT_ATTACHMENT_WAIT_TIMEOUT_SEC override (in seconds) and falling
// back to the default when unset or invalid.
func attachmentParseWaitTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_ATTACHMENT_WAIT_TIMEOUT_SEC")); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return defaultAttachmentParseWaitTimeout
}

// resolveTemporaryAttachments selects prompt content for pre-uploaded documents
// after the SSE stream is live. When any attachment is still parsing it emits a
// "attachment_parsing" timeline step and waits (bounded); unfinished attachments
// are skipped rather than blocking or failing the whole turn. Skipped or
// unreadable attachments are kept as explicit failure entries so the model knows
// a file was provided but could not be read, and each one is audit-logged.
func (h *Handler) resolveTemporaryAttachments(streamCtx *sseStreamContext, reqCtx *qaRequestContext) {
	if len(reqCtx.attachmentIDs) == 0 {
		return
	}
	ctx := streamCtx.asyncCtx
	sessionID := reqCtx.sessionID
	// Prefer the session's tenant over gin.Context: this runs in an async
	// goroutine after the HTTP handler may have returned.
	tenantID := reqCtx.session.TenantID

	start := time.Now()
	var toolCallID string
	emitToolCall := func() {
		if toolCallID != "" {
			return
		}
		toolCallID = uuid.New().String()
		streamCtx.eventBus.Emit(ctx, event.Event{
			Type:      event.EventAgentToolCall,
			SessionID: sessionID,
			Data: event.AgentToolCallData{
				ToolCallID: toolCallID,
				ToolName:   "attachment_parsing",
				Iteration:  0,
			},
		})
	}
	if h.hasPendingAttachments(ctx, tenantID, sessionID, reqCtx.attachmentIDs) {
		emitToolCall()
		waitTimeout := attachmentParseWaitTimeout()
		if reqCtx.customAgent != nil && reqCtx.customAgent.Config.AttachmentParseWaitTimeoutSec > 0 {
			waitTimeout = time.Duration(reqCtx.customAgent.Config.AttachmentParseWaitTimeoutSec) * time.Second
		}
		h.waitForAttachments(ctx, tenantID, sessionID, reqCtx.attachmentIDs, waitTimeout)
	}

	readyIDs, skipped := h.partitionReadyAttachments(ctx, tenantID, sessionID, reqCtx.attachmentIDs)
	// Surface the parsing step even when every referenced document was already
	// failed before the request — otherwise a dead attachment stays invisible.
	if len(skipped) > 0 {
		emitToolCall()
	}

	// the answering model picks the sections of an attachment too large
	// for the prompt
	promptOpts := types.TemporaryDocumentPromptOptions{ModelID: reqCtx.summaryModelID}
	if promptOpts.ModelID == "" && reqCtx.customAgent != nil {
		promptOpts.ModelID = reqCtx.customAgent.Config.ModelID
	}
	var temporaryResult *types.TemporaryDocumentPromptResult
	var resolveErr error
	if len(readyIDs) > 0 {
		temporaryResult, resolveErr = h.temporaryDocuments.ResolveForPrompt(ctx, tenantID, sessionID, readyIDs, reqCtx.query, promptOpts)
		if resolveErr != nil {
			logger.Warnf(ctx, "temporary attachment resolution failed for session %s: %v", sessionID, resolveErr)
			// A raced delete/status change can fail the whole batch on one bad
			// document; retry per-document so healthy attachments still resolve
			// and only the broken ones are marked unavailable.
			temporaryResult = &types.TemporaryDocumentPromptResult{}
			salvageFailed := 0
			for _, id := range readyIDs {
				res, err := h.temporaryDocuments.ResolveForPrompt(ctx, tenantID, sessionID, []string{id}, reqCtx.query, promptOpts)
				if err != nil || res == nil {
					reason := "attachment content could not be resolved"
					if err != nil {
						reason = fmt.Sprintf("attachment content could not be resolved: %v", err)
					}
					skipped = append(skipped, skippedAttachment{id: id, status: "resolve_error", reason: reason})
					salvageFailed++
					continue
				}
				temporaryResult.Attachments = append(temporaryResult.Attachments, res.Attachments...)
				// Keep the per-document image ownership aligned with the
				// salvaged attachments; pad when a result predates it. Each
				// per-document result enforced the aggregate cap against its
				// own slice, so the salvaged merge must re-apply the TOTAL
				// cap of 4 here — and ownership records only the URLs that
				// were actually forwarded.
				for i := range res.Attachments {
					var owned []string
					if i < len(res.AttachmentImageURLs) {
						owned = res.AttachmentImageURLs[i]
					} else if res.AttachmentImageURLs == nil && len(res.Attachments) == 1 {
						// Legacy single-document result without ownership
						// info: its aggregate URLs belong to that document.
						owned = res.ImageURLs
					}
					var forwarded []string
					for _, url := range owned {
						if len(temporaryResult.ImageURLs) >= 4 {
							break
						}
						temporaryResult.ImageURLs = append(temporaryResult.ImageURLs, url)
						forwarded = append(forwarded, url)
					}
					temporaryResult.AttachmentImageURLs = append(temporaryResult.AttachmentImageURLs, forwarded)
				}
			}
			if salvageFailed == 0 {
				resolveErr = nil
			}
		}
	}

	// Emit the timeline result whenever the step was shown (pending wait or
	// unavailable attachments), so the UI never silently skips a failure.
	parsedCount := 0
	if temporaryResult != nil {
		parsedCount = len(temporaryResult.Attachments)
	}
	if toolCallID != "" {
		output := fmt.Sprintf("Đã đọc %d tệp đính kèm", parsedCount)
		if len(skipped) > 0 {
			output += fmt.Sprintf(", bỏ qua %d tệp không đọc được", len(skipped))
		}
		if resolveErr != nil {
			output = fmt.Sprintf("Đọc tệp đính kèm thất bại: %v", resolveErr)
		}
		streamCtx.eventBus.Emit(ctx, event.Event{
			Type:      event.EventAgentToolResult,
			SessionID: sessionID,
			Data: event.AgentToolResultData{
				ToolCallID: toolCallID,
				ToolName:   "attachment_parsing",
				Output:     output,
				Success:    len(skipped) == 0,
				Duration:   time.Since(start).Milliseconds(),
				Iteration:  0,
				Data: map[string]interface{}{
					"display_type":  "attachment_parsing",
					"parsed_count":  parsedCount,
					"skipped_count": len(skipped),
				},
			},
		})
	}

	var attachments types.MessageAttachments
	var imageURLs []string
	var attachmentImageURLs [][]string
	if temporaryResult != nil {
		attachments = temporaryResult.Attachments
		imageURLs = temporaryResult.ImageURLs
		attachmentImageURLs = temporaryResult.AttachmentImageURLs
	}
	if reqCtx.customAgent != nil && len(reqCtx.customAgent.Config.SupportedFileTypes) > 0 {
		var filtered types.MessageAttachments
		var filteredOwned [][]string
		for i := range attachments {
			ext := strings.TrimPrefix(strings.ToLower(attachments[i].FileType), ".")
			if !containsFileType(reqCtx.customAgent.Config.SupportedFileTypes, ext) {
				continue
			}
			filtered = append(filtered, attachments[i])
			if attachmentImageURLs != nil {
				var owned []string
				if i < len(attachmentImageURLs) {
					owned = attachmentImageURLs[i]
				}
				filteredOwned = append(filteredOwned, owned)
			}
		}
		attachments = filtered
		if attachmentImageURLs != nil {
			attachmentImageURLs = filteredOwned
			// A filtered-out document's images must not reach the model:
			// rebuild the aggregate from the surviving documents' owned
			// URLs instead of forwarding the pre-filter list.
			var rebuilt []string
			for _, owned := range filteredOwned {
				rebuilt = append(rebuilt, owned...)
			}
			imageURLs = rebuilt
		}
	}

	// Extracted page/file images only reach the model when the agent opted into
	// image upload and the parse produced stored image refs. A ready document
	// whose content carries no readable text and whose own images are not
	// forwarded is unusable — flag it instead of letting the model guess. The
	// check is per document: a sibling document's images must not suppress
	// this document's unreadable-content failure.
	imageUploadEnabled := reqCtx.customAgent != nil &&
		reqCtx.customAgent.Config.ImageUploadEnabled
	visionForwarded := imageUploadEnabled && len(imageURLs) > 0
	for i := range attachments {
		forwarded := false
		if imageUploadEnabled && i < len(attachmentImageURLs) {
			forwarded = len(attachmentImageURLs[i]) > 0
		}
		if attachments[i].ParseError == "" && !forwarded && !attachmentHasUsableText(attachments[i].Content) {
			attachments[i].ParseError = "no readable text could be extracted from this file; it may be a scanned document or an image and no vision/OCR model is configured to read it"
			h.auditAttachmentFailure(ctx, tenantID, sessionID, reqCtx.requestID, &attachments[i], "ready", "no_readable_content")
		}
	}

	// Turn skipped documents into explicit failure attachments so the model
	// sees that a file was provided but could not be read.
	metaByID := make(map[string]types.MessageAttachment, len(reqCtx.attachmentMetas))
	for _, meta := range reqCtx.attachmentMetas {
		metaByID[meta.ID] = meta
	}
	for _, skip := range skipped {
		att := types.MessageAttachment{ID: skip.id, ParseError: skip.reason}
		if skip.doc != nil {
			att.URL = skip.doc.ResourceRef
			att.FileName = skip.doc.FileName
			att.FileType = skip.doc.FileType
			att.FileSize = skip.doc.FileSize
		} else if meta, ok := metaByID[skip.id]; ok {
			att.FileName = meta.FileName
			att.FileType = meta.FileType
			att.FileSize = meta.FileSize
		}
		attachments = append(attachments, att)
		h.auditAttachmentFailure(ctx, tenantID, sessionID, reqCtx.requestID, &att, skip.status, skip.reason)
	}
	if len(attachments) == 0 {
		return
	}

	reqCtx.attachments = append(reqCtx.attachments, attachments...)
	// Persist the freshly selected content back onto the stored user message.
	// The message was created with metadata-only attachment entries (content is
	// selected here, after the SSE stream is live), so without this write a
	// later Agent-mode turn rebuilds history from the Attachments column and
	// sees empty attachments (see buildUserHistoryMessage in agent_history.go).
	h.persistResolvedAttachmentContent(ctx, reqCtx, attachments)
	if visionForwarded {
		for _, imageURL := range imageURLs {
			reqCtx.images = append(reqCtx.images, ImageAttachment{URL: imageURL})
		}
	}
}

// auditAttachmentFailure records that a QA turn proceeded while an attachment's
// content was unavailable to the model. Best-effort: the audit service logs its
// own failures, and a missing service (lite mode) degrades silently.
func (h *Handler) auditAttachmentFailure(
	ctx context.Context, tenantID uint64, sessionID, requestID string,
	att *types.MessageAttachment, status, reason string,
) {
	if h.auditLog == nil {
		return
	}
	details, _ := json.Marshal(map[string]string{
		"file_name":  att.FileName,
		"file_type":  att.FileType,
		"status":     status,
		"reason":     reason,
		"request_id": requestID,
	})
	actor, _ := types.UserIDFromContext(ctx)
	targetType, targetID := "attachment_upload", ""
	if att.ID != "" {
		targetType, targetID = "temporary_document", att.ID
	}
	// Detach from the stream lifetime so a user-triggered stop cannot drop the
	// audit write; pin the session tenant for the same reason.
	auditCtx := context.WithValue(
		context.WithoutCancel(ctx), types.TenantIDContextKey, tenantID,
	)
	_ = h.auditLog.Log(auditCtx, &types.AuditLog{
		TenantID:    tenantID,
		ActorUserID: actor,
		Action:      types.AuditActionChatAttachmentUnavailable,
		ScopeType:   "session",
		ScopeID:     sessionID,
		TargetType:  targetType,
		TargetID:    targetID,
		Outcome:     types.AuditOutcomeFailed,
		Details:     types.JSON(details),
	})
}

// attachmentContentImagePattern matches markdown image references so the
// usable-text check ignores image-only content (mirrors the service-side
// markdownImagePattern used to detect scanned/image-only documents).
var attachmentContentImagePattern = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)

// attachmentHasUsableText reports whether extracted attachment content carries
// real text. Content made only of image markdown (e.g. an uploaded image or a
// scanned PDF page) is unusable to a model that never receives the image.
func attachmentHasUsableText(content string) bool {
	return strings.TrimSpace(attachmentContentImagePattern.ReplaceAllString(content, "")) != ""
}

// persistResolvedAttachmentContent writes the parsed content of pre-uploaded
// attachments back onto the stored user message so multi-turn history can
// replay it. Entries are matched by their temporary-document ID; only those
// present on the message are enriched. Failures are logged but never bubble up
// — losing the write only degrades follow-up context, it must not fail the turn.
func (h *Handler) persistResolvedAttachmentContent(
	ctx context.Context, reqCtx *qaRequestContext, resolved types.MessageAttachments,
) {
	if reqCtx.userMessageID == "" || len(resolved) == 0 {
		return
	}
	// Detach from the request/stream lifetime and pin the session tenant so a
	// user-triggered stop (which cancels asyncCtx) does not drop the write.
	updateCtx := context.WithValue(
		context.WithoutCancel(ctx), types.TenantIDContextKey, reqCtx.session.TenantID,
	)
	msg, err := h.messageService.GetMessage(updateCtx, reqCtx.sessionID, reqCtx.userMessageID)
	if err != nil || msg == nil {
		logger.Warnf(updateCtx, "persist attachment content: load user message %s failed: %v",
			reqCtx.userMessageID, err)
		return
	}
	byID := make(map[string]types.MessageAttachment, len(resolved))
	for _, att := range resolved {
		if att.ID != "" {
			byID[att.ID] = att
		}
	}
	changed := false
	for i := range msg.Attachments {
		if msg.Attachments[i].ID == "" {
			continue
		}
		if enriched, ok := byID[msg.Attachments[i].ID]; ok {
			msg.Attachments[i] = enriched
			changed = true
		}
	}
	if !changed {
		return
	}
	if err := h.messageService.UpdateMessage(updateCtx, msg); err != nil {
		logger.Warnf(updateCtx, "persist attachment content: update user message %s failed: %v",
			reqCtx.userMessageID, err)
	}
}

// normalizeTemporaryAttachmentIDs rejects oversized ID lists before any DB
// lookup, then returns a deduplicated, order-preserving list of non-empty IDs.
func normalizeTemporaryAttachmentIDs(ids []string) ([]string, error) {
	if len(ids) > types.MaxTemporaryAttachmentsPerMessage {
		return nil, fmt.Errorf("a message can use at most %d attachments", types.MaxTemporaryAttachmentsPerMessage)
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// hasPendingAttachments reports whether any of the given documents is still
// uploading or being parsed.
func (h *Handler) hasPendingAttachments(ctx context.Context, tenantID uint64, sessionID string, ids []string) bool {
	for _, id := range ids {
		doc, err := h.temporaryDocuments.Get(ctx, tenantID, sessionID, id)
		if err != nil || doc == nil {
			continue
		}
		if doc.Status == types.TemporaryDocumentStatusUploaded ||
			doc.Status == types.TemporaryDocumentStatusProcessing {
			return true
		}
	}
	return false
}

// waitForAttachments polls until no attachment is pending or the timeout / ctx
// cancellation fires.
func (h *Handler) waitForAttachments(ctx context.Context, tenantID uint64, sessionID string, ids []string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !h.hasPendingAttachments(ctx, tenantID, sessionID, ids) || time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// skippedAttachment records a referenced document that could not provide
// prompt content, with enough context to render an LLM-visible failure entry
// and an audit row.
type skippedAttachment struct {
	id     string
	doc    *types.TemporaryDocument // nil when the row is gone or unreadable
	status string                   // document status at skip time (or "missing"/"resolve_error")
	reason string                   // human/LLM-readable explanation
}

// partitionReadyAttachments splits the ids into ready ones and the details of
// those skipped (missing, failed, or still parsing after the wait).
func (h *Handler) partitionReadyAttachments(ctx context.Context, tenantID uint64, sessionID string, ids []string) (ready []string, skipped []skippedAttachment) {
	for _, id := range ids {
		doc, err := h.temporaryDocuments.Get(ctx, tenantID, sessionID, id)
		switch {
		case err != nil || doc == nil:
			skipped = append(skipped, skippedAttachment{
				id: id, status: "missing",
				reason: "the attachment could not be found or has expired",
			})
		case doc.Status == types.TemporaryDocumentStatusReady:
			ready = append(ready, id)
		case doc.Status == types.TemporaryDocumentStatusFailed:
			reason := "parsing failed"
			if msg := strings.TrimSpace(doc.ErrorMessage); msg != "" {
				reason = "parsing failed: " + msg
			}
			skipped = append(skipped, skippedAttachment{id: id, doc: doc, status: string(doc.Status), reason: reason})
		default:
			skipped = append(skipped, skippedAttachment{
				id: id, doc: doc, status: string(doc.Status),
				reason: "parsing did not finish within the wait timeout",
			})
		}
	}
	return ready, skipped
}

// persistLastRequestState records the input-bar state the user just sent so
// that reopening this session restores agent/model/KB/web-search/MCP picks.
// Pure UI memo — failures are logged but never bubble up; the caller runs
// this in a goroutine and is safe to discard the returned context.
func (h *Handler) persistLastRequestState(parentCtx context.Context, reqCtx *qaRequestContext, mode qaMode) {
	// Detach from the HTTP request lifetime: this write must survive both
	// SSE disconnects and the parent gin context being released after the
	// handler returns.
	ctx := logger.CloneContext(context.WithoutCancel(parentCtx))

	agentEnabled := reqCtx.reqAgentEnabled
	// Mirror the resolution rule used in AgentQA: a resolved custom agent's
	// agent_mode wins over the request flag. For KnowledgeQA the request
	// itself carries agent_enabled=false, so this collapses correctly.
	if mode == qaModeAgent && reqCtx.customAgent != nil {
		agentEnabled = reqCtx.customAgent.IsAgentMode()
	}

	state := &types.SessionLastRequestState{
		AgentID:             reqCtx.reqAgentID,
		AgentEnabled:        agentEnabled,
		ModelID:             reqCtx.summaryModelID,
		KnowledgeBaseIDs:    reqCtx.knowledgeBaseIDs,
		KnowledgeIDs:        reqCtx.knowledgeIDs,
		TagIDs:              reqCtx.tagIDs,
		MCPServiceIDs:       reqCtx.mcpServiceIDs,
		SkillNames:          reqCtx.skillNames,
		MentionedItems:      reqCtx.mentionedItems,
		WebSearchEnabled:    reqCtx.webSearchEnabled,
		LocalBrowserEnabled: reqCtx.localBrowserEnabled,
	}

	if err := h.sessionService.UpdateSessionLastRequestState(ctx, reqCtx.sessionID, state); err != nil {
		logger.Warnf(ctx, "persist last_request_state failed for session %s: %v", reqCtx.sessionID, err)
	}
}

// appendQuickAnswerReasoning accumulates streamed reasoning_content from
// KnowledgeQA (fast answer) into a single AgentStep for history replay.
func appendQuickAnswerReasoning(msg *types.Message, content string) {
	if content == "" {
		return
	}
	ensureQuickAnswerStep(msg).ReasoningContent += content
}

// completeQuickAnswerTurn finishes a KnowledgeQA (fast-answer) turn.
// EventAgentComplete must run before the GORM write: handleComplete attaches
// SandboxCheckpoint (and artifacts) to the in-memory message, and
// completeAssistantMessage is the only persist on this path.
func (h *Handler) completeQuickAnswerTurn(
	ctx context.Context, streamCtx *sseStreamContext, query, userMessageID string,
) {
	if streamCtx == nil || streamCtx.assistantMessage == nil {
		return
	}
	// retrieval found nothing and the fallback answered: the question goes
	// to the admins' ungrounded-questions list
	var ungrounded *types.UngroundedMarker
	if streamCtx.assistantMessage.IsFallback && !streamCtx.assistantMessage.TurnFailed() {
		ungrounded = types.QuickAnswerUngroundedMarker(query)
	}
	if streamCtx.eventBus != nil {
		// MessageID is what handleComplete keys on. Leave FinalAnswer empty:
		// KnowledgeQA already accumulated the answer on the message, and
		// handleComplete would append FinalAnswer a second time.
		_ = streamCtx.eventBus.Emit(ctx, event.Event{
			Type:      event.EventAgentComplete,
			SessionID: streamCtx.assistantMessage.SessionID,
			Data: event.AgentCompleteData{
				MessageID:  streamCtx.assistantMessage.ID,
				Ungrounded: ungrounded,
			},
		})
	} else {
		streamCtx.assistantMessage.ApplyUngroundedMarker(ungrounded)
	}
	h.completeAssistantMessage(ctx, streamCtx.assistantMessage, query, userMessageID)
}

// sessionTenantInfoContext makes the tenant info match the session owner (the
// context's tenant here). The chat history KB is read from the tenant info,
// and a shared agent's run carries the agent workspace's: the receiver's
// conversation would be indexed into the owner's chat history KB. When the
// session tenant cannot be loaded the message is not indexed at all.
func (h *Handler) sessionTenantInfoContext(ctx context.Context) (context.Context, bool) {
	tenantID, _ := types.TenantIDFromContext(ctx)
	if info, ok := types.TenantInfoFromContext(ctx); ok && info != nil && info.ID == tenantID {
		return ctx, true
	}
	if tenantID == 0 || h.tenantService == nil {
		return ctx, false
	}
	tenant, err := h.tenantService.GetTenantByID(ctx, tenantID)
	if err != nil || tenant == nil {
		logger.Warnf(ctx, "Skipping chat history index: session tenant %d unavailable: %v", tenantID, err)
		return ctx, false
	}
	return context.WithValue(ctx, types.TenantInfoContextKey, tenant), true
}

// finishUngroundedMarker settles the ungrounded marker before the message is
// stored: a failed turn carries none (the failure may be recorded after the
// gate fired), and a marker without the question gets the turn's query.
func finishUngroundedMarker(m *types.Message, userQuery string) {
	marker := m.ExecutionContext.Ungrounded
	if marker == nil {
		return
	}
	if m.TurnFailed() {
		m.ExecutionContext.Ungrounded = nil
		return
	}
	if marker.Query == "" && strings.TrimSpace(userQuery) != "" {
		m.ExecutionContext.Ungrounded = types.NewUngroundedMarker(marker.Reason, userQuery, marker.LegalRequest)
	}
}

// completeAssistantMessage marks an assistant message as complete, updates it,
// and asynchronously indexes the Q&A pair into the chat history knowledge base.
func (h *Handler) completeAssistantMessage(
	ctx context.Context, assistantMessage *types.Message, userQuery, userMessageID string,
) {
	assistantMessage.UpdatedAt = time.Now()
	assistantMessage.IsCompleted = true
	finishUngroundedMarker(assistantMessage, userQuery)
	_ = h.messageService.UpdateMessage(ctx, assistantMessage)

	// A turn the model failed to answer is stored (with its failure mark)
	// but is no answer: it is not indexed as one, gets no follow-ups and
	// teaches the memory nothing.
	if assistantMessage.TurnFailed() {
		return
	}

	// Asynchronously index the Q&A pair into the chat history knowledge base for vector search.
	// Use WithoutCancel so the goroutine survives after the HTTP request context is done.
	bgCtx := context.WithoutCancel(ctx)
	if indexCtx, ok := h.sessionTenantInfoContext(bgCtx); ok {
		go h.messageService.IndexMessageToKB(
			indexCtx, userQuery, assistantMessage.Content, assistantMessage.ID, assistantMessage.SessionID)
	}
	if userQuery != "" && h.suggestionService != nil {
		go func() {
			if _, err := h.suggestionService.EnsureFollowUps(
				bgCtx, assistantMessage.SessionID, assistantMessage.ID, false,
			); err != nil {
				logger.Warnf(bgCtx, "follow-up suggestion generation failed for message %s: %v", assistantMessage.ID, err)
			}
		}()
	}
	if userQuery != "" {
		go h.recordTurnMemory(bgCtx, assistantMessage, userQuery, userMessageID)
	}
}

// recordTurnMemory runs the long-term memory write path for a finished turn.
//
// This is the single place a conversation can produce memory, and it sits at
// the point where both the RAG and the Agent path converge, so neither mode
// can silently miss it. A stopped conversation arrives with an empty query and
// is skipped by the caller.
func (h *Handler) recordTurnMemory(
	ctx context.Context, assistantMessage *types.Message, userQuery, userMessageID string,
) {
	if h.memoryService == nil {
		return
	}
	// "Forget ..." removes the stored memory it names. It is how a user takes
	// back a wrong memory in conversation; users have no memory settings.
	if statement, ok := types.DetectForgetMemory(userQuery); ok {
		if removed, err := h.memoryService.ForgetMatching(ctx, statement); err != nil {
			logger.Warnf(ctx, "memory: forget failed for message %s: %v", assistantMessage.ID, err)
		} else if removed != nil {
			logger.Infof(ctx, "memory: forgot %s on request in message %s", removed.ID, assistantMessage.ID)
		}
	}
	// An explicit "remember ..." directive is stored verbatim and immediately,
	// with no model in the loop. This is what makes the default explicit_only
	// mode useful rather than merely safe.
	if statement, ok := types.DetectExplicitMemory(userQuery); ok {
		if _, err := h.memoryService.Remember(ctx, types.MemoryItem{
			Kind:            types.MemoryKindFact,
			Content:         statement,
			Importance:      4,
			Origin:          types.MemoryOriginExplicit,
			SourceSessionID: assistantMessage.SessionID,
			// Attribute to the user's own message, not the answer. Background
			// distillation reads that same message, so the two paths must
			// agree on provenance or a memory deleted from one can be
			// re-derived by the other.
			SourceMessageID: userMessageID,
		}); err != nil {
			logger.Warnf(ctx, "memory: explicit remember failed for message %s: %v", assistantMessage.ID, err)
		}
	}
	h.recordAnswerSources(ctx, assistantMessage)
	h.memoryService.ScheduleExtraction(ctx, assistantMessage.SessionID, assistantMessage.ID, assistantMessage.ModelID)
}

// recordAnswerSources notes which documents this answer drew on, so the
// reranker can prefer the material this person keeps working from.
//
// The references attached to an answer are a weaker signal than an explicit
// thumbs-up: they say the retriever kept picking a document, not that the user
// found it useful. They are, however, the only per-person retrieval signal
// available without asking for anything, and the boost they earn is capped
// accordingly.
func (h *Handler) recordAnswerSources(ctx context.Context, assistantMessage *types.Message) {
	if len(assistantMessage.KnowledgeReferences) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(assistantMessage.KnowledgeReferences))
	refs := make([]types.MemoryDocAffinity, 0, len(assistantMessage.KnowledgeReferences))
	for _, ref := range assistantMessage.KnowledgeReferences {
		if ref.KnowledgeID == "" {
			continue
		}
		if _, dup := seen[ref.KnowledgeID]; dup {
			continue
		}
		seen[ref.KnowledgeID] = struct{}{}
		refs = append(refs, types.MemoryDocAffinity{
			KnowledgeID:     ref.KnowledgeID,
			KnowledgeBaseID: ref.KnowledgeBaseID,
			Title:           ref.KnowledgeTitle,
		})
	}
	h.memoryService.RecordAnswerSources(ctx, refs)
}

// limitAskWords keeps at most five short words of a client's
// recheck_words.
func limitAskWords(words []string) []string {
	var out []string
	for _, w := range words {
		if w = strings.TrimSpace(w); w != "" && utf8.RuneCountInString(w) <= types.MaxAbbreviationShortFormRunes {
			out = append(out, w)
		}
		if len(out) == 5 {
			break
		}
	}
	return out
}
