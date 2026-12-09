package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type queueRepo struct {
	interfaces.LegalRequestRepository
	rows       map[string]*types.LegalDocumentRequest
	decided    []string
	requesters map[string]int
}

func (r *queueRepo) Get(_ context.Context, id string) (*types.LegalDocumentRequest, error) {
	return r.rows[id], nil
}

func (r *queueRepo) List(_ context.Context, status, docType string, _, _ int) ([]*types.LegalDocumentRequest, int64, error) {
	var out []*types.LegalDocumentRequest
	for _, row := range r.rows {
		if (status == "" || row.Status == status) && (docType == "" || row.DocType == docType) {
			out = append(out, row)
		}
	}
	return out, int64(len(out)), nil
}

func (r *queueRepo) CountRequesters(_ context.Context, ids []string) (map[string]int, error) {
	out := map[string]int{}
	for _, id := range ids {
		if n := r.requesters[id]; n > 0 {
			out[id] = n
		}
	}
	return out, nil
}

func (r *queueRepo) CountByDocType(_ context.Context, status string) ([]types.LegalRequestTypeCount, error) {
	n := map[string]int64{}
	for _, row := range r.rows {
		if (status == "" || row.Status == status) && row.DocType != "" {
			n[row.DocType]++
		}
	}
	out := []types.LegalRequestTypeCount{}
	for t, c := range n {
		out = append(out, types.LegalRequestTypeCount{DocType: t, Count: c})
	}
	return out, nil
}

func (r *queueRepo) CountByStatus(context.Context) (map[string]int64, error) {
	return map[string]int64{"requested": int64(len(r.rows))}, nil
}

func (r *queueRepo) Decide(_ context.Context, id, status, by, note, kid, kbID string) (*types.LegalDocumentRequest, error) {
	row := r.rows[id]
	if row == nil {
		return nil, nil
	}
	now := time.Now()
	row.Status, row.DecidedBy, row.DecisionNote, row.KnowledgeID, row.KnowledgeBaseID, row.DecidedAt = status, by, note, kid, kbID, &now
	r.decided = append(r.decided, id+":"+status)
	return row, nil
}

func (r *queueRepo) Claim(_ context.Context, id, userID string, claim bool) (*types.LegalDocumentRequest, error) {
	row := r.rows[id]
	if row == nil || (!claim && row.ClaimedBy != userID) {
		return nil, nil
	}
	row.ClaimedBy = ""
	return row, nil
}

func (r *queueRepo) KnowledgeParseStatuses(_ context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		out[id] = "processing"
	}
	return out, nil
}

func (r *queueRepo) UpdateDetail(_ context.Context, id string, detail map[string]any) (*types.LegalDocumentRequest, error) {
	row := r.rows[id]
	if row == nil {
		return nil, nil
	}
	merged := map[string]any{}
	if len(row.Detail) > 0 {
		_ = json.Unmarshal(row.Detail, &merged)
	}
	for k, v := range detail {
		merged[k] = v
	}
	raw, _ := json.Marshal(merged)
	row.Detail = types.JSON(raw)
	return row, nil
}

func (r *queueRepo) PublicKnowledgeBases(context.Context) ([]types.LegalPublicKB, error) {
	return []types.LegalPublicKB{
		{ID: "kb-law", Name: "VBPL – Hiến pháp, Bộ luật, Luật, Pháp lệnh"},
		{ID: "kb-nd", Name: "VBPL – Nghị định"},
		{ID: "kb-ttlt", Name: "VBPL – Thông tư liên tịch"},
		{ID: "kb-tt", Name: "VBPL – Thông tư"},
		{ID: "kb-qd", Name: "VBPL – Quyết định, Chỉ thị"},
		{ID: "other", Name: "Kho khác"},
	}, nil
}

type queueCatalog struct {
	interfaces.LegalCatalogRepository
}

func (queueCatalog) GetByIDs(_ context.Context, ids []string) ([]*types.LegalDocument, error) {
	issued := time.Date(2022, 8, 15, 0, 0, 0, 0, time.UTC)
	return []*types.LegalDocument{{ID: "155366", DocumentNumber: "53/2022/NĐ-CP", DocType: "Nghị định",
		Title: "Quy định chi tiết", Issuer: "Chính phủ", Status: "Còn hiệu lực", IssuedOn: &issued}}, nil
}

