package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/application/service"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"github.com/gin-gonic/gin"
)

// tenantMemberTarget names the user a SystemAdmin assigns to a workspace:
// an existing account by user_id or email, or a new local account. Exactly
// one of the three must be given.
type tenantMemberTarget struct {
	UserID  string                        `json:"user_id"`
	Email   string                        `json:"email"`
	NewUser *types.AdminCreateUserRequest `json:"new_user"`
}

// ProvisionTenantRequest is the body of POST /system/admin/tenants.
type ProvisionTenantRequest struct {
	Name        string             `json:"name"        binding:"required"`
	Description string             `json:"description"`
	Admin       tenantMemberTarget `json:"admin"`
}

// ProvisionTenantResponse returns the new workspace, its Tenant Admin and,
// when the admin account was created here without a password, the
// generated password (shown exactly once). The admin a SuperAdmin picks is
// admin at once, an existing account too (it gets an in-app notice).
type ProvisionTenantResponse struct {
	Tenant            *types.Tenant   `json:"tenant"`
	Admin             *types.UserInfo `json:"admin"`
	AdminCreated      bool            `json:"admin_created"`
	GeneratedPassword string          `json:"generated_password,omitempty"`
}

// UpdateSystemTenantRequest is the body of
// PUT /system/admin/tenants/:tenant_id. Omitted fields are left unchanged.
type UpdateSystemTenantRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

// AddSystemTenantMemberRequest is the body of
// POST /system/admin/tenants/:tenant_id/members.
type AddSystemTenantMemberRequest struct {
	tenantMemberTarget
	Role types.TenantRole `json:"role" binding:"required"`
}

// errTenantMemberTarget marks a malformed member target (400).
var errTenantMemberTarget = errors.New("give exactly one of user_id, email or new_user")

// resolveTenantMemberTarget finds or creates the user named by target. A new
// account is always tenantless: the membership written by the caller is its
// only workspace. created reports whether the account was created here.
func (h *SystemHandler) resolveTenantMemberTarget(
	ctx context.Context, target tenantMemberTarget,
) (user *types.User, created bool, generatedPassword string, err error) {
	userID := strings.TrimSpace(target.UserID)
	email := strings.TrimSpace(target.Email)
	given := 0
	for _, set := range []bool{userID != "", email != "", target.NewUser != nil} {
		if set {
			given++
		}
	}
	if given != 1 {
		return nil, false, "", errTenantMemberTarget
	}
	switch {
	case userID != "":
		user, err = h.userSvc.GetUserByID(ctx, userID)
	case email != "":
		user, err = h.userSvc.GetUserByEmail(ctx, email)
	default:
		req := *target.NewUser
		req.Username = strings.TrimSpace(req.Username)
		req.Email = strings.TrimSpace(req.Email)
		if req.Username == "" || req.Email == "" {
			return nil, false, "", apperrors.NewValidationError("new_user needs username and email")
		}
		if n := utf8.RuneCountInString(req.Username); n < 2 || n > 50 {
			return nil, false, "", apperrors.NewValidationError("Username must be 2-50 characters")
		}
		user, generatedPassword, err = h.userSvc.AdminCreateUser(ctx, &req)
		switch {
		case err == nil:
			return user, true, generatedPassword, nil
		case (errors.Is(err, service.ErrUserEmailExists) || errors.Is(err, service.ErrUserUsernameExists)) && user != nil:
			// The identity already exists: assign that account.
			return user, false, "", nil
		case errors.Is(err, service.ErrPasswordPolicy):
			return nil, false, "", apperrors.NewValidationError(err.Error())
		case errors.Is(err, service.ErrUserIdentityConflict):
			return nil, false, "", apperrors.NewConflictError(err.Error())
		default:
			return nil, false, "", err
		}
	}
	if err != nil || user == nil {
		return nil, false, "", apperrors.NewNotFoundError("user not found")
	}
	return user, false, "", nil
}

// errInvitationUnavailable: the handler was wired without the invitation
// service, so an existing account cannot be asked (never added silently).
var errInvitationUnavailable = errors.New("invitation service unavailable")

