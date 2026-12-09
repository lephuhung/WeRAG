package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// deleteTenantStub records DeleteTenant calls; refuse makes it fail like
// the KB-dependency guard does.
type deleteTenantStub struct {
	interfaces.TenantService
	db      *gorm.DB
	deleted []uint64
	refuse  map[uint64]error
}

func (s *deleteTenantStub) DeleteTenant(_ context.Context, id uint64) error {
	if err := s.refuse[id]; err != nil {
		return err
	}
	// like the repository guard: a live KB of the organization blocks it
	var kbs int64
	s.db.Model(&types.KnowledgeBase{}).Where("tenant_id = ?", id).Count(&kbs)
	if kbs > 0 {
		return errors.New("organization cannot be deleted while a knowledge base still uses it")
	}
	s.deleted = append(s.deleted, id)
	return s.db.Where("id = ?", id).Delete(&types.Tenant{}).Error
}

type deleteFilesStub struct {
	interfaces.FileService
	deleted []string
}

func (s *deleteFilesStub) DeleteFile(_ context.Context, path string) error {
	s.deleted = append(s.deleted, path)
	return nil
}

// deleteKBStub soft-deletes the KB and records the caller it acted as.
type deleteKBStub struct {
	interfaces.KnowledgeBaseService
	db      *gorm.DB
	deleted []string
	callers []types.Caller
}

func (s *deleteKBStub) DeleteKnowledgeBase(ctx context.Context, id string) error {
	s.deleted = append(s.deleted, id)
	s.callers = append(s.callers, types.CallerFromContext(ctx))
	return s.db.Where("id = ?", id).Delete(&types.KnowledgeBase{}).Error
}

// purgeSessionStub stands for the session service: it records the side
// state released per session (chat-history knowledge ids).
type purgeSessionStub struct {
	interfaces.SessionService
	purged    map[string][]string
	tenantCtx map[string]uint64
}

func (s *purgeSessionStub) purgeSessionSideState(ctx context.Context, sess *types.Session, ids []string) {
	s.purged[sess.ID] = ids
	tid, _ := types.TenantIDFromContext(ctx)
	s.tenantCtx[sess.ID] = tid
}

type accountDeleteFixture struct {
	db       *gorm.DB
	svc      *AccountDeletionService
	tenants  *deleteTenantStub
	files    *deleteFilesStub
	kbs      *deleteKBStub
	sessions *purgeSessionStub
}

func newAccountDeleteFixture(t *testing.T) *accountDeleteFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{}, &types.UserEmailToken{},
		&types.Session{}, &types.Message{}, &types.UserNotification{}, &types.MemoryItem{},
		&types.UsageOrder{}, &types.TenantInvitation{}, &types.UsageSeat{}, &types.TemporaryDocument{},
		&types.KnowledgeBase{}, &types.MCPUserToken{},
	))
	// tables without a model here: the columns the purge reads
	for _, ddl := range []string{
		"CREATE TABLE IF NOT EXISTS resource_bindings (id TEXT, resource_id TEXT, tenant_id INTEGER, owner_type TEXT, owner_id TEXT, relation TEXT)",
		"CREATE TABLE IF NOT EXISTS answer_quality_reviews (message_id TEXT, kind TEXT, tenant_id INTEGER)",
		"CREATE TABLE IF NOT EXISTS abbreviation_typo_feedback (id TEXT, tenant_id INTEGER, session_id TEXT)",
		"CREATE TABLE IF NOT EXISTS document_workspaces (id TEXT, tenant_id INTEGER, session_id TEXT, user_id TEXT, original_ref TEXT, current_ref TEXT)",
		"CREATE TABLE IF NOT EXISTS document_workspace_texts (workspace_id TEXT, tenant_id INTEGER, content TEXT)",
		"CREATE TABLE IF NOT EXISTS kb_access_grants (id TEXT, kb_id TEXT, grantee_tenant_id INTEGER, status TEXT, deleted_at DATETIME)",
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	f := &accountDeleteFixture{db: db, files: &deleteFilesStub{}}
	f.tenants = &deleteTenantStub{db: db, refuse: map[uint64]error{}}
	f.kbs = &deleteKBStub{db: db}
	f.sessions = &purgeSessionStub{purged: map[string][]string{}, tenantCtx: map[string]uint64{}}
	f.svc = NewAccountDeletionService(db, f.tenants, f.files, f.sessions, f.kbs)
	return f
}

