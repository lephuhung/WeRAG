package handler

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/ratelimit"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	federationRateLimitKeyPrefix = "federation:ratelimit:"
	// gin context keys set by the handlers for the request log line
	federationResultCountKey = "federation_result_count"
	federationPeerKey        = "federation_peer"
)

// FederationHandler serves the read-only API a central server offers to
// provincial servers (/api/v1/federation/..., contract
// types.FederationContractVersion). Every route is behind Guard: an API key
// of the platform organization with the federation capability (or full
// access), a per-key rate limit and one log line per call.
type FederationHandler struct {
	svc     interfaces.FederationService
	limiter *ratelimit.Limiter
}

// NewFederationHandler creates the handler. redisClient may be nil (the
// limiter then counts per process).
func NewFederationHandler(svc interfaces.FederationService, redisClient *redis.Client) *FederationHandler {
	limiter := ratelimit.New(redisClient, federationRateLimitKeyPrefix, time.Minute, "")
	// The handler lives for the whole process; the cleanup never stops.
	go limiter.StartCleanup(make(chan struct{}))
	return &FederationHandler{svc: svc, limiter: limiter}
}

// federationCallerAllowed: only a machine peer — an API key acting in the
// platform organization (a tenant key of types.PlatformTenantID; platform-
// scope keys cannot carry the federation capability, see
// SystemHandler.CreatePlatformAPIKey) that carries the federation
// capability or full access. The route policy already required one of the
// two; it is checked again here so the rule does not hang on one table.
func federationCallerAllowed(c *gin.Context) (types.TenantAPIKeyScope, bool, string) {
	ctx := c.Request.Context()
	scope, isKey := types.TenantAPIKeyScopeFromContext(ctx)
	if !isKey {
		return scope, false, "chỉ máy chủ liên kết (khoá API liên máy chủ) được gọi API này"
	}
	if types.CallerFromContext(ctx).TenantID != types.PlatformTenantID {
		return scope, false, "chỉ khoá API của tổ chức nền tảng được gọi API liên máy chủ"
	}
	if !scope.FullAccess && !scope.HasCapability(types.APIKeyCapabilityFederation) {
		return scope, false, "khoá API thiếu quyền federation"
	}
	return scope, true, ""
}

// Guard authorizes the peer, applies its rate limit and logs the call:
// peer key, route, status, latency, result count. The query text is logged
// only at debug level, by the handler.
func (h *FederationHandler) Guard() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		start := time.Now()
		scope, ok, reason := federationCallerAllowed(c)
		route := c.Request.Method + " " + c.FullPath()
		if !ok {
			logger.Warnf(ctx, "[Federation] refused key=%d name=%q route=%s: %s", scope.KeyID, scope.Name, route, reason)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "error": reason})
			return
		}
		keyID := strconv.FormatUint(scope.KeyID, 10)
		if !h.limiter.Allow(ctx, keyID, h.svc.RateLimitPerMinute(ctx)) {
			logger.Warnf(ctx, "[Federation] rate limited key=%d name=%q route=%s", scope.KeyID, scope.Name, route)
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"success": false, "error": "vượt giới hạn tần suất của máy chủ liên kết, thử lại sau ít phút",
			})
			return
		}
		c.Set(federationPeerKey, types.FederationPeer{KeyID: scope.KeyID, Name: scope.Name})
		c.Next()
		results := -1
		if v, ok := c.Get(federationResultCountKey); ok {
			results, _ = v.(int)
		}
		outcome := "ok"
		if len(c.Errors) > 0 {
			outcome = federationErrorOutcome(c.Errors.Last().Err)
		}
		logger.Infof(ctx, "[Federation] key=%d name=%q route=%s latency_ms=%d results=%d %s",
			scope.KeyID, scope.Name, route, time.Since(start).Milliseconds(), results, outcome)
	}
}

// federationErrorOutcome names a failed call in the Guard's line: the app
// error's HTTP status, code and message — never its details, which may
// carry the request's own text or a lower layer's error.
func federationErrorOutcome(err error) string {
	var appErr *errors.AppError
	if stderrors.As(err, &appErr) {
		return fmt.Sprintf("failed status=%d code=%d message=%q", appErr.HTTPCode, appErr.Code, appErr.Message)
	}
	if err == nil {
		return "failed"
	}
	return "failed: " + err.Error()
}

