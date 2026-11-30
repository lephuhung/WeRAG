package service

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
	"gorm.io/gorm"
)

// The identity check of a reviewed draft: the số hiệu and the ngày ban hành
// its header prints, against the catalogue row it is ingested as. A scan's
// handwritten number is easy to misread (214 → 244) and a portal's
// metadata is sometimes wrong (a year off, a truncated number), so a
// mismatch blocks approval until the reviewer fixes the text or chooses,
// on approval, to correct the catalogue (feed rows) or keep both as they
// are (a cover letter on the first page).

// Warning codes of the identity check (all start with legalDraftIdentityPrefix).
const (
	legalDraftIdentityPrefix         = "identity_"
	legalDraftIdentityNumberMismatch = "identity_number_mismatch"
	legalDraftIdentityNumberLater    = "identity_number_later"
	legalDraftIdentityNumberMissing  = "identity_number_missing"
	legalDraftIdentityDateMismatch   = "identity_date_mismatch"
	legalDraftIdentityDateMissing    = "identity_date_missing"
)

// legalDraftHeaderParagraphs bounds the header: the issuing body, "Số …",
// place and date, type and trích yếu come before this many paragraphs.
const legalDraftHeaderParagraphs = 15

var (
	// the paragraph where the body starts (the header is above it)
	legalDraftBodyStartRe = regexp.MustCompile(`(?i)^(căn\s+cứ|điều\s+\d|kính\s+gửi|phần\s+thứ|chương\s+[ivxlc\d])`)
	// "Số 214-KH/BKTTW", "Số: 12/2024/TT-BTTTT", "SỐ 40-CT/TW"
	// (no \b: RE2's word boundary is ASCII-only, "ố" is not a word letter to it)
	legalDraftNumberLineRe = regexp.MustCompile(`(?i)^[\s*_|]*số(?:[\s:：.]|\d|$)`)
	// "Hà Nội, ngày 09 tháng 01 năm 2018"
	legalDraftPlaceDateRe = regexp.MustCompile(`(?i)^[^,\d]{0,60},\s*ngày\s+(\d{1,2})\s+tháng\s+(\d{1,2})\s+năm\s+(\d{4})`)
	legalDraftDateLineRe  = regexp.MustCompile(`(?i)^ngày\s+(\d{1,2})\s+tháng\s+(\d{1,2})\s+năm\s+(\d{4})`)
)

// legalDraftHeader is the paragraphs of the header: up to the first body
// paragraph ("Căn cứ…", "Điều 1.", "Kính gửi:"), at most
// legalDraftHeaderParagraphs of them, page markers left out.
func legalDraftHeader(paras []LegalDraftParagraph) []LegalDraftParagraph {
	var out []LegalDraftParagraph
	for _, p := range paras {
		if p.Marker || p.WarningPage != 0 || strings.TrimSpace(p.Text) == "" {
			continue
		}
		if legalDraftBodyStartRe.MatchString(strings.TrimSpace(p.Text)) || len(out) >= legalDraftHeaderParagraphs {
			break
		}
		out = append(out, p)
	}
	return out
}

// legalDraftOwnNumber is the số hiệu a "Số …" paragraph states ("" when
// the paragraph is not one).
func legalDraftOwnNumber(text string) string {
	text = strings.TrimSpace(text)
	if !legalDraftNumberLineRe.MatchString(text) {
		return ""
	}
	return vietnamese_legal.RecoverDocumentNumber(text)
}

func legalDraftDate(text string) (time.Time, bool) {
	text = strings.TrimSpace(text)
	m := legalDraftPlaceDateRe.FindStringSubmatch(text)
	if m == nil {
		m = legalDraftDateLineRe.FindStringSubmatch(text)
	}
	if m == nil {
		return time.Time{}, false
	}
	d, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	y, _ := strconv.Atoi(m[3])
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d || int(t.Month()) != mo { // 31/02 and the like
		return time.Time{}, false
	}
	return t, true
}

