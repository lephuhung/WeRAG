package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestCompactLegalStatusData(t *testing.T) {
	day := time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC)
	doc := &types.LegalDocument{ID: "96122", Source: types.LegalDocumentSourceVBPL, DocumentNumber: "100/2015/QH13",
		Title: "Bộ luật Hình sự số 100/2015/QH13", Signer: "Người ký", ReviewedBy: "uuid-of-reviewer", EffectiveOn: &day}
	var links []types.LegalRelationLink
	for i := 0; i < 20; i++ {
		links = append(links, types.LegalRelationLink{Relation: types.LegalRelationGuides, Incoming: true,
			Other: &types.LegalDocument{ID: fmt.Sprint(i), DocumentNumber: fmt.Sprintf("%d/2020/NQ-HĐTP", i), Title: "Hướng dẫn"}})
	}
	links = append(links, types.LegalRelationLink{Relation: types.LegalRelationAmends, Incoming: true,
		Other: &types.LegalDocument{ID: "179251", DocumentNumber: "86/2025/QH15", Title: "Luật sửa đổi", Status: "Còn hiệu lực"}})
	data := map[string]any{
		"matches": 2, "final_message": "chọn", "display_type": "legal_candidates", "candidates": []int{1},
		"reports": []*types.LegalStatusReport{{Document: doc, Links: links}},
	}
	out := (&Server{}).compactLegalToolData(context.Background(), data)
	raw, _ := json.Marshal(out)
	js := string(raw)
	for _, gone := range []string{"Người ký", "uuid-of-reviewer", "created_at", "source_pending", "candidates", "display_type"} {
		if strings.Contains(js, gone) {
			t.Errorf("compact data still holds %q: %s", gone, js)
		}
	}
	rep := out["reports"].([]map[string]any)[0]
	got := rep["links"].([]map[string]any)
	if len(got) != legalCompactMaxLinks || rep["links_total"] != 21 {
		t.Fatalf("links %d total %v", len(got), rep["links_total"])
	}
	// the amending law outranks the twenty guiding resolutions
	if got[0]["document_number"] != "86/2025/QH15" {
		t.Fatalf("first link %v", got[0])
	}
	if out["final_message"] != "chọn" || out["matches"] != 2 {
		t.Fatalf("kept fields lost: %v", out)
	}
	if rep["document"].(map[string]any)["url"] != "https://vbpl.vn/van-ban/chi-tiet/96122" {
		t.Fatalf("document url %v", rep["document"])
	}
}
