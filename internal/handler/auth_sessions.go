package handler

import (
	stderrors "errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
)

// auth_sessions.go — the caller's sign-in sessions (devices). Identity and
// the current session come from the bearer token only; a session id of
// another account matches nothing (404).

// UseAuthSecurity sets the recorder of account events (device sign-ins).
func (h *AuthHandler) UseAuthSecurity(sec *service.AuthSecurity) { h.security = sec }

// requestBearerToken is the bearer token of the request, "" when none.
func requestBearerToken(c *gin.Context) string {
	header := strings.TrimSpace(c.GetHeader("Authorization"))
	if !strings.HasPrefix(header, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
}

// writeLoginLocked answers a sign-in of a locked identifier: 429, the same
// for an account and an address without one.
func writeLoginLocked(c *gin.Context, e *service.LoginLockedError) {
	secs := int(e.RetryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	c.Header("Retry-After", strconv.Itoa(secs))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"success":             false,
		"code":                "LOGIN_LOCKED",
		"message":             e.Error(),
		"login_locked":        true,
		"lock_minutes":        e.LockMinutes,
		"retry_after_seconds": secs,
	})
}

// writeLoginBusy answers a double submit refused while the earlier attempt
// is still being checked: 429 with a short retry, not the lock message
// (nothing is locked).
func writeLoginBusy(c *gin.Context, e *service.LoginBusyError) {
	secs := int(e.RetryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	c.Header("Retry-After", strconv.Itoa(secs))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"success":             false,
		"code":                "LOGIN_BUSY",
		"message":             e.Error(),
		"retry_after_seconds": secs,
	})
}

// ListSessions godoc
// @Summary      Phiên đăng nhập của tôi
// @Description  Các thiết bị đang đăng nhập vào tài khoản (phiên còn refresh token hợp lệ), phiên hiện tại đứng đầu
// @Tags         Xác thực
// @Produce      json
// @Success      200  {object}  map[string]interface{}
// @Security     Bearer
// @Router       /auth/sessions [get]
func (h *AuthHandler) ListSessions(c *gin.Context) {
	ctx := c.Request.Context()
	user, err := h.userService.GetCurrentUser(ctx)
	if err != nil || user == nil {
		c.Error(errors.NewUnauthorizedError("Failed to get user information"))
		return
	}
	current := h.userService.CurrentSessionKey(ctx, user.ID, requestBearerToken(c))
	sessions, err := h.userService.ListSessions(ctx, user.ID, current)
	if err != nil {
		logger.Errorf(ctx, "[auth] list sessions of %s: %v", user.ID, err)
		c.Error(errors.NewInternalServerError("Failed to list sessions"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": sessions})
}

// RevokeSession godoc
// @Summary      Đăng xuất một thiết bị
// @Tags         Xác thực
// @Produce      json
// @Param        id   path      string  true  "id phiên"
// @Success      200  {object}  map[string]interface{}
// @Failure      404  {object}  errors.AppError
// @Security     Bearer
// @Router       /auth/sessions/{id} [delete]
func (h *AuthHandler) RevokeSession(c *gin.Context) {
	ctx := c.Request.Context()
	user, err := h.userService.GetCurrentUser(ctx)
	if err != nil || user == nil {
		c.Error(errors.NewUnauthorizedError("Failed to get user information"))
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	current := h.userService.CurrentSessionKey(ctx, user.ID, requestBearerToken(c))
	if err := h.userService.RevokeSession(ctx, user, id); err != nil {
		if stderrors.Is(err, service.ErrSessionNotFound) {
			c.Error(errors.NewNotFoundError("Session not found"))
			return
		}
		logger.Errorf(ctx, "[auth] revoke session of %s: %v", user.ID, err)
		c.Error(errors.NewInternalServerError("Failed to sign the session out"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "current": id == current})
}

// RevokeOtherSessions godoc
// @Summary      Đăng xuất khỏi mọi thiết bị khác
// @Tags         Xác thực
// @Produce      json
// @Success      200  {object}  map[string]interface{}
// @Security     Bearer
// @Router       /auth/sessions/revoke-others [post]
func (h *AuthHandler) RevokeOtherSessions(c *gin.Context) {
	ctx := c.Request.Context()
	user, err := h.userService.GetCurrentUser(ctx)
	if err != nil || user == nil {
		c.Error(errors.NewUnauthorizedError("Failed to get user information"))
		return
	}
	current := h.userService.CurrentSessionKey(ctx, user.ID, requestBearerToken(c))
	n, err := h.userService.RevokeOtherSessions(ctx, user, current)
	if err != nil {
		if stderrors.Is(err, service.ErrSessionNotFound) {
			c.Error(errors.NewBadRequestError("The current session is unknown; sign in again first"))
			return
		}
		logger.Errorf(ctx, "[auth] revoke other sessions of %s: %v", user.ID, err)
		c.Error(errors.NewInternalServerError("Failed to sign the other sessions out"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "revoked": n})
}
