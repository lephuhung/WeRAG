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

// Re-authentication limit of the account self-service: wrong passwords or
// 2FA codes per account (or per mailed link) within the window.
const (
	reauthMaxFailures = 5
	reauthWindow      = 15 * time.Minute
)

// errReauthTooMany answers a re-authentication past the limit.
const errReauthTooMany = "too many wrong passwords or codes; please wait 15 minutes and try again"

// reauthLimiter counts failed re-authentications per key in a sliding
// window. Self-contained on purpose (one process, in memory); the login
// throttle may absorb it later.
type reauthLimiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
	now   func() time.Time
}

func newReauthLimiter() *reauthLimiter {
	return &reauthLimiter{fails: map[string][]time.Time{}, now: time.Now}
}

// recent drops the failures of key older than the window (lock held).
func (l *reauthLimiter) recent(key string) []time.Time {
	cut := l.now().Add(-reauthWindow)
	kept := l.fails[key][:0]
	for _, t := range l.fails[key] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.fails, key)
		return nil
	}
	l.fails[key] = kept
	return kept
}

// Blocked reports whether key used up its failures.
func (l *reauthLimiter) Blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(key)) >= reauthMaxFailures
}

// Fail records one failure of key, pruning every stale key now and then.
func (l *reauthLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails[key] = append(l.recent(key), l.now())
	if len(l.fails) > 1024 {
		for k := range l.fails {
			l.recent(k)
		}
	}
}

// AccountSelfHandler serves the self-service rights over one's own account
// (Decree 13/2023/NĐ-CP): a copy of one's data, deleting the account,
// moving it to another address (and back), plus the SuperAdmin deletion of
// an account. Identity always comes from the token or the mailed link,
// never from the request.
type AccountSelfHandler struct {
	users         interfaces.UserService
	accountEmail  *service.AccountEmailService
	deletion      *service.AccountDeletionService
	export        *service.AccountExportService
	audit         interfaces.AuditLogService
	notifications interfaces.UserNotificationRepository

	reauth     *reauthLimiter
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
		audit: audit, notifications: notifications, reauth: newReauthLimiter(), lastExport: map[string]time.Time{},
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

// reserveExport takes the export slot of userID (false within the
// cooldown); releaseExport gives it back after a failed export.
func (h *AccountSelfHandler) reserveExport(userID string) bool {
	h.exportMu.Lock()
	defer h.exportMu.Unlock()
	now := time.Now()
	for id, t := range h.lastExport {
		if now.Sub(t) >= accountExportCooldown {
			delete(h.lastExport, id)
		}
	}
	if _, busy := h.lastExport[userID]; busy {
		return false
	}
	h.lastExport[userID] = now
	return true
}

func (h *AccountSelfHandler) releaseExport(userID string) {
	h.exportMu.Lock()
	delete(h.lastExport, userID)
	h.exportMu.Unlock()
}

// ExportMyData godoc
// @Summary      Tải dữ liệu của tôi
// @Description  Tải về tệp .zip chứa dữ liệu cá nhân của người đang đăng nhập, dạng JSON: hồ sơ (không gồm mật khẩu/mã 2FA), tổ chức tham gia, cuộc trò chuyện và tin nhắn của mình, bộ nhớ trợ lý, thông báo, đơn mua gói cước. Tối đa 256 MB dữ liệu chưa nén; quá thì lược bớt tin nhắn (export_info.json ghi truncated). Một lần mỗi phút; lỗi giữa chừng làm hỏng lượt tải (trình duyệt báo tải thất bại) và không tính vào giới hạn.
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
	if !h.reserveExport(user.ID) {
		c.Error(errors.NewTooManyRequestsError("an export was made a moment ago; please wait a minute"))
		return
	}
	exp, err := h.export.Prepare(ctx, user.ID)
	if err != nil {
		h.releaseExport(user.ID)
		logger.Errorf(ctx, "[AccountSelf] export of %s not prepared: %v", user.ID, err)
		c.Error(errors.NewInternalServerError("the export could not be prepared"))
		return
	}
	name := service.AccountExportFileName(time.Now())
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	stats, err := exp.Write(ctx, c.Writer)
	if err != nil {
		h.releaseExport(user.ID)
		logger.Errorf(ctx, "[AccountSelf] export of %s failed while streaming: %v", user.ID, err)
		// the body has started: abort the connection so the browser
		// reports a failed download instead of saving a cut archive
		panic(http.ErrAbortHandler)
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
		reason := "sole_admin"
		if sole.Owner {
			reason = "sole_owner"
		}
		return errors.NewConflictError(err.Error()).WithDetails(map[string]any{
			"reason": reason, "tenant_id": sole.TenantID, "tenant_name": sole.TenantName,
		})
	case stderrors.Is(err, service.ErrAccountDeleteSystemAdmin):
		return errors.NewForbiddenError(err.Error()).WithDetails(map[string]any{"reason": "system_admin"})
	case stderrors.Is(err, service.ErrAccountDeleteOpenRefund):
		details := map[string]any{"reason": "refund_open"}
		var org *service.AccountDeleteOpenRefundError
		if stderrors.As(err, &org) {
			details["tenant_id"], details["tenant_name"] = org.TenantID, org.TenantName
		}
		return errors.NewConflictError(err.Error()).WithDetails(details)
	case stderrors.Is(err, service.ErrAccountNotFound):
		return errors.NewNotFoundError(err.Error())
	default:
		return errors.NewInternalServerError("the account could not be deleted")
	}
}

