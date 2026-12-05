package repository

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func tenantMCPAccess(t *testing.T, db *gorm.DB, id uint64) bool {
	t.Helper()
	var on bool
	require.NoError(t, db.Raw("SELECT mcp_member_kb_access FROM tenants WHERE id = ?", id).Scan(&on).Error)
	return on
}

// A tenant struct loaded while the members' MCP access was on must not
// switch it back on when an unrelated write saves it after the Admin
// switched it off; no generic tenant write may set it at all.
func TestTenantMCPMemberKBAccessIgnoresGenericTenantWrites(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}))
	require.True(t, db.Migrator().HasColumn(&types.Tenant{}, "mcp_member_kb_access"),
		"AutoMigrate must still create the read-only column")

	ctx := context.Background()
	tenants := NewTenantRepository(db)
	tokens := NewMCPUserTokenRepository(db)

	// a create carrying true does not write it
	require.NoError(t, db.Create(&types.Tenant{ID: 7, Name: "Org", Kind: types.TenantKindWorkspace, MCPMemberKBAccess: true}).Error)
	require.False(t, tenantMCPAccess(t, db, 7))

	require.NoError(t, tokens.SetTenantMemberKBAccess(ctx, 7, true))
	loaded, err := tenants.GetTenantByID(ctx, 7)
	require.NoError(t, err)
	require.True(t, loaded.MCPMemberKBAccess, "the field still reads the column")
	raw, _ := json.Marshal(loaded)
	require.True(t, strings.Contains(string(raw), `"mcp_member_kb_access":true`), "JSON output unchanged: %s", raw)

	require.NoError(t, tokens.SetTenantMemberKBAccess(ctx, 7, false))
	loaded.Description = "unrelated edit"
	require.NoError(t, tenants.UpdateTenant(ctx, loaded))
	require.False(t, tenantMCPAccess(t, db, 7), "UpdateTenant of a stale struct switched it back on")
	require.NoError(t, db.Save(loaded).Error)
	require.False(t, tenantMCPAccess(t, db, 7), "Save of a stale struct switched it back on")

	on, err := tokens.GetTenantMemberKBAccess(ctx, 7)
	require.NoError(t, err)
	require.False(t, on)
	_, err = tokens.GetTenantMemberKBAccess(ctx, 99)
	require.ErrorIs(t, err, ErrTenantNotFound)
	require.ErrorIs(t, tokens.SetTenantMemberKBAccess(ctx, 99, true), ErrTenantNotFound)
}
