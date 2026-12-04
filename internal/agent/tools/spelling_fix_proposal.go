package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/types"
)

// Fixing the spelling mistakes check_spelling reported ("sửa các lỗi chính
// tả đó") needs no highlighted passage: the findings already name each
// wrong → right pair. rewrite_paragraphs turns such a call into a proposal
// (nothing changes until the user presses "Thay vào văn bản") when every
// edit only applies reported findings; any other rewrite still needs a
// selection. Without this path the model worked around the selection rule
// with insert_paragraphs, adding corrected copies next to the wrong
// paragraphs (seen on Qwen4, 2026-12-04).

// spellFindingsTTL keeps a document's reported findings as long as a
// format result.
const spellFindingsTTL = formatCheckCacheTTL

// spellFindingsMax bounds the store; past it the oldest half is dropped.
const spellFindingsMax = 512

type spellFindingsEntry struct {
	findings []SpellingFinding
	at       time.Time
}

// spellFindingsStore holds the findings last reported per session and
// document. It is process-local: after a restart the model is told to
// review the spelling again.
type spellFindingsStore struct {
	mu      sync.Mutex
	entries map[string]spellFindingsEntry
}

var reportedSpelling = &spellFindingsStore{entries: map[string]spellFindingsEntry{}}

func spellFindingsKey(sessionID, documentID string) string {
	return sessionID + "|" + documentID
}

// record keeps findings for the reviewed paragraphs, replacing what an
// earlier review reported for those paragraphs (a window of a long
// document keeps the other windows' findings).
func (s *spellFindingsStore) record(sessionID, documentID string, reviewed []int, findings []SpellingFinding) {
	if sessionID == "" || documentID == "" {
		return
	}
	key := spellFindingsKey(sessionID, documentID)
	inReview := make(map[int]bool, len(reviewed))
	for _, p := range reviewed {
		inReview[p] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []SpellingFinding
	if e, ok := s.entries[key]; ok && time.Since(e.at) < spellFindingsTTL {
		for _, f := range e.findings {
			if !inReview[f.Paragraph] {
				kept = append(kept, f)
			}
		}
	}
	kept = append(kept, findings...)
	if len(s.entries) >= spellFindingsMax {
		s.evictOldestHalf()
	}
	s.entries[key] = spellFindingsEntry{findings: kept, at: time.Now()}
}

func (s *spellFindingsStore) evictOldestHalf() {
	keys := make([]string, 0, len(s.entries))
	for k := range s.entries {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return s.entries[keys[i]].at.Before(s.entries[keys[j]].at) })
	for _, k := range keys[:len(keys)/2] {
		delete(s.entries, k)
	}
}

func (s *spellFindingsStore) get(sessionID, documentID string) []SpellingFinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[spellFindingsKey(sessionID, documentID)]
	if !ok || time.Since(e.at) >= spellFindingsTTL {
		return nil
	}
	return e.findings
}

// coveredBySpellingFindings reports whether every edit only corrects
// reported findings (see spellingEditCovered): those of its paragraph, or
// of any paragraph when the edit names none — proposeSpellingFixes checks
// again once each edit's paragraph is resolved.
func coveredBySpellingFindings(findings []SpellingFinding, edits []rewriteEdit) bool {
	if len(findings) == 0 || len(edits) == 0 {
		return false
	}
	for _, e := range edits {
		if e.Old == nil || e.New == nil {
			return false
		}
		fs := findings
		if e.Paragraph != nil {
			fs = spellFindingsOf(findings, *e.Paragraph)
		}
		if !spellingEditCovered(fs, *e.Old, *e.New) {
			return false
		}
	}
	return true
}

// spellFindingsOf keeps the findings of paragraph p.
func spellFindingsOf(findings []SpellingFinding, p int) []SpellingFinding {
	var out []SpellingFinding
	for _, f := range findings {
		if f.Paragraph == p {
			out = append(out, f)
		}
	}
	return out
}

