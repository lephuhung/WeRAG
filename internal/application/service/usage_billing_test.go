package service

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// memBillingRepo keeps promos and orders in memory. InTransaction restores
// them, and the plan repo's subscriptions, when fn fails.
type memBillingRepo struct {
	interfaces.UsageBillingRepository
	promos map[string]*types.UsagePromoCode
	orders map[string]*types.UsageOrder
	// payments are keyed by source + "/" + external_id
	payments map[string]*types.UsagePaymentTransaction
	plans    *memPlanRepo
	// failUpdateOrder makes the next UpdateOrder fail (a lost connection
	// after the subscription was written).
	failUpdateOrder bool
	// stalePromoReads makes GetPromoByCode report no uses taken, as a
	// request that read the code before a concurrent order took its use.
	stalePromoReads bool
}

func (m *memBillingRepo) InTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	promos := map[string]types.UsagePromoCode{}
	for k, v := range m.promos {
		promos[k] = *v
	}
	orders := map[string]types.UsageOrder{}
	for k, v := range m.orders {
		orders[k] = *v
	}
	payments := map[string]types.UsagePaymentTransaction{}
	for k, v := range m.payments {
		payments[k] = *v
	}
	subs := map[string]types.UsageSubscription{}
	addons := map[string]types.UsageSubscriptionAddon{}
	if m.plans != nil {
		for k, v := range m.plans.active {
			subs[k] = *v
		}
		for k, v := range m.plans.addons {
			addons[k] = *v
		}
	}
	err := fn(ctx)
	if err == nil {
		return nil
	}
	m.promos, m.orders = map[string]*types.UsagePromoCode{}, map[string]*types.UsageOrder{}
	for k, v := range promos {
		v := v
		m.promos[k] = &v
	}
	for k, v := range orders {
		v := v
		m.orders[k] = &v
	}
	m.payments = map[string]*types.UsagePaymentTransaction{}
	for k, v := range payments {
		v := v
		m.payments[k] = &v
	}
	if m.plans != nil {
		m.plans.active = map[string]*types.UsageSubscription{}
		for k, v := range subs {
			v := v
			m.plans.active[k] = &v
		}
		m.plans.addons = map[string]*types.UsageSubscriptionAddon{}
		for k, v := range addons {
			v := v
			m.plans.addons[k] = &v
		}
	}
	return err
}
func (m *memBillingRepo) LockScope(context.Context, string, string) error { return nil }
func (m *memBillingRepo) ReservePromoUse(_ context.Context, id string) (bool, error) {
	p, ok := m.promos[id]
	if !ok || (p.MaxUses > 0 && p.UsedCount >= p.MaxUses) {
		return false, nil
	}
	p.UsedCount++
	return true, nil
}
func (m *memBillingRepo) GetOrderForUpdate(ctx context.Context, id string) (*types.UsageOrder, error) {
	return m.GetOrder(ctx, id)
}

func newMemBillingRepo() *memBillingRepo {
	return &memBillingRepo{
		promos:   map[string]*types.UsagePromoCode{},
		orders:   map[string]*types.UsageOrder{},
		payments: map[string]*types.UsagePaymentTransaction{},
	}
}

