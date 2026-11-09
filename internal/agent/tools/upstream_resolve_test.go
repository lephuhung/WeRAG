package tools

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
)

// refCatalog is an UpstreamReferenceCatalog over fixed reports, keyed by
// catalogue number key (prefix match like FindByNumberKey's fallback).
type refCatalog struct {
	mu         sync.Mutex
	reports    []*types.LegalStatusReport
	lookups    []string
	candidates []string
}

func (c *refCatalog) Lookup(_ context.Context, number, title string, _ int) ([]*types.LegalStatusReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lookups = append(c.lookups, number+"|"+title)
	key := vietnamese_legal.CatalogNumberKey(number)
	var out []*types.LegalStatusReport
	for _, r := range c.reports {
		k := vietnamese_legal.CatalogNumberKey(r.Document.DocumentNumber)
		if key != "" && (k == key || strings.HasPrefix(k, key+"/")) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (c *refCatalog) Candidates(_ context.Context, number, docType string, _ int) ([]*types.LegalDocument, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.candidates = append(c.candidates, number+"|"+docType)
	var out []*types.LegalDocument
	for _, r := range c.reports {
		d := r.Document
		if strings.HasPrefix(d.DocumentNumber, number+"/") && strings.EqualFold(d.DocType, docType) {
			out = append(out, d)
		}
	}
	return out, len(out), nil
}

func (c *refCatalog) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lookups) + len(c.candidates)
}

func refDay(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }

// heldReport is an upstream catalogue document the upstream holds as kID.
func heldReport(id, docType, number, title, status, kID string) *types.LegalStatusReport {
	return &types.LegalStatusReport{
		Document: &types.LegalDocument{ID: id, DocType: docType, DocumentNumber: number, Title: title,
			Status: status, Origin: types.LegalOriginUpstream, IssuedOn: refDay(number[strings.Index(number, "/")+1:][:4] + "-06-01")},
		UpstreamKnowledge: []types.LegalKnowledgeRef{{KnowledgeID: kID, KnowledgeBaseID: "tw-kb9",
			KnowledgeBaseName: "Luật", Title: title, Upstream: true}},
	}
}

func khieuNaiCatalog() *refCatalog {
	return &refCatalog{reports: []*types.LegalStatusReport{
		heldReport("L2011", "Luật", "02/2011/QH13", "Luật Khiếu nại", "Còn hiệu lực", "tw-k9"),
		heldReport("ND2023", "Nghị định", "53/2023/NĐ-CP", "Nghị định 53/2023/NĐ-CP về thanh tra", "Còn hiệu lực", "tw-k53"),
		// held locally too (doc-53): the local copy must win
		heldReport("ND2022", "Nghị định", "53/2022/NĐ-CP", "Nghị định 53/2022/NĐ-CP", "Còn hiệu lực", "tw-k5322"),
	}}
}

func sectionUpstreamResp(t *testing.T) *types.FederationDocumentResponse {
	resp := upstreamDocResponse(t)
	resp.Tool = ToolSearchDocumentSection
	return resp
}

// upstreamSectionFixture is newSectionFixture with an upstream and a
// catalogue; inScope is the turn's upstream flag.
func upstreamSectionFixture(t *testing.T, up *fakeUpstream, cat *refCatalog, inScope bool) *SearchDocumentSectionTool {
	tool, _ := newSectionFixture(t)
	tool.WithUpstream(up, inScope).WithLegalCatalog(cat, nil)
	tool.upstream.cache = newUpstreamDocCache(time.Minute, 8)
	return tool
}

