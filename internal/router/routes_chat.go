package router

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/handler/session"
)

// RegisterMessageRoutes đăng ký các route tin nhắn.
//
// Per-session ownership is already enforced inside each handler (the
// user must own the session). We add Viewer+ here so non-members
// (e.g. revoked accounts retained in the tenant for audit) cannot
// reach the endpoints at all once RBAC is on.
func RegisterMessageRoutes(r *gin.RouterGroup, handler *handler.MessageHandler, g *rbacGuards) {
	// Message history is tenant-wide and not attributable to a KB, so it is
	// a full-access surface for API keys by default. The narrow
	// exceptions are explicit capabilities:
	//   - chat: load/delete messages inside the caller's own session, where
	//     ownership is enforced by the message service.
	//   - message_history: search/read tenant chat-history metadata without
	//     granting every other full-access API.
	messages := g.apiKeyGroup(r.Group("/messages"), apiKeyFullAccess())
	chatMessages := messages.With(apiKeyChat(apiKeyFullAccess()))
	historyMessages := messages.With(apiKeyMessageHistory(apiKeyFullAccess()))
	{
		historyMessages.POST("/search", g.Member(), handler.SearchMessages)
		historyMessages.GET("/chat-history-stats", g.Member(), handler.GetChatHistoryKBStats)
		// guest chat routes: a Guest in the public portal too
		chatMessages.GET("/:session_id/load", g.GuestChat(), handler.LoadMessages)
		chatMessages.DELETE("/:session_id/:id", g.GuestChat(), handler.DeleteMessage)
		chatMessages.PUT("/:session_id/:id/feedback", g.GuestChat(), handler.SetMessageFeedback)
	}
}

