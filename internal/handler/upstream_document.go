package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/application/access"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// UpstreamDocumentHandler lets the web UI open a document of the upstream
// (central) legal store through THIS server: the browser never calls the
// upstream (plan §4.3). Readers are those of the platform public knowledge
// bases (access.CanReadUpstreamCorpus); API keys are refused by the router
// (no API-key policy is declared for these routes).
type UpstreamDocumentHandler struct {
	upstream interfaces.FederationUpstream
}

// NewUpstreamDocumentHandler creates the handler.
func NewUpstreamDocumentHandler(upstream interfaces.FederationUpstream) *UpstreamDocumentHandler {
	return &UpstreamDocumentHandler{upstream: upstream}
}

// UpstreamDocumentView is the data of GET /upstream/documents/:id: the
// upstream's reading with every id prefixed ("tw-"), plus the origin.
type UpstreamDocumentView struct {
	*types.FederationDocumentResponse
	Origin      string `json:"origin"`
	OriginLabel string `json:"origin_label"`
}

// UpstreamStatusView is the data of GET /upstream/status.
type UpstreamStatusView struct {
	// Enabled: this server has an upstream configured.
	Enabled bool `json:"enabled"`
	// Available: the link is believed up (no open circuit, the last call
	// did not fail after the last success). Read from the client's state;
	// the upstream is not called.
	Available bool `json:"available"`
}

// GetUpstreamDocument godoc
// @Summary      Đọc văn bản của Kho pháp luật trung ương
// @Description  Đọc văn bản ở máy chủ cấp trên qua máy chủ này; id có tiền tố "tw-" (từ kết quả tìm kiếm).
// @Description  Tham số như GET /federation/documents/{id} của máy chủ chính.
// @Tags         Liên máy chủ
// @Produce      json
// @Param        id      path  string true  "Mã văn bản hoặc đoạn, có tiền tố tw-"
// @Param        offset  query int    false "Vị trí bắt đầu theo thứ tự đọc"
// @Param        limit   query int    false "Số đoạn mỗi trang (tối đa 100)"
// @Param        query   query string false "Từ cần tìm trong văn bản"
// @Param        section query string false "Điều/Khoản/Điểm, ví dụ \"khoản 2 Điều 17\""
// @Param        context query int    false "Số đoạn lân cận khi id là đoạn (tối đa 5)"
// @Success      200 {object} UpstreamDocumentView
// @Router       /upstream/documents/{id} [get]
func (h *UpstreamDocumentHandler) GetUpstreamDocument(c *gin.Context) {
	ctx := c.Request.Context()
	if !access.CanReadUpstreamCorpus(ctx, types.CallerFromContext(ctx)) {
		c.Error(apperrors.NewForbiddenError("bạn không có quyền đọc văn bản của " + tools.UpstreamOriginLabel))
		return
	}
	id, ok := tools.NormalizeUpstreamID(c.Param("id"))
	if !ok {
		c.Error(apperrors.NewBadRequestError("mã này không phải văn bản của " + tools.UpstreamOriginLabel))
		return
	}
	if h.upstream == nil || !h.upstream.Enabled(ctx) {
		c.Error(apperrors.NewNotFoundError("máy chủ này không kết nối " + tools.UpstreamOriginLabel))
		return
	}
	params := types.FederationReadParams{
		Offset:  queryInt(c, "offset"),
		Limit:   queryInt(c, "limit"),
		Query:   c.Query("query"),
		Section: c.Query("section"),
		Context: queryInt(c, "context"),
	}
	resp, _, err := tools.FetchUpstreamDocument(ctx, h.upstream, id, params)
	if err != nil {
		logger.Warnf(ctx, "[Upstream] read %s failed: %v", id, err)
		switch {
		case errors.Is(err, types.ErrFederationUpstreamDisabled):
			c.Error(apperrors.NewNotFoundError("máy chủ này không kết nối " + tools.UpstreamOriginLabel))
		case tools.UpstreamFailureReason(err) == tools.UpstreamReasonRejected:
			c.Error(apperrors.NewNotFoundError("không tìm thấy văn bản ở " + tools.UpstreamOriginLabel))
		default:
			c.Error(apperrors.NewServiceUnavailableError("hiện chưa kết nối được " + tools.UpstreamOriginLabel +
				", vui lòng thử lại sau"))
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": UpstreamDocumentView{
		FederationDocumentResponse: resp,
		Origin:                     tools.UpstreamOrigin,
		OriginLabel:                tools.UpstreamOriginLabel,
	}})
}

// GetUpstreamStatus godoc
// @Summary      Trạng thái kết nối Kho pháp luật trung ương
// @Description  Cho dải cảnh báo trên giao diện chat; không gọi máy chủ cấp trên.
// @Tags         Liên máy chủ
// @Produce      json
// @Success      200 {object} UpstreamStatusView
// @Router       /upstream/status [get]
func (h *UpstreamDocumentHandler) GetUpstreamStatus(c *gin.Context) {
	ctx := c.Request.Context()
	view := UpstreamStatusView{}
	if h.upstream != nil && h.upstream.Enabled(ctx) {
		view.Enabled = true
		view.Available = upstreamAvailable(h.upstream.Status(ctx))
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": view})
}

// upstreamAvailable reads the link state: up unless the circuit is open or
// the last failure is newer than the last success.
func upstreamAvailable(st types.FederationUpstreamStatus) bool {
	if st.CircuitOpen {
		return false
	}
	if st.LastErrorAt == nil {
		return true
	}
	return st.LastOKAt != nil && st.LastOKAt.After(*st.LastErrorAt)
}
