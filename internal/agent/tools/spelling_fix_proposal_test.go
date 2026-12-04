package tools

import (
	"bytes"
	"strings"
	"testing"
)

// p8Findings are findings on words of proposalP8 (paragraph 8 of
// testCongVan); only the mechanics matter, not which spelling is right.
func p8Findings() []SpellingFinding {
	return []SpellingFinding{
		{Paragraph: 8, Wrong: "triển khai", Correct: "triễn khai"},
		{Paragraph: 8, Wrong: "cải cách", Correct: "cải cáck"},
		{Paragraph: 8, Wrong: "Sở", Correct: "Sở"}, // a no-op finding is ignored
	}
}

func ptr(s string) *string { return &s }

func TestCoveredBySpellingFindings(t *testing.T) {
	fs := []SpellingFinding{
		{Paragraph: 8, Wrong: "triễn", Correct: "triển"},
		{Paragraph: 9, Wrong: "xữ", Correct: "xử"},
		{Paragraph: 9, Wrong: "hoàng thành", Correct: "hoàn thành"},
	}
	p8, p9 := 8, 9
	for _, c := range []struct {
		name  string
		edits []rewriteEdit
		want  bool
	}{
		{"word pair of its paragraph", []rewriteEdit{{Paragraph: &p8, Old: ptr("triễn khai"), New: ptr("triển khai")}}, true},
		{"two findings in one edit", []rewriteEdit{{Paragraph: &p9, Old: ptr("xữ lý và hoàng thành"), New: ptr("xử lý và hoàn thành")}}, true},
		{"no paragraph given: any finding", []rewriteEdit{{Old: ptr("xữ lý"), New: ptr("xử lý")}}, true},
		{"several edits", []rewriteEdit{
			{Paragraph: &p8, Old: ptr("triễn"), New: ptr("triển")},
			{Paragraph: &p9, Old: ptr("xữ"), New: ptr("xử")},
		}, true},
		{"finding of another paragraph", []rewriteEdit{{Paragraph: &p8, Old: ptr("xữ lý"), New: ptr("xử lý")}}, false},
		{"an extra change", []rewriteEdit{{Paragraph: &p8, Old: ptr("triễn khai ngay"), New: ptr("triển khai sớm")}}, false},
		{"one edit not covered", []rewriteEdit{
			{Paragraph: &p8, Old: ptr("triễn"), New: ptr("triển")},
			{Paragraph: &p9, Old: ptr("lý"), New: ptr("lí")},
		}, false},
		{"whole paragraph (no old)", []rewriteEdit{{Paragraph: &p8, New: ptr("triển khai")}}, false},
		{"unchanged", []rewriteEdit{{Paragraph: &p8, Old: ptr("triển"), New: ptr("triển")}}, false},
		{"one of two findings in the old text", []rewriteEdit{{Paragraph: &p9, Old: ptr("xữ lý và hoàng thành"), New: ptr("xử lý và hoàng thành")}}, true},
	} {
		if got := coveredBySpellingFindings(fs, c.edits); got != c.want {
			t.Errorf("%s: covered = %v, want %v", c.name, got, c.want)
		}
	}
	if coveredBySpellingFindings(nil, []rewriteEdit{{Old: ptr("a"), New: ptr("b")}}) {
		t.Error("no findings: nothing is covered")
	}
}