// inviteExistingAccount sends the invitation an existing account answers
// before it joins tenantID as a member; the calling SuperAdmin is the
// inviter. Joining as a member needs the person's consent; an account
// created for this organization in the same request, and an admin a
// SuperAdmin picks, join at once (assignAdmin).
func (h *SystemHandler) inviteExistingAccount(
	ctx context.Context, user *types.User, tenantID uint64, role types.TenantRole,
) (*types.TenantInvitation, error) {
	if h.invitationSvc == nil {
		return nil, errInvitationUnavailable
	}
	var invitedBy *string
	if caller, _ := types.UserIDFromContext(ctx); caller != "" && !types.IsSyntheticUserID(caller) {
		invitedBy = &caller
	}
	return h.invitationSvc.Create(ctx, tenantID, user.ID, role, invitedBy, "")
}

// callerID is the calling human, nil for a machine principal.
func callerID(ctx context.Context) *string {
	if caller, _ := types.UserIDFromContext(ctx); caller != "" && !types.IsSyntheticUserID(caller) {
		return &caller
	}
	return nil
}

// notifyAdminAssigned tells an existing account a SuperAdmin made it the
// admin of tenantID (best-effort; the membership stands either way).
func (h *SystemHandler) notifyAdminAssigned(ctx context.Context, tenantID uint64, userID string) {
	if h.invitationSvc != nil {
		h.invitationSvc.NotifyAdminAssigned(ctx, tenantID, userID, callerID(ctx))
	}
}

// writeInviteExistingAccountError maps inviteExistingAccount failures.
func writeInviteExistingAccountError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAlreadyMember):
		c.Error(apperrors.NewConflictError("user is already a member of this organization"))
	case errors.Is(err, service.ErrPendingInvitationExists):
		c.Error(apperrors.NewConflictError("an invitation for this user is already waiting for an answer"))
	case errors.Is(err, service.ErrInvitationTenantGone):
		c.Error(apperrors.NewNotFoundError("organization not found"))
	case errors.Is(err, service.ErrInvalidTenantRole), errors.Is(err, service.ErrOwnerRoleRetired):
		c.Error(apperrors.NewValidationError(err.Error()))
	default:
		logger.Errorf(c.Request.Context(), "invite existing account: %v", err)
		c.Error(apperrors.NewInternalServerError("failed to invite the user"))
	}
}

// writeTenantMemberTargetError maps resolveTenantMemberTarget failures.
func writeTenantMemberTargetError(c *gin.Context, err error) {
	var appErr *apperrors.AppError
	switch {
	case errors.Is(err, errTenantMemberTarget):
		c.Error(apperrors.NewValidationError(err.Error()))
	case errors.As(err, &appErr):
		c.Error(appErr)
	default:
		logger.Errorf(c.Request.Context(), "resolve tenant member target: %v", err)
		c.Error(apperrors.NewInternalServerError("failed to resolve user"))
	}
}

