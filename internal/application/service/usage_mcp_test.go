package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// mcpSettings serves usage.enforce and mcp.token_multiplier (0 = unset).
type mcpSettings struct {
	interfaces.SystemSettingService
	on         bool
	multiplier int64
}

func (s *mcpSettings) GetBool(context.Context, string, string, bool) bool { return s.on }

func (s *mcpSettings) GetInt(_ context.Context, key, _ string, def int64) int64 {
	if key == types.MCPTokenMultiplierSettingKey && s.multiplier != 0 {
		return s.multiplier
	}
	return def
}

func mcpPlan(features string, limits ...types.UsageLimit) *types.UsagePlan {
	p := poolPlan(limits...)
	p.Features = types.JSON(features)
	return p
}

func mcpGuard(plans interfaces.UsagePlanRepository, counters interfaces.UsageCounterRepository, settings *mcpSettings) *usageGuard {
	return &usageGuard{plans: plans, counters: counters, settings: settings,
		now: func() time.Time { return guardNow }, reservations: newQuestionReservations(questionReservationTTL)}
}

func tenantSub(plan *types.UsagePlan) *fakeUsagePlanRepo {
	return &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", PlanID: plan.ID, Mode: "pool", Status: "active",
			StartsAt: guardNow.Add(-time.Hour), Plan: plan},
	}}
}

func mcpDenial(t *testing.T, err error) types.UsageDenial {
	t.Helper()
	denialReason(t, err)
	return err.(*apperrors.AppError).Details.(types.UsageDenial)
}

func TestCheckMCPCallNotEnforcedAllowsWithMultiplier(t *testing.T) {
	settings := &mcpSettings{on: false}
	g := mcpGuard(&fakeUsagePlanRepo{}, &countingRepo{}, settings)
	grant, err := g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, int64(types.DefaultMCPTokenMultiplier), grant.Multiplier)

	// read per call: a SuperAdmin's change applies to the next one
	settings.multiplier = 5
	grant, err = g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, int64(5), grant.Multiplier)
	// a hand-edited row out of range is clamped, never waived
	settings.multiplier = 50
	grant, _ = g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.Equal(t, int64(types.MaxMCPTokenMultiplier), grant.Multiplier)
	settings.multiplier = -3
	grant, _ = g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.Equal(t, int64(types.MinMCPTokenMultiplier), grant.Multiplier)
}

func TestCheckMCPCallRefusesLikeAChatTurn(t *testing.T) {
	on := &mcpSettings{on: true}
	ctx := context.Background()

	_, err := mcpGuard(&fakeUsagePlanRepo{}, &countingRepo{}, on).CheckMCPCall(ctx, 10003, "user-1")
	require.Equal(t, types.UsageDenialNoSubscription, mcpDenial(t, err).Reason)

	ended := guardNow.Add(-time.Minute)
	expired := tenantSub(mcpPlan(`{}`))
	expired.active["tenant/10003"].EndsAt = &ended
	_, err = mcpGuard(expired, &countingRepo{}, on).CheckMCPCall(ctx, 10003, "user-1")
	require.Equal(t, types.UsageDenialExpired, mcpDenial(t, err).Reason)

	// the month token quota, which MCP charges draw on, is used up
	monthly := tenantSub(mcpPlan(`{}`,
		types.UsageLimit{Metric: types.UsageMetricTokens, Period: types.UsagePeriodMonth, Limit: 1000}))
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {{Metric: types.UsageMetricTokens, PeriodKey: "2026-10-13", Value: 1000}},
	}}
	_, err = mcpGuard(monthly, counters, on).CheckMCPCall(ctx, 10003, "user-1")
	d := mcpDenial(t, err)
	require.Equal(t, types.UsageDenialLimit, d.Reason)
	require.Equal(t, types.UsageMetricTokens, d.Metric)
	require.Equal(t, types.UsagePeriodMonth, d.Period)
}

