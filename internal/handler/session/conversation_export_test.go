package session

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/application/service"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// convSessions adds a title and the admin fallback lookup (GetByID).
type convSessions struct {
	exportSessions
}

func (r *convSessions) Get(ctx context.Context, tenantID uint64, ownerID, id string) (*types.Session, error) {
	s, err := r.exportSessions.Get(ctx, tenantID, ownerID, id)
	if s != nil {
		s.Title = "Hồ sơ đăng ký"
		s.CreatedAt = time.Date(2026, 10, 16, 7, 0, 0, 0, time.UTC)
	}
	return s, err
}

func (r *convSessions) GetByID(_ context.Context, tenantID uint64, id string) (*types.Session, error) {
	owner, ok := r.owners[id]
	if !ok || tenantID != exportTenant {
		return nil, apperrors.ErrSessionNotFound
	}
	return &types.Session{ID: id, TenantID: tenantID, UserID: owner}, nil
}

// convMessages pages messages like the repository (created_at, id order,
// user and assistant rows only). block, when set, holds every call until
// it is closed, after a send on entered.
type convMessages struct {
	exportMessages
	block   chan struct{}
	entered chan struct{}
}

func (r *convMessages) ListSessionMessagesForExport(_ context.Context, sessionID string, offset, limit int) ([]*types.Message, error) {
	if r.block != nil {
		r.entered <- struct{}{}
		<-r.block
	}
	var all []*types.Message
	for _, m := range r.msgs {
		if m.SessionID == sessionID && (m.Role == "user" || m.Role == "assistant") {
			cp := *m
			all = append(all, &cp)
		}
	}
	if offset >= len(all) {
		return nil, nil
	}
	return all[offset:min(offset+limit, len(all))], nil
}

// countingKBs / countingReviews count the lookups of one export.
type countingKBs struct {
	exportKBs
	calls *int
}

func (k countingKBs) GetKnowledgeBasesByIDsOnly(ctx context.Context, ids []string) ([]*types.KnowledgeBase, error) {
	*k.calls++
	return k.exportKBs.GetKnowledgeBasesByIDsOnly(ctx, ids)
}

type countingReviews struct {
	exportReviews
	calls *int
}

func (r countingReviews) ApprovedLinksForKnowledge(ctx context.Context, ids []string) (map[string]*types.LegalDocumentLink, error) {
	*r.calls++
	return r.exportReviews.ApprovedLinksForKnowledge(ctx, ids)
}

type convAgents struct {
	interfaces.CustomAgentService
}

func (convAgents) GetAgentByID(_ context.Context, id string) (*types.CustomAgent, error) {
	if id == "agent-legal" {
		return &types.CustomAgent{ID: id, Name: "Tra cứu pháp luật"}, nil
	}
	return nil, fmt.Errorf("agent %s not found", id)
}

type convFixture struct {
	repo                *convMessages
	kbCalls, legalCalls int
}

func newConversationEngine(t *testing.T, userID string, role types.TenantRole, msgs []*types.Message) *gin.Engine {
	r, _ := newConversationFixture(t, userID, role, msgs)
	return r
}

func newConversationFixture(t *testing.T, userID string, role types.TenantRole, msgs []*types.Message) (*gin.Engine, *convFixture) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &convFixture{repo: &convMessages{exportMessages: exportMessages{msgs: msgs}}}
	sessions := &convSessions{exportSessions{owners: map[string]string{"s-alice": "alice", "s-bob": "bob"}}}
	answers := service.NewAnswerExportService(f.repo, sessions, countingKBs{calls: &f.kbCalls}, nil, nil,
		countingReviews{calls: &f.legalCalls}, exportCatalog{})
	h := NewAnswerExportHandler(answers, service.NewConversationExportService(answers, convAgents{}))
	r := gin.New()
	r.Use(middleware.ErrorHandler())
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, exportTenant)
		ctx = context.WithValue(ctx, types.UserIDContextKey, userID)
		if role != "" {
			ctx = context.WithValue(ctx, types.TenantRoleContextKey, role)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.GET("/sessions/:id/export.docx", h.ExportConversationDocx)
	r.GET("/sessions/:id/export.md", h.ExportConversationMarkdown)
	return r, f
}

