package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/legalcatalog"
	"github.com/Tencent/WeKnora/internal/types"
)

func TestSyncRerunTargetsBlockedAndBusy(t *testing.T) {
	m, e := newImageRebuildMonitor(t)
	ctx := context.Background()
	e.now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	got, err := m.SyncRerunTargets(ctx)
	require.NoError(t, err)
	require.Empty(t, got, "no runs: nothing to run again")

	// vbpl.vn failed last night, Đảng ran fine an hour ago; the image check's failure is no sync
	e.runOf(t, types.LegalSyncWorkerVBPL, types.LegalSyncFailed, 7*time.Hour, "HTTP 403", "")
	e.runOf(t, types.LegalSyncWorkerDCS, types.LegalSyncOK, time.Hour, "", "")
	e.runOf(t, types.LegalSyncWorkerImageCheck, types.LegalSyncFailed, time.Hour, imageCheckFailure, "")
	got, err = m.SyncRerunTargets(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"vbpl-sync"}, got)

	// nine hours later the Đảng sync is stale too (no success within 9 h)
	e.now = e.now.Add(9 * time.Hour)
	got, err = m.SyncRerunTargets(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"dcs-sync", "vbpl-sync"}, got)

	// a sync running (alive) is refused; a dead one is not
	why, err := m.SyncRerunBlocked(ctx, "vbpl-sync")
	require.NoError(t, err)
	require.Empty(t, why)
	beat := e.now.Add(-5 * time.Minute)
	run := &types.LegalSyncRun{Worker: types.LegalSyncWorkerVBPL, Status: types.LegalSyncRunning,
		StartedAt: e.now.Add(-40 * time.Minute), HeartbeatAt: &beat}
	require.NoError(t, e.db.Create(run).Error)
	why, err = m.SyncRerunBlocked(ctx, "vbpl-sync")
	require.NoError(t, err)
	require.Contains(t, why, "Đồng bộ vbpl.vn đang chạy")
	require.NoError(t, e.db.Model(run).Update("heartbeat_at", e.now.Add(-time.Hour)).Error)
	why, err = m.SyncRerunBlocked(ctx, "vbpl-sync")
	require.NoError(t, err)
	require.Empty(t, why)

	// only sync services; one job of either kind at a time
	_, err = m.RequestSyncRerun(ctx, "frontend", "admin1", "telegram", 1, 2)
	require.ErrorIs(t, err, ErrImageRebuildInput)
	rebuild, err := m.RequestImageRebuild(ctx, []string{"frontend"}, "admin1", "telegram", 1, 2)
	require.NoError(t, err)
	require.Equal(t, types.ImageRebuildKindRebuild, rebuild.Kind)
	busy, err := m.RequestSyncRerun(ctx, "vbpl-sync", "admin1", "telegram", 1, 3)
	require.ErrorIs(t, err, ErrImageRebuildBusy)
	require.Equal(t, rebuild.ID, busy.ID)
	claimed, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Equal(t, types.ImageRebuildKindRebuild, claimed.Kind)
	_, err = m.FinishImageRebuild(ctx, rebuild.ID, types.ImageRebuildOK, "abc", 9, "ok")
	require.NoError(t, err)

	job, err := m.RequestSyncRerun(ctx, "vbpl-sync", "admin1", "telegram", 1, 3)
	require.NoError(t, err)
	require.Equal(t, types.ImageRebuildKindSyncRun, job.Kind)
	require.Equal(t, "vbpl-sync", job.Services)
	busy, err = m.RequestImageRebuild(ctx, []string{"vbpl-sync"}, "admin1", "telegram", 1, 4)
	require.ErrorIs(t, err, ErrImageRebuildBusy, "a rebuild never overlaps a manual run")
	require.Equal(t, job.ID, busy.ID)
	claimed, err = m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Equal(t, job.ID, claimed.ID)
	require.Equal(t, types.ImageRebuildKindSyncRun, claimed.Kind, "the runner branches on the kind")
	done, err := m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "abc", 9, "done")
	require.NoError(t, err)
	require.Equal(t, "", done.Commit, "a sync run built nothing")
	require.Zero(t, done.ImporterRevision)
}