// PreviewMyAccountDeletion godoc
// @Summary      Xem trước việc xoá tài khoản
// @Description  Kiểm tra quy tắc xoá (lỗi 403/409 như khi xoá) và liệt kê tổ chức chỉ có mình người dùng: kho tri thức sẽ bị xoá và kho được giữ lại (đã chia sẻ cho tổ chức khác hoặc công khai). Cho biết tài khoản có mật khẩu không (không có thì xác nhận qua email).
// @Tags         Xác thực
// @Produce      json
// @Success      200  {object}  map[string]any
// @Failure      403  {object}  errors.AppError  "SuperAdmin"
// @Failure      409  {object}  errors.AppError  "chủ sở hữu / quản trị viên duy nhất của tổ chức còn thành viên"
// @Security     Bearer
// @Router       /auth/me/delete/preview [get]
func (h *AccountSelfHandler) PreviewMyAccountDeletion(c *gin.Context) {
	ctx := c.Request.Context()
	user, ok := h.currentUser(c)
	if !ok {
		return
	}
	preview, err := h.deletion.Preview(ctx, user.ID)
	if err != nil {
		c.Error(deletionError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"tenants":      preview.Tenants,
		"has_password": service.HasUsablePassword(user),
		"two_factor":   user.TwoFactorEnabled,
	}})
}

