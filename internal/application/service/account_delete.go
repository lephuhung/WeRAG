package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Refusals of an account deletion.
var (
	// ErrAccountDeleteSystemAdmin: a SuperAdmin must be revoked first, so
	// the platform never loses its last administrator by accident.
	ErrAccountDeleteSystemAdmin = errors.New("a SuperAdmin account cannot be deleted; revoke the SuperAdmin role first")
	// ErrAccountNotFound: no live account with this id.
	ErrAccountNotFound = errors.New("account not found")
)

// AccountDeleteSoleAdminError refuses the deletion of the only
// administrator of an organization that still has other members.
type AccountDeleteSoleAdminError struct {
	TenantID   uint64
	TenantName string
}

func (e *AccountDeleteSoleAdminError) Error() string {
	return fmt.Sprintf("you are the only administrator of the organization %q, which has other members; "+
		"hand the administrator role over to another member first", e.TenantName)
}

// AccountDeletionKeptTenant is an organization the deleted person ran
// alone that could not be deleted with the account (it still holds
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
	FilesDeleted   int                         `json:"files_deleted"`
	FilesFailed    int                         `json:"files_failed"`
}

// AccountDeletionService deletes an account on the person's own request
// (POST /auth/me/delete) or a SuperAdmin's (DELETE
// /system/admin/users/:user_id). One rule set for both:
//
//   - refused for a SuperAdmin and for the only Owner/Admin of an
//     organization that has other members;
//   - removed: sessions and every message, attachment, artifact and
//     document workspace of the person's own chats, memory, notifications,
//     mailed-link tokens, sign-in sessions, memberships and seats, pending
//     invitations to them, favourites, pins, personal subscriptions,
//     personal skill variables and MCP tokens, feedback rows;
//   - kept: billing orders and invoices (accounting retention), audit
//     rows, and everything owned by an organization (knowledge bases,
//     documents, agents) — they now point at the anonymized row;
//   - the user row is anonymized (deleted-<id>, deleted-<id>@deleted.invalid,
//     no avatar, random password, no 2FA, inactive) and soft-deleted, so
//     the address can register again;
//   - an organization the person ran alone with no other members is
//     deleted through TenantService.DeleteTenant when it holds no
//     knowledge base, otherwise it is kept and reported.
type AccountDeletionService struct {
	db      *gorm.DB
	tenants interfaces.TenantService
	files   interfaces.FileService
	now     func() time.Time
}

// NewAccountDeletionService wires the service.
func NewAccountDeletionService(db *gorm.DB, tenants interfaces.TenantService, files interfaces.FileService) *AccountDeletionService {
	return &AccountDeletionService{db: db, tenants: tenants, files: files, now: time.Now}
}

// deletableUser loads the live account and applies the refusal rules. It
// returns the organizations the person runs alone (no other member).
func (s *AccountDeletionService) deletableUser(ctx context.Context, userID string) (*types.User, []types.Tenant, error) {
	var user types.User
	if err := s.db.WithContext(ctx).Where("id = ?", userID).Take(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrAccountNotFound
		}
		return nil, nil, err
	}
	if user.IsSystemAdmin {
		return nil, nil, ErrAccountDeleteSystemAdmin
	}
	var memberships []types.TenantMember
	if err := s.db.WithContext(ctx).
		Where("user_id = ? AND status = ?", userID, types.TenantMemberStatusActive).
		Find(&memberships).Error; err != nil {
		return nil, nil, err
	}
	adminRoles := []types.TenantRole{types.TenantRoleOwner, types.TenantRoleAdmin}
	var solo []types.Tenant
	for _, m := range memberships {
		if m.Role != types.TenantRoleOwner && m.Role != types.TenantRoleAdmin {
			continue
		}
		var others, otherAdmins int64
		base := func() *gorm.DB {
			return s.db.WithContext(ctx).Model(&types.TenantMember{}).
				Where("tenant_id = ? AND user_id <> ?", m.TenantID, userID)
		}
		if err := base().Where("status IN ?", []types.TenantMemberStatus{
			types.TenantMemberStatusActive, types.TenantMemberStatusSuspended,
		}).Count(&others).Error; err != nil {
			return nil, nil, err
		}
		if err := base().Where("status = ? AND role IN ?", types.TenantMemberStatusActive, adminRoles).
			Count(&otherAdmins).Error; err != nil {
			return nil, nil, err
		}
		var tenant types.Tenant
		if err := s.db.WithContext(ctx).Where("id = ?", m.TenantID).Take(&tenant).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue // the organization is gone already
			}
			return nil, nil, err
		}
		if others > 0 && otherAdmins == 0 {
			return nil, nil, &AccountDeleteSoleAdminError{TenantID: tenant.ID, TenantName: tenant.Name}
		}
		if others == 0 && !tenant.IsHiddenTenant() {
			solo = append(solo, tenant)
		}
	}
	return &user, solo, nil
}

// CheckDeletable applies the refusal rules without deleting anything.
func (s *AccountDeletionService) CheckDeletable(ctx context.Context, userID string) error {
	_, _, err := s.deletableUser(ctx, userID)
	return err
}

// purgeStep is one DELETE (or UPDATE) of rows keyed to the person. It is
// skipped when the table or one of its columns does not exist (the unit
// test schema carries only some tables; a missing table must not abort
// the Postgres transaction).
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

