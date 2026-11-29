package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

func readZip(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(rc)
		require.NoError(t, err)
		rc.Close()
		out[f.Name] = string(data)
	}
	return out
}

func TestAccountExportOnlyOwnData(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	f.user(t, "u1", "an@example.com")
	f.user(t, "u2", "binh@example.com")
	f.tenant(t, 10, "Phòng Pháp chế")
	f.member(t, 10, "u1", types.TenantRoleMember)
	f.member(t, 10, "u2", types.TenantRoleAdmin)
	s1 := &types.Session{TenantID: 10, UserID: "u1", Title: "chat-của-an"}
	s2 := &types.Session{TenantID: 10, UserID: "u2", Title: "chat-của-bình"}
	require.NoError(t, f.db.Create(s1).Error)
	require.NoError(t, f.db.Create(s2).Error)
	require.NoError(t, f.db.Create(&types.Message{SessionID: s1.ID, Role: "user", Content: "câu-hỏi-của-an",
		Attachments: types.MessageAttachments{{FileName: "hopdong.pdf", Content: "nội-dung-tệp"}}}).Error)
	require.NoError(t, f.db.Create(&types.Message{SessionID: s2.ID, Role: "user", Content: "câu-hỏi-của-bình"}).Error)
	require.NoError(t, f.db.Create(&types.MemoryItem{ID: "mi1", TenantID: 10, SubjectID: "web_user:u1", Kind: "fact", Content: "nhớ-về-an"}).Error)
	require.NoError(t, f.db.Create(&types.MemoryItem{ID: "mi2", TenantID: 10, SubjectID: "web_user:u2", Kind: "fact", Content: "nhớ-về-bình"}).Error)
	require.NoError(t, f.db.Create(&types.UserNotification{ID: "n1", UserID: "u1", Kind: "x", Title: "báo-an", DedupeKey: "k1"}).Error)
	require.NoError(t, f.db.Create(&types.UserNotification{ID: "n2", UserID: "u2", Kind: "x", Title: "báo-bình", DedupeKey: "k2"}).Error)
	require.NoError(t, f.db.Create(&types.UsageOrder{ID: "o1", OrderCode: "WR-AN", ScopeType: "user", ScopeID: "u1", CreatedBy: "u1"}).Error)
	require.NoError(t, f.db.Create(&types.UsageOrder{ID: "o2", OrderCode: "WR-BINH", ScopeType: "user", ScopeID: "u2", CreatedBy: "u2"}).Error)

	svc := NewAccountExportService(f.db)
	var buf bytes.Buffer
	stats, err := svc.WriteExport(ctx, "u1", &buf)
	require.NoError(t, err)
	require.Equal(t, int64(1), stats.Sessions)
	require.Equal(t, int64(1), stats.Messages)
	require.False(t, stats.Truncated)

	files := readZip(t, buf.Bytes())
	for _, name := range []string{"profile.json", "memberships.json", "chat_sessions.json", "chat_messages.json",
		"memory.json", "notifications.json", "billing_orders.json", "README.txt", "export_info.json"} {
		require.Contains(t, files, name)
	}
	all := strings.Join(func() []string {
		var v []string
		for _, s := range files {
			v = append(v, s)
		}
		return v
	}(), "\n")
	for _, want := range []string{"an@example.com", "chat-của-an", "câu-hỏi-của-an", "hopdong.pdf", "nhớ-về-an", "báo-an", "WR-AN", "Phòng Pháp chế"} {
		require.Contains(t, all, want)
	}
	for _, other := range []string{"binh@example.com", "chat-của-bình", "câu-hỏi-của-bình", "nhớ-về-bình", "báo-bình", "WR-BINH"} {
		require.NotContains(t, all, other, "another person's data must not leak")
	}
	require.NotContains(t, all, "$2a$", "no password hash")
	require.NotContains(t, all, "SECRET", "no 2FA secret")
	require.NotContains(t, all, "nội-dung-tệp", "attachments: file names only")

	var msgs []map[string]any
	require.NoError(t, json.Unmarshal([]byte(files["chat_messages.json"]), &msgs))
	require.Len(t, msgs, 1)
}

func TestAccountExportCap(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	f.user(t, "u1", "an@example.com")
	s1 := &types.Session{TenantID: 10, UserID: "u1", Title: "dài"}
	require.NoError(t, f.db.Create(s1).Error)
	for i := 0; i < 5; i++ {
		require.NoError(t, f.db.Create(&types.Message{SessionID: s1.ID, Role: "user", Content: strings.Repeat("x", 1000)}).Error)
	}
	svc := NewAccountExportService(f.db)
	svc.maxBytes = 2500
	var buf bytes.Buffer
	stats, err := svc.WriteExport(ctx, "u1", &buf)
	require.NoError(t, err)
	require.True(t, stats.Truncated)
	require.Less(t, stats.Messages, int64(5))
	files := readZip(t, buf.Bytes())
	var msgs []map[string]any
	require.NoError(t, json.Unmarshal([]byte(files["chat_messages.json"]), &msgs), "still valid JSON")
	require.Contains(t, files["export_info.json"], `"truncated": true`)

	_, err = svc.WriteExport(ctx, "nobody", &bytes.Buffer{})
	require.ErrorIs(t, err, ErrAccountNotFound)
}
