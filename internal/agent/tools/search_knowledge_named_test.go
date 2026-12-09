package tools

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
)

type namedChunkRepo struct {
	interfaces.ChunkRepository
	chunks map[string]*types.Chunk
}

func (r *namedChunkRepo) ListChunksByIDOnly(_ context.Context, ids []string) ([]*types.Chunk, error) {
	var out []*types.Chunk
	for _, id := range ids {
		if c := r.chunks[id]; c != nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func (r *namedChunkRepo) ListChunksByParentIDs(context.Context, uint64, []string) ([]*types.Chunk, error) {
	return nil, nil
}

func (r *namedChunkRepo) ListPagedChunksByKnowledgeID(
	context.Context, uint64, string, *types.Pagination, []types.ChunkType, []string, string, string, string, string, *bool,
) ([]*types.Chunk, int64, error) {
	return nil, 0, nil
}

type namedChunkService struct {
	interfaces.ChunkService
	repo *namedChunkRepo
}

func (s *namedChunkService) GetRepository() interfaces.ChunkRepository { return s.repo }

func namedDoc(id, number, docType, status string) *types.LegalDocument {
	return &types.LegalDocument{ID: id, DocumentNumber: number, NumberKey: vietnamese_legal.CatalogNumberKey(number),
		DocType: docType, Status: status, Title: docType + " " + number}
}

func namedSearchTool(catalog *fakeLegalCatalog, targets types.SearchTargets) (*SearchKnowledgeTool, *fakeKBServiceForLegal) {
	kb := &fakeKBServiceForLegal{}
	know := &readDocKnowledgeService{docs: map[string]*types.Knowledge{
		"k15": {ID: "k15", KnowledgeBaseID: "kb-1", Title: "15-2026-NĐ-CP.html", FileName: "15-2026-NĐ-CP.html"},
	}}
	chunks := &namedChunkService{repo: &namedChunkRepo{chunks: map[string]*types.Chunk{
		"c15-d1": {ID: "c15-d1", KnowledgeID: "k15", KnowledgeBaseID: "kb-1", ChunkIndex: 1, ChunkType: types.ChunkTypeText, Content: "Điều 1. Sửa đổi Điều 9"},
		"c15-d9": {ID: "c15-d9", KnowledgeID: "k15", KnowledgeBaseID: "kb-1", ChunkIndex: 9, ChunkType: types.ChunkTypeText, Content: "Điều 9. Sửa đổi"},
	}}}
	return NewSearchKnowledgeTool(kb, know, chunks, targets, nil, nil).WithLegalCatalog(catalog).
		WithAbbreviationService(&searchStubAbbreviationService{}), kb
}

var namedWholeKB = types.SearchTargets{{Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb-1", TenantID: 1}}

func resultIDs(t *testing.T, res *types.ToolResult) []string {
	t.Helper()
	rows, _ := res.Data["results"].([]map[string]interface{})
	var ids []string
	for _, r := range rows {
		id, _ := r["chunk_id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func TestFindArticleNumbersForNamedSearch(t *testing.T) {
	got := strings.Join(vietnamese_legal.FindArticleNumbers("Điều 1 và Điều 10 của Nghị định 15/2026; các điều 3, 4 hoặc 5a"), ",")
	if got != "1,10,3,4,5a" {
		t.Fatalf("articles = %s", got)
	}
}

func TestSearchKnowledgeKeepsTheNamedArticlesOfTheNamedDocument(t *testing.T) {
	d15 := namedDoc("tvpl-15", "15/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	catalog := &fakeLegalCatalog{
		named:         []types.LegalNamedCopy{{Document: d15, KnowledgeID: "k15", KnowledgeBaseID: "kb-1"}},
		articleChunks: map[string]string{"k15\x001": "c15-d1", "k15\x009": "c15-d9"},
	}
	tool, kb := namedSearchTool(catalog, namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Điều 1 và Điều 9 của Nghị định 15/2026/NĐ-CP còn hiệu lực không?"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	ids := resultIDs(t, res)
	if len(ids) < 2 || ids[0] != "c15-d1" || ids[1] != "c15-d9" {
		t.Fatalf("results = %v, want the two named articles first", ids)
	}
	if !strings.Contains(res.Output, "đích danh") {
		t.Errorf("the rows should say why they are there")
	}
	scoped := false
	for _, p := range kb.searchParams {
		scoped = scoped || strings.Join(p.KnowledgeIDs, ",") == "k15"
	}
	if !scoped {
		t.Error("the named copy should be searched within itself too")
	}
}

func TestSearchKnowledgeKeepsTheNamedDocumentsBestChunkWithoutArticles(t *testing.T) {
	d15 := namedDoc("tvpl-15", "15/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	catalog := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: d15, KnowledgeID: "k15", KnowledgeBaseID: "kb-1"}}}
	tool, _ := namedSearchTool(catalog, namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 15/2026/NĐ-CP quy định gì"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if ids := resultIDs(t, res); len(ids) == 0 || ids[0] != "c-k15" {
		t.Fatalf("results = %v, want the named document's retrieved chunk first", ids)
	}
}

func TestSearchKnowledgeDoesNotPinAnAmbiguousNumber(t *testing.T) {
	var copies []types.LegalNamedCopy
	for _, id := range []string{"a", "b", "c"} {
		copies = append(copies, types.LegalNamedCopy{Document: namedDoc(id, "12/2024/QĐ-UBND", "Quyết định", "Còn hiệu lực"),
			KnowledgeID: "k-" + id, KnowledgeBaseID: "kb-1"})
	}
	tool, _ := namedSearchTool(&fakeLegalCatalog{named: copies}, namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Quyết định 12/2024/QĐ-UBND"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	for _, id := range resultIDs(t, res) {
		if strings.HasPrefix(id, "c-k-") {
			t.Fatalf("an ambiguous number must not be pinned: %v", resultIDs(t, res))
		}
	}
	if !strings.Contains(res.Output, "3 văn bản cùng số hiệu") {
		t.Errorf("output should say the number is ambiguous: %s", res.Output)
	}
}

func TestSearchKnowledgeSaysWhenTheNamedDocumentIsNotInScope(t *testing.T) {
	expired := namedDoc("old", "15/2023/NĐ-CP", "Nghị định", "Hết hiệu lực toàn bộ")
	tool, _ := namedSearchTool(&fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: expired}}}, namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 15/2023/NĐ-CP"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if !strings.Contains(res.Output, "toàn văn không còn được giữ") {
		t.Errorf("output should say the text is gone: %s", res.Output)
	}
}

func TestSearchKnowledgeDoesNotWidenANarrowedSearch(t *testing.T) {
	d15 := namedDoc("tvpl-15", "15/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	catalog := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: d15, KnowledgeID: "k15", KnowledgeBaseID: "kb-1"}}}
	narrowed := types.SearchTargets{{Type: types.SearchTargetTypeKnowledge, KnowledgeBaseID: "kb-1", TenantID: 1, KnowledgeIDs: []string{"k-other"}}}
	tool, kb := namedSearchTool(catalog, narrowed)
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 15/2026/NĐ-CP"}`)); err != nil {
		t.Fatal(err)
	}
	for _, p := range kb.searchParams {
		for _, id := range p.KnowledgeIDs {
			if id == "k15" {
				t.Fatal("a search narrowed to other files must not reach the named copy")
			}
		}
	}
}

func TestSearchKnowledgeNamedStepOffForPatternFilter(t *testing.T) {
	d15 := namedDoc("tvpl-15", "15/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	catalog := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: d15, KnowledgeID: "k15", KnowledgeBaseID: "kb-1"}}}
	tool, _ := namedSearchTool(catalog, namedWholeKB)
	tool.patternFilter = nil
	tool.legalCatalog = nil
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 15/2026/NĐ-CP"}`)); err != nil {
		t.Fatal(err)
	}
	if len(catalog.namedCalls) != 0 {
		t.Fatal("without the catalogue the step does not run")
	}
}

func named15Catalog() *fakeLegalCatalog {
	d15 := namedDoc("tvpl-15", "15/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	return &fakeLegalCatalog{
		named:         []types.LegalNamedCopy{{Document: d15, KnowledgeID: "k15", KnowledgeBaseID: "kb-1"}},
		articleChunks: map[string]string{"k15\x001": "c15-d1", "k15\x009": "c15-d9"},
	}
}

// TestSearchKnowledgeDoesNotRepinInTheSameTurn: a later search of the turn
// is not crowded by chunks an earlier round already showed.
func TestSearchKnowledgeDoesNotRepinInTheSameTurn(t *testing.T) {
	tool, _ := namedSearchTool(named15Catalog(), namedWholeKB)
	q := `{"query":"Điều 1 và Điều 9 của Nghị định 15/2026/NĐ-CP còn hiệu lực không?"}`
	first, err := tool.Execute(turnCtx("m1", 1), json.RawMessage(q))
	if err != nil || !first.Success {
		t.Fatalf("round 1: %+v %v", first, err)
	}
	if ids := resultIDs(t, first); len(ids) == 0 || ids[0] != "c15-d1" {
		t.Fatalf("round 1 = %v", ids)
	}
	second, err := tool.Execute(turnCtx("m1", 2), json.RawMessage(`{"query":"Nghị định 15/2026/NĐ-CP bị bãi bỏ bởi văn bản nào"}`))
	if err != nil || !second.Success {
		t.Fatalf("round 2: %+v %v", second, err)
	}
	for _, id := range resultIDs(t, second) {
		if id == "c15-d1" || id == "c15-d9" {
			t.Fatalf("round 2 pinned again: %v", resultIDs(t, second))
		}
	}
	// a new turn starts over
	third, _ := tool.Execute(turnCtx("m2", 1), json.RawMessage(q))
	if ids := resultIDs(t, third); len(ids) == 0 || ids[0] != "c15-d1" {
		t.Fatalf("new turn = %v", ids)
	}
}

func TestSearchKnowledgeNamedPinsRespectTheLimit(t *testing.T) {
	tool, _ := namedSearchTool(named15Catalog(), namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Điều 1 và Điều 9 của Nghị định 15/2026/NĐ-CP","limit":1}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if ids := resultIDs(t, res); len(ids) != 1 || ids[0] != "c15-d1" {
		t.Fatalf("results = %v, want one row", ids)
	}
}

func TestSearchKnowledgeNamedNoteOnlyWhenTheSearchCoversWholeBases(t *testing.T) {
	missing := namedDoc("d20", "20/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	narrowed := types.SearchTargets{{Type: types.SearchTargetTypeKnowledge, KnowledgeBaseID: "kb-1", TenantID: 1, KnowledgeIDs: []string{"k-file"}}}
	tool, _ := namedSearchTool(&fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: missing}}}, narrowed)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 20/2026/NĐ-CP"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if _, ok := res.Data["legal_named_note"]; ok {
		t.Fatalf("a narrowed search must not claim the document is missing: %v", res.Data["legal_named_note"])
	}
	whole, _ := namedSearchTool(&fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: missing}}}, namedWholeKB)
	res, _ = whole.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 20/2026/NĐ-CP"}`))
	if note, _ := res.Data["legal_named_note"].(string); !strings.Contains(note, "chưa nằm trong phạm vi đang tra cứu") ||
		!strings.Contains(note, "không suy ra nội dung") {
		t.Fatalf("note = %q", note)
	}
}

