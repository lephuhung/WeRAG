package service

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
)

func identityParas(lines ...string) []LegalDraftParagraph {
	out := make([]LegalDraftParagraph, len(lines))
	for i, l := range lines {
		out[i] = LegalDraftParagraph{Index: i, Text: l, Marker: strings.HasPrefix(l, "[Trang ")}
	}
	return out
}

func identityRow(number, issued, source string) *types.LegalDocument {
	t, _ := time.Parse("2006-01-02", issued)
	return &types.LegalDocument{ID: "row-1", DocumentNumber: number, NumberKey: strings.ToUpper(strings.ReplaceAll(number, "Đ", "D")),
		IssuedOn: &t, EffectiveOn: &t, Source: source, Title: "Kế hoạch số " + number + " về sơ kết"}
}

func identityWarning(r *types.LegalDraftStructure, code string) *types.LegalDraftWarning {
	for i := range r.Warnings {
		if r.Warnings[i].Code == code {
			return &r.Warnings[i]
		}
	}
	return nil
}

func TestLegalDraftHeaderReading(t *testing.T) {
	numbers := map[string]string{
		"Số 214 - KH/BKTTW":                       "214-KH/BKTTW",
		"Số: 12/2024/TT-BTTTT":                    "12/2024/TT-BTTTT",
		"Số: 05/2024/QĐ–TTg":                      "05/2024/QĐ-TTg",
		"Số: 12/2024/NĐ - CP":                     "12/2024/NĐ-CP",
		"SỐ 40-CT/TW":                             "40-CT/TW",
		"Số 03-QĐi/TW":                            "03-QĐi/TW",
		"Số 45/KH-UBND":                           "45/KH-UBND",
		"Luật số: 24/2018/QH14":                   "24/2018/QH14",
		"Số 17-HD/BTGDVTW-BCĐ":                    "17-HD/BTGDVTW-BCĐ",
		"BỘ TÀI CHÍNH Số: 12/2024/TT-BTC":         "12/2024/TT-BTC",
		"Số 58-KH/BTGTW":                        "58-KH/BTGTW", // NFD
		"Số liệu nêu tại Nghị định 12/2024/NĐ-CP": "",
		"Hướng dẫn thực hiện Quyết định số 12/2024/QĐ-TTg": "",
		"Sổ: 12/2024/TT-BTC":                                     "",
		"Hà Nội, ngày 06 tháng 6 năm 2025 Số 163-KL/TW":          "163-KL/TW",
		"Hà Nội, ngày 06 tháng 6 năm 2025 về việc số 163-KL/TW":  "",
		"KẾ HOẠCH THỰC HIỆN NGHỊ QUYẾT SỐ 18-NQ/TW":              "",
		"PHỤ LỤC BAN HÀNH KÈM THEO QUYẾT ĐỊNH SỐ 12/2024/QĐ-TTG": "",
		"BỘ KẾ HOẠCH VÀ ĐẦU TƯ Số: 05/2024/TT-BKHĐT":             "05/2024/TT-BKHĐT",
		"ỦY BAN PHÁP LUẬT Số 12/BC-UBPL15":                       "12/BC-UBPL15",
		"BAN CHỈ ĐẠO THỰC HIỆN ĐỀ ÁN Số 3-KH/BCĐ":                "3-KH/BCĐ",
		"Số: 12/2024/TTLT-BTC-BKH&ĐT":                            "12/2024/TTLT-BTC-BKH&ĐT",
		"Số: 03/2024/TT_BTC":                                     "03/2024/TT_BTC",
		"Số: 66.16/2026/NĐ-CP":                                   "66.16/2026/NĐ-CP",
	}
	for in, want := range numbers {
		if got := legalDraftOwnNumber(in); got != want {
			t.Errorf("number %q = %q, want %q", in, got, want)
		}
	}
	dates := map[string]string{
		"Hà Nội, ngày 09 tháng 01 năm 2018":                                                              "2018-01-09",
		"Hà Nội ngày 09 tháng 01 năm 2018":                                                               "2018-01-09",
		"Quận 1, ngày 5 tháng 3 năm 2024":                                                                "2024-03-05",
		"TP. Hồ Chí Minh, ngày 5 tháng 3 năm 2024.":                                                      "2024-03-05",
		"ngày 5 tháng 3 năm 2024":                                                                        "2024-03-05",
		"Số: 12/2024/TT-BTTTT Hà Nội, ngày 5 tháng 3 năm 2024":                                           "2024-03-05",
		"ĐẢNG CỘNG SẢN VIỆT NAM Hà Nội, ngày 10 tháng 12 năm 2019":                                       "2019-12-10",
		"ngày 03 tháng 02 năm 2020 của Chính phủ quy định chi tiết":                                      "",
		"Sửa đổi Nghị định quy định chi tiết Luật, ngày 01 tháng 7 năm 2024":                             "",
		"Thực hiện Nghị định 15/2020/NĐ-CP, ngày 03 tháng 02 năm 2020":                                   "",
		"Hà Nội, ngày 31 tháng 02 năm 2024":                                                              "",
		"Hà Nội, ngày 06 tháng 6 năm 2025 Số 163-KL/TW":                                                  "2025-06-06",
		"Hà Nội, ngày 01 tháng 3 năm 2025 Báo chí tuyên truyền đại hội":                                  "2025-03-01",
		"Thành phố Hồ Chí Minh, ngày 5 tháng 3 năm 2024":                                                 "2024-03-05",
		"tỉnh Hà Giang, ngày 5 tháng 3 năm 2024":                                                         "2024-03-05",
		"*Hà Nội, ngày 5 tháng 3 năm 2024*":                                                              "2024-03-05",
		"CỘNG HÒA XÃ HỘI CHỦ NGHĨA VIỆT NAM Độc lập - Tự do - Hạnh phúc Hà Nội, ngày 5 tháng 3 năm 2024": "2024-03-05",
		"Khoá XII, ngày 25 tháng 10 năm 2017 về công tác cán bộ":                                         "",
		"Việt Nam ngày 02 tháng 9 năm 1945 đã khai sinh":                                                 "",
		"Hà Nội, ngày 3 tháng 2 năm 2020 của Chính phủ":                                                  "",
	}
	for in, want := range dates {
		got := ""
		if d, ok := legalDraftDate(in); ok {
			got = d.Format("2006-01-02")
		}
		if got != want {
			t.Errorf("date %q = %q, want %q", in, got, want)
		}
	}
}

