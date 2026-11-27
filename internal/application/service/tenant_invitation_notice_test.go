package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// recordingNotices keeps the notices an invitation flow writes.
type recordingNotices struct {
	interfaces.UserNotificationRepository
	created []*types.UserNotification
	closed  []string
}

func (r *recordingNotices) Create(_ context.Context, n *types.UserNotification) (bool, error) {
	r.created = append(r.created, n)
	return true, nil
}

func (r *recordingNotices) CloseByDedupeKey(_ context.Context, userID, key string, _ time.Time) error {
	r.closed = append(r.closed, userID+"|"+key)
	return nil
}

// inviteTenants serves organizations by id; a missing id is a deleted one.
type inviteTenants struct {
	interfaces.TenantRepository
	tenants map[uint64]*types.Tenant
}

func (r *inviteTenants) GetTenantByID(_ context.Context, id uint64) (*types.Tenant, error) {
	if t, ok := r.tenants[id]; ok {
		return t, nil
	}
	return nil, apprepo.ErrTenantNotFound // what tenantRepository returns
}

type inviteUsers struct {
	interfaces.UserRepository
	users map[string]*types.User
}

func (r *inviteUsers) GetUserByID(_ context.Context, id string) (*types.User, error) {
	if u, ok := r.users[id]; ok {
		return u, nil
	}
	return nil, errors.New("not found")
}

func newNoticeInvitationSvc() (interfaces.TenantInvitationService, *recordingNotices, *inviteTenants) {
	memberSvc, _ := newServiceWithRepo()
	notices := &recordingNotices{}
	tenants := &inviteTenants{tenants: map[uint64]*types.Tenant{
		1:     {ID: 1, Name: "Sở Tư pháp", Kind: types.TenantKindWorkspace},
		10012: {ID: 10012, Name: "Tra cứu công khai", Kind: types.TenantKindPublicPortal},
	}}
	users := &inviteUsers{users: map[string]*types.User{
		"u-admin": {ID: "u-admin", Username: "Nguyễn Văn A"},
		"u-bob":   {ID: "u-bob", Username: "Trần B"},
	}}
	return NewTenantInvitationService(newFakeInvitationRepo(), memberSvc, nil, notices, tenants, users), notices, tenants
}

// The invitee is told in the app who invited them, to which organization
// and that their own space stays; the inviter hears the answer.
func TestInvitationNoticesInviteeAndInviter(t *testing.T) {
	ctx := context.Background()
	svc, notices, _ := newNoticeInvitationSvc()
	admin := "u-admin"
	inv, err := svc.Create(ctx, 1, "u-bob", types.TenantRoleMember, &admin, "")
	require.NoError(t, err)
	require.Len(t, notices.created, 1)
	n := notices.created[0]
	require.Equal(t, "u-bob", n.UserID)
	require.Equal(t, types.UserNotificationOrgInvitation, n.Kind)
	require.Equal(t, types.OrgInvitationsPath, n.Link)
	require.Contains(t, n.Title, "Sở Tư pháp")
	require.Contains(t, n.Body, "Nguyễn Văn A")
	require.Contains(t, n.Body, "Cá nhân")
	var payload types.UserNotificationOrgInvitationPayload
	require.NoError(t, json.Unmarshal(n.Payload, &payload))
	require.Equal(t, inv.ID, payload.InvitationID)
	require.Equal(t, uint64(1), payload.TenantID)
	// the invitation and its notice last 3 days
	require.WithinDuration(t, time.Now().Add(types.OrgInvitationTTL), inv.ExpiresAt, time.Minute)
	require.NotNil(t, n.ExpiresAt)
	require.True(t, n.ExpiresAt.Equal(inv.ExpiresAt))

	_, err = svc.Accept(ctx, inv.ID, "u-bob")
	require.NoError(t, err)
	require.Contains(t, notices.closed, fmt.Sprintf("u-bob|org_invitation:%d", inv.ID), "the answered invitation's notice is closed")
	require.Len(t, notices.created, 2)
	answer := notices.created[1]
	require.Equal(t, "u-admin", answer.UserID)
	require.Equal(t, types.UserNotificationOrgInvitationAnswered, answer.Kind)
	require.Contains(t, answer.Title, "Trần B")
	require.Contains(t, answer.Title, "đồng ý")

	// a declined invitation is reported too
	inv2, err := svc.Create(ctx, 1, "u-carol", types.TenantRoleMember, &admin, "")
	require.NoError(t, err)
	require.NoError(t, svc.Decline(ctx, inv2.ID, "u-carol"))
	last := notices.created[len(notices.created)-1]
	require.Equal(t, "u-admin", last.UserID)
	require.Contains(t, last.Title, "từ chối")
	require.NotNil(t, last.ExpiresAt)

	// a revoked invitation's notice is closed too
	inv3, err := svc.Create(ctx, 1, "u-dan", types.TenantRoleMember, &admin, "")
	require.NoError(t, err)
	require.NoError(t, svc.Revoke(ctx, inv3.ID))
	require.Contains(t, notices.closed, fmt.Sprintf("u-dan|org_invitation:%d", inv3.ID))
}

