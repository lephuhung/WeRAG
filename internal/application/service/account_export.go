package service

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

// AccountExportMaxBytes caps the uncompressed JSON of one export. Past it
// the remaining messages are left out and export_info.json says so.
const AccountExportMaxBytes int64 = 256 << 20

// accountExportBatch is the page size of the streamed tables.
const accountExportBatch = 500

// AccountExportStats is what an export wrote.
type AccountExportStats struct {
	Bytes     int64 `json:"bytes"`
	Sessions  int64 `json:"sessions"`
	Messages  int64 `json:"messages"`
	Truncated bool  `json:"truncated"`
}

// AccountExportService writes the copy of a person's own data (Decree
// 13/2023/NĐ-CP, right to access): a .zip of JSON files, streamed. Only
// rows keyed to the person are read; no secret (password hash, 2FA
// secret, recovery codes, tokens) is ever written.
type AccountExportService struct {
	db       *gorm.DB
	maxBytes int64
	now      func() time.Time
}

// NewAccountExportService wires the service.
func NewAccountExportService(db *gorm.DB) *AccountExportService {
	return &AccountExportService{db: db, maxBytes: AccountExportMaxBytes, now: time.Now}
}

// countingWriter counts what goes into one zip entry (uncompressed).
type countingWriter struct {
	w io.Writer
	n *int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	*c.n += int64(n)
	return n, err
}

type exportProfile struct {
	ID               string                `json:"id"`
	Username         string                `json:"username"`
	Email            string                `json:"email"`
	Avatar           string                `json:"avatar"`
	HomeTenantID     uint64                `json:"home_tenant_id"`
	IsActive         bool                  `json:"is_active"`
	IsSystemAdmin    bool                  `json:"is_system_admin"`
	TwoFactorEnabled bool                  `json:"two_factor_enabled"`
	EmailVerifiedAt  *time.Time            `json:"email_verified_at"`
	TermsAcceptedAt  *time.Time            `json:"terms_accepted_at"`
	TermsVersion     string                `json:"terms_version"`
	CreatedAt        time.Time             `json:"created_at"`
	UpdatedAt        time.Time             `json:"updated_at"`
	Preferences      types.UserPreferences `json:"preferences"`
}

type exportMembership struct {
	TenantID   uint64    `json:"tenant_id"`
	TenantName string    `json:"tenant_name"`
	Role       string    `json:"role"`
	Status     string    `json:"status"`
	JoinedAt   time.Time `json:"joined_at"`
	CreatedAt  time.Time `json:"created_at"`
}

type exportSession struct {
	ID              string    `json:"id"`
	TenantID        uint64    `json:"tenant_id"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	ParentSessionID string    `json:"parent_session_id,omitempty"`
	ChatRootID      string    `json:"chat_root_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type exportAttachment struct {
	FileName string `json:"file_name"`
	FileType string `json:"file_type"`
	FileSize int64  `json:"file_size"`
}

type exportMessage struct {
	ID              string             `json:"id"`
	SessionID       string             `json:"session_id"`
	Role            string             `json:"role"`
	Content         string             `json:"content"`
	Attachments     []exportAttachment `json:"attachments,omitempty"`
	Feedback        int                `json:"feedback,omitempty"`
	FeedbackComment string             `json:"feedback_comment,omitempty"`
	CreatedAt       time.Time          `json:"created_at"`
}

// AccountExport is an export whose small tables are already read: the
// person's account, memberships, sessions, memory, notifications and
// orders. Prepare fails before any byte is sent; Write streams the archive
// with the messages read page by page.
type AccountExport struct {
	svc           *AccountExportService
	user          types.User
	memberships   []exportMembership
	sessions      []exportSession
	memory        []types.MemoryItem
	notifications []types.UserNotification
	orders        []types.UsageOrder
	refunds       []exportRefund
}

// exportRefund is a refund of the person's package or one they asked for,
// with only their own messages and no SuperAdmin identities.
type exportRefund struct {
	types.UsageRefund
	Messages []types.UsageRefundMessage `json:"messages"`
}

// WriteExport prepares and writes the export of userID to w (tests and
// callers that need no split).
func (s *AccountExportService) WriteExport(ctx context.Context, userID string, w io.Writer) (*AccountExportStats, error) {
	exp, err := s.Prepare(ctx, userID)
	if err != nil {
		return nil, err
	}
	return exp.Write(ctx, w)
}

