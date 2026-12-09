package service

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
)

// tokenCounters are the month tokens and day questions of one scope, plus
// one session's lifetime questions.
type tokenCounters struct {
	fakeUsageCounterRepo
	mu           sync.Mutex
	tokens       int64
	questions    int64
	sessionTurns int64
}

func (c *tokenCounters) Get(_ context.Context, scopeType, _ string, _ []string) ([]*types.UsageCounter, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if scopeType == types.UsageScopeSession {
		return []*types.UsageCounter{{Metric: types.UsageMetricQuestions, PeriodKey: types.UsagePeriodAll, Value: c.sessionTurns}}, nil
	}
	return []*types.UsageCounter{
		{Metric: types.UsageMetricTokens, PeriodKey: "2026-10", Value: c.tokens},
		{Metric: types.UsageMetricQuestions, PeriodKey: "2026-10-13", Value: c.questions},
	}, nil
}

func (c *tokenCounters) SumDays(context.Context, string, string, []string, string, string) (map[string]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]int64{types.UsageMetricTokens: c.tokens}, nil
}

func monthTokens(limit int64) types.UsageLimit {
	return types.UsageLimit{Metric: types.UsageMetricTokens, Period: types.UsagePeriodMonth, Limit: limit}
}

func tokenGuard(counters *tokenCounters, features string, clock func() time.Time, limits ...types.UsageLimit) *usageGuard {
	plan := poolPlan(limits...)
	if features != "" {
		plan.Features = types.JSON(features)
	}
	plans := &fakeUsagePlanRepo{active: map[string]*types.UsageSubscription{
		"tenant/10003": {ID: "sub-1", PlanID: "plan-1", Mode: "pool", Status: "active", StartsAt: guardNow.Add(-time.Hour), Plan: plan},
	}}
	return &usageGuard{plans: plans, counters: counters, settings: enforcingSettings{on: true}, now: clock,
		reservations:      newQuestionReservations(questionReservationTTL),
		tokenReservations: newQuestionReservations(tokenReservationTTL)}
}

func fixedClock() time.Time { return guardNow }

const turnCap300k = `{"agent.turn_token_cap": 300000}`

// A second turn started while the first runs is refused when the first's
// turn cap would take what is left; the place is the first turn's until its
// tokens are released, not merely its question.
func TestUsageGuardTokensHeldForARunningTurn(t *testing.T) {
	counters := &tokenCounters{tokens: 800000}
	g := tokenGuard(counters, turnCap300k, fixedClock, monthTokens(1000000))
	ctx := context.Background()

	first, err := g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	require.NotNil(t, first.ReleaseTokens)

	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))
	d := err.(*apperrors.AppError).Details.(types.UsageDenial)
	require.Equal(t, types.UsageMetricTokens, d.Metric)
	require.Equal(t, types.UsagePeriodMonth, d.Period)
	require.EqualValues(t, 1000000, d.Limit)
	require.EqualValues(t, 800000, d.Used, "the counted value, not the places held")

	first.ReleaseReservation() // its question saved: the turn still runs
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))

	first.ReleaseTokenReservation()
	first.ReleaseTokenReservation() // idempotent
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
}

// A lone turn holds nothing against itself: it runs whenever the limit is
// not used up, as before, even when its cap exceeds what is left.
func TestUsageGuardLoneTurnAdmittedBelowTheTokensLimit(t *testing.T) {
	counters := &tokenCounters{tokens: 999999}
	g := tokenGuard(counters, turnCap300k, fixedClock, monthTokens(1000000))
	grant, err := g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	grant.ReleaseAll()
	_, err = g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
}

// A used-up tokens limit is refused as limit_exhausted, by the entitlement
// check and by the reservation's own read (counted meanwhile).
func TestUsageGuardTokensUsedUpIsExhausted(t *testing.T) {
	counters := &tokenCounters{tokens: 1000000}
	g := tokenGuard(counters, turnCap300k, fixedClock, monthTokens(1000000))
	_, err := g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))

	counters.tokens = 10
	ent, err := g.Entitlement(context.Background(), 10003, "user-1")
	require.NoError(t, err)
	counters.tokens = 1000001
	_, err = g.reserveTokens(context.Background(), ent)
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))
	d := err.(*apperrors.AppError).Details.(types.UsageDenial)
	require.EqualValues(t, 1000001, d.Used)
}

