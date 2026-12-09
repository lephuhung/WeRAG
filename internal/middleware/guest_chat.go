package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// Guest chat: a Guest (a signed-in human with no active membership anywhere)
// chats in the public portal tenant with the basic agents (smart reasoning,
// document assistant) and the add-ons they bought; their usage plan is the
// limit. Auth puts the Guest there, with no tenant role, on exactly the
// routes below; every other tenant route still answers TENANT_REQUIRED. The
// GuestChat route guard (RequireMemberOrPortalGuest) admits the portal
// session on the same routes, and the chat handler holds the Guest to
// platform public knowledge plus their own uploads and documents.
//
// Their own material is reachable: session attachments, sub-chats, the
// document workspaces of the document assistant, message artifacts, the
// abbreviation suggestion retry and taking back a saved memory.
// Left out on purpose: fork, steer, pin, sandbox, the session artifact
// lists, suggestions and the knowledge search — a Guest reads public
// knowledge bases through their own tenant-optional read routes.
// /knowledge-chat is left out too: it runs the quick-answer pipeline, not
// the agent, so the portal boundary on the agent would not govern the
// turn; the web and the Word add-in send a Guest's turns to /agent-chat.

// guestChatRoute is one guest chat shape. Segments after /api/v1 are matched
// one by one; "*" matches any single non-empty segment.
type guestChatRoute struct {
	method string
	segs   []string
}

