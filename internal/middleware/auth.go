package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

const (
	defaultExternalUserIDHeader    = "X-External-User-ID"
	defaultExternalUserTokenHeader = "X-External-User-Token"
	maxExternalUserIDLen           = 128
	maxExternalUserTokenTTL        = 24 * time.Hour
)

var (
	errMissingDirectHeader      = errors.New("missing external user id header")
	errInvalidExternalUserID    = errors.New("invalid external user id")
	errInvalidExternalUserToken = errors.New("invalid external user token")
)

// Danh sách API không cần xác thực
var noAuthAPI = map[string][]string{
	"/health":               {"GET"},
	"/api/v1/auth/register": {"POST"},
	"/api/v1/auth/login":    {"POST"},
	// Share-link surfaces accept a plaintext invite token from anonymous
	// callers (an invitee who hasn't registered yet). They are registered
	// as public routes in RegisterAuthRoutes and rate-limited by IP, so the
	// global Auth middleware must let them through — otherwise opening a
	// share link while logged out 401s and the frontend bounces the user to
	// /login instead of the register page (issue #1617).
	"/api/v1/auth/invitations/lookup": {"POST"},
	"/api/v1/auth/register-by-invite": {"POST"},
	"/api/v1/auth/config":             {"GET"},
	"/api/v1/auth/oidc/config":        {"GET"},
	"/api/v1/auth/oidc/url":           {"GET"},
	"/api/v1/auth/oidc/start":         {"GET"},
	"/api/v1/auth/oidc/callback":      {"GET"},
	// MCP OAuth provider redirect: the third-party authorization server
	// redirects the browser here without a WeKnora bearer token. The request
	// is authenticated by the opaque, single-use `state` parameter instead.
	"/api/v1/mcp-oauth/callback": {"GET"},
	"/api/v1/auth/refresh":       {"POST"},
	// Word add-in browser sign-in: the add-in has no token yet.
	"/api/v1/auth/device/start": {"POST"},
	"/api/v1/auth/device/poll":  {"POST"},
	// Mailed one-time links: the caller has no session yet (activating a
	// sign-up address, resetting a forgotten password). Guarded by the
	// token in the mail and the IP rate limit.
	"/api/v1/auth/email/verify":    {"POST"},
	"/api/v1/auth/email/resend":    {"POST"},
	"/api/v1/auth/password/forgot": {"POST"},
	"/api/v1/auth/password/reset":  {"POST"},
	// Account self-service links: the new address of an email change, the
	// revert link mailed to the old one, the deletion link of an account
	// without password.
	"/api/v1/auth/email/change/confirm":         {"POST"},
	"/api/v1/auth/email/revert":                 {"POST"},
	"/api/v1/auth/email/delete-account/confirm": {"POST"},
	// IM platforms commonly issue a HEAD request
	// before GET to validate Content-Type / Content-Length when rendering
	// image previews — both verbs must be allowed for image links to work.
	"/api/v1/files/presigned": {"GET", "HEAD"},
	// Platform UI theme: non-sensitive, and must be readable before sign-in
	// (login page, Word add-in first paint). Registered public in
	// RegisterSystemRoutes; the global Auth middleware must let it through.
	"/api/v1/system/ui-theme": {"GET"},
	// Payment checker push: no account; PaymentWebhookAuth on the route
	// checks the billing.webhook_secret setting instead.
	"/api/v1/billing/payments/webhook": {"POST"},
}

// Kiểm tra yêu cầu có nằm trong danh sách API không cần xác thực không
func isNoAuthAPI(path string, method string) bool {
	for api, methods := range noAuthAPI {
		// Nếu kết thúc bằng * thì so khớp tiền tố, ngược lại so khớp toàn bộ đường dẫn
		if strings.HasSuffix(api, "*") {
			if strings.HasPrefix(path, strings.TrimSuffix(api, "*")) && slices.Contains(methods, method) {
				return true
			}
		} else if path == api && slices.Contains(methods, method) {
			return true
		}
	}
	return false
}

// routeScope classifies authenticated routes that never need a workspace.
type routeScope string

const (
	// routeScopeIdentity: the signed-in account itself (profile, password,
	// 2FA, own invitations, choosing or creating a workspace).
	routeScopeIdentity routeScope = "identity"
	// routeScopePlatform: the SuperAdmin control plane. Its SystemAdmin
	// group guard denies everyone else, so admitting it tenantless only
	// lets a SuperAdmin without a workspace reach it.
	routeScopePlatform routeScope = "platform"
)

// tenantOptionalRoute is one identity/platform route family. prefix=true
// matches path and everything under it; methods==nil matches any method.
type tenantOptionalRoute struct {
	scope   routeScope
	path    string
	prefix  bool
	methods []string
}

