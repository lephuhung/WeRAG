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

// ReferralHandler serves the referral pages ("Giới thiệu"): the public code
// check, the signed-in person's code, balance, ledger and referees, binding
// a code, and the SuperAdmin overview, ledger and manual adjustment.
type ReferralHandler struct {
	referrals interfaces.ReferralService
}

// NewReferralHandler creates the handler.
func NewReferralHandler(referrals interfaces.ReferralService) *ReferralHandler {
	return &ReferralHandler{referrals: referrals}
}

// referralUser is the signed-in human, false (and an error set) otherwise.
func referralUser(c *gin.Context) (string, bool) {
	uid, _ := types.UserIDFromContext(c.Request.Context())
	if uid == "" || types.IsSyntheticUserID(uid) {
		c.Error(apperrors.NewForbiddenError("sign in with a personal account to use referrals"))
		return "", false
	}
	return uid, true
}

func referralPaging(c *gin.Context) (int, int) {
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("page_size"))
	return page, size
}

// PublicCheck godoc
// @Summary      Whether a referral code can be used (no account needed)
// @Tags         Giới thiệu
// @Param        code query string true "referral code"
// @Success      200 {object} map[string]interface{}
// @Router       /public/referral/check [get]
func (h *ReferralHandler) PublicCheck(c *gin.Context) {
	valid := h.referrals.CheckCode(c.Request.Context(), c.Query("code"))
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"valid": valid}})
}

// Me godoc
// @Summary      My referral code, reward balance and referrer
// @Tags         Giới thiệu
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/referral [get]
func (h *ReferralHandler) Me(c *gin.Context) {
	uid, ok := referralUser(c)
	if !ok {
		return
	}
	out, err := h.referrals.Summary(c.Request.Context(), uid)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// MyLedger godoc
// @Summary      My reward balance movements, newest first
// @Tags         Giới thiệu
// @Param        page query int false "page (from 1)"
// @Param        page_size query int false "rows per page (max 100)"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/referral/ledger [get]
func (h *ReferralHandler) MyLedger(c *gin.Context) {
	uid, ok := referralUser(c)
	if !ok {
		return
	}
	page, size := referralPaging(c)
	out, err := h.referrals.Ledger(c.Request.Context(), uid, page, size, false)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// MyReferees godoc
// @Summary      The accounts I referred (names masked)
// @Tags         Giới thiệu
// @Param        page query int false "page (from 1)"
// @Param        page_size query int false "rows per page (max 100)"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/referral/referees [get]
func (h *ReferralHandler) MyReferees(c *gin.Context) {
	uid, ok := referralUser(c)
	if !ok {
		return
	}
	page, size := referralPaging(c)
	out, err := h.referrals.Referees(c.Request.Context(), uid, page, size)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

type referralBindRequest struct {
	Code string `json:"code"`
}

// Bind godoc
// @Summary      Enter a referral code on an existing account
// @Description  Refusals carry details.reason: referral_disabled, code_not_found, own_code, already_bound, has_paid_order, bind_window_passed, cycle.
// @Tags         Giới thiệu
// @Accept       json
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /me/referral/bind [post]
func (h *ReferralHandler) Bind(c *gin.Context) {
	uid, ok := referralUser(c)
	if !ok {
		return
	}
	var req referralBindRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid body").WithDetails(err.Error()))
		return
	}
	out, err := h.referrals.Bind(c.Request.Context(), uid, req.Code)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// AdminList godoc
// @Summary      Referral overview (SuperAdmin)
// @Tags         Giới thiệu
// @Param        q query string false "username, email or code"
// @Param        page query int false "page (from 1)"
// @Param        page_size query int false "rows per page (max 100)"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/referrals [get]
func (h *ReferralHandler) AdminList(c *gin.Context) {
	page, size := referralPaging(c)
	out, err := h.referrals.AdminList(c.Request.Context(), strings.TrimSpace(c.Query("q")), page, size)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

// AdminLedger godoc
// @Summary      One account's reward ledger (SuperAdmin, names unmasked)
// @Tags         Giới thiệu
// @Param        user_id path string true "user id"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/referrals/{user_id}/ledger [get]
func (h *ReferralHandler) AdminLedger(c *gin.Context) {
	page, size := referralPaging(c)
	out, err := h.referrals.Ledger(c.Request.Context(), c.Param("user_id"), page, size, true)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": out})
}

type referralAdjustRequest struct {
	AmountVND int64  `json:"amount_vnd"`
	Note      string `json:"note"`
}

// AdminAdjust godoc
// @Summary      Add or take reward balance by hand (SuperAdmin; note required)
// @Tags         Giới thiệu
// @Accept       json
// @Param        user_id path string true "user id"
// @Success      200 {object} map[string]interface{}
// @Security     Bearer
// @Router       /system/admin/usage/referrals/{user_id}/adjust [post]
func (h *ReferralHandler) AdminAdjust(c *gin.Context) {
	var req referralAdjustRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid body").WithDetails(err.Error()))
		return
	}
	adminID, _ := types.UserIDFromContext(c.Request.Context())
	balance, err := h.referrals.Adjust(c.Request.Context(), c.Param("user_id"), req.AmountVND, req.Note, adminID)
	if err != nil {
		usageAdminFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"balance_vnd": balance}})
}
