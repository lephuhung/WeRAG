package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/ratelimit"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/mark3labs/mcp-go/mcp"
)

type mcpCheckGuard struct {
	interfaces.UsageGuard
	err        error
	multiplier int64
	calls      []string // tenant/user of each check
}

func (g *mcpCheckGuard) CheckMCPCall(_ context.Context, tenantID uint64, userID string) (*types.UsageMCPGrant, error) {
	g.calls = append(g.calls, types.UsageTenantScopeID(tenantID)+"/"+userID)
	if g.err != nil {
		return nil, g.err
	}
	return &types.UsageMCPGrant{Multiplier: g.multiplier}, nil
}

type mcpCharge struct {
	tenantID      uint64
	userID        string
	data, charged int64
}

type mcpRecordingMeter struct {
	interfaces.UsageMeter
	charges []mcpCharge
}

func (m *mcpRecordingMeter) RecordMCPUsage(_ context.Context, tenantID uint64, userID string, data, charged int64) {
	m.charges = append(m.charges, mcpCharge{tenantID, userID, data, charged})
}

func chargedServer(guard *mcpCheckGuard, meter *mcpRecordingMeter) *Server {
	return &Server{usageGuard: guard, usageMeter: meter,
		limiter: ratelimit.New(nil, "test:", time.Minute, "")}
}

func searchCall() mcp.CallToolRequest {
	var req mcp.CallToolRequest
	req.Params.Name = types.MCPEndpointToolSearchKnowledge
	return req
}

func textTool(texts ...string) (func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), *int) {
	ran := 0
	return func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ran++
		res := &mcp.CallToolResult{}
		for _, t := range texts {
			res.Content = append(res.Content, mcp.NewTextContent(t))
		}
		// a picture is not text: never charged
		res.Content = append(res.Content, mcp.NewImageContent(strings.Repeat("A", 4000), "image/png"))
		return res, nil
	}, &ran
}