func federationPeer(c *gin.Context) types.FederationPeer {
	if v, ok := c.Get(federationPeerKey); ok {
		if p, ok := v.(types.FederationPeer); ok {
			return p
		}
	}
	return types.FederationPeer{}
}

// FederationSearch godoc
// @Summary      Tìm kiếm liên máy chủ
// @Description  Máy chủ cấp dưới tìm trong các kho tri thức công khai của nền tảng bằng chính công cụ
// @Description  search_knowledge của trợ lý (có mở rộng quan hệ pháp lý và lời văn hiện hành, không chặn
// @Description  viết tắt: câu truy vấn đã được giải viết tắt ở máy gửi). Trả các đoạn văn có cấu trúc để máy
// @Description  gửi gộp và xếp hạng lại: tối đa limit đoạn đã xếp hạng (mặc định và trần 10), sau đó thêm tối đa
// @Description  4 đoạn của văn bản liên quan (thay thế, hướng dẫn, sửa đổi). Khoá API của tổ chức nền tảng có
// @Description  quyền federation.
// @Tags         Liên máy chủ
// @Accept       json
// @Produce      json
// @Param        request body types.FederationSearchRequest true "query, mode, limit"
// @Success      200 {object} types.FederationSearchResponse
// @Security     ApiKeyAuth
// @Router       /federation/search [post]
func (h *FederationHandler) Search(c *gin.Context) {
	ctx := c.Request.Context()
	var req types.FederationSearchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("thân yêu cầu không hợp lệ").WithDetails(err.Error()))
		return
	}
	logger.Debugf(ctx, "[Federation] search query=%q mode=%s limit=%d", req.Query, req.Mode, req.Limit)
	resp, err := h.svc.Search(ctx, &req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set(federationResultCountKey, resp.Count)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

// FederationReadDocument godoc
// @Summary      Đọc văn bản liên máy chủ
// @Description  Đọc một văn bản (id tài liệu hoặc id chunk) của kho công khai theo trang (offset, limit),
// @Description  tìm trong văn bản (query) hoặc lấy một Điều/Khoản/Điểm (section), bằng công cụ read_document /
// @Description  search_document_section của trợ lý, có lời văn hiện hành. Văn bản ngoài kho công khai: 404.
// @Tags         Liên máy chủ
// @Produce      json
// @Param        id      path  string true  "ID tài liệu hoặc ID chunk"
// @Param        offset  query int    false "Vị trí bắt đầu theo thứ tự đọc"
// @Param        limit   query int    false "Số chunk (tối đa 100)"
// @Param        query   query string false "Từ cần tìm trong văn bản"
// @Param        section query string false "Điều/Khoản/Điểm, ví dụ \"khoản 2 Điều 17\""
// @Param        context query int    false "Số chunk lân cận khi id là chunk (tối đa 5)"
// @Success      200 {object} types.FederationDocumentResponse
// @Security     ApiKeyAuth
// @Router       /federation/documents/{id} [get]
func (h *FederationHandler) ReadDocument(c *gin.Context) {
	ctx := c.Request.Context()
	params := types.FederationReadParams{
		Offset:  queryInt(c, "offset"),
		Limit:   queryInt(c, "limit"),
		Query:   c.Query("query"),
		Section: c.Query("section"),
		Context: queryInt(c, "context"),
	}
	logger.Debugf(ctx, "[Federation] read id=%s query=%q section=%q", c.Param("id"), params.Query, params.Section)
	resp, err := h.svc.ReadDocument(ctx, c.Param("id"), params)
	if err != nil {
		c.Error(err)
		return
	}
	if chunks, ok := resp.Data["chunks"].([]map[string]interface{}); ok {
		c.Set(federationResultCountKey, len(chunks))
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

// FederationCatalogueDocuments godoc
// @Summary      Bản chụp danh mục văn bản pháp luật
// @Description  Một trang của bản chụp toàn bộ legal_documents, phân trang theo khoá: after = next_after
// @Description  của trang trước (trống ở trang đầu), limit tối đa 5000. next_after trống là trang cuối.
// @Tags         Liên máy chủ
// @Produce      json
// @Param        after query string false "next_after của trang trước"
// @Param        limit query int    false "Số dòng (mặc định 1000, tối đa 5000)"
// @Success      200 {object} types.FederationDocumentsPage
// @Security     ApiKeyAuth
// @Router       /federation/catalogue/documents [get]
func (h *FederationHandler) CatalogueDocuments(c *gin.Context) {
	page, err := h.svc.CatalogueDocuments(c.Request.Context(), c.Query("after"), queryInt(c, "limit"))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set(federationResultCountKey, page.Count)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

// FederationCatalogueRelations godoc
// @Summary      Bản chụp quan hệ văn bản pháp luật
// @Description  Một trang của bản chụp toàn bộ legal_document_relations theo (from_id, to_id, relation);
// @Description  after là con trỏ mờ next_after của trang trước.
// @Tags         Liên máy chủ
// @Produce      json
// @Param        after query string false "next_after của trang trước"
// @Param        limit query int    false "Số dòng (mặc định 1000, tối đa 5000)"
// @Success      200 {object} types.FederationRelationsPage
// @Security     ApiKeyAuth
// @Router       /federation/catalogue/relations [get]
func (h *FederationHandler) CatalogueRelations(c *gin.Context) {
	page, err := h.svc.CatalogueRelations(c.Request.Context(), c.Query("after"), queryInt(c, "limit"))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set(federationResultCountKey, page.Count)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

// FederationCatalogueHoldings godoc
// @Summary      Danh sách văn bản có toàn văn
// @Description  Một trang các văn bản danh mục mà máy chủ này có toàn văn (liên kết pháp lý đã duyệt của tài
// @Description  liệu còn sống trong kho công khai), theo knowledge_id.
// @Tags         Liên máy chủ
// @Produce      json
// @Param        after query string false "next_after của trang trước"
// @Param        limit query int    false "Số dòng (mặc định 1000, tối đa 5000)"
// @Success      200 {object} types.FederationHoldingsPage
// @Security     ApiKeyAuth
// @Router       /federation/catalogue/holdings [get]
func (h *FederationHandler) CatalogueHoldings(c *gin.Context) {
	page, err := h.svc.CatalogueHoldings(c.Request.Context(), c.Query("after"), queryInt(c, "limit"))
	if err != nil {
		c.Error(err)
		return
	}
	c.Set(federationResultCountKey, page.Count)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

// FederationHealth godoc
// @Summary      Tình trạng máy chủ liên kết
// @Description  Phiên bản hợp đồng, phiên bản máy chủ, số dòng của ba bản chụp danh mục (để máy gửi kiểm tra
// @Description  bản chụp đủ) và thời điểm bản vbpl.vn mới nhất.
// @Tags         Liên máy chủ
// @Produce      json
// @Success      200 {object} types.FederationHealth
// @Security     ApiKeyAuth
// @Router       /federation/health [get]
func (h *FederationHandler) Health(c *gin.Context) {
	health, err := h.svc.Health(c.Request.Context())
	if err != nil {
		c.Error(err)
		return
	}
	health.ServerVersion, health.ServerCommit = Version, CommitID
	c.JSON(http.StatusOK, gin.H{"success": true, "data": health})
}

// FederationFileRequest godoc
// @Summary      Báo thiếu văn bản trung ương
// @Description  Máy chủ cấp dưới báo một số hiệu văn bản chưa có toàn văn: ghi vào hàng đề nghị bổ sung văn
// @Description  bản của SuperAdmin (gộp với đề nghị cùng số hiệu, ghi tên máy gửi). Văn bản đã có, hết hiệu
// @Description  lực toàn bộ, hoặc không phải văn bản quy phạm thì không ghi (status held / expired / ignored).
// @Tags         Liên máy chủ
// @Accept       json
// @Produce      json
// @Param        request body types.FederationDocumentRequest true "document_number, title, note"
// @Success      200 {object} types.FederationDocumentRequestResult
// @Security     ApiKeyAuth
// @Router       /federation/requests [post]
func (h *FederationHandler) FileRequest(c *gin.Context) {
	var req types.FederationDocumentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("thân yêu cầu không hợp lệ").WithDetails(err.Error()))
		return
	}
	res, err := h.svc.FileRequest(c.Request.Context(), federationPeer(c), &req)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set(federationResultCountKey, len(res.Requests))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

// queryInt reads a non-negative integer query parameter, 0 when absent or
// malformed.
func queryInt(c *gin.Context, name string) int {
	n, err := strconv.Atoi(c.Query(name))
	if err != nil || n < 0 {
		return 0
	}
	return n
}
