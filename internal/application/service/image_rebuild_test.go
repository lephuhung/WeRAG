package service

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/legalcatalog"
	"github.com/Tencent/WeKnora/internal/types"
)

const imageCheckFailure = `app            not running
frontend       stale      image 0dbe1, repo 3063a (WeKnora-frontend)
docreader      ok         image 11aa, repo 11aa (WeKnora-docreader)
sherpa-asr     unstamped  image none, repo 77bb (WeKnora-sherpa-asr)
image cũ hơn mã nguồn: frontend (chưa có nhãn: sherpa-asr)`

func newImageRebuildMonitor(t *testing.T) (*LegalSyncMonitor, *legalSyncAlertEnv) {
	t.Helper()
	e := newLegalSyncAlertEnv(t)
	return e.monitor, e
}

// runOf stores a finished run of worker with error and summary.
func (e *legalSyncAlertEnv) runOf(t *testing.T, worker, status string, ago time.Duration, errText, summary string) {
	t.Helper()
	started := e.now.Add(-ago)
	finished := started.Add(time.Minute)
	r := &types.LegalSyncRun{Worker: worker, Status: status, StartedAt: started, FinishedAt: &finished, Error: errText}
	if summary != "" {
		r.Summary = types.JSON(summary)
	}
	require.NoError(t, e.db.Create(r).Error)
}

func TestImageRebuildTargets(t *testing.T) {
	m, e := newImageRebuildMonitor(t)
	ctx := context.Background()
	e.now = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	got, err := m.ImageRebuildTargets(ctx)
	require.NoError(t, err)
	require.Empty(t, got, "no runs: nothing to rebuild")

	e.runOf(t, types.LegalSyncWorkerImageCheck, types.LegalSyncFailed, 2*time.Hour, imageCheckFailure, "")
	e.runOf(t, types.LegalSyncWorkerVBPL, types.LegalSyncOK, 8*time.Hour, "",
		`{"importer_revision":`+itoa(legalcatalog.ImporterRevision-1)+`}`)
	got, err = m.ImageRebuildTargets(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"frontend", "sherpa-asr", "vbpl-sync"}, got)

	// a newer check passed and vbpl-sync was rebuilt from Telegram since its run
	e.runOf(t, types.LegalSyncWorkerImageCheck, types.LegalSyncOK, time.Hour, "", "")
	fin := e.now.Add(-30 * time.Minute)
	require.NoError(t, e.db.Create(&types.ImageRebuildJob{Services: "frontend,vbpl-sync", Status: types.ImageRebuildOK,
		FinishedAt: &fin, ImporterRevision: legalcatalog.ImporterRevision, CreatedAt: fin}).Error)
	got, err = m.ImageRebuildTargets(ctx)
	require.NoError(t, err)
	require.Empty(t, got)

	// and the alert's image_stale is gone before the next night's run
	ws, err := m.workers(ctx, e.now)
	require.NoError(t, err)
	for _, w := range ws {
		if w.Worker == types.LegalSyncWorkerVBPL {
			require.NotContains(t, w.Reasons, LegalSyncReasonImageStale)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestImageRebuildQueueClaimFinish(t *testing.T) {
	m, e := newImageRebuildMonitor(t)
	ctx := context.Background()
	e.now = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var seen []string
	m.OnImageRebuild(func(_ context.Context, j types.ImageRebuildJob) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, j.Status)
	})

	_, err := m.RequestImageRebuild(ctx, []string{"frontend", "rm -rf"}, "admin1", "telegram", 1, 2)
	require.ErrorIs(t, err, ErrImageRebuildInput)
	_, err = m.RequestImageRebuild(ctx, nil, "admin1", "telegram", 1, 2)
	require.ErrorIs(t, err, ErrImageRebuildNothing)

	job, err := m.RequestImageRebuild(ctx, []string{"frontend", "vbpl-sync"}, "admin1", "telegram", 1, 2)
	require.NoError(t, err)
	require.Equal(t, "frontend,vbpl-sync", job.Services)
	busy, err := m.RequestImageRebuild(ctx, []string{"frontend"}, "admin2", "telegram", 1, 3)
	require.ErrorIs(t, err, ErrImageRebuildBusy)
	require.Equal(t, job.ID, busy.ID)

	claimed, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Equal(t, job.ID, claimed.ID)
	require.Equal(t, types.ImageRebuildRunning, claimed.Status)
	again, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Nil(t, again, "one job, claimed once")

	_, err = m.FinishImageRebuild(ctx, job.ID, "done", "", 0, "")
	require.ErrorIs(t, err, ErrImageRebuildInput)
	_, err = m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "not a hash", 0, "")
	require.ErrorIs(t, err, ErrImageRebuildInput)
	long := strings.Repeat("x", imageRebuildLogMax) + "\nthe end"
	done, err := m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "d9eacf88b0", 9, long)
	require.NoError(t, err)
	require.Equal(t, types.ImageRebuildOK, done.Status)
	require.True(t, strings.HasSuffix(done.Log, "the end"))
	require.LessOrEqual(t, len(done.Log), imageRebuildLogMax)
	_, err = m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "", 0, "")
	require.ErrorIs(t, err, ErrImageRebuildJob, "finished once")

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) == 2
	}, 2*time.Second, 10*time.Millisecond)
	require.ElementsMatch(t, []string{types.ImageRebuildRunning, types.ImageRebuildOK}, seen)

	// a job no runner claims is dropped after 30 minutes: not busy forever
	stuck, err := m.RequestImageRebuild(ctx, []string{"frontend"}, "admin1", "telegram", 1, 2)
	require.NoError(t, err)
	e.now = e.now.Add(31 * time.Minute)
	active, err := m.ActiveImageRebuild(ctx)
	require.NoError(t, err)
	require.Nil(t, active)
	var row types.ImageRebuildJob
	require.NoError(t, e.db.First(&row, stuck.ID).Error)
	require.Equal(t, types.ImageRebuildFailed, row.Status)
	require.Contains(t, row.Log, "không nhận việc")
}

