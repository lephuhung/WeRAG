package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// isExplicitHumanSuperAdminCaller is the handler-side twin of the router
// guard: the platform account that may do everything with a request.
func isExplicitHumanSuperAdminCaller(ctx context.Context) bool {
	return access.IsExplicitHumanSuperAdmin(ctx, types.CallerFromContext(ctx))
}

// LegalRequestHandler exposes the queue of requests to add legal documents the
// system lacks (a chat question named a số hiệu no knowledge base holds).
// Reading the queue and closing a request as "added" are open to the
// external-source feed's operator account (users.can_upload_legal_documents);
// ingesting from vbpl.vn and rejecting stay SuperAdmin-only.
type LegalRequestHandler struct {
	svc interfaces.LegalRequestService
}

// NewLegalRequestHandler creates the handler.
func NewLegalRequestHandler(svc interfaces.LegalRequestService) *LegalRequestHandler {
	return &LegalRequestHandler{svc: svc}
}

// ListLegalRequests godoc
// @Summary      List legal document requests
// @Description  Pages the requests to add legal documents, most recently
// @Description  requested first. status is requested (default), fetched,
// @Description  reviewing, added, rejected or all; counts holds the total per
// @Description  status; an item's draft is the OCR draft of a scanned PDF.
// @Description  doc_type keeps one document type (the catalogue row's, else
// @Description  the request's); type_counts holds the total per type of the status.
// @Tags         Rà soát pháp lý
// @Produce      json
// @Param        status    query  string  false  "requested, fetched, reviewing, added, rejected or all"
// @Param        doc_type  query  string  false  "Document type (Thông tư, Nghị định…)"
// @Param        page      query  int     false  "Page"
// @Param        page_size query  int     false  "Page size"
// @Success      200       {object} map[string]interface{} "Items, total, counts and type_counts"
// @Router       /system/legal-requests [get]
func (h *LegalRequestHandler) ListLegalRequests(c *gin.Context) {
	ctx := c.Request.Context()
	var page types.Pagination
	if err := c.ShouldBindQuery(&page); err != nil {
		c.Error(errors.NewBadRequestError("invalid pagination").WithDetails(err.Error()))
		return
	}
	size := page.PageSize
	if size <= 0 {
		size = 50
	}
	status := c.DefaultQuery("status", types.LegalRequestRequested)
	res, err := h.svc.List(ctx, status, c.Query("doc_type"), (page.GetPage()-1)*size, size)
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(err)
		return
	}
	if res.Items == nil {
		res.Items = []*types.LegalRequestItem{}
	}
	if res.TypeCounts == nil {
		res.TypeCounts = []types.LegalRequestTypeCount{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

// DecideLegalRequest godoc
// @Summary      Ingest, reject or close a legal document request
// @Description  action "ingest" fetches the document's HTML full text from
// @Description  vbpl.vn into the public knowledge base knowledge_base_id (same
// @Description  code as the MCP tool legal_ingest_document); a document vbpl.vn
// @Description  has only as a scanned PDF answers 400 (it goes through a
// @Description  reviewed OCR draft: POST /system/legal-requests/{id}/fetch) and
// @Description  its portal availability is stored as detail.portal; "reject" keeps note as the
// @Description  reason users see; "added" records a document added by hand.
// @Tags         Rà soát pháp lý
// @Accept       json
// @Produce      json
// @Param        id      path string                      true "Request ID"
// @Param        request body types.LegalRequestDecision  true "Decision"
// @Success      200 {object} map[string]interface{} "Updated item"
// @Router       /system/legal-requests/{id} [put]
func (h *LegalRequestHandler) DecideLegalRequest(c *gin.Context) {
	ctx := c.Request.Context()
	var req types.LegalRequestDecision
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("invalid request").WithDetails(err.Error()))
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	// A caller holding only users.can_upload_legal_documents may close a
	// request as "added" (it just pushed the document), note that TVPL lacks
	// it and hold/release the operator lease; ingesting from vbpl.vn and
	// rejecting still need the SuperAdmin.
	if types.CanUploadLegalDocumentsFromContext(ctx) && !isExplicitHumanSuperAdminCaller(ctx) &&
		action != types.LegalRequestActionAdded &&
		action != types.LegalRequestActionNotOnTVPL &&
		action != types.LegalRequestActionTVPLRecheck &&
		action != types.LegalRequestActionClaim &&
		action != types.LegalRequestActionRelease {
		c.Error(errors.NewForbiddenError("only a SuperAdmin may ingest or reject a legal document request"))
		return
	}
	var item *types.LegalRequestItem
	var err error
	if action == types.LegalRequestActionClaim || action == types.LegalRequestActionRelease {
		item, err = h.svc.Claim(ctx, c.Param("id"), action, req.Note)
	} else {
		item, err = h.svc.Decide(ctx, c.Param("id"), &req)
	}
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": item})
}

// CheckLegalRequestPortal godoc
// @Summary      Check what vbpl.vn offers for a requested document
// @Description  Reads the document's portal page (no download) and stores
// @Description  detail.portal = {checked_at, status, html, pdf_file, exists}
// @Description  on the request: HTML full text, only an original PDF scan,
// @Description  or nothing.
// @Tags         Rà soát pháp lý
// @Produce      json
// @Param        id path string true "Request ID"
// @Success      200 {object} map[string]interface{} "Updated item"
// @Router       /system/legal-requests/{id}/portal-check [post]
func (h *LegalRequestHandler) CheckLegalRequestPortal(c *gin.Context) {
	ctx := c.Request.Context()
	item, err := h.svc.CheckPortal(ctx, c.Param("id"))
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": item})
}

// ListLegalRequestKnowledgeBases godoc
// @Summary      Public knowledge bases a request can be ingested into
// @Tags         Rà soát pháp lý
// @Produce      json
// @Success      200 {object} map[string]interface{} "[{id, name}]"
// @Router       /system/legal-requests/public-knowledge-bases [get]
func (h *LegalRequestHandler) ListLegalRequestKnowledgeBases(c *gin.Context) {
	ctx := c.Request.Context()
	kbs, err := h.svc.PublicKnowledgeBases(ctx)
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(err)
		return
	}
	if kbs == nil {
		kbs = []types.LegalPublicKB{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": kbs})
}
