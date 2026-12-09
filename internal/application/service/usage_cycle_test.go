package service

import (
	"context"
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

// cycleVN is a Vietnam wall-clock instant.
func cycleVN(y int, m time.Month, d, h int) time.Time {
	return time.Date(y, m, d, h, 0, 0, 0, types.UsageLocation())
}

func monthLimit(metric string, limit int64) types.UsageLimit {
	return types.UsageLimit{Metric: metric, Period: types.UsagePeriodMonth, Limit: limit}
}

func limitDenial(t *testing.T, err error) types.UsageDenial {
	t.Helper()
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))
	return err.(*apperrors.AppError).Details.(types.UsageDenial)
}

// A month limit counts the day rows of the subscription's cycle (26/11 to
// 27/12 for a package bought 26/11): the days before it and the calendar
// month rows are ignored, and 1/12 starts no new quota. Pool, seat and
// personal packages alike.
func TestUsageGuardMonthLimitCountsTheCycle(t *testing.T) {
	start := cycleVN(2026, 11, 26, 10)
	cases := []struct {
		name, userID string
		tenantID     uint64
		sub          *types.UsageSubscription
		scope        string
	}{
		{"pool", "user-1", 10003, &types.UsageSubscription{ID: "sub-1", ScopeType: "tenant", ScopeID: "10003",
			Mode: "pool", Status: "active", StartsAt: start}, "tenant/10003"},
		{"seat", "user-1", 10003, &types.UsageSubscription{ID: "sub-1", ScopeType: "tenant", ScopeID: "10003",
			Mode: "seat", Seats: 2, Status: "active", StartsAt: start}, "user/user-1"},
		{"personal", "user-1", 0, &types.UsageSubscription{ID: "sub-1", ScopeType: "user", ScopeID: "user-1",
			Mode: "pool", Status: "active", StartsAt: start}, "guest/user-1"}, // one personal budget: guest scope
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.sub.Plan = poolPlan(monthLimit("tokens", 1000))
			plans := &fakeUsagePlanRepo{
				active: map[string]*types.UsageSubscription{tc.sub.ScopeType + "/" + tc.sub.ScopeID: tc.sub},
				seats:  map[string]bool{"sub-1/user-1": true},
			}
			counters := &countingRepo{rows: map[string][]*types.UsageCounter{tc.scope: {
				{Metric: "tokens", PeriodKey: "2026-11-25", Value: 5000}, // before the cycle
				{Metric: "tokens", PeriodKey: "2026-11-26", Value: 400},
				{Metric: "tokens", PeriodKey: "2026-12-02", Value: 500},
				{Metric: "tokens", PeriodKey: "2026-11", Value: 99999}, // month rows: reports only
				{Metric: "tokens", PeriodKey: "2026-12", Value: 99999},
			}}}
			now := cycleVN(2026, 12, 3, 9)
			g := newGuard(plans, counters, true)
			g.now = func() time.Time { return now }
			ctx := context.Background()

			ent, err := g.Entitlement(ctx, tc.tenantID, tc.userID)
			require.NoError(t, err)
			require.Len(t, ent.Limits, 1)
			lim := ent.Limits[0]
			require.EqualValues(t, 900, lim.Used)
			require.False(t, lim.Exhausted)
			require.Equal(t, "2026-11-26", lim.PeriodKey)
			require.True(t, lim.PeriodStart.Equal(cycleVN(2026, 11, 26, 0)))
			require.True(t, lim.ResetsAt.Equal(cycleVN(2026, 12, 27, 0)))
			require.NoError(t, checkTurn(g, ctx, tc.tenantID, tc.userID))

			counters.rows[tc.scope] = append(counters.rows[tc.scope],
				&types.UsageCounter{Metric: "tokens", PeriodKey: "2026-12-03", Value: 100})
			d := limitDenial(t, checkTurn(g, ctx, tc.tenantID, tc.userID))
			require.EqualValues(t, 1000, d.Used)
			require.NotNil(t, d.ResetsAt)
			require.True(t, d.ResetsAt.Equal(cycleVN(2026, 12, 27, 0)))

			// the next cycle starts at 27/12 00:00 with nothing used
			now = cycleVN(2026, 12, 27, 0)
			ent, err = g.Entitlement(ctx, tc.tenantID, tc.userID)
			require.NoError(t, err)
			require.EqualValues(t, 0, ent.Limits[0].Used)
			require.True(t, ent.Limits[0].ResetsAt.Equal(cycleVN(2027, 1, 27, 0)))
		})
	}
}

