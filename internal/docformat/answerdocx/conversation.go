package answerdocx

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/docformat/docxwrite"
)

// UserSpeaker labels the caller's turns of an exported conversation.
const UserSpeaker = "Bạn"

// DefaultAssistantSpeaker labels an answer whose agent has no name.
const DefaultAssistantSpeaker = "WeRAG"

// ConversationBudget bounds the Markdown conversion of a whole
// conversation; past it the remaining answers are written as plain
// paragraphs (the per-answer budget, ConvertBudget, still applies).
const ConversationBudget = 20 * time.Second

// Turn is one message of an exported conversation.
type Turn struct {
	// User is a turn of the person (plain text); otherwise an answer
	// (Markdown).
	User bool
	// Speaker names who wrote it ("Bạn", the agent's name).
	Speaker string
	// At is the message's time, already formatted ("14h05 - 16/10/2026").
	At      string
	Content string
	// Note replaces an empty answer (a failed or unfinished turn).
	Note       string
	References []Reference
}

// ConversationInput is what BuildConversation writes.
type ConversationInput struct {
	Title string
	// ExportedAt / StartedAt are already formatted.
	ExportedAt string
	StartedAt  string
	Turns      []Turn
	// Notice is written under the header (e.g. "only the first 2000
	// messages"), "" for none.
	Notice string
}

// BuildConversation writes a whole conversation: the title, when it began
// and was exported, then each turn under its speaker and time, an answer's
// Markdown rendered like Build and its sources after it. It returns ctx's
// error when ctx ends.
func BuildConversation(ctx context.Context, in ConversationInput) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	title := strings.Join(strings.Fields(in.Title), " ")
	if title == "" {
		title = "Cuộc trò chuyện"
	}
	blocks := []docxwrite.Block{
		docxwrite.Paragraph{Style: docxwrite.StyleHeading1, Align: "left", Runs: []docxwrite.Run{{Text: title}}},
	}
	var meta []string
	if in.StartedAt != "" {
		meta = append(meta, "Bắt đầu: "+in.StartedAt)
	}
	if in.ExportedAt != "" {
		meta = append(meta, "Xuất lúc: "+in.ExportedAt)
	}
	meta = append(meta, "Xuất từ WeRAG")
	blocks = append(blocks, docxwrite.Paragraph{Style: docxwrite.StyleMeta, Runs: []docxwrite.Run{{Text: strings.Join(meta, " · "), Italic: true}}})
	if n := strings.TrimSpace(in.Notice); n != "" {
		blocks = append(blocks, docxwrite.Paragraph{Style: docxwrite.StyleMeta, Runs: []docxwrite.Run{{Text: n, Italic: true, Color: metaGrey}}})
	}
	blocks = append(blocks, docxwrite.Paragraph{Style: docxwrite.StyleRule})

	deadline := time.Now().Add(ConversationBudget)
	// every answer numbers its lists from 1: shift each answer's keys past
	// the previous ones so no list continues another's count
	listBase := 0
	for i, t := range in.Turns {
		if i > 0 && i%50 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		speaker := speakerOf(t)
		head := []docxwrite.Run{{Text: speaker, Bold: true}}
		if t.At != "" {
			head = append(head, docxwrite.Run{Text: " · " + t.At, Color: metaGrey})
		}
		blocks = append(blocks, docxwrite.Paragraph{Style: docxwrite.StyleHeading3, Align: "left", Runs: head})

		if t.User {
			blocks = append(blocks, leftAlignBreaks(userBlocks(t.Content))...)
			continue
		}
		var content []docxwrite.Block
		if strings.TrimSpace(t.Content) != "" {
			budget := time.Until(deadline)
			if budget > ConvertBudget {
				budget = ConvertBudget
			}
			if budget <= 0 {
				content = PlainBlocks(t.Content)
			} else {
				var err error
				if content, err = contentBlocks(ctx, t.Content, budget); err != nil {
					return nil, err
				}
			}
		}
		if len(content) == 0 && strings.TrimSpace(t.Note) != "" {
			content = []docxwrite.Block{docxwrite.Paragraph{Runs: []docxwrite.Run{{Text: t.Note, Italic: true, Color: metaGrey}}}}
		}
		maxKey := 0
		content = shiftListKeys(content, listBase, &maxKey)
		listBase += maxKey
		blocks = append(blocks, leftAlignBreaks(content)...)
		if refs := referenceParagraphs(t.References); len(refs) > 0 {
			listBase++
			for j, r := range refs {
				p := r.(docxwrite.Paragraph)
				item := *p.List
				item.List = listBase
				p.List = &item
				refs[j] = p
			}
			blocks = append(blocks, docxwrite.Paragraph{Align: "left",
				Runs: []docxwrite.Run{{Text: ReferencesHeading + ":", Bold: true, Color: metaGrey}}})
			blocks = append(blocks, refs...)
		}
	}
	return docxwrite.Build(docxwrite.Document{Title: title, Blocks: blocks})
}