func TestPersonalCallIsChargedTextTokensTimesMultiplier(t *testing.T) {
	guard := &mcpCheckGuard{multiplier: 3}
	meter := &mcpRecordingMeter{}
	s := chargedServer(guard, meter)
	ctx, _ := personalCallContext(&types.Tenant{ID: personalOrgID}, types.TenantRoleMember)
	tool, ran := textTool("Điều 5. Quyền và nghĩa vụ của doanh nghiệp", "second item")

	res, err := s.guardTool(tool)(ctx, searchCall())
	if err != nil || res.IsError || *ran != 1 {
		t.Fatalf("res=%+v err=%v ran=%d", res, err, *ran)
	}
	want := int64(estimatorCount(t, "Điều 5. Quyền và nghĩa vụ của doanh nghiệp") + estimatorCount(t, "second item"))
	if len(guard.calls) != 1 || guard.calls[0] != types.UsageTenantScopeID(personalOrgID)+"/u1" {
		t.Fatalf("guard calls = %v", guard.calls)
	}
	if len(meter.charges) != 1 {
		t.Fatalf("charges = %+v", meter.charges)
	}
	c := meter.charges[0]
	if c.tenantID != personalOrgID || c.userID != "u1" || c.data != want || c.charged != 3*want || want == 0 {
		t.Fatalf("charge = %+v, want data %d charged %d", c, want, 3*want)
	}
	// the charge rides on _meta, not in the text
	raw, _ := json.Marshal(res)
	var wire struct {
		Meta    map[string]map[string]int64 `json:"_meta"`
		Content []map[string]any            `json:"content"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	usage := wire.Meta[usageMetaKey]
	if usage["data_tokens"] != want || usage["charged_tokens"] != 3*want || usage["multiplier"] != 3 {
		t.Fatalf("_meta = %s", raw)
	}
	for _, item := range wire.Content {
		if text, _ := item["text"].(string); strings.Contains(text, "token") {
			t.Fatalf("charge leaked into the text: %q", text)
		}
	}

	// the multiplier the guard returns is applied per call
	guard.multiplier = 1
	if _, err := s.guardTool(tool)(ctx, searchCall()); err != nil {
		t.Fatal(err)
	}
	if got := meter.charges[1]; got.charged != want {
		t.Fatalf("after the multiplier change: %+v", got)
	}
}

func estimatorCount(t *testing.T, s string) int {
	t.Helper()
	return countTextTokens(&mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent(s)}})
}

func TestPersonalCallRefusalIsAToolError(t *testing.T) {
	guard := &mcpCheckGuard{err: apperrors.NewTooManyRequestsError("daily MCP limit reached").
		WithDetails(types.UsageDenial{Reason: types.UsageDenialMCPDailyLimit, Limit: 200000, Used: 201000})}
	meter := &mcpRecordingMeter{}
	s := chargedServer(guard, meter)
	ctx, _ := personalCallContext(&types.Tenant{ID: personalOrgID}, types.TenantRoleMember)
	tool, ran := textTool("never sent")

	res, err := s.guardTool(tool)(ctx, searchCall())
	if err != nil || !res.IsError || *ran != 0 || len(meter.charges) != 0 {
		t.Fatalf("res=%+v err=%v ran=%d charges=%v", res, err, *ran, meter.charges)
	}
	text := res.Content[0].(mcp.TextContent).Text
	for _, want := range []string{"Today's MCP allowance of 200000 tokens is used up", "managed in the web app"} {
		if !strings.Contains(text, want) {
			t.Fatalf("refusal %q lacks %q", text, want)
		}
	}
	if strings.Contains(text, "http") || strings.Count(text, ".") != 1 {
		t.Fatalf("refusal must be one sentence without a URL: %q", text)
	}
}

func TestMCPUsageRefusalSentences(t *testing.T) {
	deny := func(d types.UsageDenial) error {
		return apperrors.NewTooManyRequestsError("x").WithDetails(d)
	}
	starts := time.Now()
	resets := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)
	cases := map[string]error{
		"No usage package covers your account": deny(types.UsageDenial{Reason: types.UsageDenialNoSubscription}),
		"has expired":                          deny(types.UsageDenial{Reason: types.UsageDenialExpired}),
		"has not started yet":                  deny(types.UsageDenial{Reason: types.UsageDenialExpired, StartsAt: &starts}),
		"no seat":                              deny(types.UsageDenial{Reason: types.UsageDenialNoSeat}),
		"tokens limit for this month is used up (1000 of 1000)": deny(types.UsageDenial{Reason: types.UsageDenialLimit, Metric: "tokens", Period: "month", Limit: 1000, Used: 1000}),
		"refused by the usage check":                            errors.New("boom"),
		"(10 of 10), so MCP calls are refused, until 27/12/2026 00:00 Vietnam time": deny(types.UsageDenial{
			Reason: types.UsageDenialLimit, Metric: "questions", Period: "month", Limit: 10, Used: 10, ResetsAt: &resets}),
	}
	for want, err := range cases {
		got := mcpUsageRefusal(err)
		if !strings.Contains(got, want) || !strings.HasSuffix(got, "usage packages are managed in the web app.") {
			t.Fatalf("%q: got %q", want, got)
		}
	}
}

// Error results and transport errors cost nothing and carry no charge.
func TestPersonalCallErrorsAreNotCharged(t *testing.T) {
	meter := &mcpRecordingMeter{}
	s := chargedServer(&mcpCheckGuard{multiplier: 2}, meter)
	ctx, _ := personalCallContext(&types.Tenant{ID: personalOrgID}, types.TenantRoleMember)

	res, err := s.guardTool(func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultError(strings.Repeat("long error text ", 100)), nil
	})(ctx, searchCall())
	if err != nil || !res.IsError || res.Meta != nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	_, err = s.guardTool(func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, errors.New("transport broke")
	})(ctx, searchCall())
	if err == nil {
		t.Fatal("transport error swallowed")
	}
	if len(meter.charges) != 0 {
		t.Fatalf("charged %+v", meter.charges)
	}
}

// An organization endpoint is the organization's own tooling: no check,
// no charge, no _meta.
func TestOrgEndpointCallIsNeitherCheckedNorCharged(t *testing.T) {
	guard := &mcpCheckGuard{err: errors.New("must not be asked")}
	meter := &mcpRecordingMeter{}
	s := chargedServer(guard, meter)
	ep := &types.MCPEndpoint{ID: "ep-1", TenantID: personalOrgID, Enabled: true,
		Tools: types.StringArray{types.MCPEndpointToolSearchKnowledge}, RateLimitPerMinute: 60}
	ctx := context.WithValue(context.Background(), types.MCPEndpointContextKey, ep)
	ctx = context.WithValue(ctx, types.TenantIDContextKey, personalOrgID)
	tool, ran := textTool("organization data")

	res, err := s.guardTool(tool)(ctx, searchCall())
	if err != nil || res.IsError || *ran != 1 || res.Meta != nil {
		t.Fatalf("res=%+v err=%v ran=%d", res, err, *ran)
	}
	if len(guard.calls) != 0 || len(meter.charges) != 0 {
		t.Fatalf("guard=%v charges=%v", guard.calls, meter.charges)
	}
}

// vnLegalParagraph is realistic Vietnamese legal text with diacritics.
const vnLegalParagraph = "Điều 12. Quyền và nghĩa vụ của doanh nghiệp trong việc bảo vệ môi trường. " +
	"1. Doanh nghiệp có trách nhiệm thực hiện đầy đủ các biện pháp phòng ngừa, kiểm soát ô nhiễm " +
	"và khắc phục sự cố môi trường theo quy định của pháp luật. " +
	"2. Trường hợp gây ô nhiễm môi trường, doanh nghiệp phải bồi thường thiệt hại, chi trả chi phí " +
	"xử lý, cải tạo và phục hồi môi trường theo quyết định của cơ quan nhà nước có thẩm quyền. " +
	"3. Ủy ban nhân dân cấp tỉnh hướng dẫn, kiểm tra việc thực hiện các quy định tại khoản 1 và " +
	"khoản 2 Điều này; định kỳ hằng năm báo cáo Bộ Tài nguyên và Môi trường kết quả thực hiện. " +
	"4. Nghị định này có hiệu lực thi hành kể từ ngày ký ban hành và thay thế Nghị định số " +
	"08/2022/NĐ-CP ngày 10 tháng 01 năm 2022 của Chính phủ."

// The count is o200k's, close to the provider tokens the quota is counted
// in: cl100k gives about 2 characters per token on this text and fails.
func TestVietnameseTextCountsNearProviderTokens(t *testing.T) {
	runes := utf8.RuneCountInString(vnLegalParagraph)
	tokens := estimatorCount(t, vnLegalParagraph)
	ratio := float64(runes) / float64(tokens)
	if runes < 550 || ratio < 2.8 || ratio > 4.0 {
		t.Fatalf("%d characters / %d tokens = %.2f characters per token, want 2.8 to 4.0", runes, tokens, ratio)
	}
	t.Logf("%d characters / %d tokens = %.2f", runes, tokens, ratio)
	if got := countText("Điều 12"); got == 0 {
		t.Fatal("short text counted as 0")
	}
}

// The tool handler of a SuperAdmin's personal call runs without platform
// authority: the SuperAdmin role reaches the usage lookup only.
func TestPersonalCallOfSuperAdminHandlerHasNoAuthority(t *testing.T) {
	s := chargedServer(&mcpCheckGuard{multiplier: 2}, &mcpRecordingMeter{})
	ctx, _ := personalCallContext(&types.Tenant{ID: personalOrgID}, types.TenantRoleAdmin)
	tok, _ := types.MCPUserTokenFromContext(ctx)
	tok.OwnerIsSystemAdmin = true
	sawSA := true
	next := func(c context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		sawSA = types.IsSystemAdminFromContext(c)
		return mcp.NewToolResultText("ok"), nil
	}
	if _, err := s.runCharged(ctx, searchCall(), next); err != nil {
		t.Fatal(err)
	}
	if sawSA {
		t.Fatal("tool handler saw SystemAdmin")
	}
}
