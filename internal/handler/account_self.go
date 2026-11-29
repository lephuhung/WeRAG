package handler

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// accountExportCooldown is the least time between two exports of one
// account (an export reads every message the person owns).
const accountExportCooldown = time.Minute

// AccountSelfHandler serves the self-service rights over one's own account
// (Decree 13/2023/NĐ-CP): a copy of one's data, deleting the account,
// moving it to another address, plus the SuperAdmin deletion of an
// account. Identity always comes from the token, never from the request.
type AccountSelfHandler struct {
	users         interfaces.UserService
	accountEmail  *service.AccountEmailService
	deletion      *service.AccountDeletionService
	export        *service.AccountExportService
	audit         interfaces.AuditLogService
	notifications interfaces.UserNotificationRepository

	exportMu   sync.Mutex
	lastExport map[string]time.Time
}

// NewAccountSelfHandler creates the handler.
func NewAccountSelfHandler(
	users interfaces.UserService,
	accountEmail *service.AccountEmailService,
	deletion *service.AccountDeletionService,
	export *service.AccountExportService,
	audit interfaces.AuditLogService,
	notifications interfaces.UserNotificationRepository,
) *AccountSelfHandler {
	return &AccountSelfHandler{
		users: users, accountEmail: accountEmail, deletion: deletion, export: export,
		audit: audit, notifications: notifications, lastExport: map[string]time.Time{},
	}
}

func (h *AccountSelfHandler) currentUser(c *gin.Context) (*types.User, bool) {
	user, err := h.users.GetCurrentUser(c.Request.Context())
	if err != nil || user == nil {
		c.Error(errors.NewUnauthorizedError("Failed to get user information"))
		return nil, false
	}
	return user, true
}

// emitAudit writes one platform-scope audit row (tenant 0), best effort.
func (h *AccountSelfHandler) emitAudit(ctx context.Context, action types.AuditAction, actorID, actorRole, targetID string, details map[string]any) {
	if h.audit == nil {
		return
	}
	var raw types.JSON
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			raw = types.JSON(b)
		}
	}
	if err := h.audit.Log(ctx, &types.AuditLog{
		TenantID: 0, ActorUserID: actorID, ActorRole: actorRole,
		Action: action, TargetType: "user", TargetID: targetID, TargetUserID: targetID,
		Outcome: types.AuditOutcomeSuccess, Details: raw,
	}); err != nil {
		logger.Warnf(ctx, "[AccountSelf] audit %s for %s not written: %v", action, targetID, err)
	}
}

// ExportMyData godoc
// @Summary      Tải dữ liệu của tôi
// @Description  Tải về tệp .zip chứa dữ liệu cá nhân của người đang đăng nhập, dạng JSON: hồ sơ (không gồm mật khẩu/mã 2FA), tổ chức tham gia, cuộc trò chuyện và tin nhắn của mình, bộ nhớ trợ lý, thông báo, đơn mua gói cước. Tối đa 256 MB dữ liệu chưa nén; quá thì lược bớt tin nhắn (export_info.json ghi truncated). Một lần mỗi phút.
// @Tags         Xác thực
// @Produce      application/zip
// @Success      200  {file}    file
// @Failure      429  {object}  errors.AppError  "vừa tải, đợi một phút"
// @Security     Bearer
// @Router       /auth/me/export [get]
func (h *AccountSelfHandler) ExportMyData(c *gin.Context) {
	ctx := c.Request.Context()
	user, ok := h.currentUser(c)
	if !ok {
		return
	}
	h.exportMu.Lock()
	if last, seen := h.lastExport[user.ID]; seen && time.Since(last) < accountExportCooldown {
		h.exportMu.Unlock()
		c.Error(errors.NewTooManyRequestsError("an export was made a moment ago; please wait a minute"))
		return
	}
	h.lastExport[user.ID] = time.Now()
	h.exportMu.Unlock()

	name := service.AccountExportFileName(time.Now())
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	stats, err := h.export.WriteExport(ctx, user.ID, c.Writer)
	if err != nil {
		// the body has started: the archive is cut short and will not open
		logger.Errorf(ctx, "[AccountSelf] export of %s failed: %v", user.ID, err)
		return
	}
	logger.Infof(ctx, "[AccountSelf] user %s exported their data: %d bytes, %d messages, truncated=%v",
		user.ID, stats.Bytes, stats.Messages, stats.Truncated)
	h.emitAudit(ctx, types.AuditActionAccountDataExported, user.ID, "self", user.ID, map[string]any{
		"bytes": stats.Bytes, "sessions": stats.Sessions, "messages": stats.Messages, "truncated": stats.Truncated,
	})
}