// speakerOf is the turn's speaker on one line (a name is a heading: a
// newline in it would start a Markdown block of its own).
func speakerOf(t Turn) string {
	if speaker := strings.Join(strings.Fields(t.Speaker), " "); speaker != "" {
		return speaker
	}
	if t.User {
		return UserSpeaker
	}
	return DefaultAssistantSpeaker
}

// isBidiControl reports the embedding / override / isolate controls
// (U+202A–U+202E, U+2066–U+2069) that make "…exe.docx" display as
// "…xcod.exe".
func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// userBlocks writes a question as typed: one paragraph per paragraph of
// the text, line breaks kept, no Markdown.
func userBlocks(text string) []docxwrite.Block {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	var out []docxwrite.Block
	for _, para := range strings.Split(text, "\n\n") {
		para = strings.Trim(para, "\n")
		if strings.TrimSpace(para) == "" {
			continue
		}
		out = append(out, docxwrite.Paragraph{Runs: []docxwrite.Run{{Text: para}}})
	}
	return out
}

// shiftListKeys adds base to the ordered-list keys of blocks (paragraphs
// and table cells) and reports the largest key seen in max.
func shiftListKeys(blocks []docxwrite.Block, base int, max *int) []docxwrite.Block {
	shift := func(p docxwrite.Paragraph) docxwrite.Paragraph {
		for _, l := range []**docxwrite.ListItem{&p.List, &p.Continues} {
			if *l == nil {
				continue
			}
			item := **l
			if item.List > *max {
				*max = item.List
			}
			if item.List > 0 {
				item.List += base
			}
			*l = &item
		}
		return p
	}
	for i, b := range blocks {
		switch v := b.(type) {
		case docxwrite.Paragraph:
			blocks[i] = shift(v)
		case docxwrite.Table:
			rows := make([][]docxwrite.TableCell, len(v.Rows))
			for r, row := range v.Rows {
				rows[r] = make([]docxwrite.TableCell, len(row))
				for c, cell := range row {
					ps := make([]docxwrite.Paragraph, len(cell.Paragraphs))
					for k, p := range cell.Paragraphs {
						ps[k] = shift(p)
					}
					rows[r][c] = docxwrite.TableCell{Paragraphs: ps}
				}
			}
			v.Rows = rows
			blocks[i] = v
		}
	}
	return blocks
}

// conversationNameMaxRunes bounds the title part of the file name.
const conversationNameMaxRunes = 60