// RegisterSessionRoutes đăng ký các route cuộc trò chuyện.
//
// Sessions are per-user resources; the handler enforces user ownership.
// We gate at Viewer+ to keep non-members out once RBAC is on, matching
// the message routes above. A future refactor can introduce
// per-session ownership in the middleware layer the same way KB/agent
// routes do today.
func RegisterSessionRoutes(
	r *gin.RouterGroup,
	handler *session.Handler,
	suggestionHandler *handler.MessageSuggestionHandler,
	g *rbacGuards,
) {
	// Sessions are per-user chat state, not knowledge-base content. The
	// chat capability lets a scoped key run the full conversation flow
	// (create/manage its own sessions) without full tenant access.
	//
	// The guest chat routes (GuestChat guard) also serve a Guest that auth
	// placed in the public portal; every other route stays Member+.
	guestSessions := g.apiKeyGroup(r.Group("/sessions", g.GuestChat()), apiKeyChat(apiKeyFullAccess()))
	{
		guestSessions.POST("", handler.CreateSession)
		guestSessions.GET("/:id", handler.GetSession)
		guestSessions.GET("", handler.GetSessionsByTenant)
		// content search: the static path wins over /:id; a Guest searches their own
		guestSessions.GET("/search", handler.SearchSessionContent)
		guestSessions.PUT("/:id", handler.UpdateSession)
		guestSessions.DELETE("/:id", handler.DeleteSession)
		guestSessions.GET("/:id/context-usage", handler.GetContextUsage)
		guestSessions.POST("/:session_id/generate_title", handler.GenerateTitle)
		guestSessions.POST("/:session_id/stop", handler.StopSession)
		guestSessions.POST("/:session_id/continue", handler.ContinueSession)
		// Tiếp tục nhận luồng đang hoạt động
		guestSessions.GET("/continue-stream/:session_id", handler.ContinueStream)
		// the caller's own uploads (session-scoped attachments)
		guestSessions.POST("/:session_id/attachments", handler.UploadTemporaryDocument)
		guestSessions.GET("/:id/attachments", handler.ListTemporaryDocuments)
		guestSessions.GET("/:id/attachments/:attachment_id", handler.GetTemporaryDocument)
		guestSessions.GET("/:id/attachments/:attachment_id/preview", handler.PreviewTemporaryDocument)
		guestSessions.DELETE("/:id/attachments/:attachment_id", handler.DeleteTemporaryDocument)
		guestSessions.GET("/:id/sub-chats", handler.ListSubChats)
		guestSessions.POST("/:session_id/sub-chats", handler.OpenSubChat)
		// Retry persisting abbreviation dictionary suggestions for a
		// clarification turn. No QA/model side effects — same session
		// authentication and chat capability as the QA routes.
		guestSessions.POST("/:session_id/abbreviation-clarifications/:request_id/retry-suggestions", handler.RetryAbbreviationSuggestions)
		// files the agent produced for one answer (bytes only through the
		// download route; see the artifact note below)
		guestSessions.GET("/:id/messages/:message_id/artifacts", handler.ListMessageArtifacts)
		guestSessions.GET("/:id/messages/:message_id/artifacts/:index/download", handler.DownloadMessageArtifact)
	}
	sessions := g.apiKeyGroup(r.Group("/sessions", g.Member()), apiKeyChat(apiKeyFullAccess()))
	{
		sessions.DELETE("/batch", handler.BatchDeleteSessions)
		sessions.DELETE("/:id/messages", handler.ClearSessionMessages)
		sessions.POST("/:session_id/fork", handler.ForkSession)
		sessions.POST("/:session_id/sandbox/terminal-ticket", handler.IssueSandboxTerminalTicket)
		sessions.POST("/:session_id/sandbox/desktop-ticket", handler.IssueSandboxDesktopTicket)
		sessions.POST("/:session_id/sandbox/desktop/activity", handler.ReportSandboxDesktopActivity)
		sessions.GET("/:id/local-browser", handler.BrowserSkillConnection)
		sessions.POST("/:session_id/local-browser", handler.BrowserSkillConnection)
		// Mid-run message injection: append a user message to the turn that is
		// currently generating. Accepts even when no run is live (the client
		// then falls back to a normal send), mirroring StopSession's ownership
		// rules.
		sessions.POST("/:session_id/steer", handler.SteerMessage)
		sessions.GET("/:id/steer", handler.ListSteerMessages)
		sessions.DELETE("/:id/steer/:steer_id", handler.DeleteSteerMessage)
		sessions.POST("/:session_id/steer/:steer_id/inject", handler.PromoteSteerMessage)
		// POST and DELETE share this path but gin maintains a separate radix tree
		// per HTTP verb, and the existing trees use different wildcard names
		// (POST uses :session_id, DELETE uses :id). Use whatever matches each
		// tree to avoid "wildcard conflicts" panic at route registration.
		sessions.POST("/:session_id/pin", handler.PinSession)
		sessions.DELETE("/:id/pin", handler.UnpinSession)
		if suggestionHandler != nil {
			// Gin requires wildcard names to be identical within the same HTTP-method
			// radix tree. Existing GET session routes use :id, so keep that name here.
			sessions.GET("/:id/messages/:message_id/suggestions", suggestionHandler.Get)
			sessions.POST("/:session_id/messages/:message_id/suggestions", suggestionHandler.Ensure)
			sessions.POST("/:session_id/suggestion-events", suggestionHandler.RecordEvent)
		}

		// Skill-generated file artifacts. The list endpoints only expose
		// metadata; the actual bytes are streamed via /artifacts/:index/download
		// so the storage URL never appears on the wire.
		//
		// NOTE: gin builds a separate radix tree per HTTP verb but every
		// path in the same tree must share the same wildcard name. The GET
		// tree already binds :id via /sessions/:id (GetSession); reusing
		// :id here (instead of :session_id) avoids the
		// "wildcard conflicts" panic at route registration. The handlers
		// read the URL param via c.Param("session_id") with a fallback to
		// c.Param("id") for exactly this reason.
		sessions.GET("/:id/artifacts", handler.ListSessionArtifacts)
	}

	// Cross-session artifact library. Same guards as /sessions: the rows come
	// from the caller's own sessions, and downloads go back through the
	// per-session endpoint above.
	artifacts := g.apiKeyGroup(r.Group("/artifacts", g.Member()), apiKeyChat(apiKeyFullAccess()))
	{
		artifacts.GET("", handler.ListArtifactLibrary)
	}
}

