package service

import (
	"context"
	"fmt"
	"math"
	"time"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// A turn's tokens are counted when its assistant message is saved with its
// usage, at the end of the turn. Turns of one scope started together (tabs,
// sessions, a script) all read the same count and all passed, each free to
// spend up to the plan's turn cap: a tokens limit overshot by N × cap. The
// check now holds a place per turn still running, estimated at the turn cap
// (defaultTurnTokenEstimate without one), and refuses a turn when the
// counted tokens plus the places held reach a limit (limit_reserved). A lone
// turn holds nothing against itself: it is let through whenever the limit
// is not used up, as before. The place is released when the turn is over
// (UsageTurnGrant.ReleaseTokenReservation, called where each chat path's
// turn ends) or after tokenReservationTTL.
//
// In-process, like the question reservations (usage_question_reservation.go).

// tokenReservationTTL bounds how long a turn that never released its place
// holds it. No chat path bounds a turn's run (the web and IM turns run
// under a cancel-only context; MCP ask under askTimeout, 4 minutes; the
// format-check tool alone may take 10): long enough for a long turn.
const tokenReservationTTL = 15 * time.Minute

// defaultTurnTokenEstimate is a running turn's place when the plan sets no
// agent.turn_token_cap.
const defaultTurnTokenEstimate int64 = 150000

// sharedTokenReservations is the token registry every usage guard of the
// process shares (NewUsageGuard).
var sharedTokenReservations = newQuestionReservations(tokenReservationTTL)

// reserveTokens holds a place for the coming turn's tokens under ent's
// tokens limits, or refuses the turn: limit_exhausted when the counted
// tokens reach a limit, limit_reserved when they would with the places of
// the turns still running. Nil release when ent has no tokens limit. A
// counters read that fails lets the turn through.
func (g *usageGuard) reserveTokens(ctx context.Context, ent *types.UsageEntitlement) (func(), error) {
	if g.tokenReservations == nil || ent == nil || ent.CounterScopeID == "" {
		return nil, nil
	}
	var limits types.UsageLimits
	for _, st := range ent.Limits {
		if st.Metric == types.UsageMetricTokens && st.Limit > 0 {
			limits = append(limits, types.UsageLimit{Metric: st.Metric, Period: st.Period, Limit: st.Limit})
		}
	}
	if len(limits) == 0 {
		return nil, nil
	}
	estimate := ent.Features.TurnTokenCap
	if estimate <= 0 {
		estimate = defaultTurnTokenEstimate
	}
	key := ent.CounterScopeType + "/" + ent.CounterScopeID
	s := g.tokenReservations.stripe(key)
	// read again under the lock, as reserveQuestion does
	s.mu.Lock()
	defer s.mu.Unlock()
	now := g.now()
	statuses, err := g.limitStatus(ctx, limits, ent.CounterScopeType, ent.CounterScopeID, ent.CycleWindow, now)
	if err != nil {
		logger.Warnf(ctx, "usage guard: tokens of %s unavailable, letting the turn through: %v", key, err)
		return nil, nil
	}
	pending := s.pending(key, now)
	for _, st := range statuses {
		if st.Used >= st.Limit {
			return nil, apperrors.NewTooManyRequestsError(
				fmt.Sprintf("usage limit reached: %d %s per %s", st.Limit, st.Metric, st.Period)).
				WithDetails(types.UsageDenial{
					Reason: types.UsageDenialLimit, Metric: st.Metric, Period: st.Period,
					Limit: st.Limit, Used: st.Used, ResetsAt: st.ResetsAt,
				})
		}
		if pending > 0 && mulCapped(pending, estimate) >= st.Limit-st.Used {
			return nil, apperrors.NewTooManyRequestsError(
				fmt.Sprintf("usage limit held for running turns: %d %s per %s", st.Limit, st.Metric, st.Period)).
				WithDetails(types.UsageDenial{
					Reason: types.UsageDenialLimitReserved, Metric: st.Metric, Period: st.Period,
					Limit: st.Limit, Used: st.Used, ResetsAt: st.ResetsAt,
				})
		}
	}
	return g.tokenReservations.add(s, key, now), nil
}

// mulCapped is a × b for non-negative a and b, math.MaxInt64 when it
// overflows.
func mulCapped(a, b int64) int64 {
	if a != 0 && b > math.MaxInt64/a {
		return math.MaxInt64
	}
	return a * b
}
