package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/alerting/telegram"
	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// The nightly sync report: what each nightly vbpl.vn sync brought, for the
// SuperAdmin dashboard (Nightly) and as one in-app notice per run to every
// SuperAdmin (reportNightly, relayed to the Telegram alert bot), whatever
// the night brought — none is news too, a failed run says where it stopped.
//
// A new document is a catalogue row of source vbpl created while the run
// went on (the importer inserts new rows and only updates the others, so
// created_at keeps the night a document first came): the importer needs no
// new count, and the runs before this report have their numbers too.

const (
	// LegalSyncNightlyLink is where the notice leads: the dashboard card.
	LegalSyncNightlyLink = "/platform/admin?section=dashboard"
	// legalSyncNightlyNoticeDocs: documents a notice names (the dashboard
	// lists more).
	legalSyncNightlyNoticeDocs = 8
	// LegalSyncNightlyPageDocs: documents listed per run on the dashboard.
	LegalSyncNightlyPageDocs = 50
	// legalSyncNightlyMaxRuns bounds the runs one dashboard read covers.
	legalSyncNightlyMaxRuns = 60
	// legalSyncNightlyReportWithin: only a run finished this recently is
	// told (a backend started after a long stop does not tell old nights).
	legalSyncNightlyReportWithin = 36 * time.Hour
	legalSyncNightlyBodyRunes    = 700
)

// Nightly reads the latest limit runs of the nightly vbpl.vn sync (1–60,
// default 30), newest first, each with its new documents (at most docs of
// them listed, all counted).
func (m *LegalSyncMonitor) Nightly(ctx context.Context, limit, docs int) ([]types.LegalSyncNightly, error) {
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, legalSyncNightlyMaxRuns)
	runs, err := m.runs.List(ctx, types.LegalSyncWorkerVBPL, limit)
	if err != nil {
		return nil, err
	}
	return m.nightlyOf(ctx, runs, docs)
}

// nightlyOf builds the report of runs (in their order).
func (m *LegalSyncMonitor) nightlyOf(ctx context.Context, runs []*types.LegalSyncRun, docs int) ([]types.LegalSyncNightly, error) {
	out := make([]types.LegalSyncNightly, 0, len(runs))
	if len(runs) == 0 {
		return out, nil
	}
	now := m.now()
	ids := make([]int64, 0, len(runs))
	byID := make(map[int64]int, len(runs))
	for _, r := range runs {
		byID[r.ID] = len(out)
		ids = append(ids, r.ID)
		out = append(out, legalSyncNightlyFromRun(r, docs))
	}
	db := m.db.WithContext(ctx)
	// a run still going counts what it inserted so far
	join := `FROM legal_sync_runs r JOIN legal_documents d ON d.source = ? ` +
		`AND d.created_at >= r.started_at AND d.created_at <= COALESCE(r.finished_at, ?) WHERE r.id IN ?`
	var counts []struct {
		RunID   int64
		DocType string
		N       int64
	}
	if err := db.Raw(`SELECT r.id AS run_id, d.doc_type AS doc_type, count(*) AS n `+join+
		` GROUP BY r.id, d.doc_type`, repository.LegalCatalogSourceVBPL, now, ids).Scan(&counts).Error; err != nil {
		return nil, fmt.Errorf("counting new documents: %w", err)
	}
	for _, c := range counts {
		n := &out[byID[c.RunID]]
		n.NewDocuments += c.N
		n.NewByType[strings.TrimSpace(c.DocType)] += c.N
	}
	if docs <= 0 {
		return out, nil
	}
	var rows []struct {
		RunID int64
		types.LegalSyncNightlyDocument
	}
	if err := db.Raw(`SELECT run_id, id, document_number, title, doc_type, issuer, issued_on, status FROM (`+
		`SELECT r.id AS run_id, d.id, d.document_number, d.title, d.doc_type, d.issuer, d.issued_on, d.status, `+
		`row_number() OVER (PARTITION BY r.id ORDER BY d.issued_on DESC NULLS LAST, d.id) AS rn `+join+
		`) x WHERE rn <= ? ORDER BY run_id, rn`, repository.LegalCatalogSourceVBPL, now, ids, docs).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("listing new documents: %w", err)
	}
	for _, r := range rows {
		n := &out[byID[r.RunID]]
		n.Documents = append(n.Documents, r.LegalSyncNightlyDocument)
	}
	return out, nil
}