// RegisterAnswerExportRoutes registers the .docx download of one answer
// and the .docx / .md download of a whole conversation.
// It reads a message of the caller's own session, like
// GET /messages/:session_id/load, so it takes the same guards: a Guest in
// the public portal (their own sessions only, middleware.IsGuestChatAPI)
// and API keys with the chat capability.
func RegisterAnswerExportRoutes(r *gin.RouterGroup, h *session.AnswerExportHandler, g *rbacGuards) {
	sessions := g.apiKeyGroup(r.Group("/sessions", g.GuestChat()), apiKeyChat(apiKeyFullAccess()))
	// :id, not :session_id: the GET tree binds /sessions/:id (GetSession)
	sessions.GET("/:id/messages/:message_id/export.docx", h.ExportAnswerDocx)
	// the whole conversation, read like the message history
	sessions.GET("/:id/export.docx", h.ExportConversationDocx)
	sessions.GET("/:id/export.md", h.ExportConversationMarkdown)
}

// RegisterDocumentWorkspaceRoutes registers the document-assistant
// workspaces of a session (the .docx files open in the embedded ONLYOFFICE
// editor, one tab each).
// Same guards as the attachment routes: guest chat routes (Member, or a
// Guest in the public portal working on their own documents) + the API-key
// chat capability, with per-session ownership enforced in the handler.
// Wildcard names follow the per-verb radix trees of /sessions (POST uses
// :session_id, GET uses :id).
func RegisterDocumentWorkspaceRoutes(r *gin.RouterGroup, handler *session.DocumentWorkspaceHandler, g *rbacGuards) {
	if handler == nil {
		return
	}
	sessions := g.apiKeyGroup(r.Group("/sessions", g.GuestChat()), apiKeyChat(apiKeyFullAccess()))
	{
		sessions.POST("/:session_id/document", handler.CreateDocumentWorkspace)
		sessions.GET("/:id/document", handler.GetDocumentWorkspace)
		sessions.POST("/:session_id/document/forcesave", handler.ForceSaveDocumentWorkspace)
		sessions.GET("/:id/document/download", handler.DownloadDocumentWorkspace)
		sessions.GET("/:id/document/revisions", handler.ListDocumentRevisions)
		sessions.POST("/:session_id/document/revisions/:seq/restore", handler.RestoreDocumentRevision)
		sessions.POST("/:session_id/document/snapshot", handler.SnapshotDocumentWorkspace)

		// Several documents per session (editor tabs): the legacy routes
		// above act on the active document, these on one named document.
		sessions.GET("/:id/documents", handler.ListDocumentWorkspaces)
		sessions.POST("/:session_id/documents", handler.CreateDocumentWorkspace)
		sessions.GET("/:id/documents/:doc_id", handler.GetDocumentWorkspace)
		sessions.DELETE("/:id/documents/:doc_id", handler.DeleteDocumentWorkspace)
		// the session's document scope (PUT shares the :id tree of PUT /sessions/:id)
		sessions.PUT("/:id/documents/scope", handler.SetDocumentScope)
		sessions.DELETE("/:id/documents/scope", handler.ClearDocumentScope)
		sessions.POST("/:session_id/documents/:doc_id/activate", handler.ActivateDocumentWorkspace)
		// target ↔ source (see SetDocumentRole)
		sessions.POST("/:session_id/documents/:doc_id/role", handler.SetDocumentRole)
		sessions.POST("/:session_id/documents/:doc_id/forcesave", handler.ForceSaveDocumentWorkspace)
		sessions.GET("/:id/documents/:doc_id/download", handler.DownloadDocumentWorkspace)
		sessions.GET("/:id/documents/:doc_id/revisions", handler.ListDocumentRevisions)
		sessions.GET("/:id/documents/:doc_id/format-check", handler.GetDocumentFormatCheck)
		// the format check the user asked for, run in the background
		sessions.POST("/:session_id/documents/:doc_id/format-check", handler.StartDocumentFormatCheck)
		// its findings underlined in the editor, when the user asks
		sessions.POST("/:session_id/documents/:doc_id/format-check/marks", handler.MarkDocumentFormatFindings)
		sessions.POST("/:session_id/documents/:doc_id/format-check/feedback", handler.RecordFormatVerdict)
		// the cited documents checked against the legal catalogue (no model)
		sessions.POST("/:session_id/documents/:doc_id/legal-basis-check", handler.CheckDocumentLegalBasis)
		sessions.POST("/:session_id/documents/:doc_id/word-file", handler.BindWordFile)
		sessions.POST("/:session_id/documents/:doc_id/revisions/:seq/restore", handler.RestoreDocumentRevision)
		sessions.POST("/:session_id/documents/:doc_id/snapshot", handler.SnapshotDocumentWorkspace)
		// live spellcheck of the paragraphs the user typed (nothing stored)
		sessions.POST("/:session_id/documents/:doc_id/spelling", handler.ReviewDocumentSpelling)
		sessions.POST("/:session_id/documents/:doc_id/spelling/feedback", handler.RecordSpellingVerdict)
		// the Word add-in uploads the file Word holds (no Document Server)
		sessions.POST("/:session_id/documents/:doc_id/content", handler.UploadDocumentContent)
		sessions.POST("/:session_id/documents/:doc_id/template", handler.StoreDocumentTemplate)
		// snapshot before the user applies a proposed rewrite from the chat
		sessions.POST("/:session_id/documents/:doc_id/proposals/apply", handler.ApplyRewriteProposal)
	}
}

