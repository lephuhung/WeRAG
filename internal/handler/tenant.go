package handler

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/handler/dto"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// TenantHandler implements HTTP request handlers for tenant management
// Provides functionality for creating, retrieving, updating, and deleting tenants
// through the REST API endpoints
type TenantHandler struct {
	service       interfaces.TenantService
	apiKeyService interfaces.TenantAPIKeyService
	userService   interfaces.UserService
	memberService interfaces.TenantMemberService
	kbService     interfaces.KnowledgeBaseService
	modelService  interfaces.ModelService
	config        *config.Config
	// systemSettingSvc resolves runtime tenant policies and limits.
	// Reading goes DB > ENV >
	// in-code default, so a SystemAdmin's UI override applies on the
	// very next CreateTenant call.
	systemSettingSvc interfaces.SystemSettingService
}

// NewTenantHandler creates a new tenant handler instance with the provided service
// Parameters:
//   - service: An implementation of the TenantService interface for business logic
//   - userService: An implementation of the UserService interface for user operations
//   - memberService: An implementation of TenantMemberService used to bootstrap
//     the creator as Owner of the tenant they just created (self-service create).
//   - config: Application configuration
//
// # Returns a pointer to the newly created TenantHandler
//
// Note on RBAC: cross-tenant gating (platform SuperAdmin) and per-tenant path matching (URL :id ==
// active tenant) used to live in `authorizeTenantAccess` and the if
// blocks at the top of ListAllTenants / SearchTenants. Both moved to
// `middleware/access.go` (RequireCrossTenantAccess /
// RequirePathTenantMatch) and are wired in `router.go` so the handler
// stays focused on business logic.
func NewTenantHandler(
	service interfaces.TenantService,
	apiKeyService interfaces.TenantAPIKeyService,
	userService interfaces.UserService,
	memberService interfaces.TenantMemberService,
	kbService interfaces.KnowledgeBaseService,
	modelService interfaces.ModelService,
	config *config.Config,
	systemSettingSvc interfaces.SystemSettingService,
) *TenantHandler {
	return &TenantHandler{
		service:          service,
		apiKeyService:    apiKeyService,
		userService:      userService,
		memberService:    memberService,
		kbService:        kbService,
		modelService:     modelService,
		config:           config,
		systemSettingSvc: systemSettingSvc,
	}
}

// createTenantRequest is the JSON body for POST /tenants. Only fields a
// regular authenticated user is allowed to set are accepted; everything
// else (api_key, status, storage_quota, retriever_engines, etc.) is
// generated server-side by TenantService.CreateTenant so a normal user
// can't bypass quotas or self-suspend a workspace at create time.
//
// Catalog managers historically posted the full Tenant struct to
// this endpoint. We keep that path working by binding into the same
// types.Tenant for SuperAdmins / platform keys (see CreateTenant
// below), but the recommended shape going forward is name+description.
type createTenantRequest struct {
	Name        string `json:"name" binding:"required,min=1,max=128"`
	Description string `json:"description" binding:"max=512"`
}

// updateTenantRequest is the JSON body for PUT /tenants/:id. Only the
// fields an Owner is permitted to mutate via the public API are bound;
// everything else (storage_quota, status, business, api_key, agent /
// retrieval / storage configs, ...) is intentionally NOT writable here
// — those go through dedicated endpoints (PUT /tenants/kv/:key, ...)
// that have their own validation.
//
// Pointers so we can distinguish "not sent" from "explicit empty
// string"; when nil we leave the existing column untouched.
type updateTenantRequest struct {
	Name        *string `json:"name"        binding:"omitempty,min=1,max=128"`
	Description *string `json:"description" binding:"omitempty,max=512"`
}

type apiPrincipalConfigRequest struct {
	Mode                  types.APIPrincipalMode `json:"mode"`
	DirectHeaderName      string                 `json:"direct_header_name"`
	SignedTokenHeaderName string                 `json:"signed_token_header_name"`
	RequireDirectHeader   bool                   `json:"require_direct_header"`
	HMACSecret            *string                `json:"hmac_secret"`
}

type apiPrincipalConfigResponse struct {
	Mode                  types.APIPrincipalMode `json:"mode"`
	DirectHeaderName      string                 `json:"direct_header_name"`
	SignedTokenHeaderName string                 `json:"signed_token_header_name"`
	RequireDirectHeader   bool                   `json:"require_direct_header"`
	// HasHMACSecret reports whether a signing secret is configured. The
	// plaintext secret is NEVER returned — clients only learn presence.
	HasHMACSecret bool `json:"has_hmac_secret"`
}

type apiPrincipalTestTokenRequest struct {
	ExternalUserID   string `json:"external_user_id"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
}

type apiPrincipalTestTokenResponse struct {
	Token            string `json:"token"`
	HeaderName       string `json:"header_name"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
	ExpiresAtUnix    int64  `json:"expires_at_unix"`
	ExternalUserID   string `json:"external_user_id"`
}

type tenantAPIKeyCreateRequest struct {
	Name             string   `json:"name"`
	FullAccess       bool     `json:"full_access"`
	KnowledgeBaseIDs []string `json:"knowledge_base_ids"`
	Capabilities     []string `json:"capabilities"`
	ExpiresAt        *int64   `json:"expires_at_unix"`
}

// tenantAPIKeyUpdateRequest sửa cấu hình của API Key đã tạo; ý nghĩa các trường giống endpoint tạo.
type tenantAPIKeyUpdateRequest struct {
	Name             string   `json:"name"`
	FullAccess       bool     `json:"full_access"`
	KnowledgeBaseIDs []string `json:"knowledge_base_ids"`
	Capabilities     []string `json:"capabilities"`
	ExpiresAt        *int64   `json:"expires_at_unix"`
}

type tenantAPIKeyResponse struct {
	ID               uint64                `json:"id"`
	ScopeType        types.APIKeyScopeType `json:"scope_type"`
	Name             string                `json:"name"`
	APIKey           string                `json:"api_key"`
	FullAccess       bool                  `json:"full_access"`
	KnowledgeBaseIDs types.StringArray     `json:"knowledge_base_ids"`
	Capabilities     types.StringArray     `json:"capabilities"`
	LastUsedAt       *time.Time            `json:"last_used_at,omitempty"`
	ExpiresAt        *time.Time            `json:"expires_at,omitempty"`
	CreatedAt        time.Time             `json:"created_at"`
}

type tenantAPIKeyCreateResponse struct {
	tenantAPIKeyResponse
	Token string `json:"token"`
}

const (
	defaultAPIPrincipalDirectHeader  = "X-External-User-ID"
	defaultAPIPrincipalTokenHeader   = "X-External-User-Token"
	defaultAPIPrincipalTestTokenTTL  = 15 * time.Minute
	maxAPIPrincipalTestTokenTTL      = time.Hour
	maxAPIPrincipalExternalUserIDLen = 128
	// apiPrincipalSecretRedacted is the placeholder an update request may
	// send in place of the HMAC secret to signal "leave the stored secret
	// unchanged". The plaintext secret is never returned by GET, so the
	// client cannot echo the real value back.
	apiPrincipalSecretRedacted = "***"
)

// defaultMaxOwnedTenantsPerUser is the cap applied when
// config.Tenant.MaxOwnedPerUser is left at zero. Picked to comfortably
// cover legitimate "personal + a couple of side-projects" use while
// blunting drive-by abuse against POST /tenants (see CreateTenant).
const defaultMaxOwnedTenantsPerUser = 10

// resolveMaxOwnedTenantsPerUser returns the current cap, walking the
// 3-tier resolver: system_settings DB row > WEKNORA_TENANT_MAX_OWNED_PER_USER
// env > config.Tenant.MaxOwnedPerUser (yaml) > defaultMaxOwnedTenantsPerUser.
// We pre-compute the cfg-derived fallback so the SystemSettingService
// receives a single int64 default — its 3-tier resolver layers DB and
// env on top of that.
func (h *TenantHandler) resolveMaxOwnedTenantsPerUser(ctx context.Context) int {
	fallback := int64(defaultMaxOwnedTenantsPerUser)
	if h.config != nil && h.config.Tenant != nil && h.config.Tenant.MaxOwnedPerUser != 0 {
		fallback = int64(h.config.Tenant.MaxOwnedPerUser)
	}
	return int(h.systemSettingSvc.GetInt(
		ctx,
		"tenant.max_owned_per_user",
		"WEKNORA_TENANT_MAX_OWNED_PER_USER",
		fallback,
	))
}