// numberInTextKBService returns, for a whole-base search, one body row of a
// document with no catalogue metadata (an organization's own upload).
type numberInTextKBService struct {
	fakeKBServiceForLegal
	content  string
	metadata map[string]string
}

func (f *numberInTextKBService) HybridSearch(
	_ context.Context, _ string, params types.SearchParams,
) ([]*types.SearchResult, error) {
	f.searchParams = append(f.searchParams, params)
	return []*types.SearchResult{{ID: "c-own-5", KnowledgeID: "k-own", KnowledgeBaseID: "kb-1",
		KnowledgeTitle: "02.2026.NQ-HDND_signed.pdf", Content: f.content, Metadata: f.metadata, Score: 0.9}}, nil
}

// headChunkRepo serves a document's leading chunks for the header read.
type headChunkRepo struct {
	interfaces.ChunkRepository
	heads map[string][]string
	reads int
}

func (r *headChunkRepo) ListPagedChunksByKnowledgeID(
	_ context.Context, _ uint64, knowledgeID string, page *types.Pagination, _ []types.ChunkType,
	_ []string, _, _, _, _ string, _ *bool,
) ([]*types.Chunk, int64, error) {
	r.reads++
	var out []*types.Chunk
	for i, c := range r.heads[knowledgeID] {
		if i < page.GetPageSize() {
			out = append(out, &types.Chunk{ID: knowledgeID + "-head", KnowledgeID: knowledgeID, Content: c})
		}
	}
	return out, int64(len(out)), nil
}