func (m *memBillingRepo) GetPromoByCode(_ context.Context, code string) (*types.UsagePromoCode, error) {
	for _, p := range m.promos {
		if p.Code == code {
			cp := *p
			if m.stalePromoReads {
				cp.UsedCount = 0
			}
			return &cp, nil
		}
	}
	return nil, nil
}
func (m *memBillingRepo) GetPromo(_ context.Context, id string) (*types.UsagePromoCode, error) {
	if p, ok := m.promos[id]; ok {
		return p, nil
	}
	return nil, gorm.ErrRecordNotFound
}
func (m *memBillingRepo) CreatePromo(_ context.Context, p *types.UsagePromoCode) error {
	m.promos[p.ID] = p
	return nil
}
func (m *memBillingRepo) AddPromoUse(_ context.Context, id string, delta int) error {
	if p, ok := m.promos[id]; ok {
		p.UsedCount += delta
	}
	return nil
}
func (m *memBillingRepo) CreateOrder(_ context.Context, o *types.UsageOrder) error {
	cp := *o
	m.orders[o.ID] = &cp
	return nil
}
func (m *memBillingRepo) GetOrder(_ context.Context, id string) (*types.UsageOrder, error) {
	if o, ok := m.orders[id]; ok {
		cp := *o
		return &cp, nil
	}
	return nil, gorm.ErrRecordNotFound
}
func (m *memBillingRepo) UpdateOrder(_ context.Context, o *types.UsageOrder) error {
	if m.failUpdateOrder {
		m.failUpdateOrder = false
		return errors.New("connection reset")
	}
	cp := *o
	m.orders[o.ID] = &cp
	return nil
}
func (m *memBillingRepo) ListOrders(_ context.Context, f types.UsageOrderFilter) ([]*types.UsageOrder, error) {
	var out []*types.UsageOrder
	for _, o := range m.orders {
		if (f.Status != "" && o.Status != f.Status) || (f.ScopeType != "" && o.ScopeType != f.ScopeType) ||
			(f.ScopeID != "" && o.ScopeID != f.ScopeID) || (f.Kind != "" && o.Kind != f.Kind) ||
			(f.CreatedBy != "" && o.CreatedBy != f.CreatedBy) || (f.AwaitingAdmin && !m.awaitingAdmin(o)) ||
			(f.InvoiceRequested && !o.InvoiceRequested) {
			continue
		}
		cp := *o
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OrderCode < out[j].OrderCode })
	if f.InvoiceRequested {
		// newest first, as the repository lists them
		sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}
func (m *memBillingRepo) heldFor(orderID string) int64 {
	pays, _ := m.ListOrderPayments(context.Background(), orderID)
	_, sum := heldPayments(pays, "", types.UsagePaymentHeldStatuses...)
	return sum
}

// awaitingAdmin mirrors the repository's whereAwaitingAdmin.
func (m *memBillingRepo) awaitingAdmin(o *types.UsageOrder) bool {
	switch o.Status {
	case types.UsageOrderPending:
		return o.TotalVND <= 0 || m.heldFor(o.ID) > 0
	case types.UsageOrderExpired:
		return m.heldFor(o.ID) > 0
	}
	return false
}
func (m *memBillingRepo) CountOrdersAwaitingAdmin(context.Context) (int64, error) {
	var n int64
	for _, o := range m.orders {
		if m.awaitingAdmin(o) {
			n++
		}
	}
	return n, nil
}
func (m *memBillingRepo) CountInvoicesToIssue(context.Context) (int64, error) {
	var n int64
	for _, o := range m.orders {
		if o.Status == types.UsageOrderPaid && o.InvoiceRequested && o.InvoiceIssuedAt == nil {
			n++
		}
	}
	return n, nil
}
func (m *memBillingRepo) ReceivedByOrder(_ context.Context, ids []string) (map[string]int64, error) {
	out := map[string]int64{}
	for _, id := range ids {
		if n := m.heldFor(id); n > 0 {
			out[id] = n
		}
	}
	return out, nil
}
func (m *memBillingRepo) ListOrderPayments(_ context.Context, orderID string) ([]*types.UsagePaymentTransaction, error) {
	var out []*types.UsagePaymentTransaction
	for _, p := range m.payments {
		if p.OrderID != nil && *p.OrderID == orderID {
			cp := *p
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TransactedAt.After(out[j].TransactedAt) })
	return out, nil
}
func (m *memBillingRepo) ExpirePendingOrders(_ context.Context, now time.Time) ([]*types.UsageOrder, error) {
	var out []*types.UsageOrder
	for _, o := range m.orders {
		if o.Status == types.UsageOrderPending && o.TotalVND > 0 && o.ExpiresAt != nil && o.ExpiresAt.Before(now) {
			o.Status = types.UsageOrderExpired
			cp := *o
			out = append(out, &cp)
		}
	}
	return out, nil
}

