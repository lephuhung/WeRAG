package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"github.com/gin-gonic/gin"
)

// verificationMailer mails an activation link (service.AccountEmailService).
type verificationMailer interface {
	SendVerification(ctx context.Context, user *types.User) error
}

// String codes of the account-state endpoints; the web app maps them to its
// own text.
const (
	codeCannotLockSelf        = "CANNOT_LOCK_SELF"
	codeLastActiveSuperAdmin  = "LAST_ACTIVE_SUPERADMIN"
	codeUserNotFound          = "USER_NOT_FOUND"
	codeEmailNotConfigured    = "EMAIL_NOT_CONFIGURED"
	codeEmailResendTooSoon    = "EMAIL_RESEND_TOO_SOON"
	codeEmailAlreadyVerified  = "EMAIL_ALREADY_VERIFIED"
	codeAccountLocked         = "ACCOUNT_LOCKED"
	maxUserStatusReasonLength = 500
)

// SetUserActiveRequest is the body of PUT /system/admin/users/:user_id/active.
type SetUserActiveRequest struct {
	IsActive *bool  `json:"is_active" binding:"required"`
	Reason   string `json:"reason"`
}

func userStatusError(c *gin.Context, status int, code, msg string) {
	c.JSON(status, gin.H{"error": msg, "code": code})
}

// SetUserActive godoc
// @Summary      Lock or unlock an account
// @Description  Lock (is_active=false) or unlock a user account (SystemAdmin only).
// @Description  Locking revokes every session at once; access tokens already
// @Description  issued fail on their next request. A SuperAdmin cannot lock
// @Description  their own account, and the last active SuperAdmin cannot be locked.
// @Tags         Quản trị hệ thống
// @Accept       json
// @Produce      json
// @Param        user_id  path  string                true  "User ID"
// @Param        request  body  SetUserActiveRequest  true  "New state and optional reason"
// @Success      200  {object}  SystemUserItem
// @Failure      400  {object}  map[string]interface{}  "Invalid body / self-lock / last active SuperAdmin"
// @Failure      403  {object}  map[string]interface{}  "Forbidden: not a system admin"
// @Failure      404  {object}  map[string]interface{}  "User not found"
// @Router       /system/admin/users/{user_id}/active [put]
func (h *SystemHandler) SetUserActive(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	userID := strings.TrimSpace(c.Param("user_id"))
	var req SetUserActiveRequest
	if err := c.ShouldBindJSON(&req); err != nil || userID == "" || req.IsActive == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request: is_active is required"})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > maxUserStatusReasonLength {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Reason is too long"})
		return
	}
	active := *req.IsActive

	callerID, _ := types.UserIDFromContext(ctx)
	user, changed, err := h.userSvc.SetUserActive(ctx, userID, callerID, active)
	refused := func(code string) {
		h.emitAdminAuditOutcome(ctx, types.AuditActionSystemUserLockRefused, types.AuditOutcomeDenied,
			&types.User{ID: userID}, map[string]any{"requested_active": active, "refused_code": code})
	}
	switch {
	case err == nil:
	case errors.Is(err, repository.ErrCannotDisableSelf):
		refused(codeCannotLockSelf)
		userStatusError(c, http.StatusBadRequest, codeCannotLockSelf, "Cannot lock your own account")
		return
	case errors.Is(err, repository.ErrLastActiveSystemAdmin):
		refused(codeLastActiveSuperAdmin)
		userStatusError(c, http.StatusBadRequest, codeLastActiveSuperAdmin, "Cannot lock the last active system administrator")
		return
	case errors.Is(err, repository.ErrActorNotActiveSystemAdmin):
		refused("ACTOR_NOT_ACTIVE_SUPERADMIN")
		c.JSON(http.StatusForbidden, gin.H{"error": "Forbidden: system administrator required"})
		return
	case errors.Is(err, repository.ErrUserNotFound):
		userStatusError(c, http.StatusNotFound, codeUserNotFound, "User not found")
		return
	default:
		logger.Errorf(ctx, "SetUserActive user=%s active=%v: %v", userID, active, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to change the account state"})
		return
	}

	action := types.AuditActionSystemUserEnabled
	details := map[string]any{
		"target_email":    user.Email,
		"target_username": user.Username,
		"changed":         changed,
	}
	if reason != "" {
		details["reason"] = secutils.SanitizeForLog(reason)
	}
	if !active {
		action = types.AuditActionSystemUserDisabled
		details["sessions_revoked"] = true
	}
	logger.Infof(ctx, "Account %s %s by system administrator (changed=%v)", user.ID, action, changed)
	h.emitAdminAudit(ctx, action, user, details)
	c.JSON(http.StatusOK, h.systemUserItem(ctx, user))
}