// ConversationFileName is the download name: "Cuộc trò chuyện - <title>"
// with ext (".docx", ".md"), cut and cleaned like FileName.
func ConversationFileName(title, ext string) string {
	q := strings.Map(func(r rune) rune {
		switch {
		case isBidiControl(r):
			return -1
		case r < 0x20 || r == 0x7f:
			return ' '
		case strings.ContainsRune(`\/:*?"<>|`, r):
			return ' '
		}
		return r
	}, title)
	q = strings.Join(strings.Fields(q), " ")
	if utf8.RuneCountInString(q) > conversationNameMaxRunes {
		cut := []rune(q)[:conversationNameMaxRunes]
		for i := len(cut) - 1; i > conversationNameMaxRunes/2; i-- {
			if cut[i] == ' ' {
				cut = cut[:i]
				break
			}
		}
		q = string(cut)
	}
	q = strings.TrimRight(q, " .")
	if q == "" {
		return "Cuộc trò chuyện WeRAG" + ext
	}
	return "Cuộc trò chuyện - " + q + ext
}

// VisibleMarkdown is an answer as the chat shows it: without reasoning
// (<think>…</think>), people-lookup envelopes and citation tags.
func VisibleMarkdown(md string) string {
	return strings.TrimSpace(preprocess(md))
}

// BuildConversationMarkdown writes the same conversation as Markdown: the
// answers as stored (cleaned by VisibleMarkdown), a question as a quote.
func BuildConversationMarkdown(in ConversationInput) []byte {
	var b strings.Builder
	title := strings.Join(strings.Fields(in.Title), " ")
	if title == "" {
		title = "Cuộc trò chuyện"
	}
	b.WriteString("# " + title + "\n\n")
	var meta []string
	if in.StartedAt != "" {
		meta = append(meta, "Bắt đầu: "+in.StartedAt)
	}
	if in.ExportedAt != "" {
		meta = append(meta, "Xuất lúc: "+in.ExportedAt)
	}
	meta = append(meta, "Xuất từ WeRAG")
	b.WriteString("_" + strings.Join(meta, " · ") + "_\n\n")
	if n := strings.TrimSpace(in.Notice); n != "" {
		b.WriteString("> " + n + "\n\n")
	}
	b.WriteString("---\n")
	for _, t := range in.Turns {
		speaker := speakerOf(t)
		b.WriteString("\n### " + speaker)
		if t.At != "" {
			b.WriteString(" · " + t.At)
		}
		b.WriteString("\n\n")
		if t.User {
			text := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(t.Content), "\r\n", "\n"), "\r", "\n")
			for _, line := range strings.Split(text, "\n") {
				b.WriteString(strings.TrimRight("> "+line, " ") + "\n")
			}
			continue
		}
		content := VisibleMarkdown(t.Content)
		if content == "" {
			content = "_" + strings.TrimSpace(t.Note) + "_"
			if strings.TrimSpace(t.Note) == "" {
				content = ""
			}
		}
		if content != "" {
			b.WriteString(content + "\n")
		}
		if len(t.References) > 0 {
			b.WriteString("\n**" + ReferencesHeading + ":**\n\n")
			n := 0
			for _, r := range t.References {
				line := referenceLine(r)
				if line == "" {
					continue
				}
				n++
				b.WriteString(strconv.Itoa(n) + ". " + line + "\n")
			}
		}
	}
	return []byte(b.String())
}

// referenceLine is a source as one Markdown line, like referenceParagraphs.
func referenceLine(r Reference) string {
	title := strings.TrimSpace(r.Title)
	if title == "" {
		title = strings.TrimSpace(r.FileName)
	}
	if title == "" {
		title = strings.TrimSpace(r.URL)
	}
	if title == "" {
		return ""
	}
	line := "**" + title + "**"
	if n := strings.TrimSpace(r.DocumentNumber); n != "" && !strings.Contains(title, n) {
		line += " — Số hiệu: " + n
	}
	if f := strings.TrimSpace(r.FileName); f != "" && f != title {
		line += " — Tệp: " + f
	}
	if s := strings.TrimSpace(r.Source); s != "" {
		line += " — _" + s + "_"
	}
	if u := strings.TrimSpace(r.URL); u != "" && u != title {
		line += " — " + u
	}
	return line
}