// memPlanRepo is the subscription store the billing service extends into.
type memPlanRepo struct {
	interfaces.UsagePlanRepository
	active map[string]*types.UsageSubscription
	// catalogue is the add-on catalogue; addons the rights, keyed by
	// subscription id + "/" + agent id
	catalogue []*types.UsageAgentAddon
	addons    map[string]*types.UsageSubscriptionAddon
	// billing gives PendingOrderAddons the orders
	billing *memBillingRepo
	// seats by subscription id
	seats map[string][]*types.UsageSeat
	// extraAgents are live addon agents that are not in the catalogue
	extraAgents []types.UsagePlanAgent
	// planByID answers GetPlan (the fixture's plan catalogue)
	planByID map[string]*types.UsagePlan
}

func (m *memPlanRepo) GetPlan(_ context.Context, id string) (*types.UsagePlan, error) {
	if p := m.planByID[id]; p != nil {
		return p, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (m *memPlanRepo) PinSubscriptionAddonEnd(_ context.Context, subID, agentID string, end time.Time) error {
	if a := m.addons[subID+"/"+agentID]; a != nil && a.EndsAt == nil {
		e := end
		a.EndsAt = &e
	}
	return nil
}

func (m *memPlanRepo) ProfileBuiltinAgents(context.Context, []string) ([]*types.CustomAgent, error) {
	return nil, nil
}

// LiveAddonAgents answers the catalogue's available agents (named by the
// catalogue row) plus extraAgents (addon agents not on sale).
func (m *memPlanRepo) LiveAddonAgents(context.Context) ([]types.UsagePlanAgent, error) {
	out := append([]types.UsagePlanAgent{}, m.extraAgents...)
	for _, a := range m.catalogue {
		if a.AgentAvailable {
			out = append(out, types.UsagePlanAgent{ID: a.AgentID, Name: a.AgentName})
		}
	}
	return out, nil
}

func (m *memPlanRepo) PendingOrderAddons(_ context.Context, scopeType, scopeID string) (map[string][]string, error) {
	out := map[string][]string{}
	if m.billing == nil {
		return out, nil
	}
	for _, o := range m.billing.orders {
		if o.ScopeType != scopeType || o.ScopeID != scopeID || o.Status != types.UsageOrderPending {
			continue
		}
		for _, l := range o.Addons {
			if l.SeatsOnly {
				continue
			}
			out[o.ID] = append(out[o.ID], l.AgentID)
		}
	}
	return out, nil
}

func (m *memPlanRepo) ListAgentAddons(_ context.Context, includeInactive bool) ([]*types.UsageAgentAddon, error) {
	var out []*types.UsageAgentAddon
	for _, a := range m.catalogue {
		if includeInactive || a.IsActive {
			c := *a
			out = append(out, &c)
		}
	}
	return out, nil
}

func (m *memPlanRepo) ListSubscriptionAddons(_ context.Context, subID string) ([]*types.UsageSubscriptionAddon, error) {
	var out []*types.UsageSubscriptionAddon
	for _, a := range m.addons {
		if a.SubscriptionID == subID {
			c := *a
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AgentID < out[j].AgentID })
	return out, nil
}

func (m *memPlanRepo) UpsertSubscriptionAddon(_ context.Context, a *types.UsageSubscriptionAddon) error {
	if m.addons == nil {
		m.addons = map[string]*types.UsageSubscriptionAddon{}
	}
	merged := types.MergeSubscriptionAddon(m.addons[a.SubscriptionID+"/"+a.AgentID], a)
	c := *merged
	m.addons[a.SubscriptionID+"/"+a.AgentID] = &c
	return nil
}

func (m *memPlanRepo) GetSubscription(_ context.Context, id string) (*types.UsageSubscription, error) {
	for _, s := range m.active {
		if s.ID == id {
			return s, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}
func (m *memPlanRepo) GetActiveSubscription(_ context.Context, scopeType, scopeID string) (*types.UsageSubscription, error) {
	return m.active[scopeType+"/"+scopeID], nil
}
func (m *memPlanRepo) UpdateSubscription(_ context.Context, sub *types.UsageSubscription) error {
	if sub.Status == types.UsageSubscriptionActive {
		m.active[sub.ScopeType+"/"+sub.ScopeID] = sub
	} else {
		delete(m.active, sub.ScopeType+"/"+sub.ScopeID)
	}
	return nil
}
func (m *memPlanRepo) CreateSubscription(_ context.Context, sub *types.UsageSubscription) error {
	m.active[sub.ScopeType+"/"+sub.ScopeID] = sub
	return nil
}

// planCatalog is the plan service: a fixed catalogue plus CreateSubscription.
type planCatalog struct {
	interfaces.UsagePlanService
	plans map[string]*types.UsagePlan
	repo  *memPlanRepo
	now   time.Time
}

func (p *planCatalog) GetPlan(_ context.Context, id string) (*types.UsagePlan, error) {
	if pl, ok := p.plans[id]; ok {
		return pl, nil
	}
	return nil, apperrors.NewNotFoundError("plan not found")
}
func (p *planCatalog) ListPlans(_ context.Context, includeInactive bool) ([]*types.UsagePlan, error) {
	var out []*types.UsagePlan
	for _, pl := range p.plans {
		if includeInactive || pl.IsActive {
			out = append(out, pl)
		}
	}
	return out, nil
}
func (p *planCatalog) CreateSubscription(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	sub.ID = "sub-" + sub.PlanID
	sub.Plan = p.plans[sub.PlanID]
	if prev := p.repo.active[sub.ScopeType+"/"+sub.ScopeID]; prev != nil {
		prev.Status = types.UsageSubscriptionCancelled
	}
	_ = p.repo.CreateSubscription(ctx, sub)
	return &types.UsageSubscriptionView{UsageSubscription: sub}, nil
}

type billingSettings struct {
	interfaces.SystemSettingService
	strings map[string]string
	ints    map[string]int64
}

func (s billingSettings) GetString(_ context.Context, key, _ string, def string) string {
	if v, ok := s.strings[key]; ok {
		return v
	}
	return def
}
func (s billingSettings) GetInt(_ context.Context, key, _ string, def int64) int64 {
	if v, ok := s.ints[key]; ok {
		return v
	}
	return def
}

var billingNow = time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)

type billingFixture struct {
	svc   *usageBillingService
	repo  *memBillingRepo
	plans *memPlanRepo
}

func newBillingFixture(t *testing.T) *billingFixture {
	t.Helper()
	planRepo := &memPlanRepo{active: map[string]*types.UsageSubscription{}}
	catalog := &planCatalog{plans: map[string]*types.UsagePlan{
		"pool": {ID: "pool", Code: "pool", Name: "Pool", ScopeKind: "tenant", Mode: "pool", PriceVND: 100_000, IsActive: true},
		"seat": {ID: "seat", Code: "seat", Name: "Seat", ScopeKind: "tenant", Mode: "seat", PriceVND: 49_000, IsActive: true},
		"me":   {ID: "me", Code: "me", Name: "Personal", ScopeKind: "user", Mode: "pool", PriceVND: 20_000, IsActive: true},
		"free": {ID: "free", Code: "free", Name: "Free", ScopeKind: "tenant", Mode: "pool", PriceVND: 0, IsActive: true},
		"term": {ID: "term", Code: "term", Name: "Term", ScopeKind: "tenant", Mode: "seat", PriceVND: 50_000,
			PriceQuarterVND: 135_000, PriceYearVND: 480_000, IsActive: true},
		"yearly": {ID: "yearly", Code: "yearly", Name: "Yearly", ScopeKind: "user", Mode: "pool", PriceYearVND: 300_000, IsActive: true},
	}, repo: planRepo, now: billingNow}
	planRepo.planByID = catalog.plans
	repo := newMemBillingRepo()
	repo.plans = planRepo
	planRepo.billing = repo
	settings := billingSettings{
		strings: map[string]string{
			types.BillingBankBINSettingKey:         "970436",
			types.BillingBankAccountNoSettingKey:   "0011002233",
			types.BillingBankAccountNameSettingKey: "CONG AN HUE",
		},
		ints: map[string]int64{types.BillingOrderTTLMinutesSettingKey: 48 * 60},
	}
	svc := NewUsageBillingService(repo, catalog, planRepo, nil, nil, settings, nil).(*usageBillingService)
	svc.now = func() time.Time { return billingNow }
	return &billingFixture{svc: svc, repo: repo, plans: planRepo}
}

func (f *billingFixture) promo(t *testing.T, p types.UsagePromoCode) *types.UsagePromoCode {
	t.Helper()
	created, err := f.svc.CreatePromo(context.Background(), &p)
	require.NoError(t, err)
	return created
}

func TestBillingQuoteSeatPlanMultipliesSeatsAndMonths(t *testing.T) {
	f := newBillingFixture(t)
	q, err := f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 3, Seats: 5}, "10003")
	require.NoError(t, err)
	require.Equal(t, int64(49_000*3*5), q.SubtotalVND)
	require.Equal(t, q.SubtotalVND, q.TotalVND)
	require.Equal(t, "seat", q.Mode)
}

// Quarters and years are priced at their own term price, per seat; other
// month counts at the monthly price. The saving against paying month by
// month is reported, and the order keeps the term.
func TestBillingQuoteUsesQuarterAndYearPrices(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()
	cases := []struct {
		months          int
		term            string
		subtotal, saved int64
	}{
		{1, types.UsageTermMonth, 50_000 * 2, 0},
		{2, types.UsageTermMonth, 100_000 * 2, 0},
		{3, types.UsageTermQuarter, 135_000 * 2, 15_000 * 2},
		{6, types.UsageTermQuarter, 270_000 * 2, 30_000 * 2},
		{12, types.UsageTermYear, 480_000 * 2, 120_000 * 2},
		{24, types.UsageTermYear, 960_000 * 2, 240_000 * 2},
	}
	for _, c := range cases {
		q, err := f.svc.Quote(ctx, types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "term", Months: c.months, Seats: 2}, "10003")
		require.NoError(t, err, c.months)
		require.Equal(t, c.term, q.BillingTerm, c.months)
		require.Equal(t, c.subtotal, q.SubtotalVND, c.months)
		require.Equal(t, c.saved, q.SavingsVND, c.months)
	}

	// a plan sold only by the year: 12 months yes, 1 month no
	q, err := f.svc.Quote(ctx, types.UsageQuoteRequest{ScopeType: "user", PlanID: "yearly", Months: 12}, "user-1")
	require.NoError(t, err)
	require.Equal(t, int64(300_000), q.TotalVND)
	require.Equal(t, int64(25_000), q.UnitPriceVND, "average month of the year")
	_, err = f.svc.Quote(ctx, types.UsageQuoteRequest{ScopeType: "user", PlanID: "yearly", Months: 1}, "user-1")
	require.Error(t, err)

	o, err := f.svc.CreateOrder(ctx, types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "term", Months: 12, Seats: 1}, "10003", "admin-1")
	require.NoError(t, err)
	require.Equal(t, types.UsageTermYear, o.BillingTerm)
	require.Equal(t, int64(480_000), o.TotalVND)

	offers, err := f.svc.PurchasablePlans(ctx, "user")
	require.NoError(t, err)
	var codes []string
	for _, p := range offers {
		codes = append(codes, p.Code)
	}
	require.Contains(t, codes, "yearly", "a plan with only a yearly price is still sold")
}

