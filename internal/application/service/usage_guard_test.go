package service

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// fakeUsagePlanRepo serves active subscriptions and seats from memory.
type fakeUsagePlanRepo struct {
	interfaces.UsagePlanRepository
	active map[string]*types.UsageSubscription // key scopeType/scopeID
	seats  map[string]bool                     // key subID/userID
}

func (f *fakeUsagePlanRepo) GetActiveSubscription(_ context.Context, scopeType, scopeID string) (*types.UsageSubscription, error) {
	return f.active[scopeType+"/"+scopeID], nil
}

func (f *fakeUsagePlanRepo) HasSeat(_ context.Context, subID, userID string) (bool, error) {
	return f.seats[subID+"/"+userID], nil
}

// countingRepo returns fixed counter rows for one scope.
type countingRepo struct {
	fakeUsageCounterRepo
	rows    map[string][]*types.UsageCounter // key scopeType/scopeID
	getMany int                              // GetMany calls
}

func (c *countingRepo) Get(_ context.Context, scopeType, scopeID string, _ []string) ([]*types.UsageCounter, error) {
	return c.rows[scopeType+"/"+scopeID], nil
}

func (c *countingRepo) GetMany(_ context.Context, scopeType string, scopeIDs, _ []string) ([]*types.UsageCounter, error) {
	c.getMany++
	var out []*types.UsageCounter
	for _, id := range scopeIDs {
		for _, row := range c.rows[scopeType+"/"+id] {
			r := *row
			r.ScopeType, r.ScopeID = scopeType, id
			out = append(out, &r)
		}
	}
	return out, nil
}

// SumDays sums the day rows of one scope, as the repository does.
func (c *countingRepo) SumDays(
	_ context.Context, scopeType, scopeID string, metrics []string, fromDay, toDay string,
) (map[string]int64, error) {
	out := map[string]int64{}
	for _, row := range c.rows[scopeType+"/"+scopeID] {
		if len(row.PeriodKey) == 10 && row.PeriodKey >= fromDay && row.PeriodKey <= toDay &&
			slices.Contains(metrics, row.Metric) {
			out[row.Metric] += row.Value
		}
	}
	return out, nil
}

type enforcingSettings struct {
	interfaces.SystemSettingService
	on bool
}

func (s enforcingSettings) GetBool(context.Context, string, string, bool) bool { return s.on }

var guardNow = time.Date(2026, 10, 13, 3, 0, 0, 0, time.UTC) // 2026-10-13 in Vietnam

func poolPlan(limits ...types.UsageLimit) *types.UsagePlan {
	return &types.UsagePlan{ID: "plan-1", Code: "basic", Name: "Basic", ScopeKind: "tenant", Mode: "pool", Limits: limits}
}

func newGuard(plans *fakeUsagePlanRepo, counters *countingRepo, on bool) *usageGuard {
	return &usageGuard{plans: plans, counters: counters, settings: enforcingSettings{on: on}, now: func() time.Time { return guardNow }}
}

func denialReason(t *testing.T, err error) string {
	t.Helper()
	require.Error(t, err)
	appErr, ok := err.(*apperrors.AppError)
	require.True(t, ok)
	require.Equal(t, apperrors.ErrTooManyRequests, appErr.Code)
	d, ok := appErr.Details.(types.UsageDenial)
	require.True(t, ok)
	return d.Reason
}

func TestUsageGuardOffLetsEveryoneThrough(t *testing.T) {
	g := newGuard(&fakeUsagePlanRepo{}, &countingRepo{}, false)
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-1"))
}

func TestUsageGuardSystemAdminExempt(t *testing.T) {
	g := newGuard(&fakeUsagePlanRepo{}, &countingRepo{}, true)
	ctx := context.WithValue(context.Background(), types.SystemAdminContextKey, true)
	require.NoError(t, checkTurn(g, ctx, 10003, "user-1"))
}

