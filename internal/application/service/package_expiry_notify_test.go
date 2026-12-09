package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type packageNoticeFixture struct {
	n       *PackageExpiryNotifier
	store   *memEmailStore
	notices interfaces.UserNotificationRepository
	now     time.Time
}

func newPackageNoticeFixture(t *testing.T) *packageNoticeFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.UserNotification{}))
	f := &packageNoticeFixture{store: &memEmailStore{claims: map[string]*types.EmailNotification{}},
		notices: repository.NewUserNotificationRepository(db), now: vnTime(t, "2027-01-01 22:00")}
	users := &mailUserRepo{users: map[string]*types.User{
		"admin":    {ID: "admin", IsActive: true},
		"admin2":   {ID: "admin2", IsActive: false},
		"member":   {ID: "member", IsActive: true},
		"personal": {ID: "personal", IsActive: true},
		"sa":       {ID: "sa", IsActive: true, IsSystemAdmin: true},
	}}
	members := &mailMemberRepo{byTenant: map[uint64][]*types.TenantMember{
		7: {
			{UserID: "admin", TenantID: 7, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive},
			{UserID: "admin2", TenantID: 7, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive},
			{UserID: "member", TenantID: 7, Role: types.TenantRoleMember, Status: types.TenantMemberStatusActive},
		},
	}}
	f.n = NewPackageExpiryNotifier(f.store, users, members, mailTenantRepo{}, f.notices)
	f.n.now = func() time.Time { return f.now }
	return f
}

func (f *packageNoticeFixture) list(t *testing.T, userID string) []*types.UserNotification {
	t.Helper()
	rows, err := f.notices.List(context.Background(), userID, false, nil, 50)
	require.NoError(t, err)
	return rows
}