// A manual run is never taken for a rebuild of the vbpl-sync image.
func TestSyncRerunIsNoRebuild(t *testing.T) {
	m, e := newImageRebuildMonitor(t)
	ctx := context.Background()
	e.now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	e.runOf(t, types.LegalSyncWorkerVBPL, types.LegalSyncFailed, 8*time.Hour, "HTTP 403",
		`{"importer_revision":`+itoa(legalcatalog.ImporterRevision-1)+`}`)
	fin := e.now.Add(-time.Hour)
	require.NoError(t, e.db.Create(&types.ImageRebuildJob{Kind: types.ImageRebuildKindSyncRun, Services: "vbpl-sync",
		Status: types.ImageRebuildOK, FinishedAt: &fin, ImporterRevision: legalcatalog.ImporterRevision, CreatedAt: fin}).Error)
	got, err := m.ImageRebuildTargets(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"vbpl-sync"}, got)
	rev, err := m.vbplRebuiltRevision(ctx, e.now.Add(-8*time.Hour))
	require.NoError(t, err)
	require.Zero(t, rev)
}

func TestSyncRerunDeadJobWording(t *testing.T) {
	m, e := newImageRebuildMonitor(t)
	ctx := context.Background()
	e.now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	job, err := m.RequestSyncRerun(ctx, "dcs-sync", "admin1", "telegram", 1, 2)
	require.NoError(t, err)
	_, err = m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	e.now = e.now.Add(3*time.Hour + time.Minute)
	active, err := m.ActiveImageRebuild(ctx)
	require.NoError(t, err)
	require.Nil(t, active)
	var row types.ImageRebuildJob
	require.NoError(t, e.db.First(&row, job.ID).Error)
	require.Equal(t, types.ImageRebuildFailed, row.Status)
	require.Contains(t, row.Log, "trình chạy đồng bộ bị dừng")
	require.NotContains(t, row.Log, "trình dựng")
}

// syncRunNow stores a finished run of worker (time.Now based: the bot's
// monitor runs on the real clock) stamped with the current importer.
func syncRunNow(t *testing.T, e *telegramEnv, worker, status string, ago time.Duration, rev int) {
	t.Helper()
	started := time.Now().Add(-ago)
	fin := started.Add(time.Minute)
	require.NoError(t, e.db.Create(&types.LegalSyncRun{Worker: worker, Status: status, StartedAt: started,
		FinishedAt: &fin, Summary: types.JSON(`{"importer_revision":` + itoa(rev) + `}`)}).Error)
}

func syncAlert(workers ...types.UserNotificationLegalSyncWorker) types.UserNotification {
	payload, _ := json.Marshal(types.UserNotificationLegalSyncAlertPayload{Count: len(workers), Workers: workers})
	return types.UserNotification{Kind: types.UserNotificationLegalSyncAlert, Title: "Thu thập dữ liệu có sự cố",
		Payload: types.JSON(payload)}
}

