package handler

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/service"
)

// Every invitation refusal names its case: a Vietnamese message the clients
// show as is, a reason for logs and support, and its own status.
func TestInvitationAppErrorIsSpecific(t *testing.T) {
	cases := []struct {
		err    error
		status int
		reason string
	}{
		{service.ErrInvitationNotFound, http.StatusNotFound, inviteReasonNotFound},
		{service.ErrInvitationForbidden, http.StatusForbidden, inviteReasonNotYours},
		{service.ErrInvitationNotPending, http.StatusConflict, inviteReasonNotPending},
		{service.ErrInvitationExpired, http.StatusConflict, inviteReasonExpired},
		{service.ErrInvitationTenantGone, http.StatusGone, inviteReasonOrgGone},
		{service.ErrPendingInvitationExists, http.StatusConflict, inviteReasonPending},
		{service.ErrAlreadyMember, http.StatusConflict, inviteReasonMember},
		{service.ErrAPIKeyCannotAssignAdmin, http.StatusForbidden, inviteReasonAPIKeyAdmin},
		{service.ErrOwnerRoleRetired, http.StatusBadRequest, inviteReasonBadRole},
		{service.ErrInvitationTokenInvalid, http.StatusGone, inviteReasonLinkInvalid},
		{fmt.Errorf("wrapped: %w", service.ErrInvitationExpired), http.StatusConflict, inviteReasonExpired},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		appErr, ok := invitationAppError(tc.err)
		if !ok {
			t.Fatalf("%v: not mapped", tc.err)
		}
		d, _ := appErr.Details.(invitationErrorDetails)
		if appErr.HTTPCode != tc.status || d.Reason != tc.reason {
			t.Errorf("%v → %d %q, want %d %q", tc.err, appErr.HTTPCode, d.Reason, tc.status, tc.reason)
		}
		if appErr.Message == "" || appErr.Message == tc.err.Error() {
			t.Errorf("%v: message is not the specific Vietnamese text: %q", tc.err, appErr.Message)
		}
		seen[appErr.Message] = true
	}
	if len(seen) < 10 {
		t.Errorf("messages are not distinct per case: %d distinct", len(seen))
	}
	if _, ok := invitationAppError(errors.New("db down")); ok {
		t.Error("an unknown error must stay a logged 500")
	}
}