type deleteMyAccountRequest struct {
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

// deletionError maps the refusals of a deletion.
func deletionError(err error) *errors.AppError {
	var sole *service.AccountDeleteSoleAdminError
	switch {
	case stderrors.As(err, &sole):
		return errors.NewConflictError(err.Error()).WithDetails(map[string]any{
			"reason": "sole_admin", "tenant_id": sole.TenantID, "tenant_name": sole.TenantName,
		})
	case stderrors.Is(err, service.ErrAccountDeleteSystemAdmin):
		return errors.NewForbiddenError(err.Error()).WithDetails(map[string]any{"reason": "system_admin"})
	case stderrors.Is(err, service.ErrAccountNotFound):
		return errors.NewNotFoundError(err.Error())
	default:
		return errors.NewInternalServerError("the account could not be deleted")
	}
}

// DeleteMyAccount godoc
// @Summary      Xoá tài khoản của tôi
// @Description  Xoá vĩnh viễn tài khoản đang đăng nhập: cần mật khẩu hiện tại, và mã 2FA (hoặc mã khôi phục) nếu đã bật. Từ chối với SuperAdmin và với quản trị viên duy nhất của tổ chức còn thành viên khác (phải chuyển giao trước). Xoá cuộc trò chuyện, tin nhắn, tệp đính kèm, bộ nhớ, thông báo, phiên đăng nhập, tư cách thành viên; giữ đơn mua/hoá đơn (lưu trữ kế toán) gắn với bản ghi đã ẩn danh; tài liệu của tổ chức ở lại với tổ chức. Email dùng lại được để đăng ký.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      deleteMyAccountRequest  true  "mật khẩu và mã 2FA"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "sai mật khẩu hoặc mã 2FA"
// @Failure      403      {object}  errors.AppError  "SuperAdmin"
// @Failure      409      {object}  errors.AppError  "quản trị viên duy nhất của tổ chức còn thành viên"
// @Security     Bearer
// @Router       /auth/me/delete [post]
func (h *AccountSelfHandler) DeleteMyAccount(c *gin.Context) {
	ctx := c.Request.Context()
	user, ok := h.currentUser(c)
	if !ok {
		return
	}
	var req deleteMyAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("password is required"))
		return
	}
	if err := h.deletion.VerifyReauth(ctx, user.ID, req.Password, req.TOTPCode); err != nil {
		switch {
		case stderrors.Is(err, service.ErrReauthPassword), stderrors.Is(err, service.ErrReauthTwoFactor):
			c.Error(errors.NewBadRequestError(err.Error()))
		default:
			c.Error(deletionError(err))
		}
		return
	}
	result, err := h.deletion.DeleteAccount(ctx, user.ID)
	if err != nil {
		logger.Warnf(ctx, "[AccountSelf] self-deletion of %s refused or failed: %v", user.ID, err)
		c.Error(deletionError(err))
		return
	}
	h.emitAudit(ctx, types.AuditActionAccountDeleted, user.ID, "self", user.ID, deletionDetails(result))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func deletionDetails(r *service.AccountDeletionResult) map[string]any {
	return map[string]any{
		"removed": r.Removed, "tenants_deleted": r.TenantsDeleted, "tenants_kept": r.TenantsKept,
		"files_deleted": r.FilesDeleted, "files_failed": r.FilesFailed,
	}
}