func TestBillingQuoteRejectsFreeAndWrongScopePlans(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "free", Months: 1}, "10003")
	require.Error(t, err)
	_, err = f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "user", PlanID: "pool", Months: 1}, "10003")
	require.Error(t, err)
	_, err = f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1}, "10003")
	require.Error(t, err, "seat plan without seats")
}

func TestBillingPromoPercentAndAmount(t *testing.T) {
	f := newBillingFixture(t)
	f.promo(t, types.UsagePromoCode{Code: "tet20", DiscountType: "percent", DiscountValue: 20, IsActive: true})
	f.promo(t, types.UsagePromoCode{Code: "MINUS", DiscountType: "amount", DiscountValue: 999_999, IsActive: true})

	q, err := f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 2, PromoCode: " tet20 "}, "10003")
	require.NoError(t, err)
	require.Equal(t, "TET20", q.PromoCode)
	require.Equal(t, int64(40_000), q.DiscountVND)
	require.Equal(t, int64(160_000), q.TotalVND)

	q, err = f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: "minus"}, "10003")
	require.NoError(t, err)
	require.Equal(t, int64(100_000), q.DiscountVND, "amount capped at subtotal")
	require.Equal(t, int64(0), q.TotalVND)
}

func TestBillingPromoRulesSurfaceAsQuoteNoteButBlockOrders(t *testing.T) {
	f := newBillingFixture(t)
	ends := billingNow.Add(-time.Hour)
	f.promo(t, types.UsagePromoCode{Code: "OLD", DiscountType: "percent", DiscountValue: 10, IsActive: true,
		StartsAt: billingNow.Add(-48 * time.Hour), EndsAt: &ends})
	f.promo(t, types.UsagePromoCode{Code: "SEATONLY", DiscountType: "percent", DiscountValue: 10, IsActive: true, PlanIDs: types.StringArray{"seat"}})
	f.promo(t, types.UsagePromoCode{Code: "ONCE", DiscountType: "percent", DiscountValue: 10, IsActive: true, MaxUses: 1})

	cases := map[string]string{"OLD": "promo_expired", "SEATONLY": "promo_wrong_plan", "NOPE": "promo_not_found"}
	for code, reason := range cases {
		q, err := f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: code}, "10003")
		require.NoError(t, err, code)
		require.Equal(t, reason, q.PromoError, code)
		require.Equal(t, int64(0), q.DiscountVND, code)
		_, err = f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: code}, "10003", "u1")
		require.Error(t, err, code)
	}

	// A single-use code is consumed by the first order and refused after.
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: "ONCE"}, "10003", "u1")
	require.NoError(t, err)
	require.Equal(t, int64(90_000), o.TotalVND)
	q, err := f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: "ONCE"}, "10003")
	require.NoError(t, err)
	require.Equal(t, "promo_exhausted", q.PromoError)
	// Cancelling gives the use back.
	_, err = f.svc.CancelOrder(context.Background(), o.ID, false)
	require.NoError(t, err)
	q, err = f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: "ONCE"}, "10003")
	require.NoError(t, err)
	require.Equal(t, "", q.PromoError)
}

