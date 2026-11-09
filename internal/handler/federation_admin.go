package handler

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// FederationAdminHandler serves the SuperAdmin side of a provincial
// server's link to its upstream server (/system/admin/federation/...): the
// link state, a connection test and the catalogue sync.
type FederationAdminHandler struct {
	upstream interfaces.FederationUpstream
	sync     interfaces.FederationSyncService
	catalog  interfaces.LegalCatalogRepository
	settings interfaces.SystemSettingService
}

// NewFederationAdminHandler creates the handler.
func NewFederationAdminHandler(upstream interfaces.FederationUpstream, sync interfaces.FederationSyncService,
	catalog interfaces.LegalCatalogRepository, settings interfaces.SystemSettingService,
) *FederationAdminHandler {
	return &FederationAdminHandler{upstream: upstream, sync: sync, catalog: catalog, settings: settings}
}

// federationSettingsView are the federation.* settings, the key masked.
type federationSettingsView struct {
	UpstreamURL string `json:"upstream_url"`
	// UpstreamKey is masked ("••••••••" + last 4 characters, "" when unset).
	UpstreamKey       string `json:"upstream_key"`
	UpstreamKeySet    bool   `json:"upstream_key_set"`
	UpstreamTimeoutMS int64  `json:"upstream_timeout_ms"`
	SyncTime          string `json:"sync_time"`
}

// federationProbeResult is one live Health call.
type federationProbeResult struct {
	OK        bool                    `json:"ok"`
	Health    *types.FederationHealth `json:"health,omitempty"`
	Error     string                  `json:"error,omitempty"`
	ErrorKind string                  `json:"error_kind,omitempty"`
}

// federationStatusResponse answers GET /system/admin/federation/status.
type federationStatusResponse struct {
	Upstream  types.FederationUpstreamStatus `json:"upstream"`
	Probe     *federationProbeResult         `json:"probe,omitempty"`
	Sync      *types.FederationSyncState     `json:"sync"`
	Catalogue *types.LegalOriginCounts       `json:"catalogue"`
	Settings  federationSettingsView         `json:"settings"`
}

func (h *FederationAdminHandler) settingsView(ctx context.Context) federationSettingsView {
	v := federationSettingsView{
		UpstreamURL: h.settings.GetString(ctx, types.FederationUpstreamURLSetting, "", ""),
		UpstreamTimeoutMS: h.settings.GetInt(ctx, types.FederationUpstreamTimeoutSetting, "",
			types.FederationUpstreamTimeoutDefaultMS),
		SyncTime: h.settings.GetString(ctx, types.FederationSyncTimeSetting, "", types.FederationSyncTimeDefault),
	}
	// masked exactly like every Secret setting (billing.webhook_secret)
	if row, err := h.settings.Get(ctx, types.FederationUpstreamKeySetting); err == nil && row != nil {
		_ = json.Unmarshal(row.Value, &v.UpstreamKey)
	}
	v.UpstreamKeySet = v.UpstreamKey != ""
	return v
}

func (h *FederationAdminHandler) probe(ctx context.Context) *federationProbeResult {
	health, err := h.upstream.Health(federation.WithBreakerBypass(ctx))
	if err != nil {
		res := &federationProbeResult{Error: err.Error()}
		var fe *types.FederationUpstreamError
		switch {
		case stderrors.As(err, &fe):
			res.ErrorKind = fe.Kind
		case stderrors.Is(err, types.ErrFederationUpstreamDisabled):
			res.ErrorKind = "disabled"
			res.Error = "chưa cấu hình máy chủ cấp trên"
		}
		return res
	}
	return &federationProbeResult{OK: true, Health: health}
}