// RegisterOnlyOfficeCallbackRoutes registers the Document Server save
// callback. Registered BEFORE the global auth middleware like the IM
// callbacks: DS cannot send a WeKnora token. The :ticket segment is a JWT
// issued for one workspace and the body is verified with the DS JWT secret.
func RegisterOnlyOfficeCallbackRoutes(r *gin.Engine, handler *session.DocumentWorkspaceHandler) {
	if handler == nil {
		return
	}
	r.POST("/onlyoffice/callback/:ticket", handler.OnlyOfficeCallback)
}

// RegisterChatRoutes đăng ký các route chat.Chat endpoints are tenant-member usage
// surfaces; Viewer+ is sufficient because per-session/per-agent
// authorisation is enforced inside the handlers.
func RegisterChatRoutes(r *gin.RouterGroup, handler *session.Handler, g *rbacGuards) {
	// These POST routes append messages and run generation, so a scoped key
	// needs the explicit chat capability unless it has full tenant access.
	knowledgeChat := g.apiKeyGroup(r.Group("/knowledge-chat", g.Member()), apiKeyChat(apiKeyFullAccess()))
	{
		knowledgeChat.POST("/:session_id", handler.KnowledgeQA)
	}

	// Agent-based chat. A guest chat route: a Guest in the public portal
	// runs the basic agents there, held to public knowledge by the handler.
	agentChat := g.apiKeyGroup(r.Group("/agent-chat", g.GuestChat()), apiKeyChat(apiKeyFullAccess()))
	{
		agentChat.POST("/:session_id", handler.AgentQA)
	}

	// Endpoint tìm kiếm tài liệu, không cần session_id
	knowledgeSearch := g.apiKeyGroup(r.Group("/knowledge-search", g.Member()), apiKeyRetrieve(apiKeyFullAccess()))
	{
		knowledgeSearch.POST("", handler.SearchKnowledge)
	}
}

// RegisterSandboxTerminalRoutes registers the interactive-terminal WebSocket.
//
// Like the IM callback routes this is registered BEFORE the global auth
// middleware: a browser WebSocket handshake cannot carry the
// Authorization / X-API-Key headers, so a short-lived session-bound ticket
// travels in the ticket query parameter. The handler authenticates itself
// via service.ParseSandboxTerminalTicket + CheckSandboxTerminalAuth +
// middleware.AttachAuthenticatedUser (not the 24h access JWT). The ticket
// is bound to the minting access-token id; the open PTY rechecks that
// token, user, membership, and session ownership about once a minute.
//
// The wildcard is :id because this GET joins the same radix tree as
// /sessions/:id (gin requires identical wildcard names per tree).
func RegisterSandboxTerminalRoutes(r *gin.Engine, sessionHandler *session.Handler) {
	r.GET("/api/v1/sessions/:id/sandbox/terminal", sessionHandler.SandboxTerminalWS)
}

// RegisterSandboxDesktopRoutes registers the desktop relay WebSocket.
//
// Registered BEFORE the global auth middleware for the same reason as the
// terminal: a browser WebSocket handshake cannot carry Authorization, so a
// one-shot session-bound ticket travels in the query string. Unlike the
// terminal's JWT the desktop ticket is an opaque random string consumed with
// GETDEL, so a leaked URL is worth one handshake at most.
//
// The wildcard is :id to match /sessions/:id in the same radix tree.
func RegisterSandboxDesktopRoutes(r *gin.Engine, sessionHandler *session.Handler) {
	r.GET("/api/v1/sessions/:id/sandbox/desktop", sessionHandler.SandboxDesktopWS)
}