func TestBillingOrderIsPendingWithQRAndExpiry(t *testing.T) {
	f := newBillingFixture(t)
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1}, "10003", "u1")
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderPending, o.Status)
	require.Len(t, o.OrderCode, 10)
	require.Equal(t, o.OrderCode, o.TransferContent)
	require.Contains(t, o.QRURL, "970436-0011002233")
	require.Contains(t, o.QRURL, "amount=100000")
	require.Contains(t, o.QRURL, "addInfo="+o.OrderCode)
	require.NotNil(t, o.ExpiresAt)
	require.Equal(t, billingNow.Add(48*time.Hour), *o.ExpiresAt)
	require.Nil(t, f.plans.active["tenant/10003"], "nothing granted before payment")

	// Past its expiry the order flips when listed.
	f.svc.now = func() time.Time { return billingNow.Add(49 * time.Hour) }
	list, err := f.svc.ListOrders(context.Background(), types.UsageOrderFilter{})
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderExpired, list[0].Status)
	_, err = f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.Error(t, err, "expired orders cannot be confirmed")
}

func TestBillingConfirmCreatesThenExtendsSubscription(t *testing.T) {
	f := newBillingFixture(t)
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 2, Seats: 3}, "10003", "u1")
	require.NoError(t, err)
	paid, err := f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderPaid, paid.Status)
	require.Equal(t, "sa", paid.ConfirmedBy)
	sub := f.plans.active["tenant/10003"]
	require.NotNil(t, sub)
	require.Equal(t, "seat", sub.PlanID)
	require.Equal(t, 3, sub.Seats)
	require.Equal(t, vnEnd(2), *sub.EndsAt)
	require.Equal(t, sub.ID, *paid.SubscriptionID)

	// Same plan again: extended from the current end.
	o2, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 3}, "10003", "u1")
	require.NoError(t, err)
	require.Equal(t, int64(49_000*3), o2.TotalVND, "same seats: no proration")
	_, err = f.svc.ConfirmOrder(context.Background(), o2.ID, "sa")
	require.NoError(t, err)
	sub = f.plans.active["tenant/10003"]
	require.Equal(t, vnEnd(3), *sub.EndsAt)
	require.Equal(t, 3, sub.Seats)

	// A different plan replaces it, starting now.
	o3, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1}, "10003", "u1")
	require.NoError(t, err)
	_, err = f.svc.ConfirmOrder(context.Background(), o3.ID, "sa")
	require.NoError(t, err)
	sub = f.plans.active["tenant/10003"]
	require.Equal(t, "pool", sub.PlanID)
	require.Equal(t, billingNow, sub.StartsAt)
	require.Equal(t, vnEnd(1), *sub.EndsAt)
	// Paid orders cannot be confirmed twice.
	_, err = f.svc.ConfirmOrder(context.Background(), o3.ID, "sa")
	require.Error(t, err)
}