func TestUsageGuardNoSubscriptionBlocks(t *testing.T) {
	g := newGuard(&fakeUsagePlanRepo{}, &countingRepo{}, true)
	err := checkTurn(g, context.Background(), 10003, "user-1")
	require.Equal(t, types.UsageDenialNoSubscription, denialReason(t, err))
}

func TestUsageGuardPoolLimitAgainstTenantCounters(t *testing.T) {
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", PlanID: "plan-1", Mode: "pool", Status: "active", StartsAt: guardNow.Add(-time.Hour),
			Plan: poolPlan(types.UsageLimit{Metric: "questions", Period: "day", Limit: 10})},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 9}},
		"user/user-1":  {{Metric: "questions", PeriodKey: "2026-10-13", Value: 50}}, // ignored in pool mode
	}}
	g := newGuard(plans, counters, true)
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-1"))

	counters.rows["tenant/10003"][0].Value = 10
	err := checkTurn(g, context.Background(), 10003, "user-1")
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))

	ent, err := g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "tenant", ent.Source)
	require.Equal(t, "tenant", ent.CountedScope)
	require.Len(t, ent.Limits, 1)
	require.True(t, ent.Limits[0].Exhausted)
	require.Equal(t, int64(0), ent.Limits[0].Remaining)
}

func TestUsageGuardOverrideBeatsPlanLimits(t *testing.T) {
	override := types.UsageLimits{{Metric: "tokens", Period: "month", Limit: 1000}}
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", Mode: "pool", Status: "active", LimitsOverride: &override,
			Plan: poolPlan(types.UsageLimit{Metric: "questions", Period: "day", Limit: 1})},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {
			{Metric: "questions", PeriodKey: "2026-10-13", Value: 99},
			{Metric: "tokens", PeriodKey: "2026-10-13", Value: 999},
		},
	}}
	g := newGuard(plans, counters, true)
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-1"))
}

func TestUsageGuardExpiredSubscriptionBlocks(t *testing.T) {
	ended := guardNow.Add(-time.Minute)
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", Mode: "pool", Status: "active", EndsAt: &ended, Plan: poolPlan()},
	}}
	g := newGuard(plans, &countingRepo{}, true)
	err := checkTurn(g, context.Background(), 10003, "user-1")
	require.Equal(t, types.UsageDenialExpired, denialReason(t, err))
}

