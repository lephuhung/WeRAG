package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/legalcatalog"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// Image rebuilds asked from the Telegram alert (types.ImageRebuildJob): the
// monitor knows which images are stale (the host's last image check, the
// vbpl-sync importer revision), queues one job at a time, and hands it to
// the host's runner (scripts/image-rebuild-runner.sh) through the API. The
// runner builds from a clean checkout of HEAD, so uncommitted work is never
// shipped by a press.

const (
	// imageRebuildPendingFor: a job no runner claimed within this time is
	// dropped (the runner is not installed or the host is down), so a new
	// press is not refused as busy forever.
	imageRebuildPendingFor = 30 * time.Minute
	// imageRebuildRunningFor: a job running longer is taken as dead (the
	// runner was killed): a full frontend build takes ~10 minutes.
	imageRebuildRunningFor = 3 * time.Hour
	imageRebuildLogMax     = 8 << 10
	// imageRebuildClaimGrace: a job running at a claim whose runner is gone
	// (the runner holds a lock while it works, so a claim means no runner
	// is at work) is closed once it started this long ago; the grace covers
	// a claim answer that is still on its way.
	imageRebuildClaimGrace = 2 * time.Minute
)

// imageRebuildWorkers: the services whose container runs a tracked sync;
// they are not recreated while a run is in progress.
var imageRebuildWorkers = map[string]string{
	"vbpl-sync": types.LegalSyncWorkerVBPL,
	"dcs-sync":  types.LegalSyncWorkerDCS,
}

var (
	// ErrImageRebuildBusy: another rebuild is pending or running.
	ErrImageRebuildBusy = errors.New("an image rebuild is already queued or running")
	// ErrImageRebuildNothing: no image to rebuild.
	ErrImageRebuildNothing = errors.New("no image needs a rebuild")
	// ErrImageRebuildInput: an unknown service, status or job.
	ErrImageRebuildInput = errors.New("invalid image rebuild report")
	// ErrImageRebuildJob: no such running job.
	ErrImageRebuildJob = errors.New("no such running image rebuild")

	imageRebuildCommitRe = regexp.MustCompile(`^[0-9a-f]{0,40}$`)
)

// ImageRebuildServices are the compose services a press may rebuild: those
// of scripts/image-sources.sh (the runner checks its list again).
var ImageRebuildServices = map[string]bool{
	"app": true, "sandbox": true, "docreader": true, "frontend": true, "sherpa-asr": true,
	"screenai-ocr": true, "backup": true, "vbpl-sync": true, "dcs-sync": true,
	"embed-rerank": true, "tvpl": true,
}

// imageRebuildHooks tells the asker what happened to a job (claimed,
// finished); set by the Telegram bot.
type imageRebuildHooks struct {
	mu sync.Mutex
	fn func(ctx context.Context, job types.ImageRebuildJob)
}

// OnImageRebuild registers fn, called (in the background) when a job is
// claimed by the runner and when it finishes.
func (m *LegalSyncMonitor) OnImageRebuild(fn func(ctx context.Context, job types.ImageRebuildJob)) {
	m.rebuildHooks.mu.Lock()
	defer m.rebuildHooks.mu.Unlock()
	m.rebuildHooks.fn = fn
}

func (m *LegalSyncMonitor) imageRebuildChanged(ctx context.Context, job types.ImageRebuildJob) {
	m.rebuildHooks.mu.Lock()
	fn := m.rebuildHooks.fn
	m.rebuildHooks.mu.Unlock()
	if fn == nil {
		return
	}
	go fn(context.WithoutCancel(ctx), job)
}

