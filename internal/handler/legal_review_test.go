package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type fakeLegalReviewService struct {
	interfaces.LegalReviewService
	filter        types.LegalReviewListFilter
	offset, limit int
}

func (f *fakeLegalReviewService) ListFiltered(
	_ context.Context, filter types.LegalReviewListFilter, offset, limit int,
) ([]*types.LegalReviewItem, int64, error) {
	f.filter, f.offset, f.limit = filter, offset, limit
	return []*types.LegalReviewItem{{
		Link:     &types.LegalDocumentLink{KnowledgeID: "k-1", LegalDocumentID: "l-1"},
		Document: &types.LegalDocument{ID: "l-1", Origin: types.LegalOriginLocal},
		ExpiredBases: []types.LegalExpiredBasis{{Relation: types.LegalRelationBasedOn, RelationLabel: "Căn cứ",
			Document:   &types.LegalDocument{ID: "u-1", Origin: types.LegalOriginUpstream, Status: "Hết hiệu lực toàn bộ"},
			ReplacedBy: []types.LegalSupersession{}}},
	}}, 1, nil
}

func (f *fakeLegalReviewService) Decide(context.Context, string, *types.LegalReviewDecision) (*types.LegalReviewItem, error) {
	return nil, apperrors.NewConflictError(types.LegalUpstreamReadOnlyMessage).
		WithDetails(map[string]any{"reason": types.LegalUpstreamReadOnlyReason, "legal_document_id": "u-1"})
}

func TestLegalReviewHandlerFiltersAndRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeLegalReviewService{}
	h := NewLegalReviewHandler(svc)
	r := gin.New()
	r.Use(middleware.ErrorHandler())
	r.GET("/system/legal-reviews", h.ListLegalReviews)
	r.PUT("/system/legal-reviews/:knowledge_id", h.DecideLegalReview)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		"/system/legal-reviews?status=basis_expired&origin=local&knowledge_base_id=kb-1&page=2&page_size=10", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	if svc.filter != (types.LegalReviewListFilter{Status: "basis_expired", KnowledgeBaseID: "kb-1", Origin: "local"}) ||
		svc.offset != 10 || svc.limit != 10 {
		t.Fatalf("filter %+v offset %d limit %d", svc.filter, svc.offset, svc.limit)
	}
	var body struct {
		Data []struct {
			Document     struct{ Origin string } `json:"document"`
			ExpiredBases []struct {
				RelationLabel string `json:"relation_label"`
				Document      struct {
					ID     string `json:"id"`
					Origin string `json:"origin"`
				} `json:"document"`
			} `json:"expired_bases"`
		} `json:"data"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 1 || body.Data[0].Document.Origin != "local" || body.Data[0].ExpiredBases[0].Document.Origin != "upstream" ||
		body.Data[0].ExpiredBases[0].RelationLabel != "Căn cứ" {
		t.Fatalf("body %s", w.Body.String())
	}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/system/legal-reviews/k-1",
		strings.NewReader(`{"action":"approve","legal_document_id":"u-1","document":{"status":"x"}}`)))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), types.LegalUpstreamReadOnlyMessage) ||
		!strings.Contains(w.Body.String(), types.LegalUpstreamReadOnlyReason) {
		t.Fatalf("decide: %d %s", w.Code, w.Body.String())
	}
	t.Log(w.Body.String())
}
