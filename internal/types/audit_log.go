package types

import (
	"time"
)

// AuditAction names a single audited action class. Action constants are
// dot-namespaced (`<area>.<event>`) so future PRs can plug in their own
// areas (e.g. `kb.shared`, `agent.copied`) without colliding with the
// RBAC events PR 6 ships.
type AuditAction string

const (
	// AuditActionMemberAdded fires when a tenant Owner / Admin adds a
	// new tenant_members row. The actor is the inviter; the target is
	// the invited user.
	AuditActionMemberAdded AuditAction = "rbac.member_added"
	// AuditActionOrderConfirmedTelegram / AuditActionOrderCancelledTelegram
	// fire when a SuperAdmin confirms or cancels a payment order with the
	// buttons of the Telegram alert bot (no web session, no 2FA: the
	// account is the one that linked the presser's own Telegram chat).
	// Details: order_code, total_vnd, telegram_user_id, chat_id.
	AuditActionOrderConfirmedTelegram AuditAction = "billing.order_confirmed_telegram"
	AuditActionOrderCancelledTelegram AuditAction = "billing.order_cancelled_telegram"
	// AuditActionImageRebuildTelegram fires when a SuperAdmin queues an
	// image rebuild with the "Dựng lại image" button of a Telegram alert
	// (same guard as the order buttons). Details: job_id, services,
	// telegram_user_id, chat_id.
	AuditActionImageRebuildTelegram AuditAction = "system.image_rebuild_telegram"
	// AuditActionSyncRerunTelegram fires when a SuperAdmin queues a manual
	// run of a failed or stale sync with the "Chạy lại đồng bộ" button of
	// a Telegram alert (same guard). Details: job_id, service,
	// telegram_user_id, chat_id.
	AuditActionSyncRerunTelegram AuditAction = "system.sync_rerun_telegram"
	// AuditActionMemberRemoved fires when an Owner / Admin removes a
	// tenant_members row. Distinct from MemberLeft so an audit reader
	// can tell "kicked out" from "left voluntarily".
	AuditActionMemberRemoved AuditAction = "rbac.member_removed"
	// AuditActionMemberRoleChanged fires for promote/demote operations.
	// The Details payload carries old_role and new_role.
	AuditActionMemberRoleChanged AuditAction = "rbac.member_role_changed"
	// AuditActionMemberLeft fires on POST /tenants/:id/leave — the
	// actor and target are the same user.
	AuditActionMemberLeft AuditAction = "rbac.member_left"
	// AuditActionAccessDenied fires when middleware/rbac.go's
	// RequireRole or RequireOwnershipOrRole rejects a request under
	// EnableRBAC=true. Subject to 1-minute sliding-window dedup so a
	// probing client cannot fill the table.
	AuditActionAccessDenied AuditAction = "rbac.access_denied"
	// AuditActionInvitationSent fires when an Owner issues a new
	// tenant invitation. Actor is the inviter, TargetUserID is the
	// invitee. Note: AuditActionMemberAdded only fires when the
	// invitee actually accepts and the tenant_members row is created.
	AuditActionInvitationSent AuditAction = "rbac.invitation_sent"
	// AuditActionInvitationAccepted fires when the invitee accepts a
	// pending invitation. Actor is the invitee (acting on their own
	// inbox); the matching rbac.member_added is emitted in the same
	// transaction.
	AuditActionInvitationAccepted AuditAction = "rbac.invitation_accepted"
	// AuditActionInvitationDeclined fires when the invitee rejects a
	// pending invitation. Actor and target are the same user.
	AuditActionInvitationDeclined AuditAction = "rbac.invitation_declined"
	// AuditActionInvitationRevoked fires when a tenant Owner cancels
	// a still-pending invitation before the invitee acts. Actor is
	// the Owner; target is the invitee.
	AuditActionInvitationRevoked AuditAction = "rbac.invitation_revoked"
	// AuditActionInvitationExpired fires when the lazy sweep transitions
	// an overdue pending row to expired. Actor is empty (system).
	AuditActionInvitationExpired AuditAction = "rbac.invitation_expired"

	// VectorStore lifecycle actions. Emitted by VectorStoreService.
	// Cover both env-store-derived (__env_*) and DB store create /
	// update / delete paths. Details payload identifies the store_id
	// and the changed key set; secret values (Password, APIKey,
	// connection_config encrypted blob) MUST NOT appear in details.

	// AuditActionVectorStoreCreated fires when a new VectorStore row
	// is committed to the DB (Phase 1 CRUD path). Actor is the tenant
	// user; resource is the VectorStore.
	AuditActionVectorStoreCreated AuditAction = "vector_store.created"
	// AuditActionVectorStoreUpdated fires on UPDATE of any VectorStore
	// mutable field. Details payload carries the changed key set
	// (never the secret values themselves — only the field names).
	AuditActionVectorStoreUpdated AuditAction = "vector_store.updated"
	// AuditActionVectorStoreDeleted fires when a VectorStore is
	// (soft-)deleted. Phase 2's delete guard already prevents deletion
	// of stores with bound KBs; the audit row records the actor and
	// the store_id for forensic traceability.
	AuditActionVectorStoreDeleted AuditAction = "vector_store.deleted"

	// AuditActionSystemSettingChanged fires when a SystemAdmin updates
	// a row in the platform-wide system_settings table via
	// PUT /api/v1/system/admin/settings/:key. Details payload carries
	// {key, value_type, old_value, new_value} — for a Secret registry key
	// (billing.webhook_secret) both values are only "[set]" or "", never
	// the secret itself. Audit rows always have
	// tenant_id=0 because the change is system-scope, not organization-scoped.
	AuditActionSystemSettingChanged AuditAction = "system.setting_changed"

	// AuditActionSystemAdminPromoted fires when a SystemAdmin grants
	// system-administrator privileges to another user via
	// POST /api/v1/system/admin/promote. ActorUserID is the promoter,
	// TargetUserID is the user being promoted. Details payload carries
	// {target_email, target_username, idempotent} — `idempotent=true`
	// means the user was already a system admin and no row was written
	// (we still emit the row so probing the endpoint leaves a trail).
	// TenantID=0 because the change is system-scope.
	AuditActionSystemAdminPromoted AuditAction = "system.admin_promoted"
	// AuditActionSystemAdminRevoked fires when a SystemAdmin removes
	// system-administrator privileges from another user via
	// POST /api/v1/system/admin/revoke. Details payload carries
	// {target_email, target_username, changed} — `changed=false` covers
	// the idempotent path (target was already not an admin) so an audit
	// reader can distinguish a real revoke from a noop attempt.
	// TenantID=0 because the change is system-scope.
	AuditActionSystemAdminRevoked AuditAction = "system.admin_revoked"

	// AuditActionSystemUserPasswordReset fires when a SystemAdmin replaces
	// another user's local password. Details identify the target and record
	// session revocation, but never contain the old or new password.
	AuditActionSystemUserPasswordReset AuditAction = "system.user_password_reset"

	// AuditActionSystemUserCreated fires when a SystemAdmin provisions a
	// new local user via POST /api/v1/system/admin/users/create. Details
	// carry {target_email, target_username, password_generated, idempotent}
	// password_generated=true only on the create path, idempotent=true
	// marks a no-op hit on an already-existing identity.
	// TenantID=0 (system-scope).
	AuditActionSystemUserCreated AuditAction = "system.user_created"
	// AuditActionSystemUserDisabled / Enabled fire when a SuperAdmin locks
	// or unlocks an account via PUT /api/v1/system/admin/users/:id/active.
	// Details carry {target_email, target_username, reason, changed};
	// a lock also records sessions_revoked=true. TenantID=0.
	AuditActionSystemUserDisabled AuditAction = "system.user_disabled"
	AuditActionSystemUserEnabled  AuditAction = "system.user_enabled"
	// AuditActionSystemUserLockRefused (outcome denied) records a refused
	// lock/unlock: self-lock, last active SuperAdmin, or an actor no longer
	// an active SuperAdmin. Details carry {requested_active, refused_code}.
	AuditActionSystemUserLockRefused AuditAction = "system.user_lock_refused"
	// AuditActionSystemUserEmailVerified fires when a SuperAdmin marks an
	// account's address as confirmed without the activation link.
	AuditActionSystemUserEmailVerified AuditAction = "system.user_email_verified"
	// AuditActionSystemUserVerificationSent fires when a SuperAdmin mails
	// a fresh activation link to an unconfirmed account.
	AuditActionSystemUserVerificationSent AuditAction = "system.user_verification_sent"
	// AuditActionSystemTenantProvisioned fires when a SystemAdmin creates a
	// organization together with its first Tenant Admin. Details carry
	// tenant_id, tenant_name and whether the admin account was created.
	AuditActionSystemTenantProvisioned AuditAction = "system.tenant_provisioned"
	// AuditActionSystemTenantUpdated fires when a SystemAdmin renames a
	// organization or changes its description. Details carry tenant_id and the
	// old/new name.
	AuditActionSystemTenantUpdated AuditAction = "system.tenant_updated"
	// AuditActionSystemTenantMemberAdded / Removed fire when a SystemAdmin
	// changes the membership of an organization it does not belong to.
	AuditActionSystemTenantMemberAdded   AuditAction = "system.tenant_member_added"
	AuditActionSystemTenantMemberRemoved AuditAction = "system.tenant_member_removed"
	AuditActionSystemAPIKeyCreated       AuditAction = "system.api_key_created"
	AuditActionSystemAPIKeyRevoked       AuditAction = "system.api_key_revoked"

	// Runtime queue mutations are privileged SystemAdmin actions. Retrying an
	// archived task can repeat its original side effects; deleting one removes
	// the Redis failure record. Both must leave a platform audit trail.
	AuditActionSystemQueueTaskRetried   AuditAction = "system.queue_task_retried"
	AuditActionSystemQueueTaskDeleted   AuditAction = "system.queue_task_deleted"
	AuditActionSystemQueueTaskRunNow    AuditAction = "system.queue_task_run_now"
	AuditActionSystemQueueTaskCancelled AuditAction = "system.queue_task_cancelled"
	// AuditActionSystemQueueArchivedPurged fires when an operator clears every
	// archived (finally-failed) task in one queue in a single action. The
	// detail payload records the queue and how many records were removed.
	AuditActionSystemQueueArchivedPurged AuditAction = "system.queue_archived_purged"

	// Model lifecycle actions. Emitted by modelService on every catalog
	// mutation. Model config is platform-owned (SystemAdmin / platform keys
	// only), but the row is recorded against the model's tenant so organization
	// audit feeds still show what changed in their catalog; built-in models
	// (shared catalog) log to tenant_id=0 — the system feed. Details carry
	// {model_id, name, type, is_builtin} and, for credential events, only
	// the field names touched — never the secret values.
	AuditActionModelCreated            AuditAction = "model.created"
	AuditActionModelUpdated            AuditAction = "model.updated"
	AuditActionModelDeleted            AuditAction = "model.deleted"
	AuditActionModelCredentialsUpdated AuditAction = "model.credentials_updated"
	AuditActionModelCredentialsCleared AuditAction = "model.credentials_cleared"

	// Knowledge-base activity actions. These rows use scope_type=knowledge_base
	// and scope_id=<kb id>; TargetType/TargetID identify the concrete child
	// resource when the operation is about a document, tag, data source, or share.
	AuditActionKBCreated AuditAction = "kb.created"
	AuditActionKBUpdated AuditAction = "kb.updated"
	AuditActionKBDeleted AuditAction = "kb.deleted"
	// KB access-grant lifecycle actions (tenant-to-tenant read grants,
	// replacing the removed Organization share model).
	AuditActionKBAccessRequested AuditAction = "kb.access_requested"
	AuditActionKBAccessApproved  AuditAction = "kb.access_approved"
	AuditActionKBAccessRejected  AuditAction = "kb.access_rejected"
	AuditActionKBAccessRevoked   AuditAction = "kb.access_revoked"
	// KB invitation lifecycle actions (recipient-bound read invitations).
	AuditActionKBInviteIssued   AuditAction = "kb.invite_issued"
	AuditActionKBInviteAccepted AuditAction = "kb.invite_accepted"
	AuditActionKBInviteRevoked  AuditAction = "kb.invite_revoked"
	AuditActionKBDuplicated     AuditAction = "kb.duplicated"
	// AuditActionKBScopeChanged records a platform owner/scope transition
	// (tenant↔public): details carry actor, old/new owner_tenant_id and
	// visibility, the target tenant when present, the KB ID, and outcome.
	AuditActionKBScopeChanged AuditAction = "kb.scope_changed"
	// AuditActionKBOwnerTransferred records a SuperAdmin owner transfer
	// (POST /knowledge-bases/:id/transfer-owner): details carry the old and
	// new owner tenant, old/new visibility and the revoked share counts.
	AuditActionKBOwnerTransferred AuditAction = "kb.owner_transferred"
	AuditActionKBCloneStarted     AuditAction = "kb.clone_started"
	AuditActionKBCloneCompleted   AuditAction = "kb.clone_completed"
	AuditActionKBCloneFailed      AuditAction = "kb.clone_failed"

	AuditActionKnowledgeCreated        AuditAction = "knowledge.created"
	AuditActionKnowledgeUpdated        AuditAction = "knowledge.updated"
	AuditActionKnowledgeDeleted        AuditAction = "knowledge.deleted"
	AuditActionKnowledgeBatchDeleted   AuditAction = "knowledge.batch_deleted"
	AuditActionKnowledgeReparseStarted AuditAction = "knowledge.reparse_started"
	AuditActionKnowledgeParseCanceled  AuditAction = "knowledge.parse_canceled"
	AuditActionKnowledgeMoveStarted    AuditAction = "knowledge.move_started"
	AuditActionKnowledgeMoveCompleted  AuditAction = "knowledge.move_completed"
	AuditActionKnowledgeMoveFailed     AuditAction = "knowledge.move_failed"

	AuditActionTagCreated AuditAction = "tag.created"
	AuditActionTagUpdated AuditAction = "tag.updated"
	AuditActionTagDeleted AuditAction = "tag.deleted"

	AuditActionWikiContentChanged AuditAction = "wiki.content_changed"

	AuditActionFAQImportStarted   AuditAction = "faq.import_started"
	AuditActionFAQImportCompleted AuditAction = "faq.import_completed"
	AuditActionFAQImportFailed    AuditAction = "faq.import_failed"

	// Attachment actions. attachment.parse_failed is emitted by the
	// temporary-document worker when parsing reaches a terminal failure;
	// chat.attachment_unavailable is emitted when a QA turn proceeds while
	// one or more referenced attachments could not provide usable content
	// to the model. Both exist so an unreadable attachment leaves a durable
	// trail instead of only appearing in the chat timeline.
	AuditActionAttachmentParseFailed     AuditAction = "attachment.parse_failed"
	AuditActionChatAttachmentUnavailable AuditAction = "chat.attachment_unavailable"
)

