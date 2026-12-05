package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type mcpUserTokenRepository struct {
	db *gorm.DB
}

// NewMCPUserTokenRepository creates a GORM-backed personal MCP token repository.
func NewMCPUserTokenRepository(db *gorm.DB) interfaces.MCPUserTokenRepository {
	return &mcpUserTokenRepository{db: db}
}

// liveTokens filters unrevoked, unexpired rows at now.
func liveTokens(q *gorm.DB, now time.Time) *gorm.DB {
	return q.Where("revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)", now)
}

func (r *mcpUserTokenRepository) CreateWithinLimit(
	ctx context.Context, tok *types.MCPUserToken, limit int, now time.Time,
) (bool, error) {
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock the user row so two concurrent creates cannot both pass the
		// count (SQLite serializes writers on its own).
		if tx.Dialector.Name() == "postgres" {
			var id string
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Table("users").Select("id").Where("id = ?", tok.UserID).Take(&id).Error; err != nil {
				return err
			}
		}
		var n int64
		if err := liveTokens(tx.Model(&types.MCPUserToken{}), now).
			Where("user_id = ?", tok.UserID).Count(&n).Error; err != nil {
			return err
		}
		if n >= int64(limit) {
			return nil
		}
		if err := tx.Create(tok).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

func (r *mcpUserTokenRepository) GetByTokenHash(ctx context.Context, tokenHash string) (*types.MCPUserToken, error) {
	if tokenHash == "" {
		return nil, nil
	}
	var tok types.MCPUserToken
	err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&tok).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &tok, nil
}

func (r *mcpUserTokenRepository) ListByUser(ctx context.Context, userID string) ([]*types.MCPUserToken, error) {
	var rows []*types.MCPUserToken
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Order("created_at DESC").Order("id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *mcpUserTokenRepository) Revoke(ctx context.Context, userID, id string, now time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&types.MCPUserToken{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL", id, userID).
		Updates(map[string]any{"revoked_at": now, "updated_at": now})
	return res.RowsAffected > 0, res.Error
}

func (r *mcpUserTokenRepository) RevokeAllByUser(ctx context.Context, userID string, now time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Model(&types.MCPUserToken{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Updates(map[string]any{"revoked_at": now, "updated_at": now})
	return res.RowsAffected, res.Error
}

func (r *mcpUserTokenRepository) TouchLastUsed(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Model(&types.MCPUserToken{}).
		Where("id = ?", id).
		UpdateColumn("last_used_at", time.Now()).Error
}

func (r *mcpUserTokenRepository) GetTenantMemberKBAccess(ctx context.Context, tenantID uint64) (bool, error) {
	var row struct {
		MCPMemberKBAccess bool `gorm:"column:mcp_member_kb_access"`
	}
	err := r.db.WithContext(ctx).Table("tenants").
		Select("mcp_member_kb_access").Where("id = ? AND deleted_at IS NULL", tenantID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, ErrTenantNotFound
	}
	return row.MCPMemberKBAccess, err
}

// SetTenantMemberKBAccess writes the one column through the table: the
// model field is read-only (->) so generic tenant writes never touch it.
func (r *mcpUserTokenRepository) SetTenantMemberKBAccess(ctx context.Context, tenantID uint64, enabled bool) error {
	res := r.db.WithContext(ctx).Table("tenants").
		Where("id = ? AND deleted_at IS NULL", tenantID).
		UpdateColumns(map[string]any{"mcp_member_kb_access": enabled, "updated_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrTenantNotFound
	}
	return nil
}