// Status godoc
// @Summary      Trạng thái kết nối máy chủ cấp trên
// @Description  Trạng thái liên kết với máy chủ cấp trên (lần gọi được/lỗi gần nhất, ngắt mạch, phiên bản), lượt
// @Description  đồng bộ danh mục gần nhất, số dòng danh mục theo nguồn và các cài đặt federation.* (khoá đã che).
// @Description  probe=1 gọi thử /federation/health ngay (bỏ qua ngắt mạch). Chỉ SuperAdmin.
// @Tags         system
// @Produce      json
// @Param        probe query string false "1 = gọi thử máy chủ cấp trên"
// @Success      200 {object} federationStatusResponse
// @Router       /system/admin/federation/status [get]
func (h *FederationAdminHandler) Status(c *gin.Context) {
	ctx := c.Request.Context()
	resp := federationStatusResponse{Settings: h.settingsView(ctx)}
	if p := c.Query("probe"); p == "1" || p == "true" {
		resp.Probe = h.probe(ctx)
	}
	// after the probe, so the status reflects it
	resp.Upstream = h.upstream.Status(ctx)
	st, err := h.sync.State(ctx)
	if err != nil {
		c.Error(errors.NewInternalServerError("không đọc được trạng thái đồng bộ").WithDetails(err.Error()))
		return
	}
	resp.Sync = st
	counts, err := h.catalog.CountByOrigin(ctx)
	if err != nil {
		c.Error(errors.NewInternalServerError("không đếm được danh mục").WithDetails(err.Error()))
		return
	}
	resp.Catalogue = counts
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

// federationSyncRequest is the body of POST /system/admin/federation/sync.
type federationSyncRequest struct {
	// Force applies a snapshot the shrink guard would refuse.
	Force bool `json:"force"`
}

// Sync godoc
// @Summary      Đồng bộ danh mục ngay
// @Description  Bắt đầu đồng bộ danh mục pháp lý từ máy chủ cấp trên ở nền và trả ngay trạng thái. force=true áp
// @Description  dụng cả bản chụp nhỏ hơn một nửa danh mục đang lưu. 409 khi đang có lượt đồng bộ khác. Chỉ SuperAdmin.
// @Tags         system
// @Accept       json
// @Produce      json
// @Param        request body federationSyncRequest false "force"
// @Success      200 {object} types.FederationSyncState
// @Router       /system/admin/federation/sync [post]
func (h *FederationAdminHandler) Sync(c *gin.Context) {
	ctx := c.Request.Context()
	var req federationSyncRequest
	if err := c.ShouldBindJSON(&req); err != nil && !stderrors.Is(err, io.EOF) {
		c.Error(errors.NewBadRequestError("thân yêu cầu không hợp lệ").WithDetails(err.Error()))
		return
	}
	st, err := h.sync.Start(logger.CloneContext(ctx), req.Force)
	switch {
	case stderrors.Is(err, types.ErrFederationSyncRunning):
		c.Error(errors.NewConflictError(types.ErrFederationSyncRunning.Error()))
		return
	case stderrors.Is(err, types.ErrFederationUpstreamDisabled):
		c.Error(errors.NewBadRequestError("chưa cấu hình máy chủ cấp trên (federation.upstream_url và federation.upstream_key)"))
		return
	case err != nil:
		c.Error(errors.NewInternalServerError("không bắt đầu được đồng bộ").WithDetails(err.Error()))
		return
	}
	logger.Infof(ctx, "[Federation] manual catalogue sync started (force=%v)", req.Force)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": st})
}

// Test godoc
// @Summary      Thử kết nối máy chủ cấp trên
// @Description  Gọi /federation/health của máy chủ cấp trên một lần (bỏ qua ngắt mạch): trả phiên bản và số dòng
// @Description  danh mục, hoặc lỗi đã phân loại (error_kind: network, timeout, server_error, rate_limited,
// @Description  key_rejected, bad_response, disabled). Chỉ SuperAdmin.
// @Tags         system
// @Produce      json
// @Success      200 {object} federationProbeResult
// @Router       /system/admin/federation/test [post]
func (h *FederationAdminHandler) Test(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": h.probe(c.Request.Context())})
}
