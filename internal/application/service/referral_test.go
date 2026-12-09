package service

import (
	"context"
	"errors"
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

type referralSettings struct {
	interfaces.SystemSettingService
	bools map[string]bool
	ints  map[string]int64
}

func (s *referralSettings) GetBool(_ context.Context, key, _ string, def bool) bool {
	if v, ok := s.bools[key]; ok {
		return v
	}
	return def
}

func (s *referralSettings) GetInt(_ context.Context, key, _ string, def int64) int64 {
	if v, ok := s.ints[key]; ok {
		return v
	}
	return def
}

type referralEnv struct {
	db     *gorm.DB
	svc    *referralService
	set    *referralSettings
	users  *mailUserRepo
	notifs interfaces.UserNotificationRepository
}

// migrateReferralTables creates the referral tables (and the partial unique
// index of migration 000214) on a test database.
func migrateReferralTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&types.ReferralCode{}, &types.Referral{}, &types.ReferralLedgerEntry{}))
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX ux_referral_ledger_order_kind ON referral_ledger (order_id, kind)
		WHERE kind IN ('earn', 'reversal')`).Error)
}

func newReferralEnvOn(t *testing.T, db *gorm.DB, now time.Time) *referralEnv {
	t.Helper()
	migrateReferralTables(t, db)
	users := &mailUserRepo{users: map[string]*types.User{
		"u-ref":  {ID: "u-ref", Username: "nguyenvana", Email: "a@x.vn", CreatedAt: now.AddDate(0, -6, 0)},
		"u-new":  {ID: "u-new", Username: "tranthib", Email: "b@x.vn", CreatedAt: now.Add(-24 * time.Hour)},
		"u-old":  {ID: "u-old", Username: "lethic", CreatedAt: now.AddDate(0, 0, -60)},
		"u-paid": {ID: "u-paid", Username: "phamd", CreatedAt: now.Add(-time.Hour)},
		"u1":     {ID: "u1", Username: "buyer1", CreatedAt: now.Add(-time.Hour)},
		"u-me":   {ID: "u-me", Username: "me", CreatedAt: now.Add(-time.Hour)},
	}}
	set := &referralSettings{bools: map[string]bool{types.ReferralEnabledSettingKey: true}, ints: map[string]int64{}}
	notifs := repository.NewUserNotificationRepository(db)
	svc := NewReferralService(repository.NewReferralRepository(db), users, set, notifs).(*referralService)
	svc.now = func() time.Time { return now }
	return &referralEnv{db: db, svc: svc, set: set, users: users, notifs: notifs}
}

func newReferralEnv(t *testing.T, now time.Time) *referralEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&types.UsageOrder{}, &types.UserNotification{}))
	require.NoError(t, db.Exec(`CREATE TABLE users (id VARCHAR(36) PRIMARY KEY, username TEXT, email TEXT)`).Error)
	return newReferralEnvOn(t, db, now)
}

func (e *referralEnv) code(t *testing.T, userID string) string {
	t.Helper()
	s, err := e.svc.Summary(context.Background(), userID)
	require.NoError(t, err)
	require.Len(t, s.Code, types.ReferralCodeLength)
	return s.Code
}

func (e *referralEnv) balance(t *testing.T, userID string) int64 {
	t.Helper()
	sums, err := e.svc.repo.Sums(context.Background(), userID)
	require.NoError(t, err)
	return sums.BalanceVND
}

func (e *referralEnv) entries(t *testing.T, userID, kind string) []*types.ReferralLedgerEntry {
	t.Helper()
	var out []*types.ReferralLedgerEntry
	require.NoError(t, e.db.Where("user_id = ? AND kind = ?", userID, kind).Order("created_at").Find(&out).Error)
	return out
}

func (e *referralEnv) credit(t *testing.T, userID string, amount int64) {
	t.Helper()
	_, err := e.svc.Adjust(context.Background(), userID, amount, "test", "sa")
	require.NoError(t, err)
}

// refReason is details.reason of an AppError (string or any maps).
func refReason(t *testing.T, err error) string {
	t.Helper()
	var app *apperrors.AppError
	require.True(t, errors.As(err, &app), "want an AppError, got %v", err)
	switch d := app.Details.(type) {
	case map[string]string:
		return d["reason"]
	case map[string]any:
		r, _ := d["reason"].(string)
		return r
	}
	return ""
}

func TestReferralBindRefusals(t *testing.T) {
	now := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	e := newReferralEnv(t, now)
	ctx := context.Background()
	refCode := e.code(t, "u-ref")
	require.Equal(t, refCode, e.code(t, "u-ref"), "one code per account")

	e.set.bools[types.ReferralEnabledSettingKey] = false
	_, err := e.svc.Bind(ctx, "u-new", refCode)
	require.Equal(t, types.ReferralReasonDisabled, refReason(t, err))
	require.False(t, e.svc.CheckCode(ctx, refCode), "disabled: no code is valid")
	e.set.bools[types.ReferralEnabledSettingKey] = true
	require.True(t, e.svc.CheckCode(ctx, " "+refCode+" "))
	require.False(t, e.svc.CheckCode(ctx, "ZZZZZZZZ"))

	_, err = e.svc.Bind(ctx, "u-new", "ZZZZZZZZ")
	require.Equal(t, types.ReferralReasonCodeNotFound, refReason(t, err))
	_, err = e.svc.Bind(ctx, "u-ref", refCode)
	require.Equal(t, types.ReferralReasonOwnCode, refReason(t, err))
	// default bind window 30 days; u-old is 60 days old
	_, err = e.svc.Bind(ctx, "u-old", refCode)
	require.Equal(t, types.ReferralReasonBindWindowPassed, refReason(t, err))
	s, err := e.svc.Summary(ctx, "u-old")
	require.NoError(t, err)
	require.False(t, s.CanBind)
	require.Equal(t, types.ReferralReasonBindWindowPassed, s.BindBlockedReason)
	// a paid order created by the account
	require.NoError(t, e.db.Create(&types.UsageOrder{ID: "o-paid", OrderCode: "WRPAID", Status: types.UsageOrderPaid,
		CreatedBy: "u-paid", TotalVND: 1000}).Error)
	_, err = e.svc.Bind(ctx, "u-paid", refCode)
	require.Equal(t, types.ReferralReasonHasPaidOrder, refReason(t, err))

	got, err := e.svc.Bind(ctx, "u-new", refCode)
	require.NoError(t, err)
	require.NotNil(t, got.Referrer)
	require.Equal(t, "ng***", got.Referrer.Name)
	require.False(t, got.CanBind)
	require.Equal(t, types.ReferralReasonAlreadyBound, got.BindBlockedReason)
	_, err = e.svc.Bind(ctx, "u-new", refCode)
	require.Equal(t, types.ReferralReasonAlreadyBound, refReason(t, err))

	// no 2-cycle: the referrer cannot take the referee's code
	e.set.ints[types.ReferralBindDaysSettingKey] = 0
	newCode := e.code(t, "u-new")
	_, err = e.svc.Bind(ctx, "u-ref", newCode)
	require.Equal(t, types.ReferralReasonCycle, refReason(t, err))

	r, err := e.svc.Referees(ctx, "u-ref", 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, r.Total)
	require.Equal(t, "tr***", r.Items[0].Name)
	require.False(t, r.Items[0].HasPaid)
}

func TestReferralBindAtSignupNeverFails(t *testing.T) {
	now := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	e := newReferralEnv(t, now)
	ctx := context.Background()
	refCode := e.code(t, "u-ref")
	e.svc.BindAtSignup(ctx, "u-new", "NOPE1234")
	ref, err := e.svc.repo.GetReferral(ctx, "u-new")
	require.NoError(t, err)
	require.Nil(t, ref)
	e.svc.BindAtSignup(ctx, "u-new", " "+refCode+" ")
	ref, err = e.svc.repo.GetReferral(ctx, "u-new")
	require.NoError(t, err)
	require.NotNil(t, ref)
	require.Equal(t, types.ReferralSourceSignup, ref.Source)
	require.Equal(t, "u-ref", ref.ReferrerUserID)
}

// billing wired to a referral service: u1 (a recent account) was referred
// by u-ref.
func newReferralBilling(t *testing.T) (*billingFixture, *referralEnv) {
	t.Helper()
	f := newBillingFixture(t)
	e := newReferralEnv(t, billingNow)
	e.users.users["u1"].CreatedAt = billingNow.Add(-time.Hour)
	f.svc.referrals = e.svc
	_, err := e.svc.Bind(context.Background(), "u1", e.code(t, "u-ref"))
	require.NoError(t, err)
	return f, e
}

func (f *billingFixture) personalOrder(t *testing.T, req types.UsageQuoteRequest) *types.UsageOrderView {
	t.Helper()
	req.ScopeType, req.PlanID = "user", "me"
	if req.Months == 0 {
		req.Months = 1
	}
	o, err := f.svc.CreateOrder(context.Background(), req, "u1", "u1")
	require.NoError(t, err)
	return o
}

func TestReferralEarnOnConfirm(t *testing.T) {
	f, e := newReferralBilling(t)
	ctx := context.Background()
	o := f.personalOrder(t, types.UsageQuoteRequest{})
	require.EqualValues(t, 20_000, o.TotalVND)
	_, err := f.svc.ConfirmOrder(ctx, o.ID, "sa")
	require.NoError(t, err)

	earn := e.entries(t, "u-ref", types.ReferralLedgerEarn)
	require.Len(t, earn, 1)
	require.EqualValues(t, 2_000, earn[0].AmountVND)
	require.EqualValues(t, 20_000, earn[0].BaseVND)
	require.Equal(t, 10, earn[0].RatePercent)
	require.Equal(t, o.OrderCode, earn[0].OrderCode)
	require.Equal(t, "u1", *earn[0].RefereeUserID)
	require.EqualValues(t, 2_000, e.balance(t, "u-ref"))

	notes, err := e.notifs.List(ctx, "u-ref", false, nil, 10)
	require.NoError(t, err)
	require.Len(t, notes, 1)
	require.Equal(t, types.UserNotificationReferralReward, notes[0].Kind)
	require.Contains(t, notes[0].Body, "2.000 đ")
	require.Contains(t, notes[0].Body, "bu***")
	require.NotContains(t, notes[0].Body, "buyer1")

	// idempotent: a second earn on the same order adds nothing
	require.Nil(t, e.svc.EarnForOrder(ctx, f.repo.orders[o.ID]))
	require.Len(t, e.entries(t, "u-ref", types.ReferralLedgerEarn), 1)

	// first order only (default): the renewal earns nothing
	o2 := f.personalOrder(t, types.UsageQuoteRequest{})
	_, err = f.svc.ConfirmOrder(ctx, o2.ID, "sa")
	require.NoError(t, err)
	require.Len(t, e.entries(t, "u-ref", types.ReferralLedgerEarn), 1)

	// every order, capped per order
	e.set.bools[types.ReferralFirstOrderOnlySettingKey] = false
	e.set.ints[types.ReferralRewardMaxVNDSettingKey] = 1_500
	o3 := f.personalOrder(t, types.UsageQuoteRequest{})
	_, err = f.svc.ConfirmOrder(ctx, o3.ID, "sa")
	require.NoError(t, err)
	earn = e.entries(t, "u-ref", types.ReferralLedgerEarn)
	require.Len(t, earn, 2)
	require.EqualValues(t, 1_500, earn[1].AmountVND)

	// the earning window has passed
	e.set.ints[types.ReferralWindowDaysSettingKey] = 1
	later := billingNow.Add(3 * 24 * time.Hour)
	f.svc.now = func() time.Time { return later }
	e.svc.now = f.svc.now
	o4 := f.personalOrder(t, types.UsageQuoteRequest{})
	_, err = f.svc.ConfirmOrder(ctx, o4.ID, "sa")
	require.NoError(t, err)
	require.Len(t, e.entries(t, "u-ref", types.ReferralLedgerEarn), 2)

	// switched off: nothing earned
	e.set.ints[types.ReferralWindowDaysSettingKey] = 0
	e.set.bools[types.ReferralEnabledSettingKey] = false
	o5 := f.personalOrder(t, types.UsageQuoteRequest{})
	_, err = f.svc.ConfirmOrder(ctx, o5.ID, "sa")
	require.NoError(t, err)
	require.Len(t, e.entries(t, "u-ref", types.ReferralLedgerEarn), 2)
}

func TestReferralFreeOrderEarnsNothing(t *testing.T) {
	f, e := newReferralBilling(t)
	ctx := context.Background()
	f.promo(t, types.UsagePromoCode{Code: "ALL", DiscountType: "percent", DiscountValue: 100, IsActive: true})
	o := f.personalOrder(t, types.UsageQuoteRequest{PromoCode: "ALL"})
	require.Zero(t, o.TotalVND)
	_, err := f.svc.ConfirmOrder(ctx, o.ID, "sa")
	require.NoError(t, err)
	require.Empty(t, e.entries(t, "u-ref", types.ReferralLedgerEarn))
}

// A failed earn (no ledger table) never blocks the confirmation.
func TestReferralEarnFailureDoesNotBlockConfirm(t *testing.T) {
	f, e := newReferralBilling(t)
	require.NoError(t, e.db.Exec("DROP TABLE referral_ledger").Error)
	o := f.personalOrder(t, types.UsageQuoteRequest{})
	v, err := f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderPaid, v.Status)
}

func TestReferralSpendAtCreateAndRelease(t *testing.T) {
	f, e := newReferralBilling(t)
	ctx := context.Background()
	e.credit(t, "u1", 5_000)

	q, err := f.svc.Quote(ctx, types.UsageQuoteRequest{ScopeType: "user", PlanID: "me", Months: 1, CallerUserID: "u1"}, "u1")
	require.NoError(t, err)
	require.EqualValues(t, 5_000, q.RewardBalanceVND)
	require.EqualValues(t, 5_000, q.RewardMaxVND)
	require.Zero(t, q.RewardVND, "not asked")
	require.EqualValues(t, 20_000, q.TotalVND)

	// at most half of the order
	e.set.ints[types.ReferralSpendMaxPercentSettingKey] = 10
	q, err = f.svc.Quote(ctx, types.UsageQuoteRequest{ScopeType: "user", PlanID: "me", Months: 1, CallerUserID: "u1", UseReward: true}, "u1")
	require.NoError(t, err)
	require.EqualValues(t, 2_000, q.RewardMaxVND)
	require.EqualValues(t, 2_000, q.RewardVND)
	require.EqualValues(t, 18_000, q.TotalVND)
	e.set.ints[types.ReferralSpendMaxPercentSettingKey] = 100

	o := f.personalOrder(t, types.UsageQuoteRequest{UseReward: true})
	require.EqualValues(t, 5_000, o.RewardVND)
	require.EqualValues(t, 15_000, o.TotalVND)
	require.EqualValues(t, 0, e.balance(t, "u1"))
	require.Len(t, e.entries(t, "u1", types.ReferralLedgerSpend), 1)

	// cancelled: the balance comes back once
	_, err = f.svc.CancelOrder(ctx, o.ID, false)
	require.NoError(t, err)
	require.EqualValues(t, 5_000, e.balance(t, "u1"))
	require.NoError(t, e.svc.ReleaseForOrder(ctx, f.repo.orders[o.ID]))
	require.EqualValues(t, 5_000, e.balance(t, "u1"), "released once")

	// expired: given back too
	o2 := f.personalOrder(t, types.UsageQuoteRequest{UseReward: true})
	require.EqualValues(t, 0, e.balance(t, "u1"))
	later := billingNow.Add(49 * time.Hour)
	f.svc.now = func() time.Time { return later }
	_, err = f.svc.ListOrders(ctx, types.UsageOrderFilter{})
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderExpired, f.repo.orders[o2.ID].Status)
	require.EqualValues(t, 5_000, e.balance(t, "u1"))

	// reopened: taken again
	_, err = f.svc.ReopenOrder(ctx, o2.ID, false)
	require.NoError(t, err)
	require.EqualValues(t, 0, e.balance(t, "u1"))
	require.Equal(t, types.UsageOrderPending, f.repo.orders[o2.ID].Status)

	// expired again, the balance spent elsewhere meanwhile: reopening refused
	f.svc.now = func() time.Time { return later.Add(49 * time.Hour) }
	_, err = f.svc.ListOrders(ctx, types.UsageOrderFilter{})
	require.NoError(t, err)
	require.EqualValues(t, 5_000, e.balance(t, "u1"))
	e.credit(t, "u1", -1_000)
	_, err = f.svc.ReopenOrder(ctx, o2.ID, false)
	require.Equal(t, types.ReferralReasonRewardInsufficient, refReason(t, err))
	require.Equal(t, types.UsageOrderExpired, f.repo.orders[o2.ID].Status)
}

// The quote read a balance that is gone by the time the order is made.
func TestReferralSpendInsufficientAtCreate(t *testing.T) {
	f, e := newReferralBilling(t)
	ctx := context.Background()
	e.credit(t, "u1", 5_000)
	o := &types.UsageOrder{ID: "o-x", CreatedBy: "u1", RewardVND: 6_000, OrderCode: "WRX"}
	err := e.svc.HoldForOrder(ctx, o)
	require.Equal(t, types.ReferralReasonRewardInsufficient, refReason(t, err))
	require.EqualValues(t, 5_000, e.balance(t, "u1"))
	// a whole order paid by the balance is a 0-đồng order waiting for a SuperAdmin
	e.credit(t, "u1", 20_000)
	v := f.personalOrder(t, types.UsageQuoteRequest{UseReward: true})
	require.Zero(t, v.TotalVND)
	require.Nil(t, v.ExpiresAt)
	require.EqualValues(t, 20_000, v.RewardVND)
}

// A replaced package is credited on what its order paid, the spent reward
// included (it is money of the buyer, not a discount).
func TestReferralSpentRewardCountsAsPaidInPlanCredit(t *testing.T) {
	credit := func(useReward bool) int64 {
		f, e := newReferralBilling(t)
		e.credit(t, "u1", 8_000)
		ctx := context.Background()
		o, err := f.svc.CreateOrder(ctx, types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1,
			UseReward: useReward}, "10003", "u1")
		require.NoError(t, err)
		if useReward {
			require.EqualValues(t, 8_000, o.RewardVND)
			require.EqualValues(t, 92_000, o.TotalVND)
		}
		_, err = f.svc.ConfirmOrder(ctx, o.ID, "sa")
		require.NoError(t, err)
		q, err := f.svc.Quote(ctx, types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 5}, "10003")
		require.NoError(t, err)
		require.NotNil(t, q.Replaces)
		return q.CreditVND
	}
	withReward, cash := credit(true), credit(false)
	require.Positive(t, cash)
	require.Equal(t, cash, withReward)
}

func TestReferralReversalOnRefund(t *testing.T) {
	e := newRefundEnv(t)
	ctx := context.Background()
	e.personal(t, nil)
	ref := newReferralEnvOn(t, e.db, e.now)
	e.svc.referrals = ref.svc
	o1, referee := "o1", "u-me"
	require.NoError(t, e.db.Create(&types.ReferralLedgerEntry{ID: "l1", UserID: "u-ref", Kind: types.ReferralLedgerEarn,
		AmountVND: 4_900, OrderID: &o1, OrderCode: "WRO1", RefereeUserID: &referee, BaseVND: 49_000, RatePercent: 10,
		CreatedAt: e.now}).Error)

	r, err := e.svc.Request(ctx, refundMe, "o1", types.UsageRefundRequest{Reason: "x"})
	require.NoError(t, err)
	_, err = e.svc.Approve(ctx, refundSuper, r.ID)
	require.NoError(t, err)
	rev := ref.entries(t, "u-ref", types.ReferralLedgerReversal)
	require.Len(t, rev, 1)
	require.EqualValues(t, -4_900, rev[0].AmountVND)
	require.EqualValues(t, 0, ref.balance(t, "u-ref"))

	// once only
	var order types.UsageOrder
	require.NoError(t, e.db.Where("id = ?", "o1").First(&order).Error)
	require.NoError(t, ref.svc.ReverseForOrder(ctx, &order))
	require.Len(t, ref.entries(t, "u-ref", types.ReferralLedgerReversal), 1)
}

func TestReferralAdjustAndAdmin(t *testing.T) {
	now := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	e := newReferralEnv(t, now)
	ctx := context.Background()
	require.NoError(t, e.db.Exec(`INSERT INTO users (id, username, email) VALUES ('u-ref', 'nguyenvana', 'a@x.vn'),
		('u-new', 'tranthib', 'b@x.vn')`).Error)
	_, err := e.svc.Bind(ctx, "u-new", e.code(t, "u-ref"))
	require.NoError(t, err)

	_, err = e.svc.Adjust(ctx, "u-ref", 0, "x", "sa")
	require.Error(t, err)
	_, err = e.svc.Adjust(ctx, "u-ref", 1_000, "  ", "sa")
	require.Error(t, err)
	_, err = e.svc.Adjust(ctx, "nobody", 1_000, "x", "sa")
	require.Error(t, err)
	bal, err := e.svc.Adjust(ctx, "u-ref", 3_000, "khuyến mãi", "sa")
	require.NoError(t, err)
	require.EqualValues(t, 3_000, bal)
	bal, err = e.svc.Adjust(ctx, "u-ref", -5_000, "thu hồi", "sa")
	require.NoError(t, err)
	require.EqualValues(t, -2_000, bal)
	spendable, err := e.svc.SpendableBalance(ctx, "u-ref")
	require.NoError(t, err)
	require.Zero(t, spendable, "a negative balance cannot be spent")

	page, err := e.svc.AdminList(ctx, "", 1, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Summary.Referrers)
	require.EqualValues(t, 1, page.Summary.Referees)
	require.EqualValues(t, 0, page.Summary.OutstandingVND)
	require.EqualValues(t, 1, page.Total)
	require.Equal(t, "nguyenvana", page.Items[0].Username)
	require.EqualValues(t, 1, page.Items[0].RefereeCount)
	require.EqualValues(t, -2_000, page.Items[0].BalanceVND)
	page, err = e.svc.AdminList(ctx, "NOPE", 1, 20)
	require.NoError(t, err)
	require.Zero(t, page.Total)
	page, err = e.svc.AdminList(ctx, "A@X", 1, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)

	l, err := e.svc.Ledger(ctx, "u-ref", 1, 1, true)
	require.NoError(t, err)
	require.EqualValues(t, 2, l.Total)
	require.Len(t, l.Items, 1)
	require.Equal(t, types.ReferralLedgerAdjust, l.Items[0].Kind)
}