// VerifySystemUserEmail godoc
// @Summary      Mark an account's email as confirmed
// @Description  Confirm a user's address without the activation link (SystemAdmin only). Idempotent.
// @Tags         Quản trị hệ thống
// @Produce      json
// @Param        user_id  path  string  true  "User ID"
// @Success      200  {object}  SystemUserItem
// @Failure      403  {object}  map[string]interface{}  "Forbidden: not a system admin"
// @Failure      404  {object}  map[string]interface{}  "User not found"
// @Router       /system/admin/users/{user_id}/verify-email [post]
func (h *SystemHandler) VerifySystemUserEmail(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	userID := strings.TrimSpace(c.Param("user_id"))
	user, changed, err := h.userSvc.MarkEmailVerified(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			userStatusError(c, http.StatusNotFound, codeUserNotFound, "User not found")
			return
		}
		logger.Errorf(ctx, "VerifySystemUserEmail user=%s: %v", userID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to confirm the email address"})
		return
	}
	h.emitAdminAudit(ctx, types.AuditActionSystemUserEmailVerified, user, map[string]any{
		"target_email":    user.Email,
		"target_username": user.Username,
		"changed":         changed,
	})
	c.JSON(http.StatusOK, h.systemUserItem(ctx, user))
}

// ResendSystemUserVerification godoc
// @Summary      Mail a fresh activation link
// @Description  Mail the activation link to an unconfirmed account (SystemAdmin only).
// @Description  Shares the one-minute cooldown of the public resend; fails when
// @Description  outgoing mail is not configured.
// @Tags         Quản trị hệ thống
// @Produce      json
// @Param        user_id  path  string  true  "User ID"
// @Success      200  {object}  map[string]interface{}
// @Failure      400  {object}  map[string]interface{}  "Already confirmed / account locked"
// @Failure      404  {object}  map[string]interface{}  "User not found"
// @Failure      429  {object}  map[string]interface{}  "Cooldown"
// @Failure      503  {object}  map[string]interface{}  "Outgoing mail not configured"
// @Router       /system/admin/users/{user_id}/resend-verification [post]
func (h *SystemHandler) ResendSystemUserVerification(c *gin.Context) {
	ctx := logger.CloneContext(c.Request.Context())
	userID := strings.TrimSpace(c.Param("user_id"))
	user, err := h.userSvc.GetUserByID(ctx, userID)
	if err != nil && !errors.Is(err, repository.ErrUserNotFound) {
		logger.Errorf(ctx, "ResendSystemUserVerification: load user %s: %v", userID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load the user"})
		return
	}
	if err != nil || user == nil {
		userStatusError(c, http.StatusNotFound, codeUserNotFound, "User not found")
		return
	}
	if !user.IsActive {
		userStatusError(c, http.StatusBadRequest, codeAccountLocked, "The account is locked; unlock it first")
		return
	}
	if h.verificationMailer == nil {
		userStatusError(c, http.StatusServiceUnavailable, codeEmailNotConfigured, service.ErrEmailNotConfigured.Error())
		return
	}
	if err := h.verificationMailer.SendVerification(ctx, user); err != nil {
		switch {
		case errors.Is(err, service.ErrEmailAlreadyVerified):
			userStatusError(c, http.StatusBadRequest, codeEmailAlreadyVerified, err.Error())
		case errors.Is(err, service.ErrEmailNotConfigured):
			userStatusError(c, http.StatusServiceUnavailable, codeEmailNotConfigured, err.Error())
		case errors.Is(err, service.ErrEmailResendTooSoon):
			userStatusError(c, http.StatusTooManyRequests, codeEmailResendTooSoon, err.Error())
		default:
			logger.Errorf(ctx, "ResendSystemUserVerification user=%s: %v", userID, err)
			c.JSON(http.StatusBadGateway, gin.H{"error": "The activation mail could not be sent"})
		}
		return
	}
	h.emitAdminAudit(ctx, types.AuditActionSystemUserVerificationSent, user, map[string]any{
		"target_email":    user.Email,
		"target_username": user.Username,
	})
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// systemUserItem builds one row of the user list for a single user.
func (h *SystemHandler) systemUserItem(ctx context.Context, u *types.User) *SystemUserItem {
	return &SystemUserItem{
		UserInfo:        u.ToUserInfo(),
		EmailVerifiedAt: u.EmailVerifiedAt,
		LastLoginAt:     u.LastLoginAt,
		Memberships:     h.userSvc.BuildLoginMemberships(ctx, u, nil),
	}
}