// legalSyncNightlyValidity is the run's "validity" entry (importer
// revision 9+): the documents adjusted and those fully expired.
type legalSyncNightlyValidity struct {
	Changed      int64                           `json:"changed"`
	Expired      int64                           `json:"expired"`
	ChangedItems []types.LegalSyncValidityChange `json:"changed_items"`
	ExpiredItems []types.LegalSyncValidityChange `json:"expired_items"`
}

// legalSyncNightlyFromRun reads the run's own counts and validity changes
// (at most docs of each list).
func legalSyncNightlyFromRun(r *types.LegalSyncRun, docs int) types.LegalSyncNightly {
	n := types.LegalSyncNightly{
		RunID: r.ID, Status: r.Status, Step: r.Step, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		NewByType: map[string]int64{}, Documents: []types.LegalSyncNightlyDocument{},
		ChangedDocuments: []types.LegalSyncValidityChange{}, ExpiredDocuments: []types.LegalSyncValidityChange{},
	}
	if r.Status == types.LegalSyncFailed {
		n.Error = legalSyncErrorGist(r.Error)
	}
	var sum map[string]map[string]any
	if len(r.Summary) > 0 {
		// the top level mixes strings (schedule) and step objects: read the
		// steps one by one
		var top map[string]json.RawMessage
		if json.Unmarshal(r.Summary, &top) == nil {
			sum = map[string]map[string]any{}
			for _, k := range []string{"import", "crawl"} {
				var step map[string]any
				if raw, ok := top[k]; ok && json.Unmarshal(raw, &step) == nil {
					sum[k] = step
				}
			}
			var v legalSyncNightlyValidity
			if raw, ok := top["validity"]; ok && json.Unmarshal(raw, &v) == nil {
				head := func(list []types.LegalSyncValidityChange) []types.LegalSyncValidityChange {
					if docs <= 0 {
						return []types.LegalSyncValidityChange{}
					}
					if len(list) > docs {
						list = list[:docs]
					}
					return append([]types.LegalSyncValidityChange{}, list...)
				}
				n.ValidityRecorded = true
				n.ValidityChanged, n.Expired = v.Changed, v.Expired
				n.ChangedDocuments, n.ExpiredDocuments = head(v.ChangedItems), head(v.ExpiredItems)
			}
		}
	}
	num := func(step, key string) int64 {
		v, _ := sum[step][key].(float64)
		return int64(v)
	}
	n.QueuedAutoIngest = num("import", "queued_auto_ingest")
	n.QueuedTextChanged = num("import", "queued_text_changed")
	n.QueuedNoFullText = num("import", "queued_no_full_text")
	n.ValidityUpdated = num("import", "knowledge_validity_updated") + num("import", "list_only_validity_updated")
	n.RelationsAdded = num("import", "relations_added")
	n.RelationsRemoved = num("import", "relations_removed")
	n.FetchFailed = num("crawl", "fetch_failed")
	n.CatalogueSize = num("import", "documents") + num("import", "list_only")
	return n
}

// reportNightlyEnabled: the system setting legal.sync_report.enabled (on
// by default).
func (m *LegalSyncMonitor) reportNightlyEnabled(ctx context.Context) bool {
	return m.settings == nil || m.settings.GetBool(ctx, types.LegalSyncNightlyEnabledSettingKey, "", true)
}