func TestTelegramSyncRerunButtonOnSyncAlert(t *testing.T) {
	e, _, _ := newRebuildButtonEnv(t)
	w := func(worker, problem string) types.UserNotificationLegalSyncWorker {
		return types.UserNotificationLegalSyncWorker{Worker: worker, Problem: problem}
	}
	for _, n := range []types.UserNotification{
		syncAlert(w(types.LegalSyncWorkerVBPL, LegalSyncReasonLastFailed)),
		syncAlert(w(types.LegalSyncWorkerDCS, LegalSyncReasonStale)),
	} {
		rows := e.alerts.digestButtons(n)
		require.Len(t, rows, 1)
		require.Equal(t, "🔁 Chạy lại đồng bộ", rows[0][0].Text)
		require.Equal(t, "sr:go", rows[0][0].Data)
	}
	for _, n := range []types.UserNotification{
		syncAlert(w(types.LegalSyncWorkerVBPL, LegalSyncReasonImageStale)),
		syncAlert(w(types.LegalSyncWorkerDCS, LegalSyncReasonRunningLong)),
		syncAlert(w(types.LegalSyncWorkerImageCheck, LegalSyncReasonLastFailed)),
		syncAlert(w(types.LegalSyncWorkerInvariants, LegalSyncReasonStale)),
	} {
		require.Nil(t, e.alerts.syncRerunButtons(n))
	}

	// both apply: the rebuild row, then the re-run row, on the sent alert
	ctx := context.Background()
	e.alerts.sendDigest(ctx, syncAlert(w(types.LegalSyncWorkerImageCheck, LegalSyncReasonLastFailed),
		w(types.LegalSyncWorkerVBPL, LegalSyncReasonLastFailed)))
	_, err := e.alerts.SendBatch(ctx, e.client)
	require.NoError(t, err)
	rows := e.bot.sent()[0].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Len(t, rows, 2)
	require.Equal(t, "rb:go", rows[0].([]any)[0].(map[string]any)["callback_data"])
	require.Equal(t, "sr:go", rows[1].([]any)[0].(map[string]any)["callback_data"])
}

