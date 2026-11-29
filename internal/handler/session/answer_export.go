package session

import (
	"context"
	stderrors "errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/docformat/answerdocx"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// AnswerExportHandler serves one chat answer, or a whole chat, as a file.
type AnswerExportHandler struct {
	exports       *service.AnswerExportService
	conversations *service.ConversationExportService
}

// NewAnswerExportHandler creates the handler. conversations may be nil
// (the whole-chat export then answers 500).
func NewAnswerExportHandler(exports *service.AnswerExportService, conversations *service.ConversationExportService) *AnswerExportHandler {
	return &AnswerExportHandler{exports: exports, conversations: conversations}
}

// ExportAnswerDocx godoc
// @Summary      Tải câu trả lời ra .docx
// @Description  Tạo tệp Word từ câu trả lời đã lưu (không gọi mô hình): câu hỏi, thời gian, nội dung Markdown và danh sách tài liệu tham khảo. Chỉ áp dụng cho câu trả lời đã hoàn tất của trợ lý.
// @Tags         Cuộc trò chuyện
// @Produce      application/vnd.openxmlformats-officedocument.wordprocessingml.document
// @Param        session_id  path  string  true  "ID cuộc trò chuyện"
// @Param        message_id  path  string  true  "ID tin nhắn trả lời"
// @Success      200  {file}  binary
// @Failure      400  {object}  errors.AppError  "Không phải câu trả lời hoàn tất"
// @Failure      404  {object}  errors.AppError  "Không tìm thấy"
// @Security     Bearer
// @Router       /sessions/{session_id}/messages/{message_id}/export.docx [get]
func (h *AnswerExportHandler) ExportAnswerDocx(c *gin.Context) {
	ctx := c.Request.Context()
	sessionID := secutils.SanitizeForLog(paramSessionID(c))
	messageID := secutils.SanitizeForLog(c.Param("message_id"))
	if sessionID == "" || messageID == "" {
		_ = c.Error(errors.NewBadRequestError("session_id and message_id are required"))
		return
	}
	if h == nil || h.exports == nil {
		_ = c.Error(errors.NewInternalServerError("answer export unavailable"))
		return
	}
	file, err := h.exports.Export(ctx, sessionID, messageID)
	if err != nil {
		switch {
		case stderrors.Is(err, errors.ErrSessionNotFound), stderrors.Is(err, gorm.ErrRecordNotFound):
			_ = c.Error(errors.NewNotFoundError("message not found"))
		case service.IsAnswerExportRefusal(err):
			_ = c.Error(errors.NewBadRequestError(err.Error()))
		case stderrors.Is(err, context.Canceled):
			// the client left; nobody reads the answer (nginx's 499)
			c.AbortWithStatus(499)
		default:
			logger.Errorf(ctx, "answer export failed: session=%s message=%s err=%v", sessionID, messageID, err)
			_ = c.Error(errors.NewInternalServerError("không tạo được tệp .docx"))
		}
		return
	}
	c.Header("Content-Disposition", answerDisposition(file.FileName))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, docxContentType, file.Data)
}

// markdownContentType is the type of the .md export.
const markdownContentType = "text/markdown; charset=utf-8"

// ExportConversationDocx godoc
// @Summary      Tải cả cuộc trò chuyện ra .docx
// @Description  Tạo tệp Word từ toàn bộ cuộc trò chuyện đã lưu (không gọi mô hình): tiêu đề, thời gian, từng lượt "Bạn"/tên trợ lý, câu trả lời Markdown và tài liệu tham khảo của từng câu trả lời. Quyền như khi tải tin nhắn của cuộc trò chuyện. Tối đa 2.000 tin nhắn đầu tiên (có ghi chú khi bị cắt).
// @Tags         Cuộc trò chuyện
// @Produce      application/vnd.openxmlformats-officedocument.wordprocessingml.document
// @Param        session_id  path  string  true  "ID cuộc trò chuyện"
// @Success      200  {file}  binary
// @Failure      404  {object}  errors.AppError  "Không tìm thấy"
// @Failure      429  {object}  errors.AppError  "Đang có một lần xuất khác của người này"
// @Security     Bearer
// @Router       /sessions/{session_id}/export.docx [get]
func (h *AnswerExportHandler) ExportConversationDocx(c *gin.Context) {
	h.exportConversation(c, service.ConversationExportDocx)
}

// ExportConversationMarkdown godoc
// @Summary      Tải cả cuộc trò chuyện ra .md
// @Description  Như /sessions/{session_id}/export.docx, dạng Markdown.
// @Tags         Cuộc trò chuyện
// @Produce      text/markdown
// @Param        session_id  path  string  true  "ID cuộc trò chuyện"
// @Success      200  {file}  binary
// @Failure      404  {object}  errors.AppError  "Không tìm thấy"
// @Failure      429  {object}  errors.AppError  "Đang có một lần xuất khác của người này"
// @Security     Bearer
// @Router       /sessions/{session_id}/export.md [get]
func (h *AnswerExportHandler) ExportConversationMarkdown(c *gin.Context) {
	h.exportConversation(c, service.ConversationExportMarkdown)
}

func (h *AnswerExportHandler) exportConversation(c *gin.Context, format service.ConversationExportFormat) {
	ctx := c.Request.Context()
	sessionID := secutils.SanitizeForLog(paramSessionID(c))
	if sessionID == "" {
		_ = c.Error(errors.NewBadRequestError("session_id is required"))
		return
	}
	if h == nil || h.conversations == nil {
		_ = c.Error(errors.NewInternalServerError("conversation export unavailable"))
		return
	}
	file, err := h.conversations.Export(ctx, sessionID, format)
	if err != nil {
		switch {
		case stderrors.Is(err, errors.ErrSessionNotFound), stderrors.Is(err, gorm.ErrRecordNotFound):
			_ = c.Error(errors.NewNotFoundError("session not found"))
		case stderrors.Is(err, service.ErrConversationExportBusy):
			_ = c.Error(errors.NewTooManyRequestsError(err.Error()))
		case stderrors.Is(err, context.Canceled):
			c.AbortWithStatus(499)
		default:
			logger.Errorf(ctx, "conversation export failed: session=%s err=%v", sessionID, err)
			_ = c.Error(errors.NewInternalServerError("không tạo được tệp xuất cuộc trò chuyện"))
		}
		return
	}
	contentType := docxContentType
	if format == service.ConversationExportMarkdown {
		contentType = markdownContentType
	}
	c.Header("Content-Disposition", answerDisposition(file.FileName))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, file.Data)
}

// answerDisposition is an attachment header with an ASCII filename (the
// Vietnamese name without diacritics) and the UTF-8 name per RFC 5987.
func answerDisposition(name string) string {
	return `attachment; filename="` + answerdocx.ASCIIFileName(name) + `"; filename*=UTF-8''` +
		(urlPathEscaper{}).escape(name)
}