// tenantOptionalRoutes is the identity + platform part of
// isTenantOptionalAPI. KB-scoped public reads and platform-KB lifecycle
// stay in the switch below because they depend on path shape.
var tenantOptionalRoutes = []tenantOptionalRoute{
	{scope: routeScopeIdentity, path: "/api/v1/auth/me", methods: []string{http.MethodGet, http.MethodPut}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/me/preferences", methods: []string{http.MethodPut}},
	// Province choices of the profile form: public facts a Guest needs too.
	{scope: routeScopeIdentity, path: "/api/v1/auth/provinces", methods: []string{http.MethodGet}},
	// Validity lookup in the platform legal catalogue: public law, the same
	// for everyone, so a Guest looks it up too (LegalLookupAccess limits it).
	{scope: routeScopeIdentity, path: "/api/v1/legal-lookup", methods: []string{http.MethodGet}},
	// Its type-ahead, under the same guard and limits.
	{scope: routeScopeIdentity, path: "/api/v1/legal-lookup/suggest", methods: []string{http.MethodGet}},
	// The catalogue map drawn from a lookup result: the whole public legal
	// catalogue, same audience and limits (its KB copies are filtered to
	// readable KBs downstream, so a Guest sees platform public ones only).
	{scope: routeScopeIdentity, path: "/api/v1/legal-graph/explore", methods: []string{http.MethodGet}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/logout", methods: []string{http.MethodPost}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/change-password", methods: []string{http.MethodPost}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/validate", methods: []string{http.MethodGet}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/switch-tenant", methods: []string{http.MethodPost}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/2fa/", prefix: true},
	// The caller's own sign-in sessions (list, sign out one, the others).
	{scope: routeScopeIdentity, path: "/api/v1/auth/sessions", prefix: true},
	// Word add-in / extension browser sign-in (device-code): the signed-in
	// user who approves on /word-login does so as an identity, not inside a
	// workspace. Without this a tenantless account (no-org / personal) is
	// refused with TENANT_REQUIRED and the page shows "code wrong or expired".
	{scope: routeScopeIdentity, path: "/api/v1/auth/device/lookup", methods: []string{http.MethodGet}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/device/approve", methods: []string{http.MethodPost}},
	// Own-data export, account deletion and email change (a Guest too).
	{scope: routeScopeIdentity, path: "/api/v1/auth/me/export", methods: []string{http.MethodGet}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/me/delete", methods: []string{http.MethodPost}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/me/delete/preview", methods: []string{http.MethodGet}},
	{scope: routeScopeIdentity, path: "/api/v1/auth/me/email", methods: []string{http.MethodPost}},
	{scope: routeScopeIdentity, path: "/api/v1/me/invitations", prefix: true},
	// The person's own in-app notifications (a Guest too).
	{scope: routeScopeIdentity, path: "/api/v1/notifications", methods: []string{http.MethodGet}},
	{scope: routeScopeIdentity, path: "/api/v1/notifications/", prefix: true, methods: []string{http.MethodGet, http.MethodPost}},
	{scope: routeScopeIdentity, path: "/api/v1/tenants", methods: []string{http.MethodPost}},
	// Unit directory: a tenantless SuperAdmin picks units to manage.
	{scope: routeScopeIdentity, path: "/api/v1/tenants/directory", methods: []string{http.MethodGet}},
	{scope: routeScopePlatform, path: "/api/v1/system/admin/", prefix: true},
}

func (r tenantOptionalRoute) matches(path, method string) bool {
	if r.prefix {
		if !strings.HasPrefix(path, r.path) {
			return false
		}
	} else if path != r.path {
		return false
	}
	if len(r.methods) == 0 {
		return true
	}
	for _, m := range r.methods {
		if m == method {
			return true
		}
	}
	return false
}

// isTenantOptionalAPI lists authenticated operations that are meaningful
// without a workspace: identity and platform routes (tenantOptionalRoutes)
// plus per-KB-guarded public reads and platform-KB lifecycle. Every other
// authenticated route remains tenant-scoped and returns TENANT_REQUIRED
// when the JWT and request headers do not resolve a tenant.
func isTenantOptionalAPI(path, method string) bool {
	for _, r := range tenantOptionalRoutes {
		if r.matches(path, method) {
			return true
		}
	}
	switch {
	case path == "/api/v1/system/legal-documents/push" && method == http.MethodPost:
		// External-source legal-document feed: an operator account flagged
		// users.can_upload_legal_documents may hold no workspace of its own
		// (the flag is account-level, like IsSystemAdmin). The route's own
		// guard (RequireLegalUploader / legalPushAllowed) decides; every other
		// tenantless caller is still refused there.
		return true
	case path == "/api/v1/system/legal-requests" && method == http.MethodGet:
		// Same operator reading the request queue it is expected to fill.
		return true
	case strings.HasPrefix(path, "/api/v1/system/legal-requests/") && method == http.MethodPut:
		// Same operator closing a request as "added" (the handler restricts
		// the action for a narrow caller). The portal-check and :id/fetch
		// routes stay out of this shape.
		return !strings.HasSuffix(path, "/portal-check") && !strings.HasSuffix(path, "/fetch")
	case path == "/api/v1/knowledge-bases/public" && method == http.MethodPost:
		// Platform public-KB creation: an explicit human SuperAdmin with
		// no active workspace must reach the route; its dedicated guard
		// denies everyone else.
		return true
	case path == "/api/v1/knowledge-bases/public" && method == http.MethodGet:
		// Human-only public catalog discovery (Task 4): tenantless
		// callers reach the route, but the handler still denies
		// anonymous (401) and API-key (403) principals, and the service
		// admits only authenticated humans.
		return true
	case strings.HasPrefix(path, "/api/v1/knowledge-bases/"):
		// KB lifecycle mutations stay reachable for a tenantless
		// explicit human SuperAdmin managing platform-owned KBs. The
		// route guards (TenantAdmin + owner-aware manage) still deny
		// every other tenantless caller, and sub-resource content routes
		// (knowledge/faq/tags/wiki/…) are deliberately excluded.
		//
		// Per-KB-guarded public reads/downloads (Task 6 integration
		// finding) stay reachable for any tenantless authenticated
		// human: auth only admits, while KBAccessRead/Download decide on
		// the loaded owner+visibility (public Viewer only; tenant-owned,
		// invited, and malformed rows stay denied downstream).
		return isTenantlessKBLifecyclePath(path, method) || isTenantlessPublicReadPath(path, method)
	case strings.HasPrefix(path, "/api/v1/knowledge/"):
		// Document-scoped reads/original-downloads/previews resolve
		// their parent KB through the knowledge id; the per-KB
		// read/download guard decides downstream.
		return isTenantlessPublicReadPath(path, method)
	case strings.HasPrefix(path, "/api/v1/chunks/"):
		// Chunk-scoped reads resolve through chunk -> knowledge -> KB.
		return isTenantlessPublicReadPath(path, method)
	case strings.HasPrefix(path, "/api/v1/knowledgebase/"):
		// Wiki reads resolve through :kb_id; mutations stay excluded
		// by method below.
		return isTenantlessPublicReadPath(path, method)
	default:
		return false
	}
}

// isTenantlessPublicReadPath matches only read-only, per-KB-guarded
// public consumption shapes for tenantless authenticated humans. Every
// admitted shape carries a KBAccessRead/Download guard downstream that
// loads the KB and grants Viewer only on owner=0 + visibility=public rows
// (tenant-owned, invited, and malformed rows stay denied there).
//
// Deliberately excluded even under a matching prefix: the mixed tenant
// list, cross-KB /knowledge/search + /knowledge/batch, move/batch/delete
// bodies, activity, pin, move-targets, duplicate/copy,
// progress, invites, and every write method. Trailing-slash variants fail
// closed (gin redirects those before auth sees a routable path).
func isTenantlessPublicReadPath(path, method string) bool {
	isGet := method == http.MethodGet
	isPost := method == http.MethodPost
	if !isGet && !isPost {
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/knowledge-bases/"); ok {
		return matchTenantlessKBReadShape(rest, isGet, isPost)
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/knowledge/"); ok {
		if !isGet {
			return false
		}
		switch rest {
		case "search", "batch", "move", "batch-delete", "batch-reparse", "folder", "tags":
			return false
		}
		segs := strings.Split(rest, "/")
		switch len(segs) {
		case 1:
			// GET /knowledge/:id (document detail). "move" has no :id
			// collision: move is POST-only and rejected above by method.
			return segs[0] != "" && segs[0] != "search" && segs[0] != "batch"
		case 2:
			// GET /knowledge/:id/{stages,spans,download,preview}.
			if segs[0] == "" {
				return false
			}
			switch segs[1] {
			case "stages", "spans", "download", "preview":
				return true
			}
			return false
		case 4:
			// GET /knowledge/move/progress/:task_id is progress, not
			// per-KB content: excluded (no per-KB guard).
			return false
		default:
			return false
		}
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/chunks/"); ok {
		if !isGet {
			return false
		}
		segs := strings.Split(rest, "/")
		switch len(segs) {
		case 1:
			// GET /chunks/:knowledge_id (chunk list).
			return segs[0] != ""
		case 2:
			// GET /chunks/by-id/:id (single chunk).
			return segs[0] == "by-id" && segs[1] != ""
		case 3:
			// GET /chunks/:knowledge_id/:id/revisions.
			return segs[0] != "" && segs[0] != "by-id" && segs[1] != "" && segs[2] == "revisions"
		default:
			return false
		}
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/knowledgebase/"); ok {
		// Wiki reads are GET-only under /knowledgebase/:kb_id/wiki/…;
		// every mutation is POST/PUT/DELETE and already excluded.
		if !isGet {
			return false
		}
		segs := strings.Split(rest, "/")
		return len(segs) >= 3 && segs[0] != "" && segs[1] == "wiki"
	}
	return false
}

// matchTenantlessKBReadShape matches read-only per-KB shapes under
// /api/v1/knowledge-bases/:id/… (detail, content/folder listing, tags,
// FAQ reads + per-KB search, hybrid search, original downloads, scoped files,
// and graph views). Pin, visibility, profile, duplicate, move-targets, and
// activity shapes are absent here and stay tenant-scoped.
func matchTenantlessKBReadShape(rest string, isGet, isPost bool) bool {
	segs := strings.Split(rest, "/")
	if len(segs) == 0 || segs[0] == "" || segs[0] == "public" || segs[0] == "copy" {
		return false
	}
	switch len(segs) {
	case 1:
		// GET /knowledge-bases/:id (detail). Mutations share this
		// shape but are PUT/DELETE (lifecycle matcher owns them).
		return isGet
	case 2:
		// GET detail-adjacent reads; POST is admitted only on the
		// hybrid-search shape (per-KB search, read-only guard).
		if segs[1] == "hybrid-search" {
			return isGet || isPost
		}
		if !isGet {
			return false
		}
		switch segs[1] {
		case "knowledge", "tags", "access", "files", "legal-graph":
			return true
		default:
			// pin (PUT-only), visibility, activity and move-targets:
			// excluded.
			return false
		}
	case 3:
		switch segs[1] {
		case "legal-graph":
			// GET the focused legal graph (same KB guard as legal-graph).
			return segs[2] == "focus" && isGet
		case "knowledge":
			// GET folders; POST batch-download (originals).
			if segs[2] == "folders" {
				return isGet
			}
			return segs[2] == "batch-download" && isPost
		case "faq":
			switch segs[2] {
			case "entries":
				return isGet
			case "search":
				return isPost
			default:
				return false
			}
		case "hybrid-search":
			return false
		default:
			return false
		}
	case 4:
		// GET /knowledge-bases/:id/faq/entries/:entry_id and
		// GET /knowledge-bases/:id/faq/entries/export.
		return isGet && segs[1] == "faq" && segs[2] == "entries" && segs[3] != ""
	default:
		return false
	}
}

// under /api/v1/knowledge-bases/: single-segment update/delete, the
// two-segment visibility switch and owner transfer, and the three-segment
// profile regeneration.
// Reads (GET detail/list/search) and every nested content route keep
// requiring a workspace.
func isTenantlessKBLifecyclePath(path, method string) bool {
	rest := strings.TrimPrefix(path, "/api/v1/knowledge-bases/")
	if rest == "" || strings.HasSuffix(rest, "/") {
		return false
	}
	segs := strings.Split(rest, "/")
	switch len(segs) {
	case 1:
		if segs[0] == "public" {
			return false
		}
		return method == http.MethodPut || method == http.MethodDelete
	case 2:
		if segs[1] == "grants" || segs[1] == "invites" {
			// A tenantless SuperAdmin shares any KB; TenantAdmin route
			// guards deny every other tenantless caller.
			return true
		}
		if segs[1] == "transfer-owner" {
			// Owner transfer is SuperAdmin-only (route guard).
			return method == http.MethodPost
		}
		return segs[1] == "visibility" && method == http.MethodPut
	case 3:
		if (segs[1] == "grants" || segs[1] == "invites") && method == http.MethodDelete {
			return true
		}
		return segs[1] == "profile" && segs[2] == "generate" && method == http.MethodPost
	default:
		return false
	}
}

func attachTenantlessUserContext(c *gin.Context, user *types.User) {
	applyAuthSession(c, authSession{
		User:          user,
		Principal:     types.Principal{Type: types.PrincipalWebUser, ID: user.ID},
		SystemAdmin:   user.IsSystemAdmin,
		LegalUploader: user.CanUploadLegalDocuments,
	})
}

// Auth là middleware xác thực. Thử lần lượt ba kênh:
//
//  1. Danh sách trắng (isNoAuthAPI) / preflight OPTIONS — cho qua ngay;
//  2. Bearer JWT — thành công thì qua authenticateJWTUser để xác định đơn vị/vai trò;
//     kiểm tra thất bại không từ chối ngay mà thử tiếp X-API-Key (giữ hành vi tương thích cũ:
//     client mang JWT hết hạn nhưng kèm API key hợp lệ vẫn qua được);
//  3. X-API-Key — authenticateAPIKeyRequest.
//
// Cả ba kênh đều không khớp thì trả 401; nếu bên gọi có gửi Bearer token, thông báo lỗi
// nêu rõ token không hợp lệ thay vì "missing authentication" chung chung, để client
// phân biệt "chưa đăng nhập" và "phiên đăng nhập hết hạn".
func Auth(
	tenantService interfaces.TenantService,
	userService interfaces.UserService,
	memberService interfaces.TenantMemberService,
	apiKeyService interfaces.TenantAPIKeyService,
	cfg *config.Config,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		// ignore OPTIONS request
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}

		// Kiểm tra yêu cầu có nằm trong danh sách API không cần xác thực không
		if isNoAuthAPI(c.Request.URL.Path, c.Request.Method) {
			c.Next()
			return
		}

		// Thử xác thực bằng JWT Token
		bearerPresented := false
		bearerUserDisabled := false
		if token, ok := bearerToken(c); ok {
			bearerPresented = true
			user, jwtTenantID, err := userService.ValidateToken(c.Request.Context(), token)
			if err == nil && user != nil {
				if authenticateJWTUser(c, tenantService, memberService, cfg, user, jwtTenantID) {
					c.Next()
				}
				return
			}
			bearerUserDisabled = errors.Is(err, service.ErrUserDisabled)
			logger.Warnf(c.Request.Context(), "[auth] bearer token rejected: %v", err)
		}

		// Thử xác thực bằng X-API-Key (chế độ tương thích)
		if apiKey := c.GetHeader("X-API-Key"); apiKey != "" {
			if apiKeyService == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized: API key service is not configured"})
				c.Abort()
				return
			}
			if authenticateAPIKeyRequest(c, tenantService, userService, apiKeyService, apiKey) {
				c.Next()
			}
			return
		}

		// Không kênh nào xác thực thành công
		if bearerUserDisabled {
			// Reached only when no X-API-Key rescued the request. The message
			// matches the login form's text; the frontend still treats any 401
			// as "refresh, then sign in again" and does not read this field.
			c.JSON(http.StatusUnauthorized, gin.H{"error": service.ErrUserDisabled.Error(), "code": "ACCOUNT_DISABLED"})
		} else if bearerPresented {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized: invalid or expired token"})
		} else {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized: missing authentication"})
		}
		c.Abort()
	}
}