var guestChatRoutes = []guestChatRoute{
	{http.MethodPost, []string{"sessions"}},
	{http.MethodGet, []string{"sessions"}},
	{http.MethodGet, []string{"sessions", "*"}},
	{http.MethodPut, []string{"sessions", "*"}},
	{http.MethodDelete, []string{"sessions", "*"}},
	{http.MethodGet, []string{"sessions", "*", "context-usage"}},
	{http.MethodPost, []string{"sessions", "*", "generate_title"}},
	{http.MethodPost, []string{"sessions", "*", "stop"}},
	{http.MethodPost, []string{"sessions", "*", "continue"}},
	{http.MethodGet, []string{"sessions", "continue-stream", "*"}},
	{http.MethodPost, []string{"agent-chat", "*"}},
	{http.MethodGet, []string{"messages", "*", "load"}},
	{http.MethodDelete, []string{"messages", "*", "*"}},
	{http.MethodPut, []string{"messages", "*", "*", "feedback"}},
	{http.MethodGet, []string{"sessions", "*", "messages", "*", "export.docx"}},
	{http.MethodGet, []string{"sessions", "*", "export.docx"}},
	{http.MethodGet, []string{"sessions", "*", "export.md"}},
	// the Guest's own uploads (session-scoped attachments)
	{http.MethodPost, []string{"sessions", "*", "attachments"}},
	{http.MethodGet, []string{"sessions", "*", "attachments"}},
	{http.MethodGet, []string{"sessions", "*", "attachments", "*"}},
	{http.MethodGet, []string{"sessions", "*", "attachments", "*", "preview"}},
	{http.MethodDelete, []string{"sessions", "*", "attachments", "*"}},
	// "chat nhỏ" of a document-assistant session
	{http.MethodGet, []string{"sessions", "*", "sub-chats"}},
	{http.MethodPost, []string{"sessions", "*", "sub-chats"}},
	{http.MethodPost, []string{"sessions", "*", "abbreviation-clarifications", "*", "retry-suggestions"}},
	// files the agent produced for one answer
	{http.MethodGet, []string{"sessions", "*", "messages", "*", "artifacts"}},
	{http.MethodGet, []string{"sessions", "*", "messages", "*", "artifacts", "*", "download"}},
	// document workspaces of the document assistant (RegisterDocumentWorkspaceRoutes)
	{http.MethodPost, []string{"sessions", "*", "document"}},
	{http.MethodGet, []string{"sessions", "*", "document"}},
	{http.MethodPost, []string{"sessions", "*", "document", "forcesave"}},
	{http.MethodGet, []string{"sessions", "*", "document", "download"}},
	{http.MethodGet, []string{"sessions", "*", "document", "revisions"}},
	{http.MethodPost, []string{"sessions", "*", "document", "revisions", "*", "restore"}},
	{http.MethodPost, []string{"sessions", "*", "document", "snapshot"}},
	{http.MethodGet, []string{"sessions", "*", "documents"}},
	{http.MethodPost, []string{"sessions", "*", "documents"}},
	{http.MethodGet, []string{"sessions", "*", "documents", "*"}},
	{http.MethodDelete, []string{"sessions", "*", "documents", "*"}},
	{http.MethodPut, []string{"sessions", "*", "documents", "scope"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "activate"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "role"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "forcesave"}},
	{http.MethodGet, []string{"sessions", "*", "documents", "*", "download"}},
	{http.MethodGet, []string{"sessions", "*", "documents", "*", "revisions"}},
	{http.MethodGet, []string{"sessions", "*", "documents", "*", "format-check"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "format-check"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "format-check", "marks"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "format-check", "feedback"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "legal-basis-check"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "word-file"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "revisions", "*", "restore"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "snapshot"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "spelling"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "spelling", "feedback"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "content"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "template"}},
	{http.MethodPost, []string{"sessions", "*", "documents", "*", "proposals", "apply"}},
	// take back a memory the assistant just said it saved
	{http.MethodPost, []string{"memory", "items", "*", "reject"}},
	{http.MethodGet, []string{"agents"}},
	{http.MethodGet, []string{"me", "usage"}},
	// A Guest's own package: billingScope refuses them the tenant scope.
	{http.MethodGet, []string{"billing", "info"}},
	{http.MethodGet, []string{"billing", "plans"}},
	{http.MethodGet, []string{"billing", "subscription"}},
	{http.MethodPost, []string{"billing", "quote"}},
	{http.MethodGet, []string{"billing", "orders"}},
	{http.MethodPost, []string{"billing", "orders"}},
	{http.MethodGet, []string{"billing", "orders", "*"}},
	{http.MethodPost, []string{"billing", "orders", "*", "cancel"}},
	// refunds of a Guest's own package (the service checks the scope)
	{http.MethodGet, []string{"billing", "orders", "*", "refund-quote"}},
	{http.MethodPost, []string{"billing", "orders", "*", "refund"}},
	{http.MethodGet, []string{"billing", "refunds"}},
	{http.MethodGet, []string{"billing", "refunds", "*"}},
	{http.MethodPost, []string{"billing", "refunds", "*", "messages"}},
	{http.MethodPost, []string{"billing", "refunds", "*", "cancel"}},
	// a Guest's own referral code and reward balance
	{http.MethodGet, []string{"me", "referral"}},
	{http.MethodGet, []string{"me", "referral", "ledger"}},
	{http.MethodGet, []string{"me", "referral", "referees"}},
	{http.MethodPost, []string{"me", "referral", "bind"}},
	// a Guest's own personal MCP tokens (public KBs only)
	{http.MethodGet, []string{"me", "mcp-tokens"}},
	{http.MethodPost, []string{"me", "mcp-tokens"}},
	{http.MethodDelete, []string{"me", "mcp-tokens", "*"}},
	// a Guest signs MCP apps in (OAuth consent) and manages them
	{http.MethodPost, []string{"oauth", "authorize", "validate"}},
	{http.MethodPost, []string{"oauth", "authorize", "approve"}},
	{http.MethodPost, []string{"oauth", "authorize", "deny"}},
	{http.MethodGet, []string{"me", "mcp-connections"}},
	{http.MethodDelete, []string{"me", "mcp-connections", "*"}},
}

// guestChatReservedSessionSegs are /sessions/<x> words that name another
// route, never a session id: they must not match the "*" of /sessions/:id.
var guestChatReservedSessionSegs = map[string]bool{
	"batch":           true,
	"continue-stream": true,
}

// IsGuestChatAPI reports whether method+path is one of the guest chat routes.
// Trailing slashes and empty segments fail closed.
func IsGuestChatAPI(path, method string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/")
	if !ok || rest == "" {
		return false
	}
	segs := strings.Split(rest, "/")
	for _, s := range segs {
		if s == "" {
			return false
		}
	}
	for _, r := range guestChatRoutes {
		if r.method != method || len(r.segs) != len(segs) {
			continue
		}
		if matchGuestChatSegs(r.segs, segs) {
			return true
		}
	}
	return false
}

