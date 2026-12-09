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
		planRepo, &refundPlanSvc{repo: planRepo}, users, members, mailTenantRepo{}, notifs, audit, nil, nil, nil).(*usageRefundService)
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
	t.Run("a later paid plan order on the package", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, nil)
		start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
		end := types.SubscriptionEndVN(start, 1)
		e.order(t, "o2", types.UsageScopeUser, "u-me", "sub-me", 49000, end, types.SubscriptionEndVN(end, 1), start.Add(time.Hour), nil)
		q, _ := e.svc.Quote(ctx, refundMe, "o1")
		require.Equal(t, types.UsageRefundRefusedLaterOrder, q.Reason)
		require.Contains(t, q.Message, "WRO2")
	})
	t.Run("legacy order without its period", func(t *testing.T) {
		e := newRefundEnv(t)
		e.personal(t, func(o *types.UsageOrder) { o.PeriodStartsAt, o.ResultEndsAt = nil, nil })
		q, _ := e.svc.Quote(ctx, refundMe, "o1")
		require.Equal(t, types.UsageRefundRefusedLegacy, q.Reason)
	})
}

// A personal package is charged in the person's "user" counters and, in
// the public portal, in their "guest" counters: both are used tokens.
func TestRefundCountsPortalTurnsOfAPersonalPackage(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	e.use(t, types.UsageScopeGuest, "u-me", "2026-11-12", 96_362)
	e.use(t, types.UsageScopeUser, "u-me", "2026-11-13", 903_638)
	q, err := e.svc.Quote(ctx, refundMe, "o1")
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, q.Breakdown.UsedTokens)
	require.EqualValues(t, 36750, q.Breakdown.AmountVND)
	require.Equal(t, []string{types.UsageScopeUser, types.UsageScopeGuest}, q.Breakdown.CountedScopes)

	// a buyer with no Tổ chức works in the public portal (its hidden tenant,
	// no role): their own package is theirs to refund
	guest := types.UsageRefundActor{UserID: "u-me", TenantID: 10012}
	r, err := e.svc.Request(ctx, guest, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
	list, err := e.svc.ListForScope(ctx, guest, types.UsageScopeUser, "u-me")
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, err = e.svc.PostMessage(ctx, guest, r.ID, types.UsageRefundMessageInput{Body: "xin hoàn"})
	require.NoError(t, err)
}