// Every package includes MCP: a plan with no MCP feature at all, a
// welcome/gift plan with only limits, and a plan still carrying the
// retired "mcp.enabled" key (any value) are all allowed, with no daily cap.
func TestCheckMCPCallAnyPlanIsAllowed(t *testing.T) {
	ctx := context.Background()
	on := &mcpSettings{on: true}
	busy := &types.UsageCounter{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 1 << 40}
	counters := func() *countingRepo {
		return &countingRepo{rows: map[string][]*types.UsageCounter{"user/user-1": {busy}}}
	}
	welcome := mcpPlan(`{}`, types.UsageLimit{Metric: types.UsageMetricTokens, Period: types.UsagePeriodMonth, Limit: 50000})
	welcome.Code = "qua-tang"
	for name, plan := range map[string]*types.UsagePlan{
		"no features":          mcpPlan(``),
		"empty features":       mcpPlan(`{}`),
		"welcome gift":         welcome,
		"retired switch off":   mcpPlan(`{"mcp.enabled": 0}`),
		"retired switch odd":   mcpPlan(`{"mcp.enabled": 7}`),
		"daily cap 0 = no cap": mcpPlan(`{"mcp.daily_tokens": 0}`),
		"chat caps only":       mcpPlan(`{"session.max_turns": 20}`),
	} {
		grant, err := mcpGuard(tenantSub(plan), counters(), on).CheckMCPCall(ctx, 10003, "user-1")
		require.NoError(t, err, name)
		require.Equal(t, int64(types.DefaultMCPTokenMultiplier), grant.Multiplier, name)
	}
}

func TestCheckMCPCallDailyCap(t *testing.T) {
	plans := tenantSub(mcpPlan(`{"mcp.daily_tokens": 1000}`))
	row := &types.UsageCounter{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 999}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"user/user-1": {row},
		// the organization's MCP total is no person's cap
		"tenant/10003": {{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 50000}},
	}}
	g := mcpGuard(plans, counters, &mcpSettings{on: true, multiplier: 3})
	grant, err := g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, int64(3), grant.Multiplier)

	row.Value = 1000
	_, err = g.CheckMCPCall(context.Background(), 10003, "user-1")
	d := mcpDenial(t, err)
	require.Equal(t, types.UsageDenialMCPDailyLimit, d.Reason)
	require.Equal(t, int64(1000), d.Limit)
	require.Equal(t, int64(1000), d.Used)
	require.Equal(t, types.UsageMetricMCPChargedTokens, d.Metric)
	require.Equal(t, types.UsagePeriodDay, d.Period)

	// yesterday's charges are not today's
	row.PeriodKey = "2026-10-12"
	_, err = g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.NoError(t, err)
}

// A Guest in the public portal is charged under the guest scope, so the
// daily cap reads that scope, not the "user" rows.
func TestCheckMCPCallPortalGuestUsesGuestScope(t *testing.T) {
	own := mcpPlan(`{"mcp.daily_tokens": 500}`)
	own.ID, own.Code, own.ScopeKind = "plan-own", "ca-nhan", "user"
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"user/guest-1": {ID: "sub-own", PlanID: "plan-own", ScopeType: types.UsageScopeUser, ScopeID: "guest-1",
			Mode: "pool", Status: "active", StartsAt: guardNow.Add(-time.Hour), Plan: own},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"user/guest-1": {{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 9999}},
	}}
	g := mcpGuard(plans, counters, &mcpSettings{on: true})
	_, err := g.CheckMCPCall(portalCtx(), testPortalID, "guest-1")
	require.NoError(t, err, "the user-scope rows are not the portal's")

	counters.rows["guest/guest-1"] = []*types.UsageCounter{
		{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 500},
	}
	_, err = g.CheckMCPCall(portalCtx(), testPortalID, "guest-1")
	require.Equal(t, types.UsageDenialMCPDailyLimit, mcpDenial(t, err).Reason)
}

// An MCP call is no chat turn: it never holds a place under a questions cap.
func TestCheckMCPCallReservesNoQuestion(t *testing.T) {
	plans := tenantSub(mcpPlan(`{}`,
		types.UsageLimit{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 2}))
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"tenant/10003": {{Metric: types.UsageMetricQuestions, PeriodKey: "2026-10-13", Value: 1}},
	}}
	g := mcpGuard(plans, counters, &mcpSettings{on: true})
	for range 5 {
		_, err := g.CheckMCPCall(context.Background(), 10003, "user-1")
		require.NoError(t, err)
	}
	key := "tenant/10003"
	s := g.reservations.stripe(key)
	s.mu.Lock()
	pending := s.pending(key, guardNow)
	s.mu.Unlock()
	require.Zero(t, pending)
	// the one question left is still there for a chat turn
	require.NoError(t, checkTurn(g, context.Background(), 10003, "user-1"))
}

type failingPlanRepo struct{ fakeUsagePlanRepo }

func (failingPlanRepo) GetActiveSubscription(context.Context, string, string) (*types.UsageSubscription, error) {
	return nil, errors.New("db down")
}

type failingCounterRepo struct{ countingRepo }