func TestSectionByNumberReadsUpstreamCopy(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
	cat := khieuNaiCatalog()
	tool := upstreamSectionFixture(t, up, cat, true)
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 28","document_number":"Luật Khiếu nại 02/2011/QH13"}`))
	if err != nil || !res.Success {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(up.reads) != 1 || up.reads[0] != "k9" || up.readParams[0].Section != "Điều 28" {
		t.Fatalf("upstream reads %v %+v", up.reads, up.readParams)
	}
	st, _ := res.Data["upstream"].(map[string]interface{})
	if st["asked"] != true || st["ok"] != true || res.Data["origin"] != UpstreamOrigin ||
		res.Data["knowledge_id"] != "tw-k9" || res.Data["resolved_document_number"] != "02/2011/QH13" {
		t.Fatalf("data = %v", res.Data)
	}
	if !strings.HasPrefix(res.Output, `<resolved reference="Luật Khiếu nại 02/2011/QH13" document_number="02/2011/QH13" knowledge_id="tw-k9" source="Kho pháp luật trung ương" />`) ||
		!strings.Contains(res.Output, `chunk_id="tw-c9"`) {
		t.Fatalf("output = %s", res.Output)
	}
	t.Logf("model sees:\n%s", res.Output)
}

func TestSectionByNameReadsUpstreamCopy(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
	cat := khieuNaiCatalog()
	tool := upstreamSectionFixture(t, up, cat, true)
	var asked []string
	tool.resolver.names = func(_ context.Context, name string) (*types.LegalDocument, []*types.LegalDocument, error) {
		asked = append(asked, name)
		return cat.reports[0].Document, nil, nil
	}
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 28","document_number":"Điều 28 Luật Khiếu nại"}`))
	if err != nil || !res.Success || len(up.reads) != 1 || up.reads[0] != "k9" {
		t.Fatalf("res=%+v err=%v reads=%v", res, err, up.reads)
	}
	if len(asked) != 1 || asked[0] != "Luật Khiếu nại" {
		t.Fatalf("name resolver asked %q", asked)
	}
}

func TestSectionLocalCopyWinsOverUpstream(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
	cat := khieuNaiCatalog()
	tool := upstreamSectionFixture(t, up, cat, true)
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 17","document_number":"53/2022/NĐ-CP"}`))
	if err != nil || !res.Success || res.Data["knowledge_id"] != "doc-53" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(up.reads) != 0 || cat.calls() != 0 {
		t.Fatalf("a local hit asked the catalogue (%d) or the upstream (%v)", cat.calls(), up.reads)
	}
	if _, ok := res.Data["upstream"]; ok {
		t.Fatalf("local read carries upstream status: %v", res.Data)
	}
}

func TestSectionAmbiguousNumberListsUpstreamCandidates(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
	cat := khieuNaiCatalog()
	tool := upstreamSectionFixture(t, up, cat, true)
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 17","document_number":"Nghị định 53"}`))
	if err != nil || !res.Success || res.Data["ambiguous"] != true {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	rows, _ := res.Data["documents"].([]map[string]interface{})
	// two local decrees + 53/2023 of the upstream; 53/2022 is the local doc-53
	if len(rows) != 3 || rows[2]["knowledge_id"] != "tw-k53" || rows[2]["origin"] != UpstreamOrigin {
		t.Fatalf("rows = %+v", rows)
	}
	if !strings.Contains(res.Output, `<document knowledge_id="tw-k53" title="Nghị định 53/2023/NĐ-CP về thanh tra" document_number="53/2023/NĐ-CP" status="Còn hiệu lực" issued_on="2023-06-01" source="Kho pháp luật trung ương" />`) ||
		!strings.Contains(res.Output, upstreamCandidatesHint) || len(up.reads) != 0 {
		t.Fatalf("output = %s reads=%v", res.Output, up.reads)
	}
	t.Logf("model sees:\n%s", res.Output)

	// only upstream documents fit: they are the candidates
	cat.reports = append(cat.reports,
		heldReport("L2011b", "Luật", "02/2011/QH13-X", "Luật Khiếu nại (bản khác)", "Còn hiệu lực", "tw-k10"))
	res, err = tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 28","document_number":"02/2011"}`))
	if err != nil || !res.Success || res.Data["ambiguous"] != true {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if rows, _ = res.Data["documents"].([]map[string]interface{}); len(rows) != 2 || len(up.reads) != 0 {
		t.Fatalf("rows = %+v reads=%v", rows, up.reads)
	}
	// validity breaks the tie
	cat.reports[len(cat.reports)-1].Document.Status = "Hết hiệu lực toàn bộ"
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"section":"Điều 28","document_number":"02/2011"}`))
	if !res.Success || len(up.reads) != 1 || up.reads[0] != "k9" {
		t.Fatalf("in-force copy not chosen: res=%+v reads=%v", res, up.reads)
	}
}

func TestSectionByNumberUpstreamDown(t *testing.T) {
	up := &fakeUpstream{enabled: true, readErr: types.ErrFederationUpstreamUnavailable}
	tool := upstreamSectionFixture(t, up, khieuNaiCatalog(), true)
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 28","document_number":"02/2011/QH13"}`))
	if err != nil || res.Success {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	st, _ := res.Data["upstream"].(map[string]interface{})
	if !strings.HasPrefix(res.Error, upstreamReadUnavailable) || res.Data["upstream_unavailable"] != true ||
		st["asked"] != true || st["ok"] != false || res.Data["knowledge_id"] != "tw-k9" {
		t.Fatalf("res = %+v", res)
	}
	t.Logf("error the model sees: %s", res.Error)
}

func TestSectionNumberWithoutUpstreamCopy(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
	cat := khieuNaiCatalog()
	cat.reports[0].UpstreamKnowledge = nil
	tool := upstreamSectionFixture(t, up, cat, true)
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"section":"Điều 28","document_number":"02/2011/QH13"}`))
	if err == nil || res.Success || len(up.reads) != 0 ||
		res.Error != `no document in scope matches document_number "02/2011/QH13".`+upstreamNotHeldNote(true) {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	t.Logf("error the model sees: %s", res.Error)
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"section":"Điều 28","document_number":"99/2099/QH99"}`))
	if res.Error != `no document in scope matches document_number "99/2099/QH99".`+upstreamNotHeldNote(false) {
		t.Fatalf("error = %s", res.Error)
	}
	t.Logf("error the model sees: %s", res.Error)
}

