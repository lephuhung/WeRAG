package handler

import (
	"errors"
	"net/http"

	"github.com/Tencent/WeKnora/internal/application/service"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
)

// invitationErrorDetails names the case of a refused invitation request
// (error.details), so a person reporting it — and whoever reads the logs —
// can tell the cases apart without guessing from the HTTP status.
type invitationErrorDetails struct {
	Reason string `json:"reason"`
}

// Reasons of invitationErrorDetails.
const (
	inviteReasonNotFound      = "invitation_not_found"
	inviteReasonNotYours      = "invitation_not_yours"
	inviteReasonNotPending    = "invitation_not_pending"
	inviteReasonExpired       = "invitation_expired"
	inviteReasonOrgGone       = "invitation_org_gone"
	inviteReasonPending       = "invitation_already_pending"
	inviteReasonMember        = "already_member"
	inviteReasonAPIKeyAdmin   = "api_key_cannot_assign_admin"
	inviteReasonBadRole       = "invalid_role"
	inviteReasonLinkInvalid   = "invite_link_invalid"
	inviteReasonNotRegistered = "email_not_registered"
)

func inviteError(status int, code apperrors.ErrorCode, reason, message string) *apperrors.AppError {
	return (&apperrors.AppError{Code: code, Message: message, HTTPCode: status}).
		WithDetails(invitationErrorDetails{Reason: reason})
}

// emailNotRegisteredError: the invited address has no account yet.
func emailNotRegisteredError() *apperrors.AppError {
	return inviteError(http.StatusNotFound, apperrors.ErrNotFound, inviteReasonNotRegistered,
		"Email này chưa có tài khoản. Nhờ người đó đăng ký trước, hoặc gửi cho họ liên kết mời.")
}

// invitationAppError maps an invitation sentinel to a specific Vietnamese
// message (the web app and the Word add-in show a Vietnamese server message
// as is) with its reason; ok=false for any other error (the caller answers
// 500 and logs it).
func invitationAppError(err error) (*apperrors.AppError, bool) {
	switch {
	case errors.Is(err, service.ErrInvitationNotFound):
		return inviteError(http.StatusNotFound, apperrors.ErrNotFound, inviteReasonNotFound,
			"Không tìm thấy lời mời này: có thể nó đã bị xoá."), true
	case errors.Is(err, service.ErrInvitationForbidden):
		return inviteError(http.StatusForbidden, apperrors.ErrForbidden, inviteReasonNotYours,
			"Lời mời này gửi cho tài khoản khác. Hãy đăng nhập đúng tài khoản được mời."), true
	case errors.Is(err, service.ErrInvitationNotPending):
		return inviteError(http.StatusConflict, apperrors.ErrConflict, inviteReasonNotPending,
			"Lời mời này đã được xử lý trước đó (đã đồng ý, đã từ chối hoặc đã bị thu hồi)."), true
	case errors.Is(err, service.ErrInvitationExpired):
		return inviteError(http.StatusConflict, apperrors.ErrConflict, inviteReasonExpired,
			"Lời mời đã hết hạn (lời mời có hiệu lực 3 ngày). Nhờ quản trị tổ chức gửi lại."), true
	case errors.Is(err, service.ErrInvitationTenantGone):
		return inviteError(http.StatusGone, apperrors.ErrNotFound, inviteReasonOrgGone,
			"Tổ chức của lời mời này không còn tồn tại."), true
	case errors.Is(err, service.ErrPendingInvitationExists):
		return inviteError(http.StatusConflict, apperrors.ErrConflict, inviteReasonPending,
			"Người này đã có một lời mời đang chờ trả lời vào tổ chức. Thu hồi lời mời cũ nếu muốn gửi lại."), true
	case errors.Is(err, service.ErrAlreadyMember), errors.Is(err, service.ErrMembershipAlreadyExists):
		return inviteError(http.StatusConflict, apperrors.ErrConflict, inviteReasonMember,
			"Người này đã là thành viên của tổ chức."), true
	case errors.Is(err, service.ErrAPIKeyCannotAssignAdmin):
		return inviteError(http.StatusForbidden, apperrors.ErrForbidden, inviteReasonAPIKeyAdmin,
			"API key không được cấp vai trò quản trị; chỉ quản trị viên đăng nhập mới làm được."), true
	case errors.Is(err, service.ErrInvalidTenantRole), errors.Is(err, service.ErrOwnerRoleRetired):
		return inviteError(http.StatusBadRequest, apperrors.ErrBadRequest, inviteReasonBadRole,
			"Vai trò không hợp lệ: chỉ chọn Quản trị viên hoặc Thành viên."), true
	case errors.Is(err, service.ErrInvitationTokenInvalid):
		return inviteError(http.StatusGone, apperrors.ErrNotFound, inviteReasonLinkInvalid,
			"Liên kết mời không hợp lệ, đã hết hạn hoặc đã bị thu hồi."), true
	}
	return nil, false
}
