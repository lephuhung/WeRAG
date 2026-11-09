package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func legalReports(docs ...*types.LegalDocument) []*types.LegalStatusReport {
	out := make([]*types.LegalStatusReport, 0, len(docs))
	for _, d := range docs {
		out = append(out, &types.LegalStatusReport{Document: d})
	}
	return out
}

func runCheckLegalStatus(t *testing.T, query, args string, docs ...*types.LegalDocument) *types.ToolResult {
	t.Helper()
	svc := &fakeLegalCatalog{reports: legalReports(docs...)}
	ctx := types.WithUserQuery(context.Background(), query)
	res, err := NewCheckLegalStatusTool(svc).Execute(ctx, json.RawMessage(args))
	if err != nil || !res.Success {
		t.Fatalf("execute: %v %+v", err, res)
	}
	return res
}

// A lookup by title only (eval: {"title":"Luật Căn cước"}) has no number to
// quote; it used to end the turn on "“” bạn đang nói đến văn bản nào? …
// mang số này" listing the amending circulars. Now the multi-match report
// goes to the model and no card is attached.
func TestCheckLegalStatusTitleOnlyHasNoCard(t *testing.T) {
	docs := []*types.LegalDocument{
		{ID: "a", DocType: "Luật", DocumentNumber: "26/2023/QH15", Title: "Luật Căn cước", Status: "Còn hiệu lực"},
		{ID: "b", DocType: "Thông tư", DocumentNumber: "17/2024/TT-BCA", Title: "Thông tư quy định chi tiết Luật Căn cước"},
		{ID: "c", DocType: "Nghị định", DocumentNumber: "70/2024/NĐ-CP", Title: "Nghị định quy định chi tiết Luật Căn cước"},
	}
	for _, q := range []string{"Luật Căn cước còn hiệu lực không?", "Luật 26 về căn cước còn hiệu lực không?"} {
		res := runCheckLegalStatus(t, q, `{"title":"Luật Căn cước"}`, docs...)
		if _, ok := res.Data["final_message"]; ok {
			t.Errorf("%q: title-only lookup must not end the turn on a card: %v", q, res.Data["final_message"])
		}
		if _, ok := res.Data["display_type"]; ok {
			t.Errorf("%q: no card payload expected: %v", q, res.Data["display_type"])
		}
		if !strings.HasPrefix(res.Output, "3 documents match; ask the user which one they mean if it is unclear.") ||
			!strings.Contains(res.Output, "26/2023/QH15") {
			t.Errorf("%q: multi-match report expected:\n%s", q, res.Output)
		}
	}
}

func TestCheckLegalStatusBareNumberCard(t *testing.T) {
	docs := []*types.LegalDocument{
		{ID: "a", DocType: "Nghị định", DocumentNumber: "53/2022/NĐ-CP", Title: "Nghị định quy định chi tiết Luật An ninh mạng"},
		{ID: "b", DocType: "Nghị định", DocumentNumber: "53/2020/NĐ-CP", Title: "Nghị định về phí bảo vệ môi trường"},
	}
	res := runCheckLegalStatus(t, "Nghị định 53 còn hiệu lực không?", `{"document_number":"53"}`, docs...)
	if res.Data["display_type"] != LegalCandidatesType {
		t.Fatalf("bare number must attach the card: %+v", res.Data)
	}
	msg, _ := res.Data["final_message"].(string)
	if !strings.HasPrefix(msg, "“Nghị định 53” bạn đang nói đến văn bản nào? Danh mục có 2 văn bản mang số này:") {
		t.Errorf("card message: %q", msg)
	}

	res = runCheckLegalStatus(t, "Nghị định 53/2022/NĐ-CP còn hiệu lực không?", `{"document_number":"53/2022/NĐ-CP"}`, docs...)
	if _, ok := res.Data["final_message"]; ok {
		t.Errorf("a full số hiệu must not end on a card: %v", res.Data["final_message"])
	}
}

func TestLegalCandidatesFromDocsNeedsANumber(t *testing.T) {
	docs := []*types.LegalDocument{{DocumentNumber: "1/2020/QH14"}, {DocumentNumber: "2/2021/QH15"}}
	if c := LegalCandidatesFromDocs("Luật 53 về căn cước", "", docs); c != nil {
		t.Errorf("empty reference must give no card: %q", c.Message())
	}
	if c := LegalCandidatesFromDocs("Luật Căn cước", "  ", docs); c != nil {
		t.Errorf("blank reference must give no card: %q", c.Message())
	}
	if c := LegalCandidatesFromDocs("số 53", "53", docs); c == nil || c.Reference.Text != "53" {
		t.Errorf("bare number keeps its card: %+v", c)
	}
}