// A day limit stays on the Vietnam calendar day and resets at midnight.
func TestUsageGuardDayLimitResetsAtMidnight(t *testing.T) {
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", Mode: "pool", Status: "active", StartsAt: cycleVN(2026, 11, 26, 10),
			Plan: poolPlan(types.UsageLimit{Metric: "questions", Period: "day", Limit: 10})},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {{Metric: "questions", PeriodKey: "2026-12-03", Value: 10}},
	}}
	g := newGuard(plans, counters, true)
	g.now = func() time.Time { return cycleVN(2026, 12, 3, 9) }
	d := limitDenial(t, checkTurn(g, context.Background(), 10003, "user-1"))
	require.True(t, d.ResetsAt.Equal(cycleVN(2026, 12, 4, 0)))
	ent, err := g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "2026-12-03", ent.Limits[0].PeriodKey)
	require.True(t, ent.Limits[0].PeriodStart.Equal(cycleVN(2026, 12, 3, 0)))
}

// The reservations re-read the counters over the entitlement's cycle and
// refuse on its sum.
func TestUsageGuardReservationsReadTheCycle(t *testing.T) {
	sub := &types.UsageSubscription{ID: "sub-1", Mode: "pool", Status: "active", StartsAt: cycleVN(2026, 11, 26, 10),
		Plan: poolPlan(monthLimit("questions", 5), monthLimit("tokens", 1000))}
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{"tenant/10003": sub}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{"tenant/10003": {
		{Metric: "questions", PeriodKey: "2026-11-20", Value: 100}, // before the cycle
		{Metric: "questions", PeriodKey: "2026-11-30", Value: 4},
		{Metric: "tokens", PeriodKey: "2026-11-20", Value: 9000},
		{Metric: "tokens", PeriodKey: "2026-12-01", Value: 900},
	}}}
	g := newGuard(plans, counters, true)
	g.now = func() time.Time { return cycleVN(2026, 12, 3, 9) }
	g.reservations = newQuestionReservations(questionReservationTTL)
	g.tokenReservations = newQuestionReservations(tokenReservationTTL)
	ctx := context.Background()

	first, err := g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	defer first.ReleaseAll()
	// 4 counted + 1 reserved: the cap of 5 is reached
	d := limitDenial(t, func() error { _, err := g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard); return err }())
	require.Equal(t, types.UsageMetricQuestions, d.Metric)
	require.EqualValues(t, 5, d.Used)
	require.True(t, d.ResetsAt.Equal(cycleVN(2026, 12, 27, 0)))

	// tokens counted after the entitlement was read, inside the cycle
	ent, err := g.Entitlement(ctx, 10003, "user-1")
	require.NoError(t, err)
	counters.rows["tenant/10003"] = append(counters.rows["tenant/10003"],
		&types.UsageCounter{Metric: "tokens", PeriodKey: "2026-12-03", Value: 100})
	_, err = g.reserveTokens(ctx, ent)
	d = limitDenial(t, err)
	require.Equal(t, types.UsageMetricTokens, d.Metric)
	require.EqualValues(t, 1000, d.Used)
	require.True(t, d.ResetsAt.Equal(cycleVN(2026, 12, 27, 0)))
}

// cycleFixture is the plan service and its guard on SQLite.
type cycleFixture struct {
	db       *gorm.DB
	svc      *usagePlanService
	counters interfaces.UsageCounterRepository
	now      time.Time
}

func newCycleFixture(t *testing.T, plans ...*types.UsagePlan) *cycleFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.UsageCounter{}, &types.UsagePlan{}, &types.UsageSubscription{}, &types.UsageSeat{}))
	for _, p := range plans {
		require.NoError(t, db.Create(p).Error)
	}
	counters := repository.NewUsageCounterRepository(db)
	f := &cycleFixture{db: db, counters: counters}
	f.svc = NewUsagePlanService(repository.NewUsagePlanRepository(db), counters, nil, nil, nil, nil, nil).(*usagePlanService)
	f.svc.now = func() time.Time { return f.now }
	f.svc.guard.now = f.svc.now
	return f
}

func (f *cycleFixture) use(t *testing.T, scope, id, day string, tokens int64) {
	t.Helper()
	require.NoError(t, f.counters.Add(context.Background(), []types.UsageIncrement{
		{ScopeType: scope, ScopeID: id, Metric: types.UsageMetricTokens, PeriodKey: day, Delta: tokens},
	}))
}

func (f *cycleFixture) subscribe(t *testing.T, userID, planID string) *types.UsageSubscriptionView {
	t.Helper()
	v, err := f.svc.CreateSubscription(context.Background(), &types.UsageSubscription{
		ScopeType: "user", ScopeID: userID, PlanID: planID, Status: types.UsageSubscriptionActive, StartsAt: f.now})
	require.NoError(t, err)
	return v
}