func TestUsageGuardLapsedTenantPackageYieldsToOwnPackage(t *testing.T) {
	ended := guardNow.Add(-time.Minute)
	later := guardNow.Add(48 * time.Hour)
	own := &types.UsageSubscription{ID: "sub-u", Mode: "pool", Status: "active", EndsAt: &later,
		Plan: &types.UsagePlan{Name: "Go", Code: "go", ScopeKind: "user", Limits: types.UsageLimits{{Metric: "questions", Period: "day", Limit: 5}}}}
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-t", Mode: "pool", Status: "active", EndsAt: &ended, Plan: poolPlan()},
		"user/user-1":  own,
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		// the own package's turns, wherever it paid (guest scope)
		"guest/user-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 2}},
		// turns an organization paid do not draw on it
		"user/user-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 4}},
	}}
	g := newGuard(plans, counters, true)

	// the person's own current package governs, counted on their own counters
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-1"))
	ent, err := g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "user", ent.Source)
	require.Equal(t, "sub-u", ent.SubscriptionID)
	require.False(t, ent.Expired)
	require.Equal(t, int64(3), ent.Limits[0].Remaining)
	require.NotNil(t, ent.LapsedTenant)
	require.Equal(t, "sub-t", ent.LapsedTenant.SubscriptionID)
	require.Equal(t, "Basic", ent.LapsedTenant.PlanName)

	// a seat package that lapsed: a member without a seat still falls back
	plans.active["tenant/10003"] = &types.UsageSubscription{ID: "sub-t", Mode: "seat", Seats: 1, Status: "active", EndsAt: &ended, Plan: poolPlan()}
	ent, err = g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "sub-u", ent.SubscriptionID)
	require.True(t, ent.HasSeat)
	require.Equal(t, "user", ent.CountedScope)

	// someone without a package of their own still gets "expired"
	err = checkTurn(g, context.Background(), 10003, "user-2")
	require.Equal(t, types.UsageDenialExpired, denialReason(t, err))

	// an own package that also lapsed: the Tổ chức one is reported
	own.EndsAt = &ended
	ent, err = g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "tenant", ent.Source)
	require.True(t, ent.Expired)
	require.Nil(t, ent.LapsedTenant)

	// a guest-plan subscription never stands in for the Tổ chức package
	own.EndsAt = &later
	own.Plan = &types.UsagePlan{ID: types.UsageGuestPlanID, Name: "Khách", ScopeKind: "user"}
	err = checkTurn(g, context.Background(), 10003, "user-1")
	require.Equal(t, types.UsageDenialExpired, denialReason(t, err))

	// machine principals keep the Tổ chức package (no person to fall back on)
	err = checkTurn(g, context.Background(), 10003, "system-10003")
	require.Equal(t, types.UsageDenialExpired, denialReason(t, err))

	// a Tổ chức package that starts later is "not started", not "ended"
	plans.active["tenant/10003"] = &types.UsageSubscription{ID: "sub-t", Mode: "pool", Status: "active",
		StartsAt: later, Plan: poolPlan()}
	ent, err = g.Entitlement(context.Background(), 10003, "user-2")
	require.NoError(t, err)
	require.True(t, ent.Expired)
	require.True(t, ent.NotStarted)
	require.NotNil(t, ent.StartsAt)
	require.True(t, ent.StartsAt.Equal(later))
	// the refusal stays "expired" but says when the package starts
	err = checkTurn(g, context.Background(), 10003, "user-2")
	require.Equal(t, types.UsageDenialExpired, denialReason(t, err))
	d := err.(*apperrors.AppError).Details.(types.UsageDenial)
	require.NotNil(t, d.StartsAt)
	require.True(t, d.StartsAt.Equal(later))
	p, err := g.PreviewSession(context.Background(), 10003, "user-2", "", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, p.Denied)
	require.NotNil(t, p.DenialStartsAt)
	own.Plan = &types.UsagePlan{Name: "Go", Code: "go", ScopeKind: "user"}
	ent, err = g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "sub-u", ent.SubscriptionID)
	require.True(t, ent.LapsedTenant.NotStarted)
	// an ended package is not "not started"
	plans.active["tenant/10003"] = &types.UsageSubscription{ID: "sub-t", Mode: "pool", Status: "active", EndsAt: &ended, Plan: poolPlan()}
	ent, err = g.Entitlement(context.Background(), 10003, "user-2")
	require.NoError(t, err)
	require.True(t, ent.Expired)
	require.False(t, ent.NotStarted)
	require.Nil(t, ent.StartsAt)
	err = checkTurn(g, context.Background(), 10003, "user-2")
	require.Nil(t, err.(*apperrors.AppError).Details.(types.UsageDenial).StartsAt)
}

func TestUsageGuardSeatModeNeedsSeatAndCountsUser(t *testing.T) {
	plans := &fakeUsagePlanRepo{
		active: map[string]*types.UsageSubscription{
			"tenant/10003": {ID: "sub-1", Mode: "seat", Seats: 2, Status: "active",
				Plan: poolPlan(types.UsageLimit{Metric: "questions", Period: "month", Limit: 100})},
		},
		seats: map[string]bool{"sub-1/user-1": true},
	}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 1000}},
		"user/user-1":  {{Metric: "questions", PeriodKey: "2026-10-13", Value: 10}},
	}}
	g := newGuard(plans, counters, true)
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-1"))
	err := checkTurn(g, context.Background(), 10003, "user-2")
	require.Equal(t, types.UsageDenialNoSeat, denialReason(t, err))
	// Machine principals have no seat: they draw on the workspace counters
	// under seats × the per-seat limit (1000 used of 2 × 100).
	err = checkTurn(g, context.Background(), 10003, "system-10003")
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))
	require.EqualValues(t, 200, err.(*apperrors.AppError).Details.(types.UsageDenial).Limit)
}