// bearerToken extracts the Bearer token from the Authorization header.
func bearerToken(c *gin.Context) (string, bool) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
		return "", false
	}
	return strings.TrimPrefix(authHeader, "Bearer "), true
}

// authenticateJWTUser finishes authentication for a validated JWT user:
// it resolves the target tenant (X-Tenant-ID switch / JWT claim / first
// active membership), resolves the caller's role inside that tenant, and
// attaches the session context. Returns true when the request may proceed;
// on false the response has already been written and the request aborted.
func authenticateJWTUser(
	c *gin.Context,
	tenantService interfaces.TenantService,
	memberService interfaces.TenantMemberService,
	cfg *config.Config,
	user *types.User,
	jwtTenantID uint64,
) bool {
	ctx := c.Request.Context()

	// "Cá nhân": a member chose their own space (their chats, uploads and
	// package as a Guest) instead of an organization.
	if handled, ok := servePersonalSpace(c, tenantService, user); handled {
		return ok
	}

	targetTenantID, tenant, crossTenantSwitch, ok := resolveTargetTenant(c, tenantService, memberService, cfg, user, jwtTenantID)
	if !ok {
		return false
	}

	if targetTenantID == 0 {
		// Không có đơn vị khả dụng: các route cấp danh tính (/auth/me, ...) cho qua như phiên tenantless,
		// các route khác trả TENANT_REQUIRED để frontend hướng dẫn người dùng tạo/tham gia đơn vị.
		if isTenantOptionalAPI(c.Request.URL.Path, c.Request.Method) {
			attachTenantlessUserContext(c, user)
			return true
		}
		// A Guest's chat runs in the public portal (guest_chat.go).
		if tryGuestChat(c, tenantService, memberService, user) {
			return true
		}
		c.JSON(http.StatusConflict, gin.H{
			"error": "Organization required",
			"code":  "TENANT_REQUIRED",
		})
		c.Abort()
		return false
	}

	// Lấy thông tin đơn vị (đường chuyển X-Tenant-ID đã lấy trong resolveTargetTenant,
	// tránh truy vấn DB lần hai).
	if tenant == nil {
		var err error
		tenant, err = tenantService.GetTenantByID(ctx, targetTenantID)
		if err != nil || tenant == nil {
			// a Guest whose stale claim names a deleted tenant still chats
			if tryGuestChat(c, tenantService, memberService, user) {
				return true
			}
			logger.Warnf(ctx, "[auth] tenant lookup failed: tenant=%d user=%s err=%v", targetTenantID, user.ID, err)
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": "Unauthorized: invalid organization",
			})
			c.Abort()
			return false
		}
	}
	// A configuration profile holds shared settings only; nobody signs in to
	// it. SuperAdmin configuration routes reach it through their own scope.
	// The public portal is entered only through tryGuestChat, never named by
	// a JWT claim or X-Tenant-ID (not even a SuperAdmin's).
	if tenant.IsHiddenTenant() {
		logger.Warnf(ctx, "[auth] refused hidden tenant (%s) as organization: tenant=%d user=%s", tenant.Kind, targetTenantID, user.ID)
		c.JSON(http.StatusForbidden, gin.H{"error": "Forbidden: not an organization"})
		c.Abort()
		return false
	}

	// Xác định vai trò trong đơn vị hiện tại (issue #1303)
	role, ok := resolveTenantRole(ctx, memberService, user, targetTenantID, crossTenantSwitch, cfg)
	if !ok {
		// No active membership. A SuperAdmin is still a SuperAdmin without
		// one (platform authority does not depend on tenant membership):
		//   - identity and platform routes are served tenantless, exactly
		//     as for a SuperAdmin with no workspace at all;
		//   - every other route runs in the selected tenant as execution
		//     context with NO tenant role (""). Role gates admit the
		//     SuperAdmin through access.IsExplicitHumanSuperAdmin, never
		//     through a synthesized membership role.
		// Everyone else without an active membership is a Guest (below).
		if user.IsSystemAdmin && !types.IsSyntheticUserID(user.ID) {
			if isTenantOptionalAPI(c.Request.URL.Path, c.Request.Method) {
				logger.Infof(ctx,
					"[auth] SuperAdmin %s has no membership in tenant %d; serving %s tenantless",
					user.ID, targetTenantID, c.Request.URL.Path)
				attachTenantlessUserContext(c, user)
				return true
			}
			logger.Infof(ctx,
				"[auth] SuperAdmin %s has no membership in tenant %d; serving %s with no tenant role",
				user.ID, targetTenantID, c.Request.URL.Path)
			applyAuthSession(c, authSession{
				User:          user,
				Principal:     types.Principal{Type: types.PrincipalWebUser, ID: user.ID},
				TenantID:      targetTenantID,
				Tenant:        tenant,
				Role:          "",
				SystemAdmin:   true,
				LegalUploader: user.CanUploadLegalDocuments,
			})
			return true
		}
		// A signed-in user whose target tenant (JWT claim or stale
		// users.tenant_id) holds no active membership — removed, suspended,
		// or a stale claim — is a Guest: identity routes and public KB reads
		// are served tenantless, exactly as for a user with no tenant at all
		// (the KB guard still admits public/published KBs only). Tenant
		// routes stay closed with a code the frontend can recover from.
		if isTenantOptionalAPI(c.Request.URL.Path, c.Request.Method) {
			logger.Infof(ctx,
				"[auth] user %s has no active membership in tenant %d; serving %s tenantless (guest)",
				user.ID, targetTenantID, c.Request.URL.Path)
			attachTenantlessUserContext(c, user)
			return true
		}
		// ... and their chat runs in the public portal, provided they hold
		// no active membership anywhere else either.
		if tryGuestChat(c, tenantService, memberService, user) {
			return true
		}
		logger.Warnf(ctx, "User %s has no active membership in tenant %d", user.ID, targetTenantID)
		c.JSON(http.StatusForbidden, gin.H{
			"error": "Forbidden: not a member of the target organization",
			"code":  "TENANT_MEMBERSHIP_REQUIRED",
		})
		c.Abort()
		return false
	}

	logger.Infof(ctx,
		"[auth] resolved role=%s for user=%s in tenant=%d (jwt_tenant=%d, header=%q, cross_switch=%v)",
		role, user.ID, targetTenantID, jwtTenantID, c.GetHeader("X-Tenant-ID"), crossTenantSwitch)
	applyAuthSession(c, authSession{
		User:          user,
		Principal:     types.Principal{Type: types.PrincipalWebUser, ID: user.ID},
		TenantID:      targetTenantID,
		Tenant:        tenant,
		Role:          role,
		SystemAdmin:   user.IsSystemAdmin,
		LegalUploader: user.CanUploadLegalDocuments,
	})
	return true
}