func (r *headChunkRepo) ListChunksByParentIDs(context.Context, uint64, []string) ([]*types.Chunk, error) {
	return nil, nil
}

func (r *headChunkRepo) ListChunksByIDOnly(context.Context, []string) ([]*types.Chunk, error) {
	return nil, nil
}

type headChunkService struct {
	interfaces.ChunkService
	repo *headChunkRepo
}

func (s *headChunkService) GetRepository() interfaces.ChunkRepository { return s.repo }

// The note is dropped only when a returned document is the named one: by
// its catalogue number or by the "Số:" line of its header. A body row of
// the right document (its header elsewhere) is enough; a document that
// merely cites the number is not; a catalogued row of another number reads
// no header.
func TestSearchKnowledgeNamedNoteSilentOnlyForTheDocumentItself(t *testing.T) {
	missing := namedDoc("d02", "02/2026/NQ-HĐND", "Nghị quyết", "Còn hiệu lực")
	run := func(content string, metadata map[string]string, head string) (string, int) {
		kb := &numberInTextKBService{content: content, metadata: metadata}
		repo := &headChunkRepo{heads: map[string][]string{"k-own": {head}}}
		tool := NewSearchKnowledgeTool(kb, nil, &headChunkService{repo: repo}, namedWholeKB, nil, nil).
			WithLegalCatalog(&fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: missing}}}).
			WithAbbreviationService(&searchStubAbbreviationService{})
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"mức chi theo Nghị quyết 02/2026/NQ-HĐND"}`))
		if err != nil || !res.Success {
			t.Fatalf("execute: %+v %v", res, err)
		}
		note, _ := res.Data["legal_named_note"].(string)
		return note, repo.reads
	}
	body := "Điều 5. Mức chi cho hội đồng tư vấn"
	if note, _ := run(body, nil, "HỘI ĐỒNG NHÂN DÂN TỈNH HÀ TĨNH Số: 02/2026/NQ-HDND Hà Tĩnh, ngày 14"); note != "" {
		t.Fatalf("the document's own header must silence the note: %q", note)
	}
	if note, _ := run(body, nil, "CỘNG HÒA XÃ HỘI CHỦ NGHĨA VIỆT NAM\nSố 02/2026/NQ-HĐND (OCR lost the colon)"); note != "" {
		t.Fatalf("a line-start label without colon must match: %q", note)
	}
	if note, _ := run(body, nil, "Số: 02/2026/NQ-HÐND (OCR Eth)"); note != "" {
		t.Fatalf("an OCR look-alike letter must still match: %q", note)
	}
	cite := "Căn cứ Nghị quyết số 02/2026/NQ-HĐND của Hội đồng nhân dân tỉnh"
	if note, _ := run(cite, nil, "Số: 15/2026/QĐ-UBND "+cite); !strings.Contains(note, "chưa nằm trong phạm vi đang tra cứu") {
		t.Fatalf("a document citing the number must not silence the note: %q", note)
	}
	note, reads := run(cite, map[string]string{"doc_number": "15/2026/NĐ-CP"}, "Số: 02/2026/NQ-HĐND")
	if !strings.Contains(note, "chưa nằm trong phạm vi đang tra cứu") || reads != 0 {
		t.Fatalf("a catalogued row of another number: note %q, header reads %d", note, reads)
	}
}

// grep_chunks (pattern filter): the named step adds no targets and pins no
// rows the pattern did not match, and says nothing is missing (the pattern
// may have dropped the very document's rows); the ambiguity note stays,
// its numbers read from the raw pattern given as the named source.
func TestSearchKnowledgeNamedUnderPatternFilterOnlyNotes(t *testing.T) {
	catalog := named15Catalog()
	catalog.named = append(catalog.named, types.LegalNamedCopy{Document: namedDoc("d20", "20/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")})
	for _, id := range []string{"a", "b", "c"} {
		catalog.named = append(catalog.named, types.LegalNamedCopy{Document: namedDoc(id, "12/2024/QĐ-UBND", "Quyết định", "Còn hiệu lực"),
			KnowledgeID: "k-" + id, KnowledgeBaseID: "kb-1"})
	}
	tool, kb := namedSearchTool(catalog, namedWholeKB)
	tool.WithPatternFilter(regexp.MustCompile(`(?i)không-khớp-gì`)).
		WithNamedLegalSource(`(?i)15/2026/NĐ-CP|20/2026/NĐ-CP|12/2024/QĐ-UBND`)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"nghị định chính phủ"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	for _, p := range kb.searchParams {
		if len(p.KnowledgeIDs) > 0 {
			t.Fatalf("no named-copy search under a pattern: %+v", p)
		}
	}
	if ids := resultIDs(t, res); len(ids) != 0 {
		t.Fatalf("no row may bypass the pattern: %v", ids)
	}
	note, _ := res.Data["legal_named_note"].(string)
	if !strings.Contains(note, "3 văn bản cùng số hiệu") || strings.Contains(note, "20/2026/NĐ-CP") {
		t.Fatalf("note = %q, want the ambiguity only", note)
	}
}

// WithNamedLegalOnly (the MCP tools): named documents yes, expansion no.
func TestSearchKnowledgeNamedLegalOnlySkipsExpansion(t *testing.T) {
	catalog := named15Catalog()
	catalog.expansions = []types.LegalExpansion{{}}
	kb := &fakeKBServiceForLegal{}
	tool := NewSearchKnowledgeTool(kb, nil, nil, namedWholeKB, nil, nil).WithNamedLegalOnly(catalog).
		WithAbbreviationService(&searchStubAbbreviationService{})
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Nghị định 15/2026/NĐ-CP"}`)); err != nil {
		t.Fatal(err)
	}
	if len(catalog.namedCalls) == 0 {
		t.Fatal("named documents must still be resolved")
	}
	if catalog.gotHits != nil {
		t.Fatalf("expansion must not run: %v", catalog.gotHits)
	}
}

