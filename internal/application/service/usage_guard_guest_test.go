package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

const testPortalID uint64 = 10050

// rolePlanRepo is adminPlanRepo that also records closed subscriptions.
type rolePlanRepo struct {
	adminPlanRepo
	closed []string
}

func (f *rolePlanRepo) UpdateSubscription(_ context.Context, sub *types.UsageSubscription) error {
	if sub.Status != types.UsageSubscriptionActive {
		delete(f.active, sub.ScopeType+"/"+sub.ScopeID)
		f.closed = append(f.closed, sub.ID)
	}
	return nil
}

func guestPlan() *types.UsagePlan {
	return &types.UsagePlan{ID: types.UsageGuestPlanID, Code: types.UsageGuestPlanCode, Name: "Khách", ScopeKind: "user", Mode: "pool",
		Limits: types.UsageLimits{{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 10}}}
}

func portalCtx() context.Context {
	return context.WithValue(context.Background(), types.TenantInfoContextKey,
		&types.Tenant{ID: testPortalID, Kind: types.TenantKindPublicPortal})
}

func guestGuard(plans *rolePlanRepo, counters *countingRepo) *usageGuard {
	return &usageGuard{plans: plans, counters: counters, settings: enforcingSettings{on: true},
		now: func() time.Time { return guardNow }}
}

// The guest plan is retired: a Guest in the portal without a package of
// their own is refused (no package) and nothing is created for them; the
// portal's own subscription is never read.
func TestUsageGuardGuestWithoutPackageRefusedInPortal(t *testing.T) {
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			// a stray portal subscription must not apply
			"tenant/10050": {ID: "sub-portal", Mode: "pool", Status: "active", Plan: poolPlan()},
		}},
		plans: []*types.UsagePlan{poolPlan(), guestPlan()},
	}}
	g := guestGuard(plans, &countingRepo{})
	err := checkTurn(g, portalCtx(), testPortalID, "guest-1")
	require.Equal(t, types.UsageDenialNoSubscription, denialReason(t, err))
	require.Nil(t, plans.active["user/guest-1"], "no guest subscription is created")
	ent, err := g.Entitlement(portalCtx(), testPortalID, "guest-1")
	require.NoError(t, err)
	require.Nil(t, ent)
}

// A guest-plan subscription left from before the plan was retired counts
// for nothing in the portal either.
func TestUsageGuardLegacyGuestPackageRefusedInPortal(t *testing.T) {
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/guest-1": {ID: "sub-g", PlanID: types.UsageGuestPlanID, Mode: "pool", Status: "active", Plan: guestPlan()},
		}},
		plans: []*types.UsagePlan{guestPlan()},
	}}
	g := guestGuard(plans, &countingRepo{})
	err := checkTurn(g, portalCtx(), testPortalID, "guest-1")
	require.Equal(t, types.UsageDenialNoSubscription, denialReason(t, err))
	require.Empty(t, plans.closed)
}

// A package the Guest bought wins over the guest plan.
func TestUsageGuardGuestKeepsOwnPackage(t *testing.T) {
	own := &types.UsagePlan{ID: "plan-own", Code: "ca-nhan", ScopeKind: "user", Mode: "pool"}
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/guest-1": {ID: "sub-own", PlanID: "plan-own", Mode: "pool", Status: "active", Plan: own},
		}},
		plans: []*types.UsagePlan{own, guestPlan()},
	}}
	g := guestGuard(plans, &countingRepo{})
	ent, err := g.Entitlement(portalCtx(), testPortalID, "guest-1")
	require.NoError(t, err)
	require.Equal(t, "ca-nhan", ent.PlanCode)
	require.Empty(t, plans.closed)
}

// The sign-up gift (a personal plan granted at registration) governs a
// Guest in the portal, not the guest plan: the guest plan's daily cap,
// already reached, does not refuse the turn (Guests run the basic agents,
// their package is the only limit).
func TestUsageGuardGuestSignupGiftGovernsPortal(t *testing.T) {
	gift := &types.UsagePlan{ID: "plan-gift", Code: "qua-tang", ScopeKind: "user", Mode: "pool",
		Limits: types.UsageLimits{{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 100}}}
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/guest-1": {ID: "sub-gift", PlanID: "plan-gift", ScopeType: types.UsageScopeUser, ScopeID: "guest-1",
				Mode: "pool", Status: "active", Plan: gift},
		}},
		plans: []*types.UsagePlan{gift, guestPlan()},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"guest/guest-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 10}},
	}}
	g := guestGuard(plans, counters)
	require.NoError(t, checkTurn(g, portalCtx(), testPortalID, "guest-1"))
	ent, err := g.Entitlement(portalCtx(), testPortalID, "guest-1")
	require.NoError(t, err)
	require.Equal(t, "qua-tang", ent.PlanCode)
	require.Equal(t, types.UsageScopeUser, ent.CountedScope)
	require.Empty(t, plans.closed)
	require.Equal(t, "plan-gift", plans.active["user/guest-1"].PlanID)
}