// resolveTargetTenant decides which tenant this request operates in.
//
// Priority:
//  1. X-Tenant-ID header — must parse to a positive integer, the user must
//     be allowed to select it (home tenant / SuperAdmin / active
//     membership, see IsTenantAccessible) and the tenant must exist. The
//     fetched tenant is returned so the caller doesn't refetch it.
//  2. JWT tenant claim (falling back to user.TenantID when the claim is 0).
//  3. First active membership — lets a tenantless session become usable as
//     soon as an invitation is accepted (see resolveFirstMembershipTarget).
//
// Returns ok=false when the response has already been written (malformed
// header, inaccessible or missing target tenant). targetTenantID == 0 with
// ok=true means "authenticated but no usable organization" — the caller decides
// between tenantless routes and TENANT_REQUIRED.
func resolveTargetTenant(
	c *gin.Context,
	tenantService interfaces.TenantService,
	memberService interfaces.TenantMemberService,
	cfg *config.Config,
	user *types.User,
	jwtTenantID uint64,
) (targetTenantID uint64, tenant *types.Tenant, crossTenantSwitch bool, ok bool) {
	ctx := c.Request.Context()

	// Mặc định target = tenant_id trong JWT (từ đăng nhập hoặc /auth/switch-tenant),
	// tương thích với fallback của ValidateToken: thiếu claim thì jwtTenantID == user.TenantID.
	targetTenantID = jwtTenantID
	if targetTenantID == 0 {
		targetTenantID = user.TenantID
	}

	if tenantHeader := c.GetHeader("X-Tenant-ID"); tenantHeader != "" {
		// Phân tích ID đơn vị đích. Giá trị sai dạng / bằng 0 phải bị từ chối rõ ràng: lặng lẽ bỏ qua sẽ khiến
		// frontend/SDK lỗi âm thầm ghi nhầm đơn vị mà không thấy vấn đề. Giữ nhất quán với kiểm tra :id
		// trong RequirePathTenantMatch (không rỗng, phân tích được, >0).
		parsedTenantID, err := strconv.ParseUint(tenantHeader, 10, 64)
		if err != nil || parsedTenantID == 0 {
			logger.Warnf(ctx, "Invalid X-Tenant-ID header from user=%s: %q (err=%v)", user.ID, tenantHeader, err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid X-Tenant-ID header"})
			c.Abort()
			return 0, nil, false, false
		}
		// Kiểm tra người dùng có được chọn đơn vị đích không: đơn vị của mình, SuperAdmin, hoặc
		// có bản ghi membership active — một trong ba, do IsTenantAccessible quyết định thống nhất.
		var targetTenant *types.Tenant
		accessible := IsTenantAccessible(ctx, user, parsedTenantID, memberService, cfg)
		if accessible {
			// Kiểm tra đơn vị đích có tồn tại không
			targetTenant, err = tenantService.GetTenantByID(ctx, parsedTenantID)
		}
		switch {
		case accessible && err == nil && targetTenant != nil:
			logger.Infof(ctx, "User %s switching to tenant %d", user.ID, parsedTenantID)
			return parsedTenantID, targetTenant, parsedTenantID != user.TenantID, true
		case IsGuestChatAPI(c.Request.URL.Path, c.Request.Method) && isGuestUser(ctx, user, memberService, tenantService):
			// A Guest's client may still send the tenant it was removed
			// from: on the guest chat routes the stale header is ignored
			// and the request resolves as if it had none (public portal).
			logger.Infof(ctx, "Guest %s sent stale X-Tenant-ID %d on %s; ignored",
				user.ID, parsedTenantID, c.Request.URL.Path)
		case !accessible:
			logger.Warnf(ctx, "User %s attempted to access tenant %d without permission", user.ID, parsedTenantID)
			c.JSON(http.StatusForbidden, gin.H{
				"error": "Forbidden: insufficient permissions to access target organization",
			})
			c.Abort()
			return 0, nil, false, false
		default:
			logger.Warnf(ctx, "Error getting target tenant by ID: %v, tenantID: %d", err, parsedTenantID)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid target organization ID"})
			c.Abort()
			return 0, nil, false, false
		}
	}

	if targetTenantID == 0 {
		targetTenantID = resolveFirstMembershipTarget(ctx, user, memberService, tenantService)
	}
	return targetTenantID, nil, targetTenantID != user.TenantID, true
}

// resolveFirstMembershipTarget lets a tenantless session immediately become
// usable once an active membership exists (for example after accepting its
// first invitation or being added directly by an administrator). The user
// service persists the same earliest-membership choice on the next token
// issuance; middleware keeps the current JWT usable until then.
func resolveFirstMembershipTarget(
	ctx context.Context,
	user *types.User,
	memberService interfaces.TenantMemberService,
	tenantService interfaces.TenantService,
) uint64 {
	if user == nil || memberService == nil || tenantService == nil {
		return 0
	}
	members, err := memberService.ListByUser(ctx, user.ID)
	if err != nil {
		logger.Warnf(ctx, "Failed to list memberships for tenantless user %s: %v", user.ID, err)
		return 0
	}
	for _, member := range members {
		if member == nil || member.TenantID == 0 || member.Status != types.TenantMemberStatusActive {
			continue
		}
		tenant, err := tenantService.GetTenantByID(ctx, member.TenantID)
		if err == nil && tenant != nil {
			return member.TenantID
		}
	}
	return 0
}

func authenticateAPIKeyRequest(
	c *gin.Context,
	tenantService interfaces.TenantService,
	userService interfaces.UserService,
	apiKeyService interfaces.TenantAPIKeyService,
	apiKey string,
) bool {
	ctx := c.Request.Context()
	// AuthenticateAPIKey resolves the key by SHA-256 hash (see startup
	// BackfillMissingKeyHashes for migration 000065 placeholder rows).
	key, err := apiKeyService.AuthenticateAPIKey(ctx, apiKey)
	if err != nil || key == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized: invalid API key"})
		c.Abort()
		return false
	}

	if key.IsPlatform() {
		tenantHeader := strings.TrimSpace(c.GetHeader("X-Tenant-ID"))
		if tenantHeader == "" {
			if !isPlatformTenantOptionalAPI(c.Request.URL.Path, c.Request.Method) {
				c.JSON(http.StatusConflict, gin.H{
					"error": "Organization required: platform API keys must send X-Tenant-ID",
					"code":  "TENANT_REQUIRED",
				})
				c.Abort()
				return false
			}
			attachPlatformAPIKeyAuthContext(c, key)
		} else {
			targetTenantID, parseErr := strconv.ParseUint(tenantHeader, 10, 64)
			if parseErr != nil || targetTenantID == 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid X-Tenant-ID header"})
				c.Abort()
				return false
			}
			attachAPIKeyAuthContext(c, tenantService, userService, targetTenantID, key)
		}
	} else {
		tenantID := key.TenantIDValue()
		if tenantID == 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized: invalid API key scope"})
			c.Abort()
			return false
		}
		if tenantHeader := strings.TrimSpace(c.GetHeader("X-Tenant-ID")); tenantHeader != "" {
			requestedTenantID, parseErr := strconv.ParseUint(tenantHeader, 10, 64)
			if parseErr != nil || requestedTenantID == 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid X-Tenant-ID header"})
				c.Abort()
				return false
			}
			if requestedTenantID != tenantID {
				c.JSON(http.StatusForbidden, gin.H{
					"error": "Forbidden: organization API key cannot switch organizations",
				})
				c.Abort()
				return false
			}
		}
		attachAPIKeyAuthContext(c, tenantService, userService, tenantID, key)
	}
	if c.IsAborted() {
		return false
	}
	// Only an accepted key counts as used (not one refused above, e.g. for
	// a locked acting user).
	apiKeyService.TouchAPIKeyLastUsed(key.ID)
	// Per-route API-key authorization (full access + capabilities + KB scope)
	// is enforced by middleware.APIKeyRouteAuthorizer on the /api/v1 group.
	// Key-management and any other undeclared route is denied there.
	return true
}

