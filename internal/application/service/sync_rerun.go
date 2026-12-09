package service

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

// Manual sync runs asked from the Telegram alert ("Chạy lại đồng bộ"): after
// a failed or stale vbpl.vn / Đảng sync the SuperAdmin queues one run of
// that container's sync.sh instead of waiting for the next schedule. The
// job is an image_rebuild_jobs row of kind sync_run: the same host runner
// claims it (docker exec … sync.sh) and the same one-active-job rule keeps
// it apart from a rebuild, which recreates the sync containers. sync.sh
// records the run itself in legal_sync_runs, as a scheduled run.

// syncRerunReasons: the monitor's judgements that make a manual run worth
// it. A silent run is dead (the alert names it last_failed).
var syncRerunReasons = map[string]bool{
	LegalSyncReasonLastFailed: true,
	LegalSyncReasonSilent:     true,
	LegalSyncReasonStale:      true,
}

// SyncRerunTargets are the sync services (imageRebuildWorkers) worth a
// manual run now: their worker's latest run failed (or died), or none
// succeeded within its staleAfter, as the monitor judges them. Sorted.
func (m *LegalSyncMonitor) SyncRerunTargets(ctx context.Context) ([]string, error) {
	ws, err := m.workers(ctx, m.now())
	if err != nil {
		return nil, err
	}
	bad := map[string]bool{}
	for _, w := range ws {
		for _, r := range w.Reasons {
			if syncRerunReasons[r] {
				bad[w.Worker] = true
			}
		}
	}
	var out []string
	for svc, worker := range imageRebuildWorkers {
		if bad[worker] {
			out = append(out, svc)
		}
	}
	sort.Strings(out)
	return out, nil
}

// SyncRerunBlocked says why service cannot be run now ("" when it can):
// its sync is running (alive), a second run would only be skipped by its
// lock.
func (m *LegalSyncMonitor) SyncRerunBlocked(ctx context.Context, service string) (string, error) {
	run, err := m.liveSyncRun(ctx, service)
	if err != nil || run == nil {
		return "", err
	}
	return fmt.Sprintf("%s đang chạy (bắt đầu %s), không cần chạy thêm lượt nữa. Hãy đợi lượt đó xong.",
		SyncRerunNameVI(service), formatDateTimeVN(run.StartedAt)), nil
}

// RequestSyncRerun queues one run of a sync service for userID; one job of
// either kind at a time (ErrImageRebuildBusy with the active job).
func (m *LegalSyncMonitor) RequestSyncRerun(ctx context.Context, service, userID, via string,
	chatID, messageID int64,
) (*types.ImageRebuildJob, error) {
	if _, ok := imageRebuildWorkers[service]; !ok {
		return nil, fmt.Errorf("%w: %q runs no sync", ErrImageRebuildInput, service)
	}
	return m.queueImageRebuild(ctx, &types.ImageRebuildJob{
		Kind: types.ImageRebuildKindSyncRun, Services: service,
		RequestedBy: userID, RequestedVia: via, TelegramChatID: chatID, TelegramMessageID: messageID,
	})
}

// SyncRerunNameVI is the Vietnamese name of a sync service's worker
// ("Đồng bộ vbpl.vn"), the service itself when it has none.
func SyncRerunNameVI(service string) string {
	if name := legalSyncWorkerNamesVI[imageRebuildWorkers[service]]; name != "" {
		return name
	}
	return service
}

// syncRerunNameInText is SyncRerunNameVI inside a sentence ("đồng bộ
// vbpl.vn").
func syncRerunNameInText(service string) string {
	name := SyncRerunNameVI(service)
	if rest, ok := strings.CutPrefix(name, "Đồng bộ"); ok {
		return "đồng bộ" + rest
	}
	return name
}
