package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

// Upstream (central) copies of catalogue documents in the legal tools: a
// document only the upstream server holds is named with its tw- id in
// "Kho pháp luật trung ương"; a local copy wins; a server without an
// upstream answers as before.

var (
	upLaw = &types.LegalDocument{ID: "law", DocType: "Luật", DocumentNumber: "109/2025/QH15",
		Title: "Luật Thuế thu nhập cá nhân số 109/2025/QH15", Status: "Còn hiệu lực"}
	upRef = types.LegalKnowledgeRef{KnowledgeID: "tw-k-up", KnowledgeBaseID: "tw-kb-up",
		KnowledgeBaseName: "VBPL – Nghị định", Title: "Nghị định 12", Upstream: true}
	localRef = types.LegalKnowledgeRef{KnowledgeID: "k-nd", KnowledgeBaseID: "kb-1", KnowledgeBaseName: "Nghị định"}
)

func upDecree(id, num string) *types.LegalDocument {
	return &types.LegalDocument{ID: id, DocType: "Nghị định", DocumentNumber: num, Title: "Nghị định " + num, Status: "Còn hiệu lực"}
}

func upGuide(d *types.LegalDocument, refs ...types.LegalKnowledgeRef) types.LegalExpansion {
	return types.LegalExpansion{Anchor: upLaw, AnchorKnowledgeID: "k-law", Related: types.LegalRelatedDocument{
		Document: d, Depth: 1, ParentID: "law", Relation: types.LegalRelationGuides, Incoming: true, Knowledge: refs}}
}