func isPlatformTenantOptionalAPI(path, method string) bool {
	path = strings.TrimSuffix(strings.TrimSpace(path), "/")
	// So khớp chính xác tiền tố mặt phẳng quản trị ("/api/v1/system/admin" hoặc đường dẫn con của nó).
	// HasPrefix trần sẽ cho qua nhầm các đường dẫn cùng tiền tố như "/api/v1/system/admin-foo".
	if path == "/api/v1/system/admin" || strings.HasPrefix(path, "/api/v1/system/admin/") {
		return true
	}
	if method == http.MethodGet && (path == "/api/v1/tenants/all" || path == "/api/v1/tenants/search") {
		return true
	}
	return method == http.MethodPost && path == "/api/v1/tenants"
}

func attachPlatformAPIKeyAuthContext(c *gin.Context, key *types.TenantAPIKey) {
	principal, user := platformAPIKeyIdentity(key)
	applyAuthSession(c, authSession{
		User:      user,
		Principal: principal,
		// This role context exists only for legacy guard compatibility after
		// RequireRole short-circuits API-key principals; the key's real
		// authority is its platform capabilities enforced by the APIKeyGate.
		Role: types.TenantRoleMember,
		APIKeyScope: &types.TenantAPIKeyScope{
			KeyID:        key.ID,
			Name:         key.Name,
			ScopeType:    types.APIKeyScopePlatform,
			FullAccess:   false,
			Capabilities: key.Capabilities,
		},
	})
}