func TestSectionWithoutLocalBasesReadsUpstream(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
	tool := NewSearchDocumentSectionTool(&readDocKnowledgeService{}, &readDocChunkService{repo: &readDocChunkRepo{}}, nil).
		WithUpstream(up, true).WithLegalCatalog(khieuNaiCatalog(), nil)
	tool.upstream.cache = newUpstreamDocCache(time.Minute, 8)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"section":"Điều 28","document_number":"02/2011/QH13"}`))
	if err != nil || !res.Success || len(up.reads) != 1 {
		t.Fatalf("res=%+v err=%v reads=%v", res, err, up.reads)
	}
	// without a number the old error stands
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"section":"Điều 28"}`))
	if err == nil || res.Error != "no knowledge base in scope" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// Out of upstream scope (or with no catalogue) the tool answers exactly as
// before: same output, same error, the catalogue never asked.
func TestSectionOutOfUpstreamScopeUnchanged(t *testing.T) {
	plain, _ := newSectionFixture(t)
	for _, inScope := range []bool{false, true} {
		up := &fakeUpstream{enabled: true, readResp: sectionUpstreamResp(t)}
		cat := &refCatalog{}
		if !inScope {
			cat = khieuNaiCatalog()
		}
		tool := upstreamSectionFixture(t, up, cat, inScope)
		for _, args := range []string{
			`{"section":"Điều 28","document_number":"02/2011/QH13"}`,
			`{"section":"Điều 17","document_number":"Nghị định 53"}`,
			`{"section":"Điều 17","document_number":"Thông tư 53"}`,
			`{"section":"Điều 17","document_number":"53/2022/NĐ-CP"}`,
		} {
			want, werr := plain.Execute(context.Background(), json.RawMessage(args))
			got, gerr := tool.Execute(context.Background(), json.RawMessage(args))
			if inScope && strings.Contains(args, "02/2011") {
				continue // in scope a missing number gets the catalogue note (tested above)
			}
			if inScope && strings.Contains(args, "Thông tư 53") {
				continue
			}
			if want.Success != got.Success || want.Output != got.Output || want.Error != got.Error ||
				(werr == nil) != (gerr == nil) {
				t.Fatalf("inScope=%v %s:\nwant %+v\ngot  %+v", inScope, args, want, got)
			}
		}
		if len(up.reads) != 0 {
			t.Fatalf("inScope=%v: upstream read %v", inScope, up.reads)
		}
		if !inScope && cat.calls() != 0 {
			t.Fatalf("catalogue asked out of scope: %v %v", cat.lookups, cat.candidates)
		}
	}
	// the tool descriptions never depend on the scope
	a := NewSearchDocumentSectionTool(nil, nil, nil)
	b := NewSearchDocumentSectionTool(nil, nil, nil).WithUpstream(&fakeUpstream{enabled: true}, true).
		WithLegalCatalog(khieuNaiCatalog(), nil)
	r1 := NewReadDocumentTool(nil, nil, nil)
	r2 := NewReadDocumentTool(nil, nil, nil).WithUpstream(&fakeUpstream{enabled: true}, true).
		WithLegalCatalog(khieuNaiCatalog(), nil)
	l1 := NewListDocumentsTool(nil, nil)
	l2 := NewListDocumentsTool(nil, nil).WithUpstreamHint(true)
	if a.Description() != b.Description() || string(a.Parameters()) != string(b.Parameters()) ||
		r1.Description() != r2.Description() || string(r1.Parameters()) != string(r2.Parameters()) ||
		l1.Description() != l2.Description() || string(l1.Parameters()) != string(l2.Parameters()) {
		t.Fatal("a tool definition changed with the upstream scope")
	}
}