func TestNamedLegalArticlesBindToTheirDocument(t *testing.T) {
	k15 := vietnamese_legal.CatalogNumberKey("15/2026/NĐ-CP")
	k101 := vietnamese_legal.CatalogNumberKey("101/2026/NĐ-CP")
	k31 := vietnamese_legal.CatalogNumberKey("31/2024/QH15")
	cases := []struct {
		text string
		want map[string]string
	}{
		{"Điều 1 và Điều 10 của Nghị định 15/2026/NĐ-CP hiện còn hiệu lực không?", map[string]string{k15: "1,10"}},
		{"Nghị định 15/2026/NĐ-CP Điều 1 Điều 10", map[string]string{k15: "1,10"}},
		{"Nghị định 15/2026/NĐ-CP, Điều 1", map[string]string{k15: "1"}},
		// the article belongs to the document right after it
		{"Nghị định 101/2026/NĐ-CP bãi bỏ Điều 1 Nghị định 15/2026/NĐ-CP", map[string]string{k15: "1"}},
		// passive: ambiguous between the two, bound to none
		{"Nghị định 15/2026/NĐ-CP bị Nghị định 101/2026/NĐ-CP bãi bỏ Điều 1", map[string]string{}},
		// a law named without a number takes the article, not the decree
		{"Điều 10 Bộ luật Lao động so với Nghị định 15/2026/NĐ-CP", map[string]string{}},
		{"Điều 5 của Nghị định này và Nghị định 15/2026/NĐ-CP", map[string]string{}},
		{"Điều 5 Luật Đất đai số 31/2024/QH15", map[string]string{k31: "5"}},
		// a unit after a number ends the list
		{"Điều 10, 15 ngày theo Nghị định 15/2026/NĐ-CP", map[string]string{k15: "10"}},
		{"Điều 10, 15 của Nghị định 101/2026/NĐ-CP", map[string]string{k101: "10,15"}},
		// one document acting on an article of another it leaves out
		{"Nghị định 101/2026/NĐ-CP bãi bỏ Điều 1", map[string]string{}},
		// a law in lower case is not a citation, but still owns its article
		{"điều 10 bộ luật lao động so với Nghị định 15/2026/NĐ-CP", map[string]string{}},
		// "đồng thời" is not a unit
		{"Điều 3, 4 đồng thời Nghị định 15/2026/NĐ-CP", map[string]string{k15: "3,4"}},
	}
	for _, c := range cases {
		got := namedLegalArticles(c.text)
		if len(got) != len(c.want) {
			t.Errorf("%q: got %v, want %v", c.text, got, c.want)
			continue
		}
		for k, v := range c.want {
			if strings.Join(got[k], ",") != v {
				t.Errorf("%q: %s = %v, want %s", c.text, k, got[k], v)
			}
		}
	}
}

