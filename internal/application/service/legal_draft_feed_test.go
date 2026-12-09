package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const kl114OCR = `<!-- page 1 -->

BAN CHẤP HÀNH TRUNG ƯƠNG

ĐẢNG CỘNG SẢN VIỆT NAM

Số 114-KL/TW

# KẾT LUẬN

của Bộ Chính trị về tiếp tục hoàn thiện bộ máy quản lý nhà nước về an toàn thực phẩm

1. Thống nhất một đầu mối quản lý nhà nước về an toàn thực phẩm từ Trung ương đến địa phương.

<!-- page 2 -->

2. Giao Đảng uỷ Chính phủ chỉ đạo rà soát, sửa đổi các quy định pháp luật có liên quan.

T/M BỘ CHÍNH TRỊ
`

// draftNamedKBs names the public KBs the approve dialog offers.
type draftNamedKBs struct {
	interfaces.KnowledgeBaseService
}

func (draftNamedKBs) GetKnowledgeBaseByIDOnly(_ context.Context, id string) (*types.KnowledgeBase, error) {
	name := LegalKBNamePrefix + "Quyết định, Chỉ thị"
	if id == "kb-dang" {
		name = LegalPartyKBName
	}
	return &types.KnowledgeBase{ID: id, Name: name, TenantID: types.PlatformTenantID, OwnerTenantID: 0}, nil
}