// A machine principal (IM, API key) of a seat package is checked against the
// organization's counters, which every member's turn also feeds, at seats ×
// the per-seat limit; a seat holder keeps their own counters.
func TestUsageGuardSeatModeMachinePrincipalUsesScaledWorkspaceLimits(t *testing.T) {
	sub := &types.UsageSubscription{ID: "sub-1", Mode: "seat", Seats: 3, Status: "active",
		Plan: poolPlan(types.UsageLimit{Metric: "tokens", Period: "month", Limit: 1000})}
	plans := &fakeUsagePlanRepo{
		active: map[string]*types.UsageSubscription{"tenant/10003": sub},
		seats:  map[string]bool{"sub-1/user-1": true},
	}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {{Metric: "tokens", PeriodKey: "2026-10-13", Value: 2999}},
		"user/user-1":  {{Metric: "tokens", PeriodKey: "2026-10-13", Value: 10}},
	}}
	g := newGuard(plans, counters, true)
	ctx := context.Background()

	ent, err := g.Entitlement(ctx, 10003, "system-10003")
	require.NoError(t, err)
	require.True(t, ent.HasSeat)
	require.Equal(t, "tenant", ent.CountedScope)
	require.Equal(t, "tenant", ent.CounterScopeType)
	require.Equal(t, "10003", ent.CounterScopeID)
	require.EqualValues(t, 3000, ent.Limits[0].Limit)
	require.NoError(t, checkTurn(g, ctx, 10003, "system-10003"))

	counters.rows["tenant/10003"][0].Value = 3000
	err = checkTurn(g, ctx, 10003, "system-10003")
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))
	d := err.(*apperrors.AppError).Details.(types.UsageDenial)
	require.EqualValues(t, 3000, d.Limit)
	require.EqualValues(t, 3000, d.Used)

	// the seat holder is counted on their own row, not the organization's
	require.NoError(t, checkTurn(g, ctx, 10003, "user-1"))
	ent, err = g.Entitlement(ctx, 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "user", ent.CountedScope)
	require.EqualValues(t, 1000, ent.Limits[0].Limit)

	// Seats 0 counts as one seat
	sub.Seats = 0
	err = checkTurn(g, ctx, 10003, "system-10003")
	require.EqualValues(t, 1000, err.(*apperrors.AppError).Details.(types.UsageDenial).Limit)
	counters.rows["tenant/10003"][0].Value = 999
	require.NoError(t, checkTurn(g, ctx, 10003, "system-10003"))

	// an unlimited limit stays unlimited
	sub.Seats = 3
	sub.Plan = poolPlan(types.UsageLimit{Metric: "tokens", Period: "month", Limit: 0})
	counters.rows["tenant/10003"][0].Value = 1 << 40
	require.NoError(t, checkTurn(g, ctx, 10003, "system-10003"))
	ent, err = g.Entitlement(ctx, 10003, "system-10003")
	require.NoError(t, err)
	require.Zero(t, ent.Limits[0].Limit)
}

func TestSeatPoolLimits(t *testing.T) {
	in := types.UsageLimits{{Metric: "tokens", Period: "month", Limit: 4000000}, {Metric: "questions", Period: "day", Limit: 0},
		{Metric: "questions", Period: "month", Limit: math.MaxInt64 / 2}}
	out := seatPoolLimits(in, 3)
	require.EqualValues(t, 12000000, out[0].Limit)
	require.Zero(t, out[1].Limit)
	require.EqualValues(t, int64(math.MaxInt64), out[2].Limit)
	require.EqualValues(t, 4000000, in[0].Limit, "the plan's limits are not changed")
	require.EqualValues(t, 4000000, seatPoolLimits(in, 0)[0].Limit)
}