func httpStatus(err error) int {
	var app *apperrors.AppError
	if stderrors.As(err, &app) {
		return app.HTTPCode
	}
	return 0
}

func TestLegalRequestServiceQueue(t *testing.T) {
	repo := &queueRepo{rows: map[string]*types.LegalDocumentRequest{
		"r1": {ID: "r1", DocumentNumber: "53/2022/NĐ-CP", LegalDocumentID: "155366", Status: types.LegalRequestRequested},
		"r2": {ID: "r2", DocumentNumber: "12/2024/QĐ-UBND", DocType: "Quyết định", Status: types.LegalRequestRequested},
	}}
	svc := NewLegalRequestService(repo, queueCatalog{}, nil, nil, nil)
	ctx := context.Background()

	page, err := svc.List(ctx, "all", "", 0, 50)
	if err != nil || page.Total != 2 || page.Counts["requested"] != 2 {
		t.Fatalf("list: %v %+v", err, page)
	}
	if len(page.TypeCounts) != 1 || page.TypeCounts[0] != (types.LegalRequestTypeCount{DocType: "Quyết định", Count: 1}) {
		t.Fatalf("type counts = %+v", page.TypeCounts)
	}
	if typed, err := svc.List(ctx, "requested", " Quyết định ", 0, 50); err != nil || typed.Total != 1 || typed.Items[0].ID != "r2" {
		t.Fatalf("doc type filter: %v %+v", err, typed)
	}
	byID := map[string]*types.LegalRequestItem{}
	for _, it := range page.Items {
		byID[it.ID] = it
	}
	if d := byID["r1"].Document; d == nil || d.URL != "https://vbpl.vn/van-ban/chi-tiet/155366" || d.IssuedOn != "2022-08-15" ||
		byID["r1"].SuggestedKBID != "kb-nd" {
		t.Fatalf("r1 = %+v %+v", byID["r1"], d)
	}
	if byID["r2"].Document != nil || byID["r2"].SuggestedKBID != "kb-qd" {
		t.Fatalf("r2 = %+v", byID["r2"])
	}
	if _, err := svc.List(ctx, "bogus", "", 0, 10); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("bad status: %v", err)
	}

	// a number the catalogue does not know cannot be ingested from vbpl.vn
	if _, err := svc.Decide(ctx, "r2", &types.LegalRequestDecision{Action: "ingest", KnowledgeBaseID: "kb-qd"}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("ingest without vbpl id: %v", err)
	}
	if _, err := svc.Decide(ctx, "r1", &types.LegalRequestDecision{Action: "ingest"}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("ingest without KB: %v", err)
	}
	if _, err := svc.Decide(ctx, "nope", &types.LegalRequestDecision{Action: "reject"}); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("missing: %v", err)
	}
	if _, err := svc.Decide(ctx, "r1", &types.LegalRequestDecision{Action: "drop"}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("bad action: %v", err)
	}
	it, err := svc.Decide(ctx, "r2", &types.LegalRequestDecision{Action: "reject", Note: " Văn bản địa phương "})
	if err != nil || it.Status != types.LegalRequestRejected || it.DecisionNote != "Văn bản địa phương" {
		t.Fatalf("reject: %+v %v", it, err)
	}
	it, err = svc.Decide(ctx, "r1", &types.LegalRequestDecision{Action: "added", KnowledgeID: "k9", KnowledgeBaseID: "kb-nd"})
	if err != nil || it.Status != types.LegalRequestAdded || it.KnowledgeID != "k9" || it.Document == nil ||
		it.KnowledgeParseStatus != "processing" {
		t.Fatalf("added: %+v %v", it, err)
	}
}