// DeleteMyAccount godoc
// @Summary      Xoá tài khoản của tôi
// @Description  Xoá vĩnh viễn tài khoản đang đăng nhập: cần mật khẩu hiện tại, và mã 2FA (hoặc mã khôi phục) nếu đã bật; sai quá 5 lần trong 15 phút thì bị chặn (429). Tài khoản không có mật khẩu (OIDC) nhận email chứa liên kết xác nhận (1 giờ) thay vào đó. Từ chối với SuperAdmin, chủ sở hữu duy nhất và quản trị viên duy nhất của tổ chức còn thành viên khác. Xoá cuộc trò chuyện, tin nhắn, tệp đính kèm, bộ nhớ, thông báo, phiên đăng nhập, tư cách thành viên; tổ chức chỉ có mình người dùng bị xoá cùng kho tri thức (trừ kho đã chia sẻ); giữ đơn mua/hoá đơn và nhật ký kiểm toán. Email dùng lại được để đăng ký.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      deleteMyAccountRequest  true  "mật khẩu và mã 2FA"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "sai mật khẩu hoặc mã 2FA"
// @Failure      403      {object}  errors.AppError  "SuperAdmin"
// @Failure      409      {object}  errors.AppError  "chủ sở hữu / quản trị viên duy nhất của tổ chức còn thành viên"
// @Failure      429      {object}  errors.AppError  "sai quá nhiều lần"
// @Security     Bearer
// @Router       /auth/me/delete [post]
func (h *AccountSelfHandler) DeleteMyAccount(c *gin.Context) {
	ctx := c.Request.Context()
	user, ok := h.currentUser(c)
	if !ok {
		return
	}
	var req deleteMyAccountRequest
	_ = c.ShouldBindJSON(&req)

	if !service.HasUsablePassword(user) {
		if err := h.deletion.CheckDeletable(ctx, user.ID); err != nil {
			c.Error(deletionError(err))
			return
		}
		if err := h.accountEmail.RequestAccountDeletionLink(ctx, user.ID); err != nil {
			logger.Warnf(ctx, "[AccountSelf] deletion link for %s not sent: %v", user.ID, err)
			c.Error(changeEmailError(err))
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "mail_sent": true, "email": user.Email})
		return
	}

	key := "user:" + user.ID
	if h.reauth.Blocked(key) {
		c.Error(errors.NewTooManyRequestsError(errReauthTooMany))
		return
	}
	if err := h.deletion.VerifyReauth(ctx, user.ID, req.Password, req.TOTPCode); err != nil {
		switch {
		case stderrors.Is(err, service.ErrReauthPassword), stderrors.Is(err, service.ErrReauthTwoFactor):
			h.reauth.Fail(key)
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

// ConfirmAccountDeletion godoc
// @Summary      Xác nhận xoá tài khoản qua email
// @Description  Liên kết trong email xác nhận xoá của tài khoản không có mật khẩu (OIDC): xoá tài khoản theo cùng quy tắc. Liên kết hiệu lực 1 giờ; bị từ chối (quản trị viên duy nhất…) thì liên kết vẫn dùng được sau khi xử lý xong.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{token=string}  true  "token trong liên kết"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "liên kết không hợp lệ hoặc hết hạn"
// @Failure      409      {object}  errors.AppError  "chủ sở hữu / quản trị viên duy nhất của tổ chức còn thành viên"
// @Router       /auth/email/delete-account/confirm [post]
func (h *AccountSelfHandler) ConfirmAccountDeletion(c *gin.Context) {
	ctx := c.Request.Context()
	var req emailTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("token is required"))
		return
	}
	user, err := h.accountEmail.AccountDeletionTokenUser(ctx, req.Token)
	if err != nil {
		c.Error(emailFlowError(err))
		return
	}
	result, err := h.deletion.DeleteAccount(ctx, user.ID)
	if err != nil {
		logger.Warnf(ctx, "[AccountSelf] mailed deletion of %s refused or failed: %v", user.ID, err)
		c.Error(deletionError(err))
		return
	}
	details := deletionDetails(result)
	details["via"] = "mailed_link"
	h.emitAudit(ctx, types.AuditActionAccountDeleted, user.ID, "self", user.ID, details)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func deletionDetails(r *service.AccountDeletionResult) map[string]any {
	return map[string]any{
		"removed": r.Removed, "tenants_deleted": r.TenantsDeleted, "tenants_kept": r.TenantsKept,
		"kbs_deleted": r.KBsDeleted, "kbs_kept": r.KBsKept,
		"files_deleted": r.FilesDeleted, "files_failed": r.FilesFailed,
	}
}

// AdminDeleteUser godoc
// @Summary      SuperAdmin xoá tài khoản
// @Description  Xoá một tài khoản theo cùng quy tắc với tự xoá (từ chối SuperAdmin chưa bị thu hồi quyền, chủ sở hữu duy nhất và quản trị viên duy nhất của tổ chức còn thành viên khác).
// @Tags         Quản trị hệ thống
// @Produce      json
// @Param        user_id  path      string  true  "ID người dùng"
// @Success      200      {object}  map[string]any
// @Failure      403      {object}  errors.AppError  "tài khoản là SuperAdmin"
// @Failure      404      {object}  errors.AppError  "không có tài khoản"
// @Failure      409      {object}  errors.AppError  "chủ sở hữu / quản trị viên duy nhất của tổ chức còn thành viên"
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
	TOTPCode string `json:"totp_code"`
}

