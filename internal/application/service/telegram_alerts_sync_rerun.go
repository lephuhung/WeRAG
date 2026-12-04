package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/alerting/telegram"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// The "Chạy lại đồng bộ" button of the sync alerts (legal_sync_alert naming
// a failed or stale vbpl.vn / Đảng sync), and of a successful rebuild of a
// sync image: a SuperAdmin queues one run of that sync from Telegram
// instead of waiting for its next schedule. Same guard as the rebuild
// button (telegram_alerts_rebuild.go): a linked personal-code SuperAdmin,
// asked again with a one-time nonce bound to the presser, the chat and the
// question. The syncs worth a run are worked out again at each press; when
// several are, the question has one button per sync (one job at a time).
// The question warns when the sync's image is older than the source: the
// run would use the old code. The host's runner runs the container's
// sync.sh; the question follows the job and the result is a reply.
//
// Callback data: "sr:go" asks, "sry:<nonce>.<i>" runs the i-th sync of the
// question, "srn:<nonce>" dismisses.

const (
	tgActSyncRerunAsk     = "sr"
	tgActSyncRerun        = "sry"
	tgActSyncRerunDismiss = "srn"
)

var telegramSyncRerunArgRe = regexp.MustCompile(`^[A-Z0-9]{10}\.[0-9]$`)

// syncRerunButtonVI: the short name of a sync on its button of a question
// naming several.
var syncRerunButtonVI = map[string]string{
	"vbpl-sync": "Chạy lại vbpl.vn",
	"dcs-sync":  "Chạy lại văn bản của Đảng",
}

func telegramSyncRerunRow(text string) []telegram.Button {
	return []telegram.Button{{Text: text, Data: tgActSyncRerunAsk + ":" + tgRebuildArg}}
}

// syncRerunButtons: a legal_sync_alert naming a failed or stale vbpl.vn /
// Đảng sync gets the button.
func (a *TelegramAlerts) syncRerunButtons(n types.UserNotification) [][]telegram.Button {
	if a.rebuildService() == nil || len(n.Payload) == 0 {
		return nil
	}
	var p types.UserNotificationLegalSyncAlertPayload
	if json.Unmarshal(n.Payload, &p) != nil {
		return nil
	}
	for _, w := range p.Workers {
		if (w.Worker == types.LegalSyncWorkerVBPL || w.Worker == types.LegalSyncWorkerDCS) &&
			(w.Problem == LegalSyncReasonLastFailed || w.Problem == LegalSyncReasonStale) {
			return [][]telegram.Button{telegramSyncRerunRow("🔁 Chạy lại đồng bộ")}
		}
	}
	return nil
}

