package service

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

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
// mismatch — or a header with no "Số …" line — blocks approval until the
// reviewer fixes the text or chooses, on approval, to correct the catalogue
// (feed rows) or keep both as they are (a cover letter on the first page,
// an attachment without a header).

// Warning codes of the identity check (all start with legalDraftIdentityPrefix).
const (
	legalDraftIdentityPrefix         = "identity_"
	legalDraftIdentityNumberMismatch = "identity_number_mismatch"
	legalDraftIdentityNumberLater    = "identity_number_later"
	legalDraftIdentityNumberMissing  = "identity_number_missing"
	legalDraftIdentityDateMismatch   = "identity_date_mismatch"
	legalDraftIdentityDateMissing    = "identity_date_missing"
)

// legalDraftIdentityKeptAction is the legal_feed_log action of an approval
// that kept a header disagreeing with the catalogue.
const legalDraftIdentityKeptAction = "identity_kept"

// legalDraftNotReadyPrefix starts the message of an approval refused for
// what the text says (the review page then checks the structure again).
const legalDraftNotReadyPrefix = "chưa duyệt được: "

// legalDraftHeaderParagraphs bounds the header: the issuing body, "Số …",
// place and date, type and trích yếu come before this many paragraphs.
const legalDraftHeaderParagraphs = 15

// legalDraftPlaceWords bounds the place before ", ngày …" ("Thành phố Hồ
// Chí Minh").
const legalDraftPlaceWords = 6

// a số hiệu once spaces around "/" and "-" are gone: "214-KH/BKTTW",
// "12/2024/NĐ-CP", "45/KH-UBND", "03-QĐi/TW", "24/2018/QH14",
// "17-HD/BTGDVTW-BCĐ", "12/2024/TTLT-BTC-BKH&ĐT", "66.16/2026/NĐ-CP"
const legalDraftNumberPattern = `(\d{1,5}(?:\.\d{1,3})?[a-zA-Z]?(?:/\d{2,4})?[/-]\p{L}[\p{L}\p{N}&_]*(?:[/-]\p{L}[\p{L}\p{N}&_]*)*)(?:[^\p{L}\p{N}&_]|$)`