func platformAPIKeyIdentity(key *types.TenantAPIKey) (types.Principal, *types.User) {
	keyID := uint64(0)
	if key != nil {
		keyID = key.ID
	}
	principal := types.Principal{Type: types.PrincipalAPIPlatform, ID: strconv.FormatUint(keyID, 10)}
	userID := principal.StorageID()
	return principal, &types.User{
		ID:       userID,
		Username: userID,
		Email:    fmt.Sprintf("platform-api-key-%d@api-key.local", keyID),
		IsActive: true,
	}
}

func attachAPIKeyAuthContext(
	c *gin.Context,
	tenantService interfaces.TenantService,
	userService interfaces.UserService,
	tenantID uint64,
	key *types.TenantAPIKey,
) {
	t, err := tenantService.GetTenantByID(c.Request.Context(), tenantID)
	if err != nil {
		logger.Warnf(c.Request.Context(), "[auth] API key tenant lookup failed: tenant=%d err=%v", tenantID, err)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized: invalid API key"})
		c.Abort()
		return
	}
	// The public portal is for signed-in Guests only, never a machine
	// principal (a platform key naming it in X-Tenant-ID).
	if t.IsPublicPortal() {
		logger.Warnf(c.Request.Context(), "[auth] API key refused in the public portal: tenant=%d", tenantID)
		c.JSON(http.StatusForbidden, gin.H{"error": "Forbidden: not an organization"})
		c.Abort()
		return
	}

	var user *types.User
	var principal types.Principal
	if key != nil && key.IsPlatform() {
		// A platform key keeps one stable machine identity while selecting the
		// target workspace through X-Tenant-ID. Tenant API-principal modes and
		// tenant-owned synthetic users must not rewrite that identity.
		principal, user = platformAPIKeyIdentity(key)
		user.TenantID = tenantID
	} else {
		// The acting user: earliest active admin member, else the earliest
		// home user (see UserRepository.GetUserByTenantID). A locked choice
		// is refused below, never swapped for another admin.
		user, err = userService.GetUserByTenantID(c.Request.Context(), tenantID)
		if err != nil || user == nil {
			user = &types.User{
				ID:       fmt.Sprintf("system-%d", tenantID),
				Username: fmt.Sprintf("system-%d", tenantID),
				Email:    fmt.Sprintf("system-%d@api-key.local", tenantID),
				TenantID: tenantID,
				IsActive: true,
			}
			logger.Infof(c.Request.Context(),
				"No user found for tenant %d via API key, using synthetic system user %s", tenantID, user.ID)
		} else if !user.IsActive {
			// An organization key acts as this real user row, so a locked
			// account locks its keys too (same rule as ValidateToken). The
			// row is already loaded here: no extra query.
			logger.Warnf(c.Request.Context(),
				"[auth] API key refused: acting user %s of tenant %d is disabled", user.ID, tenantID)
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": service.ErrAPIKeyOwnerDisabled.Error(),
				"code":  "ACCOUNT_DISABLED",
			})
			c.Abort()
			return
		}

		var principalErr error
		principal, principalErr = resolveAPIPrincipal(c.Request.Context(), t, c.Request.Header)
		if principalErr != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": apiPrincipalAuthErrorMessage(principalErr)})
			c.Abort()
			return
		}
	}

	// This role context exists only for legacy guard compatibility after
	// RequireRole short-circuits API-key principals. The API key's real
	// authority is FullAccess + Capabilities + KnowledgeBaseIDs.
	apiKeyTenantRoleContext := types.TenantRoleMember
	fullAccess := key != nil && key.FullAccess && !key.IsPlatform()
	if fullAccess {
		apiKeyTenantRoleContext = types.TenantRoleAdmin
	}
	session := authSession{
		User:      user,
		Principal: principal,
		TenantID:  tenantID,
		Tenant:    t,
		Role:      apiKeyTenantRoleContext,
	}
	if key != nil {
		session.APIKeyScope = &types.TenantAPIKeyScope{
			KeyID:            key.ID,
			Name:             key.Name,
			ScopeType:        key.ScopeType,
			FullAccess:       fullAccess,
			KnowledgeBaseIDs: key.KnowledgeBaseIDs,
			Capabilities:     key.Capabilities,
		}
	}
	applyAuthSession(c, session)
}

