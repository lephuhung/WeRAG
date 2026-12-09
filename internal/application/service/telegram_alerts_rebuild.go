package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/alerting/telegram"
	"github.com/Tencent/WeKnora/internal/legalcatalog"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// The "Dựng lại image" button of the stale-image alerts (legal_sync_alert
// naming a failed image check or vbpl-sync's old importer): a SuperAdmin
// queues a rebuild from Telegram instead of running scripts on the host.
// Same guard as the order buttons (telegram_alerts_orders.go): the presser
// must be an active SuperAdmin whose own chat is linked with a personal
// code, and the press is asked again with a one-time nonce bound to the
// presser, the chat and the question. The images to rebuild are worked out
// again at each press (the alert may be hours old). The host's runner
// builds from HEAD (committed code only) and recreates the containers; the
// question message follows the job (queued → building → done) and the
// result is told as a reply, with "Thử lại" when it failed (and "Chạy lại
// đồng bộ" when it rebuilt a sync whose last run failed or is stale,
// telegram_alerts_sync_rerun.go).
//
// Callback data: "rb:go" asks, "rby:<nonce>" queues, "rbn:<nonce>"
// dismisses.

const (
	tgActRebuildAsk     = "rb"
	tgActRebuild        = "rby"
	tgActRebuildDismiss = "rbn"
	tgRebuildArg        = "go"

	telegramRebuildLogLines = 12
)

// SetImageRebuilds lets the bot queue image rebuilds (the button of the
// stale-image alerts) and tell their progress in the chat that asked.
func (a *TelegramAlerts) SetImageRebuilds(m *LegalSyncMonitor) {
	a.mu.Lock()
	a.rebuilds = m
	a.mu.Unlock()
	if m != nil {
		m.OnImageRebuild(a.imageRebuildChanged)
	}
}

func (a *TelegramAlerts) rebuildService() *LegalSyncMonitor {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.rebuilds
}

func telegramRebuildRow(text string) []telegram.Button {
	return []telegram.Button{{Text: text, Data: tgActRebuildAsk + ":" + tgRebuildArg}}
}

// rebuildButtons: a legal_sync_alert naming a stale image (the host's image
// check failed, or vbpl-sync runs an older importer) gets the button.
func (a *TelegramAlerts) rebuildButtons(n types.UserNotification) [][]telegram.Button {
	if a.rebuildService() == nil || len(n.Payload) == 0 {
		return nil
	}
	var p types.UserNotificationLegalSyncAlertPayload
	if json.Unmarshal(n.Payload, &p) != nil {
		return nil
	}
	for _, w := range p.Workers {
		if (w.Worker == types.LegalSyncWorkerImageCheck && w.Problem == LegalSyncReasonLastFailed) ||
			(w.Worker == types.LegalSyncWorkerVBPL && w.Problem == LegalSyncReasonImageStale) {
			return [][]telegram.Button{telegramRebuildRow("🔨 Dựng lại image")}
		}
	}
	return nil
}