// A plan without agent.turn_token_cap holds defaultTurnTokenEstimate per
// running turn.
func TestUsageGuardTokensDefaultEstimate(t *testing.T) {
	limit := int64(1000000)
	counters := &tokenCounters{tokens: limit - defaultTurnTokenEstimate - 1}
	g := tokenGuard(counters, "", fixedClock, monthTokens(limit))
	ctx := context.Background()
	_, err := g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err, "one estimate fits under the limit")
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))

	counters.tokens = limit - defaultTurnTokenEstimate
	g = tokenGuard(counters, "", fixedClock, monthTokens(limit))
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))
}

// A plan without a tokens limit (or an unlimited one) holds no place.
func TestUsageGuardNoTokensLimitNoReservation(t *testing.T) {
	counters := &tokenCounters{tokens: 1 << 40}
	g := tokenGuard(counters, turnCap300k, fixedClock,
		types.UsageLimit{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 100}, monthTokens(0))
	for i := 0; i < 5; i++ {
		grant, err := g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
		require.NoError(t, err)
		require.Nil(t, grant.ReleaseTokens)
	}
}

// A turn refused for its tokens gives back the question reserved just
// before.
func TestUsageGuardTokensRefusalReleasesTheQuestion(t *testing.T) {
	counters := &tokenCounters{tokens: 900000, questions: 8}
	g := tokenGuard(counters, turnCap300k, fixedClock,
		types.UsageLimit{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 10}, monthTokens(1000000))
	ctx := context.Background()
	first, err := g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))

	first.ReleaseTokenReservation() // first's question still reserved: 8 + 1
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err, "the refused turn's question was given back")
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimit, denialReason(t, err))
}

// A turn that never released its place frees it after tokenReservationTTL.
func TestUsageGuardTokenReservationExpires(t *testing.T) {
	now := guardNow
	counters := &tokenCounters{tokens: 800000}
	g := tokenGuard(counters, turnCap300k, func() time.Time { return now }, monthTokens(1000000))
	ctx := context.Background()
	_, err := g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
	now = now.Add(tokenReservationTTL - time.Second)
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))
	now = now.Add(2 * time.Second)
	_, err = g.CheckTurn(ctx, 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
}

// A turn refused for its session cap gives back both places.
func TestUsageGuardSessionCapRefusalReleasesBothReservations(t *testing.T) {
	counters := &tokenCounters{tokens: 800000, questions: 9, sessionTurns: 5}
	g := tokenGuard(counters, `{"agent.turn_token_cap": 300000, "session.max_turns": 5}`, fixedClock,
		types.UsageLimit{Metric: types.UsageMetricQuestions, Period: types.UsagePeriodDay, Limit: 10}, monthTokens(1000000))
	_, err := g.CheckTurn(context.Background(), 10003, "user-1", "sess-full", types.SessionCapHard)
	require.Equal(t, types.UsageDenialSessionLimit, denialReason(t, err))
	_, err = g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard)
	require.NoError(t, err)
}

// A burst of turns that all run at once is let through only while their
// caps fit under what is left.
func TestUsageGuardTokensHoldUnderABurst(t *testing.T) {
	counters := &tokenCounters{}
	g := tokenGuard(counters, turnCap300k, fixedClock, monthTokens(1000000))
	var granted atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := g.CheckTurn(context.Background(), 10003, "user-1", "", types.SessionCapHard); err != nil {
				require.Equal(t, types.UsageDenialLimitReserved, denialReason(t, err))
				return
			}
			granted.Add(1)
		}()
	}
	close(start)
	wg.Wait()
	// 0, 300k, 600k and 900k held are each below 1M; 1.2M is not
	require.EqualValues(t, 4, granted.Load())
}

func TestUsageTurnGrantReleaseAll(t *testing.T) {
	var nilGrant *types.UsageTurnGrant
	nilGrant.ReleaseAll()
	nilGrant.ReleaseTokenReservation()
	(&types.UsageTurnGrant{}).ReleaseAll()
	q, tk := 0, 0
	g := &types.UsageTurnGrant{Release: func() { q++ }, ReleaseTokens: func() { tk++ }}
	g.ReleaseAll()
	require.Equal(t, 1, q)
	require.Equal(t, 1, tk)
}

func TestMulCapped(t *testing.T) {
	require.EqualValues(t, 600, mulCapped(3, 200))
	require.EqualValues(t, 0, mulCapped(0, math.MaxInt64))
	require.EqualValues(t, int64(math.MaxInt64), mulCapped(3, math.MaxInt64/2))
}