// User decision 19/10/2026: a 0-đồng order (100 % code) is never confirmed
// automatically; it waits for a SuperAdmin like any other order.
func TestBillingFreeOrderWaitsForSuperAdmin(t *testing.T) {
	f := newBillingFixture(t)
	f.promo(t, types.UsagePromoCode{Code: "FULL", DiscountType: "percent", DiscountValue: 100, IsActive: true})
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "user", PlanID: "me", Months: 1, PromoCode: "FULL"}, "user-7", "user-7")
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderPending, o.Status)
	require.Equal(t, int64(0), o.TotalVND)
	require.Equal(t, "", o.QRURL, "nothing to transfer")
	require.Nil(t, f.plans.active["user/user-7"])

	// a 0-đồng "transfer" carrying the code does not confirm it either
	res := f.pay(t, types.UsagePaymentWebhookRequest{TransactionID: "FT0", AmountVND: 0, Content: o.OrderCode})
	require.NotEqual(t, types.UsagePaymentMatched, res.Transaction.Status)
	got, err := f.svc.GetOrder(context.Background(), o.ID)
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderPending, got.Status)

	paid, err := f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.NoError(t, err)
	require.Equal(t, types.UsageOrderPaid, paid.Status)
	require.NotNil(t, f.plans.active["user/user-7"])
}

