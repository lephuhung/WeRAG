package types

import "time"

// Image rebuild jobs: a SuperAdmin presses "Dựng lại" on the Telegram alert
// of a stale image (legal_sync_alert: the host's image check failed, or the
// vbpl-sync image runs an older importer). The backend has no Docker, so it
// only queues the job; the host's runner (scripts/image-rebuild-runner.sh,
// cron every minute) claims it, builds the images from a clean checkout of
// HEAD, recreates their containers and reports the result.
//
// The same table carries manual sync runs (kind sync_run): after a failed
// or stale vbpl.vn / Đảng sync the SuperAdmin presses "Chạy lại đồng bộ"
// and the runner runs that container's sync.sh once. Sharing the table
// shares its one-active-job index, so a rebuild (which recreates the sync
// containers) and a manual run never overlap.
const (
	ImageRebuildPending = "pending"
	ImageRebuildRunning = "running"
	ImageRebuildOK      = "ok"
	ImageRebuildFailed  = "failed"
)

// Job kinds: a rebuild of images, or one manual run of a sync container.
const (
	ImageRebuildKindRebuild = "rebuild"
	ImageRebuildKindSyncRun = "sync_run"
)

// ImageRebuildJob is one rebuild request (Kind rebuild) or manual sync run
// (Kind sync_run). Services is a comma list of compose services
// (scripts/image-sources.sh); a sync run names exactly one sync service. TelegramChatID /
// TelegramMessageID: the question the press answered, where the progress
// and the result are told. Log is the tail of the runner's output; Detail
// what the runner learned (commit, importer_revision of the built source;
// empty / 0 for a sync run).
type ImageRebuildJob struct {
	ID                int64      `json:"id"                  gorm:"primaryKey;autoIncrement"`
	Kind              string     `json:"kind"                gorm:"type:varchar(16);not null;default:'rebuild'"`
	Services          string     `json:"services"            gorm:"type:varchar(255);not null"`
	Status            string     `json:"status"              gorm:"type:varchar(16);not null;default:'pending';index"`
	RequestedBy       string     `json:"requested_by"        gorm:"type:varchar(36);not null;default:''"`
	RequestedVia      string     `json:"requested_via"       gorm:"type:varchar(16);not null;default:''"`
	TelegramChatID    int64      `json:"telegram_chat_id"    gorm:"not null;default:0"`
	TelegramMessageID int64      `json:"telegram_message_id" gorm:"not null;default:0"`
	CreatedAt         time.Time  `json:"created_at"`
	StartedAt         *time.Time `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at"`
	Commit            string     `json:"commit"              gorm:"column:source_commit;type:varchar(40);not null;default:''"`
	ImporterRevision  int        `json:"importer_revision"   gorm:"not null;default:0"`
	Log               string     `json:"log"                 gorm:"type:text;not null;default:''"`
}

// TableName is the table of ImageRebuildJob.
func (ImageRebuildJob) TableName() string { return "image_rebuild_jobs" }