// handleSyncRerun serves the re-run acts of a linked SuperAdmin (checked by
// handleCallback).
func (a *TelegramAlerts) handleSyncRerun(ctx context.Context, c *telegram.Client, q *telegram.CallbackQuery,
	act, arg string, admin *types.User, answer func(string, bool),
) {
	m := a.rebuildService()
	chatID, msgID := q.Message.Chat.ID, q.Message.MessageID
	name := telegramUserName(admin)
	if act == tgActSyncRerunAsk {
		a.askSyncRerun(ctx, c, q, m, name, answer)
		return
	}
	nonce, pick, _ := strings.Cut(arg, ".")
	key := telegramAskRedisKey + nonce
	raw, ok := a.peekEphemeral(ctx, key)
	var ask telegramAsk
	if !ok || json.Unmarshal([]byte(raw), &ask) != nil || ask.Act != tgActSyncRerunAsk {
		answer("Câu hỏi này đã hết hạn hoặc đã được trả lời. Hãy bấm lại nút trên tin cảnh báo.", true)
		return
	}
	if ask.User != q.From.ID || ask.Chat != chatID || ask.Msg != msgID {
		answer("Câu hỏi này là của người khác. Hãy bấm nút trên tin cảnh báo để tự xác nhận.", true)
		return
	}
	asked := strings.Split(ask.Code, ",")
	service := ""
	if act == tgActSyncRerun {
		i, err := strconv.Atoi(pick)
		if err != nil || i < 0 || i >= len(asked) {
			answer("", false)
			return
		}
		service = asked[i]
	}
	if _, ok := a.takeEphemeral(ctx, key); !ok {
		answer("Câu hỏi này đã được trả lời.", true)
		return
	}
	edit := func(text string) {
		if err := c.EditMessage(ctx, chatID, msgID, text, nil); err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] editing a sync re-run question: %v", err)
		}
	}
	if act == tgActSyncRerunDismiss {
		edit("Đã bỏ qua, không chạy lại đồng bộ.")
		answer("", false)
		return
	}
	// still worth a run now (a scheduled run may have succeeded meanwhile)
	targets, err := m.SyncRerunTargets(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] sync re-run targets: %v", err)
		edit("Không đọc được tình trạng đồng bộ. Hãy bấm lại nút trên tin cảnh báo.")
		answer("Không đọc được tình trạng đồng bộ, hãy thử lại.", true)
		return
	}
	if !telegramHasService(strings.Join(targets, ","), service) {
		msg := "Không cần chạy lại " + syncRerunNameInText(service) + " nữa (lượt mới nhất đã thành công)."
		edit(msg)
		answer(msg, true)
		return
	}
	if why, err := m.SyncRerunBlocked(ctx, service); err != nil || why != "" {
		if err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] sync re-run block check: %v", err)
			why = "Không kiểm tra được các lượt đồng bộ đang chạy."
		}
		edit(why + " Hãy bấm lại nút trên tin cảnh báo.")
		answer(why, true)
		return
	}
	job, err := m.RequestSyncRerun(ctx, service, admin.ID, "telegram", chatID, msgID)
	switch {
	case errors.Is(err, ErrImageRebuildBusy) && job != nil:
		edit(telegramRebuildBusy(job))
		answer(telegramRebuildBusy(job), true)
		return
	case err != nil:
		logger.Warnf(ctx, "[TelegramAlerts] queueing a run of %s for %s: %v", service, admin.ID, err)
		edit("Không xếp được lượt chạy lại (lỗi tạm thời). Hãy bấm lại nút trên tin cảnh báo.")
		answer("Không xếp được lượt chạy lại, hãy thử lại.", true)
		return
	}
	a.auditSyncRerun(ctx, admin, job, q)
	edit(fmt.Sprintf("⏳ Lượt chạy lại #%d đã xếp lịch: %s (%s bấm lúc %s).\n"+
		"Máy chủ sẽ bắt đầu trong khoảng 1 phút; một lượt mất khoảng 10–30 phút, kết quả báo ngay tại đây.",
		job.ID, SyncRerunNameVI(service), name, formatDateTimeVN(a.now())))
	answer("Đã xếp lịch chạy lại đồng bộ.", false)
}