func resolveAPIPrincipal(ctx context.Context, tenant *types.Tenant, header http.Header) (types.Principal, error) {
	tenantID := uint64(0)
	if tenant != nil {
		tenantID = tenant.ID
	}
	fallback := types.Principal{
		Type: types.PrincipalAPITenant,
		ID:   strconv.FormatUint(tenantID, 10),
	}
	if tenant == nil || tenantID == 0 {
		return fallback, nil
	}
	cfg := tenant.APIPrincipalConfig
	if cfg == nil || cfg.Mode == "" || cfg.Mode == types.APIPrincipalModeTenant {
		return fallback, nil
	}
	switch cfg.Mode {
	case types.APIPrincipalModeDirect:
		externalUserID := strings.TrimSpace(header.Get(defaultExternalUserIDHeader))
		if externalUserID == "" {
			if cfg.RequireDirectHeader {
				return types.Principal{}, errMissingDirectHeader
			}
			return fallback, nil
		}
		if err := validateExternalUserID(externalUserID); err != nil {
			return types.Principal{}, fmt.Errorf("%w: %v", errInvalidExternalUserID, err)
		}
		return types.Principal{
			Type: types.PrincipalAPIExternalUser,
			ID:   strconv.FormatUint(tenantID, 10) + ":" + externalUserID,
		}, nil
	case types.APIPrincipalModeSignedToken:
		externalUserID, err := verifyExternalUserJWT(header.Get(defaultExternalUserTokenHeader), tenantID, cfg.HMACSecret)
		if err != nil || externalUserID == "" {
			logger.Warnf(ctx, "invalid external user token for tenant=%d: %v", tenantID, err)
			return types.Principal{}, fmt.Errorf("%w: %w", errInvalidExternalUserToken, err)
		}
		if err := validateExternalUserID(externalUserID); err != nil {
			return types.Principal{}, fmt.Errorf("%w: %v", errInvalidExternalUserID, err)
		}
		return types.Principal{
			Type: types.PrincipalAPIExternalUser,
			ID:   strconv.FormatUint(tenantID, 10) + ":" + externalUserID,
		}, nil
	default:
		return fallback, nil
	}
}

