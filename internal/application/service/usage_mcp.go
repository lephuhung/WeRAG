package service

import (
	"context"
	"fmt"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// MCPTokenMultiplier reads mcp.token_multiplier, clamped to its range so a
// hand-edited row can neither waive nor inflate the charge.
func (g *usageGuard) MCPTokenMultiplier(ctx context.Context) int64 {
	m := int64(types.DefaultMCPTokenMultiplier)
	if g.settings != nil {
		m = g.settings.GetInt(ctx, types.MCPTokenMultiplierSettingKey, "", types.DefaultMCPTokenMultiplier)
	}
	return min(max(m, types.MinMCPTokenMultiplier), types.MaxMCPTokenMultiplier)
}

// CheckMCPCall is a pre-check: it reads the counters before the call and
// the charge lands after it, so one call may overshoot what is left of a
// quota (or of mcp.daily_tokens) by its own result. No question is
// reserved: an MCP call is no chat turn and never saves a question.
//
// A SuperAdmin's call is as free as their chat turn (CheckTurn's exemption),
// although the personal session carries no SystemAdmin flag: see
// mcpUsageLookupContext.
func (g *usageGuard) CheckMCPCall(ctx context.Context, tenantID uint64, userID string) (*types.UsageMCPGrant, error) {
	ctx = mcpUsageLookupContext(ctx)
	grant := &types.UsageMCPGrant{Multiplier: g.MCPTokenMultiplier(ctx)}
	if !g.Enforced(ctx) || types.IsSystemAdminFromContext(ctx) {
		return grant, nil
	}
	ent, err := g.Entitlement(ctx, tenantID, userID)
	if err != nil {
		// as CheckTurn: a broken meter must not take the service down
		logger.Warnf(ctx, "usage guard: entitlement lookup failed for MCP call of tenant %d user %s, letting it through: %v",
			tenantID, userID, err)
		return grant, nil
	}
	if err := usageDenial(ctx, ent, userID); err != nil {
		return nil, err
	}
	// MCP is in every package; only the optional daily cap is MCP's own.
	limit := ent.Features.MCPDailyTokens
	if limit <= 0 {
		return grant, nil
	}
	used, err := g.mcpChargedToday(ctx, tenantID, userID)
	if err != nil {
		logger.Warnf(ctx, "usage guard: MCP counters of user %s unavailable, letting the call through: %v", userID, err)
		return grant, nil
	}
	if used >= limit {
		return nil, apperrors.NewTooManyRequestsError(
			fmt.Sprintf("daily MCP limit reached: %d tokens per day", limit)).
			WithDetails(types.UsageDenial{
				Reason: types.UsageDenialMCPDailyLimit, Metric: types.UsageMetricMCPChargedTokens,
				Period: types.UsagePeriodDay, Limit: limit, Used: used,
			})
	}
	return grant, nil
}

// mcpUsageLookupContext is the context the usage-package lookup of a
// personal MCP call runs in: SystemAdmin set iff the token's owner is a
// SuperAdmin now (MCPUserToken.OwnerIsSystemAdmin, read from the user row on
// every call). The personal session strips platform authority so that no
// tool or knowledge-base check widens; billing must still see the role, or
// a SuperAdmin falls to their organization's package. Private to billing
// (the guard, and the meter's increments in RecordMCPUsage): the derived
// context never reaches a tool handler.
func mcpUsageLookupContext(ctx context.Context) context.Context {
	if tok, ok := types.MCPUserTokenFromContext(ctx); ok && tok.OwnerIsSystemAdmin {
		return context.WithValue(ctx, types.SystemAdminContextKey, true)
	}
	return ctx
}

// mcpChargedToday reads the person's charged MCP tokens of today, from the
// scope the meter writes them to (personCounterScope: "guest" in the
// public portal and when the person's own package pays inside an
// organization, see personalPaid; "user" elsewhere). The cap is per person
// whatever scope the package's own limits are counted in.
func (g *usageGuard) mcpChargedToday(ctx context.Context, tenantID uint64, userID string) (int64, error) {
	day := types.UsagePeriodKeysAt(g.now()).Day
	scope := personCounterScope(ctx, tenantID, personalPaid(ctx, tenantID, userID, g))
	rows, err := g.counters.Get(ctx, scope, userID, []string{day})
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if row.Metric == types.UsageMetricMCPChargedTokens && row.PeriodKey == day {
			return row.Value, nil
		}
	}
	return 0, nil
}

func (m *usageMeter) RecordMCPUsage(ctx context.Context, tenantID uint64, userID string, dataTokens, chargedTokens int64) {
	// an empty result still counts as a call; zero deltas add no row. The
	// increments are built in the lookup context so that a SuperAdmin's call
	// stays off the organization's counters, as their chat turn does
	// (superAdminTurn), and a call the person's own package pays inside an
	// organization lands where such a chat turn does (personalPaid: the
	// "personal" tenant row and the guest person row); the write itself
	// keeps the caller's context.
	m.add(context.WithoutCancel(ctx), buildUsageIncrements(mcpUsageLookupContext(ctx), tenantID, userID, "", m.now(), map[string]int64{
		types.UsageMetricTokens:           chargedTokens,
		types.UsageMetricMCPChargedTokens: chargedTokens,
		types.UsageMetricMCPDataTokens:    dataTokens,
		types.UsageMetricMCPCalls:         1,
	}, m.payer))
}