func conversationMessages() []*types.Message {
	at := time.Date(2026, 10, 16, 7, 5, 0, 0, time.UTC) // 14h05 in Vietnam
	return []*types.Message{
		{ID: "q1", SessionID: "s-alice", RequestID: "r1", Role: "user", Content: "Hồ sơ gồm gì?", IsCompleted: true, CreatedAt: at},
		// same time as its question: still after it
		{ID: "a1", SessionID: "s-alice", RequestID: "r1", Role: "assistant", AgentID: "agent-legal", IsCompleted: true, CreatedAt: at,
			Content: "<think>nháp nội bộ</think>Theo **Điều 8**:\n\n1. Đơn\n2. Bản sao",
			KnowledgeReferences: types.References{
				{ID: "c1", KnowledgeID: "k-nd30", KnowledgeBaseID: "kb-legal", KnowledgeTitle: "Nghị định công tác văn thư"},
			}},
		{ID: "sys", SessionID: "s-alice", Role: "system", Content: "lời nhắc hệ thống", CreatedAt: at.Add(time.Second)},
		{ID: "q2", SessionID: "s-alice", RequestID: "r2", Role: "user", Content: "Còn lệ phí?", IsCompleted: true, CreatedAt: at.Add(2 * time.Minute)},
		// only reasoning, nothing the chat shows as an answer
		{ID: "a2", SessionID: "s-alice", RequestID: "r2", Role: "assistant", IsCompleted: true, CreatedAt: at.Add(3 * time.Minute),
			Content: "<think>chỉ suy nghĩ</think>"},
		{ID: "a3", SessionID: "s-alice", RequestID: "r3", Role: "assistant", AgentID: "gone", IsCompleted: true, CreatedAt: at.Add(4 * time.Minute),
			ExecutionContext: types.MessageExecutionContext{TurnFailure: types.TurnFailureModelInterrupted}, Content: "Một phần"},
		{ID: "a4", SessionID: "s-alice", RequestID: "r4", Role: "assistant", AgentID: "gone", IsCompleted: true, CreatedAt: at.Add(5 * time.Minute),
			Content: "Lệ phí **50.000 đồng**.\n\n1. Nộp trực tiếp"},
		{ID: "b1", SessionID: "s-bob", RequestID: "r9", Role: "assistant", IsCompleted: true, CreatedAt: at, Content: "Của Bob"},
	}
}

func documentXML(t *testing.T, data []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("not a docx: %v", err)
	}
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			return string(b)
		}
	}
	t.Fatal("no word/document.xml")
	return ""
}

func getConversation(r *gin.Engine, session, ext string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+session+"/export."+ext, nil))
	return rec
}

func TestExportConversationDocx(t *testing.T) {
	rec := getConversation(newConversationEngine(t, "alice", "", conversationMessages()), "s-alice", "docx")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != docxContentType {
		t.Errorf("content type %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="Cuoc tro chuyen - Ho so dang ky.docx"`) {
		t.Errorf("Content-Disposition = %s", cd)
	}
	doc := documentXML(t, rec.Body.Bytes())
	// in chat order
	order := []string{
		">Hồ sơ đăng ký</w:t>",
		">Bắt đầu: 14h00 - 16/10/2026 · Xuất lúc: ",
		">Bạn</w:t>", ">Hồ sơ gồm gì?</w:t>",
		">Tra cứu pháp luật</w:t>", ">Điều 8</w:t>", ">Bản sao</w:t>",
		">Tài liệu tham khảo:</w:t>", ">Nghị định công tác văn thư</w:t>", "> — Số hiệu: 30/2020/NĐ-CP</w:t>",
		">Còn lệ phí?</w:t>",
		">Lượt này không tạo được câu trả lời.</w:t>",
		">50.000 đồng</w:t>", ">Nộp trực tiếp</w:t>",
	}
	pos := 0
	for _, want := range order {
		i := strings.Index(doc[pos:], want)
		if i < 0 {
			t.Fatalf("document.xml lacks %q after position %d", want, pos)
		}
		pos += i + len(want)
	}
	for _, hidden := range []string{"nháp nội bộ", "chỉ suy nghĩ", "lời nhắc hệ thống", "Một phần", "Của Bob"} {
		if strings.Contains(doc, hidden) {
			t.Errorf("document shows hidden text %q", hidden)
		}
	}
	// an agent no longer visible signs as WeRAG
	if !strings.Contains(doc, ">WeRAG</w:t>") {
		t.Error("unknown agent not signed WeRAG")
	}
	// the numbered lists of the two answers and the sources list do not
	// share one count: three distinct w:num ids
	ids := map[string]bool{}
	for _, part := range strings.Split(doc, `<w:numId w:val="`)[1:] {
		ids[part[:strings.Index(part, `"`)]] = true
	}
	if len(ids) < 3 {
		t.Errorf("distinct numbering ids = %v, want one per list", ids)
	}
}

func TestExportConversationMarkdown(t *testing.T) {
	rec := getConversation(newConversationEngine(t, "alice", "", conversationMessages()), "s-alice", "md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Errorf("content type %q", ct)
	}
	md := rec.Body.String()
	for _, want := range []string{
		"# Hồ sơ đăng ký\n", "### Bạn · 14h05 - 16/10/2026\n\n> Hồ sơ gồm gì?\n",
		"### Tra cứu pháp luật · 14h05 - 16/10/2026\n\nTheo **Điều 8**:",
		"**Tài liệu tham khảo:**\n\n1. **Nghị định công tác văn thư** — Số hiệu: 30/2020/NĐ-CP — _Văn bản pháp luật_\n",
		"_Lượt này không tạo được câu trả lời._",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "nháp nội bộ") || strings.Contains(md, "lời nhắc hệ thống") {
		t.Error("markdown shows hidden text")
	}
}

// Access is the message history's: only the owner reads a web chat; another
// member of the organization and its admin get 404 like for the history.
func TestExportConversationAccess(t *testing.T) {
	cases := []struct {
		name, user string
		role       types.TenantRole
		session    string
		status     int
	}{
		{"owner", "alice", types.TenantRoleMember, "s-alice", http.StatusOK},
		{"another member", "bob", types.TenantRoleMember, "s-alice", http.StatusNotFound},
		{"organization admin, not owner", "bob", types.TenantRoleAdmin, "s-alice", http.StatusNotFound},
		{"unknown session", "alice", "", "nope", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newConversationEngine(t, tc.user, tc.role, conversationMessages())
			for _, ext := range []string{"docx", "md"} {
				if rec := getConversation(r, tc.session, ext); rec.Code != tc.status {
					t.Errorf("%s: status %d, want %d (body %s)", ext, rec.Code, tc.status, rec.Body.String())
				}
			}
		})
	}
}