// askSyncRerun sends the question of a "Chạy lại đồng bộ" press.
func (a *TelegramAlerts) askSyncRerun(ctx context.Context, c *telegram.Client, q *telegram.CallbackQuery,
	m *LegalSyncMonitor, name string, answer func(string, bool),
) {
	chatID := q.Message.Chat.ID
	active, err := m.ActiveImageRebuild(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] active job: %v", err)
		answer("Không kiểm tra được việc đang chạy trên máy chủ, hãy thử lại.", true)
		return
	}
	if active != nil {
		answer(telegramRebuildBusy(active), true)
		return
	}
	targets, err := m.SyncRerunTargets(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] sync re-run targets: %v", err)
		answer("Không đọc được tình trạng đồng bộ, hãy thử lại.", true)
		return
	}
	if len(targets) == 0 {
		answer("Không còn đồng bộ nào cần chạy lại (lượt mới nhất đã thành công).", true)
		return
	}
	// a sync running now is left alone: its lock would skip a second run
	var services []string
	blocked := ""
	for _, s := range targets {
		why, err := m.SyncRerunBlocked(ctx, s)
		if err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] sync re-run block check: %v", err)
			answer("Không kiểm tra được các lượt đồng bộ đang chạy, hãy thử lại.", true)
			return
		}
		if why != "" {
			blocked = why
			continue
		}
		services = append(services, s)
	}
	if len(services) == 0 {
		answer(blocked, true)
		return
	}
	stale, err := m.ImageRebuildTargets(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] rebuild targets: %v", err)
		answer("Không đọc được danh sách image cần dựng lại, hãy thử lại.", true)
		return
	}
	nonce, err := newTelegramLinkCode()
	if err != nil {
		answer("Không tạo được câu hỏi xác nhận, hãy thử lại.", true)
		return
	}
	names := make([]string, len(services))
	for i, s := range services {
		names[i] = SyncRerunNameVI(s)
	}
	text := "Chạy lại " + strings.Join(names, ", ") + "?\n"
	if len(services) > 1 {
		text = "Chạy lại đồng bộ nào? " + strings.Join(names, ", ") + " (mỗi lần một lượt).\n"
	}
	text += "Một lượt mất khoảng 10–30 phút; kết quả báo ngay tại chat này.\n"
	oldImage := false
	for _, s := range services {
		if telegramHasService(strings.Join(stale, ","), s) {
			oldImage = true
			text += "⚠️ Image " + s + " cũ hơn mã nguồn: lượt chạy sẽ dùng mã cũ, hãy dựng lại image trước " +
				"(nút \"Dựng lại image\").\n"
		}
	}
	if blocked != "" {
		text += blocked + "\n"
	}
	text += "Người bấm: " + name + "\n(Chỉ người bấm trả lời được, trong 10 phút.)"
	var rows [][]telegram.Button
	if len(services) == 1 {
		yes := "🔁 Chạy lại ngay"
		if oldImage {
			yes = "🔁 Vẫn chạy lại"
		}
		rows = [][]telegram.Button{{
			{Text: yes, Data: tgActSyncRerun + ":" + nonce + ".0"},
			{Text: "Thôi", Data: tgActSyncRerunDismiss + ":" + nonce},
		}}
	} else {
		for i, s := range services {
			label := syncRerunButtonVI[s]
			if label == "" {
				label = "Chạy lại " + s
			}
			rows = append(rows, []telegram.Button{{Text: "🔁 " + label, Data: tgActSyncRerun + ":" + nonce + "." + strconv.Itoa(i)}})
		}
		rows = append(rows, []telegram.Button{{Text: "Thôi", Data: tgActSyncRerunDismiss + ":" + nonce}})
	}
	msgID, err := c.SendMessage(ctx, chatID, text, telegram.SendOptions{ReplyTo: q.Message.MessageID, Buttons: rows})
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] asking about a sync re-run: %v", err)
		answer("Không gửi được câu hỏi xác nhận, hãy thử lại.", true)
		return
	}
	raw, _ := json.Marshal(telegramAsk{Act: tgActSyncRerunAsk, Code: strings.Join(services, ","), User: q.From.ID,
		Chat: chatID, Msg: msgID})
	if err := a.putEphemeral(ctx, telegramAskRedisKey+nonce, string(raw), telegramAskTTL); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] saving the sync re-run question: %v", err)
		_ = c.EditMessage(ctx, chatID, msgID, "Không lưu được câu hỏi xác nhận, hãy bấm lại.", nil)
	}
	answer("", false)
}