func legalDraftCatalogueKey(row *types.LegalDocument) string {
	if k := strings.TrimSpace(row.NumberKey); k != "" {
		return k
	}
	return vietnamese_legal.CatalogNumberKey(row.DocumentNumber)
}

// viDate is a YYYY-MM-DD date as "dd/mm/yyyy".
func viDate(iso string) string {
	if t, err := time.Parse("2006-01-02", iso); err == nil {
		return t.Format("02/01/2006")
	}
	return iso
}

// checkLegalDraftIdentity adds the identity of the draft (what its header
// prints against the catalogue row) and its warnings to the report, then
// recounts what blocks. choice is the reviewer's decision on approval
// ("" while reviewing): with LegalDraftIdentityKeep a mismatch stays a
// warning instead of blocking. A nil row (no catalogue row) adds nothing.
func checkLegalDraftIdentity(report *types.LegalDraftStructure, paras []LegalDraftParagraph, row *types.LegalDocument,
	choice string,
) {
	if report == nil || row == nil {
		return
	}
	id := &types.LegalDraftIdentity{
		TextNumberParagraph: -1, TextDateParagraph: -1,
		CatalogueID: row.ID, CatalogueNumber: row.DocumentNumber, CanFixCatalogue: row.IsFeedRow(),
	}
	if row.IssuedOn != nil {
		id.CatalogueDate = row.IssuedOn.Format("2006-01-02")
	}
	for _, p := range legalDraftHeader(paras) {
		if id.TextNumber == "" {
			if n := legalDraftOwnNumber(p.Text); n != "" {
				id.TextNumber, id.TextNumberParagraph = n, p.Index
			}
		}
		if id.TextDate == "" {
			if t, ok := legalDraftDate(p.Text); ok {
				id.TextDate, id.TextDateParagraph = t.Format("2006-01-02"), p.Index
			}
		}
	}
	report.Identity = id

	keep := choice == types.LegalDraftIdentityKeep
	add := func(code, severity, msg string, paragraph int, blocking bool) {
		if blocking && keep {
			severity, blocking = legalDraftSeverityWarning, false
			msg += " (đã chọn giữ nguyên khi duyệt)"
		}
		report.Warnings = append(report.Warnings, types.LegalDraftWarning{
			Code: code, Severity: severity, Message: msg, Paragraph: paragraph, Blocking: blocking,
		})
	}
	catalogueFix := "Nếu danh mục sai: khi bấm «Duyệt và nạp», chọn «Sửa danh mục theo văn bản»."
	if !id.CanFixCatalogue {
		catalogueFix = "Danh mục vbpl.vn không sửa được ở đây: nếu chắc chắn văn bản đúng, khi duyệt chọn «Giữ nguyên» và báo quản trị."
	}

	key := legalDraftCatalogueKey(row)
	switch {
	case id.TextNumber == "":
		add(legalDraftIdentityNumberMissing, legalDraftSeverityWarning,
			fmt.Sprintf("Không thấy dòng «Số …» ở đầu văn bản; danh mục ghi %s. Đối chiếu số hiệu trên bản PDF "+
				"(OCR hay đọc sai chữ «Số» hoặc số viết tay).", row.DocumentNumber), -1, false)
	case vietnamese_legal.CatalogNumberKey(id.TextNumber) != key:
		id.NumberMismatch = true
		later := -1
		for _, p := range paras {
			if p.Index > id.TextNumberParagraph && !p.Marker {
				if n := legalDraftOwnNumber(p.Text); n != "" && vietnamese_legal.CatalogNumberKey(n) == key {
					later = p.Index
					break
				}
			}
		}
		if later >= 0 {
			// the catalogued document starts further down: a cover letter
			// (Công văn) on the first page, not a misread
			id.NumberMismatch = false
			add(legalDraftIdentityNumberLater, legalDraftSeverityWarning,
				fmt.Sprintf("Đầu văn bản là số %s (có thể là công văn gửi kèm); văn bản %s bắt đầu ở đoạn %d. "+
					"Nếu phần đầu không thuộc văn bản này, xóa nó trước khi duyệt.", id.TextNumber, row.DocumentNumber, later+1),
				id.TextNumberParagraph, false)
			break
		}
		add(legalDraftIdentityNumberMismatch, legalDraftSeverityError,
			fmt.Sprintf("Số hiệu ở đầu văn bản là %s, danh mục ghi %s. Nếu OCR đọc sai: sửa dòng «Số …» theo bản PDF "+
				"rồi bấm «Kiểm tra cấu trúc». %s", id.TextNumber, row.DocumentNumber, catalogueFix),
			id.TextNumberParagraph, true)
	}
	switch {
	case id.TextDate == "":
		add(legalDraftIdentityDateMissing, legalDraftSeverityInfo,
			"Không thấy dòng ngày ban hành («…, ngày … tháng … năm …») ở đầu văn bản: chưa so được ngày với danh mục.", -1, false)
	case id.CatalogueDate != "" && id.TextDate != id.CatalogueDate:
		id.DateMismatch = true
		add(legalDraftIdentityDateMismatch, legalDraftSeverityError,
			fmt.Sprintf("Ngày ban hành ở đầu văn bản là %s, danh mục ghi %s. Nếu OCR đọc sai: sửa dòng ngày theo bản PDF "+
				"rồi bấm «Kiểm tra cấu trúc». %s", viDate(id.TextDate), viDate(id.CatalogueDate), catalogueFix),
			id.TextDateParagraph, true)
	}
	recountLegalDraftBlocking(report)
}