// CreateTenant godoc
// @Summary      Create organization
// @Description  Tạo tổ chức mới. Mọi người dùng đã đăng nhập đều có thể gọi để lập tổ chức mới của mình,
// @Description  người gọi tự động trở thành Owner của tổ chức đó. Siêu quản trị liên tổ chức vẫn có thể
// @Description  tạo tổ chức bất kỳ qua endpoint này như trước.
// @Description  Khi tenant.auto_create_api_key (hoặc WEKNORA_TENANT_AUTO_CREATE_API_KEY)
// @Description  được bật, hệ thống tự tạo một API Key full_access và trả token dạng rõ trong trường data.api_key của phản hồi.
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        request  body      handler.createTenantRequest  true  "Thông tin tổ chức"
// @Success      201      {object}  map[string]interface{}  "Tổ chức đã tạo (có thể kèm api_key)"
// @Failure      400      {object}  errors.AppError         "Tham số không hợp lệ"
// @Security     Bearer
// @Router       /tenants [post]
func (h *TenantHandler) CreateTenant(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start creating tenant")

	// Resolve the caller; required so we can bootstrap the Owner
	// membership and so we can branch on cross-tenant superuser status
	// for the legacy full-payload path.
	caller, err := h.userService.GetCurrentUser(ctx)
	if err != nil || caller == nil {
		logger.Error(ctx, "Failed to resolve current user from context", err)
		c.Error(errors.NewUnauthorizedError("authentication required"))
		return
	}
	apiKeyScope, hasAPIKeyScope := types.TenantAPIKeyScopeFromContext(ctx)
	platformCaller := hasAPIKeyScope && apiKeyScope.IsPlatform()
	// SuperAdmins and platform API keys provision workspaces. The legacy
	// CanAccessAllTenants attribute grants nothing on its own.
	catalogManager := caller.IsSystemAdmin || platformCaller

	// Deployment-level policy: ordinary users may be restricted to joining
	// existing workspaces by invitation. This check is authoritative; the
	// frontend capability only improves UX and cannot bypass it. Cross-tenant
	// superusers retain the catalog-management create path.
	if !catalogManager &&
		!resolveTenantSelfServiceCreationEnabled(ctx, h.config, h.systemSettingSvc) {
		logger.Warnf(ctx, "Self-service tenant creation denied by policy for user %s", caller.ID)
		c.Error(errors.NewTenantCreationDisabledError())
		return
	}

	var tenantData types.Tenant

	if catalogManager {
		// Backward-compatible path for cross-tenant superusers: accept
		// the full Tenant payload (status, storage_quota, retriever
		// engines, configs...) so existing tooling keeps working.
		if err := c.ShouldBindJSON(&tenantData); err != nil {
			logger.Error(ctx, "Failed to parse request parameters", err)
			appErr := errors.NewValidationError("Invalid request parameters").WithDetails(err.Error())
			c.Error(appErr)
			return
		}
		// Reset client-supplied primary key so we don't accidentally
		// insert with a chosen ID that collides with a future
		// auto-increment value. Tenant IDs must always be DB-generated.
		tenantData.ID = 0
	} else {
		// Self-service path: a regular user can only set name and
		// description. Everything else is server-generated by
		// TenantService.CreateTenant (status="active", storage_quota
		// default, retriever engines from RETRIEVE_DRIVER). API keys are
		// created explicitly through the integration API-key list.
		var req createTenantRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			logger.Error(ctx, "Failed to parse request parameters", err)
			appErr := errors.NewValidationError("Invalid request parameters").WithDetails(err.Error())
			c.Error(appErr)
			return
		}

		// Per-user quota: cap how many tenants a regular user can spin
		// up via self-service. Without this any authenticated client
		// can flood `tenants` (and saturate validateStorageBucketUniqueness
		// which scans the whole table). Superusers above are exempt
		// because they're already trusted to manage the catalog.
		if h.memberService != nil {
			memberships, listErr := h.memberService.ListByUser(ctx, caller.ID)
			if listErr != nil {
				logger.Errorf(ctx, "Failed to count owned tenants for user %s: %v", caller.ID, listErr)
				c.Error(errors.NewInternalServerError("Failed to validate organization quota").WithDetails(listErr.Error()))
				return
			}
			ownedCount := 0
			for _, m := range memberships {
				if m != nil && m.Role.IsTenantAdmin() {
					ownedCount++
				}
			}
			cap := h.resolveMaxOwnedTenantsPerUser(ctx)
			if cap > 0 && ownedCount >= cap {
				logger.Warnf(ctx,
					"User %s reached self-service tenant quota (%d/%d)",
					caller.ID, ownedCount, cap,
				)
				c.Error(errors.NewTooManyRequestsError(
					"reached self-service organization quota; contact an administrator to raise the limit",
				))
				return
			}
		}

		tenantData = types.Tenant{
			Name:        strings.TrimSpace(req.Name),
			Description: strings.TrimSpace(req.Description),
		}
	}

	// Apply the system-setting-driven default storage quota when the
	// caller didn't specify one (always true for self-serve; sometimes
	// true for the superuser branch when the JSON omits storage_quota).
	// We resolve at create time on purpose — the on-disk row should
	// carry an explicit value, so changing the setting later doesn't
	// silently shrink/grow established tenants. Negative values are
	// treated as "use default" so a misconfigured setting can't yield
	// a negative quota that the storage-used checks would interpret as
	// "unlimited" (StorageQuota <= 0 disables enforcement in
	// knowledge_create.go).
	if tenantData.StorageQuota <= 0 {
		gb := h.systemSettingSvc.GetInt(
			ctx,
			"tenant.default_storage_quota_gb",
			"WEKNORA_TENANT_DEFAULT_STORAGE_QUOTA_GB",
			10,
		)
		if gb <= 0 {
			gb = 10
		}
		tenantData.StorageQuota = gb * 1024 * 1024 * 1024
	}

	logger.Infof(ctx, "Creating tenant, name: %s", secutils.SanitizeForLog(tenantData.Name))

	createdTenant, err := h.service.CreateTenant(ctx, &tenantData)
	if err != nil {
		// Check if this is an application-specific error
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to create organization: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to create organization").WithDetails(err.Error()))
		}
		return
	}

	// Bootstrap an Owner membership so the caller immediately has full
	// control over the tenant they just created. We MUST roll the tenant
	// back if this fails: without a membership row the new tenant is
	// unreachable (middleware/auth.go's orphan-recovery only fires for a
	// user's home tenant, never for a freshly-created side workspace),
	// yet still occupies storage_bucket / name uniqueness slots.
	// Idempotent: EnsureAdmin is a no-op when the row already exists,
	// so cross-tenant superusers create-and-administer through the same path.
	if h.memberService != nil && !platformCaller {
		if _, err := h.memberService.EnsureAdmin(ctx, caller.ID, createdTenant.ID); err != nil {
			logger.Errorf(ctx,
				"Failed to bootstrap admin membership for user %s tenant %d: %v — rolling back tenant",
				caller.ID, createdTenant.ID, err)
			if delErr := h.service.DeleteTenant(ctx, createdTenant.ID); delErr != nil {
				logger.Errorf(ctx,
					"Rollback DeleteTenant failed for orphan tenant %d: %v",
					createdTenant.ID, delErr,
				)
			}
			c.Error(errors.NewInternalServerError("Failed to finalise organization administration").WithDetails(err.Error()))
			return
		}

		// Quota TOCTOU guard. The earlier ownedCount check is racy:
		// N concurrent CreateTenant calls all read ownedCount < cap,
		// all proceed, all insert. Re-count AFTER the Admin membership
		// is committed; if we landed over the cap, roll back this
		// tenant + its membership so the bound holds in steady state.
		// We only do this for non-superusers (the only path that has
		// a cap) — superusers are exempt above.
		if !catalogManager {
			memberships, listErr := h.memberService.ListByUser(ctx, caller.ID)
			if listErr != nil {
				logger.Errorf(ctx, "Post-create quota recount failed for user %s tenant %d: %v",
					caller.ID, createdTenant.ID, listErr)
			} else {
				ownedNow := 0
				for _, m := range memberships {
					if m != nil && m.Role.IsTenantAdmin() {
						ownedNow++
					}
				}
				cap := h.resolveMaxOwnedTenantsPerUser(ctx)
				if cap > 0 && ownedNow > cap {
					logger.Warnf(ctx,
						"User %s exceeded tenant quota after concurrent create (%d/%d), rolling back tenant %d",
						caller.ID, ownedNow, cap, createdTenant.ID,
					)
					if rmErr := h.memberService.RemoveMember(ctx, caller.ID, createdTenant.ID); rmErr != nil {
						logger.Errorf(ctx,
							"Rollback RemoveMember failed for user %s tenant %d: %v",
							caller.ID, createdTenant.ID, rmErr,
						)
					}
					if delErr := h.service.DeleteTenant(ctx, createdTenant.ID); delErr != nil {
						logger.Errorf(ctx,
							"Rollback DeleteTenant failed for over-quota tenant %d: %v",
							createdTenant.ID, delErr,
						)
					}
					c.Error(errors.NewTooManyRequestsError(
						"reached self-service organization quota; contact an administrator to raise the limit",
					))
					return
				}
			}
		}
	}

	// When a tenantless user creates their first workspace, make it their
	// default login tenant. Roll the just-created resources back if this
	// finalisation fails so the user is not left with an unreachable tenant.
	if caller.TenantID == 0 && !platformCaller {
		caller.TenantID = createdTenant.ID
		if err := h.userService.UpdateUser(ctx, caller); err != nil {
			logger.Errorf(ctx, "Failed to set first tenant %d as default for user %s: %v",
				createdTenant.ID, caller.ID, err)
			if h.memberService != nil {
				_ = h.memberService.RemoveMember(ctx, caller.ID, createdTenant.ID)
			}
			_ = h.service.DeleteTenant(ctx, createdTenant.ID)
			c.Error(errors.NewInternalServerError("Failed to finalise default organization").WithDetails(err.Error()))
			return
		}
	}

	logger.Infof(
		ctx,
		"Tenant created successfully, ID: %d, name: %s",
		createdTenant.ID,
		secutils.SanitizeForLog(createdTenant.Name),
	)

	// data carries the created tenant. When the legacy auto-create-key
	// behaviour is enabled we embed the plaintext token as data.api_key so
	// the response shape mirrors the pre-break-change behaviour integrations
	// relied on.
	var data any = createdTenant

	// Optional legacy compatibility: mint a full-access API key on tenant
	// creation and return its plaintext token, gated by the
	// tenant.auto_create_api_key setting (env WEKNORA_TENANT_AUTO_CREATE_API_KEY).
	// Default off — modern deployments create keys explicitly via
	// tenant_api_keys. Failing to create the convenience key must NOT fail
	// the whole tenant creation (the tenant is fully usable without a key);
	// we log a warning and return the tenant as usual.
	// A platform key with system_tenants_manage may create workspaces, but it
	// must not bootstrap a full-access workspace key and escalate beyond its
	// own explicit capabilities.
	if !platformCaller && h.autoCreateTenantAPIKey(ctx) && h.apiKeyService != nil {
		result, keyErr := h.apiKeyService.CreateAPIKey(ctx, interfaces.TenantAPIKeyCreateRequest{
			TenantID:   createdTenant.ID,
			Name:       "default",
			FullAccess: true,
		})
		if keyErr != nil {
			logger.Errorf(ctx,
				"Auto-create default API key failed for tenant %d: %v — returning tenant without key",
				createdTenant.ID, keyErr)
		} else if merged, mErr := tenantWithAPIKey(createdTenant, result.Token); mErr != nil {
			// Round-trip failure is unexpected; degrade gracefully by
			// returning the tenant without embedding the key rather than
			// failing the whole request.
			logger.Errorf(ctx, "Failed to embed api_key into tenant response for tenant %d: %v",
				createdTenant.ID, mErr)
		} else {
			data = merged
		}
	}

	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"data":    data,
	})
}