func TestCheckLegalDraftIdentity(t *testing.T) {
	header := func(number, date string) []LegalDraftParagraph {
		return identityParas("[Trang 1]", "BAN CHẤP HÀNH TRUNG ƯƠNG", "BAN KINH TẾ", "*", number, "ĐẢNG CỘNG SẢN VIỆT NAM", date,
			"KẾ HOẠCH", "Sơ kết 5 năm thực hiện Nghị quyết số 21-NQ/TW ngày 22/11/2012 của Bộ Chính trị",
			"Căn cứ nhiệm vụ được giao tại Nghị quyết số 21-NQ/TW ngày 22 tháng 11 năm 2012, Ban Kinh tế Trung ương …",
			"Số 999-KH/BKTTW được nhắc trong thân văn bản")
	}
	t.Run("match", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		checkLegalDraftIdentity(r, header("Số 214 - KH/BKTTW", "Hà Nội, ngày 09 tháng 01 năm 2018"), identityRow("214-KH/BKTTW", "2018-01-09", "dangcongsan"), "")
		if !r.Ready || r.Blocking != 0 || r.Identity == nil || r.Identity.TextNumber != "214-KH/BKTTW" ||
			r.Identity.TextDate != "2018-01-09" || r.Identity.TextNumberParagraph != 4 || r.Identity.TextDateParagraph != 6 ||
			r.Identity.NumberMismatch || r.Identity.DateMismatch || len(r.Warnings) != 0 {
			t.Fatalf("report = %+v identity %+v", r, r.Identity)
		}
	})
	t.Run("number misread", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		checkLegalDraftIdentity(r, header("Số 244-KH/BKTTW", "Hà Nội, ngày 09 tháng 01 năm 2018"), identityRow("214-KH/BKTTW", "2018-01-09", "dangcongsan"), "")
		w := identityWarning(r, legalDraftIdentityNumberMismatch)
		if r.Ready || r.Blocking != 1 || r.IdentityBlocking != 1 || w == nil || !w.Blocking || w.Paragraph != 4 ||
			!strings.Contains(w.Message, "244-KH/BKTTW, danh mục ghi 214-KH/BKTTW") || !strings.Contains(w.Message, "Sửa danh mục theo văn bản") ||
			!r.Identity.NumberMismatch || !r.Identity.CanFixCatalogue {
			t.Fatalf("report = %+v", r)
		}
	})
	t.Run("date off, kept", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		checkLegalDraftIdentity(r, header("SỐ 40-CT/TW", "Hà Nội, ngày 10 tháng 12 năm 2019"), identityRow("40-CT/TW", "2020-12-10", "dangcongsan"), types.LegalDraftIdentityKeep)
		w := identityWarning(r, legalDraftIdentityDateMismatch)
		if !r.Ready || r.Blocking != 0 || w == nil || w.Blocking || !strings.Contains(w.Message, "10/12/2019, danh mục ghi 10/12/2020") ||
			!strings.Contains(w.Message, "giữ nguyên") || !r.Identity.DateMismatch {
			t.Fatalf("report = %+v", r)
		}
	})
	t.Run("vbpl row cannot be fixed here", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		paras := identityParas("BỘ TÀI CHÍNH", "Số: 74/2025/TT-BTC", "Hà Nội, ngày 5 tháng 3 năm 2025", "THÔNG TƯ", "Căn cứ Luật …")
		checkLegalDraftIdentity(r, paras, identityRow("74/2025/TT-BTC", "2025-03-06", types.LegalDocumentSourceVBPL), "")
		w := identityWarning(r, legalDraftIdentityDateMismatch)
		if r.Ready || w == nil || r.Identity.CanFixCatalogue || !strings.Contains(w.Message, "Giữ nguyên") {
			t.Fatalf("report = %+v", r)
		}
	})
	t.Run("cover letter first", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		paras := identityParas("BAN TUYÊN GIÁO", "Số 1266-CV/BTGTW", "Hà Nội, ngày 27 tháng 8 năm 2021", "Kính gửi: các tỉnh ủy",
			"Trân trọng./.", "[Trang 2]", "BAN TUYÊN GIÁO", "Số 58 - KH/BTGTW", "Hà Nội, ngày 27 tháng 8 năm 2021", "KẾ HOẠCH")
		checkLegalDraftIdentity(r, paras, identityRow("58-KH/BTGTW", "2021-08-27", "dangcongsan"), "")
		w := identityWarning(r, legalDraftIdentityNumberLater)
		if !r.Ready || w == nil || w.Blocking || !strings.Contains(w.Message, "bắt đầu ở đoạn 8") || r.Identity.NumberMismatch {
			t.Fatalf("report = %+v", r)
		}
	})
	t.Run("no header", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		paras := identityParas("Đề cương tuyên truyền kỷ niệm 110 năm Ngày sinh đồng chí Nguyễn Duy Trinh", "I. KHÁI LƯỢC TIỂU SỬ")
		checkLegalDraftIdentity(r, paras, identityRow("8871-CV/BTGTW", "2020-07-02", "dangcongsan"), "")
		if w := identityWarning(r, legalDraftIdentityNumberMissing); r.Ready || r.IdentityBlocking != 1 || w == nil || !w.Blocking ||
			!r.Identity.NumberMissing || identityWarning(r, legalDraftIdentityDateMissing) == nil {
			t.Fatalf("report = %+v", r)
		}
		kept := &types.LegalDraftStructure{Ready: true}
		checkLegalDraftIdentity(kept, paras, identityRow("8871-CV/BTGTW", "2020-07-02", "dangcongsan"), types.LegalDraftIdentityKeep)
		if !kept.Ready {
			t.Fatalf("kept = %+v", kept)
		}
	})
	t.Run("no catalogue row", func(t *testing.T) {
		r := &types.LegalDraftStructure{Ready: true}
		checkLegalDraftIdentity(r, header("Số 1-KH/BKTTW", ""), nil, "")
		if r.Identity != nil || !r.Ready {
			t.Fatalf("report = %+v", r)
		}
	})
}