// ProvisionTenant godoc
// @Summary      Create an organization with its Organization Admin
// @Description  SystemAdmin only. Creates the organization and makes the named
// @Description  (or newly created) user its Organization Admin. The calling
// @Description  SystemAdmin does not become a member.
// @Tags         Quản trị hệ thống
// @Accept       json
// @Produce      json
// @Param        request body ProvisionTenantRequest true "Organization and admin"
// @Success      201  {object}  ProvisionTenantResponse
// @Router       /system/admin/tenants [post]
func (h *SystemHandler) ProvisionTenant(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())

	var req ProvisionTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewValidationError("invalid request").WithDetails(err.Error()))
		return
	}
	// Check the name before resolving the admin, which may create a new
	// account: a duplicate name must not leave that account behind.
	name, err := h.tenantSvc.ValidateTenantName(ctx, req.Name, 0)
	if err != nil {
		if appErr, ok := apperrors.IsAppError(err); ok {
			c.Error(appErr)
			return
		}
		logger.Errorf(ctx, "ProvisionTenant: validate name: %v", err)
		c.Error(apperrors.NewInternalServerError("failed to validate organization name"))
		return
	}
	if h.memberSvc == nil {
		c.Error(apperrors.NewInternalServerError("membership service unavailable"))
		return
	}

	admin, created, generatedPassword, err := h.resolveTenantMemberTarget(ctx, req.Admin)
	if err != nil {
		writeTenantMemberTargetError(c, err)
		return
	}

	tenant := &types.Tenant{Name: name, Description: strings.TrimSpace(req.Description)}
	gb := int64(10)
	if h.systemSettingSvc != nil {
		gb = h.systemSettingSvc.GetInt(ctx,
			"tenant.default_storage_quota_gb", "WEKNORA_TENANT_DEFAULT_STORAGE_QUOTA_GB", 10)
	}
	if gb <= 0 {
		gb = 10
	}
	tenant.StorageQuota = gb * 1024 * 1024 * 1024

	createdTenant, err := h.tenantSvc.CreateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := apperrors.IsAppError(err); ok {
			c.Error(appErr)
			return
		}
		logger.Errorf(ctx, "ProvisionTenant: create tenant: %v", err)
		c.Error(apperrors.NewInternalServerError("failed to create organization").WithDetails(err.Error()))
		return
	}

	// The admin a SuperAdmin picks is admin at once, an existing account
	// too (it is told by an in-app notice). Without its admin membership the
	// workspace is unreachable, so roll the tenant back when it fails.
	if _, err := h.memberSvc.AddMember(ctx, admin.ID, createdTenant.ID, types.TenantRoleAdmin, callerID(ctx)); err != nil {
		logger.Errorf(ctx, "ProvisionTenant: assign admin %s to tenant %d: %v — rolling back",
			admin.ID, createdTenant.ID, err)
		if delErr := h.tenantSvc.DeleteTenant(ctx, createdTenant.ID); delErr != nil {
			logger.Errorf(ctx, "ProvisionTenant: rollback tenant %d: %v", createdTenant.ID, delErr)
		}
		c.Error(apperrors.NewInternalServerError("failed to assign organization admin").WithDetails(err.Error()))
		return
	}
	if !created {
		h.notifyAdminAssigned(ctx, createdTenant.ID, admin.ID)
	}

	logger.Infof(ctx, "System admin provisioned tenant %d (%s) with admin %s",
		createdTenant.ID, secutils.SanitizeForLog(name), admin.ID)
	h.emitAdminAudit(ctx, types.AuditActionSystemTenantProvisioned, admin, map[string]any{
		"tenant_id":     createdTenant.ID,
		"tenant_name":   createdTenant.Name,
		"admin_created": created,
	})
	c.JSON(http.StatusCreated, ProvisionTenantResponse{
		Tenant:            createdTenant,
		Admin:             admin.ToUserInfo(),
		AdminCreated:      created,
		GeneratedPassword: generatedPassword,
	})
}

func parseSystemTenantID(c *gin.Context) (uint64, bool) {
	tenantID, err := strconv.ParseUint(strings.TrimSpace(c.Param("tenant_id")), 10, 64)
	if err != nil || tenantID == 0 {
		c.Error(apperrors.NewValidationError("invalid tenant_id"))
		return 0, false
	}
	return tenantID, true
}

// UpdateSystemTenant godoc
// @Summary      Rename any organization
// @Description  SystemAdmin only. Changes the name and/or description of an
// @Description  organization the caller does not need to belong to.
// @Tags         Quản trị hệ thống
// @Accept       json
// @Produce      json
// @Param        tenant_id path string true "Organization ID"
// @Param        request body UpdateSystemTenantRequest true "Fields to change"
// @Success      200  {object}  map[string]interface{}
// @Router       /system/admin/tenants/{tenant_id} [put]
func (h *SystemHandler) UpdateSystemTenant(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	tenantID, ok := parseSystemTenantID(c)
	if !ok {
		return
	}
	var req UpdateSystemTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewValidationError("invalid request").WithDetails(err.Error()))
		return
	}
	tenant, err := h.tenantSvc.GetTenantByID(ctx, tenantID)
	if err != nil || tenant == nil || tenant.IsHiddenTenant() {
		c.Error(apperrors.NewNotFoundError("organization not found"))
		return
	}
	oldName := tenant.Name
	if req.Name != nil {
		// Uniqueness and length are enforced by TenantService.UpdateTenant
		// (409 on a duplicate; keeping its own name is fine).
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			c.Error(apperrors.NewValidationError("organization name is required"))
			return
		}
		tenant.Name = name
	}
	if req.Description != nil {
		tenant.Description = strings.TrimSpace(*req.Description)
	}
	updated, err := h.tenantSvc.UpdateTenant(ctx, tenant)
	if err != nil {
		if appErr, ok := apperrors.IsAppError(err); ok {
			c.Error(appErr)
			return
		}
		logger.Errorf(ctx, "UpdateSystemTenant: tenant %d: %v", tenantID, err)
		c.Error(apperrors.NewInternalServerError("failed to update organization").WithDetails(err.Error()))
		return
	}
	h.emitAdminAudit(ctx, types.AuditActionSystemTenantUpdated, nil, map[string]any{
		"tenant_id": tenantID,
		"old_name":  oldName,
		"new_name":  updated.Name,
	})
	c.JSON(http.StatusOK, gin.H{"success": true, "data": updated})
}