func (failingCounterRepo) Get(context.Context, string, string, []string) ([]*types.UsageCounter, error) {
	return nil, errors.New("db down")
}

// A broken meter must not take MCP down, as it does not take chat down.
func TestCheckMCPCallStorageFailureLetsThrough(t *testing.T) {
	g := mcpGuard(&failingPlanRepo{}, &countingRepo{}, &mcpSettings{on: true})
	grant, err := g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, int64(types.DefaultMCPTokenMultiplier), grant.Multiplier)

	// the package lookup works, the daily counter read fails
	g = mcpGuard(tenantSub(mcpPlan(`{"mcp.daily_tokens": 10}`)), &failingCounterRepo{}, &mcpSettings{on: true})
	_, err = g.CheckMCPCall(context.Background(), 10003, "user-1")
	require.NoError(t, err)
}

func TestUsageMeterRecordMCPUsage(t *testing.T) {
	repo := &fakeUsageCounterRepo{}
	m := &usageMeter{repo: repo, now: func() time.Time { return guardNow }}
	m.RecordMCPUsage(context.Background(), 10003, "user-1", 100, 300)

	got := map[string]int64{} // scope/metric/period -> delta
	for _, inc := range repo.added {
		got[inc.ScopeType+"/"+inc.ScopeID+"/"+inc.Metric+"/"+inc.PeriodKey] += inc.Delta
	}
	for _, scope := range []string{"tenant/10003", "user/user-1", "member/10003:user-1"} {
		for _, period := range []string{"2026-10-13", "2026-10"} {
			require.Equal(t, int64(300), got[scope+"/tokens/"+period], scope+period)
			require.Equal(t, int64(300), got[scope+"/mcp_charged_tokens/"+period], scope+period)
			require.Equal(t, int64(100), got[scope+"/mcp_data_tokens/"+period], scope+period)
			require.Equal(t, int64(1), got[scope+"/mcp_calls/"+period], scope+period)
		}
	}
	// {tenant,user,member} x {day,month} x 4 metrics; no session rows
	require.Len(t, repo.added, 3*2*4)
	for _, inc := range repo.added {
		require.NotEqual(t, types.UsageScopeSession, inc.ScopeType)
		require.NotEqual(t, types.UsageMetricPromptTokens, inc.Metric)
	}

	// a portal Guest: guest scope, no member rows
	repo.added = nil
	m.RecordMCPUsage(portalCtx(), testPortalID, "guest-1", 10, 20)
	scopes := map[string]bool{}
	for _, inc := range repo.added {
		scopes[inc.ScopeType] = true
	}
	require.Equal(t, map[string]bool{types.UsageScopeTenant: true, types.UsageScopeGuest: true}, scopes)

	// an empty result is still a call
	repo.added = nil
	m.RecordMCPUsage(context.Background(), 10003, "user-1", 0, 0)
	require.Len(t, repo.added, 3*2)
	for _, inc := range repo.added {
		require.Equal(t, types.UsageMetricMCPCalls, inc.Metric)
	}
}

// The usage summary (GET /me/usage) shows the MCP counters.
func TestUsageSummaryShowsMCP(t *testing.T) {
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"user/user-1": {
			{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 300},
			{Metric: types.UsageMetricMCPDataTokens, PeriodKey: "2026-10-13", Value: 100},
			{Metric: types.UsageMetricMCPCalls, PeriodKey: "2026-10", Value: 4},
		},
	}}
	m := &usageMeter{repo: counters, now: func() time.Time { return guardNow }}
	sum, err := m.Summary(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	require.Equal(t, int64(300), sum.User.Today.MCPChargedTokens)
	require.Equal(t, int64(100), sum.User.Today.MCPDataTokens)
	require.Equal(t, int64(4), sum.User.Month.MCPCalls)
}

func TestMCPTokenMultiplierValidation(t *testing.T) {
	for _, ok := range []any{float64(1), float64(2), int64(10), "5", 3} {
		require.NoError(t, validateRegistryEntry(types.MCPTokenMultiplierSettingKey, ok), ok)
	}
	for _, bad := range []any{float64(0), float64(11), int64(-1), float64(2.5), "abc", "", true} {
		require.Error(t, validateRegistryEntry(types.MCPTokenMultiplierSettingKey, bad), bad)
	}
	def, ok := registry[types.MCPTokenMultiplierSettingKey]
	require.True(t, ok)
	require.Equal(t, int64(2), def.Default)
}