// Prepare reads everything of the export except the messages. The
// identity comes from the caller (the token), never from the request.
func (s *AccountExportService) Prepare(ctx context.Context, userID string) (*AccountExport, error) {
	db := s.db.WithContext(ctx)
	exp := &AccountExport{
		svc: s, memberships: []exportMembership{}, sessions: []exportSession{},
		memory: []types.MemoryItem{}, notifications: []types.UserNotification{}, orders: []types.UsageOrder{},
		refunds: []exportRefund{},
	}
	if err := db.Where("id = ?", userID).Take(&exp.user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	m := db.Migrator()
	if m.HasTable("tenant_members") {
		if err := db.Table("tenant_members AS m").
			Select("m.tenant_id, COALESCE(t.name, '') AS tenant_name, m.role, m.status, m.joined_at, m.created_at").
			Joins("LEFT JOIN tenants t ON t.id = m.tenant_id").
			Where("m.user_id = ? AND m.deleted_at IS NULL", userID).
			Order("m.created_at").Scan(&exp.memberships).Error; err != nil {
			return nil, err
		}
	}
	if m.HasTable("sessions") {
		if err := db.Table("sessions").
			Select("id, tenant_id, COALESCE(title, '') AS title, COALESCE(description, '') AS description, "+
				"COALESCE(parent_session_id, '') AS parent_session_id, COALESCE(chat_root_id, '') AS chat_root_id, created_at, updated_at").
			Where("user_id = ? AND deleted_at IS NULL", userID).
			Order("created_at").Scan(&exp.sessions).Error; err != nil {
			return nil, err
		}
	}
	if m.HasTable("memory_items") {
		principal := types.Principal{Type: types.PrincipalWebUser, ID: userID}.StorageID()
		if err := db.Where("subject_id = ?", principal).Order("created_at").Find(&exp.memory).Error; err != nil {
			return nil, err
		}
	}
	if m.HasTable("user_notifications") {
		if err := db.Where("user_id = ?", userID).Order("created_at").Find(&exp.notifications).Error; err != nil {
			return nil, err
		}
	}
	if m.HasTable("usage_orders") {
		if err := db.Where("created_by = ? OR (scope_type = ? AND scope_id = ?)", userID, "user", userID).
			Order("created_at").Find(&exp.orders).Error; err != nil {
			return nil, err
		}
	}
	if m.HasTable("usage_refunds") {
		var rows []types.UsageRefund
		if err := db.Where("(scope_type = ? AND scope_id = ?) OR requested_by = ?", "user", userID, userID).
			Order("created_at").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			// other people: who decided, paid, cancelled; payout details
			// someone else set
			r.DecidedBy, r.PaidBy, r.CancelledBy = "", "", ""
			if r.PayoutSetBy != userID {
				r.PayoutBankName, r.PayoutAccountNo, r.PayoutAccountName, r.PayoutSetBy = "", "", "", ""
			}
			x := exportRefund{UsageRefund: r, Messages: []types.UsageRefundMessage{}}
			if m.HasTable("usage_refund_messages") {
				if err := db.Where("refund_id = ? AND author_id = ?", r.ID, userID).
					Order("created_at").Find(&x.Messages).Error; err != nil {
					return nil, err
				}
			}
			exp.refunds = append(exp.refunds, x)
		}
	}
	return exp, nil
}