// A SuperAdmin-made admin is told, and a pending invitation of theirs to the
// same organization is settled.
func TestInvitationNotifyAdminAssigned(t *testing.T) {
	ctx := context.Background()
	svc, notices, _ := newNoticeInvitationSvc()
	admin := "u-admin"
	inv, err := svc.Create(ctx, 1, "u-bob", types.TenantRoleMember, &admin, "")
	require.NoError(t, err)

	svc.NotifyAdminAssigned(ctx, 1, "u-bob", &admin)
	last := notices.created[len(notices.created)-1]
	require.Equal(t, types.UserNotificationOrgAdminAssigned, last.Kind)
	require.Equal(t, "u-bob", last.UserID)
	require.Contains(t, last.Title, "Sở Tư pháp")
	require.Contains(t, last.Body, "Nguyễn Văn A")
	require.NotNil(t, last.ExpiresAt)
	require.Contains(t, notices.closed, fmt.Sprintf("u-bob|org_invitation:%d", inv.ID))
	got, err := svc.GetByID(ctx, inv.ID)
	require.NoError(t, err)
	require.Equal(t, types.TenantInvitationStatusRevoked, got.Status, "superseded, not accepted as a member")

	// assigned again later (e.g. after a removal): a new notice, not dropped
	svc.NotifyAdminAssigned(ctx, 1, "u-bob", &admin)
	again := notices.created[len(notices.created)-1]
	require.Equal(t, types.UserNotificationOrgAdminAssigned, again.Kind)
	require.NotEqual(t, last.DedupeKey, again.DedupeKey)
}

// Nobody is invited to, or joins, an organization that is gone or hidden.
func TestInvitationDeletedOrHiddenTenant(t *testing.T) {
	ctx := context.Background()
	svc, notices, tenants := newNoticeInvitationSvc()
	_, err := svc.Create(ctx, 99, "u-bob", types.TenantRoleMember, nil, "")
	require.ErrorIs(t, err, ErrInvitationTenantGone)
	_, err = svc.Create(ctx, 10012, "u-bob", types.TenantRoleMember, nil, "")
	require.ErrorIs(t, err, ErrInvitationTenantGone)
	_, _, err = svc.CreateShareLink(ctx, 99, types.TenantRoleMember, nil, "")
	require.ErrorIs(t, err, ErrInvitationTenantGone)
	require.Empty(t, notices.created)

	inv, err := svc.Create(ctx, 1, "u-bob", types.TenantRoleMember, nil, "")
	require.NoError(t, err)
	_, token, err := svc.CreateShareLink(ctx, 1, types.TenantRoleMember, nil, "")
	require.NoError(t, err)

	delete(tenants.tenants, 1) // the organization is deleted
	_, err = svc.Accept(ctx, inv.ID, "u-bob")
	require.ErrorIs(t, err, ErrInvitationTenantGone)
	_, err = svc.LookupByToken(ctx, token)
	require.ErrorIs(t, err, ErrInvitationTokenInvalid)
	_, err = svc.AcceptByToken(ctx, token, "u-dave")
	require.ErrorIs(t, err, ErrInvitationTokenInvalid)
}
