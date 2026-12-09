package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"unicode/utf8"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/tiktoken-go/tokenizer"
)

// usageMetaKey is the _meta entry a charged result carries (namespaced as
// the MCP spec asks of implementation-defined keys).
const usageMetaKey = "werag/usage"

// runCharged runs a personal-token call under the person's usage package:
// the guard first (refusal = tool error), then the tool, then the charge.
// Error results and transport errors cost nothing.
func (s *Server) runCharged(
	ctx context.Context, req mcp.CallToolRequest, next server.ToolHandlerFunc,
) (*mcp.CallToolResult, error) {
	tok, _ := types.MCPUserTokenFromContext(ctx)
	tenantID, _ := types.TenantIDFromContext(ctx)
	userID := tok.UserID
	multiplier := int64(types.DefaultMCPTokenMultiplier)
	if s.usageGuard != nil {
		grant, err := s.usageGuard.CheckMCPCall(ctx, tenantID, userID)
		if err != nil {
			return mcp.NewToolResultError(mcpUsageRefusal(err)), nil
		}
		if grant != nil {
			multiplier = grant.Multiplier
		}
	}
	res, err := next(ctx, req)
	if err != nil || res == nil || res.IsError {
		return res, err
	}
	data := int64(countTextTokens(res))
	charged := data * multiplier
	if s.usageMeter != nil {
		s.usageMeter.RecordMCPUsage(ctx, tenantID, userID, data, charged)
	}
	setUsageMeta(res, data, charged, multiplier)
	return res, nil
}

// setUsageMeta puts the charge on the result's _meta, beside anything a
// tool set there, so the client can see it without it reaching the text.
func setUsageMeta(res *mcp.CallToolResult, data, charged, multiplier int64) {
	if res.Meta == nil {
		res.Meta = &mcp.Meta{}
	}
	if res.Meta.AdditionalFields == nil {
		res.Meta.AdditionalFields = map[string]any{}
	}
	res.Meta.AdditionalFields[usageMetaKey] = map[string]any{
		"data_tokens": data, "charged_tokens": charged, "multiplier": multiplier,
	}
}

var (
	codecOnce sync.Once
	codec     tokenizer.Codec
)

// fallbackRunesPerToken is the fallback when the tokenizer cannot load:
// Vietnamese legal text measures about 3 characters per provider token.
const fallbackRunesPerToken = 3

// countTextTokens sizes a result by its text items alone. It is an
// estimate, not what any model will bill, chosen because it is
// deterministic: the same result always costs the same, whichever model the
// client runs. o200k_base, because it is closest to the provider tokens the
// plan quota is counted in: on 120 legal chunks (measured 2026-12-05) it
// came within 7 % of our chat model's own tokenizer, where cl100k (the chat
// engine's estimator) counted 1.73 times as many and would over-charge.
func countTextTokens(res *mcp.CallToolResult) int {
	codecOnce.Do(func() {
		var err error
		if codec, err = tokenizer.Get(tokenizer.O200kBase); err != nil {
			codec = nil
			logger.Errorf(context.Background(),
				"[mcpserver] tokenizer unavailable, charging %d characters per token: %v", fallbackRunesPerToken, err)
		}
	})
	total := 0
	for _, c := range res.Content {
		var text string
		switch v := c.(type) {
		case mcp.TextContent:
			text = v.Text
		case *mcp.TextContent:
			if v != nil {
				text = v.Text
			}
		default:
			continue
		}
		total += countText(text)
	}
	return total
}

func countText(text string) int {
	if text == "" {
		return 0
	}
	if codec != nil {
		if ids, _, err := codec.Encode(text); err == nil {
			return len(ids)
		}
	}
	return (utf8.RuneCountInString(text) + fallbackRunesPerToken - 1) / fallbackRunesPerToken
}

// mcpUsageRefusal turns a guard refusal into one sentence a model can relay:
// what ran out or is not included, and where the package is managed.
func mcpUsageRefusal(err error) string {
	const manage = "; usage packages are managed in the web app."
	var appErr *apperrors.AppError
	if !errors.As(err, &appErr) {
		return "This MCP call was refused by the usage check" + manage
	}
	d, _ := appErr.Details.(types.UsageDenial)
	switch d.Reason {
	case types.UsageDenialNoSubscription:
		return "No usage package covers your account, so MCP calls are refused" + manage
	case types.UsageDenialExpired:
		if d.StartsAt != nil {
			return "Your usage package has not started yet, so MCP calls are refused" + manage
		}
		return "Your usage package has expired, so MCP calls are refused" + manage
	case types.UsageDenialNoSeat:
		return "You have no seat in your organization's usage package, so MCP calls are refused" + manage
	case types.UsageDenialLimit:
		again := ""
		if d.ResetsAt != nil {
			again = ", until " + d.ResetsAt.In(types.UsageLocation()).Format("02/01/2006 15:04") + " Vietnam time"
		}
		return fmt.Sprintf("Your usage package's %s limit for this %s is used up (%d of %d), so MCP calls are refused%s",
			d.Metric, d.Period, d.Used, d.Limit, again) + manage
	case types.UsageDenialMCPDailyLimit:
		return fmt.Sprintf("Today's MCP allowance of %d tokens is used up (%d used, resets at midnight Vietnam time)",
			d.Limit, d.Used) + manage
	}
	return "This MCP call was refused by the usage check" + manage
}
