package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// The SuperAdmin alert of the legal data workers (legal_sync_alert): every
// LegalSyncMonitorInterval the monitor judges the workers like the page
// does, and a worker with a problem worth a person's attention raises one
// SuperAdmin digest (incidentDigest, like backup_alert); the digest is
// stamped resolved and closed once every worker is healthy again.
//
// Worth an alert: a scheduled sync's last run failed, it is running for
// longer than its longRun, or no successful run started within its
// staleAfter (vbpl.vn: 12 h / 26 h, Party documents: 4 h / 9 h; a sync that
// never reported a run is not deployed: no alert); the vbpl-sync image
// runs an older importer than the source (image_stale); a backend worker
// missed three passes, never passed since it was started, or its passes
// have failed for legalTickErrorAlertAfter. A backend worker that is
// starting or not started in this process (no Redis) is not a problem.
// The heartbeats live in this process: with Redis one instance checks at
// a time and judges its own workers.

const (
	// LegalSyncMonitorInterval is how often the workers are judged.
	LegalSyncMonitorInterval = 10 * time.Minute
	// LegalSyncAlertLink is the SuperAdmin page of the workers.
	LegalSyncAlertLink = "/platform/admin?section=legal-documents&view=sync"

	// legalSyncMonitorFirstDelay lets the auto-ingest worker beat once
	// before the first check.
	legalSyncMonitorFirstDelay = 5 * time.Minute
	legalSyncMonitorTimeout    = time.Minute
	legalSyncMonitorLockKey    = "werag:legal-sync-monitor:lock"
	legalSyncMonitorLockLease  = 2 * time.Minute
	// legalTickErrorAlertAfter: a backend worker whose passes failed for
	// this long in a row is alerted (one failed pass is not).
	legalTickErrorAlertAfter = time.Hour
	legalSyncAlertNoteRunes  = 120
	legalSyncAlertBodyRunes  = 600
)

// legalSyncAlerts is the alert side of a LegalSyncMonitor.
type legalSyncAlerts struct {
	incident incidentDigest
	redis    *redis.Client
	// checking: one check at a time in this process
	checking sync.Mutex
}

// WithAlerts makes Check keep the legal_sync_alert digest of the
// SuperAdmins.
func (m *LegalSyncMonitor) WithAlerts(users interfaces.UserRepository,
	notifications interfaces.UserNotificationRepository, rdb *redis.Client,
) *LegalSyncMonitor {
	m.alerts = &legalSyncAlerts{
		incident: incidentDigest{
			digests: newReviewDigests("LegalSyncMonitor", users, notifications),
			kind:    types.UserNotificationLegalSyncAlert,
			what:    "legal sync alert",
		},
		redis: rdb,
	}
	return m
}

// Check judges the workers and raises, updates or closes the digest.
func (m *LegalSyncMonitor) Check(ctx context.Context) error {
	if m == nil || m.alerts == nil {
		return nil
	}
	m.alerts.checking.Lock()
	defer m.alerts.checking.Unlock()
	release, ok := monitorLock(ctx, m.alerts.redis, legalSyncMonitorLockKey, legalSyncMonitorLockLease, "LegalSyncMonitor")
	if !ok {
		return nil // another instance is checking
	}
	defer release()
	now := m.now()
	// a running sync silent for too long is dead: closed as failed, so the
	// page and the alert see a failed run
	for _, c := range legalSyncContainers {
		if n, err := m.runs.CloseSilent(ctx, c.worker, now.Add(-legalSyncSilentAfter)); err != nil {
			logger.Warnf(ctx, "[LegalSyncMonitor] closing silent %s runs: %v", c.worker, err)
		} else if n > 0 {
			logger.Warnf(ctx, "[LegalSyncMonitor] %d silent %s run(s) closed as interrupted", n, c.worker)
		}
	}
	// the night's result, told whether or not the alerts are on
	m.runReportNightly(ctx, now)
	// image rebuilds nobody claimed or that died are told as failed
	m.expireImageRebuilds(ctx)
	if !m.alertsEnabled(ctx) {
		// silenced (a sync stopped on purpose): close what is open
		return m.alerts.incident.resolve(ctx)
	}
	workers, err := m.workers(ctx, now)
	if err != nil {
		return fmt.Errorf("reading the workers: %w", err)
	}
	alert := legalSyncAlertPayload(workers, now)
	if alert.Count == 0 {
		return m.alerts.incident.resolve(ctx)
	}
	return m.alerts.incident.raise(ctx, alert.Signature, func(userID string, at time.Time) *types.UserNotification {
		return legalSyncAlertNotification(userID, alert, at)
	})
}