// A seat package that gives the person no seat does not cover them: their
// own current package pays (joining an organization never takes it away);
// without one the refusal stays "no seat".
func TestUsageGuardSeatlessMemberFallsBackToOwnPackage(t *testing.T) {
	later := guardNow.Add(48 * time.Hour)
	own := &types.UsageSubscription{ID: "sub-u", Mode: "pool", Status: "active", EndsAt: &later,
		Plan: &types.UsagePlan{Name: "Cơ bản cá nhân", Code: "co-ban-ca-nhan", ScopeKind: "user",
			Limits: types.UsageLimits{{Metric: "questions", Period: "day", Limit: 5}}}}
	plans := &fakeUsagePlanRepo{
		active: map[string]*types.UsageSubscription{
			"tenant/10003": {ID: "sub-t", Mode: "seat", Seats: 2, Status: "active",
				Plan: poolPlan(types.UsageLimit{Metric: "questions", Period: "month", Limit: 100})},
			"user/user-2": own,
		},
		seats: map[string]bool{"sub-t/user-1": true},
	}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"guest/user-2": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 1}},
	}}
	g := newGuard(plans, counters, true)

	ent, err := g.Entitlement(context.Background(), 10003, "user-2")
	require.NoError(t, err)
	require.Equal(t, "user", ent.Source)
	require.Equal(t, "sub-u", ent.SubscriptionID)
	require.True(t, ent.HasSeat)
	require.Nil(t, ent.LapsedTenant)
	require.Equal(t, int64(4), ent.Limits[0].Remaining)
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-2"))
	// the meter counts those turns where the package is checked
	require.True(t, g.PersonalPackagePays(context.Background(), 10003, "user-2"))
	require.False(t, g.PersonalPackagePays(context.Background(), 10003, "user-1"), "seat holder: organization pays")
	require.False(t, g.PersonalPackagePays(context.Background(), 10003, "system-10003"))
	// the person's side lands in the guest scope; the organization's
	// counters (and its member report) stay out of it, the platform row
	// keeps the turn in the totals
	inc := buildUsageIncrements(context.Background(), 10003, "user-2", "s1", guardNow,
		map[string]int64{types.UsageMetricQuestions: 1}, g)
	got := map[string]bool{}
	for _, i := range inc {
		got[i.ScopeType+"/"+i.ScopeID] = true
	}
	require.True(t, got["guest/user-2"])
	require.True(t, got["tenant/"+types.UsagePersonalPaidTenantScopeID])
	require.True(t, got["session/s1"])
	require.False(t, got["tenant/10003"])
	require.False(t, got["user/user-2"])
	require.False(t, got["member/"+types.UsageMemberScopeID(10003, "user-2")])
	// the seat holder's turn is the organization's
	inc = buildUsageIncrements(context.Background(), 10003, "user-1", "", guardNow,
		map[string]int64{types.UsageMetricQuestions: 1}, g)
	got = map[string]bool{}
	for _, i := range inc {
		got[i.ScopeType+"/"+i.ScopeID] = true
	}
	require.True(t, got["tenant/10003"])
	require.True(t, got["user/user-1"])
	require.True(t, got["member/"+types.UsageMemberScopeID(10003, "user-1")])

	// the seat holder stays on the Tổ chức package
	ent, err = g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "sub-t", ent.SubscriptionID)

	// an own package that ended: still "no seat"
	ended := guardNow.Add(-time.Minute)
	own.EndsAt = &ended
	require.Equal(t, types.UsageDenialNoSeat, denialReason(t, checkTurn(g, context.Background(), 10003, "user-2")))

	// a guest plan never stands in for a seat
	own.EndsAt = &later
	own.Plan = &types.UsagePlan{ID: types.UsageGuestPlanID, Name: "Khách", ScopeKind: "user"}
	require.Equal(t, types.UsageDenialNoSeat, denialReason(t, checkTurn(g, context.Background(), 10003, "user-2")))
}