// TestSearchKnowledgeShowsTheAmendersBestChunkNotTheUsersArticles: the
// round-2 search of the live failure names the amender too; it must not get
// the user's Điều 1 / Điều 10.
func TestSearchKnowledgeShowsTheAmendersBestChunkNotTheUsersArticles(t *testing.T) {
	d15 := namedDoc("tvpl-15", "15/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	d101 := namedDoc("d101", "101/2026/NĐ-CP", "Nghị định", "Còn hiệu lực")
	catalog := &fakeLegalCatalog{
		named: []types.LegalNamedCopy{{Document: d15, KnowledgeID: "k15", KnowledgeBaseID: "kb-1"},
			{Document: d101, KnowledgeID: "k101", KnowledgeBaseID: "kb-1"}},
		articleChunks: map[string]string{"k15\x001": "c15-d1", "k101\x001": "c101-d1"},
	}
	tool, _ := namedSearchTool(catalog, namedWholeKB)
	ctx := types.WithUserQuery(context.Background(), "Điều 1 của Nghị định 15/2026/NĐ-CP còn hiệu lực không?")
	res, err := tool.Execute(ctx, json.RawMessage(`{"query":"Nghị định 101/2026/NĐ-CP bãi bỏ Điều 1 Nghị định 15/2026/NĐ-CP"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	ids := resultIDs(t, res)
	for _, id := range ids {
		if id == "c101-d1" {
			t.Fatalf("101/2026 got the user's Điều 1: %v", ids)
		}
	}
	if !containsString(ids, "c15-d1") || !containsString(ids, "c-k101") {
		t.Fatalf("results = %v, want 15/2026 Điều 1 and 101/2026's best chunk", ids)
	}
}

func TestHeaderDocumentNumbers(t *testing.T) {
	cases := []struct {
		text string
		want string // "" = none
	}{
		{"CỘNG HÒA XÃ HỘI CHỦ NGHĨA VIỆT NAM Số: 02/2026/NQ-HĐND Hà Tĩnh, ngày 14", "02/2026/NQ-HĐND"},
		{"Số: 02/2026/NQ-HDND Hà Tĩnh", "02/2026/NQ-HDND"},
		{"Số:  02 /2026/NQ - HĐND", "02/2026/NQ-HĐND"},
		{"Số: 36/2017/TT- BGTVT Hà Nội", "36/2017/TT-BGTVT"},
		{"Số: 02/2026/NQ-HÐND", "02/2026/NQ-HĐND"},
		{"Số:\u00a002/2026/NQ-HĐND", "02/2026/NQ-HĐND"},
		{"| **Số:** | 02/2026/NQ-HĐND |", "02/2026/NQ-HĐND"},
		{"Luật số: 33/2024/QH15", "33/2024/QH15"},
		{"ỦY BAN NHÂN DÂN\nSố 72/2026/QĐ-UBND", "72/2026/QĐ-UBND"},
		{"Căn cứ Nghị quyết số 02/2026/NQ-HĐND của Hội đồng nhân dân", ""},
		{"Căn cứ Nghị quyết\nsố 02/2026/NQ-HĐND", ""},
		{"Số và ký hiệu văn bản", ""},
	}
	for _, c := range cases {
		got := headerDocumentNumbers(c.text)
		switch {
		case c.want == "" && len(got) != 0:
			t.Errorf("%q -> %v, want none", c.text, got)
		case c.want != "" && (len(got) == 0 ||
			vietnamese_legal.CatalogNumberKey(got[0]) != vietnamese_legal.CatalogNumberKey(c.want)):
			t.Errorf("%q -> %v, want %s", c.text, got, c.want)
		}
	}
}

// probeKBService answers the probe search (the bare number) with probeRows
// and any other whole-base search with mainRows; a search scoped to files
// gets their rows, as fakeKBServiceForLegal does.
type probeKBService struct {
	fakeKBServiceForLegal
	number             string
	mainRows, probeRow []*types.SearchResult
	probes             int
}

func (f *probeKBService) HybridSearch(
	ctx context.Context, kbID string, params types.SearchParams,
) ([]*types.SearchResult, error) {
	if len(params.KnowledgeIDs) > 0 {
		return f.fakeKBServiceForLegal.HybridSearch(ctx, kbID, params)
	}
	f.searchParams = append(f.searchParams, params)
	if strings.TrimSpace(params.QueryText) == f.number {
		f.probes++
		return f.probeRow, nil
	}
	return f.mainRows, nil
}

func ownRow(knowledgeID, content string) *types.SearchResult {
	return &types.SearchResult{ID: "c-" + knowledgeID, KnowledgeID: knowledgeID, KnowledgeBaseID: "kb-1",
		KnowledgeTitle: knowledgeID + ".pdf", Content: content, Score: 0.9}
}

func probeSearchTool(kb *probeKBService, catalog *fakeLegalCatalog, heads map[string][]string) *SearchKnowledgeTool {
	return NewSearchKnowledgeTool(kb, nil, &headChunkService{repo: &headChunkRepo{heads: heads}}, namedWholeKB, nil, nil).
		WithLegalCatalog(catalog).WithAbbreviationService(&searchStubAbbreviationService{})
}

// The tenant's own copy of a missing named document, not among the
// returned rows, is found by one probe search for the number: no note.
// A probe that finds only documents citing the number keeps the note.
func TestSearchKnowledgeNamedProbeFindsTheOwnCopy(t *testing.T) {
	missing := namedDoc("d02", "02/2026/NQ-HĐND", "Nghị quyết", "Còn hiệu lực")
	heads := map[string][]string{
		"k-own":   {"HỘI ĐỒNG NHÂN DÂN TỈNH Số: 02/2026/NQ-HDND Hà Tĩnh"},
		"k-other": {"Số: 15/2026/QĐ-UBND Căn cứ Nghị quyết số 02/2026/NQ-HĐND"},
	}
	run := func(probeRow *types.SearchResult) (string, int) {
		kb := &probeKBService{number: "02/2026/NQ-HĐND",
			mainRows: []*types.SearchResult{ownRow("k-other", "Điều 2. Đối tượng áp dụng")},
			probeRow: []*types.SearchResult{probeRow}}
		tool := probeSearchTool(kb, &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: missing}}}, heads)
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"mức chi theo Nghị quyết 02/2026/NQ-HĐND"}`))
		if err != nil || !res.Success {
			t.Fatalf("execute: %+v %v", res, err)
		}
		note, _ := res.Data["legal_named_note"].(string)
		return note, kb.probes
	}
	if note, probes := run(ownRow("k-own", "Điều 5. Mức chi")); note != "" || probes != 1 {
		t.Fatalf("own copy found by the probe: note %q, probes %d", note, probes)
	}
	if note, _ := run(ownRow("k-other", "Căn cứ Nghị quyết số 02/2026/NQ-HĐND")); !strings.Contains(note, "chưa nằm trong phạm vi đang tra cứu") {
		t.Fatalf("a probe finding only a citing document keeps the note: %q", note)
	}
}