func (f *accountDeleteFixture) user(t *testing.T, id, email string) *types.User {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte("Passw0rd!"), bcrypt.MinCost)
	u := &types.User{ID: id, Username: id, Email: email, PasswordHash: string(hash), IsActive: true,
		Avatar: "minio://avatars/" + id + ".png", TwoFactorEnabled: true, TOTPSecret: "SECRET"}
	require.NoError(t, f.db.Omit("tenant_id").Create(u).Error)
	return u
}

func (f *accountDeleteFixture) tenant(t *testing.T, id uint64, name string) {
	t.Helper()
	require.NoError(t, f.db.Create(&types.Tenant{ID: id, Name: name}).Error)
}

func (f *accountDeleteFixture) member(t *testing.T, tenantID uint64, userID string, role types.TenantRole) {
	t.Helper()
	require.NoError(t, f.db.Create(&types.TenantMember{TenantID: tenantID, UserID: userID, Role: role, Status: types.TenantMemberStatusActive}).Error)
}

func count(t *testing.T, db *gorm.DB, model any, where string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(model).Unscoped().Where(where, args...).Count(&n).Error)
	return n
}

func TestAccountDeleteRefusals(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	admin := f.user(t, "root", "root@example.com")
	require.NoError(t, f.db.Model(admin).Update("is_system_admin", true).Error)
	_, err := f.svc.DeleteAccount(ctx, "root")
	require.ErrorIs(t, err, ErrAccountDeleteSystemAdmin)

	f.user(t, "boss", "boss@example.com")
	f.user(t, "staff", "staff@example.com")
	f.tenant(t, 10, "Sở Tư pháp")
	f.member(t, 10, "boss", types.TenantRoleAdmin)
	f.member(t, 10, "staff", types.TenantRoleMember)

	_, err = f.svc.DeleteAccount(ctx, "boss")
	var sole *AccountDeleteSoleAdminError
	require.True(t, errors.As(err, &sole), "got %v", err)
	require.Equal(t, uint64(10), sole.TenantID)
	require.Contains(t, err.Error(), "Sở Tư pháp")
	require.Equal(t, int64(1), count(t, f.db, &types.User{}, "id = ? AND deleted_at IS NULL", "boss"), "nothing deleted")

	// a member is no obstacle; another admin lifts the refusal
	require.NoError(t, f.svc.CheckDeletable(ctx, "staff"))
	require.NoError(t, f.db.Model(&types.TenantMember{}).Where("user_id = ?", "staff").Update("role", types.TenantRoleAdmin).Error)
	require.NoError(t, f.svc.CheckDeletable(ctx, "boss"))

	_, err = f.svc.DeleteAccount(ctx, "nobody")
	require.ErrorIs(t, err, ErrAccountNotFound)

	// the only Owner is refused even while another Admin remains
	f.user(t, "owner", "owner@example.com")
	f.tenant(t, 11, "Công ty Luật")
	f.member(t, 11, "owner", types.TenantRoleOwner)
	f.member(t, 11, "boss", types.TenantRoleAdmin)
	err = f.svc.CheckDeletable(ctx, "owner")
	require.True(t, errors.As(err, &sole), "got %v", err)
	require.True(t, sole.Owner)
	require.Contains(t, err.Error(), "transfer the ownership")
	f.member(t, 11, "staff", types.TenantRoleOwner)
	require.NoError(t, f.svc.CheckDeletable(ctx, "owner"))
}