// tenantWithAPIKey returns the tenant serialized as a map with an extra
// api_key field, so the create response can embed the plaintext token inside
// data (mirroring the pre-break-change shape) without adding a persisted
// api_key column back onto types.Tenant.
func tenantWithAPIKey(tenant *types.Tenant, token string) (map[string]any, error) {
	raw, err := json.Marshal(tenant)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m["api_key"] = token
	return m, nil
}

// autoCreateTenantAPIKey resolves whether tenant creation should also mint a
// full-access API key (legacy compatibility). 3-tier resolver:
// system_settings DB row > WEKNORA_TENANT_AUTO_CREATE_API_KEY env > false.
func (h *TenantHandler) autoCreateTenantAPIKey(ctx context.Context) bool {
	if h.systemSettingSvc == nil {
		return false
	}
	return h.systemSettingSvc.GetBool(
		ctx,
		"tenant.auto_create_api_key",
		"WEKNORA_TENANT_AUTO_CREATE_API_KEY",
		false,
	)
}

// GetTenant godoc
// @Summary      Lấy chi tiết tổ chức
// @Description  Lấy chi tiết tổ chức theo ID
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        id   path      int  true  "Organization ID"
// @Success      200  {object}  map[string]interface{}  "Organization details"
// @Failure      400  {object}  errors.AppError         "Tham số không hợp lệ"
// @Failure      404  {object}  errors.AppError         "Không tìm thấy tổ chức"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /tenants/{id} [get]
func (h *TenantHandler) GetTenant(c *gin.Context) {
	ctx := c.Request.Context()

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		logger.Errorf(ctx, "Invalid organization ID: %s", secutils.SanitizeForLog(c.Param("id")))
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}

	tenant, err := h.service.GetTenantByID(ctx, id)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to retrieve organization: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to retrieve organization").WithDetails(err.Error()))
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.NewTenantResponse(ctx, tenant),
	})
}

// UpdateTenant godoc
// @Summary      Update organization
// @Description  Cập nhật thông tin tổ chức
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        id       path      int           true  "Organization ID"
// @Param        request  body      types.Tenant  true  "Thông tin tổ chức"
// @Success      200      {object}  map[string]interface{}  "Tổ chức sau khi cập nhật"
// @Failure      400      {object}  errors.AppError         "Tham số không hợp lệ"
// @Security     Bearer
// @Router       /tenants/{id} [put]
func (h *TenantHandler) UpdateTenant(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start updating tenant")

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		logger.Errorf(ctx, "Invalid organization ID: %s", secutils.SanitizeForLog(c.Param("id")))
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}

	// Strict whitelist: only Name / Description are mutable through the
	// public PUT. Storage quota, status, business, configs, api_key and
	// every other privileged column live behind dedicated endpoints
	// (PUT /tenants/kv/:key, ...). Without this, an
	// Owner — including any user who just self-served a tenant — could
	// flip status / bump storage_quota by simply crafting an extended
	// JSON body. Pointers distinguish "field omitted" from "explicit
	// empty string" so we can leave untouched columns alone.
	var req updateTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}

	// Load the persisted tenant so any column the request omits keeps
	// its current value through the GORM `Updates(struct)` zero-skip
	// behaviour (we always pass back the full struct).
	existing, err := h.service.GetTenantByID(ctx, id)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to load organization").WithDetails(err.Error()))
		}
		return
	}

	if req.Name != nil {
		// Uniqueness and length are enforced by TenantService.UpdateTenant.
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			c.Error(errors.NewValidationError("organization name is required"))
			return
		}
		existing.Name = trimmed
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}

	logger.Infof(ctx, "Updating tenant, ID: %d, Name: %s", id, secutils.SanitizeForLog(existing.Name))

	updatedTenant, err := h.service.UpdateTenant(ctx, existing)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to update organization: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update organization").WithDetails(err.Error()))
		}
		return
	}

	logger.Infof(
		ctx,
		"Tenant updated successfully, ID: %d, Name: %s",
		updatedTenant.ID,
		secutils.SanitizeForLog(updatedTenant.Name),
	)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.NewTenantResponse(ctx, updatedTenant),
	})
}

func (h *TenantHandler) ListAPIKeys(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}
	keys, err := h.apiKeyService.ListAPIKeys(ctx, id)
	if err != nil {
		c.Error(errors.NewInternalServerError("Failed to list API keys").WithDetails(err.Error()))
		return
	}
	resp := make([]tenantAPIKeyResponse, 0, len(keys))
	for _, key := range keys {
		resp = append(resp, tenantAPIKeyForResponse(key))
	}
	c.JSON(http.StatusOK, gin.H{
		"success":     true,
		"data":        resp,
		"acting_user": h.apiKeyActingUser(ctx, id),
	})
}

// apiKeyActingUserResponse names the user every organization API key acts
// as, so the settings page can warn when that account is locked (its keys
// are then refused with ACCOUNT_DISABLED by middleware.Auth).
type apiKeyActingUserResponse struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	IsActive bool   `json:"is_active"`
}

// apiKeyActingUser mirrors the X-API-Key auth path (GetUserByTenantID: the
// earliest active admin member, else the earliest home user). Nil when there
// is none (keys then act as a synthetic system user and never lock) or the
// lookup failed (logged).
func (h *TenantHandler) apiKeyActingUser(ctx context.Context, tenantID uint64) *apiKeyActingUserResponse {
	if h.userService == nil {
		return nil
	}
	u, err := h.userService.GetUserByTenantID(ctx, tenantID)
	if err != nil {
		if !stderrors.Is(err, repository.ErrUserNotFound) {
			logger.Warnf(ctx, "[api-keys] acting user lookup failed: tenant=%d err=%v", tenantID, err)
		}
		return nil
	}
	if u == nil {
		return nil
	}
	return &apiKeyActingUserResponse{ID: u.ID, Username: u.Username, Email: u.Email, IsActive: u.IsActive}
}

