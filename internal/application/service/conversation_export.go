package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/docformat/answerdocx"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// ConversationExportService writes a whole chat as a .docx or .md
// (GET /sessions/:id/export.docx, /export.md): every turn the chat shows,
// in order, each answer with its sources, no model call. Access is the
// message history route's (loadSessionForRead, as
// MessageService.GetRecentMessagesBySession): whoever may load the
// session's messages may export them; sources from knowledge bases the
// caller can no longer read are left out. A sub-chat is a session of its
// own and is exported by its own id; the parent's export does not include
// it.
type ConversationExportService struct {
	answers *AnswerExportService
	agents  interfaces.CustomAgentService
	now     func() time.Time
}

// MaxConversationExportMessages caps the messages of one export; a longer
// chat is cut there, with a notice in the document.
const MaxConversationExportMessages = 2000

// conversationExportPage is how many messages are read at a time (rows
// carry agent steps; only the turn's text is kept).
const conversationExportPage = 100

// ConversationExportFormat is the file type of an export.
type ConversationExportFormat string

const (
	ConversationExportDocx     ConversationExportFormat = "docx"
	ConversationExportMarkdown ConversationExportFormat = "md"
)

// Notes written in place of an answer the chat shows without text.
const (
	conversationNoteFailed     = "Lượt này không tạo được câu trả lời."
	conversationNoteIncomplete = "Câu trả lời chưa hoàn tất."
)

// NewConversationExportService wires the export. agents may be nil (every
// answer is then signed "WeRAG").
func NewConversationExportService(answers *AnswerExportService, agents interfaces.CustomAgentService) *ConversationExportService {
	return &ConversationExportService{answers: answers, agents: agents, now: time.Now}
}

// Export writes session sessionID. Errors: apperrors.ErrSessionNotFound
// when the caller cannot read it.
func (s *ConversationExportService) Export(ctx context.Context, sessionID string, format ConversationExportFormat) (*AnswerExportFile, error) {
	in, err := s.input(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if format == ConversationExportMarkdown {
		return &AnswerExportFile{FileName: answerdocx.ConversationFileName(in.Title, ".md"), Data: answerdocx.BuildConversationMarkdown(*in)}, nil
	}
	data, err := answerdocx.BuildConversation(ctx, *in)
	if err != nil {
		return nil, err
	}
	return &AnswerExportFile{FileName: answerdocx.ConversationFileName(in.Title, ".docx"), Data: data}, nil
}

// input reads the session and its turns.
func (s *ConversationExportService) input(ctx context.Context, sessionID string) (*answerdocx.ConversationInput, error) {
	reader := s.answers.reader
	tenantID, ok := sessionTenantIDForLookup(ctx)
	if !ok {
		return nil, apperrors.ErrSessionNotFound
	}
	session, err := loadSessionForRead(ctx, reader.sessionRepo, tenantID, sessionUserIDForLookup(ctx), sessionID)
	if err != nil {
		return nil, err
	}
	in := &answerdocx.ConversationInput{
		Title:      strings.TrimSpace(session.Title),
		ExportedAt: formatDateTimeVN(s.now()),
	}
	if !session.CreatedAt.IsZero() {
		in.StartedAt = formatDateTimeVN(session.CreatedAt)
	}

	names := map[string]string{}
	read := 0
	truncated := false
	for page := 1; ; page++ {
		rows, err := reader.messageRepo.GetMessagesBySession(ctx, sessionID, page, conversationExportPage)
		if err != nil {
			return nil, err
		}
		// same order as the chat: by time, a question before its answer
		slices.SortStableFunc(rows, func(a, b *types.Message) int {
			if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
				return c
			}
			return roleRank(a.Role) - roleRank(b.Role)
		})
		if read+len(rows) > MaxConversationExportMessages {
			rows = rows[:MaxConversationExportMessages-read]
			truncated = true
		}
		read += len(rows)
		reader.hideUnreadableReferences(ctx, rows)
		for _, m := range rows {
			if t, ok := s.turn(ctx, m, names); ok {
				in.Turns = append(in.Turns, t)
			}
		}
		if truncated || len(rows) < conversationExportPage {
			break
		}
		if read == MaxConversationExportMessages {
			// exactly at the cap: one more row means the chat goes on (pages
			// of one row: page cap+1 is the row after the cap)
			more, err := reader.messageRepo.GetMessagesBySession(ctx, sessionID, MaxConversationExportMessages+1, 1)
			truncated = err == nil && len(more) > 0
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if truncated {
		in.Notice = fmt.Sprintf("Cuộc trò chuyện dài hơn %d tin nhắn: tệp chỉ gồm %d tin nhắn đầu tiên.",
			MaxConversationExportMessages, MaxConversationExportMessages)
	}
	return in, nil
}

func roleRank(role string) int {
	if role == "user" {
		return 0
	}
	return 1
}

// turn is one message as the chat shows it: the person's text, or the
// answer without reasoning and envelopes, signed by its agent. Rows the
// chat does not show (other roles, an answer with nothing to show) are
// left out.
func (s *ConversationExportService) turn(ctx context.Context, m *types.Message, names map[string]string) (answerdocx.Turn, bool) {
	if m == nil {
		return answerdocx.Turn{}, false
	}
	at := formatDateTimeVN(m.CreatedAt)
	switch m.Role {
	case "user":
		if strings.TrimSpace(m.Content) == "" {
			return answerdocx.Turn{}, false
		}
		return answerdocx.Turn{User: true, Speaker: answerdocx.UserSpeaker, At: at, Content: m.Content}, true
	case "assistant":
	default:
		return answerdocx.Turn{}, false
	}
	t := answerdocx.Turn{Speaker: s.agentName(ctx, m.AgentID, names), At: at}
	visible := answerdocx.VisibleMarkdown(m.Content)
	switch {
	case m.ExecutionContext.TurnFailure != "":
		t.Note = conversationNoteFailed
	case visible == "" && !m.IsCompleted:
		t.Note = conversationNoteIncomplete
	case visible == "":
		return answerdocx.Turn{}, false
	}
	if visible != "" && m.ExecutionContext.TurnFailure == "" {
		t.Content = m.Content
		t.References = s.answers.references(ctx, citedReferences(m.Content, m.KnowledgeReferences))
	}
	return t, true
}

// agentName is the name of the agent that answered, "WeRAG" when unknown
// or no longer visible to the caller.
func (s *ConversationExportService) agentName(ctx context.Context, agentID string, names map[string]string) string {
	if agentID == "" || s.agents == nil {
		return answerdocx.DefaultAssistantSpeaker
	}
	if n, ok := names[agentID]; ok {
		return n
	}
	name := answerdocx.DefaultAssistantSpeaker
	if a, err := s.agents.GetAgentByID(ctx, agentID); err == nil && a != nil && strings.TrimSpace(a.Name) != "" {
		name = strings.TrimSpace(a.Name)
	} else if err != nil {
		logger.Debugf(ctx, "conversation export: agent %s unavailable: %v", agentID, err)
	}
	names[agentID] = name
	return name
}
