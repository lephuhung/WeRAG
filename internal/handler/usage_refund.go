package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// UsageRefundHandler serves refunds of paid orders: the buyer side asks,
// writes in the refund thread (payout details) and may withdraw; the
// SuperAdmin side reviews, approves (the amount is then held), rejects,
// marks the transfer made, cancels. The service checks who may do what;
// the handler only says who the caller is.
type UsageRefundHandler struct {
	refunds interfaces.UsageRefundService
}

// NewUsageRefundHandler creates the handler.
func NewUsageRefundHandler(refunds interfaces.UsageRefundService) *UsageRefundHandler {
	return &UsageRefundHandler{refunds: refunds}
}

// refundActor is the caller as the refund service sees it.
func refundActor(c *gin.Context) types.UsageRefundActor {
	ctx := c.Request.Context()
	uid, _ := types.UserIDFromContext(ctx)
	if types.IsSyntheticUserID(uid) {
		uid = ""
	}
	a := types.UsageRefundActor{UserID: uid, SuperAdmin: types.IsSystemAdminFromContext(ctx)}
	if tenantID, ok := types.TenantIDFromContext(ctx); ok {
		a.TenantID = tenantID
		a.TenantAdmin = types.CallerFromContext(ctx).Role.IsTenantAdmin()
	}
	return a
}

func (h *UsageRefundHandler) reply(c *gin.Context, data any, err error) {
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func bindOptional(c *gin.Context, v any) bool {
	if c.Request.ContentLength == 0 {
		return true
	}
	if err := c.ShouldBindJSON(v); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid body").WithDetails(err.Error()))
		return false
	}
	return true
}

// ListMine godoc
// @Summary      Refunds of my personal package or of my organization's (as its admin)
// @Tags         Thanh toán
// @Param        scope query string true "tenant or user"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /billing/refunds [get]
func (h *UsageRefundHandler) ListMine(c *gin.Context) {
	a := refundActor(c)
	scopeType := strings.TrimSpace(c.Query("scope"))
	scopeID := a.UserID
	if scopeType == types.UsageScopeTenant {
		scopeID = strconv.FormatUint(a.TenantID, 10)
	} else if scopeType != types.UsageScopeUser {
		c.Error(apperrors.NewBadRequestError("scope must be tenant or user"))
		return
	}
	list, err := h.refunds.ListForScope(c.Request.Context(), a, scopeType, scopeID)
	h.reply(c, list, err)
}

// QuoteOrder godoc
// @Summary      What a refund of a paid order would be now (breakdown, or why not)
// @Tags         Thanh toán
// @Param        code path string true "order code"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /billing/orders/{code}/refund-quote [get]
func (h *UsageRefundHandler) QuoteOrder(c *gin.Context) {
	q, err := h.refunds.QuoteByCode(c.Request.Context(), refundActor(c), c.Param("code"))
	h.reply(c, q, err)
}

// RequestOrder godoc
// @Summary      Ask for a refund of a paid order
// @Description  409 with details.reason when the amount cannot be computed (refund_no_token_quota, refund_order_kind, refund_later_order, …) or a refund of the order is open (refund_open).
// @Tags         Thanh toán
// @Accept       json
// @Param        code path string                   true  "order code"
// @Param        body body types.UsageRefundRequest false "reason"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /billing/orders/{code}/refund [post]
func (h *UsageRefundHandler) RequestOrder(c *gin.Context) {
	var req types.UsageRefundRequest
	if !bindOptional(c, &req) {
		return
	}
	v, err := h.refunds.RequestByCode(c.Request.Context(), refundActor(c), c.Param("code"), req)
	h.reply(c, v, err)
}

// Get godoc
// @Summary      One refund with its thread
// @Tags         Thanh toán
// @Param        id path string true "refund id"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /billing/refunds/{id} [get]
func (h *UsageRefundHandler) Get(c *gin.Context) {
	v, err := h.refunds.Get(c.Request.Context(), refundActor(c), c.Param("id"))
	h.reply(c, v, err)
}

// PostMessage godoc
// @Summary      Write in a refund's thread (the requester may add payout details)
// @Tags         Thanh toán
// @Accept       json
// @Param        id   path string                        true "refund id"
// @Param        body body types.UsageRefundMessageInput true "message"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /billing/refunds/{id}/messages [post]
func (h *UsageRefundHandler) PostMessage(c *gin.Context) {
	var in types.UsageRefundMessageInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid message body").WithDetails(err.Error()))
		return
	}
	v, err := h.refunds.PostMessage(c.Request.Context(), refundActor(c), c.Param("id"), in)
	h.reply(c, v, err)
}