func (h *TenantHandler) CreateAPIKey(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}
	var req tenantAPIKeyCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	if err := validateTenantAPIKeyRequest(ctx, h.kbService, id, req); err != nil {
		c.Error(err)
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t := time.Unix(*req.ExpiresAt, 0).UTC()
		if !t.After(time.Now().UTC()) {
			c.Error(errors.NewValidationError("expires_at_unix must be in the future"))
			return
		}
		expiresAt = &t
	}
	result, err := h.apiKeyService.CreateAPIKey(ctx, interfaces.TenantAPIKeyCreateRequest{
		TenantID:         id,
		Name:             req.Name,
		FullAccess:       req.FullAccess,
		KnowledgeBaseIDs: req.KnowledgeBaseIDs,
		Capabilities:     req.Capabilities,
		ExpiresAt:        expiresAt,
	})
	if err != nil {
		c.Error(errors.NewInternalServerError("Failed to create API key").WithDetails(err.Error()))
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"data": tenantAPIKeyCreateResponse{
			tenantAPIKeyResponse: tenantAPIKeyForResponse(result.APIKey),
			Token:                result.Token,
		},
	})
}

// UpdateAPIKey sửa phạm vi uỷ quyền và các thuộc tính cấu hình khác của API Key đơn vị đã tạo.
// Tầng router yêu cầu Owner của đơn vị hiện tại; kiểm tra trường giống endpoint tạo.
func (h *TenantHandler) UpdateAPIKey(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || tenantID == 0 {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}
	keyID, err := strconv.ParseUint(c.Param("key_id"), 10, 64)
	if err != nil || keyID == 0 {
		c.Error(errors.NewBadRequestError("Invalid API key ID"))
		return
	}
	var req tenantAPIKeyUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	if appErr := validateTenantAPIKeyRequest(ctx, h.kbService, tenantID, tenantAPIKeyCreateRequest(req)); appErr != nil {
		c.Error(appErr)
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t := time.Unix(*req.ExpiresAt, 0).UTC()
		expiresAt = &t
	}

	updated, err := h.apiKeyService.UpdateAPIKey(ctx, interfaces.TenantAPIKeyUpdateRequest{
		TenantID: tenantID, APIKeyID: keyID, Name: req.Name, FullAccess: req.FullAccess,
		KnowledgeBaseIDs: req.KnowledgeBaseIDs, Capabilities: req.Capabilities, ExpiresAt: expiresAt,
	})
	if err != nil {
		c.Error(errors.NewNotFoundError("API key not found"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": tenantAPIKeyForResponse(updated)})
}

func (h *TenantHandler) DeleteAPIKey(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}
	keyID, err := strconv.ParseUint(c.Param("key_id"), 10, 64)
	if err != nil || keyID == 0 {
		c.Error(errors.NewBadRequestError("Invalid API key ID"))
		return
	}
	if err := h.apiKeyService.RevokeAPIKey(ctx, tenantID, keyID); err != nil {
		c.Error(errors.NewNotFoundError("API key not found"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func tenantAPIKeyForResponse(key *types.TenantAPIKey) tenantAPIKeyResponse {
	if key == nil {
		return tenantAPIKeyResponse{}
	}
	return tenantAPIKeyResponse{
		ID:               key.ID,
		ScopeType:        types.NormalizeAPIKeyScopeType(key.ScopeType),
		Name:             key.Name,
		APIKey:           key.APIKey,
		FullAccess:       key.FullAccess,
		KnowledgeBaseIDs: key.KnowledgeBaseIDs,
		Capabilities:     types.NormalizeAPIKeyCapabilities(key.Capabilities),
		LastUsedAt:       key.LastUsedAt,
		ExpiresAt:        key.ExpiresAt,
		CreatedAt:        key.CreatedAt,
	}
}

func validateTenantAPIKeyRequest(
	ctx context.Context,
	kbService interfaces.KnowledgeBaseService,
	tenantID uint64,
	req tenantAPIKeyCreateRequest,
) *errors.AppError {
	if strings.TrimSpace(req.Name) == "" {
		return errors.NewValidationError("name is required")
	}
	if req.FullAccess {
		return nil
	}
	caps := types.NormalizeAPIKeyCapabilities(types.StringArray(req.Capabilities))
	if len(caps) == 0 {
		return errors.NewValidationError("capabilities are required for scoped API keys")
	}
	for _, cap := range req.Capabilities {
		if strings.TrimSpace(cap) == "" {
			continue
		}
		normalized := types.NormalizeAPIKeyCapability(types.APIKeyCapability(cap))
		if normalized == "" {
			return errors.NewValidationError("capabilities contains an unknown capability")
		}
		// system_* capabilities are platform-control-plane grants; the route
		// gate would still deny a tenant-scoped key (PlatformOnly), but
		// storing an unusable grant only misleads operators.
		if strings.HasPrefix(string(normalized), "system_") {
			return errors.NewValidationError("system_* capabilities require a platform API key")
		}
		// federation serves the platform public KBs and legal catalogue to
		// peer servers; the federation routes refuse any other organization.
		if normalized == types.APIKeyCapabilityFederation && tenantID != types.PlatformTenantID {
			return errors.NewValidationError("the federation capability requires the platform organization")
		}
	}
	if types.FederationCapabilityMixed(caps) {
		return errors.NewValidationError("the federation capability cannot be combined with other capabilities")
	}
	return validateTenantAPIKeyKnowledgeBaseIDs(ctx, kbService, tenantID, req.KnowledgeBaseIDs)
}

// validateTenantAPIKeyKnowledgeBaseIDs kiểm tra các kho tri thức trong allow-list thực sự tồn tại và thuộc đơn vị đích.
// Đầu vào là ngữ cảnh yêu cầu, service kho tri thức, ID đơn vị và các ID cần uỷ quyền; thành công không trả gì, thất bại trả lỗi ứng dụng có thể phản hồi trực tiếp.
func validateTenantAPIKeyKnowledgeBaseIDs(
	ctx context.Context,
	kbService interfaces.KnowledgeBaseService,
	tenantID uint64,
	knowledgeBaseIDs []string,
) *errors.AppError {
	if len(knowledgeBaseIDs) == 0 {
		return nil
	}
	return validateTenantAPIKeyKnowledgeBaseIDsWithLookup(
		ctx, tenantID, knowledgeBaseIDs, kbService.GetKnowledgeBaseByID,
	)
}

// validateTenantAPIKeyKnowledgeBaseIDsWithLookup tách kiểm tra quyền sở hữu khỏi giao diện service kho tri thức lớn để dễ viết test biên.
// lookup nhận ID kho tri thức và trả về kho tri thức thật; hàm trả nil hoặc lỗi kiểm tra có thể phản hồi trực tiếp.
func validateTenantAPIKeyKnowledgeBaseIDsWithLookup(
	ctx context.Context,
	tenantID uint64,
	knowledgeBaseIDs []string,
	lookup func(context.Context, string) (*types.KnowledgeBase, error),
) *errors.AppError {
	for _, kbID := range knowledgeBaseIDs {
		kbID = strings.TrimSpace(kbID)
		if kbID == "" {
			continue
		}
		kb, err := lookup(ctx, kbID)
		if err != nil || kb == nil {
			return errors.NewValidationError("knowledge_base_ids contains an unknown knowledge base")
		}
		if kb.TenantID != tenantID {
			return errors.NewForbiddenError("knowledge_base_ids contains a knowledge base outside this organization")
		}
	}
	return nil
}

func apiPrincipalConfigForResponse(cfg *types.APIPrincipalConfig) apiPrincipalConfigResponse {
	if cfg == nil {
		cfg = &types.APIPrincipalConfig{}
	}
	mode := cfg.Mode
	if mode == "" {
		mode = types.APIPrincipalModeTenant
	}
	return apiPrincipalConfigResponse{
		Mode:                  mode,
		DirectHeaderName:      defaultAPIPrincipalDirectHeader,
		SignedTokenHeaderName: defaultAPIPrincipalTokenHeader,
		RequireDirectHeader:   cfg.RequireDirectHeader,
		HasHMACSecret:         strings.TrimSpace(cfg.HMACSecret) != "",
	}
}

// GetAPIPrincipalConfig godoc
// @Summary      Lấy cấu hình định danh người dùng cho API Key của tổ chức
// @Description  Trả về cấu hình cách yêu cầu X-API-Key được ánh xạ thành Principal cuối (Owner)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        id   path      int  true  "Organization ID"
// @Success      200  {object}  map[string]interface{}  "API principal Configuration "
// @Failure      400  {object}  errors.AppError         "Tham số không hợp lệ"
// @Failure      403  {object}  errors.AppError         "Không có quyền"
// @Security     Bearer
// @Router       /tenants/{id}/api-principal-config [get]
func (h *TenantHandler) GetAPIPrincipalConfig(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}
	tenant, err := h.service.GetTenantByID(ctx, id)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			c.Error(errors.NewInternalServerError("Failed to load organization").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    apiPrincipalConfigForResponse(tenant.APIPrincipalConfig),
	})
}

// UpdateAPIPrincipalConfig godoc
// @Summary      Cập nhật cấu hình định danh người dùng cho API Key của tổ chức
// @Description  Cấu hình cách yêu cầu X-API-Key được ánh xạ thành Principal cuối (Owner)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        id       path      int                           true  "Organization ID"
// @Param        request  body      handler.apiPrincipalConfigRequest  true  "API principal Configuration "
// @Success      200      {object}  map[string]interface{}        "Cấu hình sau khi cập nhật"
// @Failure      400      {object}  errors.AppError               "Tham số không hợp lệ"
// @Failure      403      {object}  errors.AppError               "Không có quyền"
// @Security     Bearer
// @Router       /tenants/{id}/api-principal-config [put]
func (h *TenantHandler) UpdateAPIPrincipalConfig(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}
	var req apiPrincipalConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	if req.Mode == "" {
		req.Mode = types.APIPrincipalModeTenant
	}
	switch req.Mode {
	case types.APIPrincipalModeTenant, types.APIPrincipalModeDirect, types.APIPrincipalModeSignedToken:
	default:
		c.Error(errors.NewValidationError("mode must be tenant, direct_header, or signed_token"))
		return
	}

	tenant, err := h.service.GetTenantByID(ctx, id)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			c.Error(errors.NewInternalServerError("Failed to load organization").WithDetails(err.Error()))
		}
		return
	}

	existingSecret := ""
	if tenant.APIPrincipalConfig != nil {
		existingSecret = tenant.APIPrincipalConfig.HMACSecret
	}
	hmacSecret := existingSecret
	if req.HMACSecret != nil {
		provided := strings.TrimSpace(*req.HMACSecret)
		// GET no longer discloses the plaintext secret, so a client that
		// edits the config re-submits the redaction placeholder to mean
		// "keep the existing secret". Treat it as a no-op instead of
		// overwriting the real secret with "***".
		if provided != apiPrincipalSecretRedacted {
			hmacSecret = provided
		}
	}
	cfg := &types.APIPrincipalConfig{
		Mode:                  req.Mode,
		DirectHeaderName:      defaultAPIPrincipalDirectHeader,
		SignedTokenHeaderName: defaultAPIPrincipalTokenHeader,
		RequireDirectHeader:   req.RequireDirectHeader,
		HMACSecret:            hmacSecret,
	}
	if cfg.Mode == types.APIPrincipalModeSignedToken && strings.TrimSpace(cfg.HMACSecret) == "" {
		c.Error(errors.NewValidationError("hmac_secret is required for signed_token mode"))
		return
	}
	tenant.APIPrincipalConfig = cfg

	updatedTenant, err := h.service.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			c.Error(errors.NewInternalServerError("Failed to update API principal config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    apiPrincipalConfigForResponse(updatedTenant.APIPrincipalConfig),
	})
}

// CreateAPIPrincipalTestToken godoc
// @Summary      Sinh JWT thử nghiệm cho API Playground
// @Description  Dùng khoá HMAC đã lưu của tổ chức để ký JWT ngắn hạn cho người dùng bên ngoài (Owner)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        id       path      int                                  true  "Organization ID"
// @Param        request  body      handler.apiPrincipalTestTokenRequest true  "Tham số token thử nghiệm"
// @Success      200      {object}  map[string]interface{}               "JWT ngắn hạn"
// @Failure      400      {object}  errors.AppError                      "Tham số không hợp lệ"
// @Failure      403      {object}  errors.AppError                      "Không có quyền"
// @Security     Bearer
// @Router       /tenants/{id}/api-principal-test-token [post]
func (h *TenantHandler) CreateAPIPrincipalTestToken(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}

	var req apiPrincipalTestTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}

	externalUserID := strings.TrimSpace(req.ExternalUserID)
	if err := validateAPIPrincipalExternalUserID(externalUserID); err != nil {
		c.Error(errors.NewValidationError("external_user_id is invalid").WithDetails(err.Error()))
		return
	}

	tenant, err := h.service.GetTenantByID(ctx, id)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			c.Error(errors.NewInternalServerError("Failed to load organization").WithDetails(err.Error()))
		}
		return
	}

	cfg := tenant.APIPrincipalConfig
	if cfg == nil || cfg.Mode != types.APIPrincipalModeSignedToken {
		c.Error(errors.NewValidationError("signed_token mode is required"))
		return
	}
	secret := strings.TrimSpace(cfg.HMACSecret)
	if secret == "" {
		c.Error(errors.NewValidationError("hmac_secret is required for signed_token mode"))
		return
	}

	ttl := defaultAPIPrincipalTestTokenTTL
	if req.ExpiresInSeconds > 0 {
		ttl = time.Duration(req.ExpiresInSeconds) * time.Second
	}
	if ttl <= 0 || ttl > maxAPIPrincipalTestTokenTTL {
		c.Error(errors.NewValidationError("expires_in_seconds must be between 1 and 3600"))
		return
	}

	now := time.Now()
	expiresAt := now.Add(ttl)
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":       externalUserID,
		"tenant_id": strconv.FormatUint(id, 10),
		"aud":       "weknora",
		"iat":       now.Unix(),
		"exp":       expiresAt.Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		c.Error(errors.NewInternalServerError("Failed to create API principal test token").WithDetails(err.Error()))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": apiPrincipalTestTokenResponse{
			Token:            token,
			HeaderName:       defaultAPIPrincipalTokenHeader,
			ExpiresInSeconds: int(ttl.Seconds()),
			ExpiresAtUnix:    expiresAt.Unix(),
			ExternalUserID:   externalUserID,
		},
	})
}