// Notices follow the email thresholds (no office hours, no SMTP needed),
// go to whoever can renew (the owner, the active Tổ chức admins — never a
// member), once per threshold, then once when the package has ended.
func TestPackageExpiryNotices(t *testing.T) {
	f := newPackageNoticeFixture(t)
	ctx := context.Background()
	f.store.subs = []*types.UsageSubscription{
		// last day 10/01: 10 usable days left on 01/01 → the 14-day notice
		{ID: "sub-t", ScopeType: types.UsageScopeTenant, ScopeID: "7", PlanID: "p-basic", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-11"), Plan: &types.UsagePlan{Name: "Gói cơ bản", PriceVND: 49000, IsActive: true}},
		// last day 29/01: nothing due yet
		{ID: "sub-u", ScopeType: types.UsageScopeUser, ScopeID: "personal", PlanID: "p-go", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-30"), Plan: &types.UsagePlan{Name: "Go", PriceVND: 1}},
		// never: the SuperAdmin package
		{ID: "sub-sa", ScopeType: types.UsageScopeUser, ScopeID: "sa", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-05"), Plan: &types.UsagePlan{Code: types.UsageSystemAdminPlanCode}},
	}
	n, err := f.n.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	rows := f.list(t, "admin")
	require.Len(t, rows, 1)
	require.Equal(t, types.UserNotificationPackageExpiring, rows[0].Kind)
	require.Equal(t, uint64(7), rows[0].TenantID)
	require.Equal(t, "Gói cơ bản của Tổ chức Sở Tư pháp sắp hết hạn (còn 10 ngày)", rows[0].Title)
	require.Contains(t, rows[0].Body, "10/01/2027")
	require.Equal(t, "/platform/system/workspace/billing?plan=p-basic&scope=tenant", rows[0].Link)
	var p types.UserNotificationPackageExpiryPayload
	require.NoError(t, json.Unmarshal(rows[0].Payload, &p))
	require.Equal(t, 10, p.DaysLeft)
	require.Equal(t, "Sở Tư pháp", p.OrgName)
	require.Equal(t, "tenant", p.ScopeType)
	require.Empty(t, f.list(t, "member"), "members cannot renew")
	require.Empty(t, f.list(t, "admin2"), "inactive accounts are skipped")
	require.Empty(t, f.list(t, "sa"))

	// again the same day: nothing more
	n, err = f.n.Run(ctx)
	require.NoError(t, err)
	require.Zero(t, n)

	// 04/01: 7 usable days → the 7-day notice; 10/01: the last day
	f.now = vnTime(t, "2027-01-04 08:00")
	_, err = f.n.Run(ctx)
	require.NoError(t, err)
	f.now = vnTime(t, "2027-01-10 08:00")
	_, err = f.n.Run(ctx)
	require.NoError(t, err)
	rows = f.list(t, "admin")
	require.Len(t, rows, 3)
	require.Equal(t, "Gói cơ bản của Tổ chức Sở Tư pháp sắp hết hạn (hôm nay là ngày cuối)", rows[0].Title)
	require.Contains(t, rows[1].Title, "còn 7 ngày")

	// 11/01: ended without a renewal → the "ended" notice, once
	f.now = vnTime(t, "2027-01-11 09:00")
	_, err = f.n.Run(ctx)
	require.NoError(t, err)
	_, err = f.n.Run(ctx)
	require.NoError(t, err)
	rows = f.list(t, "admin")
	require.Len(t, rows, 4)
	require.Equal(t, types.UserNotificationPackageExpired, rows[0].Kind)
	require.Equal(t, "Gói cơ bản của Tổ chức Sở Tư pháp đã hết hạn", rows[0].Title)
	require.NoError(t, json.Unmarshal(rows[0].Payload, &p))
	require.Zero(t, p.DaysLeft)

	// a renewal moves the end: the new period is told afresh
	f.store.subs[0].EndsAt = endsVN(t, "2027-01-20")
	f.now = vnTime(t, "2027-01-12 09:00")
	_, err = f.n.Run(ctx)
	require.NoError(t, err)
	rows = f.list(t, "admin")
	require.Len(t, rows, 5)
	require.Equal(t, types.UserNotificationPackageExpiring, rows[0].Kind)
}

// A personal package: its owner is told; a plan that is not sold (the
// sign-up gift) links to the page without a plan.
func TestPackageExpiryNoticePersonalGift(t *testing.T) {
	f := newPackageNoticeFixture(t)
	f.store.subs = []*types.UsageSubscription{
		{ID: "sub-g", ScopeType: types.UsageScopeUser, ScopeID: "personal", PlanID: "p-gift", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-01"), Plan: &types.UsagePlan{Name: "Gói chào mừng"}},
	}
	n, err := f.n.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	rows := f.list(t, "personal")
	require.Len(t, rows, 1)
	require.Equal(t, types.UserNotificationPackageExpired, rows[0].Kind)
	require.Equal(t, "Gói chào mừng đã hết hạn", rows[0].Title)
	require.Equal(t, uint64(0), rows[0].TenantID)
	require.Equal(t, "/platform/system/workspace/billing?scope=user", rows[0].Link)
}

// stubPaidBilling returns the views it is given from the paid paths.
type stubPaidBilling struct {
	interfaces.UsageBillingService
	order   *types.UsageOrderView
	payment *types.UsagePaymentResult
}

func (s *stubPaidBilling) ConfirmOrder(context.Context, string, string) (*types.UsageOrderView, error) {
	return s.order, nil
}

func (s *stubPaidBilling) CreateOrder(context.Context, types.UsageQuoteRequest, string, string) (*types.UsageOrderView, error) {
	return s.order, nil
}

func (s *stubPaidBilling) RecordPayment(context.Context, types.UsagePaymentWebhookRequest, []byte) (*types.UsagePaymentResult, error) {
	return s.payment, nil
}

func (s *stubPaidBilling) ReopenOrder(context.Context, string, bool) (*types.UsageOrderView, error) {
	return s.order, nil
}

func paidOrder(kind, status, scopeType, scopeID string) *types.UsageOrderView {
	return &types.UsageOrderView{UsageOrder: &types.UsageOrder{OrderCode: "WRTEST", Kind: kind, Status: status,
		ScopeType: scopeType, ScopeID: scopeID}}
}

// A paid plan order (any paid path) reads the expiry notices about its
// scope's package, for everyone told; other scopes, add-on / seat orders
// and unpaid ones leave them. The next period is told afresh.
func TestPaidPlanOrderReadsPackageNotices(t *testing.T) {
	f := newPackageNoticeFixture(t)
	ctx := context.Background()
	f.store.subs = []*types.UsageSubscription{
		{ID: "sub-t", ScopeType: types.UsageScopeTenant, ScopeID: "7", PlanID: "p", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-11"), Plan: &types.UsagePlan{Name: "Cơ bản"}},
		{ID: "sub-u", ScopeType: types.UsageScopeUser, ScopeID: "personal", PlanID: "p", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-05"), Plan: &types.UsagePlan{Name: "Go"}},
	}
	_, err := f.n.Run(ctx)
	require.NoError(t, err)
	unread := func(user string) int {
		rows, err := f.notices.List(ctx, user, true, nil, 50)
		require.NoError(t, err)
		return len(rows)
	}
	require.Equal(t, 1, unread("admin"))
	require.Equal(t, 1, unread("personal"))

	stub := &stubPaidBilling{}
	billing := NewBillingPackageNotices(stub, f.n)
	// not paid, an add-on, seats, another scope: nothing read
	for _, o := range []*types.UsageOrderView{
		paidOrder(types.UsageOrderKindPlan, types.UsageOrderPending, "tenant", "7"),
		paidOrder(types.UsageOrderKindAddon, types.UsageOrderPaid, "tenant", "7"),
		paidOrder(types.UsageOrderKindSeats, types.UsageOrderPaid, "tenant", "7"),
		paidOrder(types.UsageOrderKindPlan, types.UsageOrderPaid, "tenant", "70"),
	} {
		stub.order = o
		_, err = billing.ConfirmOrder(ctx, "x", "sa")
		require.NoError(t, err)
	}
	require.Equal(t, 1, unread("admin"))

	// the Tổ chức renewal confirmed: its admins' notice is read, the person's is not
	stub.order = paidOrder(types.UsageOrderKindPlan, types.UsageOrderPaid, "tenant", "7")
	_, err = billing.ConfirmOrder(ctx, "x", "sa")
	require.NoError(t, err)
	require.Zero(t, unread("admin"))
	require.Equal(t, 1, unread("personal"))

	// a webhook resend does not count; the matched transfer does
	order := paidOrder("", types.UsageOrderPaid, "user", "personal") // legacy orders have no kind: a plan
	stub.payment = &types.UsagePaymentResult{Order: order, Duplicate: true,
		Transaction: &types.UsagePaymentTransaction{Status: types.UsagePaymentMatched}}
	_, err = billing.RecordPayment(ctx, types.UsagePaymentWebhookRequest{}, nil)
	require.NoError(t, err)
	require.Equal(t, 1, unread("personal"))
	stub.payment.Duplicate = false
	_, err = billing.RecordPayment(ctx, types.UsagePaymentWebhookRequest{}, nil)
	require.NoError(t, err)
	require.Zero(t, unread("personal"))

	// the renewed period ends later: told again when due
	f.store.subs[1].EndsAt = endsVN(t, "2027-01-10")
	_, err = f.n.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, unread("personal"))
}

// stubPlanService returns the view it is given.
type stubPlanService struct {
	interfaces.UsagePlanService
	view *types.UsageSubscriptionView
}

func (s *stubPlanService) CreateSubscription(context.Context, *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	return s.view, nil
}

func (s *stubPlanService) UpdateSubscription(context.Context, *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	return s.view, nil
}

// A SuperAdmin giving or extending a package by hand reads the scope's
// expiry notices once the package is current; an ended one leaves them.
func TestPackageSetByHandReadsNotices(t *testing.T) {
	f := newPackageNoticeFixture(t)
	ctx := context.Background()
	f.store.subs = []*types.UsageSubscription{
		{ID: "sub-u", ScopeType: types.UsageScopeUser, ScopeID: "personal", PlanID: "p", Status: types.UsageSubscriptionActive,
			EndsAt: endsVN(t, "2027-01-01"), Plan: &types.UsagePlan{Name: "Go"}},
	}
	_, err := f.n.Run(ctx)
	require.NoError(t, err)
	unread := func() int {
		rows, err := f.notices.List(ctx, "personal", true, nil, 50)
		require.NoError(t, err)
		return len(rows)
	}
	require.Equal(t, 1, unread())

	stub := &stubPlanService{}
	svc := NewPlanPackageNotices(stub, f.n).(*planPackageNotices)
	svc.now = func() time.Time { return f.now }
	still := endsVN(t, "2027-01-01") // still ended
	stub.view = &types.UsageSubscriptionView{UsageSubscription: &types.UsageSubscription{ID: "sub-u", ScopeType: "user",
		ScopeID: "personal", Status: types.UsageSubscriptionActive, StartsAt: f.now.AddDate(0, -1, 0), EndsAt: still}}
	_, err = svc.UpdateSubscription(ctx, &types.UsageSubscription{})
	require.NoError(t, err)
	require.Equal(t, 1, unread())

	later := endsVN(t, "2027-02-01")
	stub.view.EndsAt = later
	_, err = svc.UpdateSubscription(ctx, &types.UsageSubscription{})
	require.NoError(t, err)
	require.Zero(t, unread())
}