// ImageRebuildTargets are the images to rebuild now: the services the
// host's last image check found stale or unstamped (when that check
// failed), and vbpl-sync while it runs an older importer than the source.
// Sorted, without duplicates.
func (m *LegalSyncMonitor) ImageRebuildTargets(ctx context.Context) ([]string, error) {
	set := map[string]bool{}
	last, _, err := m.runs.Latest(ctx, types.LegalSyncWorkerImageCheck)
	if err != nil {
		return nil, err
	}
	if last != nil && last.Status == types.LegalSyncFailed {
		for _, s := range imageCheckProblemServices(last.Error) {
			set[s] = true
		}
	}
	vbpl, _, err := m.runs.Latest(ctx, types.LegalSyncWorkerVBPL)
	if err != nil {
		return nil, err
	}
	if vbpl != nil {
		rebuilt, err := m.vbplRebuiltRevision(ctx, vbpl.StartedAt)
		if err != nil {
			return nil, err
		}
		if max(legalRunInt(vbpl, "importer_revision"), rebuilt) < legalcatalog.ImporterRevision {
			set["vbpl-sync"] = true
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}

// imageCheckProblemServices reads the services of a failed image check's
// lines ("vbpl-sync      stale      image …, repo … (WeKnora-vbpl-sync)").
func imageCheckProblemServices(errText string) []string {
	var out []string
	for _, line := range strings.Split(errText, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !ImageRebuildServices[f[0]] {
			continue
		}
		if f[1] == "stale" || f[1] == "unstamped" {
			out = append(out, f[0])
		}
	}
	return out
}

// vbplRebuiltRevision is the importer revision of the newest successful
// vbpl-sync rebuild finished after since (0 when none): the image the next
// run will start with, so the alert stops before that run. Manual sync runs
// (same table) built nothing and never count.
func (m *LegalSyncMonitor) vbplRebuiltRevision(ctx context.Context, since time.Time) (int, error) {
	var jobs []types.ImageRebuildJob
	if err := m.db.WithContext(ctx).
		Where("kind = ? AND status = ? AND finished_at > ?", types.ImageRebuildKindRebuild, types.ImageRebuildOK, since).
		Order("finished_at DESC").Limit(20).Find(&jobs).Error; err != nil {
		return 0, err
	}
	for _, j := range jobs {
		for _, s := range strings.Split(j.Services, ",") {
			if s == "vbpl-sync" {
				return j.ImporterRevision, nil
			}
		}
	}
	return 0, nil
}

// ImageRebuildBlocked says why services cannot be recreated now ("" when
// they can): a tracked sync of one of them is running.
func (m *LegalSyncMonitor) ImageRebuildBlocked(ctx context.Context, services []string) (string, error) {
	for _, s := range services {
		run, err := m.liveSyncRun(ctx, s)
		if err != nil {
			return "", err
		}
		if run != nil {
			return fmt.Sprintf("%s đang chạy đồng bộ (bắt đầu %s): dựng lại sẽ dừng lượt đó. Hãy bấm lại khi đồng bộ xong.",
				s, formatDateTimeVN(run.StartedAt)), nil
		}
	}
	return "", nil
}

// liveSyncRun is the running, alive run of a sync service's worker (nil
// when none, or when service runs no tracked sync): a silent run is dead
// and gets closed, so it does not count.
func (m *LegalSyncMonitor) liveSyncRun(ctx context.Context, service string) (*types.LegalSyncRun, error) {
	worker, ok := imageRebuildWorkers[service]
	if !ok {
		return nil, nil
	}
	last, _, err := m.runs.Latest(ctx, worker)
	if err != nil || last == nil || last.Status != types.LegalSyncRunning {
		return nil, err
	}
	beat := last.StartedAt
	if last.HeartbeatAt != nil && last.HeartbeatAt.After(beat) {
		beat = *last.HeartbeatAt
	}
	if m.now().Sub(beat) < legalSyncSilentAfter {
		return last, nil
	}
	return nil, nil
}

// ActiveImageRebuild is the job pending or running, nil when none. Jobs
// nobody claimed or that died are closed as failed first.
func (m *LegalSyncMonitor) ActiveImageRebuild(ctx context.Context) (*types.ImageRebuildJob, error) {
	m.expireImageRebuilds(ctx)
	var jobs []types.ImageRebuildJob
	if err := m.db.WithContext(ctx).
		Where("status IN ?", []string{types.ImageRebuildPending, types.ImageRebuildRunning}).
		Order("id").Limit(1).Find(&jobs).Error; err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	return &jobs[0], nil
}

// imageRebuildRunnerVI names what the runner does for a job of kind, for
// the texts of jobs closed without its report.
func imageRebuildRunnerVI(kind string) string {
	if kind == types.ImageRebuildKindSyncRun {
		return "trình chạy đồng bộ"
	}
	return "trình dựng"
}

func (m *LegalSyncMonitor) expireImageRebuilds(ctx context.Context) {
	now := m.now()
	for _, x := range []struct {
		status, column string
		why            func(kind string) string
		after          time.Duration
	}{
		{types.ImageRebuildPending, "created_at", func(string) string {
			return "máy chủ không nhận việc trong 30 phút (chưa cài scripts/image-rebuild-runner.sh?)"
		}, imageRebuildPendingFor},
		{types.ImageRebuildRunning, "started_at", func(kind string) string {
			return "quá 3 giờ không báo kết quả (" + imageRebuildRunnerVI(kind) + " bị dừng?)"
		}, imageRebuildRunningFor},
	} {
		var jobs []types.ImageRebuildJob
		if err := m.db.WithContext(ctx).Where("status = ? AND "+x.column+" < ?", x.status, now.Add(-x.after)).
			Find(&jobs).Error; err != nil {
			logger.Warnf(ctx, "[ImageRebuild] reading stuck jobs: %v", err)
			return
		}
		for _, j := range jobs {
			why := x.why(j.Kind)
			res := m.db.WithContext(ctx).Model(&types.ImageRebuildJob{}).Where("id = ? AND status = ?", j.ID, x.status).
				Updates(map[string]any{"status": types.ImageRebuildFailed, "finished_at": now, "log": why})
			if res.Error != nil || res.RowsAffected == 0 {
				continue
			}
			j.Status, j.FinishedAt, j.Log = types.ImageRebuildFailed, &now, why
			logger.Warnf(ctx, "[ImageRebuild] job %d closed: %s", j.ID, why)
			m.imageRebuildChanged(ctx, j)
		}
	}
}

// closeOrphanedImageRebuilds closes the running jobs a claim finds: their
// runner died (killed, host rebooted, the claim answer lost), else it would
// hold its lock and not claim.
func (m *LegalSyncMonitor) closeOrphanedImageRebuilds(ctx context.Context) {
	now := m.now()
	var jobs []types.ImageRebuildJob
	if err := m.db.WithContext(ctx).Where("status = ? AND started_at < ?", types.ImageRebuildRunning,
		now.Add(-imageRebuildClaimGrace)).Find(&jobs).Error; err != nil {
		logger.Warnf(ctx, "[ImageRebuild] reading orphaned jobs: %v", err)
		return
	}
	for _, j := range jobs {
		why := imageRebuildRunnerVI(j.Kind) + " bị dừng giữa chừng (máy chủ khởi động lại hoặc tiến trình bị dừng)"
		res := m.db.WithContext(ctx).Model(&types.ImageRebuildJob{}).Where("id = ? AND status = ?", j.ID, types.ImageRebuildRunning).
			Updates(map[string]any{"status": types.ImageRebuildFailed, "finished_at": now, "log": why})
		if res.Error != nil || res.RowsAffected == 0 {
			continue
		}
		j.Status, j.FinishedAt, j.Log = types.ImageRebuildFailed, &now, why
		logger.Warnf(ctx, "[ImageRebuild] job %d closed: %s", j.ID, why)
		m.imageRebuildChanged(ctx, j)
	}
}

// RequestImageRebuild queues a rebuild of services (known services only)
// for userID; one job at a time (ErrImageRebuildBusy).
func (m *LegalSyncMonitor) RequestImageRebuild(ctx context.Context, services []string, userID, via string,
	chatID, messageID int64,
) (*types.ImageRebuildJob, error) {
	if len(services) == 0 {
		return nil, ErrImageRebuildNothing
	}
	for _, s := range services {
		if !ImageRebuildServices[s] {
			return nil, fmt.Errorf("%w: unknown service %q", ErrImageRebuildInput, s)
		}
	}
	return m.queueImageRebuild(ctx, &types.ImageRebuildJob{
		Kind: types.ImageRebuildKindRebuild, Services: strings.Join(services, ","),
		RequestedBy: userID, RequestedVia: via, TelegramChatID: chatID, TelegramMessageID: messageID,
	})
}

// queueImageRebuild stores job (either kind) as pending; one job at a time
// (ErrImageRebuildBusy with the active job).
func (m *LegalSyncMonitor) queueImageRebuild(ctx context.Context, job *types.ImageRebuildJob) (*types.ImageRebuildJob, error) {
	active, err := m.ActiveImageRebuild(ctx)
	if err != nil {
		return nil, err
	}
	if active != nil {
		return active, ErrImageRebuildBusy
	}
	job.Status, job.CreatedAt = types.ImageRebuildPending, m.now()
	if err := m.db.WithContext(ctx).Create(job).Error; err != nil {
		// the partial unique index: a press at the same moment won
		if active, _ := m.ActiveImageRebuild(ctx); active != nil {
			return active, ErrImageRebuildBusy
		}
		return nil, err
	}
	logger.Infof(ctx, "[ImageRebuild] %s job %d queued by %s via %s: %s", job.Kind, job.ID, job.RequestedBy,
		job.RequestedVia, job.Services)
	return job, nil
}

// ClaimImageRebuild hands the oldest pending job (either kind: the runner
// branches on Kind) to the runner (running), nil when there is none.
func (m *LegalSyncMonitor) ClaimImageRebuild(ctx context.Context) (*types.ImageRebuildJob, error) {
	m.expireImageRebuilds(ctx)
	m.closeOrphanedImageRebuilds(ctx)
	for range 3 {
		var jobs []types.ImageRebuildJob
		if err := m.db.WithContext(ctx).Where("status = ?", types.ImageRebuildPending).
			Order("id").Limit(1).Find(&jobs).Error; err != nil {
			return nil, err
		}
		if len(jobs) == 0 {
			return nil, nil
		}
		j := jobs[0]
		now := m.now()
		res := m.db.WithContext(ctx).Model(&types.ImageRebuildJob{}).
			Where("id = ? AND status = ?", j.ID, types.ImageRebuildPending).
			Updates(map[string]any{"status": types.ImageRebuildRunning, "started_at": now})
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			continue // another runner took it
		}
		j.Status, j.StartedAt = types.ImageRebuildRunning, &now
		logger.Infof(ctx, "[ImageRebuild] %s job %d claimed: %s", j.Kind, j.ID, j.Services)
		m.imageRebuildChanged(ctx, j)
		return &j, nil
	}
	return nil, nil
}

// FinishImageRebuild records the runner's result of a running job (either
// kind; a sync run keeps no commit or importer revision: it built nothing).
func (m *LegalSyncMonitor) FinishImageRebuild(ctx context.Context, id int64, status, commit string,
	importerRevision int, log string,
) (*types.ImageRebuildJob, error) {
	if status != types.ImageRebuildOK && status != types.ImageRebuildFailed {
		return nil, fmt.Errorf("%w: status must be ok or failed", ErrImageRebuildInput)
	}
	commit = strings.TrimSpace(commit)
	if !imageRebuildCommitRe.MatchString(commit) {
		return nil, fmt.Errorf("%w: commit must be a git hash", ErrImageRebuildInput)
	}
	if importerRevision < 0 || importerRevision > 1_000_000 {
		return nil, fmt.Errorf("%w: importer_revision out of range", ErrImageRebuildInput)
	}
	log = strings.ToValidUTF8(log, "")
	if len(log) > imageRebuildLogMax {
		log = log[len(log)-imageRebuildLogMax:]
		log = strings.ToValidUTF8(log, "")
	}
	var job types.ImageRebuildJob
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND status = ?", id, types.ImageRebuildRunning).Take(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrImageRebuildJob
			}
			return err
		}
		if job.Kind == types.ImageRebuildKindSyncRun {
			commit, importerRevision = "", 0
		}
		now := m.now()
		job.Status, job.FinishedAt, job.Commit, job.ImporterRevision, job.Log = status, &now, commit, importerRevision, log
		return tx.Model(&types.ImageRebuildJob{}).Where("id = ?", id).Updates(map[string]any{
			"status": status, "finished_at": now, "source_commit": commit,
			"importer_revision": importerRevision, "log": log,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	logger.Infof(ctx, "[ImageRebuild] %s job %d %s (commit %s)", job.Kind, job.ID, status, commit)
	m.imageRebuildChanged(ctx, job)
	return &job, nil
}