func newRebuildButtonEnv(t *testing.T) (*telegramEnv, *LegalSyncMonitor, *recordingAudit) {
	e, _, audit := newButtonEnv(t)
	require.NoError(t, e.db.AutoMigrate(&types.LegalSyncRun{}, &types.ImageRebuildJob{}))
	m := NewLegalSyncMonitor(e.db, repository.NewLegalSyncRunRepository(e.db), nil)
	e.alerts.SetImageRebuilds(m)
	return e, m, audit
}

func TestTelegramRebuildButtonOnStaleImageAlert(t *testing.T) {
	e, _, _ := newRebuildButtonEnv(t)
	ctx := context.Background()
	payload, _ := json.Marshal(types.UserNotificationLegalSyncAlertPayload{Count: 1, Workers: []types.UserNotificationLegalSyncWorker{
		{Worker: types.LegalSyncWorkerImageCheck, Problem: LegalSyncReasonLastFailed, Note: "image cũ hơn mã nguồn: frontend"},
	}})
	e.alerts.sendDigest(ctx, types.UserNotification{Kind: types.UserNotificationLegalSyncAlert,
		Title: "Thu thập dữ liệu có sự cố", Payload: types.JSON(payload)})
	_, err := e.alerts.SendBatch(ctx, e.client)
	require.NoError(t, err)
	rows := e.bot.sent()[0].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	btn := rows[0].([]any)[0].(map[string]any)
	require.Equal(t, "🔨 Dựng lại image", btn["text"])
	require.Equal(t, "rb:go", btn["callback_data"])

	// a sync failing for another reason gets no button
	payload, _ = json.Marshal(types.UserNotificationLegalSyncAlertPayload{Count: 1, Workers: []types.UserNotificationLegalSyncWorker{
		{Worker: types.LegalSyncWorkerDCS, Problem: LegalSyncReasonLastFailed},
	}})
	require.Nil(t, e.alerts.rebuildButtons(types.UserNotification{Kind: types.UserNotificationLegalSyncAlert, Payload: types.JSON(payload)}))
}