// AuditOutcome separates asynchronous acceptance from terminal business
// results and middleware-level rejections. The UI can therefore avoid
// presenting a queued operation as already completed.
type AuditOutcome string

const (
	AuditOutcomeSuccess AuditOutcome = "success"
	// Accepted means the durable request was created and asynchronous work was
	// submitted, but the background operation has not reached a terminal state.
	AuditOutcomeAccepted AuditOutcome = "accepted"
	AuditOutcomeDenied   AuditOutcome = "denied"
	AuditOutcomeFailed   AuditOutcome = "failed"
	AuditOutcomePartial  AuditOutcome = "partial"
	AuditOutcomeCanceled AuditOutcome = "canceled"
)

// AuditLog is a single immutable audit event. The schema is intentionally
// generic: PR 6 wires only RBAC events, but TargetType / TargetID /
// Details are set up to absorb KB / agent / datasource events in
// follow-up PRs without another migration. Knowledge-base task events use a
// bounded convention inside Details: task_id, trigger, processing_status,
// source/target ids, aggregate counts, and operation-specific mode/attempt.
//
// Rows are append-only — no UpdatedAt, no soft-delete column. The
// monotonic ID acts as both primary key and pagination cursor (newest-
// first is `WHERE id < AfterID ORDER BY id DESC`).
type AuditLog struct {
	ID            uint64       `json:"id"             gorm:"primaryKey;autoIncrement;index:idx_audit_logs_tenant_scope_desc,priority:4,sort:desc"`
	TenantID      uint64       `json:"tenant_id"      gorm:"not null;index:idx_audit_logs_tenant_id_desc,priority:1;index:idx_audit_logs_tenant_action,priority:1;index:idx_audit_logs_tenant_scope_desc,priority:1"`
	ActorUserID   string       `json:"actor_user_id"  gorm:"type:varchar(36);default:'';index:idx_audit_logs_actor"`
	ActorRole     string       `json:"actor_role"     gorm:"type:varchar(32);default:''"`
	Action        AuditAction  `json:"action"         gorm:"type:varchar(64);not null;index:idx_audit_logs_tenant_action,priority:2"`
	ScopeType     string       `json:"scope_type"     gorm:"type:varchar(32);default:'';index:idx_audit_logs_tenant_scope_desc,priority:2"`
	ScopeID       string       `json:"scope_id"       gorm:"type:varchar(64);default:'';index:idx_audit_logs_tenant_scope_desc,priority:3"`
	TargetType    string       `json:"target_type"    gorm:"type:varchar(32);default:''"`
	TargetID      string       `json:"target_id"      gorm:"type:varchar(64);default:''"`
	TargetUserID  string       `json:"target_user_id" gorm:"type:varchar(36);default:''"`
	RequestPath   string       `json:"request_path"   gorm:"type:varchar(512);default:''"`
	RequestMethod string       `json:"request_method" gorm:"type:varchar(16);default:''"`
	Outcome       AuditOutcome `json:"outcome"        gorm:"type:varchar(16);default:success"`
	Details       JSON         `json:"details"        gorm:"type:jsonb;default:'{}'"`
	CreatedAt     time.Time    `json:"created_at"     gorm:"index:idx_audit_logs_tenant_id_desc,priority:2,sort:desc"`
}

// TableName pins the table name even if a future GORM convention
// pluralisation refactor would otherwise rename it.
func (AuditLog) TableName() string { return "audit_logs" }