// A scan a feed pushes: a feed row and a draft; a Kết luận without Điều is
// approved as plain text into the Party KB with the feed's address.
func TestLegalFeedDraftFlow(t *testing.T) {
	svc, db, know, ws, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	svc.kbs = draftNamedKBs{}
	// heldDoc reads the knowledges' age
	if err := db.Exec(`ALTER TABLE knowledges ADD COLUMN created_at DATETIME`).Error; err != nil {
		t.Fatal(err)
	}
	svc.Push = NewLegalPushService(db, svc.feed, svc.kbs, repository.NewLegalRequestRepository(db), nil)
	svc.OCR = func(_ context.Context, pdf []byte, name string) (string, int, string, error) {
		if !strings.HasPrefix(string(pdf), "%PDF") || name != "kltw114_signed.pdf" {
			t.Errorf("OCR got %q %q", pdf, name)
		}
		return kl114OCR, 2, "vietnamese_legal", nil
	}
	in := LegalFeedDraftInput{PDF: []byte("%PDF-1.4\nscan"), FileName: "kltw114_signed.pdf", Metadata: legalPartyMeta()}

	if _, err := svc.PushFeedDraft(ctx, LegalFeedDraftInput{PDF: []byte("<html>"), Metadata: legalPartyMeta()}, LegalFeedActor{}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("not a PDF: %v", err)
	}
	res, err := svc.PushFeedDraft(ctx, in, LegalFeedActor{EndpointID: "apikey:9"})
	if err != nil {
		t.Fatal(err)
	}
	if item, err := svc.Get(ctx, res.Draft.ID); err != nil || item.Status != types.LegalDraftReady || item.OCRPages != 2 {
		t.Fatalf("after OCR: %+v %v", item, err)
	}
	if !res.CatalogueCreated || res.LegalDocumentID != "dangcongsan-tulieu-9001" || res.Existing ||
		res.Draft.DocumentNumber != "114-KL/TW" || res.Draft.DocType != "Kết luận" ||
		!strings.Contains(string(res.Draft.SourceMeta), "tulieuvankien.dangcongsan.vn/x-9001") || res.Draft.CreatedBy != "apikey:9" {
		t.Fatalf("push = %+v draft %+v", res, res.Draft)
	}
	again, err := svc.PushFeedDraft(ctx, in, LegalFeedActor{})
	if err != nil || !again.Existing || again.Draft.ID != res.Draft.ID || again.CatalogueCreated {
		t.Fatalf("again = %+v %v", again, err)
	}

	if _, err := svc.Open(ctx, res.Draft.ID, types.LegalDraftViewer{UserID: "u-super"}); err != nil {
		t.Fatal(err)
	}
	report, err := svc.Structure(ctx, res.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Ready || report.Blocking != 0 || len(report.Articles) != 0 {
		t.Fatalf("a Kết luận without Điều is ready: %+v", report)
	}
	found := false
	for _, w := range report.Warnings {
		if w.Code == "too_few_articles" {
			found = !w.Blocking && strings.Contains(w.Message, "không chia Điều")
		}
	}
	if !found {
		t.Fatalf("warnings = %+v", report.Warnings)
	}

	// a Party document goes to the Party KB only
	if _, err := svc.Approve(ctx, res.Draft.ID, types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-qd"}); httpStatus(err) != http.StatusBadRequest ||
		!strings.Contains(err.Error(), LegalPartyKBName) {
		t.Fatalf("approve into a type KB: %v", err)
	}
	out, err := svc.Approve(ctx, res.Draft.ID, types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-dang"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "created" || out.Articles != 0 || out.Draft.Status != types.LegalDraftApproved {
		t.Fatalf("approve = %+v", out)
	}
	m := know.lastMeta
	if len(know.created) != 1 || !strings.HasPrefix(know.created[0], "kb-dang|114-KL-TW - Kết luận của Bộ Chính trị") ||
		m["external_id"] != "dangcongsan-tulieu-9001" || m["source"] != "dangcongsan" || m["source_doc_id"] != "tulieu-9001" ||
		m["source_url"] != "https://tulieuvankien.dangcongsan.vn/x-9001" || m["source_format"] != LegalSourcePDFReviewed ||
		m["doc_number"] != "114-KL/TW" || m["issue_date"] != "2026-11-03" || m["reviewed_by"] != "u-super" {
		t.Fatalf("ingest = %v meta %v", know.created, m)
	}
	_ = ws
}

func TestAllowNoArticles(t *testing.T) {
	blocked := func() *types.LegalDraftStructure {
		return &types.LegalDraftStructure{Blocking: 1, Warnings: []types.LegalDraftWarning{
			{Code: "too_few_articles", Severity: legalDraftSeverityError, Blocking: true}}}
	}
	r := blocked()
	allowNoArticles(r, "Kết luận")
	if !r.Ready || r.Blocking != 0 {
		t.Fatalf("Kết luận: %+v", r)
	}
	r = blocked()
	allowNoArticles(r, "Quy định")
	if r.Ready || r.Blocking != 1 {
		t.Fatalf("a Quy định without Điều stays blocked: %+v", r)
	}
	r = blocked()
	r.Articles = []types.LegalDraftArticle{{Number: "1"}, {Number: "2"}}
	allowNoArticles(r, "Quyết định")
	if !r.Ready || r.Blocking != 0 || !feedDraftPlain(r) || !strings.Contains(r.Warnings[0].Message, "Chỉ có 2 Điều") {
		t.Fatalf("a short Quyết định of two Điều goes as full text: %+v", r)
	}
	r = blocked()
	r.Articles = []types.LegalDraftArticle{{Number: "1"}}
	r.Headings = []types.LegalDraftHeading{{Level: 4, Kind: "dieu", Number: "1"}}
	allowNoArticles(r, "Thông báo")
	if !r.Ready || !feedDraftPlain(r) {
		t.Fatalf("one Điều: full text: %+v", r)
	}
	r = blocked()
	r.Articles = []types.LegalDraftArticle{{Number: "1"}, {Number: "2"}}
	r.Headings = []types.LegalDraftHeading{{Level: 2, Kind: "chuong", Number: "I"}, {Level: 4, Kind: "dieu", Number: "1"}}
	allowNoArticles(r, "Quyết định")
	if r.Ready || r.Blocking != 1 {
		t.Fatalf("two Điều under a Chương: misread headings, stays blocked: %+v", r)
	}
	r = blocked()
	r.Articles = []types.LegalDraftArticle{{Number: "1"}, {Number: "2"}}
	allowNoArticles(r, "Quy chế")
	if r.Ready || r.Blocking != 1 {
		t.Fatalf("a Quy chế of two Điều stays blocked: %+v", r)
	}
	r = &types.LegalDraftStructure{Ready: true, Articles: make([]types.LegalDraftArticle, legalDraftMinArticles)}
	allowNoArticles(r, "Quyết định")
	if !r.Ready || feedDraftPlain(r) {
		t.Fatalf("enough Điều: structured as before: %+v", r)
	}
	r = blocked()
	r.Warnings = append(r.Warnings, types.LegalDraftWarning{Code: "ocr_degenerate", Blocking: true})
	r.Blocking = 2
	allowNoArticles(r, "Thông báo")
	if r.Ready || r.Blocking != 1 {
		t.Fatalf("other errors still block: %+v", r)
	}
}

// A row created for a scan goes again when no draft could be stored; the
// vbpl.vn fetch refuses a feed's document instead of discarding its draft.
func TestLegalFeedDraftLeavesNoRowAndVbplFetchRefuses(t *testing.T) {
	svc, db, _, _, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	if err := db.Exec(`ALTER TABLE knowledges ADD COLUMN created_at DATETIME`).Error; err != nil {
		t.Fatal(err)
	}
	svc.kbs = draftNamedKBs{}
	svc.Push = NewLegalPushService(db, svc.feed, svc.kbs, repository.NewLegalRequestRepository(db), nil)
	svc.files = failingFiles{}
	in := LegalFeedDraftInput{PDF: []byte("%PDF-1.4\nscan"), FileName: "a.pdf", Metadata: legalPartyMeta()}
	res, err := svc.PushFeedDraft(ctx, in, LegalFeedActor{})
	if err != nil || res.Draft.Status != types.LegalDraftFailed {
		t.Fatalf("store failure: %+v %v", res, err)
	}
	var n int64
	db.Model(&types.LegalDocument{}).Where("id = ?", "dangcongsan-tulieu-9001").Count(&n)
	if n != 1 {
		t.Fatalf("a failed draft keeps its row (it carries the reason): %d", n)
	}
	if _, err := svc.FetchDocument(ctx, "dangcongsan-tulieu-9001", "u"); httpStatus(err) != http.StatusBadRequest ||
		!strings.Contains(err.Error(), "push-scan") {
		t.Fatalf("vbpl fetch of a feed document: %v", err)
	}
	if d, _ := svc.drafts.GetByDocumentID(ctx, "dangcongsan-tulieu-9001"); d == nil || d.Status != types.LegalDraftFailed {
		t.Fatalf("the failed draft is kept: %+v", d)
	}

	// refused before any draft (expired): no row is created
	m := legalPartyMeta()
	m["source_doc_id"], m["eff_status"], m["doc_number"] = "tulieu-9002", "Hết hiệu lực", "115-KL/TW"
	if _, err := svc.PushFeedDraft(ctx, LegalFeedDraftInput{PDF: in.PDF, Metadata: m}, LegalFeedActor{}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("expired: %v", err)
	}
	db.Model(&types.LegalDocument{}).Where("id = ?", "dangcongsan-tulieu-9002").Count(&n)
	if n != 0 {
		t.Fatalf("expired scan left a row")
	}
}

type failingFiles struct{ interfaces.FileService }

func (failingFiles) SaveBytes(context.Context, []byte, uint64, string, bool) (string, error) {
	return "", errors.New("disk full")
}

// A request naming a document is not closed with another document's copy.
func TestLegalRequestAddedNeedsTheRequestedDocument(t *testing.T) {
	_, db, _, _, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	requests := repository.NewLegalRequestRepository(db)
	feed := NewLegalFeedService(db, &feedKnowledge{}, requests)
	svc := NewLegalRequestService(requests, nil, draftKBs{}, feed, repository.NewLegalDraftRepository(db))
	req, err := requests.Record(ctx, &types.LegalDocumentRequest{NumberKey: "11-CT/TW", DocumentNumber: "11-CT/TW",
		LegalDocumentID: "dangcongsan-tulieu-1", LastSessionID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO knowledges (id, knowledge_base_id, metadata) VALUES ('k-other', 'kb', '{"external_id":"tvpl-99"}')`,
		`INSERT INTO knowledges (id, knowledge_base_id, metadata) VALUES ('k-mine', 'kb', '{"external_id":"dangcongsan-tulieu-1"}')`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Decide(ctx, req.ID, &types.LegalRequestDecision{Action: "added", KnowledgeID: "k-other"}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("closed with another document: %v", err)
	}
	item, err := svc.Decide(ctx, req.ID, &types.LegalRequestDecision{Action: "added", KnowledgeID: "k-mine"})
	if err != nil || item.Status != types.LegalRequestAdded {
		t.Fatalf("added: %+v %v", item, err)
	}
}

// A scan the feed already read: the draft is ready with the feed's text at
// once (no OCR here) and carries the feed's note for the reviewer.
func TestLegalFeedDraftWithFeedText(t *testing.T) {
	svc, db, _, _, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	svc.kbs = draftNamedKBs{}
	if err := db.Exec(`ALTER TABLE knowledges ADD COLUMN created_at DATETIME`).Error; err != nil {
		t.Fatal(err)
	}
	svc.Push = NewLegalPushService(db, svc.feed, svc.kbs, repository.NewLegalRequestRepository(db), nil)
	svc.OCR = func(context.Context, []byte, string) (string, int, string, error) {
		t.Error("no OCR for a scan sent with its text")
		return "", 0, "", errors.New("no")
	}
	text := strings.ReplaceAll(kl114OCR, "<!-- page 2 -->\n\n", "")
	in := LegalFeedDraftInput{PDF: []byte("%PDF-1.4\nscan"), FileName: "kltw114_signed.pdf", Metadata: legalPartyMeta(),
		OCRMarkdown: text, OCREngine: "screenai-ocr + spellcheck-gemma4-e4b-v5",
		ReviewNote: "số hiệu trên trang 114-KL/TW, trong bản OCR 14-KL/TW"}
	res, err := svc.PushFeedDraft(ctx, in, LegalFeedActor{EndpointID: "apikey:9"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Draft.OCRMarkdown != "" {
		t.Errorf("the answer carries the text: %d runes", len(res.Draft.OCRMarkdown))
	}
	item, err := svc.Get(ctx, res.Draft.ID)
	if err != nil || item.Status != types.LegalDraftReady || item.OCREngine != in.OCREngine ||
		!strings.Contains(item.OCRMarkdown, "Thống nhất một đầu mối") {
		t.Fatalf("draft = %+v %v", item, err)
	}
	if !strings.Contains(string(item.SourceMeta), "trong bản OCR 14-KL/TW") {
		t.Fatalf("source meta = %s", item.SourceMeta)
	}
	if !strings.Contains(string(item.OCRReport), "read_by_feed") {
		t.Fatalf("ocr report = %s", item.OCRReport)
	}

	// a text too thin to review fails the draft (the scan goes back to the queue)
	m := legalPartyMeta()
	m["source_doc_id"], m["doc_number"], m["source_url"] = "tulieu-9002", "115-KL/TW", "https://tulieuvankien.dangcongsan.vn/x-9002"
	thin, err := svc.PushFeedDraft(ctx, LegalFeedDraftInput{PDF: in.PDF, Metadata: m, OCRMarkdown: "a"}, LegalFeedActor{})
	if err != nil || thin.Draft.Status != types.LegalDraftFailed {
		t.Fatalf("thin text = %+v %v", thin, err)
	}
}

// A short Quyết định a feed pushes (two Điều, fewer than a structured text
// needs) is approved as full text without Điều instead of staying blocked.
func TestLegalFeedDraftTwoArticles(t *testing.T) {
	svc, db, know, _, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	svc.kbs = draftNamedKBs{}
	if err := db.Exec(`ALTER TABLE knowledges ADD COLUMN created_at DATETIME`).Error; err != nil {
		t.Fatal(err)
	}
	svc.Push = NewLegalPushService(db, svc.feed, svc.kbs, repository.NewLegalRequestRepository(db), nil)
	svc.OCR = func(context.Context, []byte, string) (string, int, string, error) {
		return "<!-- page 1 -->\n\nBAN CHẤP HÀNH TRUNG ƯƠNG\n\nSố 208-QĐ/TW\n\nQUYẾT ĐỊNH\n\nban hành Danh mục dữ liệu\n\n" +
			"Điều 1. Ban hành kèm theo Quyết định này Danh mục dữ liệu.\n\n" +
			"Điều 2. Quyết định có hiệu lực kể từ ngày ký.\n\nK/T THỦ TRƯỞNG CƠ QUAN\n", 1, "vietnamese_legal", nil
	}
	meta := legalPartyMeta()
	meta["doc_number"], meta["doc_type"], meta["title"] = "208-QĐ/TW", "Quyết định", "Quyết định ban hành Danh mục dữ liệu"
	res, err := svc.PushFeedDraft(ctx, LegalFeedDraftInput{PDF: []byte("%PDF-1.4\nscan"), FileName: "qd208.pdf", Metadata: meta},
		LegalFeedActor{EndpointID: "apikey:9"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Open(ctx, res.Draft.ID, types.LegalDraftViewer{UserID: "u-super"}); err != nil {
		t.Fatal(err)
	}
	report, err := svc.Structure(ctx, res.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Ready || len(report.Articles) != 2 {
		t.Fatalf("a Quyết định of two Điều is ready: %+v", report)
	}
	out, err := svc.Approve(ctx, res.Draft.ID, types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-dang"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "created" || out.Articles != 0 || out.Draft.Status != types.LegalDraftApproved || len(know.created) != 1 {
		t.Fatalf("approve = %+v created %v", out, know.created)
	}
	if strings.Contains(know.lastBody, "prov-") || !strings.Contains(know.lastBody, "<p>Điều 2. Quyết định có hiệu lực") {
		t.Fatalf("ingested as plain text without Điều: %s", know.lastBody)
	}
}