func TestTelegramRebuildPressQueuesAndFollowsJob(t *testing.T) {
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

	// nothing stale: told so, nothing asked
	e.bot.push(pressOn(-500, "group", 1001, "rb:go"))
	poll()
	require.Contains(t, lastAnswer(), "Không còn image nào cần dựng lại")
	require.Empty(t, e.bot.sent())

	now := time.Now()
	fin := now.Add(-time.Hour)
	require.NoError(t, e.db.Create(&types.LegalSyncRun{Worker: types.LegalSyncWorkerImageCheck, Status: types.LegalSyncFailed,
		StartedAt: fin, FinishedAt: &fin, Error: imageCheckFailure}).Error)

	// a colleague who did not link their own Telegram is refused
	e.bot.push(pressOn(-500, "group", 777, "rb:go"))
	poll()
	require.Contains(t, lastAnswer(), "mới dựng lại được image")

	// admin1 presses: asked again, naming the images
	e.bot.push(pressOn(-500, "group", 1001, "rb:go"))
	poll()
	ask := e.bot.sent()
	require.Len(t, ask, 1)
	require.Contains(t, ask[0].Body["text"], "Dựng lại image: frontend, sherpa-asr?")
	require.Contains(t, ask[0].Body["text"], "thay đổi chưa commit không được đưa vào")
	yes, no := nonceOf(t, e.bot, 0), nonceOf(t, e.bot, 1)
	question := e.bot.nextID

	// another person's press, or onto another message, is refused
	e.bot.push(pressOnMsg(-500, 1001, "rby:"+yes, 42))
	poll()
	require.Contains(t, lastAnswer(), "của người khác")

	e.bot.push(pressOnMsg(-500, 1001, "rby:"+yes, question))
	poll()
	var jobs []types.ImageRebuildJob
	require.NoError(t, e.db.Find(&jobs).Error)
	require.Len(t, jobs, 1)
	require.Equal(t, "frontend,sherpa-asr", jobs[0].Services)
	require.Equal(t, "admin1", jobs[0].RequestedBy)
	require.EqualValues(t, -500, jobs[0].TelegramChatID)
	require.Equal(t, question, jobs[0].TelegramMessageID)
	require.Contains(t, lastEdit(), "⏳ Lượt dựng lại #1 đã xếp lịch: frontend, sherpa-asr")
	require.Len(t, audit.rows, 1)
	require.Equal(t, types.AuditActionImageRebuildTelegram, audit.rows[0].Action)

	// "Thôi" of the spent question does nothing; a new press is told it is busy
	e.bot.push(pressOnMsg(-500, 1001, "rbn:"+no, question))
	poll()
	require.Contains(t, lastAnswer(), "đã hết hạn hoặc đã được trả lời")
	e.bot.push(pressOn(-500, "group", 1001, "rb:go"))
	poll()
	require.Contains(t, lastAnswer(), "Lượt dựng lại #1 (frontend, sherpa-asr) đang chờ máy chủ nhận")

	// the runner claims it: the question shows it; it fails: told as a reply with "Thử lại"
	_, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(lastEdit(), "🔨 Lượt dựng lại #1 đang chạy") },
		2*time.Second, 10*time.Millisecond)
	_, err = m.FinishImageRebuild(ctx, 1, types.ImageRebuildFailed, "d9eacf88b", 9, "step 1\nnpm ERR! build failed\n")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.bot.sent()) == 2 }, 2*time.Second, 10*time.Millisecond)
	res := e.bot.sent()[1]
	require.Contains(t, res.Body["text"], "❌ Dựng lại image frontend, sherpa-asr lỗi")
	require.Contains(t, res.Body["text"], "npm ERR! build failed")
	require.Equal(t, float64(question), res.Body["reply_parameters"].(map[string]any)["message_id"])
	rows := res.Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	require.Equal(t, "rb:go", rows[0].([]any)[0].(map[string]any)["callback_data"])

	// "Thôi" on a fresh question
	e.bot.push(pressOn(-500, "group", 1001, "rb:go"))
	poll()
	_, no = nonceOf(t, e.bot, 0), nonceOf(t, e.bot, 1)
	e.bot.push(pressOnMsg(-500, 1001, "rbn:"+no, e.bot.nextID))
	poll()
	require.Equal(t, "Đã bỏ qua, không dựng lại image.", lastEdit())
}