// handleRebuild serves the rebuild acts of a linked SuperAdmin (checked by
// handleCallback).
func (a *TelegramAlerts) handleRebuild(ctx context.Context, c *telegram.Client, q *telegram.CallbackQuery,
	act, arg string, admin *types.User, answer func(string, bool),
) {
	m := a.rebuildService()
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	name := telegramUserName(admin)
	if act == tgActRebuildAsk {
		a.askRebuild(ctx, c, q, m, name, answer)
		return
	}
	key := telegramAskRedisKey + arg
	raw, ok := a.peekEphemeral(ctx, key)
	var ask telegramAsk
	if !ok || json.Unmarshal([]byte(raw), &ask) != nil || ask.Act != tgActRebuildAsk {
		answer("Câu hỏi này đã hết hạn hoặc đã được trả lời. Hãy bấm lại nút trên tin cảnh báo.", true)
		return
	}
	if ask.User != q.From.ID || ask.Chat != chatID || ask.Msg != msgID {
		answer("Câu hỏi này là của người khác. Hãy bấm nút trên tin cảnh báo để tự xác nhận.", true)
		return
	}
	if _, ok := a.takeEphemeral(ctx, key); !ok {
		answer("Câu hỏi này đã được trả lời.", true)
		return
	}
	edit := func(text string) {
		if err := c.EditMessage(ctx, chatID, msgID, text, nil); err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] editing a rebuild question: %v", err)
		}
	}
	if act == tgActRebuildDismiss {
		edit("Đã bỏ qua, không dựng lại image.")
		answer("", false)
		return
	}
	// what is still stale now, of what the question named
	now, err := m.ImageRebuildTargets(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] rebuild targets: %v", err)
		edit("Không đọc được danh sách image cần dựng lại. Hãy bấm lại nút trên tin cảnh báo.")
		answer("Không đọc được danh sách image, hãy thử lại.", true)
		return
	}
	stale := map[string]bool{}
	for _, s := range now {
		stale[s] = true
	}
	var services []string
	for _, s := range strings.Split(ask.Code, ",") {
		if stale[s] {
			services = append(services, s)
		}
	}
	if len(services) == 0 {
		edit("Không còn image nào cần dựng lại (lần kiểm tra mới nhất đã ổn).")
		answer("", false)
		return
	}
	if why, err := m.ImageRebuildBlocked(ctx, services); err != nil || why != "" {
		if err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] rebuild block check: %v", err)
			why = "Không kiểm tra được các lượt đồng bộ đang chạy."
		}
		edit(why + " Hãy bấm lại nút trên tin cảnh báo.")
		answer(why, true)
		return
	}
	job, err := m.RequestImageRebuild(ctx, services, admin.ID, "telegram", chatID, msgID)
	switch {
	case errors.Is(err, ErrImageRebuildBusy) && job != nil:
		edit(telegramRebuildBusy(job))
		answer(telegramRebuildBusy(job), true)
		return
	case err != nil:
		logger.Warnf(ctx, "[TelegramAlerts] queueing a rebuild of %v for %s: %v", services, admin.ID, err)
		edit("Không xếp được lượt dựng lại (lỗi tạm thời). Hãy bấm lại nút trên tin cảnh báo.")
		answer("Không xếp được lượt dựng lại, hãy thử lại.", true)
		return
	}
	a.auditRebuild(ctx, admin, job, q)
	edit(fmt.Sprintf("⏳ Lượt dựng lại #%d đã xếp lịch: %s (%s bấm lúc %s).\nMáy chủ sẽ bắt đầu trong khoảng 1 phút; kết quả báo ngay tại đây.",
		job.ID, telegramServiceList(job.Services), name, formatDateTimeVN(a.now())))
	answer("Đã xếp lịch dựng lại image.", false)
}