// A SuperAdmin in an organization whose package ended: their personal MCP
// session has no SystemAdmin flag, yet the call is governed like their chat
// turn (exempt, SuperAdmin package), and only while the role holds.
func TestCheckMCPCallSuperAdminLikeChat(t *testing.T) {
	ended := guardNow.Add(-24 * time.Hour)
	saPlan := &types.UsagePlan{ID: "plan-sa", Code: types.UsageSystemAdminPlanCode, Name: "SuperAdmin", Mode: "pool"}
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-t", Mode: "pool", Status: "active", StartsAt: guardNow.Add(-48 * time.Hour),
			EndsAt: &ended, Plan: poolPlan()},
		"user/sa": {ID: "sub-sa", PlanID: saPlan.ID, Mode: "pool", Status: "active",
			StartsAt: guardNow.Add(-48 * time.Hour), Plan: saPlan},
	}}
	g := mcpGuard(plans, &countingRepo{}, &mcpSettings{on: true})
	personal := func(userID string, owner bool) context.Context {
		return context.WithValue(context.Background(), types.MCPUserTokenContextKey,
			&types.MCPUserToken{ID: "tok", UserID: userID, TenantID: 10003, OwnerIsSystemAdmin: owner})
	}

	// the chat turn of the same SuperAdmin on the web
	web := context.WithValue(context.Background(), types.SystemAdminContextKey, true)
	require.NoError(t, checkTurn(g, web, 10003, "sa"))

	ctx := personal("sa", true)
	require.False(t, types.IsSystemAdminFromContext(ctx), "the session itself stays without platform authority")
	grant, err := g.CheckMCPCall(ctx, 10003, "sa")
	require.NoError(t, err)
	require.Equal(t, int64(types.DefaultMCPTokenMultiplier), grant.Multiplier)
	ent, err := g.Entitlement(mcpUsageLookupContext(ctx), 10003, "sa")
	require.NoError(t, err)
	require.Equal(t, "plan-sa", ent.PlanID)
	require.False(t, ent.Expired)

	// role lost: the SuperAdmin package no longer applies, the org's ended one does
	_, err = g.CheckMCPCall(personal("sa", false), 10003, "sa")
	require.Equal(t, types.UsageDenialExpired, mcpDenial(t, err).Reason)
	require.Contains(t, err.Error(), "the usage package has expired")

	// a plain member of the same organization, no own package: unchanged
	_, err = g.CheckMCPCall(personal("u1", false), 10003, "u1")
	require.Equal(t, types.UsageDenialExpired, mcpDenial(t, err).Reason)
	require.Contains(t, err.Error(), "the usage package has expired")
}

// The lookup context is local to the guard: the caller's context keeps no
// SystemAdmin flag, and a context without a personal token is unchanged.
func TestMCPUsageLookupContextIsLocal(t *testing.T) {
	ctx := context.WithValue(context.Background(), types.MCPUserTokenContextKey,
		&types.MCPUserToken{ID: "tok", UserID: "sa", OwnerIsSystemAdmin: true})
	require.True(t, types.IsSystemAdminFromContext(mcpUsageLookupContext(ctx)))
	require.False(t, types.IsSystemAdminFromContext(ctx))
	plain := context.Background()
	require.Equal(t, plain, mcpUsageLookupContext(plain))
}

// A personal MCP session carries no SystemAdmin flag; the meter still keeps
// a SuperAdmin owner's call off the organization's counters, as the guard
// exempts it (mcpUsageLookupContext).
func TestUsageMeterRecordMCPUsageSuperAdminOffTheOrganization(t *testing.T) {
	repo := &fakeUsageCounterRepo{}
	m := &usageMeter{repo: repo, now: func() time.Time { return guardNow }}
	personal := func(userID string, owner bool) context.Context {
		return context.WithValue(context.Background(), types.MCPUserTokenContextKey,
			&types.MCPUserToken{ID: "tok", UserID: userID, TenantID: 10003, OwnerIsSystemAdmin: owner})
	}

	m.RecordMCPUsage(personal("sa", true), 10003, "sa", 100, 300)
	got := map[string]int64{}
	for _, inc := range repo.added {
		got[inc.ScopeType+"/"+inc.ScopeID+"/"+inc.Metric+"/"+inc.PeriodKey] += inc.Delta
		require.NotEqual(t, types.UsageScopeMember, inc.ScopeType)
		require.NotEqual(t, "10003", inc.ScopeID)
	}
	for _, period := range []string{"2026-10-13", "2026-10"} {
		require.Equal(t, int64(300), got["tenant/system-admin/tokens/"+period], period)
		require.Equal(t, int64(300), got["user/sa/mcp_charged_tokens/"+period], period)
	}
	// {tenant,user} x {day,month} x 4 metrics
	require.Len(t, repo.added, 2*2*4)

	// owner without the role: counted on the organization as before
	repo.added = nil
	m.RecordMCPUsage(personal("u1", false), 10003, "u1", 100, 300)
	got = map[string]int64{}
	for _, inc := range repo.added {
		got[inc.ScopeType+"/"+inc.ScopeID+"/"+inc.Metric+"/"+inc.PeriodKey] += inc.Delta
	}
	require.Equal(t, int64(300), got["tenant/10003/tokens/2026-10"])
	require.Equal(t, int64(300), got["member/10003:u1/tokens/2026-10"])
	require.Zero(t, got["tenant/system-admin/tokens/2026-10"])
}

