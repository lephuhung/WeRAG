package types

import (
	"strings"
	"time"
)

// UserNotification is an in-app notice for one person (migration 000196),
// shown by the web app and the Word add-in while the person is online:
// a toast once (SeenAt), then in the bell list until read (ReadAt).
//
// Notifications belong to the account, not to an organization: the person
// sees all of theirs whichever organization (or the public portal) they
// are in; TenantID only records where the event happened. Producers insert
// with a DedupeKey so a repeated run never notifies twice.
type UserNotification struct {
	ID       string `json:"id"        gorm:"type:varchar(36);primaryKey"`
	TenantID uint64 `json:"tenant_id" gorm:"not null;default:0"`
	UserID   string `json:"-"         gorm:"type:varchar(36);not null;index:idx_user_notifications_user_read,priority:1"`
	Kind     string `json:"kind"      gorm:"type:varchar(64);not null"`
	Title    string `json:"title"     gorm:"type:text;not null;default:''"`
	Body     string `json:"body"      gorm:"type:text;not null;default:''"`
	// Link is an app-relative path ("/platform/chat/<id>"), "" for none.
	Link      string     `json:"link"       gorm:"type:varchar(1024);not null;default:''"`
	Payload   JSON       `json:"payload"    gorm:"type:jsonb"`
	DedupeKey string     `json:"-"          gorm:"type:varchar(200);not null;uniqueIndex"`
	CreatedAt time.Time  `json:"created_at"`
	SeenAt    *time.Time `json:"seen_at"`
	ReadAt    *time.Time `json:"read_at"    gorm:"index:idx_user_notifications_user_read,priority:2"`
	// ExpiresAt: after it the notice leaves the list and the unread count
	// (migration 000218); nil never expires.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// TableName returns the table name.
func (UserNotification) TableName() string { return "user_notifications" }

// Kinds of UserNotification.
const (
	// UserNotificationLegalRequestAdded: a legal document the person asked
	// for was added (payload: UserNotificationLegalRequestPayload).
	UserNotificationLegalRequestAdded = "legal_request_added"
	// UserNotificationAbbreviationPending: new abbreviation suggestions wait
	// for a SuperAdmin's review (payload:
	// UserNotificationAbbreviationPendingPayload). A digest: each SuperAdmin
	// has at most one unread notice of this kind, updated by every new
	// suggestion (UserNotificationOpenKey).
	UserNotificationAbbreviationPending = "abbreviation_pending"

	// SuperAdmin review-queue digests (payload:
	// UserNotificationQueuePayload), one open digest per SuperAdmin and
	// kind like abbreviation_pending, closed for everyone once the queue
	// is empty.

	// UserNotificationPaymentOrderPending: new payment orders wait for
	// their transfer / a SuperAdmin's confirmation (items: order code,
	// plan, amount, organization).
	UserNotificationPaymentOrderPending = "payment_order_pending"
	// UserNotificationLegalRequestPending: people asked in chat for legal
	// documents the system lacks (items: số hiệu, title, request count).
	UserNotificationLegalRequestPending = "legal_request_pending"
	// UserNotificationLegalDraftReady: OCR drafts of scanned legal
	// documents are ready for review (items: số hiệu, title).
	UserNotificationLegalDraftReady = "legal_draft_ready"
	// UserNotificationLegalLinkPending: amendment links a legal feed pushed
	// wait for review (items: the pushed document, its pending links).
	UserNotificationLegalLinkPending = "legal_link_pending"
	// UserNotificationLegalIdentityPending: documents of the public legal
	// KBs wait for their identity review (items: số hiệu or file title).
	UserNotificationLegalIdentityPending = "legal_identity_pending"

	// UserNotificationBackupAlert: backup jobs failed, are overdue or
	// left no readable status (payload: UserNotificationBackupAlertPayload).
	// One open digest per SuperAdmin like the queues above, closed for
	// everyone once every job is healthy again.
	UserNotificationBackupAlert = "backup_alert"
	// UserNotificationLegalSyncAlert: the legal data workers (nightly
	// vbpl.vn sync, Party documents sync, auto-ingest, expired retention) failed, are overdue or
	// stopped (payload: UserNotificationLegalSyncAlertPayload). One open
	// digest per SuperAdmin like backup_alert, closed for everyone once
	// every worker is healthy again.
	UserNotificationLegalSyncAlert = "legal_sync_alert"
	// UserNotificationLegalSyncNightly: the result of one nightly vbpl.vn
	// sync, told to every SuperAdmin once per run whatever it brought
	// (payload: UserNotificationLegalSyncNightlyPayload): the documents new
	// in the catalogue, what went to the queues, the step a failed run
	// stopped at. Not a digest: one notice per run (DedupeKey
	// legal_sync_nightly:<run id>:<user id>).
	UserNotificationLegalSyncNightly = "legal_sync_nightly"

	// UserNotificationSearchIndexAlert: the BM25 index behind keyword
	// retrieval has fragmented past its segment threshold and wants a
	// REINDEX (payload: UserNotificationSearchIndexAlertPayload). One open
	// digest per SuperAdmin like backup_alert, closed for everyone once the
	// index is back under the threshold. It exists because the cost
	// fragmentation adds is fixed per query rather than proportional to the
	// rows matched, so nothing about a slow search points at it — the last
	// time, the index reached 187 segments unnoticed.
	UserNotificationSearchIndexAlert = "search_index_alert"

	// UserNotificationOrgInvitation: an organization invited the person;
	// joining needs their answer on the invitations page (payload:
	// UserNotificationOrgInvitationPayload).
	UserNotificationOrgInvitation = "org_invitation"
	// UserNotificationOrgInvitationAnswered: the person an organization
	// invited accepted or declined; sent to whoever invited them (payload:
	// UserNotificationOrgInvitationPayload with Accepted set).
	UserNotificationOrgInvitationAnswered = "org_invitation_answered"
	// UserNotificationOrgAdminAssigned: a SuperAdmin made the person the
	// admin of an organization (no answer needed; payload:
	// UserNotificationOrgInvitationPayload without an invitation id).
	UserNotificationOrgAdminAssigned = "org_admin_assigned"

	// UserNotificationPackageExpiring: a package the person can renew (their
	// own, or their Tổ chức's as its admin) ends soon — 14, 7 and 1 day(s)
	// before its last usable day, like the email reminders (payload:
	// UserNotificationPackageExpiryPayload).
	UserNotificationPackageExpiring = "package_expiring"
	// UserNotificationPackageExpired: that package ended without a renewal;
	// chat is refused until it is renewed (same payload).
	UserNotificationPackageExpired = "package_expired"
)

// UserNotificationPackageExpiryPayload is the payload of package_expiring
// and package_expired. DaysLeft counts today and the last usable day (the
// web banner's count) when the notice was written, 0 once ended — the web
// recounts from EndsAt when it shows the notice; OrgName is set for a Tổ
// chức package.
type UserNotificationPackageExpiryPayload struct {
	SubscriptionID string    `json:"subscription_id"`
	PlanID         string    `json:"plan_id"`
	PlanName       string    `json:"plan_name"`
	ScopeType      string    `json:"scope_type"`
	OrgName        string    `json:"org_name,omitempty"`
	EndsAt         time.Time `json:"ends_at"`
	DaysLeft       int       `json:"days_left"`
}

// OrgNoticeTTL is how long the organization notices last (invitation,
// answer, admin assignment): 3 days.
const OrgNoticeTTL = 3 * 24 * time.Hour

// OrgInvitationTTL is how long a per-person invitation stays open: as long
// as its notice. Share links keep their own lifetime.
const OrgInvitationTTL = OrgNoticeTTL

// OrgInvitationsPath is the web page where a person answers the invitations
// of organizations (frontend-next app/platform/(app)/invitations).
const OrgInvitationsPath = "/platform/invitations"

// OrgMembersPath is the members page of the selected organization (the
// settings deep link of frontend-next), where an inviter sees the answer.
const OrgMembersPath = "/platform/system/workspace/members"

// UserNotificationOrgInvitationPayload is the payload of org_invitation and
// org_invitation_answered.
type UserNotificationOrgInvitationPayload struct {
	InvitationID uint64     `json:"invitation_id"`
	TenantID     uint64     `json:"tenant_id"`
	TenantName   string     `json:"tenant_name,omitempty"`
	Role         TenantRole `json:"role"`
	// InviteeName names the invited person (org_invitation_answered only).
	InviteeName string `json:"invitee_name,omitempty"`
	// Accepted: the answer (org_invitation_answered only).
	Accepted *bool `json:"accepted,omitempty"`
}

// UserNotificationSearchIndexAlertPayload is the payload of a
// search_index_alert digest. Signature names the index rather than its
// segment count, so a count that keeps creeping up does not re-toast the
// same incident; the digest is rewritten a day after it was read, like the
// other incident alerts, and ResolvedAt as in backup_alert.
type UserNotificationSearchIndexAlertPayload struct {
	Index       string `json:"index"`
	Segments    int    `json:"segments"`
	Threshold   int    `json:"threshold"`
	DeletedDocs int64  `json:"deleted_docs"`
	Signature   string `json:"signature"`
	// ResolvedAt: a later check found the index back under the threshold.
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// UserNotificationLegalSyncNightlyPayload is the payload of a
// legal_sync_nightly notice: the run (LegalSyncNightly) and the new
// documents it names (at most a few, NewDocuments counts them all).
type UserNotificationLegalSyncNightlyPayload struct {
	LegalSyncNightly
}

// UserNotificationLegalSyncAlertPayload is the payload of a
// legal_sync_alert digest: the workers with a problem, in monitor order.
// Signature names the set of (worker, problem) pairs, so an unchanged
// incident is not toasted again; ResolvedAt as in backup_alert.
type UserNotificationLegalSyncAlertPayload struct {
	Count      int                               `json:"count"`
	Workers    []UserNotificationLegalSyncWorker `json:"workers"`
	Signature  string                            `json:"signature"`
	ResolvedAt *time.Time                        `json:"resolved_at,omitempty"`
}

// UserNotificationLegalSyncWorker is one worker a legal_sync_alert names.
// Worker is a LegalSyncWorker* name; Problem the reason
// (last_failed, stale, running_long, heartbeat_stale, no_heartbeat,
// tick_error); Step the sync step a failed or long run was at; At the
// start of that run (or the backend worker's last pass); LastOKAt its
// last successful run when known; Note the error's tail; Hours the
// threshold behind running_long and stale (each sync has its own: its
// schedule), 0 for the other problems.
type UserNotificationLegalSyncWorker struct {
	Worker   string     `json:"worker"`
	Problem  string     `json:"problem"`
	Step     string     `json:"step,omitempty"`
	At       *time.Time `json:"at,omitempty"`
	LastOKAt *time.Time `json:"last_ok_at,omitempty"`
	Note     string     `json:"note,omitempty"`
	Hours    int        `json:"hours,omitempty"`
	// ImporterRevision / SourceRevision: of an image_stale problem, the
	// importer revision the image runs (0: not recorded) and the source's.
	ImporterRevision int `json:"importer_revision,omitempty"`
	SourceRevision   int `json:"source_revision,omitempty"`
}

// UserNotificationBackupAlertPayload is the payload of a backup_alert
// digest: the jobs with a problem, in job order. Signature names the set
// of (job, problem) pairs, so an unchanged incident is not toasted again.
type UserNotificationBackupAlertPayload struct {
	Count     int                         `json:"count"`
	Jobs      []UserNotificationBackupJob `json:"jobs"`
	Signature string                      `json:"signature"`
	// ResolvedAt: a later check found every job healthy (the incident
	// ended); set on the person's latest alert, read or not, so a restart
	// still tells a recurrence from the same incident.
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// Problems of a UserNotificationBackupJob.
const (
	BackupProblemFailed     = "failed"     // the last run ended with ok=false
	BackupProblemStale      = "stale"      // the last run is older than the job's limit
	BackupProblemMissing    = "missing"    // no status file on the backup storage
	BackupProblemUnreadable = "unreadable" // the status file could not be read or parsed
)

// UserNotificationBackupJob is one job a backup_alert names. FinishedAt is
// its last run (nil: none known), LastOKAt its last successful run when
// known; Note the error or note of that run, or the read error.
type UserNotificationBackupJob struct {
	Job        string     `json:"job"`
	Problem    string     `json:"problem"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	LastOKAt   *time.Time `json:"last_ok_at,omitempty"`
	Note       string     `json:"note,omitempty"`
}

// UserNotificationQueueMaxItems caps the newest items a review-queue
// digest names; Count says how many arrived.
const UserNotificationQueueMaxItems = 5

// UserNotificationQueuePayload is the payload of a review-queue digest:
// how many items arrived since the person last read it, and the newest of
// them first.
type UserNotificationQueuePayload struct {
	Count int                         `json:"count"`
	Items []UserNotificationQueueItem `json:"items"`
}

// UserNotificationQueueItem is one item a review-queue digest names. Ref
// is the order code or the số hiệu (a file title when none is known); the
// other fields are set by the queues that have them.
type UserNotificationQueueItem struct {
	Ref   string `json:"ref"`
	Title string `json:"title,omitempty"`
	// Count: the requests of a legal document request, the pending links
	// of a pushed document.
	Count     int    `json:"count,omitempty"`
	Plan      string `json:"plan,omitempty"`
	AmountVND int64  `json:"amount_vnd,omitempty"`
	Org       string `json:"org,omitempty"`
	// Untitled: an item without số hiệu or title (Ref empty); clients name
	// it "untitled document" in the reader's language.
	Untitled bool `json:"untitled,omitempty"`
}

// UserNotificationAbbreviationPendingMaxItems caps the newest suggestions an
// abbreviation_pending digest names; Count says how many there are.
const UserNotificationAbbreviationPendingMaxItems = 5

// UserNotificationAbbreviationPendingPayload is the payload of a
// UserNotificationAbbreviationPending digest: how many suggestions arrived
// since the person last read it, and the newest of them first.
type UserNotificationAbbreviationPendingPayload struct {
	Count int                                `json:"count"`
	Items []UserNotificationAbbreviationItem `json:"items"`
}

// UserNotificationAbbreviationItem is one suggestion named by the digest.
type UserNotificationAbbreviationItem struct {
	ShortForm  string `json:"short_form"`
	FullForm   string `json:"full_form"`
	ProperName bool   `json:"proper_name,omitempty"`
}

// userNotificationOpenSuffix ends the dedupe key of an open digest: the one
// unread notice of a kind a producer keeps updating for a person. Reading
// it (or the producer closing it) rotates the key to
// "<key>:read:<id>", freeing it for the next digest; the unique index on
// dedupe_key thus allows one open digest per key without a partial index.
const userNotificationOpenSuffix = ":open"

// UserNotificationOpenKey is the dedupe key of the open digest of kind for
// userID.
func UserNotificationOpenKey(kind, userID string) string {
	return kind + ":" + userID + userNotificationOpenSuffix
}

// IsUserNotificationOpenKey reports whether key is an open digest key.
func IsUserNotificationOpenKey(key string) bool {
	return strings.HasSuffix(key, userNotificationOpenSuffix)
}

// UserNotificationRotateOpenKeySQL is the SQL value of dedupe_key once a
// row is read: an open digest key becomes "<key>:read:<id>" (unique, as the
// id is), any other key is kept. Portable to Postgres and SQLite.
const UserNotificationRotateOpenKeySQL = "CASE WHEN dedupe_key LIKE '%" + userNotificationOpenSuffix +
	"' THEN dedupe_key || ':read:' || id ELSE dedupe_key END"

// UserNotificationLegalRequestPayload is the payload of a
// UserNotificationLegalRequestAdded notice. WordFileID is the Word file the
// conversation is bound to (the add-in opens the conversation only from
// that file), "" for a web conversation.
type UserNotificationLegalRequestPayload struct {
	RequestID      string `json:"request_id"`
	DocumentNumber string `json:"document_number"`
	Title          string `json:"title"`
	SessionID      string `json:"session_id"`
	Channel        string `json:"channel"`
	WordFileID     string `json:"word_file_id,omitempty"`
}

// UserNotificationListMax caps one page of the notification list.
const UserNotificationListMax = 100

// UserNotificationLinkPrefix starts every notification link: a page of the
// app (frontend-next /platform/…), never another site.
const UserNotificationLinkPrefix = "/platform/"

// UserNotificationRetention: read notifications older than this are purged.
const UserNotificationRetention = 90 * 24 * time.Hour

// ValidUserNotificationLink reports whether link is "" or an app-relative
// path under UserNotificationLinkPrefix with no control characters, no
// "//" and no backslash (which browsers may read as another host).
func ValidUserNotificationLink(link string) bool {
	if link == "" {
		return true
	}
	if !strings.HasPrefix(link, UserNotificationLinkPrefix) || strings.Contains(link, "//") || strings.Contains(link, "\\") {
		return false
	}
	for _, r := range link {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
