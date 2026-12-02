package types

import "time"

// Image rebuild jobs: a SuperAdmin presses "Dựng lại" on the Telegram alert
// of a stale image (legal_sync_alert: the host's image check failed, or the
// vbpl-sync image runs an older importer). The backend has no Docker, so it
// only queues the job; the host's runner (scripts/image-rebuild-runner.sh,
// cron every minute) claims it, builds the images from a clean checkout of
// HEAD, recreates their containers and reports the result.
const (
	ImageRebuildPending = "pending"
	ImageRebuildRunning = "running"
	ImageRebuildOK      = "ok"
	ImageRebuildFailed  = "failed"
)

// ImageRebuildJob is one rebuild request. Services is a comma list of
// compose services (scripts/image-sources.sh). TelegramChatID /
// TelegramMessageID: the question the press answered, where the progress
// and the result are told. Log is the tail of the runner's output; Detail
// what the runner learned (commit, importer_revision of the built source).
type ImageRebuildJob struct {
	ID                int64      `json:"id"                  gorm:"primaryKey;autoIncrement"`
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