func TestAccountDeleteRemovesDataAnonymizesAndKeepsOrders(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	u := f.user(t, "u1", "An@Example.com")
	f.user(t, "u2", "other@example.com")
	f.tenant(t, 10, "Phòng Pháp chế")
	f.member(t, 10, "u1", types.TenantRoleMember)
	f.member(t, 10, "u2", types.TenantRoleAdmin)
	f.tenant(t, 20, "Cá nhân An") // run alone, empty → deleted
	f.member(t, 20, "u1", types.TenantRoleAdmin)
	f.tenant(t, 30, "Cá nhân An có KB chia sẻ") // run alone; a shared KB stays → organization kept
	f.member(t, 30, "u1", types.TenantRoleAdmin)
	f.tenant(t, 40, "Cá nhân An có KB riêng") // run alone; its private KB goes → organization deleted
	f.member(t, 40, "u1", types.TenantRoleAdmin)
	for _, kb := range []types.KnowledgeBase{
		{ID: "kb-priv30", Name: "Riêng 30", TenantID: 30, OwnerTenantID: 30, Visibility: types.KBVisibilityTenant},
		{ID: "kb-shared30", Name: "Chia sẻ 30", TenantID: 30, OwnerTenantID: 30, Visibility: types.KBVisibilityTenant},
		{ID: "kb-public30", Name: "Công khai 30", TenantID: 30, OwnerTenantID: 30, Visibility: types.KBVisibilityPublished},
		{ID: "kb-priv40", Name: "Riêng 40", TenantID: 40, OwnerTenantID: 40, Visibility: types.KBVisibilityTenant},
		{ID: "kb-org10", Name: "Của tổ chức 10", TenantID: 10, OwnerTenantID: 10, Visibility: types.KBVisibilityTenant},
	} {
		require.NoError(t, f.db.Create(&kb).Error)
	}
	require.NoError(t, f.db.Exec("INSERT INTO kb_access_grants (id, kb_id, grantee_tenant_id, status) VALUES ('g1', 'kb-shared30', 10, 'approved')").Error)

	// the dialog shows beforehand what goes and what stays
	preview, err := f.svc.Preview(ctx, "u1")
	require.NoError(t, err)
	require.Len(t, preview.Tenants, 3)
	for _, pt := range preview.Tenants {
		if pt.ID == 30 {
			require.Len(t, pt.DeleteKBs, 1)
			require.Equal(t, "kb-priv30", pt.DeleteKBs[0].ID)
			reasons := map[string]string{}
			for _, k := range pt.KeepKBs {
				reasons[k.ID] = k.Reason
			}
			require.Equal(t, map[string]string{"kb-shared30": KBKeptShared, "kb-public30": KBKeptPublic}, reasons)
		}
	}

	now := time.Now()
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk1", UserID: "u1", Token: "t", TokenType: "access_token", ExpiresAt: now.Add(time.Hour)}).Error)
	require.NoError(t, f.db.Create(&types.UserEmailToken{ID: "e1", UserID: "u1", Purpose: types.EmailTokenReset, TokenHash: "h", ExpiresAt: now.Add(time.Hour)}).Error)
	s1 := &types.Session{TenantID: 10, UserID: "u1", Title: "của An"} // BeforeCreate picks the id
	s2 := &types.Session{TenantID: 10, UserID: "u2", Title: "của người khác"}
	require.NoError(t, f.db.Create(s1).Error)
	require.NoError(t, f.db.Create(s2).Error)
	m1 := &types.Message{SessionID: s1.ID, Role: "user", Content: "bí mật", KnowledgeID: "chat-k1",
		Images: types.MessageImages{{URL: "minio://chat/img1.png"}, {URL: "https://example.com/x.png"}}}
	require.NoError(t, f.db.Create(m1).Error)
	require.NoError(t, f.db.Exec("INSERT INTO resource_bindings (id, owner_type, owner_id) VALUES ('b1', 'message', ?), ('b2', 'temporary_document', 'd1'), ('b3', 'message', 'other')", m1.ID).Error)
	require.NoError(t, f.db.Exec("INSERT INTO document_workspaces (id, tenant_id, session_id, user_id, original_ref, current_ref) VALUES ('w1', 10, ?, 'u1', 'resource://orig', 'resource://cur')", s1.ID).Error)
	require.NoError(t, f.db.Exec("INSERT INTO document_workspace_texts (workspace_id, content) VALUES ('w1', 'văn bản')").Error)
	require.NoError(t, f.db.Exec("INSERT INTO resource_bindings (id, owner_type, owner_id) VALUES ('b4', 'document_workspace', 'w1')").Error)
	require.NoError(t, f.db.Exec("INSERT INTO answer_quality_reviews (message_id, kind) VALUES (?, 'x')", m1.ID).Error)
	require.NoError(t, f.db.Exec("INSERT INTO abbreviation_typo_feedback (id, session_id) VALUES ('tf1', ?)", s1.ID).Error)
	require.NoError(t, f.db.Create(&types.Message{SessionID: s2.ID, Role: "user", Content: "khác"}).Error)
	require.NoError(t, f.db.Create(&types.TemporaryDocument{ID: "d1", TenantID: 10, SessionID: s1.ID, ResourceRef: "resource://up1",
		FileName: "a.pdf", FileType: "pdf", ExpiresAt: now.Add(time.Hour)}).Error)
	require.NoError(t, f.db.Create(&types.UserNotification{ID: "n1", UserID: "u1", Kind: "x", DedupeKey: "k1"}).Error)
	require.NoError(t, f.db.Create(&types.MemoryItem{ID: "mi1", TenantID: 10, SubjectID: "web_user:u1", Kind: "fact", Content: "thích trà"}).Error)
	require.NoError(t, f.db.Create(&types.MemoryItem{ID: "mi2", TenantID: 10, SubjectID: "web_user:u2", Kind: "fact", Content: "khác"}).Error)
	require.NoError(t, f.db.Create(&types.UsageOrder{ID: "o1", OrderCode: "WR1", ScopeType: "user", ScopeID: "u1", CreatedBy: "u1", Status: "paid"}).Error)
	require.NoError(t, f.db.Create(&types.TenantInvitation{TenantID: 10, InviteeUserID: "u1", Role: types.TenantRoleMember,
		Status: types.TenantInvitationStatusPending, ExpiresAt: now.Add(time.Hour)}).Error)
	require.NoError(t, f.db.Create(&types.UsageSeat{SubscriptionID: "sub1", UserID: "u1"}).Error)
	require.NoError(t, f.db.Create(&types.MCPUserToken{ID: "mt1", UserID: "u1", TokenHash: "h1"}).Error)
	require.NoError(t, f.db.Create(&types.MCPUserToken{ID: "mt2", UserID: "u2", TokenHash: "h2"}).Error)

	res, err := f.svc.DeleteAccount(ctx, u.ID)
	require.NoError(t, err)

	// own data gone, other people's untouched
	require.Zero(t, count(t, f.db, &types.Session{}, "user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.Message{}, "session_id = ?", s1.ID))
	require.Equal(t, int64(1), count(t, f.db, &types.Message{}, "session_id = ?", s2.ID))
	require.Zero(t, count(t, f.db, &types.TemporaryDocument{}, "id = ?", "d1"))
	require.Zero(t, count(t, f.db, &types.UserNotification{}, "user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.MemoryItem{}, "subject_id = ?", "web_user:u1"))
	require.Equal(t, int64(1), count(t, f.db, &types.MemoryItem{}, "subject_id = ?", "web_user:u2"))
	require.Zero(t, count(t, f.db, &types.AuthToken{}, "user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.UserEmailToken{}, "user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.TenantMember{}, "user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.TenantInvitation{}, "invitee_user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.UsageSeat{}, "user_id = ?", "u1"))
	require.Zero(t, count(t, f.db, &types.MCPUserToken{}, "user_id = ?", "u1"))
	require.Equal(t, int64(1), count(t, f.db, &types.MCPUserToken{}, "user_id = ?", "u2"))
	require.Equal(t, int64(1), res.Removed["messages"])
	require.Equal(t, int64(3), res.Removed["resource_bindings"], "bindings of the person's message, upload and workspace only")
	require.Equal(t, int64(1), res.Removed["document_workspaces"])
	require.Equal(t, int64(1), res.Removed["document_workspace_texts"])
	require.Equal(t, int64(1), res.Removed["answer_quality_reviews"])
	require.Equal(t, int64(1), res.Removed["abbreviation_typo_feedback"])

	// side state of the chats released like a session delete, in the
	// session's organization, with the chat-history knowledge
	require.Equal(t, []string{"chat-k1"}, f.sessions.purged[s1.ID])
	require.Equal(t, uint64(10), f.sessions.tenantCtx[s1.ID])
	require.NotContains(t, f.sessions.purged, s2.ID)

	// FK users.tenant_id → tenants(id): the anonymized row holds NULL, not 0
	var nullTenant int64
	require.NoError(t, f.db.Raw("SELECT COUNT(*) FROM users WHERE id = ? AND tenant_id IS NULL", "u1").Scan(&nullTenant).Error)
	require.Equal(t, int64(1), nullTenant)

	// billing kept, pointing at the anonymized row
	require.Equal(t, int64(1), count(t, f.db, &types.UsageOrder{}, "id = ? AND created_by = ?", "o1", "u1"))

	// anonymized + soft-deleted
	var row types.User
	require.NoError(t, f.db.Unscoped().Where("id = ?", "u1").Take(&row).Error)
	require.Equal(t, "deleted-u1", row.Username)
	require.Equal(t, "deleted-u1@deleted.invalid", row.Email)
	require.Empty(t, row.Avatar)
	require.False(t, row.IsActive)
	require.False(t, row.TwoFactorEnabled)
	require.Empty(t, row.TOTPSecret)
	require.True(t, row.DeletedAt.Valid)
	require.Error(t, bcrypt.CompareHashAndPassword([]byte(row.PasswordHash), []byte("Passw0rd!")))

	// files of the chats and the avatar removed; web links left alone
	require.ElementsMatch(t, []string{"resource://up1", "resource://orig", "resource://cur", "minio://chat/img1.png", "minio://avatars/u1.png"}, f.files.deleted)

	// personal organizations: private KBs deleted as the person (their
	// admin role there), shared/public ones kept; the organization goes
	// once it holds no KB
	require.ElementsMatch(t, []string{"kb-priv30", "kb-priv40"}, f.kbs.deleted)
	for _, c := range f.kbs.callers {
		require.Equal(t, "u1", c.UserID)
		require.Equal(t, types.TenantRoleAdmin, c.Role)
	}
	require.Len(t, res.KBsKept, 2)
	require.ElementsMatch(t, []uint64{20, 40}, res.TenantsDeleted)
	require.Len(t, res.TenantsKept, 1)
	require.Equal(t, uint64(30), res.TenantsKept[0].ID)
	require.Equal(t, int64(1), count(t, f.db, &types.KnowledgeBase{}, "id = ? AND deleted_at IS NULL", "kb-org10"), "a shared organization's KB stays")
	require.Equal(t, int64(1), count(t, f.db, &types.Tenant{}, "id = ? AND deleted_at IS NULL", 10), "the shared organization stays")

	// the address can register again
	users := repository.NewUserRepository(f.db)
	_, err = users.GetUserByEmail(ctx, "an@example.com")
	require.Error(t, err, "the deleted account no longer answers to the address")
	hash, _ := bcrypt.GenerateFromPassword([]byte("x"), bcrypt.MinCost)
	require.NoError(t, f.db.Create(&types.User{ID: "u3", Username: "u1", Email: "an@example.com", PasswordHash: string(hash), IsActive: true}).Error,
		"same name and address register again")

	// deleting twice: not found
	_, err = f.svc.DeleteAccount(ctx, "u1")
	require.ErrorIs(t, err, ErrAccountNotFound)
}