// alertsEnabled: alerts are configured and not silenced by the system
// setting legal.sync_alert.enabled (on by default).
func (m *LegalSyncMonitor) alertsEnabled(ctx context.Context) bool {
	if m == nil || m.alerts == nil {
		return false
	}
	return m.settings == nil || m.settings.GetBool(ctx, types.LegalSyncAlertEnabledSettingKey, "", true)
}

// legalSyncContainerAlertOrder: the problem a sync's alert names, first
// match wins (a failed run is also stale a day later: one incident; a
// silent run is closed as failed by the same check).
var legalSyncContainerAlertOrder = []string{LegalSyncReasonLastFailed, LegalSyncReasonSilent, LegalSyncReasonRunningLong,
	LegalSyncReasonStale, LegalSyncReasonImageStale}

// legalSyncAlertProblem is the problem of w worth an alert, "" for none
// (and for a worker whose alert is silenced on its own).
func legalSyncAlertProblem(w LegalSyncWorkerStatus, now time.Time) string {
	if w.AlertMuted {
		return ""
	}
	has := map[string]bool{}
	for _, r := range w.Reasons {
		has[r] = true
	}
	if w.Kind == "container" {
		for _, r := range legalSyncContainerAlertOrder {
			if has[r] {
				return r
			}
		}
		return ""
	}
	switch {
	case has[LegalSyncReasonBeatStale]:
		return LegalSyncReasonBeatStale
	case has[LegalSyncReasonNoHeartbeat]:
		return LegalSyncReasonNoHeartbeat
	case has[LegalSyncReasonTickError] && w.FailingSince != nil && now.Sub(*w.FailingSince) >= legalTickErrorAlertAfter:
		return LegalSyncReasonTickError
	}
	return ""
}

// legalSyncAlertPayload lists the workers with a problem worth an alert.
func legalSyncAlertPayload(workers []LegalSyncWorkerStatus, now time.Time) types.UserNotificationLegalSyncAlertPayload {
	p := types.UserNotificationLegalSyncAlertPayload{Workers: []types.UserNotificationLegalSyncWorker{}}
	var sig []string
	for _, w := range workers {
		problem := legalSyncAlertProblem(w, now)
		if problem == "" {
			continue
		}
		e := types.UserNotificationLegalSyncWorker{Worker: w.Worker, Problem: problem}
		if w.Kind == "container" {
			run := w.Last
			if problem == LegalSyncReasonLastFailed && w.LastFinished != nil && run != nil && run.Status == types.LegalSyncRunning {
				run = w.LastFinished // the failed night, while the next run goes on
			}
			if problem == LegalSyncReasonSilent {
				problem, e.Problem = LegalSyncReasonLastFailed, LegalSyncReasonLastFailed // closed as failed by now
			}
			if run != nil && problem != LegalSyncReasonStale && problem != LegalSyncReasonImageStale {
				at := run.StartedAt
				e.At, e.Step = &at, run.Step
				if problem == LegalSyncReasonLastFailed {
					e.Note = legalSyncErrorGist(run.Error)
				}
			}
			switch problem {
			case LegalSyncReasonStale:
				e.Hours = w.StaleAfterHours
			case LegalSyncReasonRunningLong:
				e.Hours = w.LongRunHours
			case LegalSyncReasonImageStale:
				e.ImporterRevision, e.SourceRevision = w.ImporterRevision, w.SourceRevision
			}
			if w.LastOK != nil && problem != LegalSyncReasonImageStale {
				at := w.LastOK.StartedAt
				if w.LastOK.FinishedAt != nil {
					at = *w.LastOK.FinishedAt
				}
				e.LastOKAt = &at
			}
		} else {
			e.At = w.LastTickAt
			if problem == LegalSyncReasonTickError {
				e.Note = legalSyncErrorGist(w.LastError)
			}
		}
		p.Workers = append(p.Workers, e)
		sig = append(sig, w.Worker+":"+e.Problem)
	}
	sort.Strings(sig)
	p.Count, p.Signature = len(p.Workers), strings.Join(sig, ",")
	return p
}

// legalSyncErrorGist is the last non-empty line of an error (a step's
// output tail ends with the error), cut for a notification.
func legalSyncErrorGist(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return queueEllipsis(l, legalSyncAlertNoteRunes)
		}
	}
	return ""
}

// legalSyncAlertNotification builds the digest of userID. Title and body
// are the stored (Vietnamese) text; the clients word it from the payload
// in the reader's language.
func legalSyncAlertNotification(userID string, p types.UserNotificationLegalSyncAlertPayload, at time.Time) *types.UserNotification {
	payload, _ := json.Marshal(p)
	parts := make([]string, 0, len(p.Workers))
	for _, w := range p.Workers {
		parts = append(parts, legalSyncAlertWorkerText(w))
	}
	return &types.UserNotification{
		TenantID:  types.PlatformTenantID,
		UserID:    userID,
		Kind:      types.UserNotificationLegalSyncAlert,
		Title:     fmt.Sprintf("Thu thập dữ liệu pháp lý gặp sự cố: %d việc", p.Count),
		Body:      queueEllipsis(strings.Join(parts, "; "), legalSyncAlertBodyRunes),
		Link:      LegalSyncAlertLink,
		Payload:   types.JSON(payload),
		DedupeKey: types.UserNotificationOpenKey(types.UserNotificationLegalSyncAlert, userID),
		CreatedAt: at,
	}
}

