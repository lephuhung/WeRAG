package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hibiken/asynq"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// Refusals of an account deletion.
var (
	// ErrAccountDeleteSystemAdmin: a SuperAdmin must be revoked first, so
	// the platform never loses its last administrator by accident.
	ErrAccountDeleteSystemAdmin = errors.New("a SuperAdmin account cannot be deleted; revoke the SuperAdmin role first")
	// ErrAccountNotFound: no live account with this id.
	ErrAccountNotFound = errors.New("account not found")
	// ErrAccountDeleteOpenRefund: a refund of the person's own package is
	// waiting (requested, or approved with money held for them).
	ErrAccountDeleteOpenRefund = errors.New("đang có yêu cầu hoàn tiền chưa xong")
)

// AccountDeleteOpenRefundError: an organization the person runs alone (it
// would be deleted with the account) has a refund not finished yet. It
// matches ErrAccountDeleteOpenRefund with errors.Is.
type AccountDeleteOpenRefundError struct {
	TenantID   uint64
	TenantName string
}

func (e *AccountDeleteOpenRefundError) Error() string {
	return fmt.Sprintf("%s (tổ chức %q)", ErrAccountDeleteOpenRefund.Error(), e.TenantName)
}

// Is makes errors.Is(err, ErrAccountDeleteOpenRefund) true.
func (e *AccountDeleteOpenRefundError) Is(target error) bool {
	return target == ErrAccountDeleteOpenRefund
}

// AccountDeleteSoleAdminError refuses the deletion of the only Owner, or
// the only administrator (Owner or Admin), of an organization that still
// has other members. Owner says which rule applied.
type AccountDeleteSoleAdminError struct {
	TenantID   uint64
	TenantName string
	Owner      bool
}

func (e *AccountDeleteSoleAdminError) Error() string {
	if e.Owner {
		return fmt.Sprintf("you are the only owner of the organization %q, which has other members; "+
			"transfer the ownership to another member first", e.TenantName)
	}
	return fmt.Sprintf("you are the only administrator of the organization %q, which has other members; "+
		"hand the administrator role over to another member first", e.TenantName)
}

// AccountDeletionKB is a knowledge base of an organization the person runs
// alone. Reason is set on one that is kept.
type AccountDeletionKB struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	TenantID uint64 `json:"tenant_id"`
	Reason   string `json:"reason,omitempty"`
}

// Reasons a knowledge base of a personal organization is kept.
const (
	KBKeptPublic   = "public"   // public or published to everyone
	KBKeptShared   = "shared"   // granted to or subscribed by another organization
	KBKeptPlatform = "platform" // owned by the platform, not the organization
	KBKeptFailed   = "failed"   // the delete failed (see the log)
)

// AccountDeletionTenant is an organization the person runs alone (no other
// member): its knowledge bases are deleted with the account except the
// shared ones, then the organization itself.
type AccountDeletionTenant struct {
	ID        uint64              `json:"id"`
	Name      string              `json:"name"`
	DeleteKBs []AccountDeletionKB `json:"delete_kbs"`
	KeepKBs   []AccountDeletionKB `json:"keep_kbs"`
	role      types.TenantRole
}

// AccountDeletionPreview is what a deletion would do, for the confirm
// dialog: the organizations run alone with their knowledge bases.
type AccountDeletionPreview struct {
	Tenants []AccountDeletionTenant `json:"tenants"`
}

