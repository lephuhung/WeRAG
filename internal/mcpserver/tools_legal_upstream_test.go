package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

// upstreamLegalCatalog: a national decree only the upstream server holds.
type upstreamLegalCatalog struct{ fakeLegalCatalog }

var mcpUpstreamRef = types.LegalKnowledgeRef{KnowledgeID: "tw-k-up", KnowledgeBaseID: "tw-kb-up",
	KnowledgeBaseName: "VBPL – Nghị định", Upstream: true}

func (f *upstreamLegalCatalog) Lookup(context.Context, string, string, int) ([]*types.LegalStatusReport, error) {
	return []*types.LegalStatusReport{{
		Document:          &types.LegalDocument{ID: "nd", DocType: "Nghị định", DocumentNumber: "12/2026/NĐ-CP", Status: "Còn hiệu lực"},
		UpstreamKnowledge: []types.LegalKnowledgeRef{mcpUpstreamRef},
	}}, nil
}

func (f *upstreamLegalCatalog) Related(
	context.Context, string, string, types.LegalRelatedMode, int, bool,
) ([]*types.LegalRelatedReport, error) {
	law := &types.LegalDocument{ID: "law", DocType: "Luật", DocumentNumber: "01/2025/QH15", Status: "Còn hiệu lực"}
	return []*types.LegalRelatedReport{{Document: law, Mode: types.LegalRelatedGuidance, Related: []types.LegalRelatedDocument{{
		Document: &types.LegalDocument{ID: "nd", DocType: "Nghị định", DocumentNumber: "12/2026/NĐ-CP", Status: "Còn hiệu lực"},
		Depth:    1, ParentID: "law", Relation: types.LegalRelationGuides, Incoming: true,
		Knowledge: []types.LegalKnowledgeRef{mcpUpstreamRef},
	}}}}, nil
}

func mcpCallText(t *testing.T, tool string, args map[string]any) (string, map[string]any) {
	t.Helper()
	ep := &types.MCPEndpoint{ID: "ep-1", TenantID: 1, Enabled: true, RateLimitPerMinute: 100,
		Tools: types.StringArray{types.MCPEndpointToolLegalCheckStatus, types.MCPEndpointToolLegalFindRelated}}
	resp := rpc(t, newLegalTestEngine(t, ep, &upstreamLegalCatalog{}), "tools/call", map[string]any{"name": tool, "arguments": args})
	result, _ := resp["result"].(map[string]any)
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("unexpected error result: %v", result)
	}
	content, _ := result["content"].([]any)
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	structured, _ := result["structuredContent"].(map[string]any)
	return text, structured
}

// The MCP endpoint never reads the upstream: upstream copies are named,
// without the read_document hint.
func TestLegalMCPToolsNameUpstreamCopies(t *testing.T) {
	text, structured := mcpCallText(t, types.MCPEndpointToolLegalCheckStatus, map[string]any{"document_number": "12/2026/NĐ-CP"})
	t.Logf("legal_check_status:\n%s", text)
	if !strings.Contains(text, `- Toàn văn có trong "Kho pháp luật trung ương" (kho "VBPL – Nghị định"): knowledge_id="tw-k-up" — toàn văn nằm trên máy chủ cấp trên, kênh này không mở được`) ||
		strings.Contains(text, "read_document") {
		t.Errorf("legal_check_status text = %s", text)
	}
	rows, _ := structured["upstream_knowledge"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["origin"] != "upstream" {
		t.Errorf("upstream_knowledge = %v", structured["upstream_knowledge"])
	}

	text, structured = mcpCallText(t, types.MCPEndpointToolLegalFindRelated, map[string]any{"document_number": "01/2025/QH15"})
	t.Logf("legal_find_related:\n%s", text)
	if !strings.Contains(text, `  - Có trong "Kho pháp luật trung ương" (kho "VBPL – Nghị định"): knowledge_id="tw-k-up" — toàn văn nằm trên máy chủ cấp trên`) ||
		strings.Contains(text, "Chưa văn bản nào") {
		t.Errorf("legal_find_related text = %s", text)
	}
	copies, _ := structured["copies"].([]any)
	if len(copies) != 1 || copies[0].(map[string]any)["origin"] != "upstream" {
		t.Errorf("copies = %v", structured["copies"])
	}
}