// Outside the portal a guest-plan subscription counts for nothing: a Guest
// who joined a Tổ chức without a package is refused, not given 10 a day.
func TestUsageGuardGuestPackageIgnoredOutsidePortal(t *testing.T) {
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/user-1": {ID: "sub-g", PlanID: types.UsageGuestPlanID, Mode: "pool", Status: "active", Plan: guestPlan()},
		}},
		plans: []*types.UsagePlan{guestPlan()},
	}}
	g := guestGuard(plans, &countingRepo{})
	err := checkTurn(g, context.Background(), 10003, "user-1")
	require.Equal(t, types.UsageDenialNoSubscription, denialReason(t, err))
}

// A plan someone else coded "guest" is never taken for the guest plan: the
// guard knows it by the seeded id only, so a subscription to it is an
// ordinary package, in the portal too.
func TestUsageGuardGuestPlanFoundByIDNotCode(t *testing.T) {
	other := &types.UsagePlan{ID: "plan-other", Code: types.UsageGuestPlanCode, ScopeKind: "user", Mode: "pool"}
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/user-2": {ID: "sub-o", PlanID: "plan-other", Mode: "pool", Status: "active", Plan: other},
		}},
		plans: []*types.UsagePlan{other, guestPlan()},
	}}
	g := guestGuard(plans, &countingRepo{})
	ent, err := g.Entitlement(context.Background(), 10003, "user-2")
	require.NoError(t, err)
	require.Equal(t, "plan-other", ent.PlanID)
	require.NoError(t, checkTurn(g, portalCtx(), testPortalID, "user-2"))
}


// A former Guest promoted to SuperAdmin swaps the guest package for the
// system-admin one instead of keeping 10 questions a day.
func TestUsageGuardSystemAdminReplacesGuestPackage(t *testing.T) {
	adminPlan := &types.UsagePlan{ID: "plan-sa", Code: types.UsageSystemAdminPlanCode, ScopeKind: "user", Mode: "pool"}
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/admin-1": {ID: "sub-g", ScopeType: "user", ScopeID: "admin-1", PlanID: types.UsageGuestPlanID, Mode: "pool",
				Status: "active", Plan: guestPlan()},
		}},
		plans: []*types.UsagePlan{guestPlan(), adminPlan},
	}}
	g := guestGuard(plans, &countingRepo{})
	ctx := context.WithValue(context.Background(), types.SystemAdminContextKey, true)
	ent, err := g.Entitlement(ctx, 10003, "admin-1")
	require.NoError(t, err)
	require.Equal(t, types.UsageSystemAdminPlanCode, ent.PlanCode)
	require.Equal(t, []string{"sub-g"}, plans.closed)
}

// A Guest whose package (bought or the sign-up gift) ended is refused as
// "expired" until they renew: no guest plan stands in. The subscription is
// left as it is for the renewal.
func TestUsageGuardGuestExpiredPackageRefused(t *testing.T) {
	ended := guardNow.Add(-time.Hour)
	own := &types.UsagePlan{ID: "plan-own", Code: "ca-nhan", Name: "Gói cơ bản", ScopeKind: "user", Mode: "pool"}
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/guest-1": {ID: "sub-own", PlanID: "plan-own", Mode: "pool", Status: "active", EndsAt: &ended, Plan: own},
		}},
		plans: []*types.UsagePlan{own, guestPlan()},
	}}
	g := guestGuard(plans, &countingRepo{})
	ent, err := g.Entitlement(portalCtx(), testPortalID, "guest-1")
	require.NoError(t, err)
	require.True(t, ent.Expired)
	require.Equal(t, "sub-own", ent.SubscriptionID)
	require.Equal(t, "Gói cơ bản", ent.PlanName)
	require.Equal(t, types.UsageDenialExpired, denialReason(t, checkTurn(g, portalCtx(), testPortalID, "guest-1")))
	require.Equal(t, "sub-own", plans.active["user/guest-1"].ID, "the subscription is kept for the renewal")
	require.Empty(t, plans.closed)

	// outside the portal too
	require.Equal(t, types.UsageDenialExpired, denialReason(t, checkTurn(g, context.Background(), 10003, "guest-1")))
}