// Write streams the archive to w. An error after the first byte leaves a
// cut archive: the HTTP caller must abort the response.
func (exp *AccountExport) Write(ctx context.Context, w io.Writer) (*AccountExportStats, error) {
	s := exp.svc
	user := exp.user
	userID := user.ID
	stats := &AccountExportStats{Sessions: int64(len(exp.sessions))}
	zw := zip.NewWriter(w)
	entry := func(name string) (io.Writer, error) {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: s.now()})
		if err != nil {
			return nil, err
		}
		return countingWriter{w: f, n: &stats.Bytes}, nil
	}
	writeJSON := func(name string, v any) error {
		f, err := entry(name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	if err := writeJSON("profile.json", exportProfile{
		ID: user.ID, Username: user.Username, Email: user.Email, Avatar: user.Avatar,
		HomeTenantID: user.TenantID, IsActive: user.IsActive, IsSystemAdmin: user.IsSystemAdmin,
		TwoFactorEnabled: user.TwoFactorEnabled, EmailVerifiedAt: user.EmailVerifiedAt,
		TermsAcceptedAt: user.TermsAcceptedAt, TermsVersion: user.TermsVersion,
		CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt, Preferences: user.Preferences,
	}); err != nil {
		return nil, err
	}
	for _, f := range []struct {
		name string
		v    any
	}{
		{"memberships.json", exp.memberships},
		{"chat_sessions.json", exp.sessions},
	} {
		if err := writeJSON(f.name, f.v); err != nil {
			return nil, err
		}
	}
	if err := s.writeMessages(ctx, userID, entry, stats); err != nil {
		return nil, err
	}
	for _, f := range []struct {
		name string
		v    any
	}{
		{"memory.json", exp.memory},
		{"notifications.json", exp.notifications},
		{"billing_orders.json", exp.orders},
		{"billing_refunds.json", exp.refunds},
	} {
		if err := writeJSON(f.name, f.v); err != nil {
			return nil, err
		}
	}
	readme, err := entry("README.txt")
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(readme, exportReadme); err != nil {
		return nil, err
	}
	if err := writeJSON("export_info.json", map[string]any{
		"user_id":       userID,
		"exported_at":   s.now(),
		"sessions":      stats.Sessions,
		"messages":      stats.Messages,
		"truncated":     stats.Truncated,
		"max_bytes":     s.maxBytes,
		"terms_version": types.TermsVersion,
	}); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return stats, nil
}

// writeMessages streams the messages of the person's own live sessions as
// one JSON array, stopping at the size cap.
func (s *AccountExportService) writeMessages(
	ctx context.Context, userID string, entry func(string) (io.Writer, error), stats *AccountExportStats,
) error {
	f, err := entry("chat_messages.json")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, "["); err != nil {
		return err
	}
	db := s.db.WithContext(ctx)
	if db.Migrator().HasTable("messages") && db.Migrator().HasTable("sessions") {
		type row struct {
			ID              string
			SessionID       string
			Role            string
			Content         string
			Attachments     []byte
			Feedback        int
			FeedbackComment string
			CreatedAt       time.Time
		}
		var lastCreated time.Time
		lastID := ""
		first := true
	pages:
		for {
			var rows []row
			q := db.Table("messages AS m").
				Select("m.id, m.session_id, COALESCE(m.role, '') AS role, COALESCE(m.content, '') AS content, m.attachments, "+
					"COALESCE(m.feedback, 0) AS feedback, COALESCE(m.feedback_comment, '') AS feedback_comment, m.created_at").
				Joins("JOIN sessions s ON s.id = m.session_id").
				Where("s.user_id = ? AND s.deleted_at IS NULL AND m.deleted_at IS NULL", userID)
			if lastID != "" {
				q = q.Where("(m.created_at > ? OR (m.created_at = ? AND m.id > ?))", lastCreated, lastCreated, lastID)
			}
			if err := q.Order("m.created_at, m.id").Limit(accountExportBatch).Scan(&rows).Error; err != nil {
				return err
			}
			for _, r := range rows {
				if stats.Bytes >= s.maxBytes {
					stats.Truncated = true
					break pages
				}
				msg := exportMessage{
					ID: r.ID, SessionID: r.SessionID, Role: r.Role, Content: r.Content,
					Feedback: r.Feedback, FeedbackComment: r.FeedbackComment, CreatedAt: r.CreatedAt,
				}
				if len(r.Attachments) > 0 {
					var atts []exportAttachment
					if json.Unmarshal(r.Attachments, &atts) == nil {
						msg.Attachments = atts
					}
				}
				b, err := json.Marshal(msg)
				if err != nil {
					return err
				}
				if !first {
					if _, err := io.WriteString(f, ",\n"); err != nil {
						return err
					}
				} else {
					if _, err := io.WriteString(f, "\n"); err != nil {
						return err
					}
				}
				first = false
				if _, err := f.Write(b); err != nil {
					return err
				}
				stats.Messages++
				lastCreated, lastID = r.CreatedAt, r.ID
			}
			if len(rows) < accountExportBatch {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	}
	_, err = io.WriteString(f, "\n]\n")
	return err
}

// AccountExportFileName is the download name of an export.
func AccountExportFileName(now time.Time) string {
	return fmt.Sprintf("werag-du-lieu-cua-toi-%s.zip", now.Format("20060102-1504"))
}

const exportReadme = `Dữ liệu cá nhân của bạn trên weRAG
===================================

Tệp nén này chứa bản sao dữ liệu gắn với tài khoản của bạn, ở dạng JSON:

  profile.json          Thông tin tài khoản và tuỳ chọn cá nhân (không gồm mật khẩu, mã 2FA).
  memberships.json      Các tổ chức bạn là thành viên và vai trò.
  chat_sessions.json    Các cuộc trò chuyện của bạn.
  chat_messages.json    Tin nhắn trong các cuộc trò chuyện đó (tệp đính kèm: chỉ tên tệp).
  memory.json           Những điều trợ lý ghi nhớ về bạn.
  notifications.json    Thông báo trong ứng dụng.
  billing_orders.json   Đơn mua gói cước và thông tin hoá đơn bạn đã nhập.
  billing_refunds.json  Yêu cầu hoàn tiền của bạn và tin nhắn bạn đã gửi trong đó.
  export_info.json      Thời điểm xuất và số lượng; "truncated": true nghĩa là
                        dữ liệu quá lớn nên một phần tin nhắn đã bị lược bớt.

Tài liệu trong kho tri thức thuộc về tổ chức, không nằm trong tệp này;
hãy tải chúng trong kho tri thức nếu bạn có quyền.
`