func TestSpellingEditCovered(t *testing.T) {
	ko := []SpellingFinding{{Paragraph: 1, Wrong: "ko", Correct: "không"}}
	for _, c := range []struct {
		name     string
		fs       []SpellingFinding
		old, new string
		want     bool
	}{
		{"one of two repeats", ko, "ko đi ko về", "không đi ko về", true},
		{"both repeats", ko, "ko đi ko về", "không đi không về", true},
		{"inside another word", ko, "kotlin", "khôngtlin", false},
		{"with a changed word too", ko, "ko đi ko về", "không đi chưa về", false},
		{"a deletion finding is not used", []SpellingFinding{{Wrong: "khai khai", Correct: ""}}, "triển khai khai", "triển", false},
		{"paragraph's own form (no-break space)", []SpellingFinding{{Wrong: "hoàng thành", Correct: "hoàn thành", raw: "hoàng thành"}},
			"đã hoàng thành", "đã hoàn thành", true},
		{"pairs do not chain", []SpellingFinding{{Wrong: "abc", Correct: "abd"}, {Wrong: "abd", Correct: "abe"}}, "x abc", "x abe", false},
	} {
		if got := spellingEditCovered(c.fs, c.old, c.new); got != c.want {
			t.Errorf("%s: covered = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestReportedSpellingKeepsOtherWindows(t *testing.T) {
	s := &spellFindingsStore{entries: map[string]spellFindingsEntry{}}
	s.record("sess", "doc", []int{0, 1, 2}, []SpellingFinding{{Paragraph: 1, Wrong: "a", Correct: "b"}})
	s.record("sess", "doc", []int{3, 4}, []SpellingFinding{{Paragraph: 4, Wrong: "c", Correct: "d"}})
	if got := s.get("sess", "doc"); len(got) != 2 {
		t.Fatalf("two windows: %+v", got)
	}
	// a new review of paragraphs 0-2 replaces their findings
	s.record("sess", "doc", []int{0, 1, 2}, nil)
	if got := s.get("sess", "doc"); len(got) != 1 || got[0].Paragraph != 4 {
		t.Fatalf("after re-review: %+v", got)
	}
	if s.get("sess", "other") != nil || s.get("other", "doc") != nil {
		t.Fatal("findings are per session and document")
	}
	s.record("", "doc", []int{0}, []SpellingFinding{{Paragraph: 0, Wrong: "x", Correct: "y"}})
	if s.get("", "doc") != nil {
		t.Fatal("no session: nothing recorded")
	}
}

func TestSpellingFixProposalWithoutSelection(t *testing.T) {
	ws := newFakeWorkspace(testCongVan(t, nd30Margins))
	before := append([]byte(nil), ws.content...)
	tool := NewRewriteParagraphsTool(ws, "s-spellfix")
	args := `{"edits":[{"paragraph":8,"old":"triển khai","new":"triễn khai"},{"paragraph":8,"old":"cải cách","new":"cải cáck"}],"mode":"apply"}`

	// nothing reported yet: the selection rule holds
	if res := runTool(t, tool, args); res.Success || !strings.Contains(res.Error, "chưa bôi đen") {
		t.Fatalf("without findings: %+v", res)
	}

	reportedSpelling.record("s-spellfix", "ws-1", []int{8}, p8Findings())
	t.Cleanup(func() { reportedSpelling.record("s-spellfix", "ws-1", []int{8}, nil) })
	res := runTool(t, tool, args)
	if !res.Success || res.Data["proposal"] != true || res.Data["spelling_fix"] != true || res.Data["selection_text"] != "" {
		t.Fatalf("result: %+v", res)
	}
	if len(ws.snapshots) != 0 || !bytes.Equal(before, ws.content) {
		t.Fatal("a proposal (even when apply was asked) takes no snapshot and changes nothing")
	}
	vs := proposalVariants(t, res)
	if len(vs) != 1 || vs[0].Label != spellingFixLabel || len(vs[0].Ops) != 2 {
		t.Fatalf("variants: %+v", vs)
	}
	// ops apply in order: the second anchors on the text after the first
	if o := vs[0].Ops[0]; o.Op != OpReplaceText || o.Anchor.Text != proposalP8 || *o.Old != "triển khai" || *o.New != "triễn khai" {
		t.Fatalf("op 0: %+v", o)
	}
	if o := vs[0].Ops[1]; o.Op != OpReplaceText || *o.Old != "cải cách" || *o.New != "cải cáck" {
		t.Fatalf("op 1: %+v", o)
	}
	if !strings.Contains(res.Output, "chưa áp dụng") || !strings.Contains(res.Output, "insert_paragraphs") {
		t.Fatalf("output: %s", res.Output)
	}

	// with no paragraph named the edit lands where match points: paragraph
	// 8's findings do not license the same change in paragraph 6
	elsewhere := `{"edits":[{"match":"V/v triển khai","old":"cải cách","new":"cải cáck"}]}`
	if res := runTool(t, tool, elsewhere); res.Success || !strings.Contains(res.Error, "đoạn [6] không có lỗi chính tả đã báo") {
		t.Fatalf("other paragraph: %+v", res)
	}

	// a rewrite beyond the findings still needs a selection
	other := `{"edits":[{"paragraph":8,"old":"triển khai công tác","new":"thực hiện"}]}`
	if res := runTool(t, tool, other); res.Success || !strings.Contains(res.Error, "chưa bôi đen") {
		t.Fatalf("beyond findings: %+v", res)
	}
}

func TestInsertParagraphsRefusesCopyOfNeighbour(t *testing.T) {
	ws := newFakeWorkspace(testCongVan(t, nd30Margins))
	fixed := strings.Replace(proposalP8, "triển khai", "triễn khai", 1) // a "corrected" copy
	res := runTool(t, NewInsertParagraphsTool(ws, "s"), `{"inserts":[
		{"after":8,"text":"`+fixed+`"},
		{"after":7,"text":"`+fixed+`"},
		{"after":10,"text":"Đề nghị các đơn vị nghiêm túc thực hiện."},
		{"after":9,"text":"Đề nghị các đơn vị báo cáo kết quả trước ngày 15 tháng 12 năm 2026."}]}`)
	if res.Data["planned"] != 2 || res.Data["failed"] != 2 {
		t.Fatalf("copies of paragraph 8 (after it and before it) are refused, new text is not: %+v", res)
	}
	if !strings.Contains(res.Output+res.Error, "gần như trùng đoạn [8]") {
		t.Fatalf("message: %s %s", res.Output, res.Error)
	}
}

func TestDuplicateNeighbour(t *testing.T) {
	texts := []string{"Nơi nhận:", "Sở Nội vụ đề nghị các đơn vị triễn khai công tác năm 2026.", "Kính gửi các phòng"}
	if d := duplicateNeighbour(texts, 1, "Sở Nội vụ đề nghị các đơn vị triển khai công tác năm 2026."); d != 1 {
		t.Fatalf("corrected copy after its paragraph: %d", d)
	}
	if d := duplicateNeighbour(texts, 0, "Sở Nội vụ đề nghị các đơn vị triển khai công tác năm 2026."); d != 1 {
		t.Fatalf("corrected copy before its paragraph: %d", d)
	}
	if d := duplicateNeighbour(texts, 1, "Đề nghị các đơn vị báo cáo kết quả trước ngày 30/12/2026."); d != -1 {
		t.Fatalf("new content: %d", d)
	}
	list := []string{"- Ông Nguyễn Văn A, Trưởng phòng Kế hoạch – Thành viên;"}
	if d := duplicateNeighbour(list, 0, "- Ông Nguyễn Văn B, Trưởng phòng Kế hoạch – Thành viên;"); d != -1 {
		t.Fatalf("a list item differing in a name is new content: %d", d)
	}
	if d := duplicateNeighbour(texts, 1, "Sở Nội vụ đề nghị các đơn vị triển khai công tác năm 2027."); d != -1 {
		t.Fatalf("a changed number is new content: %d", d)
	}
	if d := duplicateNeighbour(texts, -1, "Nơi nhận:"); d != -1 {
		t.Fatalf("a short line may repeat: %d", d)
	}
	if s := textSimilarity("abc", "abc"); s != 1 {
		t.Fatalf("same text: %v", s)
	}
	if s := textSimilarity("a much longer sentence here", "short"); s != 0 {
		t.Fatalf("length gap: %v", s)
	}
}