func TestUsageGuardPersonalSubscriptionWhenWorkspaceHasNone(t *testing.T) {
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"user/user-1": {ID: "sub-u", Mode: "pool", Status: "active",
			Plan: &types.UsagePlan{Code: "personal", ScopeKind: "user", Limits: types.UsageLimits{{Metric: "questions", Period: "day", Limit: 5}}}},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"guest/user-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 5}},
	}}
	g := newGuard(plans, counters, true)
	err := checkTurn(g, context.Background(), 10003, "user-1")
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))
	ent, err := g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, "user", ent.Source)
	require.Equal(t, "personal", ent.PlanCode)
}

func TestUsageLimitsValidate(t *testing.T) {
	require.NoError(t, types.UsageLimits{{Metric: "questions", Period: "day", Limit: 1}}.Validate())
	require.Error(t, types.UsageLimits{{Metric: "words", Period: "day", Limit: 1}}.Validate())
	require.Error(t, types.UsageLimits{{Metric: "tokens", Period: "week", Limit: 1}}.Validate())
	require.Error(t, types.UsageLimits{{Metric: "tokens", Period: "month", Limit: -1}}.Validate())
}

// adminPlanRepo also lists plans and records created subscriptions.
type adminPlanRepo struct {
	fakeUsagePlanRepo
	plans []*types.UsagePlan
}

func (f *adminPlanRepo) ListPlans(context.Context, bool) ([]*types.UsagePlan, error) {
	return f.plans, nil
}

func (f *adminPlanRepo) CreateSubscription(_ context.Context, sub *types.UsageSubscription) error {
	for _, p := range f.plans {
		if p.ID == sub.PlanID {
			sub.Plan = p
		}
	}
	f.active[sub.ScopeType+"/"+sub.ScopeID] = sub
	return nil
}

func TestUsageGuardSystemAdminGetsTheirOwnPackage(t *testing.T) {
	adminPlan := &types.UsagePlan{ID: "plan-sa", Code: types.UsageSystemAdminPlanCode, Name: "Quản trị hệ thống", ScopeKind: "user", Mode: "pool"}
	plans := &adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			// the workspace is seat mode and the admin holds no seat
			"tenant/10003": {ID: "sub-t", Mode: "seat", Status: "active", Plan: poolPlan()},
		}},
		plans: []*types.UsagePlan{poolPlan(), adminPlan},
	}
	g := &usageGuard{plans: plans, counters: &countingRepo{}, settings: enforcingSettings{on: true}, now: func() time.Time { return guardNow }}
	ctx := context.WithValue(context.Background(), types.SystemAdminContextKey, true)

	ent, err := g.Entitlement(ctx, 10003, "admin-1")
	require.NoError(t, err)
	require.Equal(t, types.UsageSystemAdminPlanCode, ent.PlanCode)
	require.Equal(t, "user", ent.Source)
	require.True(t, ent.HasSeat)
	require.Empty(t, ent.Limits)
	require.NotNil(t, plans.active["user/admin-1"], "the subscription is created, not faked")

	// revoked: the leftover package no longer counts, the workspace's does
	ent, err = g.Entitlement(context.Background(), 10003, "admin-1")
	require.NoError(t, err)
	require.Equal(t, "tenant", ent.Source)
	require.False(t, ent.HasSeat)
	ent, err = g.Entitlement(context.Background(), 0, "admin-1")
	require.NoError(t, err)
	require.Nil(t, ent)
}

