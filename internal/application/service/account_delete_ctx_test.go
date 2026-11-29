package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// ctxKnowledgeRepo answers GetKnowledgeBatch with the rows of its tenant.
type ctxKnowledgeRepo struct {
	interfaces.KnowledgeRepository
	rows []*types.Knowledge
}

func (r *ctxKnowledgeRepo) GetKnowledgeBatch(_ context.Context, tenantID uint64, ids []string) ([]*types.Knowledge, error) {
	var out []*types.Knowledge
	for _, k := range r.rows {
		if k.TenantID == tenantID {
			out = append(out, k)
		}
	}
	return out, nil
}

// ctxKnowledgeService records the context DeleteKnowledgeList runs with:
// executeKnowledgeDelete reads TenantInfoContextKey (tenant row) for chunk,
// row and storage accounting, and dereferences it in a goroutine.
type ctxKnowledgeService struct {
	interfaces.KnowledgeService
	repo        *ctxKnowledgeRepo
	tenantInfo  []*types.Tenant
	tenantIDs   []uint64
	deletedSets [][]string
}

func (s *ctxKnowledgeService) GetRepository() interfaces.KnowledgeRepository { return s.repo }

func (s *ctxKnowledgeService) DeleteKnowledgeList(ctx context.Context, ids []string) error {
	info, _ := types.TenantInfoFromContext(ctx)
	tid, _ := types.TenantIDFromContext(ctx)
	s.tenantInfo = append(s.tenantInfo, info)
	s.tenantIDs = append(s.tenantIDs, tid)
	s.deletedSets = append(s.deletedSets, ids)
	return nil
}

// The real session-service purge and the real deleteReferencedKnowledge
// run in the deleted person's organization, whatever the request carries:
// another organization (a SuperAdmin deleting), or none (the public
// mailed-link confirm, an account without organization).
func TestAccountDeleteChatKnowledgeRunsInTheSessionsOrganization(t *testing.T) {
	requestCtxs := map[string]func() context.Context{
		"other organization": func() context.Context {
			ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(99))
			ctx = context.WithValue(ctx, types.TenantInfoContextKey, &types.Tenant{ID: 99, Name: "SuperAdmin's"})
			return types.WithCaller(ctx, types.Caller{TenantID: 99, UserID: "root", Role: types.TenantRoleAdmin})
		},
		"no organization": context.Background,
	}
	for name, mk := range requestCtxs {
		t.Run(name, func(t *testing.T) {
			f := newAccountDeleteFixture(t)
			f.user(t, "u1", "an@example.com")
			f.tenant(t, 10, "Phòng Pháp chế")
			f.member(t, 10, "u1", types.TenantRoleMember)
			s1 := &types.Session{TenantID: 10, UserID: "u1"}
			require.NoError(t, f.db.Create(s1).Error)
			require.NoError(t, f.db.Create(&types.Message{SessionID: s1.ID, Role: "assistant", Content: "x", KnowledgeID: "chat-k1"}).Error)
			// a session in an organization that no longer exists is skipped
			s2 := &types.Session{TenantID: 77, UserID: "u1"}
			require.NoError(t, f.db.Create(s2).Error)
			require.NoError(t, f.db.Create(&types.Message{SessionID: s2.ID, Role: "assistant", Content: "y", KnowledgeID: "chat-k2"}).Error)

			ks := &ctxKnowledgeService{repo: &ctxKnowledgeRepo{rows: []*types.Knowledge{
				{ID: "chat-k1", TenantID: 10, KnowledgeBaseID: "chat-kb"},
			}}}
			real := &sessionService{knowledgeService: ks}
			f.svc.sessions = real

			_, err := f.svc.DeleteAccount(mk(), "u1")
			require.NoError(t, err)
			require.Len(t, ks.deletedSets, 1, "only the session whose organization loads")
			require.Equal(t, []string{"chat-k1"}, ks.deletedSets[0])
			require.Equal(t, uint64(10), ks.tenantIDs[0])
			require.NotNil(t, ks.tenantInfo[0], "the tenant row is in the context (nil would crash the delete goroutine)")
			require.Equal(t, uint64(10), ks.tenantInfo[0].ID)
		})
	}
}

func TestAccountDeleteRunsWithoutCancel(t *testing.T) {
	f := newAccountDeleteFixture(t)
	f.user(t, "u1", "an@example.com")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the client went away
	_, err := f.svc.DeleteAccount(ctx, "u1")
	require.NoError(t, err)
	require.Zero(t, count(t, f.db, &types.User{}, "id = ? AND deleted_at IS NULL", "u1"))
}