var legalSyncWorkerNamesVI = map[string]string{
	types.LegalSyncWorkerVBPL:             "Đồng bộ vbpl.vn",
	types.LegalSyncWorkerDCS:              "Đồng bộ văn bản của Đảng",
	types.LegalSyncWorkerAutoIngest:       "Tự nạp văn bản",
	types.LegalSyncWorkerExpiredRetention: "Xóa toàn văn hết hiệu lực",
	types.LegalSyncWorkerImageCheck:       "Kiểm tra image",
	types.LegalSyncWorkerInvariants:       "Kiểm tra dữ liệu",
}

var legalSyncStepNamesVI = map[string]string{
	"prepare": "chuẩn bị",
	"crawl":   "cào dữ liệu",
	"import":  "nạp danh mục",
	"push":    "sao lưu MinIO",
	// dcs-sync
	"fetch":  "tải trang",
	"build":  "phân loại và dựng HTML",
	"upload": "đẩy lên WeRAG",
	// image_check
	"check": "so sánh image với mã nguồn",
	// invariants
	"audit": "đối chiếu số liệu với lần trước",
}

// legalSyncAlertWorkerText: "Đồng bộ vbpl.vn: lỗi ở bước cào dữ liệu lúc
// 02h30 - 12/11/2026, lần thành công cuối … — HTTP 503".
func legalSyncAlertWorkerText(w types.UserNotificationLegalSyncWorker) string {
	name := legalSyncWorkerNamesVI[w.Worker]
	if name == "" {
		name = w.Worker
	}
	step := legalSyncStepNamesVI[w.Step]
	if step == "" {
		step = w.Step
	}
	var s string
	switch w.Problem {
	case LegalSyncReasonLastFailed:
		s = name + ": lỗi"
		if step != "" {
			s += " ở bước " + step
		}
		if w.At != nil {
			s += " (lần chạy lúc " + formatDateTimeVN(*w.At) + ")"
		}
	case LegalSyncReasonRunningLong:
		s = name + ": chạy quá lâu"
		if w.Hours > 0 {
			s = fmt.Sprintf("%s: chạy quá %d giờ", name, w.Hours)
		}
		if step != "" {
			s += " ở bước " + step
		}
	case LegalSyncReasonStale:
		s = name + ": quá hạn, không có lần chạy thành công theo lịch"
		if w.Hours > 0 {
			s = fmt.Sprintf("%s: quá hạn, không có lần chạy thành công trong %d giờ qua", name, w.Hours)
		}
	case LegalSyncReasonBeatStale:
		s = name + ": đã dừng (lỡ ba lượt liên tiếp)"
	case LegalSyncReasonNoHeartbeat:
		s = name + ": chưa chạy lượt nào từ khi khởi động"
	case LegalSyncReasonTickError:
		s = name + ": các lượt chạy liên tiếp bị lỗi"
	case LegalSyncReasonImageStale:
		image := "không ghi số bản"
		if w.ImporterRevision > 0 {
			image = fmt.Sprintf("bản %d", w.ImporterRevision)
		}
		s = fmt.Sprintf("%s: image vbpl-sync cũ hơn mã nguồn (%s, mã nguồn bản %d): cần dựng lại image",
			name, image, w.SourceRevision)
	default:
		s = name + ": " + w.Problem
	}
	if w.LastOKAt != nil {
		s += ", lần thành công cuối " + formatDateTimeVN(*w.LastOKAt)
	}
	if w.Note != "" {
		s += " — " + w.Note
	}
	return s
}

// Start runs Check after legalSyncMonitorFirstDelay, then every interval,
// until the returned stop is called (which waits for a running check). A
// monitor without alerts does not start.
func (m *LegalSyncMonitor) Start(interval time.Duration) (stop func()) {
	if m == nil || m.alerts == nil || interval <= 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait := time.NewTimer(legalSyncMonitorFirstDelay)
		defer wait.Stop()
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			m.runCheck(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (m *LegalSyncMonitor) runCheck(ctx context.Context) {
	run, cancel := context.WithTimeout(ctx, legalSyncMonitorTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			logger.Errorf(run, "[LegalSyncMonitor] check panicked: %v", r)
		}
	}()
	if err := m.Check(run); err != nil {
		logger.Warnf(run, "[LegalSyncMonitor] %v", err)
	}
}