// spellingEditCovered reports whether new is old with one or more reported
// mistakes corrected and nothing else changed: any of a finding's
// occurrences (its wrong text or the paragraph's own form of it, as a whole
// word) may be replaced by its correction, so a partial fix or one of two
// repeats is fine. A finding without a correction (a deletion) is not used.
func spellingEditCovered(findings []SpellingFinding, old, new string) bool {
	o, n := []rune(anchorText(old)), []rune(anchorText(new))
	if string(o) == string(n) {
		return false
	}
	type pair struct{ wrong, correct []rune }
	var pairs []pair
	for _, f := range findings {
		c := anchorText(f.Correct)
		if c == "" {
			continue
		}
		for _, w := range []string{f.Wrong, f.raw} {
			if w = anchorText(w); w != "" && w != c {
				pairs = append(pairs, pair{[]rune(w), []rune(c)})
			}
		}
	}
	if len(pairs) == 0 {
		return false
	}
	// walk old and new together; old != new, so a match used a correction
	memo := map[[2]int]bool{}
	var walk func(i, j int) bool
	walk = func(i, j int) bool {
		if i == len(o) {
			return j == len(n)
		}
		key := [2]int{i, j}
		if v, ok := memo[key]; ok {
			return v
		}
		ok := false
		for _, p := range pairs {
			end := i + len(p.wrong)
			if runesAt(o, i, p.wrong) && runesAt(n, j, p.correct) && outsideWord(o, i-1) && outsideWord(o, end) &&
				walk(end, j+len(p.correct)) {
				ok = true
				break
			}
		}
		if !ok && j < len(n) && o[i] == n[j] {
			ok = walk(i+1, j+1)
		}
		memo[key] = ok
		return ok
	}
	return walk(0, 0)
}

func runesAt(s []rune, i int, sub []rune) bool {
	if i+len(sub) > len(s) {
		return false
	}
	for k, r := range sub {
		if s[i+k] != r {
			return false
		}
	}
	return true
}

// outsideWord reports whether position i of s is outside a word (or s).
func outsideWord(s []rune, i int) bool {
	return i < 0 || i >= len(s) || !(unicode.IsLetter(s[i]) || unicode.IsDigit(s[i]) || unicode.IsMark(s[i]))
}

// spellingFixLabel names the one version of a spelling-fix proposal.
const spellingFixLabel = "Sửa lỗi chính tả"

// spellingFixNote ends the Output of a spelling-fix proposal.
const spellingFixNote = "Văn bản CHƯA thay đổi. Người dùng bấm nút “Thay vào văn bản” dưới câu trả lời để sửa các lỗi trên; " +
	"hãy nói ngắn là đã chuẩn bị bản sửa các lỗi chính tả và mời họ bấm nút — không nói là đã sửa. " +
	"KHÔNG dùng insert_paragraphs để chép lại đoạn đã sửa."

// proposeSpellingFixes plans a proposal that corrects reported spelling
// mistakes outside any selection; it takes no snapshot and changes nothing.
func (t *RewriteParagraphsTool) proposeSpellingFixes(ctx context.Context, in rewriteParagraphsInput,
	target *types.DocumentWorkspace, findings []SpellingFinding,
) (*types.ToolResult, error) {
	content, ws, err := readListedDocument(ctx, t.workspace, t.sessionID, target)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	in.Variants, in.Labels = nil, []string{spellingFixLabel}
	versions := []string{*in.Edits[0].New}
	variants, changes, planned, failed, err := planProposal(content, in, versions, nil)
	if err != nil {
		return &types.ToolResult{Success: false, Error: "không đọc được tài liệu: " + err.Error()}, nil
	}
	if hasStaleMiss(changes) && !ws.IsWordAddin() {
		if fresh, fws, _, serr := snapshotDocument(ctx, t.workspace, t.sessionID, target.ID, "đề xuất sửa chính tả"); serr == nil {
			if v, c, p, f, perr := planProposal(fresh, in, versions, nil); perr == nil {
				variants, changes, planned, failed, ws = v, c, p, f, fws
			}
		}
	}

	// the paragraph each edit landed in must have reported those mistakes
	for _, ch := range changes {
		if ch.Status == "planned" && !spellingEditCovered(spellFindingsOf(findings, ch.Paragraph), ch.Old, ch.New) {
			return &types.ToolResult{Success: false, Error: fmt.Sprintf(
				"Không đề xuất: đoạn [%d] không có lỗi chính tả đã báo khớp “%s” → “%s”. %s",
				ch.Paragraph, clipRunes(ch.Old, 80), clipRunes(ch.New, 80), errRewriteNeedsSelection)}, nil
		}
	}

	var out strings.Builder
	if len(variants) > 0 {
		fmt.Fprintf(&out, "Đề xuất sửa %d lỗi chính tả trong %s (chưa áp dụng):\n", planned, ws.FileName)
	} else {
		fmt.Fprintf(&out, "Không có thay đổi nào cho %s; tài liệu giữ nguyên.\n", ws.FileName)
	}
	for _, ch := range changes {
		if ch.Status == "planned" {
			fmt.Fprintf(&out, "- Đoạn [%d]: “%s” → “%s”\n", ch.Paragraph, clipRunes(ch.Old, 120), clipRunes(ch.New, 120))
		} else {
			writeRewriteSkip(&out, ch)
		}
	}
	switch {
	case len(variants) > 0:
		out.WriteString("\n" + spellingFixNote + "\n")
	case failed > 0:
		out.WriteString("\n" + rewriteNoProposalNote + "\n")
	}
	if variants == nil {
		variants = []rewriteVariant{}
	}
	data := map[string]interface{}{
		"proposal":       true,
		"spelling_fix":   true,
		"ops_batch_id":   uuid.NewString(),
		"document_id":    ws.ID,
		"document":       DocumentLabel(ws),
		"file_name":      ws.FileName,
		"selection_text": "",
		"variants":       variants,
		"planned":        planned,
		"failed":         failed,
		"changes":        changes,
	}
	if len(variants) == 0 && failed > 0 {
		return &types.ToolResult{Success: false, Error: out.String(), Data: data}, nil
	}
	return &types.ToolResult{Success: true, Output: out.String(), Data: data}, nil
}