// askRebuild sends the question of a "Dựng lại image" press.
func (a *TelegramAlerts) askRebuild(ctx context.Context, c *telegram.Client, q *telegram.CallbackQuery,
	m *LegalSyncMonitor, name string, answer func(string, bool),
) {
	chatID := q.Message.Chat.ID
	active, err := m.ActiveImageRebuild(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] active rebuild: %v", err)
		answer("Không kiểm tra được lượt dựng lại đang chạy, hãy thử lại.", true)
		return
	}
	if active != nil {
		answer(telegramRebuildBusy(active), true)
		return
	}
	targets, err := m.ImageRebuildTargets(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] rebuild targets: %v", err)
		answer("Không đọc được danh sách image cần dựng lại, hãy thử lại.", true)
		return
	}
	if len(targets) == 0 {
		answer("Không còn image nào cần dựng lại (lần kiểm tra mới nhất đã ổn).", true)
		return
	}
	if why, err := m.ImageRebuildBlocked(ctx, targets); err != nil || why != "" {
		if err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] rebuild block check: %v", err)
			why = "Không kiểm tra được các lượt đồng bộ đang chạy, hãy thử lại."
		}
		answer(why, true)
		return
	}
	nonce, err := newTelegramLinkCode()
	if err != nil {
		answer("Không tạo được câu hỏi xác nhận, hãy thử lại.", true)
		return
	}
	services := strings.Join(targets, ",")
	text := "Dựng lại image: " + telegramServiceList(services) + "?\n" +
		"Máy chủ dựng từ mã nguồn đã commit (HEAD), thay đổi chưa commit không được đưa vào, " +
		"rồi khởi động lại các container này (dịch vụ gián đoạn ngắn, việc đang chạy trong container bị dừng).\n" +
		"Người bấm: " + name + "\n(Chỉ người bấm trả lời được, trong 10 phút.)"
	msgID, err := c.SendMessage(ctx, chatID, text, telegram.SendOptions{
		ReplyTo: q.Message.MessageID,
		Buttons: [][]telegram.Button{{
			{Text: "🔨 Dựng lại ngay", Data: tgActRebuild + ":" + nonce},
			{Text: "Thôi", Data: tgActRebuildDismiss + ":" + nonce},
		}},
	})
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] asking about a rebuild: %v", err)
		answer("Không gửi được câu hỏi xác nhận, hãy thử lại.", true)
		return
	}
	raw, _ := json.Marshal(telegramAsk{Act: tgActRebuildAsk, Code: services, User: q.From.ID, Chat: chatID, Msg: msgID})
	if err := a.putEphemeral(ctx, telegramAskRedisKey+nonce, string(raw), telegramAskTTL); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] saving the rebuild question: %v", err)
		_ = c.EditMessage(ctx, chatID, msgID, "Không lưu được câu hỏi xác nhận, hãy bấm lại.", nil)
	}
	answer("", false)
}

func telegramHasService(services, name string) bool {
	for _, s := range strings.Split(services, ",") {
		if s == name {
			return true
		}
	}
	return false
}

func telegramServiceList(services string) string {
	return strings.ReplaceAll(services, ",", ", ")
}

// telegramRebuildBusy tells the active job (either kind) a press waits for.
func telegramRebuildBusy(j *types.ImageRebuildJob) string {
	state := "đang chờ máy chủ nhận"
	if j.Kind == types.ImageRebuildKindSyncRun {
		if j.Status == types.ImageRebuildRunning {
			state = "đang chạy"
		}
		return fmt.Sprintf("Lượt chạy lại #%d (%s) %s, hãy đợi nó xong.", j.ID, syncRerunNameInText(j.Services), state)
	}
	if j.Status == types.ImageRebuildRunning {
		state = "đang dựng"
	}
	return fmt.Sprintf("Lượt dựng lại #%d (%s) %s, hãy đợi nó xong.", j.ID, telegramServiceList(j.Services), state)
}

func telegramMinutes(from time.Time, to *time.Time) int {
	if to == nil {
		return 0
	}
	return max(1, int(to.Sub(from).Round(time.Minute)/time.Minute))
}