// syncRerunChanged follows a manual sync run asked from Telegram: the
// question shows the state; the end is told as a reply, with "Thử lại"
// after a failure.
func (a *TelegramAlerts) syncRerunChanged(ctx context.Context, c *telegram.Client, job types.ImageRebuildJob) {
	name := SyncRerunNameVI(job.Services)
	switch job.Status {
	case types.ImageRebuildRunning:
		at := a.now()
		if job.StartedAt != nil {
			at = *job.StartedAt
		}
		if err := c.EditMessage(ctx, job.TelegramChatID, job.TelegramMessageID,
			fmt.Sprintf("🔁 Lượt chạy lại #%d đang chạy: %s (bắt đầu %s).", job.ID, name, formatDateTimeVN(at)), nil); err != nil {
			logger.Warnf(ctx, "[TelegramAlerts] sync re-run %d progress: %v", job.ID, err)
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
	var head, body string
	var rows [][]telegram.Button
	if job.Status == types.ImageRebuildOK {
		head = fmt.Sprintf("✅ Lượt chạy lại #%d xong", job.ID)
		body = fmt.Sprintf("✅ Đã chạy lại %s (%d phút). Kết quả chi tiết ở trang Thu thập dữ liệu.",
			syncRerunNameInText(job.Services), mins)
	} else {
		head = fmt.Sprintf("❌ Lượt chạy lại #%d lỗi", job.ID)
		body = fmt.Sprintf("❌ Chạy lại %s lỗi sau %d phút.", syncRerunNameInText(job.Services), mins)
		if tail := telegramLogTail(job.Log, telegramRebuildLogLines); tail != "" {
			body += "\n\n" + tail
		}
		rows = [][]telegram.Button{telegramSyncRerunRow("🔁 Thử lại")}
	}
	if err := c.EditMessage(ctx, job.TelegramChatID, job.TelegramMessageID,
		fmt.Sprintf("%s: %s (%s).", head, name, formatDateTimeVN(a.now())), nil); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] sync re-run %d question: %v", job.ID, err)
	}
	if _, err := c.SendMessage(ctx, job.TelegramChatID, body, telegram.SendOptions{
		ReplyTo: job.TelegramMessageID, Buttons: rows,
	}); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] sync re-run %d result: %v", job.ID, err)
	}
}

// syncRerunAfterRebuild is the re-run row for the reply of a successful
// rebuild whose services include a sync still worth a run (the rebuild
// fixed its code; its next scheduled run may be hours away).
func (a *TelegramAlerts) syncRerunAfterRebuild(ctx context.Context, job types.ImageRebuildJob) [][]telegram.Button {
	m := a.rebuildService()
	if m == nil {
		return nil
	}
	targets, err := m.SyncRerunTargets(ctx)
	if err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] sync re-run targets after rebuild %d: %v", job.ID, err)
		return nil
	}
	for _, s := range targets {
		if telegramHasService(job.Services, s) {
			return [][]telegram.Button{telegramSyncRerunRow("🔁 Chạy lại đồng bộ")}
		}
	}
	return nil
}

func (a *TelegramAlerts) auditSyncRerun(ctx context.Context, admin *types.User, job *types.ImageRebuildJob,
	q *telegram.CallbackQuery,
) {
	logger.Infof(ctx, "[TelegramAlerts] sync re-run %d (%s) by %s (telegram user %d)", job.ID, job.Services, admin.ID, q.From.ID)
	a.mu.Lock()
	audit := a.audit
	a.mu.Unlock()
	if audit == nil {
		return
	}
	details, _ := json.Marshal(map[string]any{
		"job_id": job.ID, "service": job.Services,
		"telegram_user_id": q.From.ID, "chat_id": q.Message.Chat.ID,
	})
	if err := audit.Log(ctx, &types.AuditLog{
		TenantID: types.PlatformTenantID, ActorUserID: admin.ID, ActorRole: "system_admin",
		Action: types.AuditActionSyncRerunTelegram, ScopeType: "system", ScopeID: "legal_sync",
		TargetType: "image_rebuild_job", TargetID: fmt.Sprint(job.ID), Outcome: types.AuditOutcomeSuccess,
		Details: types.JSON(details),
	}); err != nil {
		logger.Warnf(ctx, "[TelegramAlerts] audit of sync re-run %d: %v", job.ID, err)
	}
}