func matchGuestChatSegs(pattern, segs []string) bool {
	for i, p := range pattern {
		if p == "*" {
			// /sessions/batch (DELETE) and friends are not /sessions/:id
			if i == 1 && segs[0] == "sessions" && guestChatReservedSessionSegs[segs[1]] {
				return false
			}
			continue
		}
		if p != segs[i] {
			return false
		}
	}
	return true
}

// isGuestUser reports whether user is a Guest: an active real human account
// that is not a SuperAdmin and holds no active membership in any tenant (the
// rule of UserRepository.ListGuestUsers). A disabled account is no Guest.
// Lookup errors fail closed (not a guest).
func isGuestUser(
	ctx context.Context, user *types.User, memberService interfaces.TenantMemberService, tenantService interfaces.TenantService,
) bool {
	guest, err := guestStatus(ctx, user, memberService, tenantService)
	if err != nil {
		logger.Warnf(ctx, "[auth] guest check of %s failed closed: %v", user.ID, err)
		return false
	}
	return guest
}

// guestStatus is isGuestUser that reports a lookup failure as an error
// instead of "not a Guest", for callers that must tell the two apart.
func guestStatus(
	ctx context.Context, user *types.User, memberService interfaces.TenantMemberService, tenantService interfaces.TenantService,
) (bool, error) {
	if user == nil || !user.IsActive || user.IsSystemAdmin || types.IsSyntheticUserID(user.ID) ||
		memberService == nil || tenantService == nil {
		return false, nil
	}
	members, err := memberService.ListByUser(ctx, user.ID)
	if err != nil {
		return false, fmt.Errorf("memberships of %s: %w", user.ID, err)
	}
	ids := make([]uint64, 0, len(members))
	for _, m := range members {
		if m != nil && m.TenantID != 0 && m.Status == types.TenantMemberStatusActive {
			ids = append(ids, m.TenantID)
		}
	}
	if len(ids) == 0 {
		return true, nil
	}
	// Same rule as GET /auth/me: a membership of a deleted tenant does not
	// count, so the UI and this check agree on who is a Guest.
	tenants, err := tenantService.GetTenantsByIDs(ctx, ids)
	if err != nil {
		return false, fmt.Errorf("tenants of %s: %w", user.ID, err)
	}
	for _, m := range members {
		if m != nil && types.CountsAsMembership(m, tenants[m.TenantID]) {
			return false, nil
		}
	}
	return true, nil
}

// attachPublicPortalGuest places a Guest in the public portal for a guest
// chat route: the portal as tenant, no tenant role. Returns false when no
// portal exists (the caller then answers TENANT_REQUIRED as before).
func attachPublicPortalGuest(c *gin.Context, tenantService interfaces.TenantService, user *types.User) bool {
	ctx := c.Request.Context()
	resolver, ok := tenantService.(interfaces.PublicPortalResolver)
	if !ok {
		return false
	}
	portal, err := resolver.GetPublicPortal(ctx)
	if err != nil || portal == nil {
		logger.Warnf(ctx, "[auth] public portal unavailable for guest %s: %v", user.ID, err)
		return false
	}
	logger.Infof(ctx, "[auth] guest %s served %s %s in the public portal (tenant %d)",
		user.ID, c.Request.Method, c.Request.URL.Path, portal.ID)
	applyAuthSession(c, publicPortalGuestSession(portal, user))
	return true
}

// publicPortalGuestSession is the session of a Guest in the public portal:
// the portal as tenant, no tenant role, no platform flags. Shared with the
// personal MCP token auth so both build it the same way.
func publicPortalGuestSession(portal *types.Tenant, user *types.User) authSession {
	return authSession{
		User:      user,
		Principal: types.Principal{Type: types.PrincipalWebUser, ID: user.ID},
		TenantID:  portal.ID,
		Tenant:    portal,
		Role:      "",
	}
}