// DeleteAccount deletes the account userID by the rules above. The caller
// has already authenticated the request (password and 2FA for the person
// themself, the SuperAdmin role otherwise).
func (s *AccountDeletionService) DeleteAccount(ctx context.Context, userID string) (*AccountDeletionResult, error) {
	user, solo, err := s.deletableUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	refs := s.collectFileRefs(ctx, userID)
	if user.Avatar != "" && !strings.HasPrefix(user.Avatar, "http://") && !strings.HasPrefix(user.Avatar, "https://") {
		refs = append(refs, fileRef{tenantID: user.TenantID, path: user.Avatar})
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
	now := s.now()
	principal := types.Principal{Type: types.PrincipalWebUser, ID: userID}.StorageID()
	ownSessions := "SELECT id FROM sessions WHERE user_id = ?"
	steps := []purgeStep{
		// chats: children first (Postgres has FKs on some of them)
		{"abbreviation_turn_messages", "abbreviation_turn_messages", []string{"message_id"},
			"DELETE FROM abbreviation_turn_messages WHERE message_id IN (SELECT id FROM messages WHERE session_id IN (" + ownSessions + "))", []any{userID}},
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
			"DELETE FROM document_workspace_texts WHERE workspace_id IN (SELECT id FROM document_workspaces WHERE user_id = ? OR session_id IN (" + ownSessions + "))", []any{userID, userID}},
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
		{"user_email_tokens", "user_email_tokens", []string{"user_id"}, "DELETE FROM user_email_tokens WHERE user_id = ?", []any{userID}},
		{"auth_tokens", "auth_tokens", []string{"user_id"}, "DELETE FROM auth_tokens WHERE user_id = ?", []any{userID}},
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

		// personal choices and feedback
		{"user_resource_favorites", "user_resource_favorites", []string{"user_id"}, "DELETE FROM user_resource_favorites WHERE user_id = ?", []any{userID}},
		{"user_kb_pins", "user_kb_pins", []string{"user_id"}, "DELETE FROM user_kb_pins WHERE user_id = ?", []any{userID}},
		{"kb_subscriptions", "kb_subscriptions", []string{"user_id"}, "DELETE FROM kb_subscriptions WHERE user_id = ?", []any{userID}},
		{"legal_request_requesters", "legal_request_requesters", []string{"user_id"}, "DELETE FROM legal_request_requesters WHERE user_id = ?", []any{userID}},
		{"document_spelling_feedback", "document_spelling_feedback", []string{"user_id"}, "DELETE FROM document_spelling_feedback WHERE user_id = ?", []any{userID}},
		{"document_format_feedback", "document_format_feedback", []string{"user_id"}, "DELETE FROM document_format_feedback WHERE user_id = ?", []any{userID}},
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
			"tenant_id":                  0,
			"email_verified_at":          nil,
			"updated_at":                 now,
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
		fctx := context.WithValue(context.WithoutCancel(ctx), types.TenantIDContextKey, ref.tenantID)
		if err := s.files.DeleteFile(fctx, ref.path); err != nil {
			logger.Warnf(ctx, "[AccountDelete] file of deleted user %s not removed: %v", userID, err)
			result.FilesFailed++
			continue
		}
		result.FilesDeleted++
	}
	logger.Infof(ctx, "[AccountDelete] user %s deleted: removed=%v tenants_deleted=%v tenants_kept=%d files=%d/%d",
		userID, result.Removed, result.TenantsDeleted, len(result.TenantsKept), result.FilesDeleted, len(refs))
	return result, nil
}

// runPurgeStep runs one step when its table and columns exist.
func runPurgeStep(tx *gorm.DB, st purgeStep) (int64, error) {
	m := tx.Migrator()
	if !m.HasTable(st.table) {
		return 0, nil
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
// artifacts, and document-assistant workspaces. Best effort: a query that
// fails is logged and skipped (the rows are still deleted).
func (s *AccountDeletionService) collectFileRefs(ctx context.Context, userID string) []fileRef {
	db := s.db.WithContext(ctx)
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
		rows, err := db.Raw(query, args...).Rows()
		if err != nil {
			logger.Warnf(ctx, "[AccountDelete] list files of %s: %v", table, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var tenantID uint64
			values := make([]any, len(cols))
			raw := make([][]byte, len(cols))
			for i := range raw {
				values[i] = &raw[i]
			}
			if err := rows.Scan(append([]any{&tenantID}, values...)...); err != nil {
				logger.Warnf(ctx, "[AccountDelete] scan files of %s: %v", table, err)
				return
			}
			out := make([]string, len(raw))
			for i, b := range raw {
				out[i] = string(b)
			}
			fn(tenantID, out)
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

// Re-authentication errors of the self-service deletion.
var (
	ErrReauthPassword  = errors.New("current password is incorrect")
	ErrReauthTwoFactor = errors.New("a valid two-factor code (or recovery code) is required")
)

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
	if user.TwoFactorEnabled {
		code = normalizeTwoFactorCode(code)
		if code == "" {
			return ErrReauthTwoFactor
		}
		if !verifyTOTP(user.TOTPSecret, code) {
			// the account is about to go: a recovery code need not be spent
			if _, ok := consumeRecoveryCode(user.TwoFactorRecoveryCodes, code); !ok {
				return ErrReauthTwoFactor
			}
		}
	}
	return nil
}
