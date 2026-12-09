package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// listingPlanRepo lists the active subscriptions it holds.
type listingPlanRepo struct {
	adminPlanRepo
}

func (f *listingPlanRepo) ListSubscriptions(_ context.Context, filter types.UsageSubscriptionFilter) ([]*types.UsageSubscription, error) {
	var out []*types.UsageSubscription
	for _, sub := range f.active {
		if (filter.ScopeType == "" || sub.ScopeType == filter.ScopeType) &&
			(filter.PlanID == "" || sub.PlanID == filter.PlanID) {
			out = append(out, sub)
		}
	}
	return out, nil
}

type guestUserRepo struct {
	interfaces.UserRepository
	guests []*types.User
}

func (r *guestUserRepo) ListGuestUsers(context.Context) ([]*types.User, error) { return r.guests, nil }

func (r *guestUserRepo) GetUserByID(_ context.Context, id string) (*types.User, error) {
	for _, u := range r.guests {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, nil
}

// The usage page lists the rows that exist: a Guest without a package gets
// none made up (the guest plan is retired), and a Guest's packages read the
// guest counters, as the guard does.
func TestUsagePlanServiceListsGuestPackages(t *testing.T) {
	own := &types.UsagePlan{ID: "plan-own", Code: "ca-nhan", ScopeKind: "user", Mode: "pool",
		Limits: types.UsageLimits{{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 50}}}
	plans := &listingPlanRepo{adminPlanRepo{
		fakeUsagePlanRepo: fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
			"user/bought": {ID: "sub-bought", ScopeType: "user", ScopeID: "bought", PlanID: own.ID, Plan: own, Mode: "pool", Status: "active"},
		}},
		plans: []*types.UsagePlan{own, guestPlan()},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"user/bought":  {{Metric: "questions", PeriodKey: "2026-10-13", Value: 7}},
		"guest/bought": {{Metric: "questions", PeriodKey: "2026-10-13", Value: 1}},
		"guest/new":    {{Metric: "questions", PeriodKey: "2026-10-13", Value: 2}},
	}}
	users := &guestUserRepo{guests: []*types.User{{ID: "bought", Username: "bought"}, {ID: "new", Username: "new"}}}
	// a member's own package reads the guest counters too (one package, one
	// budget wherever it pays); the turns an organization paid stay in the
	// user scope
	plans.active["user/member"] = &types.UsageSubscription{ID: "sub-member", ScopeType: "user", ScopeID: "member",
		PlanID: own.ID, Plan: own, Mode: "pool", Status: "active"}
	counters.rows["guest/member"] = []*types.UsageCounter{{Metric: "questions", PeriodKey: "2026-10-13", Value: 5}}
	counters.rows["user/member"] = []*types.UsageCounter{{Metric: "questions", PeriodKey: "2026-10-13", Value: 30}}
	clock := func() time.Time { return guardNow }
	s := &usagePlanService{repo: plans, counters: counters, users: users, now: clock,
		guard: &usageGuard{plans: plans, counters: counters, settings: enforcingSettings{on: true}, now: clock}}

	views, err := s.ListSubscriptions(context.Background(), types.UsageSubscriptionFilter{ScopeType: "user"})
	require.NoError(t, err)
	byScope := map[string]*types.UsageSubscriptionView{}
	for _, v := range views {
		byScope[v.ScopeID] = v
	}
	require.Len(t, byScope, 2, "no row is made up for the Guest without a package")
	require.EqualValues(t, 5, byScope["member"].Limits[0].Used)
	require.EqualValues(t, 1, byScope["bought"].Limits[0].Used, "a Guest's bought plan reads the guest counters, as the guard does")
}