// reportNightly tells every SuperAdmin the result of the latest finished
// nightly sync, once per run (the notice's key names the run).
func (m *LegalSyncMonitor) reportNightly(ctx context.Context, now time.Time) error {
	if m.alerts == nil || !m.reportNightlyEnabled(ctx) {
		return nil
	}
	run, err := m.runs.LatestFinished(ctx, types.LegalSyncWorkerVBPL)
	if err != nil || run == nil || run.FinishedAt == nil || now.Sub(*run.FinishedAt) > legalSyncNightlyReportWithin {
		return err
	}
	digests := m.alerts.incident.digests
	recipients, err := digests.reviewers(ctx, "")
	if err != nil {
		return fmt.Errorf("listing SuperAdmins: %w", err)
	}
	if len(recipients) == 0 {
		return nil
	}
	reports, err := m.nightlyOf(ctx, []*types.LegalSyncRun{run}, legalSyncNightlyNoticeDocs)
	if err != nil {
		return err
	}
	report := reports[0]
	var failed []string
	for _, userID := range recipients {
		if _, err := digests.notifications.Create(ctx, legalSyncNightlyNotification(userID, report, now)); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", userID, err))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("nightly report of %d SuperAdmin(s) not written: %s", len(failed), strings.Join(failed, "; "))
	}
	return nil
}

// legalSyncNightlyNotification is the notice of userID. Title and body are
// the stored (Vietnamese) text; the web words it from the payload in the
// reader's language.
func legalSyncNightlyNotification(userID string, r types.LegalSyncNightly, at time.Time) *types.UserNotification {
	payload, _ := json.Marshal(types.UserNotificationLegalSyncNightlyPayload{LegalSyncNightly: r})
	title, body := legalSyncNightlyText(r)
	return &types.UserNotification{
		TenantID:  types.PlatformTenantID,
		UserID:    userID,
		Kind:      types.UserNotificationLegalSyncNightly,
		Title:     title,
		Body:      queueEllipsis(body, legalSyncNightlyBodyRunes),
		Link:      LegalSyncNightlyLink,
		Payload:   types.JSON(payload),
		DedupeKey: fmt.Sprintf("%s:%d:%s", types.UserNotificationLegalSyncNightly, r.RunID, userID),
		CreatedAt: at,
	}
}

// legalSyncNightlyTitle: "Đồng bộ vbpl.vn đêm 02/12/2026: 9 văn bản mới".
func legalSyncNightlyTitle(r types.LegalSyncNightly) string {
	night := r.StartedAt.In(types.UsageLocation()).Format("02/01/2006")
	switch {
	case r.Status == types.LegalSyncFailed && r.NewDocuments > 0:
		return fmt.Sprintf("Đồng bộ vbpl.vn đêm %s lỗi, đã có %d văn bản mới", night, r.NewDocuments)
	case r.Status == types.LegalSyncFailed:
		return fmt.Sprintf("Đồng bộ vbpl.vn đêm %s lỗi", night)
	case r.NewDocuments > 0:
		return fmt.Sprintf("Đồng bộ vbpl.vn đêm %s: %d văn bản mới", night, r.NewDocuments)
	}
	return fmt.Sprintf("Đồng bộ vbpl.vn đêm %s: không có văn bản mới", night)
}

// legalSyncNightlyFailure: "Dừng ở bước cào dữ liệu — HTTP 503", "" for a
// run that did not fail.
func legalSyncNightlyFailure(r types.LegalSyncNightly) string {
	if r.Status != types.LegalSyncFailed {
		return ""
	}
	s := "Dừng"
	if step := legalSyncStepNamesVI[r.Step]; step != "" {
		s += " ở bước " + step
	}
	if r.Error != "" {
		s += " — " + r.Error
	}
	return s
}

// legalSyncNightlyOther: the run's other counts, "" when none.
func legalSyncNightlyOther(r types.LegalSyncNightly) string {
	var counts []string
	add := func(n int64, what string) {
		if n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, what))
		}
	}
	add(r.QueuedAutoIngest, "văn bản chờ nạp toàn văn")
	add(r.QueuedTextChanged, "văn bản đổi nội dung chờ nạp lại")
	add(r.RelationsAdded, "quan hệ sửa đổi mới")
	add(r.FetchFailed, "trang không tải được")
	return strings.Join(counts, ", ")
}