// A chat longer than the cap is cut there with a notice; one at the cap
// exactly has none.
func TestExportConversationCap(t *testing.T) {
	build := func(n int) []*types.Message {
		start := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
		out := make([]*types.Message, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, &types.Message{ID: fmt.Sprintf("m%05d", i), SessionID: "s-alice", Role: "user",
				Content: fmt.Sprintf("câu %d", i), CreatedAt: start.Add(time.Duration(i) * time.Second)})
		}
		return out
	}
	for _, tc := range []struct {
		n      int
		notice bool
	}{{service.MaxConversationExportMessages, false}, {service.MaxConversationExportMessages + 5, true}} {
		rec := getConversation(newConversationEngine(t, "alice", "", build(tc.n)), "s-alice", "md")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
		md := rec.Body.String()
		last := fmt.Sprintf("> câu %d\n", service.MaxConversationExportMessages-1)
		if !strings.Contains(md, last) {
			t.Errorf("n=%d: last kept message missing", tc.n)
		}
		if strings.Contains(md, fmt.Sprintf("> câu %d\n", service.MaxConversationExportMessages)) {
			t.Errorf("n=%d: message past the cap exported", tc.n)
		}
		if got := strings.Contains(md, "tệp chỉ gồm 2000 tin nhắn đầu tiên"); got != tc.notice {
			t.Errorf("n=%d: notice = %v, want %v", tc.n, got, tc.notice)
		}
	}
}

// Lookups of sources are made once per export, not once per answer.
func TestExportConversationCachesLookups(t *testing.T) {
	msgs := conversationMessages()
	at := msgs[len(msgs)-1].CreatedAt
	for i := 0; i < 5; i++ {
		msgs = append(msgs, &types.Message{ID: fmt.Sprintf("x%d", i), SessionID: "s-alice", Role: "assistant", IsCompleted: true,
			CreatedAt: at.Add(time.Duration(i+10) * time.Minute), Content: "Xem thêm",
			KnowledgeReferences: types.References{
				{ID: "c1", KnowledgeID: "k-nd30", KnowledgeBaseID: "kb-legal", KnowledgeTitle: "Nghị định công tác văn thư"},
			}})
	}
	r, f := newConversationFixture(t, "alice", "", msgs)
	if rec := getConversation(r, "s-alice", "md"); rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if f.kbCalls != 1 || f.legalCalls != 1 {
		t.Errorf("knowledge base lookups %d, legal lookups %d; want 1 each for 6 answers", f.kbCalls, f.legalCalls)
	}
}

// One export at a time per user: a second one while the first runs is
// refused with 429, and the user can
// export again once it is done.
func TestExportConversationOneAtATimePerUser(t *testing.T) {
	r, f := newConversationFixture(t, "alice", "", conversationMessages())
	f.repo.block = make(chan struct{})
	f.repo.entered = make(chan struct{}, 100)
	first := make(chan int)
	go func() { first <- getConversation(r, "s-alice", "md").Code }()
	select {
	case <-f.repo.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first export did not start")
	}
	if rec := getConversation(r, "s-alice", "md"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("second export while the first runs: %d, want 429", rec.Code)
	}
	close(f.repo.block)
	if code := <-first; code != http.StatusOK {
		t.Fatalf("first export: %d", code)
	}
	if rec := getConversation(r, "s-alice", "md"); rec.Code != http.StatusOK {
		t.Errorf("after the first finished: %d", rec.Code)
	}
}