func (f *cycleFixture) tokensLimit(t *testing.T, userID string) types.UsageLimitStatus {
	t.Helper()
	ent, err := f.svc.guard.Entitlement(context.Background(), 0, userID)
	require.NoError(t, err)
	require.NotNil(t, ent)
	require.Len(t, ent.Limits, 1)
	return ent.Limits[0]
}

func personalTokensPlan(id string, limit, price int64) *types.UsagePlan {
	return &types.UsagePlan{ID: id, Code: id, Name: id, ScopeKind: "user", Mode: "pool", IsActive: true,
		PriceVND: price, Limits: types.UsageLimits{monthLimit(types.UsageMetricTokens, limit)}}
}

// Switching plans hands out no fresh quota: a replaced current paid package
// goes on counting in the new one's first cycle, and switching back finds
// the quota used up for that package's whole first cycle.
func TestUsagePlanSwitchCarriesTheCycle(t *testing.T) {
	f := newCycleFixture(t, personalTokensPlan("plan-a", 4_000_000, 100_000), personalTokensPlan("plan-b", 8_000_000, 200_000))

	f.now = cycleVN(2026, 11, 26, 10)
	f.subscribe(t, "u1", "plan-a")
	f.use(t, "guest", "u1", "2026-11-26", 4_000_000)
	require.True(t, f.tokensLimit(t, "u1").Exhausted)

	f.now = cycleVN(2026, 11, 27, 10)
	v := f.subscribe(t, "u1", "plan-b")
	require.NotNil(t, v.CycleCarryFrom)
	require.True(t, v.CycleCarryFrom.Equal(cycleVN(2026, 11, 26, 0)))
	lim := f.tokensLimit(t, "u1")
	require.EqualValues(t, 4_000_000, lim.Remaining)
	require.True(t, lim.PeriodStart.Equal(cycleVN(2026, 11, 26, 0)))
	require.True(t, v.CycleCarryUntil.Equal(cycleVN(2026, 12, 27, 0)))
	require.True(t, lim.ResetsAt.Equal(cycleVN(2026, 12, 27, 0)), "A's cycle end, when the carry stops")
	f.use(t, "guest", "u1", "2026-11-27", 4_000_000)
	require.True(t, f.tokensLimit(t, "u1").Exhausted)

	f.now = cycleVN(2026, 11, 28, 10)
	v = f.subscribe(t, "u1", "plan-a")
	require.True(t, v.CycleCarryFrom.Equal(cycleVN(2026, 11, 26, 0)))
	require.True(t, v.CycleCarryUntil.Equal(cycleVN(2026, 12, 28, 0)), "B's cycle end")
	require.True(t, f.tokensLimit(t, "u1").Exhausted)
	f.now = cycleVN(2026, 12, 27, 23)
	require.True(t, f.tokensLimit(t, "u1").Exhausted, "until B's cycle would have ended")
	// then the second A's own cycle 0 [28/11, 29/12): nothing used since 28/11
	f.now = cycleVN(2026, 12, 28, 0)
	lim = f.tokensLimit(t, "u1")
	require.False(t, lim.Exhausted)
	require.EqualValues(t, 0, lim.Used)
	require.True(t, lim.PeriodStart.Equal(cycleVN(2026, 11, 28, 0)))
	require.True(t, lim.ResetsAt.Equal(cycleVN(2026, 12, 29, 0)))
}

// The carry stops at the replaced package's cycle boundary: then the new
// plan's own cycle counts, from its purchase date.
func TestUsagePlanSwitchCarryEndsAtTheReplacedCycle(t *testing.T) {
	f := newCycleFixture(t, personalTokensPlan("plan-a", 4_000_000, 49_000), personalTokensPlan("plan-b", 8_000_000, 99_000))

	f.now = cycleVN(2026, 11, 1, 10)
	f.subscribe(t, "u1", "plan-a")
	f.use(t, "guest", "u1", "2026-11-05", 4_000_000)

	f.now = cycleVN(2026, 11, 10, 10)
	v := f.subscribe(t, "u1", "plan-b")
	require.True(t, v.CycleCarryFrom.Equal(cycleVN(2026, 11, 1, 0)))
	require.True(t, v.CycleCarryUntil.Equal(cycleVN(2026, 12, 2, 0)))
	lim := f.tokensLimit(t, "u1")
	require.EqualValues(t, 4_000_000, lim.Used)
	require.True(t, lim.PeriodStart.Equal(cycleVN(2026, 11, 1, 0)))
	require.True(t, lim.ResetsAt.Equal(cycleVN(2026, 12, 2, 0)), "the count changes at A's boundary")
	f.use(t, "guest", "u1", "2026-11-20", 1_000_000)

	// from 2/12, B's own cycle 0 [10/11, 11/12): only usage since 10/11
	f.now = cycleVN(2026, 12, 2, 0)
	lim = f.tokensLimit(t, "u1")
	require.EqualValues(t, 1_000_000, lim.Used)
	require.True(t, lim.PeriodStart.Equal(cycleVN(2026, 11, 10, 0)))
	require.True(t, lim.ResetsAt.Equal(cycleVN(2026, 12, 11, 0)))
}