// Two catalogue documents share a number; the searched base holds only
// one (province B). Its rows bear the number, but the other one (province
// A) is still said to be outside the scope, and no probe runs for it.
func TestSearchKnowledgeNamedSiblingDoesNotSilenceTheMissingOne(t *testing.T) {
	a := namedDoc("qd-a", "12/2024/QĐ-UBND", "Quyết định", "Còn hiệu lực")
	a.Title, a.Issuer = "Quyết định 12/2024/QĐ-UBND tỉnh A", "UBND Tỉnh A"
	b := namedDoc("qd-b", "12/2024/QĐ-UBND", "Quyết định", "Còn hiệu lực")
	b.Issuer = "UBND Tỉnh B"
	catalog := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: a}, {Document: b, KnowledgeID: "k-b", KnowledgeBaseID: "kb-1"}}}
	kb := &probeKBService{number: "12/2024/QĐ-UBND", mainRows: []*types.SearchResult{
		{ID: "c-b-meta", KnowledgeID: "k-b", KnowledgeBaseID: "kb-1", KnowledgeTitle: "b.html", Content: "Điều 1",
			Metadata: map[string]string{"doc_number": "12/2024/QĐ-UBND"}, Score: 0.9}}}
	tool := probeSearchTool(kb, catalog, map[string][]string{"k-b": {"Số: 12/2024/QĐ-UBND"}})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Quyết định 12/2024/QĐ-UBND"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	note, _ := res.Data["legal_named_note"].(string)
	if !strings.Contains(note, "tỉnh A") || !strings.Contains(note, "chưa nằm trong phạm vi đang tra cứu") {
		t.Fatalf("the missing sibling must be noted: %q", note)
	}
	if kb.probes != 0 {
		t.Fatalf("a shared number is not probed: %d", kb.probes)
	}
}