func TestTelegramSyncRerunPressQueuesAndFollowsJob(t *testing.T) {
	e, m, audit := newRebuildButtonEnv(t)
	ctx := context.Background()
	lastAnswer := func() string {
		calls := e.bot.callsOf("answerCallbackQuery")
		s, _ := calls[len(calls)-1].Body["text"].(string)
		return s
	}
	lastEdit := func() string {
		edits := e.bot.callsOf("editMessageText")
		if len(edits) == 0 {
			return ""
		}
		return edits[len(edits)-1].Body["text"].(string)
	}
	poll := func() {
		_, err := e.alerts.PollOnce(ctx, e.client, 0)
		require.NoError(t, err)
	}

	// nothing failed: told so, nothing asked
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	require.Contains(t, lastAnswer(), "Không còn đồng bộ nào cần chạy lại")
	require.Empty(t, e.bot.sent())

	syncRunNow(t, e, types.LegalSyncWorkerVBPL, types.LegalSyncFailed, 7*time.Hour, legalcatalog.ImporterRevision)
	syncRunNow(t, e, types.LegalSyncWorkerDCS, types.LegalSyncOK, time.Hour, 0)

	// a colleague who did not link their own Telegram is refused
	e.bot.push(pressOn(-500, "group", 777, "sr:go"))
	poll()
	require.Contains(t, lastAnswer(), "mới chạy lại được đồng bộ")

	// admin1 presses: asked again, naming the sync; the image is current: no warning
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	ask := e.bot.sent()
	require.Len(t, ask, 1)
	text := ask[0].Body["text"].(string)
	require.Contains(t, text, "Chạy lại Đồng bộ vbpl.vn?")
	require.Contains(t, text, "10–30 phút")
	require.Contains(t, text, "kết quả báo ngay tại chat này")
	require.NotContains(t, text, "⚠️")
	rows := ask[0].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Equal(t, "🔁 Chạy lại ngay", rows[0].([]any)[0].(map[string]any)["text"])
	yes, no := nonceOf(t, e.bot, 0), nonceOf(t, e.bot, 1)
	require.True(t, strings.HasSuffix(yes, ".0"))
	question := e.bot.nextID

	e.bot.push(pressOnMsg(-500, 1001, "sry:"+yes, 42))
	poll()
	require.Contains(t, lastAnswer(), "của người khác")
	// an index the question has not
	e.bot.push(pressOnMsg(-500, 1001, "sry:"+strings.TrimSuffix(yes, ".0")+".5", question))
	poll()
	var jobs []types.ImageRebuildJob
	require.NoError(t, e.db.Find(&jobs).Error)
	require.Empty(t, jobs)

	e.bot.push(pressOnMsg(-500, 1001, "sry:"+yes, question))
	poll()
	require.NoError(t, e.db.Find(&jobs).Error)
	require.Len(t, jobs, 1)
	require.Equal(t, types.ImageRebuildKindSyncRun, jobs[0].Kind)
	require.Equal(t, "vbpl-sync", jobs[0].Services)
	require.Equal(t, "admin1", jobs[0].RequestedBy)
	require.Equal(t, question, jobs[0].TelegramMessageID)
	require.Contains(t, lastEdit(), "⏳ Lượt chạy lại #1 đã xếp lịch: Đồng bộ vbpl.vn")
	require.Len(t, audit.rows, 1)
	require.Equal(t, types.AuditActionSyncRerunTelegram, audit.rows[0].Action)

	// the spent question's "Thôi" does nothing; a press of either button is told it is busy
	e.bot.push(pressOnMsg(-500, 1001, "srn:"+no, question))
	poll()
	require.Contains(t, lastAnswer(), "đã hết hạn hoặc đã được trả lời")
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	require.Contains(t, lastAnswer(), "Lượt chạy lại #1 (đồng bộ vbpl.vn) đang chờ máy chủ nhận")
	e.bot.push(pressOn(-500, "group", 1001, "rb:go"))
	poll()
	require.Contains(t, lastAnswer(), "Lượt chạy lại #1 (đồng bộ vbpl.vn) đang chờ máy chủ nhận")

	// claimed: the question shows it; failed: a reply with the log tail and "Thử lại"
	_, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(lastEdit(), "🔁 Lượt chạy lại #1 đang chạy: Đồng bộ vbpl.vn")
	},
		2*time.Second, 10*time.Millisecond)
	_, err = m.FinishImageRebuild(ctx, 1, types.ImageRebuildFailed, "", 0, "▶ chạy sync.sh\nvbpl-sync: crawl HTTP 403\n✖ lỗi\n")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.bot.sent()) == 2 }, 2*time.Second, 10*time.Millisecond)
	res := e.bot.sent()[1]
	body := res.Body["text"].(string)
	require.Contains(t, body, "❌ Chạy lại đồng bộ vbpl.vn lỗi sau")
	require.Contains(t, body, "crawl HTTP 403")
	require.NotContains(t, body, "commit")
	require.NotContains(t, body, "image")
	require.Equal(t, float64(question), res.Body["reply_parameters"].(map[string]any)["message_id"])
	rows = res.Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Equal(t, "🔁 Thử lại", rows[0].([]any)[0].(map[string]any)["text"])
	require.Equal(t, "sr:go", rows[0].([]any)[0].(map[string]any)["callback_data"])

	// again, and it succeeds this time
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	yes = nonceOf(t, e.bot, 0)
	question = e.bot.nextID
	e.bot.push(pressOnMsg(-500, 1001, "sry:"+yes, question))
	poll()
	job, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Equal(t, types.ImageRebuildKindSyncRun, job.Kind)
	require.Eventually(t, func() bool { return strings.Contains(lastEdit(), "đang chạy") }, 2*time.Second, 10*time.Millisecond)
	_, err = m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "", 0, "✔ xong")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.bot.sent()) == 4 }, 2*time.Second, 10*time.Millisecond)
	res = e.bot.sent()[3]
	require.Equal(t, "✅ Đã chạy lại đồng bộ vbpl.vn (1 phút). Kết quả chi tiết ở trang Thu thập dữ liệu.", res.Body["text"])
	require.Nil(t, res.Body["reply_markup"])
	require.Eventually(t, func() bool {
		return strings.Contains(lastEdit(), "✅ Lượt chạy lại #2 xong: Đồng bộ vbpl.vn")
	},
		2*time.Second, 10*time.Millisecond)

	// "Thôi" on a fresh question
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	no = nonceOf(t, e.bot, 1)
	e.bot.push(pressOnMsg(-500, 1001, "srn:"+no, e.bot.nextID))
	poll()
	require.Equal(t, "Đã bỏ qua, không chạy lại đồng bộ.", lastEdit())
}