func TestBillingPromoValidation(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.svc.CreatePromo(context.Background(), &types.UsagePromoCode{Code: "bad code", DiscountType: "percent", DiscountValue: 10})
	require.Error(t, err)
	_, err = f.svc.CreatePromo(context.Background(), &types.UsagePromoCode{Code: "P", DiscountType: "percent", DiscountValue: 150})
	require.Error(t, err)
	_, err = f.svc.CreatePromo(context.Background(), &types.UsagePromoCode{Code: "P", DiscountType: "amount", DiscountValue: 0})
	require.Error(t, err)
	p, err := f.svc.CreatePromo(context.Background(), &types.UsagePromoCode{Code: "ok-1", DiscountType: "amount", DiscountValue: 5000})
	require.NoError(t, err)
	require.Equal(t, "OK-1", p.Code)
	require.Equal(t, billingNow, p.StartsAt)
}

func TestBillingConfirmRetryAfterFailedSaveAppliesOnce(t *testing.T) {
	f := newBillingFixture(t)
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1}, "10003", "u1")
	require.NoError(t, err)
	f.repo.failUpdateOrder = true
	_, err = f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.Error(t, err)
	require.Nil(t, f.plans.active["tenant/10003"], "the failed confirmation granted nothing")
	require.Equal(t, types.UsageOrderPending, f.repo.orders[o.ID].Status)

	_, err = f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.NoError(t, err)
	require.Equal(t, vnEnd(1), *f.plans.active["tenant/10003"].EndsAt, "one month for a one-month order")
	_, err = f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.Error(t, err)
	require.Equal(t, vnEnd(1), *f.plans.active["tenant/10003"].EndsAt)
}