// AdminDeleteUser godoc
// @Summary      SuperAdmin xoá tài khoản
// @Description  Xoá một tài khoản theo cùng quy tắc với tự xoá (từ chối SuperAdmin chưa bị thu hồi quyền và quản trị viên duy nhất của tổ chức còn thành viên khác).
// @Tags         Quản trị hệ thống
// @Produce      json
// @Param        user_id  path      string  true  "ID người dùng"
// @Success      200      {object}  map[string]any
// @Failure      403      {object}  errors.AppError  "tài khoản là SuperAdmin"
// @Failure      404      {object}  errors.AppError  "không có tài khoản"
// @Failure      409      {object}  errors.AppError  "quản trị viên duy nhất của tổ chức còn thành viên"
// @Security     Bearer
// @Router       /system/admin/users/{user_id} [delete]
func (h *AccountSelfHandler) AdminDeleteUser(c *gin.Context) {
	ctx := c.Request.Context()
	actor, ok := h.currentUser(c)
	if !ok {
		return
	}
	target := strings.TrimSpace(c.Param("user_id"))
	if target == "" {
		c.Error(errors.NewValidationError("user_id is required"))
		return
	}
	if target == actor.ID {
		c.Error(errors.NewForbiddenError(service.ErrAccountDeleteSystemAdmin.Error()).WithDetails(map[string]any{"reason": "system_admin"}))
		return
	}
	result, err := h.deletion.DeleteAccount(ctx, target)
	if err != nil {
		logger.Warnf(ctx, "[AccountSelf] admin deletion of %s by %s refused or failed: %v",
			secutils.SanitizeForLog(target), actor.ID, err)
		c.Error(deletionError(err))
		return
	}
	h.emitAudit(ctx, types.AuditActionSystemUserDeleted, actor.ID, "system_admin", target, deletionDetails(result))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

type changeMyEmailRequest struct {
	NewEmail string `json:"new_email" binding:"required"`
	Password string `json:"password"  binding:"required"`
}

// changeEmailError maps the change-email errors.
func changeEmailError(err error) *errors.AppError {
	switch {
	case stderrors.Is(err, service.ErrEmailChangeTaken):
		return errors.NewConflictError(err.Error())
	case stderrors.Is(err, service.ErrEmailChangeInvalidAddress), stderrors.Is(err, service.ErrEmailChangeSame),
		stderrors.Is(err, service.ErrEmailChangeBadPassword), stderrors.Is(err, service.ErrEmailChangeNoPassword):
		return errors.NewBadRequestError(err.Error())
	case stderrors.Is(err, service.ErrEmailResendTooSoon):
		return errors.NewTooManyRequestsError(err.Error())
	default:
		return emailFlowError(err)
	}
}

// RequestEmailChange godoc
// @Summary      Đổi email đăng nhập
// @Description  Gửi liên kết xác nhận tới địa chỉ MỚI (hiệu lực 24 giờ, dùng một lần); tài khoản chỉ đổi khi mở liên kết. Cần mật khẩu hiện tại. Từ chối địa chỉ đã có tài khoản khác dùng (không phân biệt hoa thường). Báo lỗi 503 khi chưa cấu hình SMTP hoặc FRONTEND_BASE_URL.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      changeMyEmailRequest  true  "email mới và mật khẩu"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "email không hợp lệ, trùng email cũ hoặc sai mật khẩu"
// @Failure      409      {object}  errors.AppError  "email đã có tài khoản khác dùng"
// @Failure      503      {object}  errors.AppError  "chưa cấu hình gửi email"
// @Security     Bearer
// @Router       /auth/me/email [post]
func (h *AccountSelfHandler) RequestEmailChange(c *gin.Context) {
	ctx := c.Request.Context()
	user, ok := h.currentUser(c)
	if !ok {
		return
	}
	var req changeMyEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("new_email and password are required"))
		return
	}
	addr, err := h.accountEmail.RequestEmailChange(ctx, user.ID, req.NewEmail, req.Password)
	if err != nil {
		logger.Warnf(ctx, "[AccountSelf] email change of %s not started: %v", user.ID, err)
		c.Error(changeEmailError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "pending_email": addr})
}

// ConfirmEmailChange godoc
// @Summary      Xác nhận email mới
// @Description  Mở liên kết trong email gửi tới địa chỉ mới: tài khoản chuyển sang địa chỉ đó (đã xác nhận), mọi phiên đăng nhập bị thu hồi, có thông báo trong ứng dụng và email báo cho địa chỉ cũ.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{token=string}  true  "token trong liên kết"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "liên kết không hợp lệ hoặc hết hạn"
// @Failure      409      {object}  errors.AppError  "địa chỉ đã có tài khoản khác dùng"
// @Router       /auth/email/change/confirm [post]
func (h *AccountSelfHandler) ConfirmEmailChange(c *gin.Context) {
	ctx := c.Request.Context()
	var req emailTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("token is required"))
		return
	}
	change, err := h.accountEmail.ConfirmEmailChange(ctx, req.Token)
	if err != nil {
		logger.Warnf(ctx, "[AccountSelf] email change confirm failed: %v", err)
		c.Error(changeEmailError(err))
		return
	}
	user := change.User
	h.emitAudit(ctx, types.AuditActionAccountEmailChanged, user.ID, "self", user.ID, map[string]any{"via": "mailed_link"})
	if h.notifications != nil {
		if _, err := h.notifications.Create(ctx, &types.UserNotification{
			UserID:    user.ID,
			Kind:      types.UserNotificationEmailChanged,
			Title:     "Email đăng nhập đã thay đổi",
			Body:      "Tài khoản của bạn giờ dùng địa chỉ " + user.Email + ". Nếu không phải bạn thực hiện, hãy liên hệ quản trị viên ngay.",
			DedupeKey: fmt.Sprintf("email_changed:%s:%d", user.ID, time.Now().UnixNano()),
		}); err != nil {
			logger.Warnf(ctx, "[AccountSelf] email-changed notice for %s not created: %v", user.ID, err)
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "email": user.Email})
}