// Add-on and seat orders paid on the package after the plan order are
// refunded with it at the same ratio (a seat order adds its seats' tokens
// for its own time); approval marks every one refunded, so none counts as
// paid time again (plan-change credit, the last paid plan order).
func TestRefundTakesTheAddonAndSeatOrdersWithThePlanOrder(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.plan(t, "p", monthTokens4M, types.UsagePlanScopeTenant, types.UsageModeSeat)
	start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	end := types.SubscriptionEndVN(start, 1)
	e.sub(t, "sub-t", types.UsageScopeTenant, "10003", "p", start, end, 3)
	e.order(t, "o1", types.UsageScopeTenant, "10003", "sub-t", 98000, start, end, start, func(o *types.UsageOrder) {
		o.Mode, o.Seats = types.UsageModeSeat, 2
	})
	// one seat for the second half of the period (from 25/11 VN)
	seatStart := types.EndOfDayVN(time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC))
	e.order(t, "o2", types.UsageScopeTenant, "10003", "sub-t", 25000, seatStart, end, start.Add(time.Hour), func(o *types.UsageOrder) {
		o.Kind, o.Seats = types.UsageOrderKindSeats, 1
	})
	e.order(t, "o3", types.UsageScopeTenant, "10003", "sub-t", 27000, start, end, start.Add(2*time.Hour), func(o *types.UsageOrder) {
		o.Kind = types.UsageOrderKindAddon
	})
	q, err := e.svc.Quote(ctx, refundAdmin, "o2")
	require.NoError(t, err)
	require.Equal(t, types.UsageRefundRefusedKind, q.Reason, "a dependent order goes with its plan order")

	days := int64(types.CalendarDaysVN(start, end))
	seatTokens := 4_000_000 * int64(types.CalendarDaysVN(seatStart, end)) / days
	e.use(t, types.UsageScopeTenant, "10003", "2026-11-15", 2_000_000)
	q, err = e.svc.Quote(ctx, refundAdmin, "o1")
	require.NoError(t, err)
	require.True(t, q.Eligible, q.Message)
	b := q.Breakdown
	require.Len(t, b.Dependents, 2)
	require.EqualValues(t, 98000+25000+27000, b.PaidVND)
	require.EqualValues(t, 8_000_000+seatTokens, b.IncludedTokens)
	want, _ := proRataRefund(150000, 8_000_000+seatTokens, 2_000_000)
	require.Equal(t, want, b.AmountVND)

	r, err := e.svc.Request(ctx, refundAdmin, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	var orders []types.UsageOrder
	require.NoError(t, e.db.Order("id").Find(&orders).Error)
	for _, o := range orders {
		require.NotNil(t, o.RefundedAt, o.OrderCode)
		require.Equal(t, r.ID, *o.RefundID)
	}
	// no paid time left on the package for credit or seat pricing
	billing := &usageBillingService{repo: repository.NewUsageBillingRepository(e.db), now: func() time.Time { return e.now }}
	var sub types.UsageSubscription
	require.NoError(t, e.db.Where("id = ?", "sub-t").First(&sub).Error)
	last, err := billing.lastPaidPlanOrder(ctx, &sub)
	require.NoError(t, err)
	require.Nil(t, last)
	sub.Status = types.UsageSubscriptionActive
	line, err := billing.planCreditLine(ctx, &sub, "Gói", e.now)
	require.NoError(t, err)
	require.EqualValues(t, 0, line.AmountVND, "a refunded order is not credited again")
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

// A renewal paid ahead: its own months have not started; approval moves
// the package end back and keeps the earlier paid time. What the renewal
// paid for the current period (seats added now) stays in use and is not
// refunded; add-on time after the old end goes. The earlier order is
// refundable afterwards.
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
	// 5 seats × 49.000 for the next month + 3 added seats for the rest of
	// this one (proration 40.000), half off with a promo
	e.order(t, "o2", types.UsageScopeTenant, "10003", "sub-t", 142500, mid, end, start.Add(48*time.Hour), func(o *types.UsageOrder) {
		o.Mode, o.Seats, o.PricedSeats = types.UsageModeSeat, 5, &priced
		o.SubtotalVND, o.ProrationVND, o.DiscountVND = 285000, 40000, 142500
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
	require.EqualValues(t, 20000, q.Breakdown.KeptVND, "the added seats' proration after the promo stays")
	require.EqualValues(t, 122500, q.Breakdown.AmountVND)

	r, err := e.svc.Request(ctx, refundAdmin, "o2", types.UsageRefundRequest{})
	require.NoError(t, err)
	for i := 0; i < 5; i++ {
		require.NoError(t, e.db.Create(&types.UsageSeat{SubscriptionID: "sub-t", UserID: uuid.NewString()}).Error)
	}
	r, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	var sub types.UsageSubscription
	require.NoError(t, e.db.Where("id = ?", "sub-t").First(&sub).Error)
	require.Equal(t, types.UsageSubscriptionActive, sub.Status)
	require.True(t, sub.EndsAt.Equal(mid), "the end goes back to the earlier paid end")
	require.Equal(t, 5, sub.Seats, "the seats paid for this period stay until then")
	var addon types.UsageSubscriptionAddon
	require.NoError(t, e.db.Where("subscription_id = ? AND agent_id = ?", "sub-t", "a1").First(&addon).Error)
	require.True(t, addon.EndsAt.Equal(mid), "add-on time after the old end goes")

	// no dead end: the earlier order is refundable now
	q, err = e.svc.Quote(ctx, refundAdmin, "o1")
	require.NoError(t, err)
	require.True(t, q.Eligible, q.Message)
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
	require.Equal(t, types.UsageRefundRefusedPayoutMissing, refusalReason(t, err))
	// another admin of the Tổ chức sets the account: the others hear of it
	v, err := e.svc.PostMessage(ctx, refundAdmin2, r.ID, types.UsageRefundMessageInput{
		BankName: "BIDV", AccountNo: "123456789", AccountName: "SO TU PHAP"})
	require.NoError(t, err)
	require.Equal(t, "admin2", v.PayoutSetByName)
	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT1", TransferredAt: "2026-11-19"})
	require.Equal(t, "refund_transfer_date_invalid", refusalReason(t, err), "a transfer before the approval")
	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT1"})
	require.NoError(t, err)

	var actions []types.AuditAction
	for _, row := range e.audit.rows {
		actions = append(actions, row.Action)
		require.Equal(t, "usage_refund", row.TargetType)
		require.Equal(t, r.ID, row.TargetID)
	}
	require.Equal(t, []types.AuditAction{types.AuditActionRefundRequested, types.AuditActionRefundApproved,
		types.AuditActionRefundMessage, types.AuditActionRefundMessage, types.AuditActionRefundPaid}, actions)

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
	require.Len(t, events("u-admin"), 4)  // approved, SuperAdmin message, account changed, paid
	require.Len(t, events("u-admin2"), 4) // requested, approved, SuperAdmin message, paid
	require.Contains(t, strings.Join(events("u-admin"), "|"), "Tài khoản nhận tiền")
	require.Empty(t, events("u-member"))
}

// Telegram gets no free text and no account: codes, amount, link. A second
// request of the order the same day is not alerted again.
func TestRefundTelegramAlertsCarryNoFreeText(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	tg := newTelegramEnv(t)
	tg.link(t, 501, "admin1")
	e.svc.alerts = tg.alerts
	e.personal(t, nil)
	first, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{Reason: "nhầm-gói-bí-mật"})
	require.NoError(t, err)
	_, err = e.svc.Cancel(ctx, refundMe, first.ID, types.UsageRefundDecision{})
	require.NoError(t, err)
	r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{Reason: "lần-hai"})
	require.NoError(t, err)
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	_, err = e.svc.PostMessage(ctx, refundMe, r.ID, types.UsageRefundMessageInput{
		Body: "nội-dung-riêng", BankName: "BIDV", AccountNo: "5210192524", AccountName: "NGUYEN VAN A"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(tg.messages(t)) == 2 }, 3*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	msgs := tg.messages(t)
	require.Len(t, msgs, 2, "one request alert per order and day")
	all := ""
	for _, m := range msgs {
		all += m.Text
	}
	require.Contains(t, all, first.RefundCode)
	require.Contains(t, all, "tài khoản nhận tiền")
	for _, secret := range []string{"5210192524", "NGUYEN VAN A", "nội-dung-riêng", "nhầm-gói-bí-mật", "lần-hai"} {
		require.NotContains(t, all, secret)
	}
	for _, row := range e.audit.rows {
		require.NotContains(t, string(row.Details), "nhầm-gói-bí-mật")
		require.NotContains(t, string(row.Details), "5210192524")
	}
}

// At most UsageRefundMaxRequestsPerOrder requests per order.
func TestRefundRequestLimit(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	for i := 0; i < types.UsageRefundMaxRequestsPerOrder; i++ {
		r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
		require.NoError(t, err)
		_, err = e.svc.Cancel(ctx, refundMe, r.ID, types.UsageRefundDecision{})
		require.NoError(t, err)
	}
	_, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.Equal(t, types.UsageRefundRefusedLimit, refusalReason(t, err))
}

// A SuperAdmin cannot approve a refund of a package of theirs; another can.
func TestRefundSelfApprovalRefused(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	start := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	end := types.SubscriptionEndVN(start, 1)
	e.plan(t, "pt", monthTokens4M, types.UsagePlanScopeTenant, types.UsageModePool)
	e.sub(t, "sub-t", types.UsageScopeTenant, "10003", "pt", start, end, 0)
	e.order(t, "ot", types.UsageScopeTenant, "10003", "sub-t", 99000, start, end, start, nil)
	r, err := e.svc.Request(ctx, refundAdmin, "ot", types.UsageRefundRequest{})
	require.NoError(t, err)
	// u-admin2 administers the Tổ chức (working elsewhere now) and is a SuperAdmin
	_, err = e.svc.Approve(ctx, types.UsageRefundActor{UserID: "u-admin2", SuperAdmin: true, TenantID: 10000}, r.ID)
	require.Equal(t, types.UsageRefundRefusedSelf, refusalReason(t, err))
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
}

// Thirty days after a refund closed its bank details are cleared; amount
// and transfer reference stay.
func TestRefundPayoutDetailsPurgedAfterClosing(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	_, err = e.svc.PostMessage(ctx, refundMe, r.ID, types.UsageRefundMessageInput{BankName: "BIDV", AccountNo: "5210192524", AccountName: "A",
		Body: "STK 0123 4567 89 nhé, đơn 2026"})
	require.NoError(t, err)
	_, err = e.svc.MarkPaid(ctx, refundSuper, r.ID, types.UsageRefundPayment{TransferRef: "FT9"})
	require.NoError(t, err)
	e.svc.now = time.Now
	n, err := e.svc.PurgeClosedPayoutDetails(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "not before 30 days")
	// updated_at is stamped by the database layer with the real clock
	later := time.Now().AddDate(0, 0, types.UsageRefundPayoutRetentionDays+1)
	e.svc.now = func() time.Time { return later }
	n, err = e.svc.PurgeClosedPayoutDetails(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	var got types.UsageRefund
	require.NoError(t, e.db.Where("id = ?", r.ID).First(&got).Error)
	require.Empty(t, got.PayoutAccountNo)
	require.Equal(t, "FT9", got.TransferRef)
	require.EqualValues(t, 49000, got.AmountVND)
	var msg types.UsageRefundMessage
	require.NoError(t, e.db.Where("refund_id = ?", r.ID).First(&msg).Error)
	require.Empty(t, msg.AccountNo)
	require.Equal(t, "STK [đã ẩn] nhé, đơn 2026", msg.Body, "account numbers typed in the text are masked, short numbers stay")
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

// A renewal whose own months have started: what it paid for the period
// before them (seats added then) was used then and is never refunded; an
// add-on bought before the renewal's start goes to manual handling, one
// bought after is refunded with it.
func TestRefundOfAStartedRenewalKeepsItsCurrentPeriodPart(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*refundEnv, time.Time) {
		e := newRefundEnv(t)
		e.plan(t, "p", monthTokens4M, types.UsagePlanScopeTenant, types.UsageModeSeat)
		prev := time.Date(2026, 10, 10, 3, 0, 0, 0, time.UTC)
		start := types.SubscriptionEndVN(prev, 1)
		end := types.SubscriptionEndVN(start, 1)
		e.sub(t, "sub-t", types.UsageScopeTenant, "10003", "p", prev, end, 5)
		e.order(t, "o1", types.UsageScopeTenant, "10003", "sub-t", 98000, prev, start, prev, func(o *types.UsageOrder) {
			o.Mode, o.Seats = types.UsageModeSeat, 2
		})
		priced := 2
		// paid on 1/11 for the month from 11/11, + 3 seats for the rest of
		// the old month (proration 40.000), half off
		e.order(t, "o2", types.UsageScopeTenant, "10003", "sub-t", 142500, start, end, time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC),
			func(o *types.UsageOrder) {
				o.Mode, o.Seats, o.PricedSeats = types.UsageModeSeat, 5, &priced
				o.SubtotalVND, o.ProrationVND, o.DiscountVND = 285000, 40000, 142500
			})
		return e, start
	}
	t.Run("kept part", func(t *testing.T) {
		e, _ := setup(t)
		q, err := e.svc.Quote(ctx, refundAdmin, "o2")
		require.NoError(t, err)
		require.True(t, q.Eligible, q.Message)
		require.Equal(t, types.UsageRefundEndNow, q.Breakdown.EndMode)
		require.EqualValues(t, 20000, q.Breakdown.KeptVND)
		require.EqualValues(t, 122500, q.Breakdown.PaidVND)
	})
	t.Run("add-on bought before the renewal started", func(t *testing.T) {
		e, start := setup(t)
		e.order(t, "o3", types.UsageScopeTenant, "10003", "sub-t", 27000, start, start.AddDate(0, 1, 0),
			time.Date(2026, 11, 5, 3, 0, 0, 0, time.UTC), func(o *types.UsageOrder) { o.Kind = types.UsageOrderKindAddon })
		q, err := e.svc.Quote(ctx, refundAdmin, "o2")
		require.NoError(t, err)
		require.Equal(t, types.UsageRefundRefusedManual, q.Reason)
		require.Contains(t, q.Message, "WRO3")
	})
	t.Run("add-on bought after the renewal started", func(t *testing.T) {
		e, start := setup(t)
		e.order(t, "o3", types.UsageScopeTenant, "10003", "sub-t", 27000, start, start.AddDate(0, 1, 0),
			time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC), func(o *types.UsageOrder) { o.Kind = types.UsageOrderKindAddon })
		q, err := e.svc.Quote(ctx, refundAdmin, "o2")
		require.NoError(t, err)
		require.True(t, q.Eligible, q.Message)
		require.Len(t, q.Breakdown.Dependents, 1)
	})
}

// The request limit stops a buyer asking again and again, not a SuperAdmin
// opening one for them.
func TestRefundRequestLimitDoesNotBindASuperAdmin(t *testing.T) {
	ctx := context.Background()
	e := newRefundEnv(t)
	e.personal(t, nil)
	for i := 0; i < types.UsageRefundMaxRequestsPerOrder; i++ {
		r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{})
		require.NoError(t, err)
		_, err = e.svc.Cancel(ctx, refundMe, r.ID, types.UsageRefundDecision{})
		require.NoError(t, err)
	}
	r, err := e.svc.Request(ctx, refundSuper, "o1", types.UsageRefundRequest{})
	require.NoError(t, err)
	require.True(t, r.ByAdmin)
}