// A switch late in the replaced cycle: once that cycle ends, the new plan
// has its full quota minus what was used since the switch.
func TestUsagePlanSwitchLateInTheCycle(t *testing.T) {
	f := newCycleFixture(t, personalTokensPlan("plan-a", 4_000_000, 49_000), personalTokensPlan("plan-b", 8_000_000, 99_000))

	f.now = cycleVN(2026, 11, 1, 10)
	f.subscribe(t, "u1", "plan-a")
	f.use(t, "guest", "u1", "2026-11-20", 3_000_000)

	f.now = cycleVN(2026, 11, 30, 10)
	f.subscribe(t, "u1", "plan-b")
	require.EqualValues(t, 5_000_000, f.tokensLimit(t, "u1").Remaining)
	f.use(t, "guest", "u1", "2026-12-01", 500_000)

	f.now = cycleVN(2026, 12, 2, 0)
	lim := f.tokensLimit(t, "u1")
	require.EqualValues(t, 500_000, lim.Used)
	require.EqualValues(t, 7_500_000, lim.Remaining)
	require.True(t, lim.ResetsAt.Equal(cycleVN(2026, 12, 31, 0)))
}

// A free package replaced (a welcome gift) carries nothing: the bought one
// starts a fresh quota.
func TestUsageFreeToPaidStartsAFreshCycle(t *testing.T) {
	f := newCycleFixture(t, personalTokensPlan("plan-free", 4_000_000, 0), personalTokensPlan("plan-a", 4_000_000, 100_000))

	f.now = cycleVN(2026, 11, 20, 10)
	f.subscribe(t, "u1", "plan-free")
	f.use(t, "guest", "u1", "2026-11-25", 4_000_000)
	f.now = cycleVN(2026, 11, 26, 10)
	require.True(t, f.tokensLimit(t, "u1").Exhausted)

	v := f.subscribe(t, "u1", "plan-a")
	require.Nil(t, v.CycleCarryFrom)
	lim := f.tokensLimit(t, "u1")
	require.EqualValues(t, 0, lim.Used)
	require.True(t, lim.PeriodStart.Equal(cycleVN(2026, 11, 26, 0)))
}

// A lapsed subscription brought back by an admin edit restarts its cycles
// on that day; the days used since its start no longer count.
func TestUsageRevivedSubscriptionRestartsTheCycle(t *testing.T) {
	f := newCycleFixture(t, personalTokensPlan("plan-a", 1000, 100_000))
	f.now = cycleVN(2026, 10, 1, 10)
	v := f.subscribe(t, "u1", "plan-a")
	ended := cycleVN(2026, 11, 2, 0)
	sub := *v.UsageSubscription
	sub.EndsAt = &ended
	require.NoError(t, f.db.Model(&types.UsageSubscription{}).Where("id = ?", sub.ID).Update("ends_at", ended).Error)

	// used after the lapse, inside the old anchor's cycle [2/12, 2/1)
	f.use(t, "guest", "u1", "2026-12-02", 900)
	f.now = cycleVN(2026, 12, 3, 10)
	until := cycleVN(2027, 1, 3, 0)
	sub.EndsAt = &until
	sub.Plan = nil
	updated, err := f.svc.UpdateSubscription(context.Background(), &sub)
	require.NoError(t, err)
	require.NotNil(t, updated.CycleAnchor)
	require.True(t, updated.CycleAnchor.Equal(f.now))
	require.EqualValues(t, 0, updated.Limits[0].Used)
	require.True(t, updated.Limits[0].PeriodStart.Equal(cycleVN(2026, 12, 3, 0)))

	stored, err := f.svc.repo.GetSubscription(context.Background(), sub.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.CycleAnchor)
	require.True(t, stored.CycleAnchor.Equal(f.now))
	require.EqualValues(t, 0, f.tokensLimit(t, "u1").Used)

	// a later edit of the current subscription keeps the anchor
	stored.Note = "edited"
	stored.Plan = nil
	f.now = cycleVN(2026, 12, 10, 10)
	updated, err = f.svc.UpdateSubscription(context.Background(), stored)
	require.NoError(t, err)
	require.True(t, updated.CycleAnchor.Equal(cycleVN(2026, 12, 3, 10)))
}