// recountLegalDraftBlocking recounts the blocking warnings (all, and the
// identity ones an approval choice settles) and whether the draft is ready.
func recountLegalDraftBlocking(report *types.LegalDraftStructure) {
	report.Blocking, report.IdentityBlocking = 0, 0
	for _, w := range report.Warnings {
		if !w.Blocking {
			continue
		}
		report.Blocking++
		if strings.HasPrefix(w.Code, legalDraftIdentityPrefix) {
			report.IdentityBlocking++
		}
	}
	report.Ready = report.Blocking == 0
}

// fixCatalogueIdentity corrects the draft's catalogue row to what the draft
// prints (the reviewer chose LegalDraftIdentityFixCatalogue on approval):
// the số hiệu (number key, title, open requests, the draft) and the ngày
// ban hành (and the effective date when it was the same day). Only feed
// rows; the old values go to legal_feed_log (action manual_fix). Returns
// the row as it now is.
func (s *LegalDraftService) fixCatalogueIdentity(ctx context.Context, d *types.LegalDocumentDraft, row *types.LegalDocument,
	id *types.LegalDraftIdentity, caller types.Caller,
) (*types.LegalDocument, error) {
	if id == nil || (!id.NumberMismatch && !id.DateMismatch) {
		return row, nil
	}
	if !id.CanFixCatalogue {
		return nil, apperrors.NewBadRequestError("danh mục của vbpl.vn không sửa từ bản nháp: sửa văn bản theo bản PDF, hoặc chọn «Giữ nguyên»")
	}
	if s.feed == nil || s.feed.db == nil {
		return nil, apperrors.NewServiceUnavailableError("danh mục văn bản không dùng được")
	}
	rowUpdates := map[string]any{"updated_at": time.Now()}
	detail := map[string]any{"draft_id": d.ID, "user_id": caller.UserID}
	var changes []string
	newNumber, newKey := row.DocumentNumber, legalDraftCatalogueKey(row)
	if id.NumberMismatch {
		newNumber = vietnamese_legal.NormalizeOwnDocumentNumber(id.TextNumber)
		if newNumber == "" {
			return nil, apperrors.NewBadRequestError(fmt.Sprintf("số hiệu %q ở đầu văn bản không đúng dạng số hiệu: sửa văn bản trước", id.TextNumber))
		}
		newKey = vietnamese_legal.CatalogNumberKey(newNumber)
		rowUpdates["document_number"], rowUpdates["number_key"] = newNumber, newKey
		if strings.Contains(row.Title, row.DocumentNumber) {
			rowUpdates["title"] = strings.Replace(row.Title, row.DocumentNumber, newNumber, 1)
		}
		detail["old_document_number"], detail["new_document_number"] = row.DocumentNumber, newNumber
		detail["old_number_key"] = row.NumberKey
		changes = append(changes, fmt.Sprintf("số hiệu %s → %s", row.DocumentNumber, newNumber))
	}
	issued := row.IssuedOn
	if id.DateMismatch {
		t, err := time.Parse("2006-01-02", id.TextDate)
		if err != nil {
			return nil, apperrors.NewBadRequestError("ngày ở đầu văn bản không đọc được: " + id.TextDate)
		}
		issued = &t
		rowUpdates["issued_on"] = t
		detail["old_issued_on"], detail["new_issued_on"] = id.CatalogueDate, id.TextDate
		if row.EffectiveOn != nil && row.IssuedOn != nil && row.EffectiveOn.Format("2006-01-02") == id.CatalogueDate {
			rowUpdates["effective_on"] = t
			detail["old_effective_on"], detail["new_effective_on"] = id.CatalogueDate, id.TextDate
		}
		changes = append(changes, fmt.Sprintf("ngày ban hành %s → %s", viDate(id.CatalogueDate), viDate(id.TextDate)))
	}

	err := s.feed.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// another row is already this document (same number, same day): a
		// duplicate to sort out, not a correction
		if issued != nil {
			var other types.LegalDocument
			if err := tx.Where("number_key = ? AND issued_on = ? AND id <> ?", newKey, *issued, row.ID).
				Limit(1).Find(&other).Error; err != nil {
				return err
			}
			if other.ID != "" {
				return apperrors.NewConflictError(fmt.Sprintf("danh mục đã có văn bản %s ngày %s (%s): có thể là bản trùng — "+
					"không sửa danh mục, báo quản trị gộp hai dòng", other.DocumentNumber, issued.Format("02/01/2006"), other.ID))
			}
		}
		res := tx.Model(&types.LegalDocument{}).Where("id = ? AND number_key = ?", row.ID, row.NumberKey).Updates(rowUpdates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return apperrors.NewConflictError("dòng danh mục " + row.ID + " vừa đổi: kiểm tra cấu trúc lại rồi duyệt")
		}
		if id.NumberMismatch {
			if err := tx.Model(&types.LegalDocumentRequest{}).Where("legal_document_id = ?", row.ID).
				Updates(map[string]any{"number_key": newKey, "document_number": newNumber, "updated_at": time.Now()}).Error; err != nil {
				return err
			}
			draftUpdates := map[string]any{"document_number": newNumber}
			if strings.Contains(d.Title, row.DocumentNumber) {
				draftUpdates["title"] = strings.Replace(d.Title, row.DocumentNumber, newNumber, 1)
			}
			if err := tx.Model(&types.LegalDocumentDraft{}).Where("id = ?", d.ID).Updates(draftUpdates).Error; err != nil {
				return err
			}
			d.DocumentNumber = newNumber
			if t, ok := draftUpdates["title"].(string); ok {
				d.Title = t
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	WriteLegalFeedLog(ctx, s.feed.db, LegalFeedActor{TenantID: caller.TenantID, UserID: caller.UserID, Channel: types.ChannelWeb},
		LegalFeedEntry{
			Action: "manual_fix", VBPLID: row.ID, DocumentNumber: newNumber, Detail: detail,
			Reason: "Duyệt bản nháp OCR " + d.ID + ": sửa danh mục theo văn bản (" + strings.Join(changes, "; ") + ")",
		})
	logger.Infof(ctx, "[LegalDraft] draft %s: catalogue row %s corrected by %s: %s", d.ID, row.ID, caller.UserID,
		strings.Join(changes, "; "))
	fixed := s.catalogueRow(ctx, d)
	if fixed == nil {
		return nil, apperrors.NewConflictError("dòng danh mục " + row.ID + " không còn")
	}
	return fixed, nil
}