func validateAPIPrincipalExternalUserID(id string) error {
	if id == "" {
		return errors.NewValidationError("external_user_id is required")
	}
	if len(id) > maxAPIPrincipalExternalUserIDLen {
		return errors.NewValidationError("external_user_id is too long")
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return errors.NewValidationError("external_user_id contains invalid characters")
		}
	}
	return nil
}

// DeleteTenant godoc
// @Summary      Delete organization
// @Description  Xoá tổ chức chỉ định
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        id   path      int  true  "Organization ID"
// @Success      200  {object}  map[string]interface{}  "Xoá thành công"
// @Failure      400  {object}  errors.AppError         "Tham số không hợp lệ"
// @Security     Bearer
// @Router       /tenants/{id} [delete]
func (h *TenantHandler) DeleteTenant(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start deleting tenant")

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		logger.Errorf(ctx, "Invalid organization ID: %s", secutils.SanitizeForLog(c.Param("id")))
		c.Error(errors.NewBadRequestError("Invalid organization ID"))
		return
	}

	logger.Infof(ctx, "Deleting tenant, ID: %d", id)

	if err := h.service.DeleteTenant(ctx, id); err != nil {
		// A data-scope dependency blocks the delete transactionally:
		// surface the blocking KB ID so operators know what to move
		// or delete first.
		var depErr *repository.TenantKBDependencyError
		if stderrors.As(err, &depErr) {
			logger.Warnf(ctx, "Organization deletion blocked by knowledge base %s, ID: %d",
				secutils.SanitizeForLog(depErr.KnowledgeBaseID), id)
			c.Error(errors.NewConflictError(
				fmt.Sprintf("Organization cannot be deleted while knowledge base %q still uses it", depErr.KnowledgeBaseID),
			).WithDetails(fmt.Sprintf("knowledge_base_id=%s", depErr.KnowledgeBaseID)))
			return
		}
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to delete organization: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to delete organization").WithDetails(err.Error()))
		}
		return
	}

	logger.Infof(ctx, "Organization deleted successfully, ID: %d", id)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Organization deleted successfully",
	})
}

// ListTenants godoc
// @Summary      Lấy danh sách tổ chức
// @Description  Lấy danh sách tổ chức người dùng hiện tại truy cập được
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Organization list"
// @Failure      500  {object}  errors.AppError         "Lỗi hệ thống"
// @Security     Bearer
// @Router       /tenants [get]
func (h *TenantHandler) ListTenants(c *gin.Context) {
	ctx := c.Request.Context()

	tenant, ok := ctx.Value(types.TenantInfoContextKey).(*types.Tenant)
	if !ok || tenant == nil {
		c.Error(errors.NewUnauthorizedError("Authentication required"))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items": []*dto.TenantResponse{dto.NewTenantResponse(ctx, tenant)},
		},
	})
}