// insertDuplicateRatio is the similarity from which an inserted paragraph
// counts as a copy of a neighbouring one (a disguised rewrite).
const insertDuplicateRatio = 0.85

// insertDuplicateMinRunes: shorter lines (a heading, "Nơi nhận:") may
// legitimately repeat their neighbour.
const insertDuplicateMinRunes = 25

// duplicateNeighbour returns the index of the paragraph next to the insert
// point (the anchor or the one after it) that line nearly repeats with only
// spelling-level changes (see spellingVariant), or -1. A list item that
// differs in a name or a number ("Ông Nguyễn Văn B …" after "… Văn A …")
// is new content.
func duplicateNeighbour(texts []string, anchor int, line string) int {
	l := anchorText(line)
	if len([]rune(l)) < insertDuplicateMinRunes {
		return -1
	}
	for _, i := range []int{anchor, anchor + 1} {
		if i < 0 || i >= len(texts) {
			continue
		}
		t := anchorText(texts[i])
		if textSimilarity(l, t) >= insertDuplicateRatio && spellingVariant(l, t) {
			return i
		}
	}
	return -1
}

// spellingVariant reports whether a and b have the same words but for
// spelling fixes: each differing pair differs only in diacritics or case,
// or by one letter in a word of three or more letters without digits.
func spellingVariant(a, b string) bool {
	wa, wb := strings.Fields(a), strings.Fields(b)
	if len(wa) != len(wb) {
		return false
	}
	for k := range wa {
		x, y := wa[k], wb[k]
		if x == y || foldSearch(x) == foldSearch(y) {
			continue
		}
		rx, ry := []rune(x), []rune(y)
		if len(rx) < 3 || len(ry) < 3 || strings.ContainsAny(x+y, "0123456789") || editDistance(rx, ry) > 1 {
			return false
		}
	}
	return true
}

// textSimilarity is 1 - edit distance / longer length, over runes.
func textSimilarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 && len(rb) == 0 {
		return 1
	}
	longer := max(len(ra), len(rb))
	// a length gap alone rules out a near copy
	if float64(min(len(ra), len(rb)))/float64(longer) < insertDuplicateRatio {
		return 0
	}
	return 1 - float64(editDistance(ra, rb))/float64(longer)
}

// editDistance is the Levenshtein distance of a and b.
func editDistance(ra, rb []rune) int {
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// errInsertDuplicate refuses an insert that copies a neighbouring paragraph.
func errInsertDuplicate(p int) string {
	return fmt.Sprintf("không chèn: đoạn này gần như trùng đoạn [%d] có sẵn — đây là bản sửa của đoạn đó, không phải nội dung mới. "+
		"insert_paragraphs chỉ thêm nội dung mới; sửa chữ trong đoạn có sẵn dùng rewrite_paragraphs "+
		"(lỗi chính tả check_spelling đã báo thì gọi với đúng các cặp sai → đúng, không cần bôi đen; việc viết lại khác cần người dùng bôi đen đoạn đó)", p)
}
