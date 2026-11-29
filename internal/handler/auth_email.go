package handler

import (
	stderrors "errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// AccountEmailHandler serves the public, unauthenticated endpoints of the
// mailed links: confirming a sign-up address and resetting a forgotten
// password. All four are rate-limited by IP (PublicAuthRateLimit) and the
// address-taking ones never reveal whether an account exists.
type AccountEmailHandler struct {
	svc      *service.AccountEmailService
	cfg      *config.Config
	settings interfaces.SystemSettingService
}

// NewAccountEmailHandler creates the handler.
func NewAccountEmailHandler(svc *service.AccountEmailService, cfg *config.Config, settings interfaces.SystemSettingService) *AccountEmailHandler {
	return &AccountEmailHandler{svc: svc, cfg: cfg, settings: settings}
}

type emailAddressRequest struct {
	Email string `json:"email" binding:"required,email"`
}

type emailTokenRequest struct {
	Token string `json:"token" binding:"required"`
}

type passwordResetRequest struct {
	Token       string `json:"token"        binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}

// emailFlowError maps the service errors to HTTP errors.
func emailFlowError(err error) *errors.AppError {
	switch {
	case stderrors.Is(err, service.ErrEmailTokenInvalid), stderrors.Is(err, service.ErrEmailTokenExpired):
		return errors.NewBadRequestError(err.Error())
	case stderrors.Is(err, service.ErrEmailNotConfigured), stderrors.Is(err, service.ErrEmailNoBaseURL):
		return &errors.AppError{Code: errors.ErrInternalServer, Message: err.Error(), HTTPCode: http.StatusServiceUnavailable}
	default:
		return errors.NewInternalServerError("the request could not be completed")
	}
}

// VerifyEmail godoc
// @Summary      Xác nhận email đăng ký
// @Description  Mở liên kết kích hoạt trong email đăng ký: đánh dấu email đã xác nhận, tài khoản có thể đăng nhập. Mỗi liên kết dùng một lần, hiệu lực 24 giờ.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{token=string}  true  "token trong liên kết"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "liên kết không hợp lệ hoặc hết hạn"
// @Router       /auth/email/verify [post]
func (h *AccountEmailHandler) VerifyEmail(c *gin.Context) {
	ctx := c.Request.Context()
	var req emailTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("token is required"))
		return
	}
	user, err := h.svc.VerifyEmail(ctx, req.Token)
	if err != nil {
		logger.Warnf(ctx, "[AccountEmail] verify failed: %v", err)
		c.Error(emailFlowError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "email": user.Email, "username": user.Username})
}

// ResendVerification godoc
// @Summary      Gửi lại email kích hoạt
// @Description  Gửi lại liên kết kích hoạt cho tài khoản chưa xác nhận email. Luôn trả về thành công dù email không có tài khoản hay vừa gửi (không tiết lộ tài khoản tồn tại); chỉ báo lỗi khi SMTP chưa cấu hình.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{email=string}  true  "địa chỉ email"
// @Success      200      {object}  map[string]any
// @Failure      503      {object}  errors.AppError  "SMTP chưa cấu hình"
// @Router       /auth/email/resend [post]
func (h *AccountEmailHandler) ResendVerification(c *gin.Context) {
	ctx := c.Request.Context()
	var req emailAddressRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("a valid email is required"))
		return
	}
	if err := h.svc.ResendVerification(ctx, req.Email); err != nil {
		logger.Warnf(ctx, "[AccountEmail] resend to %s failed: %v", secutils.SanitizeForLog(req.Email), err)
		c.Error(emailFlowError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ForgotPassword godoc
// @Summary      Quên mật khẩu
// @Description  Gửi email chứa liên kết đặt lại mật khẩu (hiệu lực 1 giờ, dùng một lần). Luôn trả về thành công dù email không có tài khoản hay vừa gửi.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{email=string}  true  "địa chỉ email"
// @Success      200      {object}  map[string]any
// @Failure      503      {object}  errors.AppError  "SMTP chưa cấu hình"
// @Router       /auth/password/forgot [post]
func (h *AccountEmailHandler) ForgotPassword(c *gin.Context) {
	ctx := c.Request.Context()
	var req emailAddressRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("a valid email is required"))
		return
	}
	if err := h.svc.RequestPasswordReset(ctx, req.Email); err != nil {
		logger.Warnf(ctx, "[AccountEmail] reset mail to %s failed: %v", secutils.SanitizeForLog(req.Email), err)
		c.Error(emailFlowError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ResetPassword godoc
// @Summary      Đặt lại mật khẩu qua liên kết email
// @Description  Đặt mật khẩu mới bằng token trong email quên mật khẩu; mọi phiên đăng nhập cũ bị thu hồi, email được tính là đã xác nhận.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{token=string,new_password=string}  true  "token và mật khẩu mới"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "liên kết không hợp lệ/hết hạn hoặc mật khẩu không đạt yêu cầu"
// @Router       /auth/password/reset [post]
func (h *AccountEmailHandler) ResetPassword(c *gin.Context) {
	ctx := c.Request.Context()
	var req passwordResetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("token and new_password are required"))
		return
	}
	complex := service.ResolveComplexPasswordEnabled(ctx, h.cfg, h.settings)
	user, err := h.svc.ResetPassword(ctx, req.Token, req.NewPassword, complex)
	if err != nil {
		if stderrors.Is(err, service.ErrPasswordPolicy) || stderrors.Is(err, service.ErrComplexPasswordPolicy) {
			c.Error(errors.NewValidationError(err.Error()))
			return
		}
		logger.Warnf(ctx, "[AccountEmail] reset failed: %v", err)
		c.Error(emailFlowError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "email": user.Email})
}