// ListAllTenants godoc
// @Summary      Lấy danh sách tất cả tổ chức
// @Description  Lấy tất cả tổ chức trong hệ thống (cần quyền truy cập liên tổ chức)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Danh sách tất cả tổ chức"
// @Failure      403  {object}  errors.AppError         "Không có quyền"
// @Security     Bearer
// @Router       /tenants/all [get]
func (h *TenantHandler) ListAllTenants(c *gin.Context) {
	ctx := c.Request.Context()

	// Cross-tenant gating (platform SuperAdmin or platform API key) is
	// enforced at the route layer via middleware.RequireCrossTenantAccess
	// (router.go). The handler stays focused on listing.
	tenants, err := h.service.ListAllTenants(ctx)
	if err != nil {
		// Check if this is an application-specific error
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to retrieve all organizations list: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to retrieve all organizations list").WithDetails(err.Error()))
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items": dto.NewTenantResponsesCrossTenant(tenants),
		},
	})
}

// SearchTenants godoc
// @Summary      Tìm kiếm tổ chức
// @Description  Tìm kiếm tổ chức theo trang (cần quyền truy cập liên tổ chức)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        keyword    query     string  false  "Từ khoá tìm kiếm"
// @Param        tenant_id  query     int     false  "Lọc theo ID tổ chức"
// @Param        page       query     int     false  "Số trang"  default(1)
// @Param        page_size  query     int     false  "Số mục mỗi trang"  default(20)
// @Success      200        {object}  map[string]interface{}  "Kết quả tìm kiếm"
// @Failure      403        {object}  errors.AppError         "Không có quyền"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /tenants/search [get]
func (h *TenantHandler) SearchTenants(c *gin.Context) {
	ctx := c.Request.Context()

	// Cross-tenant gating is enforced at the route layer via
	// middleware.RequireCrossTenantAccess (router.go); the handler only
	// parses query params and delegates to the service.

	// Parse query parameters
	keyword := c.Query("keyword")
	tenantIDStr := c.Query("tenant_id")
	pageStr := c.DefaultQuery("page", "1")
	pageSizeStr := c.DefaultQuery("page_size", "20")

	var tenantID uint64
	if tenantIDStr != "" {
		parsedID, err := strconv.ParseUint(tenantIDStr, 10, 64)
		if err == nil {
			tenantID = parsedID
		}
	}

	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 {
		page = 1
	}

	pageSize, err := strconv.Atoi(pageSizeStr)
	if err != nil || pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100 // Limit max page size
	}

	tenants, total, err := h.service.SearchTenants(ctx, keyword, tenantID, page, pageSize)
	if err != nil {
		// Check if this is an application-specific error
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to search organizations: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to search organizations").WithDetails(err.Error()))
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items":     dto.NewTenantResponsesCrossTenant(tenants),
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		},
	})
}

// GetTenantKV godoc
// @Summary      Lấy cấu hình KV của tổ chức
// @Description  Lấy cấu hình KV cấp tổ chức (hỗ trợ web-search-config, prompt-templates, parser-engine-config, storage-engine-config, chat-history-config, retrieval-config)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        key  path      string  true  "Tên khoá cấu hình"
// @Success      200  {object}  map[string]interface{}  "Giá trị cấu hình"
// @Failure      400  {object}  errors.AppError         "Khoá không được hỗ trợ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /tenants/kv/{key} [get]
func (h *TenantHandler) GetTenantKV(c *gin.Context) {
	ctx := c.Request.Context()
	key := secutils.SanitizeForLog(c.Param("key"))

	switch key {
	case "web-search-config", "parser-engine-config", "storage-engine-config":
		if !dto.CanViewIntegrationSecrets(ctx) {
			c.Error(errors.NewForbiddenError("integration configuration requires admin access"))
			return
		}
	}

	switch key {
	case "web-search-config":
		h.GetTenantWebSearchConfig(c)
		return
	case "prompt-templates":
		h.GetPromptTemplates(c)
		return
	case "parser-engine-config":
		h.GetTenantParserEngineConfig(c)
		return
	case "storage-engine-config":
		h.GetTenantStorageEngineConfig(c)
		return
	case "chat-history-config":
		h.GetTenantChatHistoryConfig(c)
		return
	case "retrieval-config":
		h.GetTenantRetrievalConfig(c)
		return
	case "memory-config":
		h.GetTenantMemoryConfig(c)
		return
	default:
		logger.Info(ctx, "KV key not supported", "key", key)
		c.Error(errors.NewBadRequestError("unsupported key"))
		return
	}
}

// UpdateTenantKV godoc
// @Summary      Update organization KV configuration
// @Description  Cập nhật cấu hình KV cấp tổ chức (hỗ trợ web-search-config, parser-engine-config, storage-engine-config, chat-history-config, retrieval-config)
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Param        key      path      string  true  "Tên khoá cấu hình"
// @Param        request  body      object  true  "Giá trị cấu hình"
// @Success      200      {object}  map[string]interface{}  "Cập nhật thành công"
// @Failure      400      {object}  errors.AppError         "Khoá không được hỗ trợ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /tenants/kv/{key} [put]
func (h *TenantHandler) UpdateTenantKV(c *gin.Context) {
	ctx := c.Request.Context()
	key := secutils.SanitizeForLog(c.Param("key"))

	switch key {
	case "parser-engine-config":
		// Parser engines are provider infrastructure (endpoints, API
		// keys, model parameters) — same authority axis as the model
		// catalog: system admins and platform keys only.
		if !canManagePlatformConfig(ctx) {
			c.Error(errors.NewForbiddenError("parser engine configuration requires system administrator access"))
			return
		}
	case "web-search-config", "storage-engine-config":
		if !dto.CanViewIntegrationSecrets(ctx) {
			c.Error(errors.NewForbiddenError("integration configuration requires admin access"))
			return
		}
	}

	switch key {
	case "web-search-config":
		h.updateTenantWebSearchConfigInternal(c)
		return
	case "parser-engine-config":
		h.updateTenantParserEngineConfigInternal(c)
		return
	case "storage-engine-config":
		h.updateTenantStorageEngineConfigInternal(c)
		return
	case "chat-history-config":
		h.updateTenantChatHistoryConfigInternal(c)
		return
	case "retrieval-config":
		h.updateTenantRetrievalConfigInternal(c)
		return
	case "memory-config":
		h.updateTenantMemoryConfigInternal(c)
		return
	default:
		logger.Info(ctx, "KV key not supported", "key", key)
		c.Error(errors.NewBadRequestError("unsupported key"))
		return
	}
}

// canManagePlatformConfig reports whether the caller may change
// configuration: parser/provider engines, knowledge-base models and parse
// settings, and every other setting tenants inherit from the platform. It
// mirrors the model-catalog authority axis: system admins on JWT, or
// platform API keys carrying system_models_manage. Tenant roles —
// including Admin — never qualify.
func canManagePlatformConfig(ctx context.Context) bool {
	if scope, ok := types.TenantAPIKeyScopeFromContext(ctx); ok {
		return scope.IsPlatform() && scope.HasCapability(types.APIKeyCapabilitySystemModelsManage)
	}
	return types.IsSystemAdminFromContext(ctx)
}

// updateTenantWebSearchConfigInternal updates tenant's web search config
func (h *TenantHandler) updateTenantWebSearchConfigInternal(c *gin.Context) {
	ctx := c.Request.Context()

	// Bind directly into the strong typed struct
	var cfg types.WebSearchConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}

	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}

	cfg = *types.MergeWebSearchConfigForUpdate(&cfg, tenant.WebSearchConfig)

	// Validate configuration
	if cfg.MaxResults < 1 || cfg.MaxResults > 50 {
		c.Error(errors.NewBadRequestError("max_results must be between 1 and 50"))
		return
	}

	tenant.WebSearchConfig = &cfg
	updatedTenant, err := h.service.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			logger.Error(ctx, "Failed to update organization: application error", appErr)
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update organization web search config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    types.WebSearchConfigForResponse(updatedTenant.WebSearchConfig, true),
		"message": "Web search configuration updated successfully",
	})
}

// GetTenantWebSearchConfig godoc
// @Summary      Lấy cấu hình tìm kiếm web của tổ chức
// @Description  Lấy cấu hình tìm kiếm web của tổ chức
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Cấu hình tìm kiếm web"
// @Failure      400  {object}  errors.AppError         "Tham số không hợp lệ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /tenants/kv/web-search-config [get]
func (h *TenantHandler) GetTenantWebSearchConfig(c *gin.Context) {
	ctx := c.Request.Context()
	logger.Info(ctx, "Start getting tenant web search config")
	// Get tenant
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}

	logger.Infof(ctx, "Tenant web search config retrieved successfully, Tenant ID: %d", tenant.ID)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    types.WebSearchConfigForResponse(tenant.WebSearchConfig, true),
	})
}

