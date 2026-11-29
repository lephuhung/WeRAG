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

type accountDeleteFixture struct {
	db      *gorm.DB
	svc     *AccountDeletionService
	tenants *deleteTenantStub
	files   *deleteFilesStub
}

func newAccountDeleteFixture(t *testing.T) *accountDeleteFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{}, &types.UserEmailToken{},
		&types.Session{}, &types.Message{}, &types.UserNotification{}, &types.MemoryItem{},
		&types.UsageOrder{}, &types.TenantInvitation{}, &types.UsageSeat{}, &types.TemporaryDocument{},
	))
	f := &accountDeleteFixture{db: db, files: &deleteFilesStub{}}
	f.tenants = &deleteTenantStub{db: db, refuse: map[uint64]error{}}
	f.svc = NewAccountDeletionService(db, f.tenants, f.files)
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
	f.tenant(t, 30, "Cá nhân An có KB") // run alone, still holds a KB → kept
	f.member(t, 30, "u1", types.TenantRoleAdmin)
	f.tenants.refuse[30] = errors.New("organization cannot be deleted while knowledge base \"kb1\" still uses it")

	now := time.Now()
	require.NoError(t, f.db.Create(&types.AuthToken{ID: "tk1", UserID: "u1", Token: "t", TokenType: "access_token", ExpiresAt: now.Add(time.Hour)}).Error)
	require.NoError(t, f.db.Create(&types.UserEmailToken{ID: "e1", UserID: "u1", Purpose: types.EmailTokenReset, TokenHash: "h", ExpiresAt: now.Add(time.Hour)}).Error)
	s1 := &types.Session{TenantID: 10, UserID: "u1", Title: "của An"} // BeforeCreate picks the id
	s2 := &types.Session{TenantID: 10, UserID: "u2", Title: "của người khác"}
	require.NoError(t, f.db.Create(s1).Error)
	require.NoError(t, f.db.Create(s2).Error)
	require.NoError(t, f.db.Create(&types.Message{SessionID: s1.ID, Role: "user", Content: "bí mật",
		Images: types.MessageImages{{URL: "minio://chat/img1.png"}, {URL: "https://example.com/x.png"}}}).Error)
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
	require.Equal(t, int64(1), res.Removed["messages"])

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
	require.ElementsMatch(t, []string{"resource://up1", "minio://chat/img1.png", "minio://avatars/u1.png"}, f.files.deleted)

	// personal organizations
	require.Equal(t, []uint64{20}, res.TenantsDeleted)
	require.Len(t, res.TenantsKept, 1)
	require.Equal(t, uint64(30), res.TenantsKept[0].ID)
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