// Cancel godoc
// @Summary      Withdraw a refund request not decided yet (SuperAdmin: also a held refund, with a reason)
// @Tags         Thanh toán
// @Accept       json
// @Param        id   path string                    true  "refund id"
// @Param        body body types.UsageRefundDecision false "reason"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /billing/refunds/{id}/cancel [post]
func (h *UsageRefundHandler) Cancel(c *gin.Context) {
	var d types.UsageRefundDecision
	if !bindOptional(c, &d) {
		return
	}
	v, err := h.refunds.Cancel(c.Request.Context(), refundActor(c), c.Param("id"), d)
	h.reply(c, v, err)
}

// ---- SuperAdmin ---------------------------------------------------------------

// AdminList godoc
// @Summary      Refund queue (SuperAdmin)
// @Tags         Gói sử dụng
// @Param        status query string false "open|requested|awaiting_payout_info|paid|rejected|cancelled"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/refunds [get]
func (h *UsageRefundHandler) AdminList(c *gin.Context) {
	list, err := h.refunds.List(c.Request.Context(), refundActor(c), types.UsageRefundFilter{
		Status: strings.TrimSpace(c.Query("status")), Limit: 500,
	})
	h.reply(c, list, err)
}

// AdminSummary godoc
// @Summary      Refunds to handle and money held (SuperAdmin)
// @Tags         Gói sử dụng
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/refunds/summary [get]
func (h *UsageRefundHandler) AdminSummary(c *gin.Context) {
	s, err := h.refunds.Summary(c.Request.Context(), refundActor(c))
	h.reply(c, s, err)
}

// AdminQuoteOrder godoc
// @Summary      What a refund of an order would be now (SuperAdmin)
// @Tags         Gói sử dụng
// @Param        id path string true "order id"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/orders/{id}/refund-quote [get]
func (h *UsageRefundHandler) AdminQuoteOrder(c *gin.Context) {
	q, err := h.refunds.Quote(c.Request.Context(), refundActor(c), c.Param("id"))
	h.reply(c, q, err)
}

// AdminRequestOrder godoc
// @Summary      Open a refund of an order for its buyer (SuperAdmin)
// @Tags         Gói sử dụng
// @Accept       json
// @Param        id   path string                   true  "order id"
// @Param        body body types.UsageRefundRequest false "reason"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/orders/{id}/refund [post]
func (h *UsageRefundHandler) AdminRequestOrder(c *gin.Context) {
	var req types.UsageRefundRequest
	if !bindOptional(c, &req) {
		return
	}
	v, err := h.refunds.Request(c.Request.Context(), refundActor(c), c.Param("id"), req)
	h.reply(c, v, err)
}

// AdminApprove godoc
// @Summary      Approve a refund (SuperAdmin)
// @Description  Recomputes the amount, ends what the order bought and holds the amount until it is marked paid.
// @Tags         Gói sử dụng
// @Param        id path string true "refund id"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/refunds/{id}/approve [post]
func (h *UsageRefundHandler) AdminApprove(c *gin.Context) {
	v, err := h.refunds.Approve(c.Request.Context(), refundActor(c), c.Param("id"))
	h.reply(c, v, err)
}

// AdminReject godoc
// @Summary      Reject a refund request (SuperAdmin, reason required)
// @Tags         Gói sử dụng
// @Accept       json
// @Param        id   path string                    true "refund id"
// @Param        body body types.UsageRefundDecision true "reason"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/refunds/{id}/reject [post]
func (h *UsageRefundHandler) AdminReject(c *gin.Context) {
	var d types.UsageRefundDecision
	if !bindOptional(c, &d) {
		return
	}
	v, err := h.refunds.Reject(c.Request.Context(), refundActor(c), c.Param("id"), d)
	h.reply(c, v, err)
}

// AdminMarkPaid godoc
// @Summary      Record the transfer made outside the system (SuperAdmin)
// @Tags         Gói sử dụng
// @Accept       json
// @Param        id   path string                   true "refund id"
// @Param        body body types.UsageRefundPayment true "transfer reference and date"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/refunds/{id}/paid [post]
func (h *UsageRefundHandler) AdminMarkPaid(c *gin.Context) {
	var p types.UsageRefundPayment
	if !bindOptional(c, &p) {
		return
	}
	v, err := h.refunds.MarkPaid(c.Request.Context(), refundActor(c), c.Param("id"), p)
	h.reply(c, v, err)
}