func TestBillingSeatRenewalMustCoverCurrentSeats(t *testing.T) {
	f := newBillingFixture(t)
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 100}, "10003", "u1")
	require.NoError(t, err)
	_, err = f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.NoError(t, err)

	// paying one seat cannot extend a hundred
	_, err = f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 1}, "10003")
	require.Error(t, err)
	_, err = f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 1}, "10003", "u1")
	require.Error(t, err)
	require.Equal(t, vnEnd(1), *f.plans.active["tenant/10003"].EndsAt)
	// another workspace has no subscription to cover
	_, err = f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 1}, "10004")
	require.NoError(t, err)
}

func TestBillingSeatRenewalWithMoreSeatsPaysTheRestOfThePeriod(t *testing.T) {
	f := newBillingFixture(t)
	o, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 10}, "10003", "u1")
	require.NoError(t, err)
	_, err = f.svc.ConfirmOrder(context.Background(), o.ID, "sa")
	require.NoError(t, err)

	// 32 Vietnamese dates left (13/10 17:00 → 24:00 of 13/11, both ends
	// counting): 5 added seats pay 32/30 of a month
	q, err := f.svc.Quote(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 15}, "10003")
	require.NoError(t, err)
	require.Equal(t, 10, q.CurrentSeats)
	require.Equal(t, 32, q.ProratedDays)
	require.Equal(t, int64((49_000*5*32+29)/30), q.ProrationVND)
	require.Equal(t, int64(49_000*15)+q.ProrationVND, q.SubtotalVND)

	o2, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 15}, "10003", "u1")
	require.NoError(t, err)
	require.Equal(t, q.TotalVND, o2.TotalVND)
	_, err = f.svc.ConfirmOrder(context.Background(), o2.ID, "sa")
	require.NoError(t, err)
	sub := f.plans.active["tenant/10003"]
	require.Equal(t, 15, sub.Seats)
	require.Equal(t, vnEnd(2), *sub.EndsAt)
}

func TestBillingConfirmRefusesOrderOutgrownBySubscription(t *testing.T) {
	f := newBillingFixture(t)
	first, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 5}, "10003", "u1")
	require.NoError(t, err)
	_, err = f.svc.ConfirmOrder(context.Background(), first.ID, "sa")
	require.NoError(t, err)
	// both renewals priced against 5 seats; the bigger one is paid first
	small, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 5}, "10003", "u1")
	require.NoError(t, err)
	big, err := f.svc.CreateOrder(context.Background(), types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "seat", Months: 1, Seats: 50, ConfirmDuplicate: true}, "10003", "u1")
	require.NoError(t, err)
	_, err = f.svc.ConfirmOrder(context.Background(), big.ID, "sa")
	require.NoError(t, err)
	_, err = f.svc.ConfirmOrder(context.Background(), small.ID, "sa")
	require.Error(t, err, "5 paid seats cannot extend 50")
	require.Equal(t, vnEnd(2), *f.plans.active["tenant/10003"].EndsAt)
	require.Equal(t, types.UsageOrderPending, f.repo.orders[small.ID].Status)
}

func TestBillingSingleUsePromoCannotBeTakenTwice(t *testing.T) {
	f := newBillingFixture(t)
	f.promo(t, types.UsagePromoCode{Code: "ONCE", DiscountType: "percent", DiscountValue: 10, IsActive: true, MaxUses: 1})
	req := types.UsageQuoteRequest{ScopeType: "tenant", PlanID: "pool", Months: 1, PromoCode: "ONCE"}
	_, err := f.svc.CreateOrder(context.Background(), req, "10003", "u1")
	require.NoError(t, err)
	// a concurrent request that read the code while it still had its use
	f.repo.stalePromoReads = true
	_, err = f.svc.CreateOrder(context.Background(), req, "10004", "u2")
	require.Error(t, err)
	for _, p := range f.repo.promos {
		require.Equal(t, 1, p.UsedCount)
	}
	require.Len(t, f.repo.orders, 1, "the refused order was not created")
}

// vnEnd is the end of an n-month period bought at billingNow: 24:00 Vietnam
// time of the date n months later (types.SubscriptionEndVN).
func vnEnd(months int) time.Time { return types.SubscriptionEndVN(billingNow, months) }