// Portal turns of a package are read from the guest scope the meter writes.
func TestUsageGuardPortalPackageReadsGuestCounters(t *testing.T) {
	own := &types.UsagePlan{ID: "plan-own", Code: "ca-nhan", ScopeKind: "user", Mode: "pool",
		Limits: types.UsageLimits{{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 5}}}
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/guest-1": {ID: "sub-own", PlanID: "plan-own", Mode: "pool", Status: "active", Plan: own},
		}},
		plans: []*types.UsagePlan{own},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"guest/guest-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 5}},
		"user/guest-1":  {{Metric: "questions", PeriodKey: "2026-10-13", Value: 1}},
	}}
	g := guestGuard(plans, counters)
	require.Equal(t, types.UsageDenialLimit, denialReason(t, checkTurn(g, portalCtx(), testPortalID, "guest-1")))
}

// Portal turns are metered under the guest scope, never the user scope a
// seat or personal package reads; the portal's shared counters stay out of
// the Guest's own summary.
func TestUsageMeterPortalCountsGuestScope(t *testing.T) {
	scopes := usageScopes(portalCtx(), testPortalID, "guest-1", false)
	require.Equal(t, [][2]string{{types.UsageScopeTenant, types.UsageTenantScopeID(testPortalID)},
		{types.UsageScopeGuest, "guest-1"}}, scopes)
	require.Equal(t, [][2]string{{types.UsageScopeTenant, types.UsageTenantScopeID(10003)},
		{types.UsageScopeUser, "user-1"}}, usageScopes(context.Background(), 10003, "user-1", false))

	repo := &countingRepo{rows: map[string][]*types.UsageCounter{
		"guest/guest-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 4}},
		"tenant/" + types.UsageTenantScopeID(testPortalID): {{Metric: "questions", PeriodKey: "2026-10-13", Value: 900}},
	}}
	m := &usageMeter{repo: repo, now: func() time.Time { return guardNow }}
	sum, err := m.Summary(portalCtx(), testPortalID, "guest-1")
	require.NoError(t, err)
	require.Nil(t, sum.Tenant)
	require.NotNil(t, sum.User)
}

// A member in "Cá nhân" gets no guest plan: their own package pays,
// counted on the guest scope; without one they are refused.
func TestUsageGuardMemberInPersonalSpaceUsesOwnPackageOnly(t *testing.T) {
	plans := &rolePlanRepo{adminPlanRepo: adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{}},
		plans:             []*types.UsagePlan{poolPlan(), guestPlan()},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"guest/member-1": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 3}},
	}}
	g := guestGuard(plans, counters)
	ctx := types.WithPersonalSpace(portalCtx())

	err := checkTurn(g, ctx, testPortalID, "member-1")
	require.Equal(t, types.UsageDenialNoPersonalPackage, denialReason(t, err), "the refusal says why: no package of their own in Cá nhân")
	require.Nil(t, plans.active["user/member-1"], "no guest subscription is created for a member")

	own := &types.UsagePlan{ID: "plan-own", Code: "ca-nhan", Name: "Cá nhân", ScopeKind: "user", Mode: "pool",
		Limits: types.UsageLimits{{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 5}}}
	plans.active["user/member-1"] = &types.UsageSubscription{ID: "sub-own", ScopeType: "user", ScopeID: "member-1",
		PlanID: own.ID, Plan: own, Mode: "pool", Status: "active"}
	ent, err := g.Entitlement(ctx, testPortalID, "member-1")
	require.NoError(t, err)
	require.Equal(t, "sub-own", ent.SubscriptionID)
	require.Equal(t, types.UsageScopeGuest, ent.CounterScopeType)
	require.Equal(t, int64(2), ent.Limits[0].Remaining)

	// a guest plan they still hold does not count either
	plans.active["user/member-1"] = &types.UsageSubscription{ID: "sub-guest", ScopeType: "user", ScopeID: "member-1",
		PlanID: types.UsageGuestPlanID, Plan: guestPlan(), Mode: "pool", Status: "active"}
	err = checkTurn(g, ctx, testPortalID, "member-1")
	require.Equal(t, types.UsageDenialNoPersonalPackage, denialReason(t, err))
	p, err := g.PreviewSession(ctx, testPortalID, "member-1", "", types.SessionCapHard)
	require.NoError(t, err)
	require.True(t, p.Denied)
	require.Equal(t, types.UsageDenialNoPersonalPackage, p.DenialReason)
}