// checkTurn is CheckTurn without the grant, for tests about the denial.
func checkTurn(g *usageGuard, ctx context.Context, tenantID uint64, userID string) error {
	_, err := g.CheckTurn(ctx, tenantID, userID, "", types.SessionCapHard)
	return err
}

func TestUsageGuardGrantCarriesPlanFeatures(t *testing.T) {
	plan := poolPlan()
	plan.Features = types.JSON(`{"agent.turn_token_cap": 300000, "context.history_tokens": 32768,
		"session.max_turns": 15, "ui.theme": "dark"}`)
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", Mode: "pool", Status: "active", Plan: plan},
	}}
	g := newGuard(plans, &countingRepo{}, true)
	grant, err := g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	require.Equal(t, types.UsagePlanFeatures{TurnTokenCap: 300000, HistoryTokens: 32768, SessionMaxTurns: 15},
		grant.Features)

	// enforcement off and SuperAdmins: a grant without caps
	off := newGuard(plans, &countingRepo{}, false)
	grant, err = off.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, grant.Features.IsZero())
	admin := context.WithValue(context.Background(), types.SystemAdminContextKey, true)
	grant, err = g.CheckTurn(admin, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, grant.Features.IsZero())
}

func TestNormalizePlanValidatesFeatures(t *testing.T) {
	ok := &types.UsagePlan{Code: "c", Name: "n",
		Features: types.JSON(`{"agent.max_iterations": 8, "other": [1, 2]}`)}
	require.NoError(t, normalizePlan(ok))
	require.JSONEq(t, `{"agent.max_iterations": 8, "other": [1, 2]}`, string(ok.Features))

	for _, bad := range []string{
		`{"agent.turn_token_cap": -1}`,
		`{"session.max_tokens": 1.5}`,
		`{"context.history_tokens": "lots"}`,
		`[1]`,
	} {
		plan := &types.UsagePlan{Code: "c", Name: "n", Features: types.JSON(bad)}
		require.Error(t, normalizePlan(plan), bad)
	}
	empty := &types.UsagePlan{Code: "c", Name: "n"}
	require.NoError(t, normalizePlan(empty))
	require.Equal(t, "{}", string(empty.Features))
}

func sessionCappedGuard(turns, tokens int64) *usageGuard {
	plan := poolPlan()
	plan.Features = types.JSON(`{"session.max_turns": 15, "session.max_tokens": 1000000}`)
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", Mode: "pool", Status: "active", Plan: plan},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"session/sess-1": {
			{Metric: "questions", PeriodKey: "all", Value: turns},
			{Metric: "tokens", PeriodKey: "all", Value: tokens},
		},
	}}
	return newGuard(plans, counters, true)
}