func TestImageRebuildOrphanedJobAndBusySync(t *testing.T) {
	m, e := newImageRebuildMonitor(t)
	ctx := context.Background()
	e.now = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	// a runner died after its claim: the next claim closes the job and goes on
	first, err := m.RequestImageRebuild(ctx, []string{"frontend"}, "admin1", "telegram", 1, 2)
	require.NoError(t, err)
	_, err = m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	e.now = e.now.Add(time.Minute)
	again, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.Nil(t, again)
	var row types.ImageRebuildJob
	require.NoError(t, e.db.First(&row, first.ID).Error)
	require.Equal(t, types.ImageRebuildRunning, row.Status, "within the grace the claim answer may be on its way")
	e.now = e.now.Add(2 * time.Minute)
	_, err = m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	require.NoError(t, e.db.First(&row, first.ID).Error)
	require.Equal(t, types.ImageRebuildFailed, row.Status)
	require.Contains(t, row.Log, "bị dừng giữa chừng")
	active, err := m.ActiveImageRebuild(ctx)
	require.NoError(t, err)
	require.Nil(t, active, "a new press is not refused as busy")

	// vbpl-sync is not recreated while its sync runs (alive), it is when the run is dead
	why, err := m.ImageRebuildBlocked(ctx, []string{"frontend", "vbpl-sync"})
	require.NoError(t, err)
	require.Empty(t, why)
	beat := e.now.Add(-5 * time.Minute)
	run := &types.LegalSyncRun{Worker: types.LegalSyncWorkerVBPL, Status: types.LegalSyncRunning,
		StartedAt: e.now.Add(-40 * time.Minute), HeartbeatAt: &beat}
	require.NoError(t, e.db.Create(run).Error)
	why, err = m.ImageRebuildBlocked(ctx, []string{"frontend", "vbpl-sync"})
	require.NoError(t, err)
	require.Contains(t, why, "vbpl-sync đang chạy đồng bộ")
	require.NoError(t, e.db.Model(run).Update("heartbeat_at", e.now.Add(-time.Hour)).Error)
	why, err = m.ImageRebuildBlocked(ctx, []string{"vbpl-sync"})
	require.NoError(t, err)
	require.Empty(t, why)
}

func TestTelegramRebuildOldHeadWarns(t *testing.T) {
	e, m, _ := newRebuildButtonEnv(t)
	ctx := context.Background()
	require.NoError(t, e.db.Create(&types.ImageRebuildJob{Services: "vbpl-sync", Status: types.ImageRebuildPending,
		TelegramChatID: -500, TelegramMessageID: 77, CreatedAt: time.Now()}).Error)
	job, err := m.ClaimImageRebuild(ctx)
	require.NoError(t, err)
	_, err = m.FinishImageRebuild(ctx, job.ID, types.ImageRebuildOK, "abc", legalcatalog.ImporterRevision-1, "ok")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.bot.sent()) == 1 }, 2*time.Second, 10*time.Millisecond)
	text := e.bot.sent()[0].Body["text"].(string)
	require.Contains(t, text, "✅ Đã dựng lại image vbpl-sync")
	require.Contains(t, text, "vbpl-sync vẫn cũ. Hãy commit thay đổi rồi bấm dựng lại.")
	require.Nil(t, e.bot.sent()[0].Body["reply_markup"])
}