// A member of an organization without a package whose own package pays: the
// MCP call is counted like their chat turn (the "personal" tenant row, the
// guest person row, no member rows), and the daily MCP cap reads that guest
// row. A SuperAdmin owner with a bought package of their own is never
// personal-paid: the "system-admin" row as before.
func TestUsageMeterRecordMCPUsagePersonalPaid(t *testing.T) {
	ownPlan := mcpPlan(`{"mcp.daily_tokens": 500}`)
	ownPlan.ScopeKind = "user"
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"user/u1": {ID: "sub-u1", PlanID: ownPlan.ID, ScopeType: "user", ScopeID: "u1", Mode: "pool",
			Status: "active", StartsAt: guardNow.Add(-time.Hour), Plan: ownPlan},
		"user/sa": {ID: "sub-sa", PlanID: ownPlan.ID, ScopeType: "user", ScopeID: "sa", Mode: "pool",
			Status: "active", StartsAt: guardNow.Add(-time.Hour), Plan: ownPlan},
	}}
	counters := &countingRepo{rows: map[string][]*types.UsageCounter{
		"user/u1":  {{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 9999}},
		"guest/u1": {{Metric: types.UsageMetricMCPChargedTokens, PeriodKey: "2026-10-13", Value: 100}},
	}}
	g := mcpGuard(plans, counters, &mcpSettings{on: true})
	personal := func(userID string, owner bool) context.Context {
		return context.WithValue(context.Background(), types.MCPUserTokenContextKey,
			&types.MCPUserToken{ID: "tok", UserID: userID, TenantID: 10003, OwnerIsSystemAdmin: owner})
	}

	// the cap reads the guest row the meter writes (100 < 500), not user/u1
	_, err := g.CheckMCPCall(personal("u1", false), 10003, "u1")
	require.NoError(t, err)

	repo := &fakeUsageCounterRepo{}
	m := &usageMeter{repo: repo, payer: g, now: func() time.Time { return guardNow }}
	m.RecordMCPUsage(personal("u1", false), 10003, "u1", 100, 300)
	got := map[string]int64{}
	for _, inc := range repo.added {
		got[inc.ScopeType+"/"+inc.ScopeID+"/"+inc.Metric+"/"+inc.PeriodKey] += inc.Delta
		require.NotEqual(t, types.UsageScopeMember, inc.ScopeType)
		require.NotEqual(t, "10003", inc.ScopeID)
	}
	require.Equal(t, int64(300), got["tenant/"+types.UsagePersonalPaidTenantScopeID+"/tokens/2026-10"])
	require.Equal(t, int64(300), got["guest/u1/mcp_charged_tokens/2026-10-13"])
	require.Zero(t, got["user/u1/mcp_charged_tokens/2026-10-13"])

	// a SuperAdmin owner holding a bought package: system-admin row, user scope
	repo.added = nil
	m.RecordMCPUsage(personal("sa", true), 10003, "sa", 100, 300)
	got = map[string]int64{}
	for _, inc := range repo.added {
		got[inc.ScopeType+"/"+inc.ScopeID+"/"+inc.Metric+"/"+inc.PeriodKey] += inc.Delta
	}
	require.Equal(t, int64(300), got["tenant/"+types.UsageSystemAdminTenantScopeID+"/tokens/2026-10"])
	require.Equal(t, int64(300), got["user/sa/tokens/2026-10"])
	require.Zero(t, got["tenant/"+types.UsagePersonalPaidTenantScopeID+"/tokens/2026-10"])
	require.Zero(t, got["guest/sa/tokens/2026-10"])
}