// A session that used up its turns is refused with session_limit, carrying
// the session so the client can continue it; another session is unaffected.
func TestUsageGuardSessionCapRefusesWithSessionLimit(t *testing.T) {
	g := sessionCappedGuard(15, 10)
	_, err := g.CheckTurn(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.Equal(t, types.UsageDenialSessionLimit, denialReason(t, err))
	d := err.(*apperrors.AppError).Details.(types.UsageDenial)
	require.Equal(t, "questions", d.Metric)
	require.Equal(t, int64(15), d.Limit)
	require.Equal(t, "sess-1", d.SessionID)

	grant, err := g.CheckTurn(context.Background(), 10003, "user-1", "sess-2", types.SessionCapHard)
	require.NoError(t, err)
	require.False(t, grant.Session.Warning)

	// tokens cap the same way
	g = sessionCappedGuard(1, 1000000)
	_, err = g.CheckTurn(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.Equal(t, types.UsageDenialSessionLimit, denialReason(t, err))
}

// Document-bound sessions only warn: the turn goes through, marked reached.
func TestUsageGuardSoftSessionCapWarnsOnly(t *testing.T) {
	g := sessionCappedGuard(20, 10)
	grant, err := g.CheckTurn(context.Background(), 10003, "user-1", "sess-1", types.SessionCapSoft)
	require.NoError(t, err)
	require.True(t, grant.Session.Reached)
	require.True(t, grant.Session.Soft)
	require.True(t, grant.Session.Warning)
}

// From 80% of a cap, counting the coming turn, the grant warns.
func TestUsageGuardSessionWarningAtEightyPercent(t *testing.T) {
	grant, err := sessionCappedGuard(10, 0).CheckTurn(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.False(t, grant.Session.Warning, "the 11th of 15 turns is under 80%%")
	grant, err = sessionCappedGuard(11, 0).CheckTurn(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, grant.Session.Warning, "the 12th of 15 turns is 80%%")
	require.False(t, grant.Session.Reached)
	grant, err = sessionCappedGuard(1, 800000).CheckTurn(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, grant.Session.Warning)
}

// The preview reports a used-up session instead of refusing it, and reads
// the session counters even with enforcement off.
func TestUsageGuardPreviewSessionNeverRefuses(t *testing.T) {
	g := sessionCappedGuard(15, 10)
	p, err := g.PreviewSession(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, p.Enforced)
	require.Equal(t, "Basic", p.PlanName)
	require.Equal(t, int64(15), p.Features.SessionMaxTurns)
	require.True(t, p.Session.Reached)
	require.False(t, p.Session.Soft)

	p, err = g.PreviewSession(context.Background(), 10003, "user-1", "sess-1", types.SessionCapSoft)
	require.NoError(t, err)
	require.True(t, p.Session.Soft)

	g.settings = enforcingSettings{on: false}
	p, err = g.PreviewSession(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.False(t, p.Enforced)
	require.True(t, p.Features.IsZero())
	require.Equal(t, int64(15), p.Session.Turns)
	require.Zero(t, p.Session.MaxTurns)
	require.False(t, p.Session.Reached)
}

// A caller CheckTurn would refuse is reported as denied, with the reason.
func TestUsageGuardPreviewSessionReportsDenial(t *testing.T) {
	g := newGuard(&fakeUsagePlanRepo{}, &countingRepo{}, true)
	p, err := g.PreviewSession(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, p.Denied)
	require.Equal(t, types.UsageDenialNoSubscription, p.DenialReason)

	p, err = sessionCappedGuard(1, 1).PreviewSession(context.Background(), 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.False(t, p.Denied)
}

// A SuperAdmin previews without caps and without the package lookup that
// could create their subscription.
func TestUsageGuardPreviewSessionSystemAdminUncapped(t *testing.T) {
	g := sessionCappedGuard(3, 10)
	ctx := context.WithValue(context.Background(), types.SystemAdminContextKey, true)
	p, err := g.PreviewSession(ctx, 10003, "user-1", "sess-1", types.SessionCapHard)
	require.NoError(t, err)
	require.False(t, p.Enforced)
	require.True(t, p.Features.IsZero())
	require.Equal(t, int64(3), p.Session.Turns)
}

// unsetSettings answers every bool with the caller's fallback, as the real
// service does for a key no SuperAdmin saved.
type unsetSettings struct {
	interfaces.SystemSettingService
}

func (unsetSettings) GetBool(_ context.Context, _ string, _ string, def bool) bool { return def }

// usage.enforce is ON when unset (the switch is for testing only), in both
// the guard's fallback and the registry default the admin page displays.
func TestUsageEnforceDefaultsOn(t *testing.T) {
	g := &usageGuard{plans: &fakeUsagePlanRepo{}, counters: &countingRepo{}, settings: unsetSettings{}, now: time.Now}
	require.True(t, g.Enforced(context.Background()))
	require.Equal(t, true, registry[types.UsageEnforceSettingKey].Default)
	// a guard built without a settings service exists only in unit tests
	require.False(t, (&usageGuard{}).Enforced(context.Background()))
}