// An ambiguous number has its own heading; it is not said to be missing
// from the results.
func TestSearchKnowledgeAmbiguousNumberHasItsOwnHeading(t *testing.T) {
	var copies []types.LegalNamedCopy
	for _, id := range []string{"a", "b", "c"} {
		copies = append(copies, types.LegalNamedCopy{Document: namedDoc(id, "12/2024/QĐ-UBND", "Quyết định", "Còn hiệu lực"),
			KnowledgeID: "k-" + id, KnowledgeBaseID: "kb-1"})
	}
	tool, _ := namedSearchTool(&fakeLegalCatalog{named: copies}, namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Quyết định 12/2024/QĐ-UBND"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	note, _ := res.Data["legal_named_note"].(string)
	if !strings.HasPrefix(note, "Số hiệu câu hỏi nêu trùng nhiều văn bản") || strings.Contains(note, "không có trong kết quả") ||
		!strings.Contains(note, "cơ quan ban hành khớp câu hỏi") {
		t.Fatalf("note = %q", note)
	}
}

// The probe is a keyword lookup of the bare number over the whole bases of
// the search (no file scope), run once per number and turn, and not at all
// when the returned rows already hold the document.
func TestSearchKnowledgeNamedProbeIsAKeywordLookupOncePerTurn(t *testing.T) {
	missing := namedDoc("d02", "02/2026/NQ-HĐND", "Nghị quyết", "Còn hiệu lực")
	heads := map[string][]string{"k-own": {"Số: 02/2026/NQ-HĐND"}, "k-other": {"Số: 15/2026/QĐ-UBND"}}
	newTool := func(main string) (*SearchKnowledgeTool, *probeKBService) {
		kb := &probeKBService{number: "02/2026/NQ-HĐND",
			mainRows: []*types.SearchResult{ownRow(main, "Điều 2")},
			probeRow: []*types.SearchResult{ownRow("k-other", "Điều 9")}}
		return probeSearchTool(kb, &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: missing}}}, heads), kb
	}

	tool, kb := newTool("k-other")
	q := func(text string) json.RawMessage {
		return json.RawMessage(`{"query":"` + text + ` Nghị quyết 02/2026/NQ-HĐND"}`)
	}
	if _, err := tool.Execute(turnCtx("m1", 1), q("mức chi")); err != nil {
		t.Fatal(err)
	}
	var probe *types.SearchParams
	for i := range kb.searchParams {
		if kb.searchParams[i].QueryText == "02/2026/NQ-HĐND" {
			probe = &kb.searchParams[i]
		}
	}
	if probe == nil || len(probe.KnowledgeIDs) > 0 || !probe.DisableVectorMatch {
		t.Fatalf("probe params = %+v, want a keyword lookup over whole bases", probe)
	}
	if _, err := tool.Execute(turnCtx("m1", 2), q("đối tượng áp dụng")); err != nil {
		t.Fatal(err)
	}
	if kb.probes != 1 {
		t.Fatalf("probes in one turn = %d, want 1", kb.probes)
	}
	if _, err := tool.Execute(turnCtx("m2", 1), q("mức chi")); err != nil {
		t.Fatal(err)
	}
	if kb.probes != 2 {
		t.Fatalf("a new turn probes again: %d", kb.probes)
	}

	held, kb2 := newTool("k-own")
	res, err := held.Execute(context.Background(), q("mức chi"))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if _, ok := res.Data["legal_named_note"]; ok || kb2.probes != 0 {
		t.Fatalf("returned rows hold it: note %v, probes %d", res.Data["legal_named_note"], kb2.probes)
	}
}

// An expired document sharing the number (still held) does not clear the
// in-force one that is missing.
func TestSearchKnowledgeNamedExpiredSiblingDoesNotSilence(t *testing.T) {
	live := namedDoc("live", "12/2024/QĐ-UBND", "Quyết định", "Còn hiệu lực")
	live.Title = "Quyết định 12/2024/QĐ-UBND đang có hiệu lực"
	d1, _ := time.Parse("2006-01-02", "2024-03-01")
	d2, _ := time.Parse("2006-01-02", "2024-09-20")
	live.IssuedOn, live.Issuer = &d2, "UBND Tỉnh A"
	old := namedDoc("old", "12/2024/QĐ-UBND", "Quyết định", "Hết hiệu lực toàn bộ")
	old.IssuedOn, old.Issuer = &d1, "UBND Tỉnh B"
	catalog := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: live}, {Document: old, KnowledgeID: "k-old", KnowledgeBaseID: "kb-1"}}}
	kb := &probeKBService{number: "12/2024/QĐ-UBND", mainRows: []*types.SearchResult{
		{ID: "c-old", KnowledgeID: "k-old", KnowledgeBaseID: "kb-1", KnowledgeTitle: "old.html", Content: "Điều 1",
			Metadata: map[string]string{"doc_number": "12/2024/QĐ-UBND"}, Score: 0.9}}}
	tool := probeSearchTool(kb, catalog, nil)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Quyết định 12/2024/QĐ-UBND"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if note, _ := res.Data["legal_named_note"].(string); !strings.Contains(note, "đang có hiệu lực") {
		t.Fatalf("the missing in-force document must be noted: %q", note)
	}
}