func TestReadDocumentByNumberReadsUpstreamCopy(t *testing.T) {
	up := &fakeUpstream{enabled: true, readResp: upstreamDocResponse(t)}
	newTool := func(inScope bool) *ReadDocumentTool {
		tool := NewReadDocumentTool(&readDocKnowledgeService{}, &readDocChunkService{repo: &readDocChunkRepo{}}, nil).
			WithUpstream(up, inScope).WithLegalCatalog(khieuNaiCatalog(), nil)
		tool.upstream.cache = newUpstreamDocCache(time.Minute, 8)
		return tool
	}
	res, err := newTool(true).Execute(context.Background(),
		json.RawMessage(`{"id":"02/2011/QH13","query":"khiếu nại lần hai"}`))
	if err != nil || !res.Success || len(up.reads) != 1 || up.reads[0] != "k9" ||
		up.readParams[0].Query != "khiếu nại lần hai" || res.Data["knowledge_id"] != "tw-k9" {
		t.Fatalf("res=%+v err=%v reads=%v", res, err, up.reads)
	}
	// a handle is never taken for a reference; out of scope nothing changes
	for _, tc := range []struct {
		id      string
		inScope bool
	}{{"d12", true}, {"02/2011/QH13", false}} {
		res, err = newTool(tc.inScope).Execute(context.Background(), json.RawMessage(`{"id":"`+tc.id+`"}`))
		want := "id " + tc.id + " is neither a document (dN) nor a chunk (cN) in the current scope"
		if err == nil || res.Success || res.Error != want || len(up.reads) != 1 {
			t.Fatalf("%s: res=%+v err=%v", tc.id, res, err)
		}
	}
	// a name with no copy anywhere: the local error plus the catalogue note
	res, _ = newTool(true).Execute(context.Background(), json.RawMessage(`{"id":"Luật Không Có"}`))
	if res.Error != `id Luật Không Có is neither a document (dN) nor a chunk (cN) in the current scope.`+upstreamNotHeldNote(false) {
		t.Fatalf("error = %s", res.Error)
	}
}

func TestListDocumentsPointsAtUpstreamWhenInScope(t *testing.T) {
	plain := newListDocumentsFixture()
	hinted := newListDocumentsFixture().WithUpstreamHint(true)
	args := json.RawMessage(`{"knowledge_base_id":"kb-1","keyword":"không có"}`)
	want, _ := plain.Execute(context.Background(), args)
	got, _ := hinted.Execute(context.Background(), args)
	if got.Output != want.Output+"\n"+listDocumentsUpstreamHint || got.Data["upstream_hint"] != listDocumentsUpstreamHint {
		t.Fatalf("output = %s", got.Output)
	}
	if _, ok := want.Data["upstream_hint"]; ok || strings.Contains(want.Output, UpstreamOriginLabel) {
		t.Fatalf("hint out of scope: %s", want.Output)
	}
	t.Logf("model sees:\n%s", got.Output)
}

func TestUpstreamWaitLimitFollowsTimeout(t *testing.T) {
	if got := upstreamWaitLimit(context.Background(), &fakeUpstream{}); got != upstreamWaitCap {
		t.Fatalf("no timeout reported: %v", got)
	}
	for _, tc := range []struct{ timeout, want time.Duration }{
		{10 * time.Second, upstreamWaitCap},
		{30 * time.Second, 32 * time.Second},
		{60 * time.Second, 62 * time.Second},
	} {
		up := &timeoutUpstream{fakeUpstream: &fakeUpstream{}, timeout: tc.timeout}
		if got := upstreamWaitLimit(context.Background(), up); got != tc.want {
			t.Fatalf("timeout %v: wait %v, want %v", tc.timeout, got, tc.want)
		}
		if call := StartUpstreamSearch(context.Background(), up, "q", "", 1); call.limit != tc.want {
			t.Fatalf("call limit %v", call.limit)
		}
	}
}

type timeoutUpstream struct {
	*fakeUpstream
	timeout time.Duration
}

func (u *timeoutUpstream) CallTimeout(context.Context) time.Duration { return u.timeout }
