package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

// nightlyEnv: the alert env with a catalogue.
func newLegalSyncNightlyEnv(t *testing.T) *legalSyncAlertEnv {
	e := newLegalSyncAlertEnv(t)
	require.NoError(t, e.db.AutoMigrate(&types.LegalDocument{}))
	return e
}

// doc stores a vbpl catalogue row created at.
func (e *legalSyncAlertEnv) doc(t *testing.T, id, number, docType string, issued time.Time, created time.Time) {
	t.Helper()
	d := &types.LegalDocument{ID: id, Source: "vbpl", DocumentNumber: number, Title: "Quy định " + number,
		DocType: docType, IssuedOn: &issued, CreatedAt: created, UpdatedAt: created}
	require.NoError(t, e.db.Create(d).Error)
}

func (e *legalSyncAlertEnv) nightlyNotice(t *testing.T, user string) (*types.UserNotification, types.UserNotificationLegalSyncNightlyPayload) {
	t.Helper()
	n := e.unread(t, user, types.UserNotificationLegalSyncNightly)
	var p types.UserNotificationLegalSyncNightlyPayload
	if n != nil {
		require.NoError(t, json.Unmarshal(n.Payload, &p))
	}
	return n, p
}

func TestLegalSyncNightlyCountsNewDocumentsOfEachRun(t *testing.T) {
	e := newLegalSyncNightlyEnv(t)
	// last night 02:30 VN = 19:30 UTC, an hour long; the night before too
	e.now = time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	e.run(t, types.LegalSyncOK, "push", 31*time.Hour+30*time.Minute, time.Hour, "")
	e.run(t, types.LegalSyncOK, "push", 7*time.Hour+30*time.Minute, time.Hour, "")
	require.NoError(t, e.db.Model(&types.LegalSyncRun{}).Where("id = 2").Update("summary",
		types.JSON(`{"schedule":"30 2 * * *","crawl":{"fetch_failed":3},"import":{"documents":18034,"list_only":29408,`+
			`"queued_auto_ingest":5,"relations_added":36,"knowledge_validity_updated":2,"list_only_validity_updated":1}}`)).Error)
	night1 := e.now.Add(-31 * time.Hour)
	night2 := e.now.Add(-7 * time.Hour)
	day := func(s string) time.Time { d, _ := time.Parse("2006-01-02", s); return d }
	e.doc(t, "a", "01/2026/NĐ-CP", "Nghị định", day("2026-11-20"), night1)
	e.doc(t, "b", "12/2026/TT-BTC", "Thông tư", day("2026-11-25"), night2)
	e.doc(t, "c", "13/2026/NĐ-CP", "Nghị định", day("2026-11-28"), night2.Add(time.Minute))
	e.doc(t, "old", "1/2020/QH14", "Luật", day("2020-01-01"), e.now.Add(-100*24*time.Hour))
	// another source's row in the window is no vbpl news
	require.NoError(t, e.db.Create(&types.LegalDocument{ID: "dcs-1", Source: "dangcongsan", DocumentNumber: "1-NQ/TW",
		CreatedAt: night2, UpdatedAt: night2}).Error)

	got, err := e.monitor.Nightly(context.Background(), 10, 1)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.EqualValues(t, 2, got[0].RunID, "newest first")
	require.EqualValues(t, 2, got[0].NewDocuments)
	require.Equal(t, map[string]int64{"Nghị định": 1, "Thông tư": 1}, got[0].NewByType)
	require.Len(t, got[0].Documents, 1, "listed up to docs")
	require.Equal(t, "13/2026/NĐ-CP", got[0].Documents[0].DocumentNumber, "newest issued first")
	require.EqualValues(t, 5, got[0].QueuedAutoIngest)
	require.EqualValues(t, 36, got[0].RelationsAdded)
	require.EqualValues(t, 3, got[0].ValidityUpdated)
	require.EqualValues(t, 3, got[0].FetchFailed)
	require.EqualValues(t, 18034+29408, got[0].CatalogueSize)
	require.EqualValues(t, 1, got[1].NewDocuments)
	require.Equal(t, "01/2026/NĐ-CP", got[1].Documents[0].DocumentNumber)
}

func TestLegalSyncNightlyNotifiesEachSuperAdminOncePerRun(t *testing.T) {
	e := newLegalSyncNightlyEnv(t)
	e.now = time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	e.run(t, types.LegalSyncOK, "push", 7*time.Hour+30*time.Minute, time.Hour, "")
	night := e.now.Add(-7 * time.Hour)
	e.doc(t, "b", "12/2026/TT-BTC", "Thông tư", night, night)

	e.check(t)
	e.check(t) // the next check does not tell the same night again
	for _, sa := range []string{"sa1", "sa2"} {
		n, p := e.nightlyNotice(t, sa)
		require.NotNil(t, n, sa)
		require.Equal(t, "Đồng bộ vbpl.vn đêm 02/12/2026: 1 văn bản mới", n.Title)
		require.Contains(t, n.Body, "12/2026/TT-BTC")
		require.Equal(t, LegalSyncNightlyLink, n.Link)
		require.EqualValues(t, 1, p.NewDocuments)
	}
	e.nobodyElse(t)

	// a night without news is told too, as a notice of its own
	e.now = e.now.Add(24 * time.Hour)
	e.run(t, types.LegalSyncOK, "push", 7*time.Hour+30*time.Minute, time.Hour, "")
	e.check(t)
	rows, err := e.notices.List(context.Background(), "sa1", true, nil, 100)
	require.NoError(t, err)
	var titles []string
	for _, r := range rows {
		if r.Kind == types.UserNotificationLegalSyncNightly {
			titles = append(titles, r.Title)
		}
	}
	require.ElementsMatch(t, []string{"Đồng bộ vbpl.vn đêm 02/12/2026: 1 văn bản mới",
		"Đồng bộ vbpl.vn đêm 03/12/2026: không có văn bản mới"}, titles)
}