// The same document entered twice in the catalogue (a manual row beside the
// vbpl one) is one document: the held vbpl copy covers the manual row, and
// a tenant's own upload with the number in its header still clears it.
func TestSearchKnowledgeNamedDuplicateCatalogueRowsAreOneDocument(t *testing.T) {
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	manual := namedDoc("manual", "11/2008/QH12", "Luật", "Còn hiệu lực")
	manual.IssuedOn, manual.Issuer = day("2008-06-03"), "QUỐC HỘI"
	vbpl := namedDoc("vbpl", "11/2008/QH12", "Luật", "Còn hiệu lực")
	vbpl.IssuedOn, vbpl.Issuer = day("2008-06-03"), "Quốc hội"
	catalog := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: manual}, {Document: vbpl, KnowledgeID: "k-v", KnowledgeBaseID: "kb-1"}}}
	tool, _ := namedSearchTool(catalog, namedWholeKB)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"Luật 11/2008/QH12"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if note, ok := res.Data["legal_named_note"]; ok {
		t.Fatalf("a duplicate row of a held document must not be noted: %v", note)
	}

	// neither row held; a tenant's own upload carries the number
	both := &fakeLegalCatalog{named: []types.LegalNamedCopy{{Document: manual}, {Document: vbpl}}}
	kb := &probeKBService{number: "11/2008/QH12", mainRows: []*types.SearchResult{ownRow("k-own", "Điều 3")}}
	own := probeSearchTool(kb, both, map[string][]string{"k-own": {"QUỐC HỘI Số: 11/2008/QH12"}})
	res, err = own.Execute(context.Background(), json.RawMessage(`{"query":"Luật 11/2008/QH12"}`))
	if err != nil || !res.Success {
		t.Fatalf("execute: %+v %v", res, err)
	}
	if note, ok := res.Data["legal_named_note"]; ok {
		t.Fatalf("the own upload clears both rows of one document: %v", note)
	}

	// neither row held, nothing found: one line for the one document
	none, _ := namedSearchTool(both, namedWholeKB)
	res, _ = none.Execute(context.Background(), json.RawMessage(`{"query":"Luật 11/2008/QH12"}`))
	if note, _ := res.Data["legal_named_note"].(string); strings.Count(note, "chưa nằm trong phạm vi đang tra cứu") != 1 {
		t.Fatalf("note = %q, want one line", note)
	}
}

func TestSameLegalDocument(t *testing.T) {
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	row := func(src, typ, issuer string, on *time.Time) *types.LegalDocument {
		return &types.LegalDocument{ID: src + typ + issuer, Source: src, DocType: typ, Issuer: issuer, IssuedOn: on}
	}
	cases := []struct {
		name string
		a, b *types.LegalDocument
		want bool
	}{
		{"manual beside vbpl", row("manual", "Luật", "QUỐC HỘI", day("2008-06-03")), row("vbpl", "Luật", "Quốc hội", day("2008-06-03")), true},
		{"undated manual beside vbpl", row("manual", "Luật", "QUỐC HỘI", nil), row("vbpl", "Luật", "Quốc hội", day("1957-05-20")), true},
		{"undated VBHN of one source", row("vbpl", "Văn bản hợp nhất", "Bộ Tài chính", nil), row("vbpl", "Văn bản hợp nhất", "Bộ Tài chính", day("2019-01-01")), false},
		{"two provinces", row("vbpl", "Quyết định", "UBND Tỉnh A", day("2024-03-01")), row("vbpl", "Quyết định", "UBND Tỉnh B", day("2024-03-01")), false},
		{"other type", row("manual", "Luật", "Quốc hội", day("2007-08-04")), row("vbpl", "Nghị quyết", "Quốc hội", day("2007-08-04")), false},
		{"other day", row("vbpl", "Quyết định", "UBND Tỉnh A", day("2024-03-01")), row("tvpl", "Quyết định", "UBND Tỉnh A", day("2024-09-20")), false},
	}
	for _, c := range cases {
		if got := sameLegalDocument(c.a, c.b); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// a vague row read first does not gather two dated documents into one
	vague := row("manual", "Luật", "", nil)
	if n := distinctLegalDocuments([]*types.LegalDocument{vague,
		row("vbpl", "Luật", "Quốc hội", day("2001-01-01")), row("vbpl", "Luật", "Quốc hội", day("2005-05-05"))}); n != 2 {
		t.Fatalf("distinct = %d, want 2", n)
	}
}