func TestTelegramSyncRerunStaleImageAndSeveralSyncs(t *testing.T) {
	e, _, _ := newRebuildButtonEnv(t)
	ctx := context.Background()
	poll := func() {
		_, err := e.alerts.PollOnce(ctx, e.client, 0)
		require.NoError(t, err)
	}
	// vbpl.vn failed on an image older than the source
	syncRunNow(t, e, types.LegalSyncWorkerVBPL, types.LegalSyncFailed, 7*time.Hour, legalcatalog.ImporterRevision-1)
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	text := e.bot.sent()[0].Body["text"].(string)
	require.Contains(t, text, "⚠️ Image vbpl-sync cũ hơn mã nguồn: lượt chạy sẽ dùng mã cũ, hãy dựng lại image trước")
	rows := e.bot.sent()[0].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Len(t, rows, 1)
	require.Equal(t, "🔁 Vẫn chạy lại", rows[0].([]any)[0].(map[string]any)["text"])
	require.Equal(t, "Thôi", rows[0].([]any)[1].(map[string]any)["text"])

	// the Đảng sync failed too: one button per sync, then "Thôi"
	syncRunNow(t, e, types.LegalSyncWorkerDCS, types.LegalSyncFailed, time.Hour, 0)
	e.bot.push(pressOn(-500, "group", 1001, "sr:go"))
	poll()
	ask := e.bot.sent()[1]
	require.Contains(t, ask.Body["text"], "Chạy lại đồng bộ nào? Đồng bộ văn bản của Đảng, Đồng bộ vbpl.vn")
	rows = ask.Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Len(t, rows, 3)
	require.Equal(t, "🔁 Chạy lại văn bản của Đảng", rows[0].([]any)[0].(map[string]any)["text"])
	require.Equal(t, "🔁 Chạy lại vbpl.vn", rows[1].([]any)[0].(map[string]any)["text"])
	require.Equal(t, "Thôi", rows[2].([]any)[0].(map[string]any)["text"])
	second := rows[1].([]any)[0].(map[string]any)["callback_data"].(string)
	require.LessOrEqual(t, len(second), 64)
	e.bot.push(pressOnMsg(-500, 1001, second, e.bot.nextID))
	poll()
	var jobs []types.ImageRebuildJob
	require.NoError(t, e.db.Find(&jobs).Error)
	require.Len(t, jobs, 1)
	require.Equal(t, "vbpl-sync", jobs[0].Services)
	require.Equal(t, types.ImageRebuildKindSyncRun, jobs[0].Kind)
}

// The flow after a fix: rebuild the sync's image, then run it from the
// rebuild's result.
func TestTelegramRebuildResultOffersSyncRerun(t *testing.T) {
	e, m, _ := newRebuildButtonEnv(t)
	ctx := context.Background()
	syncRunNow(t, e, types.LegalSyncWorkerVBPL, types.LegalSyncFailed, 7*time.Hour, legalcatalog.ImporterRevision)
	require.NoError(t, e.db.Create(&types.ImageRebuildJob{Services: "vbpl-sync", Status: types.ImageRebuildPending,
		TelegramChatID: -500, TelegramMessageID: 77, CreatedAt: time.Now()}).Error)
	job, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	_, err = m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "abc", legalcatalog.ImporterRevision, "ok")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.bot.sent()) == 1 }, 2*time.Second, 10*time.Millisecond)
	res := e.bot.sent()[0]
	require.Contains(t, res.Body["text"], "✅ Đã dựng lại image vbpl-sync")
	rows := res.Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Equal(t, "🔁 Chạy lại đồng bộ", rows[0].([]any)[0].(map[string]any)["text"])
	require.Equal(t, "sr:go", rows[0].([]any)[0].(map[string]any)["callback_data"])

	// a rebuild of another image gets no re-run button
	require.NoError(t, e.db.Create(&types.ImageRebuildJob{Services: "frontend", Status: types.ImageRebuildPending,
		TelegramChatID: -500, TelegramMessageID: 78, CreatedAt: time.Now()}).Error)
	job, err = m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	_, err = m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "abc", legalcatalog.ImporterRevision, "ok")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.bot.sent()) == 2 }, 2*time.Second, 10*time.Millisecond)
	require.Nil(t, e.bot.sent()[1].Body["reply_markup"])
}
