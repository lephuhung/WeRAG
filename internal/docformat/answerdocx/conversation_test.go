package answerdocx

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The plain fallback (too long, or out of time) drops the envelopes too.
func TestPlainFallbackDropsEnvelopes(t *testing.T) {
	md := `Trả lời <kb doc="Nghị định 30" chunk_id="c1"/> và <web url="https://x.vn" title="X"/>.` +
		"\n\nA<people_lookup>{}</people_lookup>B\n\n<think>nháp"
	check := func(name string, texts []string) {
		t.Helper()
		all := strings.Join(texts, "|")
		for _, bad := range []string{"<kb", "<web", "people_lookup", "<think>", "nháp"} {
			if strings.Contains(all, bad) {
				t.Errorf("%s keeps %q: %s", name, bad, all)
			}
		}
		if !strings.Contains(all, "Trả lời") || !strings.Contains(all, "AB") {
			t.Errorf("%s lost the answer: %s", name, all)
		}
	}
	var texts []string
	for _, v := range view(PlainBlocks(md)) {
		texts = append(texts, v.text)
	}
	check("PlainBlocks", texts)

	// contentBlocks past its budget
	blocks, err := contentBlocks(context.Background(), md, -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	texts = nil
	for _, v := range view(blocks) {
		texts = append(texts, v.text)
	}
	check("contentBlocks timeout", texts)
}

func TestConversationFileNameDropsBidi(t *testing.T) {
	got := ConversationFileName("Hồ sơ ‮xcod.exe‬ ⁦x⁩", ".docx")
	if strings.ContainsAny(got, "‪‫‬‭‮⁦⁧⁨⁩") {
		t.Errorf("bidi controls kept: %q", got)
	}
	if got != "Cuộc trò chuyện - Hồ sơ xcod.exe x.docx" {
		t.Errorf("name = %q", got)
	}
}

func TestConversationMarkdownHeadingOneLine(t *testing.T) {
	md := string(BuildConversationMarkdown(ConversationInput{Title: "T", Turns: []Turn{
		{Speaker: "Trợ lý\n# chèn\tthêm", Content: "Trả lời"},
	}}))
	if !strings.Contains(md, "### Trợ lý # chèn thêm\n") {
		t.Errorf("speaker heading not one line:\n%s", md)
	}
}
