package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

// The SuperAdmin legal pages name who decided: the username, else the
// email; a marker like "auto:matched" or an unknown id gets no name (the
// page shows the id).
func TestLegalUserNames(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.User{}))
	require.NoError(t, db.Create(&types.User{ID: "u1", Username: "lcason", Email: "a@x", IsActive: true}).Error)
	require.NoError(t, db.Exec(`INSERT INTO users (id, username, email, password_hash, is_active) VALUES ('u2', '', 'b@x', 'x', 1)`).Error)
	ctx := context.Background()

	got := legalUserNames(ctx, db, "u1", "u2", "u1", "", "auto:matched", "missing")
	require.Equal(t, map[string]string{"u1": "lcason", "u2": "b@x"}, got)
	require.Empty(t, legalUserNames(ctx, nil, "u1"))
	require.Empty(t, legalUserNames(ctx, db))
}