type confirmEmailChangeRequest struct {
	Token    string `json:"token"    binding:"required"`
	Password string `json:"password" binding:"required"`
}

// changeEmailError maps the change-email errors.
func changeEmailError(err error) *errors.AppError {
	var pending *service.EmailChangeRevertPendingError
	switch {
	case stderrors.Is(err, service.ErrEmailChangeTaken):
		return errors.NewConflictError(err.Error())
	case stderrors.As(err, &pending):
		return errors.NewConflictError(err.Error()).WithDetails(map[string]any{
			"reason": "revert_pending", "until": pending.Until,
		})
	case stderrors.Is(err, service.ErrEmailChangeInvalidAddress), stderrors.Is(err, service.ErrEmailChangeSame),
		stderrors.Is(err, service.ErrEmailChangeBadPassword), stderrors.Is(err, service.ErrEmailChangeNoPassword),
		stderrors.Is(err, service.ErrEmailChangeTwoFactor), stderrors.Is(err, service.ErrAccountHasPassword):
		return errors.NewBadRequestError(err.Error())
	case stderrors.Is(err, service.ErrEmailResendTooSoon):
		return errors.NewTooManyRequestsError(err.Error())
	default:
		return emailFlowError(err)
	}
}

func isReauthFailure(err error) bool {
	return stderrors.Is(err, service.ErrEmailChangeBadPassword) || stderrors.Is(err, service.ErrEmailChangeTwoFactor)
}

// RequestEmailChange godoc
// @Summary      Đổi email đăng nhập
// @Description  Gửi liên kết xác nhận tới địa chỉ MỚI (hiệu lực 24 giờ, dùng một lần); tài khoản chỉ đổi khi mở liên kết và nhập lại mật khẩu. Cần mật khẩu hiện tại, và mã 2FA nếu đã bật; sai quá 5 lần trong 15 phút thì bị chặn (429). Từ chối địa chỉ đã có tài khoản khác dùng (không phân biệt hoa thường). Báo lỗi 503 khi chưa cấu hình SMTP hoặc FRONTEND_BASE_URL. Tài khoản OIDC chưa có mật khẩu không đổi được email.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      changeMyEmailRequest  true  "email mới, mật khẩu, mã 2FA"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "email không hợp lệ, trùng email cũ, sai mật khẩu hoặc mã 2FA"
// @Failure      409      {object}  errors.AppError  "email đã có tài khoản khác dùng"
// @Failure      429      {object}  errors.AppError  "vừa gửi hoặc sai quá nhiều lần"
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
	key := "user:" + user.ID
	if h.reauth.Blocked(key) {
		c.Error(errors.NewTooManyRequestsError(errReauthTooMany))
		return
	}
	addr, err := h.accountEmail.RequestEmailChange(ctx, user.ID, req.NewEmail, req.Password, req.TOTPCode)
	if err != nil {
		if isReauthFailure(err) {
			h.reauth.Fail(key)
		}
		logger.Warnf(ctx, "[AccountSelf] email change of %s not started: %v", user.ID, err)
		c.Error(changeEmailError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "pending_email": addr})
}

// notifyEmailChanged writes the in-app notice of a moved account.
func (h *AccountSelfHandler) notifyEmailChanged(ctx context.Context, user *types.User, reverted bool) {
	if h.notifications == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{"email": user.Email, "reverted": reverted})
	title, body := "Email đăng nhập đã thay đổi",
		"Tài khoản của bạn giờ dùng địa chỉ "+user.Email+". Nếu không phải bạn thực hiện, hãy dùng liên kết trong email gửi tới địa chỉ cũ hoặc liên hệ quản trị viên ngay."
	if reverted {
		title, body = "Email đăng nhập đã được chuyển về địa chỉ cũ",
			"Tài khoản của bạn đã trở lại địa chỉ "+user.Email+". Hãy đặt lại mật khẩu nếu nghi ngờ có người khác đã dùng tài khoản."
	}
	if _, err := h.notifications.Create(ctx, &types.UserNotification{
		UserID: user.ID, Kind: types.UserNotificationEmailChanged, Title: title, Body: body,
		Payload:   types.JSON(payload),
		DedupeKey: fmt.Sprintf("email_changed:%s:%d", user.ID, time.Now().UnixNano()),
	}); err != nil {
		logger.Warnf(ctx, "[AccountSelf] email-changed notice for %s not created: %v", user.ID, err)
	}
}