func verifyExternalUserJWT(tokenString string, tenantID uint64, secret string) (string, error) {
	tokenString = strings.TrimSpace(tokenString)
	secret = strings.TrimSpace(secret)
	if tokenString == "" {
		return "", errors.New("missing external user token")
	}
	if secret == "" {
		return "", errors.New("external user token secret is not configured")
	}
	claims := jwt.MapClaims{}
	parser := jwt.NewParser(
		jwt.WithAudience("weknora"),
		jwt.WithExpirationRequired(),
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
	token, err := parser.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return []byte(secret), nil
	})
	if err != nil {
		return "", err
	}
	if token == nil || !token.Valid {
		return "", errors.New("invalid external user token")
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return "", errors.New("missing expiration")
	}
	if time.Until(exp.Time) > maxExternalUserTokenTTL {
		return "", fmt.Errorf("token lifetime exceeds %s", maxExternalUserTokenTTL)
	}
	if nbf, nbfErr := claims.GetNotBefore(); nbfErr == nil && nbf != nil && time.Now().Before(nbf.Time) {
		return "", errors.New("token not yet valid")
	}
	if got := principalTenantIDFromClaims(claims); got != tenantID {
		return "", fmt.Errorf("organization mismatch: got %d want %d", got, tenantID)
	}
	sub, _ := claims["sub"].(string)
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return "", errors.New("missing subject")
	}
	return sub, nil
}

func validateExternalUserID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("empty external user id")
	}
	if len(id) > maxExternalUserIDLen {
		return fmt.Errorf("external user id too long (max %d)", maxExternalUserIDLen)
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return errors.New("external user id contains invalid characters")
		}
	}
	return nil
}

func apiPrincipalAuthErrorMessage(err error) string {
	switch {
	case errors.Is(err, errMissingDirectHeader):
		return "Unauthorized: missing external user id header"
	case errors.Is(err, errInvalidExternalUserID):
		return "Unauthorized: invalid external user id"
	case errors.Is(err, errInvalidExternalUserToken):
		return "Unauthorized: invalid external user token"
	default:
		return "Unauthorized: invalid external user token"
	}
}

func principalTenantIDFromClaims(claims jwt.MapClaims) uint64 {
	v, ok := claims["tenant_id"]
	if !ok {
		return 0
	}
	switch t := v.(type) {
	case float64:
		if t <= 0 {
			return 0
		}
		return uint64(t)
	case int64:
		if t <= 0 {
			return 0
		}
		return uint64(t)
	case uint64:
		return t
	case json.Number:
		n, err := strconv.ParseUint(t.String(), 10, 64)
		if err != nil {
			return 0
		}
		return n
	case string:
		n, err := strconv.ParseUint(strings.TrimSpace(t), 10, 64)
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// resolveTenantRole determines the caller's TenantRole inside targetTenantID.
//
// The only source of a tenant role is an active tenant_members row. There
// is no other path:
//   - The legacy CanAccessAllTenants attribute grants nothing (platform
//     authority comes from IsSystemAdmin only, and a SuperAdmin's role in
//     a tenant is still its membership).
//   - An empty home tenant is never self-claimed; a SuperAdmin assigns the
//     first Admin through /system/admin/tenants/:id/members.
//   - enable_rbac=false does not fail open here: it only downgrades role
//     gate rejections to logs in RequireRole and never shapes identity.
//
// Returns ("", false) when there is no active membership (including
// suspended rows and lookup errors); the caller answers 403, or serves a
// SuperAdmin without a tenant role (tenantless on tenant-optional routes).
//
// crossTenantSwitch and cfg are kept for the call-site contract and
// logging; neither widens the result.
func resolveTenantRole(
	ctx context.Context,
	memberService interfaces.TenantMemberService,
	user *types.User,
	targetTenantID uint64,
	crossTenantSwitch bool,
	cfg *config.Config,
) (types.TenantRole, bool) {
	member, err := memberService.GetMembership(ctx, user.ID, targetTenantID)
	if err == nil && member != nil && member.Status == types.TenantMemberStatusActive {
		logger.Infof(ctx,
			"[auth] resolveTenantRole hit: user=%s tenant=%d row_role=%s row_status=%s",
			user.ID, targetTenantID, member.Role, member.Status)
		return member.Role, true
	}
	if err != nil {
		logger.Warnf(ctx, "tenant_members lookup failed user=%s tenant=%d: %v",
			user.ID, targetTenantID, err)
		return "", false
	}
	statusInfo := "no_row"
	if member != nil {
		statusInfo = "row_exists status=" + string(member.Status) + " role=" + string(member.Role)
	}
	logger.Warnf(ctx,
		"[auth] resolveTenantRole miss: user=%s tenant=%d cross_switch=%v (%s)",
		user.ID, targetTenantID, crossTenantSwitch, statusInfo)
	return "", false
}
