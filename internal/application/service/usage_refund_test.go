package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// refundPlanSvc ends packages through the plan repository (what the plan
// service's UpdateSubscription writes).
type refundPlanSvc struct {
	interfaces.UsagePlanService
	repo interfaces.UsagePlanRepository
}

func (p *refundPlanSvc) UpdateSubscription(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	if err := p.repo.UpdateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return &types.UsageSubscriptionView{UsageSubscription: sub}, nil
}

type refundEnv struct {
	db     *gorm.DB
	svc    *usageRefundService
	audit  *recordingAudit
	now    time.Time
	notifs interfaces.UserNotificationRepository
}

var (
	refundMe     = types.UsageRefundActor{UserID: "u-me"}
	refundOther  = types.UsageRefundActor{UserID: "u-other"}
	refundSuper  = types.UsageRefundActor{UserID: "u-super", SuperAdmin: true}
	refundAdmin  = types.UsageRefundActor{UserID: "u-admin", TenantID: 10003, TenantAdmin: true}
	refundMember = types.UsageRefundActor{UserID: "u-member", TenantID: 10003}
	refundAdmin2 = types.UsageRefundActor{UserID: "u-admin2", TenantID: 10003, TenantAdmin: true}
)

func newRefundEnv(t *testing.T) *refundEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&types.UsagePlan{}, &types.UsageSubscription{}, &types.UsageSubscriptionAddon{},
		&types.UsageSeat{}, &types.UsageOrder{}, &types.UsageCounter{}, &types.UsageRefund{}, &types.UsageRefundMessage{},
		&types.UserNotification{}))
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX ux_refund_open ON usage_refunds (order_id)
		WHERE status IN ('requested', 'awaiting_payout_info')`).Error)
	planRepo := repository.NewUsagePlanRepository(db)
	notifs := repository.NewUserNotificationRepository(db)
	audit := &recordingAudit{}
	users := &mailUserRepo{users: map[string]*types.User{
		"u-me": {ID: "u-me", Username: "me", IsActive: true}, "u-other": {ID: "u-other", Username: "other", IsActive: true},
		"u-admin": {ID: "u-admin", Username: "admin", IsActive: true}, "u-admin2": {ID: "u-admin2", Username: "admin2", IsActive: true},
		"u-member": {ID: "u-member", Username: "member", IsActive: true}, "u-super": {ID: "u-super", Username: "super", IsActive: true},
	}}
	members := &mailMemberRepo{byTenant: map[uint64][]*types.TenantMember{10003: {
		{UserID: "u-admin", TenantID: 10003, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive},
		{UserID: "u-admin2", TenantID: 10003, Role: types.TenantRoleAdmin, Status: types.TenantMemberStatusActive},
		{UserID: "u-member", TenantID: 10003, Role: types.TenantRoleMember, Status: types.TenantMemberStatusActive},
	}}}
	now := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC) // 10h00 VN
	svc := NewUsageRefundService(repository.NewUsageRefundRepository(db), repository.NewUsageBillingRepository(db),
		planRepo, &refundPlanSvc{repo: planRepo}, users, members, mailTenantRepo{}, notifs, audit, nil).(*usageRefundService)
	svc.now = func() time.Time { return now }
	return &refundEnv{db: db, svc: svc, audit: audit, now: now, notifs: notifs}
}

func (e *refundEnv) plan(t *testing.T, id string, limits types.UsageLimits, scope, mode string) {
	t.Helper()
	require.NoError(t, e.db.Create(&types.UsagePlan{ID: id, Code: id, Name: "Gói " + id, ScopeKind: scope, Mode: mode,
		Limits: limits, IsActive: true, PriceVND: 49000}).Error)
}

func (e *refundEnv) sub(t *testing.T, id, scopeType, scopeID, planID string, start, end time.Time, seats int) {
	t.Helper()
	mode := types.UsageModePool
	if seats > 0 {
		mode = types.UsageModeSeat
	}
	require.NoError(t, e.db.Omit("Plan").Create(&types.UsageSubscription{ID: id, ScopeType: scopeType, ScopeID: scopeID,
		PlanID: planID, Mode: mode, Seats: seats, StartsAt: start, EndsAt: &end, Status: types.UsageSubscriptionActive}).Error)
}

// order stores a paid plan order of subID for [start, end).
func (e *refundEnv) order(t *testing.T, id, scopeType, scopeID, subID string, total int64, start, end, paid time.Time, edit func(*types.UsageOrder)) {
	t.Helper()
	o := &types.UsageOrder{ID: id, OrderCode: "WR" + strings.ToUpper(id), ScopeType: scopeType, ScopeID: scopeID,
		PlanID: "p", PlanName: "Gói cơ bản", Mode: types.UsageModePool, Months: 1, TotalVND: total, SubtotalVND: total,
		Status: types.UsageOrderPaid, Kind: types.UsageOrderKindPlan, CreatedBy: scopeID, PaidAt: &paid,
		SubscriptionID: &subID, PeriodStartsAt: &start, ResultEndsAt: &end, CreatedAt: paid, UpdatedAt: paid}
	if edit != nil {
		edit(o)
	}
	require.NoError(t, e.db.Create(o).Error)
}

func (e *refundEnv) use(t *testing.T, scopeType, scopeID, day string, tokens int64) {
	t.Helper()
	require.NoError(t, e.db.Create(&types.UsageCounter{ScopeType: scopeType, ScopeID: scopeID,
		Metric: types.UsageMetricTokens, PeriodKey: day, Value: tokens}).Error)
}

var monthTokens4M = types.UsageLimits{{Metric: types.UsageMetricTokens, Period: types.UsagePeriodMonth, Limit: 4_000_000}}

// personal: user u-me, package sub-me (10/11 → 10/12), order o1 49.000 đ.
func (e *refundEnv) personal(t *testing.T, edit func(*types.UsageOrder)) {
	t.Helper()
	e.plan(t, "p", monthTokens4M, types.UsagePlanScopeUser, types.UsageModePool)
	start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	end := types.SubscriptionEndVN(start, 1)
	e.sub(t, "sub-me", types.UsageScopeUser, "u-me", "p", start, end, 0)
	e.order(t, "o1", types.UsageScopeUser, "u-me", "sub-me", 49000, start, end, start, edit)
}

func refusalReason(t *testing.T, err error) string {
	t.Helper()
	var app *apperrors.AppError
	require.True(t, errors.As(err, &app), "want an AppError, got %v", err)
	if d, ok := app.Details.(map[string]any); ok {
		r, _ := d["reason"].(string)
		return r
	}
	return ""
}

func TestRefundAmountIsProRataToTokensUsed(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		used   []int64
		edit   func(*types.UsageOrder)
		amount int64
		paid   int64
	}{
		// 1M of 4M used: 3/4 of 49.000
		{name: "quarter used", used: []int64{600_000, 400_000}, amount: 36750, paid: 49000},
		{name: "zero usage", amount: 49000, paid: 49000},
		{name: "over usage", used: []int64{5_000_000}, amount: 0, paid: 49000},
		// a 50 % promo: 24.500 transferred; a plan-change credit of 10.000 was paid earlier
		{name: "paid after promo and credit", used: []int64{2_000_000},
			edit: func(o *types.UsageOrder) {
				o.DiscountVND, o.TotalVND, o.CreditVND, o.PromoCode = 24500, 24500, 10000, "HUE50"
			}, amount: 17250, paid: 34500},
		// floor: 49.000 × (4M − 1) / 4M = 48.999,98…
		{name: "floored", used: []int64{1}, amount: 48999, paid: 49000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newRefundEnv(t)
			e.personal(t, c.edit)
			for i, u := range c.used {
				e.use(t, types.UsageScopeUser, "u-me", []string{"2026-11-12", "2026-11-19"}[i], u)
			}
			// another person's tokens and a month row never count
			e.use(t, types.UsageScopeUser, "u-other", "2026-11-12", 3_000_000)
			e.use(t, types.UsageScopeUser, "u-me", "2026-11", 9_000_000)
			// usage before the order's time does not count
			e.use(t, types.UsageScopeUser, "u-me", "2026-11-09", 3_000_000)
			q, err := e.svc.Quote(ctx, refundMe, "o1")
			require.NoError(t, err)
			require.True(t, q.Eligible, q.Message)
			require.Equal(t, c.paid, q.Breakdown.PaidVND)
			require.EqualValues(t, 4_000_000, q.Breakdown.IncludedTokens)
			require.Equal(t, c.amount, q.Breakdown.AmountVND)
			require.LessOrEqual(t, q.Breakdown.UsedRatio, 1.0)
			require.Equal(t, types.UsageRefundEndNow, q.Breakdown.EndMode)
		})
	}
}

func TestRefundRefusedWithoutTokenQuota(t *testing.T) {
	ctx := context.Background()
	for name, limits := range map[string]types.UsageLimits{
		"questions only": {{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodMonth, Limit: 500}},
		"unlimited":      {{Metric: types.UsageMetricTokens, Period: types.UsagePeriodMonth, Limit: 0}},
		"no limits":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			e := newRefundEnv(t)
			e.plan(t, "p", limits, types.UsagePlanScopeUser, types.UsageModePool)
			start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
			end := types.SubscriptionEndVN(start, 1)
			e.sub(t, "sub-me", types.UsageScopeUser, "u-me", "p", start, end, 0)
			e.order(t, "o1", types.UsageScopeUser, "u-me", "sub-me", 49000, start, end, start, nil)
			q, err := e.svc.Quote(ctx, refundMe, "o1")
			require.NoError(t, err)
			require.False(t, q.Eligible)
			require.Equal(t, types.UsageRefundRefusedNoQuota, q.Reason)
			_, err = e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
			require.Equal(t, types.UsageRefundRefusedNoQuota, refusalReason(t, err))
		})
	}
}

func TestRefundRefusedOrders(t *testing.T) {
	ctx := context.Background()
	t.Run("add-on order", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, func(o *types.UsageOrder) { o.Kind = types.UsageOrderKindAddon })
		q, err := e.svc.Quote(ctx, refundMe, "o1")
		require.NoError(t, err)
		require.Equal(t, types.UsageRefundRefusedKind, q.Reason)
	})
	t.Run("free order", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, func(o *types.UsageOrder) { o.TotalVND = 0 })
		q, _ := e.svc.Quote(ctx, refundMe, "o1")
		require.Equal(t, types.UsageRefundRefusedNothingPaid, q.Reason)
	})
	t.Run("not paid", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, func(o *types.UsageOrder) { o.Status = types.UsageOrderPending })
		q, _ := e.svc.Quote(ctx, refundMe, "o1")
		require.Equal(t, types.UsageRefundRefusedNotPaid, q.Reason)
	})
	t.Run("package ended", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, nil)
		require.NoError(t, e.db.Model(&types.UsageSubscription{}).Where("id = ?", "sub-me").
			Update("status", types.UsageSubscriptionCancelled).Error)
		q, _ := e.svc.Quote(ctx, refundMe, "o1")
		require.Equal(t, types.UsageRefundRefusedNoSub, q.Reason)
	})
	t.Run("a later paid order on the package", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, nil)
		start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
		end := types.SubscriptionEndVN(start, 1)
		e.order(t, "o2", types.UsageScopeUser, "u-me", "sub-me", 99000, start, end, start.Add(time.Hour),
			func(o *types.UsageOrder) { o.Kind = types.UsageOrderKindAddon })
		q, _ := e.svc.Quote(ctx, refundMe, "o1")
		require.Equal(t, types.UsageRefundRefusedLaterOrder, q.Reason)
		require.Contains(t, q.Message, "WRO2")
	})
}

// The whole flow: request, one open refund per order, approval recomputes
// and ends the package, the requester gives payout details, the SuperAdmin
// marks it paid; illegal transitions are refused.
func TestRefundStateMachine(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	e.use(t, types.UsageScopeUser, "u-me", "2026-11-12", 1_000_000)

	r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{Reason: "không dùng nữa"})
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundRequested, r.Status)
	require.EqualValues(t, 36750, r.AmountVND)
	require.True(t, strings.HasPrefix(r.RefundCode, "HT"))

	_, err = e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.Equal(t, types.UsageRefundRefusedOpen, refusalReason(t, err))
	q, err := e.svc.Quote(ctx, refundMe, "o1")
	require.NoError(t, err)
	require.False(t, q.Eligible)
	require.NotNil(t, q.Open)

	// not approved yet: no payout, no payment
	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT1"})
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err))
	_, err = e.svc.Reject(ctx, refundSuper, r.ID, types.UsageRefundDecision{})
	require.Error(t, err, "a rejection needs a reason")

	// more usage since the request: approval recomputes (2M of 4M)
	e.use(t, types.UsageScopeUser, "u-me", "2026-11-19", 1_000_000)
	r, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundAwaitingPayoutInfo, r.Status)
	require.EqualValues(t, 24500, r.AmountVND)
	require.EqualValues(t, 2_000_000, r.Breakdown.UsedTokens)
	var sub types.UsageSubscription
	require.NoError(t, e.db.Where("id = ?", "sub-me").First(&sub).Error)
	require.Equal(t, types.UsageSubscriptionCancelled, sub.Status, "approval ends the package")
	require.Contains(t, sub.Note, r.RefundCode)

	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err))
	_, err = e.svc.Reject(ctx, refundSuper, r.ID, types.UsageRefundDecision{Reason: "x"})
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err))
	// the requester may withdraw only an undecided request
	_, err = e.svc.Cancel(ctx, refundMe, r.ID, types.UsageRefundDecision{})
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err))

	// payout details: an account number needs the bank and the holder
	_, err = e.svc.PostMessage(ctx, refundMe, r.ID, types.UsageRefundMessageInput{AccountNo: "0123456789"})
	require.Equal(t, "refund_account_incomplete", refusalReason(t, err))
	r, err = e.svc.PostMessage(ctx, refundMe, r.ID, types.UsageRefundMessageInput{
		Body: "Nhờ chuyển giúp", BankName: "BIDV", AccountNo: "0123 456 789", AccountName: "NGUYEN VAN A"})
	require.NoError(t, err)
	require.Equal(t, "0123456789", r.PayoutAccountNo)
	require.NotNil(t, r.PayoutInfoAt)
	require.Len(t, r.Messages, 1)
	require.Equal(t, types.UsageRefundAuthorRequester, r.Messages[0].AuthorRole)
	sum, err := e.svc.Summary(ctx, refundSuper)
	require.NoError(t, err)
	require.EqualValues(t, 1, sum.Held)
	require.EqualValues(t, 24500, sum.HeldVND)
	require.EqualValues(t, 1, sum.AwaitingAdmin)

	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{})
	require.Error(t, err, "a transfer reference is required")
	r, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT2611", TransferredAt: "2026-11-20"})
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundPaid, r.Status)
	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT2611"})
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err))
	_, err = e.svc.Cancel(ctx, refundSuper, r.ID, types.UsageRefundDecision{Reason: "x"})
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err))
	_, err = e.svc.PostMessage(ctx, refundMe, r.ID, types.UsageRefundMessageInput{Body: "cảm ơn"})
	require.Equal(t, types.UsageRefundRefusedState, refusalReason(t, err), "the thread closes with the refund")
	// refunded once: no second refund of the order
	_, err = e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.Error(t, err)

	sum, err = e.svc.Summary(ctx, refundSuper)
	require.NoError(t, err)
	require.EqualValues(t, 0, sum.Held)
}

func TestRefundRejectedOrWithdrawnCanBeAskedAgain(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
	r, err = e.svc.Reject(ctx, refundSuper, r.ID, types.UsageRefundDecision{Reason: "đã dùng gần hết"})
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundRejected, r.Status)
	var sub types.UsageSubscription
	require.NoError(t, e.db.Where("id = ?", "sub-me").First(&sub).Error)
	require.Equal(t, types.UsageSubscriptionActive, sub.Status, "a rejection leaves the package")

	r2, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
	r2, err = e.svc.Cancel(ctx, refundMe, r2.ID, types.UsageRefundDecision{})
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundCancelled, r2.Status)
	_, err = e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
}

// A renewal paid ahead: its time has not started, nothing of it is used;
// approval moves the package end back and keeps the earlier paid time,
// the renewal's add-on time and added seats with it.
func TestRefundOfARenewalPaidAheadRewindsThePackage(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.plan(t, "p", monthTokens4M, types.UsagePlanScopeTenant, types.UsageModeSeat)
	start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	mid := types.SubscriptionEndVN(start, 1)
	end := types.SubscriptionEndVN(mid, 1)
	e.sub(t, "sub-t", types.UsageScopeTenant, "10003", "p", start, end, 5)
	e.order(t, "o1", types.UsageScopeTenant, "10003", "sub-t", 98000, start, mid, start, func(o *types.UsageOrder) {
		o.Mode, o.Seats = types.UsageModeSeat, 2
	})
	priced := 2
	e.order(t, "o2", types.UsageScopeTenant, "10003", "sub-t", 245000, mid, end, start.Add(48*time.Hour), func(o *types.UsageOrder) {
		o.Mode, o.Seats, o.PricedSeats = types.UsageModeSeat, 5, &priced
	})
	addonEnd := end
	require.NoError(t, e.db.Create(&types.UsageSubscriptionAddon{SubscriptionID: "sub-t", AgentID: "a1", EndsAt: &addonEnd}).Error)
	e.use(t, types.UsageScopeTenant, "10003", "2026-11-15", 1_000_000)

	q, err := e.svc.Quote(ctx, refundAdmin, "o1")
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundRefusedLaterOrder, q.Reason, "the renewal comes first")

	q, err = e.svc.Quote(ctx, refundAdmin, "o2")
	require.NoError(t, err)
	require.True(t, q.Eligible, q.Message)
	require.Equal(t, types.UsageRefundEndRewind, q.Breakdown.EndMode)
	require.EqualValues(t, 0, q.Breakdown.UsedTokens)
	require.EqualValues(t, 5, q.Breakdown.Units)
	require.EqualValues(t, 20_000_000, q.Breakdown.IncludedTokens)
	require.EqualValues(t, 245000, q.Breakdown.AmountVND)

	r, err := e.svc.Request(ctx, refundAdmin, "o2", types.UsageRefundRequest{})
	require.NoError(t, err)
	// five seats assigned: the renewal's three added seats must go first
	for i := 0; i < 5; i++ {
		require.NoError(t, e.db.Create(&types.UsageSeat{SubscriptionID: "sub-t", UserID: uuid.NewString()}).Error)
	}
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.Equal(t, types.UsageRefundRefusedSeatsAssigned, refusalReason(t, err))
	require.NoError(t, e.db.Exec("DELETE FROM usage_seats WHERE user_id IN (SELECT user_id FROM usage_seats LIMIT 3)").Error)

	r, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	var sub types.UsageSubscription
	require.NoError(t, e.db.Where("id = ?", "sub-t").First(&sub).Error)
	require.Equal(t, types.UsageSubscriptionActive, sub.Status)
	require.True(t, sub.EndsAt.Equal(mid), "the end goes back to the earlier paid end")
	require.Equal(t, 2, sub.Seats)
	var addon types.UsageSubscriptionAddon
	require.NoError(t, e.db.Where("subscription_id = ? AND agent_id = ?", "sub-t", "a1").First(&addon).Error)
	require.True(t, addon.EndsAt.Equal(mid), "add-on time the renewal added goes too")
}

func TestRefundAccess(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	end := types.SubscriptionEndVN(start, 1)
	require.NoError(t, e.db.Create(&types.UsagePlan{ID: "pt", Code: "pt", Name: "Tổ chức", ScopeKind: "tenant",
		Mode: types.UsageModePool, Limits: monthTokens4M, IsActive: true}).Error)
	e.sub(t, "sub-t", types.UsageScopeTenant, "10003", "pt", start, end, 0)
	e.order(t, "ot", types.UsageScopeTenant, "10003", "sub-t", 99000, start, end, start, nil)

	// who may ask: the person, the Tổ chức's admins, a SuperAdmin
	for _, c := range []struct {
		who   types.UsageRefundActor
		order string
		ok    bool
	}{
		{refundMe, "o1", true}, {refundOther, "o1", false}, {refundAdmin, "o1", false}, {refundSuper, "o1", true},
		{refundAdmin, "ot", true}, {refundMember, "ot", false}, {refundMe, "ot", false}, {refundSuper, "ot", true},
	} {
		_, err := e.svc.Quote(ctx, c.who, c.order)
		if c.ok {
			require.NoError(t, err, "%s %s", c.who.UserID, c.order)
			continue
		}
		var app *apperrors.AppError
		require.True(t, errors.As(err, &app))
		require.Equal(t, apperrors.ErrNotFound, app.Code, "%s %s", c.who.UserID, c.order)
		_, err = e.svc.Request(ctx, c.who, c.order, types.UsageRefundRequest{})
		require.Error(t, err)
	}

	r, err := e.svc.Request(ctx, refundAdmin, "ot", types.UsageRefundRequest{Reason: "đổi gói"})
	require.NoError(t, err)
	// only a SuperAdmin decides
	for _, who := range []types.UsageRefundActor{refundAdmin, refundAdmin2, refundMe} {
		_, err = e.svc.Approve(ctx, who, r.ID)
		require.Error(t, err)
		_, err = e.svc.MarkPaid(ctx, who, r.ID, types.UsageRefundPayment{TransferRef: "x"})
		require.Error(t, err)
		_, err = e.svc.Reject(ctx, who, r.ID, types.UsageRefundDecision{Reason: "x"})
		require.Error(t, err)
		_, err = e.svc.List(ctx, who, types.UsageRefundFilter{})
		require.Error(t, err)
	}
	// the thread: the Tổ chức's admins and the SuperAdmins only
	_, err = e.svc.PostMessage(ctx, refundAdmin2, r.ID, types.UsageRefundMessageInput{Body: "bổ sung"})
	require.NoError(t, err)
	later := e.now.Add(time.Minute)
	e.svc.now = func() time.Time { return later }
	v, err := e.svc.PostMessage(ctx, refundSuper, r.ID, types.UsageRefundMessageInput{Body: "đã nhận", AccountNo: "999999"})
	require.NoError(t, err)
	require.Empty(t, v.PayoutAccountNo, "a SuperAdmin's message carries no payout details")
	for _, who := range []types.UsageRefundActor{refundMember, refundMe, refundOther} {
		_, err = e.svc.Get(ctx, who, r.ID)
		require.Error(t, err)
		_, err = e.svc.PostMessage(ctx, who, r.ID, types.UsageRefundMessageInput{Body: "xin chào"})
		require.Error(t, err)
		list, err := e.svc.ListForScope(ctx, who, types.UsageScopeTenant, "10003")
		require.NoError(t, err)
		require.Empty(t, list)
	}
	got, err := e.svc.Get(ctx, refundAdmin, r.ID)
	require.NoError(t, err)
	require.Len(t, got.Messages, 2)
	require.Equal(t, "Quản trị hệ thống", got.Messages[1].AuthorName, "the buyer side does not see which SuperAdmin")
	require.Empty(t, got.Messages[1].AuthorID)
}

func TestRefundNotifiesAndAudits(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	end := types.SubscriptionEndVN(start, 1)
	e.plan(t, "pt", monthTokens4M, types.UsagePlanScopeTenant, types.UsageModePool)
	e.sub(t, "sub-t", types.UsageScopeTenant, "10003", "pt", start, end, 0)
	e.order(t, "ot", types.UsageScopeTenant, "10003", "sub-t", 99000, start, end, start, nil)

	r, err := e.svc.Request(ctx, refundAdmin, "ot", types.UsageRefundRequest{})
	require.NoError(t, err)
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	_, err = e.svc.PostMessage(ctx, refundSuper, r.ID, types.UsageRefundMessageInput{Body: "Gửi số tài khoản nhé"})
	require.NoError(t, err)
	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT1"})
	require.NoError(t, err)

	var actions []types.AuditAction
	for _, row := range e.audit.rows {
		actions = append(actions, row.Action)
		require.Equal(t, "usage_refund", row.TargetType)
		require.Equal(t, r.ID, row.TargetID)
	}
	require.Equal(t, []types.AuditAction{types.AuditActionRefundRequested, types.AuditActionRefundApproved,
		types.AuditActionRefundMessage, types.AuditActionRefundPaid}, actions)

	// the Tổ chức's admins hear of every step; the one who asked not of
	// their own request; plain members never
	events := func(user string) []string {
		list, err := e.notifs.List(ctx, user, false, nil, 50)
		require.NoError(t, err)
		var out []string
		for _, n := range list {
			require.Equal(t, types.UserNotificationRefundUpdate, n.Kind)
			out = append(out, n.Title)
		}
		return out
	}
	require.Len(t, events("u-admin"), 3)
	require.Len(t, events("u-admin2"), 4)
	require.Empty(t, events("u-member"))
}

func TestRefundTelegramAlertsKeepAccountNumbersOut(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	tg := newTelegramEnv(t)
	tg.link(t, 501, "admin1")
	e.svc.alerts = tg.alerts
	e.personal(t, nil)
	r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{Reason: "nhầm gói"})
	require.NoError(t, err)
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	_, err = e.svc.PostMessage(ctx, refundMe, r.ID, types.UsageRefundMessageInput{
		Body: "tài khoản của tôi", BankName: "BIDV", AccountNo: "5210192524", AccountName: "NGUYEN VAN A"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(tg.messages(t)) == 2 }, 3*time.Second, 20*time.Millisecond)
	kinds := map[string]string{}
	for _, m := range tg.messages(t) {
		kinds[m.Kind] = m.Text
	}
	require.Contains(t, kinds[types.TelegramAlertRefundRequested], r.RefundCode)
	require.Contains(t, kinds[types.TelegramAlertRefundMessage], "thông tin tài khoản")
	require.NotContains(t, kinds[types.TelegramAlertRefundMessage], "5210192524")
}

func TestProRataRefundBigNumbers(t *testing.T) {
	// 36 months of a 10 000-seat plan: paid × included overflows int64
	paid, included := int64(10_000_000_000), int64(8_000_000*36*10_000)
	amount, ratio := proRataRefund(paid, included, included/4)
	require.Equal(t, int64(7_500_000_000), amount)
	require.InDelta(t, 0.25, ratio, 1e-9)
	amount, _ = proRataRefund(paid, included, 0)
	require.Equal(t, paid, amount)
}