func TestLegalSyncNightlyFailedRunAndOldRuns(t *testing.T) {
	e := newLegalSyncNightlyEnv(t)
	e.now = time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	// a run finished two days ago is not told any more
	e.run(t, types.LegalSyncOK, "push", 55*time.Hour, time.Hour, "")
	e.check(t)
	n, _ := e.nightlyNotice(t, "sa1")
	require.Nil(t, n)

	e.run(t, types.LegalSyncFailed, "crawl", 7*time.Hour+30*time.Minute, 10*time.Minute, "fetching\nHTTP Error 503\n")
	e.check(t)
	n, p := e.nightlyNotice(t, "sa1")
	require.NotNil(t, n)
	require.Equal(t, "Đồng bộ vbpl.vn đêm 02/12/2026 lỗi", n.Title)
	require.True(t, strings.HasPrefix(n.Body, "Dừng ở bước cào dữ liệu — HTTP Error 503."), n.Body)
	require.Equal(t, types.LegalSyncFailed, p.Status)
}

func TestLegalSyncNightlySwitchedOff(t *testing.T) {
	e := newLegalSyncNightlyEnv(t)
	e.monitor.settings = nightlyOff{}
	e.now = time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	e.run(t, types.LegalSyncOK, "push", 7*time.Hour+30*time.Minute, time.Hour, "")
	e.check(t)
	n, _ := e.nightlyNotice(t, "sa1")
	require.Nil(t, n)
}

// nightlyOff: the nightly report switched off, the alerts on.
type nightlyOff struct{ syncAlertSwitch }

func (nightlyOff) GetBool(_ context.Context, key string, _ string, def bool) bool {
	return key != types.LegalSyncNightlyEnabledSettingKey && def
}

func TestLegalSyncNightlyTelegramSections(t *testing.T) {
	e := newLegalSyncNightlyEnv(t)
	e.now = time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	e.run(t, types.LegalSyncOK, "push", 7*time.Hour+30*time.Minute, 7*time.Minute, "")
	require.NoError(t, e.db.Model(&types.LegalSyncRun{}).Where("id = 1").Update("summary", types.JSON(`{
		"import":{"documents":10,"list_only":5,"queued_auto_ingest":2},
		"validity":{"changed":2,"expired":1,
		 "changed_items":[{"id":"x","document_number":"12/2020/NĐ-CP","title":"Nghị định <quy định> xử phạt","old_status":"Còn hiệu lực","new_status":"Hết hiệu lực một phần"},
		                  {"id":"y","document_number":"5/2021/TT-BTC","title":"Thông tư","old_status":"Còn hiệu lực","new_status":"Còn hiệu lực","old_effective_on":"2021-02-01","effective_on":"2021-03-01"}],
		 "expired_items":[{"id":"z","document_number":"15/2019/TT-BTC","title":"Thông tư cũ","old_status":"Còn hiệu lực","new_status":"Hết hiệu lực toàn bộ","expired_on":"2026-12-01"}]}}`)).Error)
	night := e.now.Add(-7*time.Hour - 25*time.Minute) // inside the 7-minute run
	e.doc(t, "b", "60/2026/TT-BNNMT", "Thông tư", night, night)

	got, err := e.monitor.Nightly(context.Background(), 1, 8)
	require.NoError(t, err)
	r := got[0]
	require.True(t, r.ValidityRecorded)
	require.EqualValues(t, 2, r.ValidityChanged)
	require.EqualValues(t, 1, r.Expired)

	html := legalSyncNightlyTelegramHTML(r)
	for _, want := range []string{
		"✅ Thành công trong 7 phút · danh mục 15 văn bản",
		"<b>1. Văn bản mới cập nhật (1)</b>\n• <b>60/2026/TT-BNNMT</b> – Quy định 60/2026/TT-BNNMT",
		"<b>2. Văn bản điều chỉnh hiệu lực (2)</b>\n• <b>12/2020/NĐ-CP</b> – Nghị định &lt;quy định&gt; xử phạt\n   <i>Còn hiệu lực → Hết hiệu lực một phần</i>",
		"<i>hiệu lực từ 01/02/2021 → 01/03/2021</i>",
		"<b>3. Văn bản hết hiệu lực (1)</b>\n• <b>15/2019/TT-BTC</b> – Thông tư cũ\n   <i>hết hiệu lực từ 01/12/2026</i>",
		"<i>Khác: 2 văn bản chờ nạp toàn văn.</i>",
	} {
		require.Contains(t, html, want)
	}
	title, body := legalSyncNightlyText(r)
	require.Equal(t, "Đồng bộ vbpl.vn đêm 02/12/2026: 1 văn bản mới", title)
	require.Equal(t, "Mới (1): 60/2026/TT-BNNMT. Điều chỉnh hiệu lực (2): 12/2020/NĐ-CP, 5/2021/TT-BTC. "+
		"Hết hiệu lực (1): 15/2019/TT-BTC. Khác: 2 văn bản chờ nạp toàn văn.", body)

	// a run of an older importer: sections 2 and 3 say so, never "none"
	r.ValidityRecorded = false
	html = legalSyncNightlyTelegramHTML(r)
	require.Contains(t, html, "<b>3. Văn bản hết hiệu lực</b>\n• <i>Chưa ghi nhận: image vbpl-sync chưa cập nhật</i>")
}