// GetTenantParserEngineConfig returns the tenant's parser engine config (OCR endpoint, API key, etc.).
func (h *TenantHandler) GetTenantParserEngineConfig(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	data := types.ParserEngineConfigForResponse(tenant.ParserEngineConfig, true)
	if data == nil {
		data = &types.ParserEngineConfig{}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

// updateTenantParserEngineConfigInternal updates the tenant's parser engine config.
func (h *TenantHandler) updateTenantParserEngineConfigInternal(c *gin.Context) {
	ctx := c.Request.Context()
	var cfg types.ParserEngineConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	merged := types.MergeParserEngineConfigForUpdate(&cfg, tenant.ParserEngineConfig)
	if err := validateParserEngineOutboundURLs(merged); err != nil {
		c.Error(errors.NewValidationError(err.Error()))
		return
	}
	tenant.ParserEngineConfig = merged
	updatedTenant, err := h.service.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update organization parser engine config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    types.ParserEngineConfigForResponse(updatedTenant.ParserEngineConfig, true),
		"message": "đã cập nhật cấu hình engine phân tích tài liệu",
	})
}

// GetTenantStorageEngineConfig returns the tenant's storage engine config (Local, MinIO, COS parameters).
func (h *TenantHandler) GetTenantStorageEngineConfig(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	data := types.StorageEngineConfigForResponse(tenant.StorageEngineConfig, true)
	if data == nil {
		data = &types.StorageEngineConfig{}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

// updateTenantStorageEngineConfigInternal updates the tenant's storage engine config.
func (h *TenantHandler) updateTenantStorageEngineConfigInternal(c *gin.Context) {
	ctx := c.Request.Context()
	var cfg types.StorageEngineConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.DefaultProvider))
	if provider == "" {
		provider = firstAllowedStorageProvider()
	}
	if provider == "" {
		c.Error(errors.NewBadRequestError("No storage provider is allowed by STORAGE_ALLOW_LIST"))
		return
	}
	if !isStorageProviderAllowed(provider) {
		c.Error(errors.NewBadRequestError("Storage provider is not allowed by STORAGE_ALLOW_LIST"))
		return
	}
	cfg.DefaultProvider = provider
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	merged := types.MergeStorageEngineConfigForUpdate(&cfg, tenant.StorageEngineConfig)
	tenant.StorageEngineConfig = merged
	updatedTenant, err := h.service.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update organization storage engine config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    types.StorageEngineConfigForResponse(updatedTenant.StorageEngineConfig, true),
		"message": "đã cập nhật cấu hình engine lưu trữ",
	})
}

// GetPromptTemplates godoc
// @Summary      Lấy mẫu prompt
// @Description  Lấy danh sách mẫu prompt cấu hình trong hệ thống
// @Tags         Tổ chức
// @Accept       json
// @Produce      json
// @Success      200  {object}  map[string]interface{}  "Prompt templateConfiguration "
// @Failure      400  {object}  errors.AppError         "Tham số không hợp lệ"
// @Security     Bearer
// @Security     ApiKeyAuth
// @Router       /tenants/kv/prompt-templates [get]
func (h *TenantHandler) GetPromptTemplates(c *gin.Context) {
	// Return prompt templates from config.yaml
	templates := h.config.PromptTemplates
	if templates == nil {
		templates = &config.PromptTemplatesConfig{}
	}

	// Determine user language from context (set by Language middleware)
	lang := types.LanguageFromContextOrDefault(c.Request.Context())

	// Build a localized copy so the original config is never mutated
	localized := &config.PromptTemplatesConfig{
		SystemPrompt:          config.LocalizeTemplates(templates.SystemPrompt, lang),
		ContextTemplate:       config.LocalizeTemplates(templates.ContextTemplate, lang),
		Rewrite:               config.LocalizeTemplates(templates.Rewrite, lang),
		Fallback:              config.LocalizeTemplates(templates.Fallback, lang),
		GenerateSessionTitle:  templates.GenerateSessionTitle,
		GenerateSummary:       templates.GenerateSummary,
		GenerateKBDescription: templates.GenerateKBDescription,
		KeywordsExtraction:    templates.KeywordsExtraction,
		AgentSystemPrompt:     config.LocalizeTemplates(templates.AgentSystemPrompt, lang),
		IntentPrompts:         config.LocalizeTemplates(templates.IntentPrompts, lang),
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    localized,
	})
}

// GetTenantChatHistoryConfig returns the tenant's chat history KB configuration.
func (h *TenantHandler) GetTenantChatHistoryConfig(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	data := tenant.ChatHistoryConfig
	// The switch and the model come from the configuration profile; the
	// workspace row only records its own knowledge base.
	if tenant.ConfigProfileID != nil {
		if profile, err := h.service.GetTenantByID(ctx, *tenant.ConfigProfileID); err == nil &&
			profile != nil && profile.ChatHistoryConfig != nil {
			merged := *profile.ChatHistoryConfig
			merged.KnowledgeBaseID = ""
			if own := tenant.ChatHistoryConfig; own != nil && own.EmbeddingModelID == merged.EmbeddingModelID {
				merged.KnowledgeBaseID = own.KnowledgeBaseID
			}
			data = &merged
		}
	}
	if data == nil {
		data = &types.ChatHistoryConfig{}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

// updateTenantChatHistoryConfigInternal updates the tenant's chat history KB configuration.
// When enabled with an embedding model and no KB exists yet, it auto-creates a hidden KB.
func (h *TenantHandler) updateTenantChatHistoryConfigInternal(c *gin.Context) {
	ctx := c.Request.Context()

	// The frontend sends: enabled, embedding_model_id
	// knowledge_base_id is managed internally.
	var req types.ChatHistoryConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}

	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}

	// Reject non-UUID refs (e.g. a model name) — the indexing job resolves
	// this id via GetModelByID and would fail silently for every message.
	if err := h.validateConfigModelID(ctx, "embedding_model_id", req.EmbeddingModelID, types.ModelTypeEmbedding); err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	// On a configuration profile the setting is only the switch and the
	// model. Each workspace creates its own hidden knowledge base the first
	// time it indexes a message (messageService.chatHistoryBinding).
	if tenant.IsConfigProfile() {
		tenant.ChatHistoryConfig = &types.ChatHistoryConfig{
			Enabled:          req.Enabled,
			EmbeddingModelID: req.EmbeddingModelID,
		}
		if _, err := h.service.UpdateTenant(ctx, tenant); err != nil {
			if appErr, ok := errors.IsAppError(err); ok {
				c.Error(appErr)
			} else {
				logger.ErrorWithFields(ctx, err, nil)
				c.Error(errors.NewInternalServerError("Failed to update chat history config").WithDetails(err.Error()))
			}
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data":    tenant.ChatHistoryConfig,
			"message": "Chat history configuration updated successfully",
		})
		return
	}

	existing := tenant.ChatHistoryConfig

	// Build the new config, preserving the internally-managed knowledge_base_id
	cfg := &types.ChatHistoryConfig{
		Enabled:          req.Enabled,
		EmbeddingModelID: req.EmbeddingModelID,
		KnowledgeBaseID:  "", // will be set below
	}

	// Carry over existing KB ID if the embedding model hasn't changed
	if existing != nil && existing.KnowledgeBaseID != "" {
		if existing.EmbeddingModelID == req.EmbeddingModelID {
			cfg.KnowledgeBaseID = existing.KnowledgeBaseID
		} else {
			// Embedding model changed — the old KB is incompatible.
			// We'll create a new one below. The old KB remains but is orphaned (can be cleaned up later).
			logger.Infof(ctx, "Embedding model changed from %s to %s, will create new chat history KB", existing.EmbeddingModelID, req.EmbeddingModelID)
		}
	}

	// Auto-create hidden KB if enabled + model set + no KB yet
	if cfg.Enabled && cfg.EmbeddingModelID != "" && cfg.KnowledgeBaseID == "" {
		kb := &types.KnowledgeBase{
			Name:             "__chat_history__",
			Type:             types.KnowledgeBaseTypeDocument,
			IsTemporary:      true,
			Description:      "Auto-managed knowledge base for chat history message indexing",
			EmbeddingModelID: cfg.EmbeddingModelID,
		}
		createdKB, err := h.kbService.CreateKnowledgeBase(ctx, kb)
		if err != nil {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to create chat history knowledge base").WithDetails(err.Error()))
			return
		}
		cfg.KnowledgeBaseID = createdKB.ID
		logger.Infof(ctx, "Auto-created chat history KB: id=%s, embedding_model=%s", createdKB.ID, cfg.EmbeddingModelID)
	}

	tenant.ChatHistoryConfig = cfg
	updatedTenant, err := h.service.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update chat history config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    updatedTenant.ChatHistoryConfig,
		"message": "Chat history configuration updated successfully",
	})
}