func TestSearchKnowledgeLegalNoteNamesUpstreamCopy(t *testing.T) {
	catalog := func() *fakeLegalCatalog {
		return &fakeLegalCatalog{expansions: []types.LegalExpansion{
			upGuide(upDecree("nd-up", "12/2026/NĐ-CP"), upRef),             // upstream only
			upGuide(upDecree("nd-both", "13/2026/NĐ-CP"), localRef, upRef), // local, in scope
			upGuide(upDecree("nd-out", "14/2026/NĐ-CP"), types.LegalKnowledgeRef{KnowledgeID: "k-o", // local, out of scope
				KnowledgeBaseID: "kb-2"}, upRef),
		}}
	}
	run := func(t *testing.T, withUpstream, inScope bool) (string, [][]string) {
		kb := &fakeKBServiceForLegal{}
		tool := NewSearchKnowledgeTool(kb, nil, nil, types.SearchTargets{{
			Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb-1", TenantID: 1,
		}}, nil, nil).WithLegalCatalog(catalog())
		if withUpstream {
			tool.WithUpstream(&fakeUpstream{enabled: true, searchResp: &types.FederationSearchResponse{}}, inScope)
		}
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"giảm trừ gia cảnh"}`))
		if err != nil || !res.Success {
			t.Fatalf("execute: res=%+v err=%v", res, err)
		}
		var restricted [][]string
		for _, p := range kb.searchParams {
			if len(p.KnowledgeIDs) > 0 {
				restricted = append(restricted, p.KnowledgeIDs)
			}
		}
		note, _ := res.Data["legal_related_note"].(string)
		return note, restricted
	}
	upLine := "- Nghị định 12/2026/NĐ-CP (Còn hiệu lực) — quy định chi tiết, hướng dẫn Luật Thuế thu nhập cá nhân số " +
		"109/2025/QH15: có toàn văn trong \"Kho pháp luật trung ương\" (kho \"VBPL – Nghị định\"), knowledge_id=\"tw-k-up\" " +
		"— mở bằng read_document hoặc search_document_section"
	outLine := "- Nghị định 14/2026/NĐ-CP (Còn hiệu lực) — quy định chi tiết, hướng dẫn Luật Thuế thu nhập cá nhân số " +
		"109/2025/QH15: ngoài phạm vi tìm kiếm"

	t.Run("upstream readable", func(t *testing.T) {
		note, restricted := run(t, true, true)
		t.Logf("note:\n%s", note)
		if !strings.Contains(note, upLine) {
			t.Errorf("note lacks the upstream line:\n%s", note)
		}
		if !strings.Contains(note, outLine) {
			t.Errorf("a local copy outside the scope must win over the upstream one:\n%s", note)
		}
		if strings.Contains(note, "13/2026") {
			t.Errorf("the decree held in scope is searched, not noted:\n%s", note)
		}
		if len(restricted) != 1 || strings.Join(restricted[0], ",") != "k-nd" {
			t.Errorf("restricted searches = %v (upstream ids must never be searched locally)", restricted)
		}
	})
	t.Run("upstream not in this turn's scope", func(t *testing.T) {
		note, _ := run(t, true, false)
		if strings.Contains(note, "tw-k-up") || !strings.Contains(note, "12/2026/NĐ-CP (Còn hiệu lực) — quy định chi tiết, "+
			"hướng dẫn Luật Thuế thu nhập cá nhân số 109/2025/QH15: ngoài phạm vi tìm kiếm") {
			t.Errorf("an unreadable upstream copy stays out of scope:\n%s", note)
		}
	})
	t.Run("no upstream configured", func(t *testing.T) {
		note, _ := run(t, false, false)
		t.Logf("note:\n%s", note)
		if strings.Contains(note, types.FederationUpstreamStoreName) || strings.Contains(note, "tw-") {
			t.Errorf("a server without an upstream must not name it:\n%s", note)
		}
	})
}

func TestFindRelatedLegalDocumentsShowsUpstreamCopies(t *testing.T) {
	svc := &fakeLegalCatalog{related: []*types.LegalRelatedReport{{
		Document: upLaw, Mode: types.LegalRelatedGuidance,
		Related: []types.LegalRelatedDocument{
			{Document: upDecree("nd-up", "12/2026/NĐ-CP"), Depth: 1, ParentID: "law",
				Relation: types.LegalRelationGuides, Incoming: true, Knowledge: []types.LegalKnowledgeRef{upRef}},
			{Document: upDecree("nd-both", "13/2026/NĐ-CP"), Depth: 1, ParentID: "law",
				Relation: types.LegalRelationGuides, Incoming: true, Knowledge: []types.LegalKnowledgeRef{localRef, upRef}},
		},
	}}}
	res, err := NewFindRelatedLegalDocumentsTool(svc).Execute(context.Background(), json.RawMessage(`{"document_number":"109/2025/QH15"}`))
	if err != nil || !res.Success {
		t.Fatalf("Execute: %v %+v", err, res)
	}
	t.Logf("output:\n%s", res.Output)
	upLine := "  - Có trong \"Kho pháp luật trung ương\" (kho \"VBPL – Nghị định\"): knowledge_id=\"tw-k-up\" — mở bằng " +
		"read_document hoặc search_document_section\n"
	if strings.Count(res.Output, upLine) != 1 {
		t.Errorf("the upstream copy must be shown once (only for the decree without a local copy):\n%s", res.Output)
	}
	if !strings.Contains(res.Output, "- Nghị định 13/2026/NĐ-CP (ban hành —; Còn hiệu lực) — quy định chi tiết, "+
		"hướng dẫn Luật Thuế thu nhập cá nhân số 109/2025/QH15\n  - Có trong kho \"Nghị định\": knowledge_id=\"k-nd\"\n") {
		t.Errorf("the local copy wins for the decree held both ways:\n%s", res.Output)
	}
	if strings.Contains(res.Output, "Chưa văn bản nào") {
		t.Errorf("an upstream copy counts as held:\n%s", res.Output)
	}
	copies, _ := res.Data["copies"].([]map[string]interface{})
	if len(copies) != 2 || copies[0]["origin"] != "upstream" || copies[0]["knowledge_id"] != "tw-k-up" ||
		copies[0]["store_name"] != types.FederationUpstreamStoreName || copies[0]["document_id"] != "nd-up" ||
		copies[1]["origin"] != "local" || copies[1]["knowledge_id"] != "k-nd" {
		t.Errorf("copies = %v", copies)
	}

	// upstream-only alone: still counts as held; MCP wording has no read hint
	svc.related[0].Related = svc.related[0].Related[:1]
	res, _ = NewFindRelatedLegalDocumentsTool(svc).WithUpstreamReadable(false).Execute(context.Background(),
		json.RawMessage(`{"document_number":"109/2025/QH15"}`))
	if strings.Contains(res.Output, "Chưa văn bản nào") || strings.Contains(res.Output, "read_document") ||
		!strings.Contains(res.Output, "knowledge_id=\"tw-k-up\" — toàn văn nằm trên máy chủ cấp trên, kênh này không mở được") {
		t.Errorf("MCP output:\n%s", res.Output)
	}

	// no upstream: no copies key, wording as before
	svc.related[0].Related = []types.LegalRelatedDocument{{Document: upDecree("nd", "12/2026/NĐ-CP"), Depth: 1,
		ParentID: "law", Relation: types.LegalRelationGuides, Incoming: true, Knowledge: []types.LegalKnowledgeRef{localRef}}}
	res, _ = NewFindRelatedLegalDocumentsTool(svc).Execute(context.Background(), json.RawMessage(`{"document_number":"109/2025/QH15"}`))
	if _, ok := res.Data["copies"]; ok || strings.Contains(res.Output, types.FederationUpstreamStoreName) {
		t.Errorf("no-upstream output changed: %v\n%s", res.Data, res.Output)
	}
}

func TestCheckLegalStatusShowsUpstreamKnowledge(t *testing.T) {
	doc := upDecree("nd-up", "12/2026/NĐ-CP")
	svc := &fakeLegalCatalog{reports: []*types.LegalStatusReport{{Document: doc, UpstreamKnowledge: []types.LegalKnowledgeRef{upRef}}}}
	res, err := NewCheckLegalStatusTool(svc).Execute(context.Background(), json.RawMessage(`{"document_number":"12/2026/NĐ-CP"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %v %+v", err, res)
	}
	t.Logf("output:\n%s", res.Output)
	want := "- Toàn văn có trong \"Kho pháp luật trung ương\" (kho \"VBPL – Nghị định\"): knowledge_id=\"tw-k-up\" — mở bằng " +
		"read_document hoặc search_document_section\n"
	if !strings.Contains(res.Output, want) {
		t.Errorf("output lacks %q:\n%s", want, res.Output)
	}
	rows, _ := res.Data["upstream_knowledge"].([]map[string]interface{})
	if len(rows) != 1 || rows[0]["origin"] != "upstream" || rows[0]["knowledge_id"] != "tw-k-up" ||
		rows[0]["knowledge_base_name"] != "VBPL – Nghị định" || rows[0]["document_id"] != "nd-up" ||
		rows[0]["store_name"] != types.FederationUpstreamStoreName {
		t.Errorf("upstream_knowledge = %v", rows)
	}

	res, _ = NewCheckLegalStatusTool(svc).WithUpstreamReadable(false).Execute(context.Background(),
		json.RawMessage(`{"document_number":"12/2026/NĐ-CP"}`))
	if strings.Contains(res.Output, "read_document") || !strings.Contains(res.Output, "kênh này không mở được") {
		t.Errorf("MCP output:\n%s", res.Output)
	}

	// neither copy: output and data exactly as before
	svc.reports[0].UpstreamKnowledge = nil
	res, _ = NewCheckLegalStatusTool(svc).Execute(context.Background(), json.RawMessage(`{"document_number":"12/2026/NĐ-CP"}`))
	if _, ok := res.Data["upstream_knowledge"]; ok || strings.Contains(res.Output, "Toàn văn") {
		t.Errorf("no-upstream output changed: %v\n%s", res.Data, res.Output)
	}
	if res.Output != "## Nghị định 12/2026/NĐ-CP\n- Ngày ban hành: —; có hiệu lực: —; hết hiệu lực: —\n"+
		"- Tình trạng hiệu lực: Còn hiệu lực (theo "+types.LegalSourceLabel("")+")\n" {
		t.Errorf("no-upstream output = %q", res.Output)
	}
}