var (
	// the paragraph where the body starts (the header is above it)
	legalDraftBodyStartRe = regexp.MustCompile(`(?i)^(căn\s+cứ|điều\s+\d|kính\s+gửi|phần\s+thứ|chương\s+[ivxlc\d])`)
	legalDraftNumberGapRe = regexp.MustCompile(`\s*([/-])\s*`)
	// "Số 214-KH/BKTTW", "Số: 12/2024/TT-BTTTT", "SỐ 40-CT/TW", "Luật số: 24/2018/QH14":
	// the number right after the label (never "Số liệu … 12/2024/NĐ-CP")
	legalDraftNumberLineRe = regexp.MustCompile(`(?i)^[\s*_|]*(?:luật\s+)?số\s*[:：.]?\s*` + legalDraftNumberPattern)
	// "BỘ TÀI CHÍNH Số: 12/2024/TT-BTC": the issuing body in capitals, then the label
	legalDraftCapsNumberRe = regexp.MustCompile(`^([\p{Lu}\s,.*&\-]{3,120}?)\s(?:LUẬT\s+|Luật\s+)?(?:SỐ|Số|số)\s*[:：.]?\s*` +
		legalDraftNumberPattern)
	// a caps prefix ending in a document type cites a number ("KẾ HOẠCH THỰC
	// HIỆN NGHỊ QUYẾT SỐ 18-NQ/TW", "KÈM THEO QUYẾT ĐỊNH SỐ"); an issuing
	// body may hold such words inside ("BỘ KẾ HOẠCH VÀ ĐẦU TƯ Số: …")
	legalDraftCapsCitesRe = regexp.MustCompile(`(?:NGHỊ\s+QUYẾT|QUYẾT\s+ĐỊNH|NGHỊ\s+ĐỊNH|KẾ\s+HOẠCH|CHỈ\s+THỊ|KẾT\s+LUẬN|` +
		`HƯỚNG\s+DẪN|THÔNG\s+TƯ|THÔNG\s+BÁO|QUY\s+ĐỊNH|QUY\s+CHẾ|CÔNG\s+VĂN|PHÁP\s+LỆNH|BÁO\s+CÁO|` +
		`TỜ\s+TRÌNH|HIẾN\s+PHÁP|BỘ\s+LUẬT|LUẬT\s+[\p{Lu}\s]+?)[\s,.]*$`)
	// "Độc lập - Tự do - Hạnh phúc" of a State header read into the date paragraph
	legalDraftMottoRe = regexp.MustCompile(`(?i)độc\s+lập\s*-\s*tự\s+do\s*-\s*hạnh\s+phúc`)
	// "ngày 09 tháng 01 năm 2018"
	legalDraftDateRe = regexp.MustCompile(`(?i)ngày\s+(\d{1,2})\s+tháng\s+(\d{1,2})\s+năm\s+(\d{4})`)
	// a two-column header read date first: "Hà Nội, ngày 06 tháng 6 năm 2025 Số 163-KL/TW"
	legalDraftDateNumberRe = regexp.MustCompile(`(?i)ngày\s+\d{1,2}\s+tháng\s+\d{1,2}\s+năm\s+\d{4}[\s,.]+(?:luật\s+)?số\s*[:：.]?\s*` +
		legalDraftNumberPattern)
	legalDraftDateEndRe = regexp.MustCompile(`^[\s.*_]*$`)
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

// legalDraftLine is a paragraph as the identity check reads it: NFC, dash
// and letter look-alikes folded, no spaces around "/" and "-" ("Số 58 -
// KH/BTGTW", "12/2024/NĐ – CP").
func legalDraftLine(text string) string {
	return strings.Trim(legalDraftNumberGapRe.ReplaceAllString(vietnamese_legal.FoldNumberLookalikes(text), "$1"), " \t*_")
}

// legalDraftOwnNumber is the số hiệu a header paragraph states as the
// document's own: "Số …" first, after the issuing body in capitals (not a
// caps title citing a document: "KẾ HOẠCH THỰC HIỆN NGHỊ QUYẾT SỐ …"), or
// right after the date of a two-column header read date first; "" otherwise.
func legalDraftOwnNumber(text string) string {
	if n := legalDraftLabelNumber(text); n != "" {
		return n
	}
	line := legalDraftLine(text)
	if m := legalDraftCapsNumberRe.FindStringSubmatch(line); m != nil && !legalDraftCapsCitesRe.MatchString(m[1]) {
		return m[2]
	}
	if m := legalDraftDateNumberRe.FindStringSubmatchIndex(line); m != nil {
		if _, ok := legalDraftDate(line[:m[1]]); ok {
			return line[m[2]:m[3]]
		}
	}
	return ""
}

// legalDraftLabelNumber is the number of a paragraph that starts with the
// label ("Số …", "Luật số …"): the only form trusted below the header.
func legalDraftLabelNumber(text string) string {
	if m := legalDraftNumberLineRe.FindStringSubmatch(legalDraftLine(text)); m != nil {
		return m[1]
	}
	return ""
}

// legalDraftDate is the issue date a paragraph states as the document's:
// "ngày … tháng … năm …" alone, or after a place ("Hà Nội, ngày …", "Quận 1
// ngày …") that is all that stands before it besides the "Số …" line or
// the issuing body of a two-column header read as one paragraph. After the
// date may come nothing, the "Số …" line (date-first two-column header) or,
// when a place leads, the trích yếu glued on. A title that cites a date
// ("… quy định chi tiết Luật, ngày 01 tháng 7 năm 2024", "ngày 03 tháng 02
// năm 2020 của Chính phủ …") is not one.
func legalDraftDate(text string) (time.Time, bool) {
	line := strings.TrimSpace(legalDraftMottoRe.ReplaceAllString(legalDraftLine(text), " "))
	for _, loc := range legalDraftDateRe.FindAllStringSubmatchIndex(line, -1) {
		prefix := strings.TrimRight(strings.TrimSpace(line[:loc[0]]), ",")
		if !legalDraftDatePrefixOK(prefix) {
			continue
		}
		suffix := line[loc[1]:]
		switch {
		case legalDraftDateEndRe.MatchString(suffix):
		case legalDraftNumberLineRe.MatchString(strings.TrimLeft(suffix, " ,.")):
		case prefix != "" && legalDraftOwnNumber(prefix) == "" && strings.ToUpper(prefix) != prefix &&
			legalDraftStartsUpper(suffix):
			// "Hà Nội, ngày … Báo chí tuyên truyền …": a place leads and the
			// trích yếu follows ("…, ngày … của Chính phủ" cites a date)
		default:
			continue
		}
		d, _ := strconv.Atoi(line[loc[2]:loc[3]])
		mo, _ := strconv.Atoi(line[loc[4]:loc[5]])
		y, _ := strconv.Atoi(line[loc[6]:loc[7]])
		t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		if t.Day() != d || int(t.Month()) != mo { // 31/02 and the like
			continue
		}
		return t, true
	}
	return time.Time{}, false
}

func legalDraftStartsUpper(s string) bool {
	for _, r := range strings.TrimLeft(s, " ,.") {
		return unicode.IsUpper(r)
	}
	return false
}

// legalDraftPlaceUnits are the lower-case words a place may hold ("Thành
// phố Hồ Chí Minh", "tỉnh Hà Giang").
var legalDraftPlaceUnits = map[string]bool{"phố": true, "thành": true, "tỉnh": true, "thị": true, "xã": true, "huyện": true,
	"quận": true, "phường": true, "trấn": true}

// legalDraftDatePrefixOK: what stands before "ngày …" is nothing, or a place
// (capitalised words, a district number) preceded by nothing, the "Số …"
// line or a capitals-only issuing body.
func legalDraftDatePrefixOK(prefix string) bool {
	if prefix == "" {
		return true
	}
	words := strings.Fields(prefix)
	i := len(words)
	for i > 0 && len(words)-i < legalDraftPlaceWords {
		w := strings.Trim(words[i-1], ",")
		r := []rune(w)
		// a district number ("Quận 1") counts, a số hiệu does not
		digits := i > 1 && strings.IndexFunc(w, func(c rune) bool { return !unicode.IsDigit(c) }) < 0
		if len(r) == 0 || !(unicode.IsUpper(r[0]) || digits || legalDraftPlaceUnits[w]) {
			break
		}
		i--
	}
	if i == len(words) {
		return false // no place
	}
	rest := strings.TrimSpace(strings.Join(words[:i], " "))
	if rest == "" || legalDraftOwnNumber(rest) != "" {
		return true
	}
	return strings.ToUpper(rest) == rest // the issuing body in capitals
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
// ("" while reviewing): with LegalDraftIdentityKeep a mismatch or a missing
// number stays a warning instead of blocking. A nil row adds nothing.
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
		id.NumberMissing = true
		add(legalDraftIdentityNumberMissing, legalDraftSeverityError,
			fmt.Sprintf("Không thấy dòng «Số …» ở đầu văn bản; danh mục ghi %s. Đối chiếu bản PDF: OCR hay đọc sai chữ «Số» "+
				"hoặc số viết tay — sửa dòng đó rồi bấm «Kiểm tra cấu trúc». Nếu bản scan không in số (chỉ có phụ lục…), "+
				"khi duyệt chọn «Giữ nguyên».", row.DocumentNumber), -1, true)
	case vietnamese_legal.CatalogNumberKey(id.TextNumber) != key:
		later := -1
		for _, p := range paras {
			if p.Index > id.TextNumberParagraph && !p.Marker {
				if n := legalDraftLabelNumber(p.Text); n != "" && vietnamese_legal.CatalogNumberKey(n) == key {
					later = p.Index
					break
				}
			}
		}
		if later >= 0 {
			// the catalogued document starts further down: a cover letter
			// (Công văn) on the first page, not a misread
			add(legalDraftIdentityNumberLater, legalDraftSeverityWarning,
				fmt.Sprintf("Đầu văn bản là số %s (có thể là công văn gửi kèm); văn bản %s bắt đầu ở đoạn %d. "+
					"Nếu phần đầu không thuộc văn bản này, xóa nó trước khi duyệt.", id.TextNumber, row.DocumentNumber, later+1),
				id.TextNumberParagraph, false)
			report.Warnings[len(report.Warnings)-1].Paragraphs = []int{id.TextNumberParagraph, later}
			break
		}
		id.NumberMismatch = true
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

// sameIdentity: the header read at approval still prints the number and
// date the reviewer chose on (from the last structure check). A nil
// identity (no catalogue row) has nothing to compare.
func sameIdentity(id *types.LegalDraftIdentity, number, date string) error {
	if id == nil {
		return nil
	}
	if vietnamese_legal.CatalogNumberKey(id.TextNumber) == vietnamese_legal.CatalogNumberKey(number) &&
		id.TextDate == strings.TrimSpace(date) {
		return nil
	}
	shown := func(v, none string) string {
		if v == "" {
			return none
		}
		return v
	}
	return apperrors.NewConflictError(fmt.Sprintf(legalDraftNotReadyPrefix+"văn bản đã đổi từ lần kiểm tra trước: đầu văn bản "+
		"bây giờ ghi số %s, ngày %s. Bấm «Kiểm tra cấu trúc» lại rồi chọn cách xử lý.",
		shown(id.TextNumber, "(không thấy)"), shown(viDate(id.TextDate), "(không thấy)")))
}

// fixCatalogueIdentity corrects the draft's catalogue row to what the draft
// prints (the reviewer chose LegalDraftIdentityFixCatalogue on approval):
// the số hiệu (number key, title; the draft too) and the ngày ban hành (and
// the effective date when it was the same day). Only feed rows; the row is
// marked reviewed (later feed values wait in source_pending) and the old
// values go to legal_feed_log (action manual_fix) in the same transaction.
// Requests keep the number they were made with: they stay linked to the
// row by id. Returns the row as it now is.
func (s *LegalDraftService) fixCatalogueIdentity(ctx context.Context, d *types.LegalDocumentDraft, row *types.LegalDocument,
	id *types.LegalDraftIdentity, caller types.Caller,
) (*types.LegalDocument, error) {
	if id != nil && id.NumberMissing {
		// the date alone could be corrected, but the draft would still block
		return nil, apperrors.NewBadRequestError(legalDraftNotReadyPrefix + "đầu văn bản không có dòng «Số …»: sửa văn bản theo bản PDF, " +
			"hoặc chọn «Giữ nguyên» — danh mục không đổi")
	}
	if id == nil || (!id.NumberMismatch && !id.DateMismatch) {
		return row, nil
	}
	if !id.CanFixCatalogue {
		return nil, apperrors.NewBadRequestError("danh mục của vbpl.vn không sửa từ bản nháp: sửa văn bản theo bản PDF, hoặc chọn «Giữ nguyên»")
	}
	if s.feed == nil || s.feed.db == nil {
		return nil, apperrors.NewServiceUnavailableError("danh mục văn bản không dùng được")
	}
	now := time.Now()
	rowUpdates := map[string]any{"updated_at": now, "reviewed_by": caller.UserID, "reviewed_at": now}
	detail := map[string]any{"draft_id": d.ID, "user_id": caller.UserID}
	var changes []string
	oldKey := legalDraftCatalogueKey(row)
	newNumber, newKey := row.DocumentNumber, oldKey
	if id.NumberMismatch {
		newNumber = id.TextNumber
		newKey = vietnamese_legal.CatalogNumberKey(newNumber)
		// "05/2024/QĐ" against "05/2024/QĐ-TTg": a number read short (or a
		// catalogue cut short) is fixed in the text, never by truncating
		if strings.HasPrefix(oldKey, newKey) || strings.HasPrefix(newKey, oldKey) {
			if len(newKey) < len(oldKey) {
				return nil, apperrors.NewBadRequestError(fmt.Sprintf("số hiệu ở đầu văn bản %s là phần đầu của %s trong danh mục: "+
					"có thể văn bản bị đọc thiếu — sửa dòng «Số …» theo bản PDF", newNumber, row.DocumentNumber))
			}
		}
		rowUpdates["document_number"], rowUpdates["number_key"] = newNumber, newKey
		if strings.Contains(row.Title, row.DocumentNumber) {
			rowUpdates["title"] = strings.Replace(row.Title, row.DocumentNumber, newNumber, 1)
		} else {
			logger.Warnf(ctx, "[LegalDraft] draft %s: title of %s does not spell %s, left as is", d.ID, row.ID, row.DocumentNumber)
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
		if row.EffectiveOn != nil && row.EffectiveOn.Format("2006-01-02") == id.CatalogueDate {
			rowUpdates["effective_on"] = t
			detail["old_effective_on"], detail["new_effective_on"] = id.CatalogueDate, id.TextDate
		}
		changes = append(changes, fmt.Sprintf("ngày ban hành %s → %s", viDate(id.CatalogueDate), viDate(id.TextDate)))
	}

	actor := LegalFeedActor{TenantID: caller.TenantID, UserID: caller.UserID, Channel: types.ChannelWeb}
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
		// the row as the check read it (another correction in between → conflict)
		res := tx.Model(&types.LegalDocument{}).Where("id = ? AND number_key = ?", row.ID, row.NumberKey).Updates(rowUpdates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return apperrors.NewConflictError("dòng danh mục " + row.ID + " vừa đổi: kiểm tra cấu trúc lại rồi duyệt")
		}
		if id.NumberMismatch {
			draftUpdates := map[string]any{"document_number": newNumber}
			if strings.Contains(d.Title, row.DocumentNumber) {
				draftUpdates["title"] = strings.Replace(d.Title, row.DocumentNumber, newNumber, 1)
			}
			if err := tx.Model(&types.LegalDocumentDraft{}).Where("id = ?", d.ID).Updates(draftUpdates).Error; err != nil {
				return err
			}
		}
		return insertLegalFeedLog(ctx, tx, actor, LegalFeedEntry{
			Action: "manual_fix", VBPLID: row.ID, DocumentNumber: newNumber, Detail: detail,
			Reason: "Duyệt bản nháp OCR " + d.ID + ": sửa danh mục theo văn bản (" + strings.Join(changes, "; ") + ")",
		})
	})
	if err != nil {
		return nil, err
	}
	if id.NumberMismatch {
		if strings.Contains(d.Title, row.DocumentNumber) {
			d.Title = strings.Replace(d.Title, row.DocumentNumber, newNumber, 1)
		}
		d.DocumentNumber = newNumber
	}
	logger.Infof(ctx, "[LegalDraft] draft %s: catalogue row %s corrected by %s: %s", d.ID, row.ID, caller.UserID,
		strings.Join(changes, "; "))
	fixed := s.catalogueRow(ctx, d)
	if fixed == nil {
		return nil, apperrors.NewConflictError("dòng danh mục " + row.ID + " không còn")
	}
	return fixed, nil
}