// AccountDeletionKeptTenant is an organization the deleted person ran
// alone that could not be deleted with the account (it still holds shared
// knowledge bases, or the delete failed): it stays, without members.
type AccountDeletionKeptTenant struct {
	ID     uint64 `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// AccountDeletionResult reports what a deletion removed.
type AccountDeletionResult struct {
	UserID         string                      `json:"user_id"`
	Removed        map[string]int64            `json:"removed"`
	TenantsDeleted []uint64                    `json:"tenants_deleted"`
	TenantsKept    []AccountDeletionKeptTenant `json:"tenants_kept"`
	KBsDeleted     []AccountDeletionKB         `json:"kbs_deleted"`
	KBsKept        []AccountDeletionKB         `json:"kbs_kept"`
	FilesDeleted   int                         `json:"files_deleted"`
	FilesFailed    int                         `json:"files_failed"`
}

// AccountDeletionService deletes an account on the person's own request
// (POST /auth/me/delete, or the mailed link of an account without a
// password) or a SuperAdmin's (DELETE /system/admin/users/:user_id). One
// rule set for both:
//
//   - refused for a SuperAdmin, for the only Owner of an organization that
//     has other members ("transfer ownership first", even when Admins
//     remain), and for the only Owner/Admin of such an organization;
//   - removed: sessions and every message, attachment, artifact and
//     document workspace of the person's own chats with their side state
//     (chat-history knowledge, web-search temporary KB, sandbox, fork
//     snapshots, resource bindings, feedback and quality reviews of those
//     messages), memory, notifications, mailed-link tokens, sign-in
//     sessions, memberships and seats, pending invitations to them,
//     favourites, pins, personal subscriptions, personal skill variables and
//     MCP tokens, feedback rows;
//   - kept: billing orders and invoices (accounting retention), audit
//     rows, and everything owned by an organization that has other members
//     (knowledge bases, documents, agents) — they now point at the
//     anonymized row;
//   - the user row is anonymized (deleted-<id>, deleted-<id>@deleted.invalid,
//     no avatar, random password, no 2FA, inactive, no home organization)
//     and soft-deleted, so the address can register again;
//   - an organization where the person is the only member: its knowledge
//     bases are deleted through the KB service except those shared with
//     other organizations or the public (kept and reported), then the
//     organization itself through TenantService.DeleteTenant (which refuses
//     while a kept KB remains; the organization then stays, reported).
type AccountDeletionService struct {
	db       *gorm.DB
	tenants  interfaces.TenantService
	files    interfaces.FileService
	sessions interfaces.SessionService
	kbs      interfaces.KnowledgeBaseService
	now      func() time.Time

	// security clears the sign-in throttle of the freed address (optional;
	// UseAuthSecurity).
	security *AuthSecurity
	// traces erases the person's LLM traces after the deletion (optional;
	// UseTraceEraser), from asynq tasks enqueued on tasks (UseTaskEnqueuer).
	traces AccountTraceEraser
	tasks  interfaces.TaskEnqueuer
	// lockedCheckHook runs inside the deletion transaction right after the
	// locked re-check (tests: a concurrent write must wait for it).
	lockedCheckHook func()
}

// AccountTraceEraser deletes the observability traces (Langfuse) of a
// deleted account: those labelled with its user id, the "tenant:<id>"
// label of each organization deleted with it, and those of its deleted
// chat sessions.
type AccountTraceEraser interface {
	// labels is how many of userIDs were swept (the eraser may drop the
	// "tenant:<id>" ones, see langfuse.Manager.EraseAccountTraces).
	EraseAccountTraces(ctx context.Context, userIDs, sessionIDs []string) (found, deleted, labels int, err error)
}

// The trace erase runs as two persisted asynq sweeps: the first once spans
// still buffered by the exporter and Langfuse's ingestion queue have landed,
// the second for traces of long work of a deleted organization (parsing,
// wiki) that finished after it. Each retries with asynq's backoff.
var accountTraceEraseSweeps = []time.Duration{2 * time.Minute, time.Hour}

const (
	accountTraceEraseTimeout  = 15 * time.Minute
	accountTraceEraseMaxRetry = 12
)

// UseAuthSecurity sets the sign-in throttle cleared for the freed address.
func (s *AccountDeletionService) UseAuthSecurity(sec *AuthSecurity) { s.security = sec }

// UseTraceEraser sets where the person's LLM traces are erased.
func (s *AccountDeletionService) UseTraceEraser(e AccountTraceEraser) { s.traces = e }

// UseTaskEnqueuer sets the queue of the trace-erase sweeps.
func (s *AccountDeletionService) UseTaskEnqueuer(q interfaces.TaskEnqueuer) { s.tasks = q }

// NewAccountDeletionService wires the service. sessions and kbs may be nil
// (unit tests): their side state is then left alone.
func NewAccountDeletionService(
	db *gorm.DB,
	tenants interfaces.TenantService,
	files interfaces.FileService,
	sessions interfaces.SessionService,
	kbs interfaces.KnowledgeBaseService,
) *AccountDeletionService {
	return &AccountDeletionService{db: db, tenants: tenants, files: files, sessions: sessions, kbs: kbs, now: time.Now}
}

// deletableUser loads the live account and applies the refusal rules on db
// (the service DB, or the deletion transaction with lock=true, which locks
// the user row and then the member rows of the person's organizations so a
// concurrent SuperAdmin promotion, role change or leave cannot slip
// between the check and the delete). It returns the organizations where
// the person is the only member.
//
// Lock order: PromoteSystemAdmin / RevokeSystemAdmin / SetUserActive lock
// the SuperAdmin rows and then the target row; the deletion takes only the
// target row (it never touches the SuperAdmin rows), so a promotion either
// committed first (the deletion sees a SuperAdmin and refuses) or waits
// and then finds the row deleted (ErrUserNotFound). No cycle is possible.
func (s *AccountDeletionService) deletableUser(ctx context.Context, db *gorm.DB, userID string, lock bool) (*types.User, []AccountDeletionTenant, error) {
	db = db.WithContext(ctx)
	var user types.User
	q := db
	if lock && db.Dialector.Name() == "postgres" {
		q = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Where("id = ?", userID).Take(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrAccountNotFound
		}
		return nil, nil, err
	}
	if user.IsSystemAdmin {
		return nil, nil, ErrAccountDeleteSystemAdmin
	}
	// money may be owed to the person: the refund must be finished first
	if db.Migrator().HasTable(&types.UsageRefund{}) {
		var open int64
		if err := db.Model(&types.UsageRefund{}).
			Where("scope_type = ? AND scope_id = ? AND status IN ?", types.UsageScopeUser, userID, types.UsageRefundOpenStatuses).
			Count(&open).Error; err != nil {
			return nil, nil, err
		}
		if open > 0 {
			return nil, nil, ErrAccountDeleteOpenRefund
		}
	}
	var memberships []types.TenantMember
	if err := db.Where("user_id = ? AND status = ?", userID, types.TenantMemberStatusActive).
		Find(&memberships).Error; err != nil {
		return nil, nil, err
	}
	if lock && len(memberships) > 0 && db.Dialector.Name() == "postgres" {
		ids := make([]uint64, 0, len(memberships))
		for _, m := range memberships {
			ids = append(ids, m.TenantID)
		}
		var locked []types.TenantMember
		if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id IN ?", ids).Order("id").Find(&locked).Error; err != nil {
			return nil, nil, err
		}
	}
	adminRoles := []types.TenantRole{types.TenantRoleOwner, types.TenantRoleAdmin}
	var solo []AccountDeletionTenant
	for _, m := range memberships {
		base := func() *gorm.DB {
			return db.Model(&types.TenantMember{}).Where("tenant_id = ? AND user_id <> ?", m.TenantID, userID)
		}
		var others int64
		if err := base().Where("status IN ?", []types.TenantMemberStatus{
			types.TenantMemberStatusActive, types.TenantMemberStatusSuspended,
		}).Count(&others).Error; err != nil {
			return nil, nil, err
		}
		var tenant types.Tenant
		if err := db.Where("id = ?", m.TenantID).Take(&tenant).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue // the organization is gone already
			}
			return nil, nil, err
		}
		if others == 0 {
			if !tenant.IsHiddenTenant() {
				solo = append(solo, AccountDeletionTenant{ID: tenant.ID, Name: tenant.Name, role: m.Role})
			}
			continue
		}
		if m.Role == types.TenantRoleOwner {
			var otherOwners int64
			if err := base().Where("status = ? AND role = ?", types.TenantMemberStatusActive, types.TenantRoleOwner).
				Count(&otherOwners).Error; err != nil {
				return nil, nil, err
			}
			if otherOwners == 0 {
				return nil, nil, &AccountDeleteSoleAdminError{TenantID: tenant.ID, TenantName: tenant.Name, Owner: true}
			}
		}
		if m.Role == types.TenantRoleOwner || m.Role == types.TenantRoleAdmin {
			var otherAdmins int64
			if err := base().Where("status = ? AND role IN ?", types.TenantMemberStatusActive, adminRoles).
				Count(&otherAdmins).Error; err != nil {
				return nil, nil, err
			}
			if otherAdmins == 0 {
				return nil, nil, &AccountDeleteSoleAdminError{TenantID: tenant.ID, TenantName: tenant.Name}
			}
		}
	}
	// an organization deleted with the account must not take a refund
	// still owed to it (requested, or approved with the money held)
	if len(solo) > 0 && db.Migrator().HasTable(&types.UsageRefund{}) {
		for _, t := range solo {
			var open int64
			if err := db.Model(&types.UsageRefund{}).
				Where("scope_type = ? AND scope_id = ? AND status IN ?", types.UsageScopeTenant,
					types.UsageTenantScopeID(t.ID), types.UsageRefundOpenStatuses).
				Count(&open).Error; err != nil {
				return nil, nil, err
			}
			if open > 0 {
				return nil, nil, &AccountDeleteOpenRefundError{TenantID: t.ID, TenantName: t.Name}
			}
		}
	}
	return &user, solo, nil
}

// classifyKBs splits the knowledge bases of each organization run alone
// into those deleted with the account and those kept (shared with other
// organizations or the public, or not owned by the organization).
func (s *AccountDeletionService) classifyKBs(ctx context.Context, solo []AccountDeletionTenant) error {
	db := s.db.WithContext(ctx)
	m := db.Migrator()
	if len(solo) == 0 || !m.HasTable(&types.KnowledgeBase{}) {
		return nil
	}
	hasGrants := m.HasTable("kb_access_grants")
	hasSubs := m.HasTable("kb_subscriptions")
	for i := range solo {
		t := &solo[i]
		var kbs []types.KnowledgeBase
		if err := db.Select("id", "name", "tenant_id", "owner_tenant_id", "visibility").
			Where("tenant_id = ?", t.ID).Order("created_at").Find(&kbs).Error; err != nil {
			return err
		}
		for _, kb := range kbs {
			item := AccountDeletionKB{ID: kb.ID, Name: kb.Name, TenantID: t.ID}
			switch {
			case kb.OwnerTenantID != 0 && kb.OwnerTenantID != t.ID:
				item.Reason = KBKeptPlatform
			case kb.OwnerTenantID == 0 && (kb.Visibility == types.KBVisibilityPublic || kb.Visibility == types.KBVisibilityPublished):
				item.Reason = KBKeptPlatform
			case kb.Visibility == types.KBVisibilityPublic || kb.Visibility == types.KBVisibilityPublished:
				item.Reason = KBKeptPublic
			}
			if item.Reason == "" && hasGrants {
				var n int64
				if err := db.Table("kb_access_grants").
					Where("kb_id = ? AND grantee_tenant_id <> ? AND status = ? AND deleted_at IS NULL", kb.ID, t.ID, string(types.GrantStatusApproved)).
					Count(&n).Error; err != nil {
					return err
				}
				if n > 0 {
					item.Reason = KBKeptShared
				}
			}
			if item.Reason == "" && hasSubs {
				var n int64
				if err := db.Table("kb_subscriptions").Where("kb_id = ? AND tenant_id <> ?", kb.ID, t.ID).Count(&n).Error; err != nil {
					return err
				}
				if n > 0 {
					item.Reason = KBKeptShared
				}
			}
			if item.Reason == "" {
				t.DeleteKBs = append(t.DeleteKBs, item)
			} else {
				t.KeepKBs = append(t.KeepKBs, item)
			}
		}
	}
	return nil
}

// CheckDeletable applies the refusal rules without deleting anything.
func (s *AccountDeletionService) CheckDeletable(ctx context.Context, userID string) error {
	_, _, err := s.deletableUser(ctx, s.db, userID, false)
	return err
}

// Preview applies the refusal rules and lists what the deletion would do
// with the organizations the person runs alone.
func (s *AccountDeletionService) Preview(ctx context.Context, userID string) (*AccountDeletionPreview, error) {
	_, solo, err := s.deletableUser(ctx, s.db, userID, false)
	if err != nil {
		return nil, err
	}
	if err := s.classifyKBs(ctx, solo); err != nil {
		return nil, err
	}
	if solo == nil {
		solo = []AccountDeletionTenant{}
	}
	return &AccountDeletionPreview{Tenants: solo}, nil
}

// purgeStep is one DELETE of rows keyed to the person. It is skipped when
// the table or one of its columns does not exist (the unit test schema
// carries only some tables; a missing table must not abort the Postgres
// transaction).
type purgeStep struct {
	name  string
	table string
	cols  []string
	sql   string
	args  []any
}

// DeletedUsername / DeletedUserEmail are the anonymized identity of a
// deleted account.
func DeletedUsername(userID string) string { return "deleted-" + userID }
func DeletedUserEmail(userID string) string {
	return "deleted-" + userID + "@" + types.DeletedUserEmailDomain
}

// actingAs is a context acting as the person in one organization (their
// own membership role there): how their chat-history knowledge and the
// knowledge bases of an organization they run alone are deleted. It is
// built from a clean base — only the request id, logger and language of
// the request survive — so nothing of the caller's own organization (a
// SuperAdmin's, or the public portal of a mailed-link confirm) leaks into
// the delete paths, which read the tenant row (TenantInfoContextKey) for
// storage accounting, chunk and vector deletion and retriever engines.
// ok=false when the organization row cannot be loaded: the caller skips.
func (s *AccountDeletionService) actingAs(ctx context.Context, userID string, tenantID uint64, role types.TenantRole) (context.Context, bool) {
	if tenantID == 0 {
		return nil, false
	}
	var tenant types.Tenant
	if err := s.db.WithContext(ctx).Where("id = ?", tenantID).Take(&tenant).Error; err != nil {
		logger.Warnf(ctx, "[AccountDelete] organization %d of user %s not loaded, its data is skipped: %v", tenantID, userID, err)
		return nil, false
	}
	acting := context.Background()
	for _, k := range []types.ContextKey{types.RequestIDContextKey, types.LoggerContextKey, types.LanguageContextKey} {
		if v := ctx.Value(k); v != nil {
			acting = context.WithValue(acting, k, v)
		}
	}
	acting = context.WithValue(acting, types.UserIDContextKey, userID)
	acting = context.WithValue(acting, types.TenantIDContextKey, tenantID)
	acting = context.WithValue(acting, types.TenantInfoContextKey, &tenant)
	if role.IsValid() {
		acting = context.WithValue(acting, types.TenantRoleContextKey, role)
	}
	acting = types.WithCaller(acting, types.Caller{TenantID: tenantID, UserID: userID, Role: role})
	return acting, true
}

// purgeSessionSideState releases what the normal session delete releases
// for every session the person owns, while the rows still exist.
func (s *AccountDeletionService) purgeSessionSideState(ctx context.Context, userID string) {
	purger, ok := s.sessions.(accountSessionPurger)
	if !ok || purger == nil {
		return
	}
	db := s.db.WithContext(ctx)
	var sessions []*types.Session
	if err := db.Unscoped().Where("user_id = ?", userID).Find(&sessions).Error; err != nil {
		logger.Warnf(ctx, "[AccountDelete] list sessions of %s: %v", userID, err)
		return
	}
	roles := map[uint64]types.TenantRole{}
	var members []types.TenantMember
	if err := db.Where("user_id = ? AND status = ?", userID, types.TenantMemberStatusActive).Find(&members).Error; err == nil {
		for _, m := range members {
			roles[m.TenantID] = m.Role
		}
	}
	for _, sess := range sessions {
		var ids []string
		if err := db.Unscoped().Model(&types.Message{}).
			Where("session_id = ? AND knowledge_id IS NOT NULL AND knowledge_id <> ''", sess.ID).
			Distinct().Pluck("knowledge_id", &ids).Error; err != nil {
			logger.Warnf(ctx, "[AccountDelete] chat-history knowledge of session %s: %v", sess.ID, err)
		}
		acting, ok := s.actingAs(ctx, userID, sess.TenantID, roles[sess.TenantID])
		if !ok {
			continue
		}
		purger.purgeSessionSideState(acting, sess, ids)
	}
}

// deleteSoloKBs deletes the knowledge bases of the organizations run alone
// that are not kept, through the KB service (its async cleanup removes the
// documents, chunks, vectors and files).
func (s *AccountDeletionService) deleteSoloKBs(ctx context.Context, userID string, solo []AccountDeletionTenant, result *AccountDeletionResult) {
	for _, t := range solo {
		result.KBsKept = append(result.KBsKept, t.KeepKBs...)
		for _, kb := range t.DeleteKBs {
			if s.kbs == nil {
				kb.Reason = KBKeptFailed
				result.KBsKept = append(result.KBsKept, kb)
				continue
			}
			acting, ok := s.actingAs(ctx, userID, t.ID, t.role)
			if !ok {
				kb.Reason = KBKeptFailed
				result.KBsKept = append(result.KBsKept, kb)
				continue
			}
			if err := s.kbs.DeleteKnowledgeBase(acting, kb.ID); err != nil {
				logger.Warnf(ctx, "[AccountDelete] knowledge base %s of organization %d not deleted: %v", kb.ID, t.ID, err)
				kb.Reason = KBKeptFailed
				result.KBsKept = append(result.KBsKept, kb)
				continue
			}
			result.KBsDeleted = append(result.KBsDeleted, kb)
		}
	}
}

// DeleteAccount deletes the account userID by the rules above. The caller
// has already authenticated the request (password and 2FA, or the mailed
// link, for the person themself; the SuperAdmin role otherwise).
//
// Order: the refusal rules; the side state of the chats (needs the session
// rows) and the knowledge bases of organizations run alone; one
// transaction that re-checks the rules with the user and member rows
// locked, lists the stored files, deletes the rows and anonymizes the user;
// then the organizations run alone, the files, and the queued trace-erase
// sweeps. A refusal found only by the re-check (a concurrent promotion or
// role change) leaves the side state already released.
func (s *AccountDeletionService) DeleteAccount(ctx context.Context, userID string) (*AccountDeletionResult, error) {
	// a client that goes away (proxy timeout on a large account) must not
	// leave a half-run deletion: the work runs to its end once started
	ctx = context.WithoutCancel(ctx)
	user, solo, err := s.deletableUser(ctx, s.db, userID, false)
	if err != nil {
		return nil, err
	}
	if err := s.classifyKBs(ctx, solo); err != nil {
		return nil, err
	}

	password := make([]byte, 32)
	if _, err := rand.Read(password); err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(password)), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	result := &AccountDeletionResult{UserID: userID, Removed: map[string]int64{}}
	s.purgeSessionSideState(ctx, userID)
	s.deleteSoloKBs(ctx, userID, solo, result)

	now := s.now()
	principal := types.Principal{Type: types.PrincipalWebUser, ID: userID}.StorageID()
	ownSessions := "SELECT id FROM sessions WHERE user_id = ?"
	ownMessages := "SELECT id FROM messages WHERE session_id IN (" + ownSessions + ")"
	ownWorkspaces := "SELECT id FROM document_workspaces WHERE user_id = ? OR session_id IN (" + ownSessions + ")"
	steps := []purgeStep{
		// chats: children first (Postgres has FKs on some of them)
		{"resource_bindings", "resource_bindings", []string{"owner_type", "owner_id"},
			"DELETE FROM resource_bindings WHERE (owner_type = ? AND owner_id IN (" + ownMessages + "))" +
				" OR (owner_type = ? AND owner_id IN (SELECT id FROM temporary_documents WHERE session_id IN (" + ownSessions + ")))" +
				" OR (owner_type = ? AND owner_id IN (" + ownWorkspaces + "))",
			[]any{types.ResourceOwnerMessage, userID, types.ResourceOwnerTemporaryDocument, userID, types.ResourceOwnerDocumentWorkspace, userID, userID}},
		{"answer_quality_reviews", "answer_quality_reviews", []string{"message_id"},
			"DELETE FROM answer_quality_reviews WHERE message_id IN (" + ownMessages + ")", []any{userID}},
		{"abbreviation_typo_feedback", "abbreviation_typo_feedback", []string{"session_id"},
			"DELETE FROM abbreviation_typo_feedback WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"abbreviation_turn_messages", "abbreviation_turn_messages", []string{"message_id"},
			"DELETE FROM abbreviation_turn_messages WHERE message_id IN (" + ownMessages + ")", []any{userID}},
		{"abbreviation_turn_states", "abbreviation_turn_states", []string{"session_id"},
			"DELETE FROM abbreviation_turn_states WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"message_suggestion_events", "message_suggestion_events", []string{"session_id"},
			"DELETE FROM message_suggestion_events WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"message_suggestion_sets", "message_suggestion_sets", []string{"session_id"},
			"DELETE FROM message_suggestion_sets WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"message_artifacts", "message_artifacts", []string{"session_id"},
			"DELETE FROM message_artifacts WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"temporary_documents", "temporary_documents", []string{"session_id"},
			"DELETE FROM temporary_documents WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"document_workspace_texts", "document_workspace_texts", []string{"workspace_id"},
			"DELETE FROM document_workspace_texts WHERE workspace_id IN (" + ownWorkspaces + ")", []any{userID, userID}},
		{"document_workspaces", "document_workspaces", []string{"user_id", "session_id"},
			"DELETE FROM document_workspaces WHERE user_id = ? OR session_id IN (" + ownSessions + ")", []any{userID, userID}},
		{"memory_extraction_sessions", "memory_extraction_sessions", []string{"subject_id", "session_id"},
			"DELETE FROM memory_extraction_sessions WHERE subject_id = ? OR session_id IN (" + ownSessions + ")", []any{principal, userID}},
		{"messages", "messages", []string{"session_id"},
			"DELETE FROM messages WHERE session_id IN (" + ownSessions + ")", []any{userID}},
		{"sessions", "sessions", []string{"user_id"}, "DELETE FROM sessions WHERE user_id = ?", []any{userID}},

		// memory (subject = web_user:<id>, every organization)
		{"memory_item_embeddings", "memory_item_embeddings", []string{"subject_id"}, "DELETE FROM memory_item_embeddings WHERE subject_id = ?", []any{principal}},
		{"memory_items", "memory_items", []string{"subject_id"}, "DELETE FROM memory_items WHERE subject_id = ?", []any{principal}},
		{"memory_tombstones", "memory_tombstones", []string{"subject_id"}, "DELETE FROM memory_tombstones WHERE subject_id = ?", []any{principal}},
		{"memory_topic_stats", "memory_topic_stats", []string{"subject_id"}, "DELETE FROM memory_topic_stats WHERE subject_id = ?", []any{principal}},
		{"memory_doc_affinity", "memory_doc_affinity", []string{"subject_id"}, "DELETE FROM memory_doc_affinity WHERE subject_id = ?", []any{principal}},
		{"memory_subjects", "memory_subjects", []string{"subject_id"}, "DELETE FROM memory_subjects WHERE subject_id = ?", []any{principal}},

		// identity, sign-in, notices
		{"user_notifications", "user_notifications", []string{"user_id"}, "DELETE FROM user_notifications WHERE user_id = ?", []any{userID}},
		// the referral code stops working; bindings and the reward ledger
		// stay (accounting), the name shown for them is the deleted one
		{"referral_codes", "referral_codes", []string{"user_id"}, "DELETE FROM referral_codes WHERE user_id = ?", []any{userID}},
		{"user_email_tokens", "user_email_tokens", []string{"user_id"}, "DELETE FROM user_email_tokens WHERE user_id = ?", []any{userID}},
		{"auth_tokens", "auth_tokens", []string{"user_id"}, "DELETE FROM auth_tokens WHERE user_id = ?", []any{userID}},
		{"mcp_user_tokens", "mcp_user_tokens", []string{"user_id"}, "DELETE FROM mcp_user_tokens WHERE user_id = ?", []any{userID}},
		// OAuth-connected apps: tokens first (they hang off the grants)
		{"mcp_connect_tokens", "mcp_connect_tokens", []string{"grant_id"},
			"DELETE FROM mcp_connect_tokens WHERE grant_id IN (SELECT id FROM mcp_connect_grants WHERE user_id = ?)", []any{userID}},
		{"mcp_connect_grants", "mcp_connect_grants", []string{"user_id"}, "DELETE FROM mcp_connect_grants WHERE user_id = ?", []any{userID}},
		{"mcp_connect_codes", "mcp_connect_codes", []string{"user_id"}, "DELETE FROM mcp_connect_codes WHERE user_id = ?", []any{userID}},
		{"mcp_oauth_tokens", "mcp_oauth_tokens", []string{"user_id"}, "DELETE FROM mcp_oauth_tokens WHERE user_id = ? OR user_id = ?", []any{userID, principal}},
		{"tenant_user_env_vars", "tenant_user_env_vars", []string{"principal_type", "principal_id"},
			"DELETE FROM tenant_user_env_vars WHERE principal_type = ? AND principal_id = ?", []any{types.PrincipalWebUser, userID}},

		// memberships, seats, invitations to them
		{"tenant_members", "tenant_members", []string{"user_id"}, "DELETE FROM tenant_members WHERE user_id = ?", []any{userID}},
		{"usage_seats", "usage_seats", []string{"user_id"}, "DELETE FROM usage_seats WHERE user_id = ?", []any{userID}},
		{"tenant_org_members", "tenant_org_members", []string{"user_id"}, "DELETE FROM tenant_org_members WHERE user_id = ?", []any{userID}},
		{"organization_members", "organization_members", []string{"user_id"}, "DELETE FROM organization_members WHERE user_id = ?", []any{userID}},
		{"organization_join_requests", "organization_join_requests", []string{"user_id", "status"},
			"DELETE FROM organization_join_requests WHERE user_id = ? AND status = 'pending'", []any{userID}},
		{"tenant_invitations", "tenant_invitations", []string{"invitee_user_id", "status"},
			"DELETE FROM tenant_invitations WHERE invitee_user_id = ? AND status = ?", []any{userID, string(types.TenantInvitationStatusPending)}},
		{"kb_invitations", "kb_invitations", []string{"recipient_user_id", "status"},
			"DELETE FROM kb_invitations WHERE recipient_user_id = ? AND status = ?", []any{userID, string(types.KBInvitationStatusPending)}},

		// refunds: the bank details the person gave go; the amounts and
		// transfer references stay (accounting)
		{"usage_refunds", "usage_refunds", []string{"payout_set_by", "payout_account_no"},
			"UPDATE usage_refunds SET payout_bank_name = '', payout_account_no = '', payout_account_name = '' " +
				"WHERE (scope_type = 'user' AND scope_id = ?) OR payout_set_by = ?", []any{userID, userID}},
		{"usage_refund_messages", "usage_refund_messages", []string{"author_id", "account_no"},
			"UPDATE usage_refund_messages SET bank_name = '', account_no = '', account_name = '' WHERE author_id = ?", []any{userID}},

		// personal choices and feedback
		{"user_resource_favorites", "user_resource_favorites", []string{"user_id"}, "DELETE FROM user_resource_favorites WHERE user_id = ?", []any{userID}},
		{"user_kb_pins", "user_kb_pins", []string{"user_id"}, "DELETE FROM user_kb_pins WHERE user_id = ?", []any{userID}},
		{"kb_subscriptions", "kb_subscriptions", []string{"user_id"}, "DELETE FROM kb_subscriptions WHERE user_id = ?", []any{userID}},
		{"legal_request_requesters", "legal_request_requesters", []string{"user_id"}, "DELETE FROM legal_request_requesters WHERE user_id = ?", []any{userID}},
		{"document_spelling_feedback", "document_spelling_feedback", []string{"user_id"}, "DELETE FROM document_spelling_feedback WHERE user_id = ?", []any{userID}},
		{"document_format_feedback", "document_format_feedback", []string{"user_id"}, "DELETE FROM document_format_feedback WHERE user_id = ?", []any{userID}},
	}

	var refs []fileRef
	var sessionIDs []string
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// the rules again, with the user row and the member rows locked
		if _, _, err := s.deletableUser(ctx, tx, userID, true); err != nil {
			return err
		}
		if s.lockedCheckHook != nil {
			s.lockedCheckHook()
		}
		// the files, read in the transaction so an upload that landed
		// since the start is not orphaned
		refs = collectFileRefs(ctx, tx, userID)
		// the chat ids, for the trace erase after the commit
		if tx.Migrator().HasTable(&types.Session{}) {
			if err := tx.Unscoped().Model(&types.Session{}).Where("user_id = ?", userID).
				Pluck("id", &sessionIDs).Error; err != nil {
				return fmt.Errorf("list sessions: %w", err)
			}
		}
		for _, st := range steps {
			n, err := runPurgeStep(tx, st)
			if err != nil {
				return fmt.Errorf("%s: %w", st.name, err)
			}
			if n > 0 {
				result.Removed[st.name] += n
			}
		}
		res := tx.Model(&types.User{}).Where("id = ?", userID).Updates(map[string]any{
			"username":                   DeletedUsername(userID),
			"email":                      DeletedUserEmail(userID),
			"avatar":                     "",
			"password_hash":              string(hash),
			"totp_secret":                "",
			"two_factor_enabled":         false,
			"two_factor_recovery_codes":  "",
			"is_active":                  false,
			"is_system_admin":            false,
			"can_access_all_tenants":     false,
			"can_upload_legal_documents": false,
			"preferences":                types.UserPreferences{},
			// NULL, not 0: users.tenant_id references tenants(id)
			"tenant_id":         nil,
			"email_verified_at": nil,
			"updated_at":        now,
		})
		if res.Error != nil {
			return fmt.Errorf("anonymize user: %w", res.Error)
		}
		if res.RowsAffected != 1 {
			return ErrAccountNotFound
		}
		return tx.Where("id = ?", userID).Delete(&types.User{}).Error
	})
	if err != nil {
		return nil, err
	}
	// the address is free again: a newcomer who registers it must not
	// inherit a sign-in lock earned by the deleted account
	s.security.ClearLoginFailures(ctx, user.Email)
	if user.Avatar != "" && !strings.HasPrefix(user.Avatar, "http://") && !strings.HasPrefix(user.Avatar, "https://") {
		tid := user.TenantID
		if tid == 0 {
			tid = secutils.ParseTenantIDFromStoragePath(user.Avatar)
		}
		refs = append(refs, fileRef{tenantID: tid, path: user.Avatar})
	}

	for _, t := range solo {
		if s.tenants == nil {
			result.TenantsKept = append(result.TenantsKept, AccountDeletionKeptTenant{ID: t.ID, Name: t.Name, Reason: "no tenant service"})
			continue
		}
		if err := s.tenants.DeleteTenant(ctx, t.ID); err != nil {
			logger.Warnf(ctx, "[AccountDelete] organization %d of deleted user %s kept: %v", t.ID, userID, err)
			result.TenantsKept = append(result.TenantsKept, AccountDeletionKeptTenant{ID: t.ID, Name: t.Name, Reason: err.Error()})
			continue
		}
		result.TenantsDeleted = append(result.TenantsDeleted, t.ID)
	}

	for _, ref := range refs {
		if s.files == nil {
			result.FilesFailed++
			continue
		}
		fctx := context.WithoutCancel(ctx)
		if ref.tenantID != 0 {
			fctx = context.WithValue(fctx, types.TenantIDContextKey, ref.tenantID)
		}
		if err := s.files.DeleteFile(fctx, ref.path); err != nil {
			logger.Warnf(ctx, "[AccountDelete] file of deleted user %s not removed: %v", userID, err)
			result.FilesFailed++
			continue
		}
		result.FilesDeleted++
	}
	logger.Infof(ctx, "[AccountDelete] user %s deleted: removed=%v kbs_deleted=%d kbs_kept=%d tenants_deleted=%v tenants_kept=%d files=%d/%d",
		userID, result.Removed, len(result.KBsDeleted), len(result.KBsKept), result.TenantsDeleted, len(result.TenantsKept),
		result.FilesDeleted, len(refs))
	s.eraseTraces(ctx, userID, result.TenantsDeleted, sessionIDs)
	return result, nil
}

// eraseTraces enqueues the trace-erase sweeps of the deleted account (see
// ProcessTraceErase). Skipped when Langfuse is off (no eraser) or there is
// no queue. A failed enqueue is logged: the deletion has already succeeded.
func (s *AccountDeletionService) eraseTraces(ctx context.Context, userID string, tenantsDeleted []uint64, sessionIDs []string) {
	if s.traces == nil {
		return
	}
	if s.tasks == nil {
		logger.Warnf(ctx, "[AccountDelete] no task queue: traces of deleted user %s are not erased", userID)
		return
	}
	for i, delay := range accountTraceEraseSweeps {
		payload, err := json.Marshal(types.AccountTraceErasePayload{
			UserID: userID, TenantIDs: tenantsDeleted, SessionIDs: sessionIDs, Sweep: i + 1,
		})
		if err != nil {
			logger.Warnf(ctx, "[AccountDelete] trace erase payload of %s: %v", userID, err)
			return
		}
		task := asynq.NewTask(types.TypeAccountTraceErase, payload)
		opts := []asynq.Option{
			asynq.Queue(types.QueueMaintenance),
			// one sweep per account and round, however often this runs
			asynq.TaskID(fmt.Sprintf("account-trace-erase:%s:%d", userID, i+1)),
			asynq.ProcessIn(delay),
			asynq.MaxRetry(accountTraceEraseMaxRetry),
			asynq.Timeout(accountTraceEraseTimeout),
			asynq.Retention(24 * time.Hour),
		}
		if _, err := s.tasks.Enqueue(task, opts...); err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
			logger.Warnf(ctx, "[AccountDelete] trace erase sweep %d of deleted user %s not queued: %v", i+1, userID, err)
		}
	}
}

// ProcessTraceErase runs one trace-erase sweep (asynq handler of
// TypeAccountTraceErase): the traces labelled with the user id, the
// "tenant:<id>" label of each organization deleted with the account (work
// done there without a user, e.g. document parsing; the eraser drops these
// labels when no Langfuse environment separates deployments), and those of
// the deleted chat sessions. Idempotent: it lists and deletes what is left.
// An error makes asynq retry with backoff.
func (s *AccountDeletionService) ProcessTraceErase(ctx context.Context, t *asynq.Task) error {
	var p types.AccountTraceErasePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	if p.UserID == "" {
		return nil
	}
	if s.traces == nil {
		logger.Warnf(ctx, "[AccountDelete] Langfuse is off: trace erase sweep %d of deleted user %s skipped", p.Sweep, p.UserID)
		return nil
	}
	labels := []string{p.UserID}
	for _, id := range p.TenantIDs {
		labels = append(labels, fmt.Sprintf("tenant:%d", id))
	}
	found, deleted, used, err := s.traces.EraseAccountTraces(ctx, labels, p.SessionIDs)
	if err != nil {
		logger.Warnf(ctx, "[AccountDelete] trace erase sweep %d of deleted user %s: found=%d deleted=%d, will retry: %v",
			p.Sweep, p.UserID, found, deleted, err)
		return err
	}
	logger.Infof(ctx, "[AccountDelete] trace erase sweep %d of deleted user %s: found=%d deleted=%d (labels=%d sessions=%d)",
		p.Sweep, p.UserID, found, deleted, used, len(p.SessionIDs))
	return nil
}

// purgeTablesRe finds the tables a step's SQL reads (its subqueries).
var purgeTablesRe = regexp.MustCompile(`FROM (\w+)`)

// runPurgeStep runs one step when its table, its columns and every table
// its subqueries read exist.
func runPurgeStep(tx *gorm.DB, st purgeStep) (int64, error) {
	m := tx.Migrator()
	if !m.HasTable(st.table) {
		return 0, nil
	}
	for _, match := range purgeTablesRe.FindAllStringSubmatch(st.sql, -1) {
		if !m.HasTable(match[1]) {
			return 0, nil
		}
	}
	for _, c := range st.cols {
		if !m.HasColumn(st.table, c) {
			return 0, nil
		}
	}
	res := tx.Exec(st.sql, st.args...)
	return res.RowsAffected, res.Error
}

// fileRef is a stored file of the person's chats, removed after the rows.
type fileRef struct {
	tenantID uint64
	path     string
}

// collectFileRefs lists the stored files of the person's own chats:
// uploads (temporary documents and their images), message images,
// artifacts, and document-assistant workspaces. Best effort: each query
// runs under a savepoint, so one that fails is logged and rolled back
// without aborting the deletion transaction.
func collectFileRefs(ctx context.Context, db *gorm.DB, userID string) []fileRef {
	db = db.WithContext(ctx)
	m := db.Migrator()
	var refs []fileRef
	add := func(tenantID uint64, path string) {
		if path = strings.TrimSpace(path); path != "" {
			refs = append(refs, fileRef{tenantID: tenantID, path: path})
		}
	}
	ownSessions := "SELECT id FROM sessions WHERE user_id = ?"
	scan := func(table string, cols []string, query string, args []any, fn func(tenantID uint64, values []string)) {
		if !m.HasTable(table) {
			return
		}
		for _, c := range cols {
			if !m.HasColumn(table, c) {
				return
			}
		}
		const sp = "account_delete_refs"
		if err := db.SavePoint(sp).Error; err != nil {
			logger.Warnf(ctx, "[AccountDelete] savepoint: %v", err)
			return
		}
		ok := func() bool {
			rows, err := db.Raw(query, args...).Rows()
			if err != nil {
				logger.Warnf(ctx, "[AccountDelete] list files of %s: %v", table, err)
				return false
			}
			defer rows.Close()
			for rows.Next() {
				var tenantID uint64
				raw := make([][]byte, len(cols))
				dest := []any{&tenantID}
				for i := range raw {
					dest = append(dest, &raw[i])
				}
				if err := rows.Scan(dest...); err != nil {
					logger.Warnf(ctx, "[AccountDelete] scan files of %s: %v", table, err)
					return false
				}
				out := make([]string, len(raw))
				for i, b := range raw {
					out[i] = string(b)
				}
				fn(tenantID, out)
			}
			return rows.Err() == nil
		}()
		if !ok {
			_ = db.RollbackTo(sp).Error
		}
	}
	scan("temporary_documents", []string{"resource_ref", "image_refs"},
		"SELECT tenant_id, resource_ref, image_refs FROM temporary_documents WHERE session_id IN ("+ownSessions+")", []any{userID},
		func(tid uint64, v []string) {
			add(tid, v[0])
			for _, u := range jsonURLs(v[1]) {
				add(tid, u)
			}
		})
	scan("document_workspaces", []string{"original_ref", "current_ref"},
		"SELECT tenant_id, original_ref, current_ref FROM document_workspaces WHERE user_id = ? OR session_id IN ("+ownSessions+")", []any{userID, userID},
		func(tid uint64, v []string) {
			add(tid, v[0])
			if v[1] != v[0] {
				add(tid, v[1])
			}
		})
	scan("message_artifacts", []string{"url"},
		"SELECT s.tenant_id, a.url FROM message_artifacts a JOIN sessions s ON s.id = a.session_id WHERE s.user_id = ?", []any{userID},
		func(tid uint64, v []string) { add(tid, v[0]) })
	scan("messages", []string{"images"},
		"SELECT s.tenant_id, m.images FROM messages m JOIN sessions s ON s.id = m.session_id WHERE s.user_id = ? AND m.images IS NOT NULL", []any{userID},
		func(tid uint64, v []string) {
			for _, u := range jsonURLs(v[0]) {
				add(tid, u)
			}
		})
	return refs
}

// jsonURLs returns the "url" fields of a JSON array of objects; web links
// (http/https) are not stored files and are skipped.
func jsonURLs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var items []struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	var out []string
	for _, it := range items {
		u := strings.TrimSpace(it.URL)
		if u == "" || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "data:") {
			continue
		}
		out = append(out, u)
	}
	return out
}

// Re-authentication errors of the self-service deletion and email change.
var (
	ErrReauthPassword  = errors.New("current password is incorrect")
	ErrReauthTwoFactor = errors.New("a valid two-factor code (or recovery code) is required")
)

// verifySecondFactor checks a live TOTP code or an unused recovery code
// without spending it.
func verifySecondFactor(user *types.User, code string) bool {
	code = normalizeTwoFactorCode(code)
	if code == "" {
		return false
	}
	if verifyTOTP(user.TOTPSecret, code) {
		return true
	}
	_, ok := consumeRecoveryCode(user.TwoFactorRecoveryCodes, code)
	return ok
}

// HasUsablePassword reports whether the person knows a password: an
// account provisioned through OIDC has a random one until they set theirs.
func HasUsablePassword(user *types.User) bool {
	return user != nil && (user.Preferences.OidcOnlyLogin == nil || !*user.Preferences.OidcOnlyLogin)
}

// VerifyReauth checks the current password of userID, and its live TOTP
// code (or an unused recovery code) when two-factor sign-in is on. Used
// before the person deletes their own account.
func (s *AccountDeletionService) VerifyReauth(ctx context.Context, userID, password, code string) error {
	var user types.User
	if err := s.db.WithContext(ctx).Where("id = ?", userID).Take(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccountNotFound
		}
		return err
	}
	if password == "" || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return ErrReauthPassword
	}
	// the account is about to go: a recovery code need not be spent
	if user.TwoFactorEnabled && !verifySecondFactor(&user, code) {
		return ErrReauthTwoFactor
	}
	return nil
}
