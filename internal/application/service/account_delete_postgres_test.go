package service

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
)

// The deletion transaction locks the target row before its SuperAdmin
// check: a promotion started meanwhile waits for it and then finds the
// account gone, instead of slipping in between the check and the
// anonymize (which would silently drop the new SuperAdmin).
func TestAccountDeleteLocksTargetAgainstPromotionPostgres(t *testing.T) {
	dsn := os.Getenv("WEKNORA_MIGRATION_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL DSN")
	}
	setup, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	setupConn, err := setup.DB()
	require.NoError(t, err)
	setupConn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = setupConn.Close() })
	schema := fmt.Sprintf("account_delete_lock_%d", time.Now().UnixNano())
	require.NoError(t, setup.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { _ = setup.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error })

	config, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	config.RuntimeParams["search_path"] = schema
	conn := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.TenantMember{}))

	ctx := context.Background()
	for _, u := range []*types.User{
		{ID: "admin", Username: "admin", Email: "admin@example.com", PasswordHash: "x", IsActive: true, IsSystemAdmin: true},
		{ID: "u1", Username: "u1", Email: "u1@example.com", PasswordHash: "x", IsActive: true},
	} {
		require.NoError(t, db.Omit("tenant_id").Create(u).Error)
	}
	svc := NewAccountDeletionService(db, nil, nil, nil, nil)
	users := repository.NewUserRepository(db)

	tx := db.Begin()
	require.NoError(t, tx.Error)
	// a failed assertion must not leave the transaction holding the rows
	// (the schema drop would wait for it forever)
	committed := false
	t.Cleanup(func() {
		if !committed {
			_ = tx.Rollback().Error
		}
	})
	_, _, err = svc.deletableUser(ctx, tx, "u1", true)
	require.NoError(t, err, "u1 is not a SuperAdmin when checked")

	done := make(chan error, 1)
	go func() {
		_, _, err := users.PromoteSystemAdmin(ctx, "u1", "admin")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the promotion did not wait for the deletion's lock (err=%v)", err)
	case <-time.After(500 * time.Millisecond):
	}

	// the rest of the deletion: anonymize and soft-delete, commit
	require.NoError(t, tx.Model(&types.User{}).Where("id = ?", "u1").
		Updates(map[string]any{"email": DeletedUserEmail("u1"), "is_active": false, "is_system_admin": false}).Error)
	require.NoError(t, tx.Where("id = ?", "u1").Delete(&types.User{}).Error)
	require.NoError(t, tx.Commit().Error)
	committed = true

	select {
	case err := <-done:
		require.ErrorIs(t, err, repository.ErrUserNotFound, "the promotion finds the account deleted")
	case <-time.After(10 * time.Second):
		t.Fatal("the promotion never finished")
	}
	var row types.User
	require.NoError(t, db.Unscoped().Where("id = ?", "u1").Take(&row).Error)
	require.False(t, row.IsSystemAdmin)
}