// legalSyncNightlyText is the in-app title and body: short, by section
// ("Mới (9): A, B và 7 văn bản khác. Điều chỉnh hiệu lực (2): … Hết hiệu
// lực (1): …"); the Telegram message lists them (legalSyncNightlyTelegramHTML).
func legalSyncNightlyText(r types.LegalSyncNightly) (string, string) {
	var parts []string
	if f := legalSyncNightlyFailure(r); f != "" {
		parts = append(parts, f+".")
	}
	numbers := func(label string, total int64, list []string) {
		if total <= 0 {
			return
		}
		s := fmt.Sprintf("%s (%d)", label, total)
		if len(list) > 0 {
			s += ": " + strings.Join(list, ", ")
			if more := total - int64(len(list)); more > 0 {
				s += fmt.Sprintf(" và %d văn bản khác", more)
			}
		}
		parts = append(parts, s+".")
	}
	ref := func(number, title string) string {
		if n := strings.TrimSpace(number); n != "" {
			return n
		}
		return queueEllipsis(strings.TrimSpace(title), 40)
	}
	var news, changed, expired []string
	for _, d := range r.Documents {
		news = append(news, ref(d.DocumentNumber, d.Title))
	}
	for _, d := range r.ChangedDocuments {
		changed = append(changed, ref(d.DocumentNumber, d.Title))
	}
	for _, d := range r.ExpiredDocuments {
		expired = append(expired, ref(d.DocumentNumber, d.Title))
	}
	numbers("Mới", r.NewDocuments, news)
	numbers("Điều chỉnh hiệu lực", r.ValidityChanged, changed)
	numbers("Hết hiệu lực", r.Expired, expired)
	if o := legalSyncNightlyOther(r); o != "" {
		parts = append(parts, "Khác: "+o+".")
	}
	if len(parts) == 0 {
		parts = append(parts, "Danh mục không thay đổi.")
	}
	return legalSyncNightlyTitle(r), strings.Join(parts, " ")
}

const (
	// legalSyncNightlyTelegramItems: documents a Telegram section lists.
	legalSyncNightlyTelegramItems = 8
	legalSyncNightlyTitleRunes    = 90
)

