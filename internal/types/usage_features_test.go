package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsagePlanFeaturesEffectiveMaxIterations(t *testing.T) {
	none := UsagePlanFeatures{}
	require.Equal(t, 30, none.EffectiveMaxIterations(30))
	require.Equal(t, -1, none.EffectiveMaxIterations(-1))

	capped := UsagePlanFeatures{MaxIterations: 12}
	require.Equal(t, 8, capped.EffectiveMaxIterations(8))
	require.Equal(t, 12, capped.EffectiveMaxIterations(46))
	require.Equal(t, 12, capped.EffectiveMaxIterations(UnlimitedMaxIterations))
	require.Equal(t, 12, capped.EffectiveMaxIterations(0))
}

func TestUsagePlanFeaturesEffectiveHistoryTokens(t *testing.T) {
	require.Equal(t, DefaultHistoryTokens, UsagePlanFeatures{}.EffectiveHistoryTokens(250000))
	require.Equal(t, 64000, UsagePlanFeatures{}.EffectiveHistoryTokens(64000))
	require.Equal(t, 65536, UsagePlanFeatures{HistoryTokens: 65536}.EffectiveHistoryTokens(250000))
	require.Equal(t, MinHistoryTokens, UsagePlanFeatures{HistoryTokens: 1000}.EffectiveHistoryTokens(250000))
	require.Equal(t, 128000, UsagePlanFeatures{HistoryTokens: 500000}.EffectiveHistoryTokens(128000))
}

func TestParseUsagePlanFeatures(t *testing.T) {
	f, err := ParseUsagePlanFeatures(JSON(`{"session.max_tokens": 2000000, "session.max_turns": null}`))
	require.NoError(t, err)
	require.Equal(t, UsagePlanFeatures{SessionMaxTokens: 2000000}, f)
	f, err = ParseUsagePlanFeatures(nil)
	require.NoError(t, err)
	require.True(t, f.IsZero())
	_, err = ParseUsagePlanFeatures(JSON(`{"agent.turn_token_cap": true}`))
	require.Error(t, err)
}

func TestParseUsagePlanFeaturesMCP(t *testing.T) {
	f, err := ParseUsagePlanFeatures(JSON(`{"mcp.daily_tokens": 200000}`))
	require.NoError(t, err)
	require.Equal(t, UsagePlanFeatures{MCPDailyTokens: 200000}, f)

	for _, raw := range []string{`{}`, `{"mcp.daily_tokens": 0}`, `{"mcp.daily_tokens": null}`} {
		f, err = ParseUsagePlanFeatures(JSON(raw))
		require.NoError(t, err, raw)
		require.Zero(t, f.MCPDailyTokens, raw)
	}

	for _, raw := range []string{`{"mcp.daily_tokens": -5}`, `{"mcp.daily_tokens": 1.5}`, `{"mcp.daily_tokens": "1"}`} {
		_, err = ParseUsagePlanFeatures(JSON(raw))
		require.Error(t, err, raw)
	}
}

// A plan stored while the retired per-plan MCP switch existed still parses:
// the old key, whatever its value, is an unknown key and is ignored.
func TestParseUsagePlanFeaturesIgnoresRetiredMCPSwitch(t *testing.T) {
	for _, raw := range []string{`{"mcp.enabled": 1}`, `{"mcp.enabled": 0}`, `{"mcp.enabled": 2}`, `{"mcp.enabled": "yes"}`} {
		f, err := ParseUsagePlanFeatures(JSON(raw))
		require.NoError(t, err, raw)
		require.True(t, f.IsZero(), raw)
	}
	f, err := ParseUsagePlanFeatures(JSON(`{"mcp.enabled": 1, "mcp.daily_tokens": 500}`))
	require.NoError(t, err)
	require.Equal(t, UsagePlanFeatures{MCPDailyTokens: 500}, f)
}

func TestUsagePeriodTotalsFoldMCP(t *testing.T) {
	var a UsagePeriodTotals
	a.AddMetric(UsageMetricMCPChargedTokens, 200)
	a.AddMetric(UsageMetricMCPDataTokens, 100)
	a.AddMetric(UsageMetricMCPCalls, 1)
	require.Equal(t, UsagePeriodTotals{MCPChargedTokens: 200, MCPDataTokens: 100, MCPCalls: 1}, a)
	b := a
	b.Add(a)
	require.Equal(t, int64(400), b.MCPChargedTokens)
	require.Equal(t, a, b.MinusFloor(a))
}