// A feed draft whose header disagrees with its catalogue row: approval is
// refused with the reasons until the reviewer fixes the catalogue (the row,
// its request and the draft take the printed number and date, logged).
func TestLegalFeedDraftIdentityFixCatalogue(t *testing.T) {
	svc, db, know, _, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	svc.kbs = draftNamedKBs{}
	if err := db.Exec(`ALTER TABLE knowledges ADD COLUMN created_at DATETIME`).Error; err != nil {
		t.Fatal(err)
	}
	svc.Push = NewLegalPushService(db, svc.feed, svc.kbs, repository.NewLegalRequestRepository(db), nil)
	ocr := strings.Replace(kl114OCR, "Số 114-KL/TW", "Số 144-KL/TW\n\nHà Nội, ngày 03 tháng 11 năm 2025", 1)
	svc.OCR = func(context.Context, []byte, string) (string, int, string, error) {
		return ocr, 2, "vietnamese_legal", nil
	}
	res, err := svc.PushFeedDraft(ctx, LegalFeedDraftInput{PDF: []byte("%PDF-1.4\nscan"), FileName: "kl.pdf", Metadata: legalPartyMeta()},
		LegalFeedActor{EndpointID: "apikey:9"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&types.LegalDocumentRequest{ID: "req-1", NumberKey: "114-KL/TW", DocumentNumber: "114-KL/TW",
		LegalDocumentID: res.LegalDocumentID, Status: types.LegalRequestRequested}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Open(ctx, res.Draft.ID, types.LegalDraftViewer{UserID: "u-super"}); err != nil {
		t.Fatal(err)
	}
	report, err := svc.Structure(ctx, res.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.Ready || report.Blocking != 2 || report.IdentityBlocking != 2 || report.Identity == nil ||
		report.Identity.TextNumber != "144-KL/TW" || report.Identity.TextDate != "2025-11-03" || !report.Identity.CanFixCatalogue {
		t.Fatalf("structure = %+v identity %+v", report, report.Identity)
	}
	if _, err := svc.Approve(ctx, res.Draft.ID, types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-dang"}); httpStatus(err) != http.StatusBadRequest ||
		!strings.Contains(err.Error(), "Số hiệu ở đầu văn bản là 144-KL/TW, danh mục ghi 114-KL/TW") ||
		!strings.Contains(err.Error(), "03/11/2025, danh mục ghi 03/11/2026") {
		t.Fatalf("approve without a choice: %v", err)
	}
	if _, err := svc.Approve(ctx, res.Draft.ID, types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-dang", Identity: "whatever"}); httpStatus(err) != http.StatusBadRequest {
		t.Fatalf("unknown choice: %v", err)
	}
	fix := types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-dang", Identity: types.LegalDraftIdentityFixCatalogue,
		ExpectedNumber: "144-KL/TW", ExpectedDate: "2025-11-03"}
	// the choice was made on other values than the text now prints
	stale := fix
	stale.ExpectedNumber = "114-KL/TW"
	if _, err := svc.Approve(ctx, res.Draft.ID, stale); httpStatus(err) != http.StatusConflict ||
		!strings.Contains(err.Error(), "văn bản đã đổi từ lần kiểm tra trước") {
		t.Fatalf("stale choice: %v", err)
	}
	// another row is already 144-KL/TW of that day: a duplicate, not a fix
	day, _ := time.Parse("2006-01-02", "2025-11-03")
	if err := db.Create(&types.LegalDocument{ID: "other", Source: "dangcongsan", DocumentNumber: "144-KL/TW", NumberKey: "144-KL/TW",
		IssuedOn: &day}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, res.Draft.ID, fix); httpStatus(err) != http.StatusConflict ||
		!strings.Contains(err.Error(), "bản trùng") {
		t.Fatalf("fix onto a duplicate: %v", err)
	}
	if err := db.Delete(&types.LegalDocument{}, "id = ?", "other").Error; err != nil {
		t.Fatal(err)
	}

	out, err := svc.Approve(ctx, res.Draft.ID, fix)
	if err != nil {
		t.Fatal(err)
	}
	if out.Draft.Status != types.LegalDraftApproved || out.Draft.DocumentNumber != "144-KL/TW" {
		t.Fatalf("approve = %+v", out.Draft)
	}
	var row types.LegalDocument
	db.Where("id = ?", res.LegalDocumentID).First(&row)
	if row.DocumentNumber != "144-KL/TW" || row.NumberKey != "144-KL/TW" || row.IssuedOn.Format("2006-01-02") != "2025-11-03" {
		t.Fatalf("catalogue row = %+v", row)
	}
	var req types.LegalDocumentRequest
	db.Where("id = ?", "req-1").First(&req)
	// the request keeps the number it was made with, linked by id
	if req.NumberKey != "114-KL/TW" || req.LegalDocumentID != res.LegalDocumentID {
		t.Fatalf("request = %+v", req)
	}
	if row.ReviewedBy != "u-super" || row.ReviewedAt == nil {
		t.Fatalf("row not marked reviewed: %+v", row)
	}
	var detail string
	db.Raw(`SELECT detail FROM legal_feed_log WHERE action = 'manual_fix' AND vbpl_id = ?`, res.LegalDocumentID).Scan(&detail)
	if !strings.Contains(detail, `"old_document_number":"114-KL/TW"`) || !strings.Contains(detail, `"new_issued_on":"2025-11-03"`) ||
		!strings.Contains(detail, `"user_id":"u-super"`) {
		t.Fatalf("log detail = %s", detail)
	}
	if m := know.lastMeta; m["doc_number"] != "144-KL/TW" || m["issue_date"] != "2025-11-03" {
		t.Fatalf("ingested meta = %v", m)
	}
}

// "keep" approves a header that disagrees as it is; the catalogue stays.
func TestLegalFeedDraftIdentityKeep(t *testing.T) {
	svc, db, _, _, _, _, _ := newDraftTestService(t)
	ctx := superAdminCtx()
	svc.kbs = draftNamedKBs{}
	if err := db.Exec(`ALTER TABLE knowledges ADD COLUMN created_at DATETIME`).Error; err != nil {
		t.Fatal(err)
	}
	svc.Push = NewLegalPushService(db, svc.feed, svc.kbs, repository.NewLegalRequestRepository(db), nil)
	ocr := strings.Replace(kl114OCR, "Số 114-KL/TW", "Số 114-KL/TW\n\nHà Nội, ngày 03 tháng 11 năm 2025", 1)
	svc.OCR = func(context.Context, []byte, string) (string, int, string, error) {
		return ocr, 2, "vietnamese_legal", nil
	}
	res, err := svc.PushFeedDraft(ctx, LegalFeedDraftInput{PDF: []byte("%PDF-1.4\nscan"), FileName: "kl.pdf", Metadata: legalPartyMeta()},
		LegalFeedActor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Open(ctx, res.Draft.ID, types.LegalDraftViewer{UserID: "u-super"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, res.Draft.ID, types.LegalDraftApproveOptions{KnowledgeBaseID: "kb-dang", Identity: types.LegalDraftIdentityKeep, ExpectedNumber: "114-KL/TW", ExpectedDate: "2025-11-03"}); err != nil {
		t.Fatal(err)
	}
	var row types.LegalDocument
	db.Where("id = ?", res.LegalDocumentID).First(&row)
	if row.IssuedOn.Format("2006-01-02") != "2026-11-03" {
		t.Fatalf("catalogue changed: %+v", row)
	}
}