// AddSystemTenantMember godoc
// @Summary      Add a user to any organization
// @Description  SystemAdmin only. Adds an existing or new user to the
// @Description  organization with the given role (admin or member).
// @Tags         Quản trị hệ thống
// @Accept       json
// @Produce      json
// @Param        tenant_id path string true "Organization ID"
// @Param        request body AddSystemTenantMemberRequest true "User and role"
// @Success      201  {object}  map[string]interface{}
// @Router       /system/admin/tenants/{tenant_id}/members [post]
func (h *SystemHandler) AddSystemTenantMember(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	tenantID, ok := parseSystemTenantID(c)
	if !ok {
		return
	}
	var req AddSystemTenantMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewValidationError("invalid request").WithDetails(err.Error()))
		return
	}
	if !req.Role.IsHumanTenantRole() {
		c.Error(apperrors.NewValidationError("role must be one of admin/member"))
		return
	}
	if h.memberSvc == nil {
		c.Error(apperrors.NewInternalServerError("membership service unavailable"))
		return
	}
	// A configuration profile has no members.
	if tenant, err := h.tenantSvc.GetTenantByID(ctx, tenantID); err != nil || tenant == nil || tenant.IsHiddenTenant() {
		c.Error(apperrors.NewNotFoundError("organization not found"))
		return
	}

	user, created, generatedPassword, err := h.resolveTenantMemberTarget(ctx, req.tenantMemberTarget)
	if err != nil {
		writeTenantMemberTargetError(c, err)
		return
	}
	// An existing account added as a member is asked first: it joins when it
	// accepts. An admin the SuperAdmin picks joins at once.
	if !created && !req.Role.IsTenantAdmin() {
		inv, err := h.inviteExistingAccount(ctx, user, tenantID, req.Role)
		if err != nil {
			writeInviteExistingAccountError(c, err)
			return
		}
		h.emitAdminAudit(ctx, types.AuditActionSystemTenantMemberAdded, user, map[string]any{
			"tenant_id":     tenantID,
			"role":          inv.Role,
			"invited":       true,
			"invitation_id": inv.ID,
		})
		c.JSON(http.StatusCreated, gin.H{
			"invited":       true,
			"invitation_id": inv.ID,
			"role":          inv.Role,
			"user":          user.ToUserInfo(),
			"user_created":  false,
		})
		return
	}
	member, err := h.memberSvc.AddMember(ctx, user.ID, tenantID, req.Role, callerID(ctx))
	if err != nil {
		switch {
		case errors.Is(err, service.ErrMembershipAlreadyExists):
			c.Error(apperrors.NewConflictError("user is already a member of this organization"))
		case errors.Is(err, service.ErrInvalidTenantRole), errors.Is(err, service.ErrOwnerRoleRetired):
			c.Error(apperrors.NewValidationError(err.Error()))
		default:
			logger.Errorf(ctx, "AddSystemTenantMember: user=%s tenant=%d: %v", user.ID, tenantID, err)
			c.Error(apperrors.NewInternalServerError("failed to add member").WithDetails(err.Error()))
		}
		return
	}

	if !created {
		h.notifyAdminAssigned(ctx, tenantID, user.ID)
	}
	h.emitAdminAudit(ctx, types.AuditActionSystemTenantMemberAdded, user, map[string]any{
		"tenant_id":    tenantID,
		"role":         member.Role,
		"user_created": created,
	})
	c.JSON(http.StatusCreated, gin.H{
		"member":             member,
		"user":               user.ToUserInfo(),
		"user_created":       created,
		"generated_password": generatedPassword,
	})
}