// GetTenantRetrievalConfig returns the tenant's global retrieval configuration.
func (h *TenantHandler) GetTenantRetrievalConfig(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	data := tenant.RetrievalConfig
	if data == nil {
		data = &types.RetrievalConfig{}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

// updateTenantRetrievalConfigInternal updates the tenant's global retrieval configuration.
func (h *TenantHandler) updateTenantRetrievalConfigInternal(c *gin.Context) {
	ctx := c.Request.Context()

	var cfg types.RetrievalConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}

	// Validate thresholds
	if cfg.VectorThreshold < 0 || cfg.VectorThreshold > 1 {
		c.Error(errors.NewBadRequestError("vector_threshold must be between 0 and 1"))
		return
	}
	if cfg.KeywordThreshold < 0 || cfg.KeywordThreshold > 1 {
		c.Error(errors.NewBadRequestError("keyword_threshold must be between 0 and 1"))
		return
	}
	if cfg.RerankThreshold < -10 || cfg.RerankThreshold > 10 {
		c.Error(errors.NewBadRequestError("rerank_threshold must be between -10 and 10"))
		return
	}
	if cfg.EmbeddingTopK < 0 || cfg.EmbeddingTopK > 200 {
		c.Error(errors.NewBadRequestError("embedding_top_k must be between 0 and 200"))
		return
	}
	if cfg.RerankTopK < 0 || cfg.RerankTopK > 200 {
		c.Error(errors.NewBadRequestError("rerank_top_k must be between 0 and 200"))
		return
	}

	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}

	tenant.RetrievalConfig = &cfg
	updatedTenant, err := h.service.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update retrieval config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    updatedTenant.RetrievalConfig,
		"message": "Retrieval configuration updated successfully",
	})
}

// GetTenantMemoryConfig returns the workspace long-term memory configuration.
func (h *TenantHandler) GetTenantMemoryConfig(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}
	data := h.platformMemoryConfig(ctx)
	if data == nil {
		data = tenant.MemoryConfig
	}
	if data == nil {
		// Unset means the product default: memory is on everywhere.
		// An explicit SuperAdmin save — including enabled=false — wins.
		data = types.DefaultMemoryConfig()
	}
	data.Normalize()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}

// updateTenantMemoryConfigInternal updates the platform-wide memory configuration.
func (h *TenantHandler) updateTenantMemoryConfigInternal(c *gin.Context) {
	ctx := c.Request.Context()

	var cfg types.MemoryConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	if cfg.WriteMode != "" &&
		cfg.WriteMode != types.MemoryWriteExplicitOnly &&
		cfg.WriteMode != types.MemoryWriteAuto {
		c.Error(errors.NewBadRequestError("write_mode must be explicit_only or auto"))
		return
	}
	if cfg.MaxItems < 0 || cfg.MaxItems > 2000 {
		c.Error(errors.NewBadRequestError("max_items must be between 0 and 2000"))
		return
	}
	if cfg.ExtractDelaySeconds < 0 || cfg.ExtractDelaySeconds > types.MaxMemoryExtractDelaySeconds {
		c.Error(errors.NewBadRequestError(fmt.Sprintf(
			"extract_delay_seconds must be between 0 and %d", types.MaxMemoryExtractDelaySeconds)))
		return
	}
	if cfg.ExtractMinIntervalSeconds < 0 ||
		cfg.ExtractMinIntervalSeconds > types.MaxMemoryExtractMinIntervalSeconds {
		c.Error(errors.NewBadRequestError(fmt.Sprintf(
			"extract_min_interval_seconds must be between 0 and %d",
			types.MaxMemoryExtractMinIntervalSeconds)))
		return
	}
	if len(cfg.EmbeddingModelID) > 64 {
		c.Error(errors.NewBadRequestError("embedding_model_id is too long"))
		return
	}
	if cfg.InterestThreshold < 0 || cfg.InterestThreshold > types.MaxMemoryInterestThreshold {
		c.Error(errors.NewBadRequestError(fmt.Sprintf(
			"interest_threshold must be between 1 and %d", types.MaxMemoryInterestThreshold)))
		return
	}
	if len([]rune(cfg.ExtractInstructions)) > types.MaxMemoryExtractInstructionsRunes {
		c.Error(errors.NewBadRequestError(fmt.Sprintf(
			"extract_instructions must be at most %d characters",
			types.MaxMemoryExtractInstructionsRunes)))
		return
	}
	cfg.Normalize()

	tenant, _ := types.TenantInfoFromContext(ctx)
	if tenant == nil {
		logger.Error(ctx, "Organization is empty")
		c.Error(errors.NewBadRequestError("Organization is empty"))
		return
	}

	// Same guard as chat history config: names/stale ids would fail silently
	// in the background extraction and vector-recall jobs.
	if err := h.validateConfigModelID(ctx, "extract_model_id", cfg.ExtractModelID, ""); err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	if strings.EqualFold(cfg.GateModelID, types.MemoryGateModelOff) {
		cfg.GateModelID = types.MemoryGateModelOff
	} else {
		if err := h.validateConfigModelID(ctx, "gate_model_id", cfg.GateModelID, ""); err != nil {
			c.Error(errors.NewBadRequestError(err.Error()))
			return
		}
	}
	if err := h.validateConfigModelID(ctx, "embedding_model_id", cfg.EmbeddingModelID, types.ModelTypeEmbedding); err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	// Memory is a platform setting: the save lands in system_settings and
	// every workspace inherits it (the route is SystemAdmin-only).
	if h.systemSettingSvc == nil {
		c.Error(errors.NewInternalServerError("System settings are unavailable"))
		return
	}
	var doc map[string]any
	encoded, _ := json.Marshal(cfg)
	_ = json.Unmarshal(encoded, &doc)
	if _, err := h.systemSettingSvc.Update(ctx, types.MemoryConfigSettingKey, doc); err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
		} else {
			logger.ErrorWithFields(ctx, err, nil)
			c.Error(errors.NewInternalServerError("Failed to update memory config").WithDetails(err.Error()))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    &cfg,
		"message": "Memory configuration updated successfully",
	})
}

// platformMemoryConfig returns the SuperAdmin's platform-wide memory
// configuration, or nil when none has been saved yet.
func (h *TenantHandler) platformMemoryConfig(ctx context.Context) *types.MemoryConfig {
	if h.systemSettingSvc == nil {
		return nil
	}
	raw, found := h.systemSettingSvc.GetJSON(ctx, types.MemoryConfigSettingKey)
	if !found || len(raw) == 0 {
		return nil
	}
	cfg, err := types.ParseMemoryConfig(raw)
	if err != nil {
		logger.Warnf(ctx, "[memory] cannot decode %s: %v", types.MemoryConfigSettingKey, err)
		return nil
	}
	return cfg
}

// validateConfigModelID resolves a *_model_id config field against the models
// table so a UI or API caller cannot persist a model name or stale id that the
// background jobs would then fail to resolve. Empty ids are allowed (field
// unset); wantType empty skips the type check. GetModelByID also enforces
// tenant scope and rejects non-active models.
func (h *TenantHandler) validateConfigModelID(ctx context.Context, field, id string, wantType types.ModelType) error {
	if id == "" {
		return nil
	}
	m, err := h.modelService.GetModelByID(ctx, id)
	if err != nil || m == nil {
		return fmt.Errorf("%s: model %q not found", field, id)
	}
	if wantType != "" && m.Type != wantType {
		return fmt.Errorf("%s: model %q has type %q, expected %q", field, id, m.Type, wantType)
	}
	return nil
}

func validateParserEngineOutboundURLs(cfg *types.ParserEngineConfig) error {
	if cfg == nil {
		return nil
	}
	if endpoint := strings.TrimSpace(cfg.PaddleOCRVLEndpoint); endpoint != "" {
		if err := secutils.ValidateURLForSSRF(endpoint); err != nil {
			return fmt.Errorf("paddleocr_vl_endpoint failed SSRF validation: %v", err)
		}
	}
	return nil
}

// TenantDirectoryEntry is the public face of a workspace in the directory:
// enough to pick a unit when sharing a knowledge base, nothing more.
type TenantDirectoryEntry struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
}

// ListTenantDirectory godoc
// @Summary      List organization names
// @Description  Every organization's id and name, for choosing which organization to share a knowledge base with. Human callers only.
// @Tags         Tổ chức
// @Produce      json
// @Success      200  {object}  map[string]interface{}
// @Security     Bearer
// @Router       /tenants/directory [get]
func (h *TenantHandler) ListTenantDirectory(c *gin.Context) {
	ctx := c.Request.Context()
	if !access.IsAuthenticatedHuman(ctx, types.CallerFromContext(ctx)) {
		c.Error(errors.NewForbiddenError("the organization directory is for signed-in users"))
		return
	}
	tenants, err := h.service.ListTenants(ctx)
	if err != nil {
		logger.Errorf(ctx, "ListTenantDirectory: %v", err)
		c.Error(errors.NewInternalServerError("failed to list organizations"))
		return
	}
	items := make([]TenantDirectoryEntry, 0, len(tenants))
	for _, t := range tenants {
		if t != nil && t.Status != "disabled" {
			items = append(items, TenantDirectoryEntry{ID: t.ID, Name: t.Name})
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}