// imageRebuildChanged follows a job asked from Telegram in its chat: the
// question shows the state; the end is told as a reply (it notifies), with
// "Thử lại" after a failure. A manual sync run (same jobs) is told by
// syncRerunChanged.
func (a *TelegramAlerts) imageRebuildChanged(ctx context.Context, job types.ImageRebuildJob) {
	if job.TelegramChatID == 0 || job.TelegramMessageID == 0 || !a.active(ctx) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, telegramSendTimeout)
	defer cancel()
	c := a.client(a.token(ctx))
	if job.Kind == types.ImageRebuildKindSyncRun {
		a.syncRerunChanged(ctx, c, job)
		return
	}
	services := telegramServiceList(job.Services)
	switch job.Status {
	case types.ImageRebuildRunning:
		at := a.now()
		if job.StartedAt != nil {
			at = *job.StartedAt
		}
		if err := c.EditMessage(ctx, job.TelegramChatID, job.TelegramMessageID,
			fmt.Sprintf("🔨 Lượt dựng lại #%d đang chạy: %s (bắt đầu %s).", job.ID, services, formatDateTimeVN(at)), nil); err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] rebuild %d progress: %v", job.ID, err)
		}
		return
	case types.ImageRebuildOK, types.ImageRebuildFailed:
	default:
		return
	}
	started := job.CreatedAt
	if job.StartedAt != nil {
		started = *job.StartedAt
	}
	mins := telegramMinutes(started, job.FinishedAt)
	commit := ""
	if job.Commit != "" {
		commit = ", commit " + job.Commit[:min(len(job.Commit), 9)]
	}
	var head, body string
	var rows [][]telegram.Button
	if job.Status == types.ImageRebuildOK {
		head = fmt.Sprintf("✅ Lượt dựng lại #%d xong", job.ID)
		body = fmt.Sprintf("✅ Đã dựng lại image %s (%d phút%s).\nCác container đã khởi động lại, image đã được kiểm tra lại.",
			services, mins, commit)
		if telegramHasService(job.Services, "vbpl-sync") && job.ImporterRevision < legalcatalog.ImporterRevision {
			body += fmt.Sprintf("\n⚠️ Mã nguồn đã commit (HEAD) có importer bản %d, backend đang chạy bản %d: "+
				"vbpl-sync vẫn cũ. Hãy commit thay đổi rồi bấm dựng lại.", job.ImporterRevision, legalcatalog.ImporterRevision)
		}
		// a rebuilt sync whose last run failed: offer its run now
		rows = a.syncRerunAfterRebuild(ctx, job)
	} else {
		head = fmt.Sprintf("❌ Lượt dựng lại #%d lỗi", job.ID)
		body = fmt.Sprintf("❌ Dựng lại image %s lỗi sau %d phút%s.", services, mins, commit)
		if tail := telegramLogTail(job.Log, telegramRebuildLogLines); tail != "" {
			body += "\n\n" + tail
		}
		rows = [][]telegram.Button{telegramRebuildRow("🔨 Thử lại")}
	}
	if err := c.EditMessage(ctx, job.TelegramChatID, job.TelegramMessageID,
		fmt.Sprintf("%s: %s (%s).", head, services, formatDateTimeVN(a.now())), nil); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] rebuild %d question: %v", job.ID, err)
	}
	if _, err := c.SendMessage(ctx, job.TelegramChatID, body, telegram.SendOptions{
		ReplyTo: job.TelegramMessageID, Buttons: rows,
	}); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] rebuild %d result: %v", job.ID, err)
	}
}

// telegramLogTail is the last n non-empty lines of a runner log.
func telegramLogTail(log string, n int) string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(log), "\n") {
		if l = strings.TrimRight(l, " \r\t"); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (a *TelegramAlerts) auditRebuild(ctx context.Context, admin *types.User, job *types.ImageRebuildJob,
	q *telegram.CallbackQuery,
) {
	logger.Infof(ctx, "[TelegramAlerts] image rebuild %d (%s) by %s (telegram user %d)", job.ID, job.Services, admin.ID, q.From.ID)
	a.mu.Lock()
	audit := a.audit
	a.mu.Unlock()
	if audit == nil {
		return
	}
	details, _ := json.Marshal(map[string]any{
		"job_id": job.ID, "services": job.Services,
		"telegram_user_id": q.From.ID, "chat_id": q.Message.Chat.ID,
	})
	if err := audit.Log(ctx, &types.AuditLog{
		TenantID: types.PlatformTenantID, ActorUserID: admin.ID, ActorRole: "system_admin",
		Action: types.AuditActionImageRebuildTelegram, ScopeType: "system", ScopeID: "images",
		TargetType: "image_rebuild_job", TargetID: fmt.Sprint(job.ID), Outcome: types.AuditOutcomeSuccess,
		Details: types.JSON(details),
	}); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] audit of rebuild %d: %v", job.ID, err)
	}
}