// RemoveSystemTenantMember godoc
// @Summary      Remove a user from any organization
// @Tags         Quản trị hệ thống
// @Param        tenant_id path string true "Organization ID"
// @Param        user_id   path string true "User ID"
// @Success      200  {object}  map[string]interface{}
// @Router       /system/admin/tenants/{tenant_id}/members/{user_id} [delete]
func (h *SystemHandler) RemoveSystemTenantMember(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	tenantID, ok := parseSystemTenantID(c)
	if !ok {
		return
	}
	userID := strings.TrimSpace(c.Param("user_id"))
	if userID == "" {
		c.Error(apperrors.NewValidationError("invalid user_id"))
		return
	}
	if h.memberSvc == nil {
		c.Error(apperrors.NewInternalServerError("membership service unavailable"))
		return
	}
	if err := h.memberSvc.RemoveMember(ctx, userID, tenantID); err != nil {
		switch {
		case errors.Is(err, service.ErrMembershipNotFound):
			c.Error(apperrors.NewNotFoundError("membership not found"))
		case errors.Is(err, service.ErrLastAdmin):
			c.Error(apperrors.NewConflictError(err.Error()))
		default:
			logger.Errorf(ctx, "RemoveSystemTenantMember: user=%s tenant=%d: %v", userID, tenantID, err)
			c.Error(apperrors.NewInternalServerError("failed to remove member").WithDetails(err.Error()))
		}
		return
	}
	h.emitAdminAudit(ctx, types.AuditActionSystemTenantMemberRemoved, &types.User{ID: userID}, map[string]any{
		"tenant_id": tenantID,
	})
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// SystemTenantEntry is one organization on the SuperAdmin organizations
// page: the directory entry plus its active member count.
type SystemTenantEntry struct {
	ID          uint64 `json:"id"`
	Name        string `json:"name"`
	MemberCount int64  `json:"member_count"`
}

// ListSystemTenants godoc
// @Summary      List organizations with their member counts
// @Description  Every visible, enabled organization's id, name and active member count, for the SuperAdmin organizations page.
// @Tags         Quản trị hệ thống
// @Produce      json
// @Success      200  {object}  map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/tenants [get]
func (h *SystemHandler) ListSystemTenants(c *gin.Context) {
	ctx := c.Request.Context()
	if h.memberSvc == nil {
		c.Error(apperrors.NewInternalServerError("membership service unavailable"))
		return
	}
	tenants, err := h.tenantSvc.ListTenants(ctx)
	if err != nil {
		logger.Errorf(ctx, "ListSystemTenants: %v", err)
		c.Error(apperrors.NewInternalServerError("failed to list organizations"))
		return
	}
	out := make([]SystemTenantEntry, 0, len(tenants))
	for _, t := range tenants {
		// same set as the organization directory, minus the hidden
		// platform tenants the member endpoints refuse anyway
		if t == nil || t.Status == "disabled" || t.IsHiddenTenant() {
			continue
		}
		// One count per organization: the list is a few dozen rows, and
		// ListMembersPage counts exactly what the members dialog lists.
		_, total, cerr := h.memberSvc.ListMembersPage(ctx, t.ID, "", 1, 1)
		if cerr != nil {
			logger.Errorf(ctx, "ListSystemTenants: count members of tenant=%d: %v", t.ID, cerr)
			c.Error(apperrors.NewInternalServerError("failed to count members"))
			return
		}
		out = append(out, SystemTenantEntry{ID: t.ID, Name: t.Name, MemberCount: total})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// ListSystemTenantMembers godoc
// @Summary      List the members of any organization
// @Tags         Quản trị hệ thống
// @Param        tenant_id path string true "Organization ID"
// @Success      200  {object}  map[string]interface{}
// @Router       /system/admin/tenants/{tenant_id}/members [get]
func (h *SystemHandler) ListSystemTenantMembers(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := parseSystemTenantID(c)
	if !ok {
		return
	}
	if h.memberSvc == nil {
		c.Error(apperrors.NewInternalServerError("membership service unavailable"))
		return
	}
	members, err := h.memberSvc.ListByTenant(ctx, tenantID)
	if err != nil {
		logger.Errorf(ctx, "ListSystemTenantMembers: tenant=%d: %v", tenantID, err)
		c.Error(apperrors.NewInternalServerError("failed to list members"))
		return
	}
	out := make([]types.TenantMemberResponse, 0, len(members))
	for _, m := range members {
		if m == nil {
			continue
		}
		row := types.TenantMemberResponse{
			UserID: m.UserID, Role: types.NormalizeTenantRole(m.Role), Status: m.Status,
			InvitedBy: m.InvitedBy, JoinedAt: m.JoinedAt,
		}
		if u, uerr := h.userSvc.GetUserByID(ctx, m.UserID); uerr == nil && u != nil {
			row.Email, row.Username, row.Avatar = u.Email, u.Username, u.Avatar
		}
		out = append(out, row)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}