// PersonalSpaceHeader asks for the caller's own space ("Cá nhân" in the
// organization switcher) instead of an organization: the public portal
// where their Guest chats, uploads, documents and personal package live.
// Joining an organization only adds its documents; the person keeps
// reaching everything of their own through this header. Value "1".
const PersonalSpaceHeader = "X-Personal-Space"

// PersonalSpaceRouteReason is the "reason" of the 409 TENANT_REQUIRED a
// member gets for an organization route asked for in the personal space
// (the clients show their own sentence for it).
const PersonalSpaceRouteReason = "personal_space_route"

// servePersonalSpace handles a request that carries PersonalSpaceHeader.
// handled=false leaves the request to the normal tenant resolution: no
// header, or a caller with no personal space (a SuperAdmin, a disabled or
// synthetic account). When handled, ok reports whether the request may
// proceed (on false the response is written):
//   - identity routes (tenant-optional) run tenantless, as for a Guest;
//   - guest chat routes run in the public portal with no tenant role,
//     whatever memberships the person holds;
//   - any other route is refused exactly as for a Guest (409
//     TENANT_REQUIRED, which the clients already handle in the Guest
//     screens they show in the personal space): an organization route must
//     not run in an organization the client did not select.
func servePersonalSpace(c *gin.Context, tenantService interfaces.TenantService, user *types.User) (handled, ok bool) {
	if strings.TrimSpace(c.GetHeader(PersonalSpaceHeader)) != "1" {
		return false, false
	}
	if user == nil || !user.IsActive || user.IsSystemAdmin || types.IsSyntheticUserID(user.ID) || tenantService == nil {
		return false, false
	}
	path, method := c.Request.URL.Path, c.Request.Method
	if isTenantOptionalAPI(path, method) {
		attachTenantlessUserContext(c, user)
		return true, true
	}
	if IsGuestChatAPI(path, method) {
		if attachPublicPortalGuest(c, tenantService, user) {
			// a member, not a Guest: only their own package pays here
			c.Request = c.Request.WithContext(types.WithPersonalSpace(c.Request.Context()))
			return true, true
		}
		logger.Warnf(c.Request.Context(), "[auth] personal space of %s unavailable: no public portal", user.ID)
		c.JSON(http.StatusConflict, gin.H{
			"error":  "Không mở được mục Cá nhân: hệ thống chưa có không gian công khai (public portal). Báo quản trị hệ thống.",
			"code":   "TENANT_REQUIRED",
			"reason": "personal_space_unavailable",
		})
		c.Abort()
		return true, false
	}
	logger.Infof(c.Request.Context(), "[auth] %s %s refused in the personal space of %s", method, path, user.ID)
	c.JSON(http.StatusConflict, gin.H{
		"error": fmt.Sprintf("Mục Cá nhân không dùng được chức năng này (%s %s): đây là chức năng của tổ chức. "+
			"Chuyển sang tổ chức trong menu tài khoản.", method, path),
		"code":           "TENANT_REQUIRED",
		"reason":         PersonalSpaceRouteReason,
		"personal_space": true,
	})
	c.Abort()
	return true, false
}

// tryGuestChat serves a guest chat route in the public portal when the caller
// is a Guest. Returns true when the session was attached.
func tryGuestChat(
	c *gin.Context,
	tenantService interfaces.TenantService,
	memberService interfaces.TenantMemberService,
	user *types.User,
) bool {
	if !IsGuestChatAPI(c.Request.URL.Path, c.Request.Method) {
		return false
	}
	if !isGuestUser(c.Request.Context(), user, memberService, tenantService) {
		return false
	}
	return attachPublicPortalGuest(c, tenantService, user)
}

// RequireMemberOrPortalGuest is the guard of the guest chat routes: Member+
// as RequireRole, or a Guest that auth placed in the public portal
// (access.IsPublicPortalGuest). Use it only on routes IsGuestChatAPI lists.
func RequireMemberOrPortalGuest(cfg *config.Config) gin.HandlerFunc {
	member := RequireRole(types.TenantRoleMember, cfg)
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		if access.IsPublicPortalGuest(ctx, types.CallerFromContext(ctx)) {
			c.Next()
			return
		}
		member(c)
	}
}