// ConfirmEmailChange godoc
// @Summary      Xác nhận email mới
// @Description  Mở liên kết trong email gửi tới địa chỉ mới và nhập mật khẩu tài khoản: tài khoản chuyển sang địa chỉ đó (đã xác nhận), mọi phiên đăng nhập bị thu hồi, có thông báo trong ứng dụng, địa chỉ cũ nhận email kèm liên kết chuyển về (72 giờ). Sai mật khẩu không làm mất liên kết; sai quá 5 lần trong 15 phút thì bị chặn.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      confirmEmailChangeRequest  true  "token trong liên kết và mật khẩu"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "liên kết không hợp lệ/hết hạn hoặc sai mật khẩu"
// @Failure      409      {object}  errors.AppError  "địa chỉ đã có tài khoản khác dùng"
// @Failure      429      {object}  errors.AppError  "sai quá nhiều lần"
// @Router       /auth/email/change/confirm [post]
func (h *AccountSelfHandler) ConfirmEmailChange(c *gin.Context) {
	ctx := c.Request.Context()
	var req confirmEmailChangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("token and password are required"))
		return
	}
	key := "link:" + strings.TrimSpace(req.Token)
	if h.reauth.Blocked(key) {
		c.Error(errors.NewTooManyRequestsError(errReauthTooMany))
		return
	}
	change, err := h.accountEmail.ConfirmEmailChange(ctx, req.Token, req.Password)
	if err != nil {
		if isReauthFailure(err) {
			h.reauth.Fail(key)
		}
		logger.Warnf(ctx, "[AccountSelf] email change confirm failed: %v", err)
		c.Error(changeEmailError(err))
		return
	}
	user := change.User
	h.emitAudit(ctx, types.AuditActionAccountEmailChanged, user.ID, "self", user.ID, map[string]any{
		"via": "mailed_link", "old_email": change.OldEmail, "new_email": user.Email,
	})
	h.notifyEmailChanged(ctx, user, false)
	c.JSON(http.StatusOK, gin.H{"success": true, "email": user.Email, "user_id": user.ID})
}

// RevertEmailChange godoc
// @Summary      Chuyển email về địa chỉ cũ
// @Description  Liên kết gửi tới địa chỉ cũ sau khi đổi email (hiệu lực 72 giờ): tài khoản trở lại địa chỉ cũ, mọi phiên đăng nhập bị thu hồi và mọi liên kết đang chờ bị huỷ.
// @Tags         Xác thực
// @Accept       json
// @Produce      json
// @Param        request  body      object{token=string}  true  "token trong liên kết"
// @Success      200      {object}  map[string]any
// @Failure      400      {object}  errors.AppError  "liên kết không hợp lệ hoặc hết hạn"
// @Failure      409      {object}  errors.AppError  "địa chỉ cũ đã có tài khoản khác dùng"
// @Router       /auth/email/revert [post]
func (h *AccountSelfHandler) RevertEmailChange(c *gin.Context) {
	ctx := c.Request.Context()
	var req emailTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewValidationError("token is required"))
		return
	}
	change, err := h.accountEmail.RevertEmailChange(ctx, req.Token)
	if err != nil {
		logger.Warnf(ctx, "[AccountSelf] email revert failed: %v", err)
		c.Error(changeEmailError(err))
		return
	}
	user := change.User
	h.emitAudit(ctx, types.AuditActionAccountEmailChanged, user.ID, "self", user.ID, map[string]any{
		"via": "revert_link", "old_email": change.OldEmail, "new_email": user.Email,
	})
	h.notifyEmailChanged(ctx, user, true)
	c.JSON(http.StatusOK, gin.H{"success": true, "email": user.Email})
}
