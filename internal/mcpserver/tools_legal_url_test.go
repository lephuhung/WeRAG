package mcpserver

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestLegalDocRowURL(t *testing.T) {
	vbpl := &types.LegalDocument{ID: "141142", Source: types.LegalDocumentSourceVBPL}
	if got := legalDocRow(vbpl, "")["url"]; got != "https://vbpl.vn/van-ban/chi-tiet/141142" {
		t.Fatalf("vbpl url %v", got)
	}
	// a dangcongsan id is no vbpl.vn id: link the ingested copy's source page
	party := &types.LegalDocument{ID: "dangcongsan-tulieu-9255", Source: "dangcongsan"}
	src := "https://tulieuvankien.dangcongsan.vn/he-thong-van-ban/van-ban-cua-dang/ket-luan-so-49"
	if got := legalDocRow(party, src)["url"]; got != src {
		t.Fatalf("source url %v", got)
	}
	if _, ok := legalDocRow(party, "")["url"]; ok {
		t.Fatal("no known source page: no url rather than a dead vbpl.vn link")
	}
}