func TestLegalRequestNotOnTVPLKeepsTheRequestOpen(t *testing.T) {
	repo := &queueRepo{rows: map[string]*types.LegalDocumentRequest{
		"open":   {ID: "open", Status: types.LegalRequestRequested, ClaimedBy: "u1"},
		"closed": {ID: "closed", Status: types.LegalRequestAdded},
	}}
	svc := NewLegalRequestService(repo, queueCatalog{}, nil, nil, nil)
	ctx := types.WithCaller(context.Background(), types.Caller{UserID: "u1"})

	it, err := svc.Decide(ctx, "open", &types.LegalRequestDecision{Action: types.LegalRequestActionNotOnTVPL, Note: " đã tìm "})
	if err != nil || it.Status != types.LegalRequestRequested || it.ClaimedBy != "" {
		t.Fatalf("mark: %+v %v", it, err)
	}
	var detail map[string]map[string]any
	if err := json.Unmarshal(it.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	mark := detail[types.LegalRequestDetailTVPLNotFound]
	if mark["by"] != "u1" || mark["note"] != "đã tìm" {
		t.Fatalf("detail = %v", detail)
	}
	if _, err := svc.Decide(ctx, "closed", &types.LegalRequestDecision{Action: types.LegalRequestActionNotOnTVPL}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("closed request: %v", err)
	}
	// Another operator's live lease is respected.
	now := time.Now()
	repo.rows["held"] = &types.LegalDocumentRequest{ID: "held", Status: types.LegalRequestRequested, ClaimedBy: "u2", ClaimedAt: &now}
	if _, err := svc.Decide(ctx, "held", &types.LegalRequestDecision{Action: types.LegalRequestActionNotOnTVPL}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("held by another operator: %v", err)
	}
	// Undo.
	it, err = svc.Decide(ctx, "open", &types.LegalRequestDecision{Action: types.LegalRequestActionTVPLRecheck})
	if err != nil {
		t.Fatal(err)
	}
	var after map[string]any
	if err := json.Unmarshal(it.Detail, &after); err != nil || after[types.LegalRequestDetailTVPLNotFound] != nil {
		t.Fatalf("after undo: %v %v", after, err)
	}
}

func TestLegalTypeTargetsSuggestKBs(t *testing.T) {
	kbs, _ := (&queueRepo{}).PublicKnowledgeBases(context.Background())
	targets := LegalTypeTargets(kbs)
	for docType, want := range map[string]string{
		"Luật": "kb-law", "Bộ luật": "kb-law", "Hiến pháp": "kb-law", "Pháp lệnh": "kb-law",
		"Nghị định": "kb-nd", "Thông tư": "kb-tt", "Thông tư liên tịch": "kb-ttlt", "Chỉ thị": "kb-qd",
	} {
		if targets[docType].ID != want {
			t.Errorf("%s → %q, want %q", docType, targets[docType].ID, want)
		}
	}
}

func TestLegalRequestCheckPortal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"data":{"id":"179132","docNum":"74/2022/TT-BTC","effStatus":{"name":"Còn hiệu lực"},
			"documentContentFileName":"VanBanGoc_74.TT.pdf","documentContent":{"content":""}}}`)
	}))
	defer srv.Close()
	repo := &queueRepo{rows: map[string]*types.LegalDocumentRequest{
		"r1": {ID: "r1", LegalDocumentID: "179132", Status: types.LegalRequestRequested, Detail: types.JSON(`{"keep":1}`)},
		"r2": {ID: "r2", Status: types.LegalRequestRequested},
	}}
	feed := NewLegalFeedService(nil, nil, repo)
	feed.HTTP = &http.Client{Transport: feedGateway{base: srv.URL}}
	svc := NewLegalRequestService(repo, queueCatalog{}, nil, feed, nil)
	ctx := context.Background()

	it, err := svc.CheckPortal(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Keep   int                     `json:"keep"`
		Portal LegalPortalAvailability `json:"portal"`
	}
	if err := json.Unmarshal(it.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Keep != 1 || !detail.Portal.Exists || detail.Portal.HTML || detail.Portal.PDFFile != "VanBanGoc_74.TT.pdf" ||
		detail.Portal.CheckedAt.IsZero() || !strings.Contains(string(it.Detail), `"checked_at"`) {
		t.Fatalf("detail = %s", it.Detail)
	}
	if _, err := svc.CheckPortal(ctx, "r2"); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("no vbpl id: %v", err)
	}
	if _, err := svc.CheckPortal(ctx, "nope"); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("missing: %v", err)
	}
}