// legalSyncNightlyTelegramHTML is the Telegram body (parse mode HTML) of a
// nightly report: the run's outcome, then three bulleted sections (new
// documents, validity adjusted, fully expired) and the other counts.
func legalSyncNightlyTelegramHTML(r types.LegalSyncNightly) string {
	esc := telegram.EscapeHTML
	day := func(s string) string {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return s
		}
		return t.Format("02/01/2006")
	}
	doc := func(number, title string) string {
		number, title = strings.TrimSpace(number), strings.TrimSpace(title)
		switch {
		case number == "":
			return esc(queueEllipsis(title, legalSyncNightlyTitleRunes))
		case title == "" || strings.EqualFold(number, title):
			return "<b>" + esc(number) + "</b>"
		}
		return "<b>" + esc(number) + "</b> – " + esc(queueEllipsis(title, legalSyncNightlyTitleRunes))
	}
	var b strings.Builder
	switch {
	case r.Status == types.LegalSyncFailed:
		b.WriteString("❌ " + esc(legalSyncNightlyFailure(r)))
	default:
		b.WriteString("✅ Thành công")
		if r.FinishedAt != nil {
			b.WriteString(fmt.Sprintf(" trong %d phút", max(1, int(r.FinishedAt.Sub(r.StartedAt).Round(time.Minute)/time.Minute))))
		}
	}
	if r.CatalogueSize > 0 {
		b.WriteString(fmt.Sprintf(" · danh mục %s văn bản", formatThousandsVN(r.CatalogueSize)))
	}
	section := func(n int, label string, total int64, items []string, recorded bool) {
		if !recorded {
			// unknown, not none: no count in the heading
			b.WriteString(fmt.Sprintf("\n\n<b>%d. %s</b>", n, esc(label)))
			b.WriteString("\n• <i>Chưa ghi nhận: image vbpl-sync chưa cập nhật</i>")
			return
		}
		b.WriteString(fmt.Sprintf("\n\n<b>%d. %s (%d)</b>", n, esc(label), total))
		if total == 0 {
			b.WriteString("\n• Không có")
			return
		}
		shown := items
		if len(shown) > legalSyncNightlyTelegramItems {
			shown = shown[:legalSyncNightlyTelegramItems]
		}
		for _, it := range shown {
			b.WriteString("\n• " + it)
		}
		if more := total - int64(len(shown)); more > 0 {
			b.WriteString(fmt.Sprintf("\n• <i>… và %d văn bản khác</i>", more))
		}
	}
	news := make([]string, 0, len(r.Documents))
	for _, d := range r.Documents {
		news = append(news, doc(d.DocumentNumber, d.Title))
	}
	changed := make([]string, 0, len(r.ChangedDocuments))
	for _, d := range r.ChangedDocuments {
		var what string
		switch {
		case d.OldStatus != d.NewStatus:
			what = esc(orDash(d.OldStatus)) + " → " + esc(orDash(d.NewStatus))
		case d.OldEffectiveOn != d.EffectiveOn:
			what = "hiệu lực từ " + esc(day(d.OldEffectiveOn)) + " → " + esc(day(d.EffectiveOn))
		case d.OldExpiredOn != d.ExpiredOn:
			what = "hết hiệu lực từ " + esc(day(d.OldExpiredOn)) + " → " + esc(day(d.ExpiredOn))
		}
		line := doc(d.DocumentNumber, d.Title)
		if what != "" {
			line += "\n   <i>" + what + "</i>"
		}
		changed = append(changed, line)
	}
	expired := make([]string, 0, len(r.ExpiredDocuments))
	for _, d := range r.ExpiredDocuments {
		line := doc(d.DocumentNumber, d.Title)
		if d.ExpiredOn != "" {
			line += "\n   <i>hết hiệu lực từ " + esc(day(d.ExpiredOn)) + "</i>"
		}
		expired = append(expired, line)
	}
	section(1, "Văn bản mới cập nhật", r.NewDocuments, news, true)
	section(2, "Văn bản điều chỉnh hiệu lực", r.ValidityChanged, changed, r.ValidityRecorded)
	section(3, "Văn bản hết hiệu lực", r.Expired, expired, r.ValidityRecorded)
	if o := legalSyncNightlyOther(r); o != "" {
		b.WriteString("\n\n<i>Khác: " + esc(o) + ".</i>")
	}
	return b.String()
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(chưa rõ)"
	}
	return s
}

// formatThousandsVN: 47442 → "47.442".
func formatThousandsVN(n int64) string {
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 && s[0] != '-' {
			out = append(out, '.')
		}
		out = append(out, c)
	}
	return string(out)
}

// legalSyncNightlyTelegramBody is the HTML body the Telegram bot sends for
// a nightly report notice, "" when its payload cannot be read.
func legalSyncNightlyTelegramBody(payload types.JSON) string {
	var p types.UserNotificationLegalSyncNightlyPayload
	if len(payload) == 0 || json.Unmarshal(payload, &p) != nil || p.StartedAt.IsZero() {
		return ""
	}
	return legalSyncNightlyTelegramHTML(p.LegalSyncNightly)
}

// runReportNightly runs reportNightly, failures only logged (the alert
// check goes on).
func (m *LegalSyncMonitor) runReportNightly(ctx context.Context, now time.Time) {
	if err := m.reportNightly(ctx, now); err != nil {
		logger.Warnf(ctx, "[LegalSyncMonitor] nightly report: %v", err)
	}
}
