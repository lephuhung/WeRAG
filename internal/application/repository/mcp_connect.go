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

type mcpConnectRepository struct {
	db *gorm.DB
}

// NewMCPConnectRepository creates the GORM-backed store of OAuth sign-in for /mcp.
func NewMCPConnectRepository(db *gorm.DB) interfaces.MCPConnectRepository {
	return &mcpConnectRepository{db: db}
}

func (r *mcpConnectRepository) CreateClient(ctx context.Context, c *types.MCPConnectClient) error {
	return r.db.WithContext(ctx).Create(c).Error
}

func (r *mcpConnectRepository) GetClient(ctx context.Context, id string) (*types.MCPConnectClient, error) {
	var c types.MCPConnectClient
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *mcpConnectRepository) PruneUnusedClients(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("first_grant_at IS NULL AND created_at < ?", before).
		Delete(&types.MCPConnectClient{})
	return res.RowsAffected, res.Error
}

func (r *mcpConnectRepository) CreateCode(ctx context.Context, code *types.MCPConnectCode) error {
	return r.db.WithContext(ctx).Create(code).Error
}

func (r *mcpConnectRepository) PruneCodes(ctx context.Context, before time.Time) error {
	return r.db.WithContext(ctx).Where("expires_at < ?", before).Delete(&types.MCPConnectCode{}).Error
}

func (r *mcpConnectRepository) ConsumeCode(
	ctx context.Context, codeHash string, now time.Time,
) (*types.MCPConnectCode, bool, error) {
	if codeHash == "" {
		return nil, false, nil
	}
	db := r.db.WithContext(ctx)
	// The conditional update is the single-use check: of two concurrent
	// exchanges exactly one sees a row affected.
	res := db.Model(&types.MCPConnectCode{}).
		Where("code_hash = ? AND used_at IS NULL", codeHash).
		Update("used_at", now)
	if res.Error != nil {
		return nil, false, res.Error
	}
	var code types.MCPConnectCode
	err := db.Where("code_hash = ?", codeHash).First(&code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &code, res.RowsAffected == 1, nil
}

func (r *mcpConnectRepository) MarkCodeReplayed(ctx context.Context, codeID string, now time.Time) (string, error) {
	db := r.db.WithContext(ctx)
	// Taking the row lock orders this against CreateGrantFromCode: either
	// the grant exists now (and is returned) or it will never be stored.
	if err := db.Model(&types.MCPConnectCode{}).Where("id = ?", codeID).
		Update("replayed_at", now).Error; err != nil {
		return "", err
	}
	var code types.MCPConnectCode
	if err := db.Select("grant_id").Where("id = ?", codeID).First(&code).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", err
	}
	return code.GrantID, nil
}

func (r *mcpConnectRepository) CreateGrantFromCode(
	ctx context.Context, codeID string, grant *types.MCPConnectGrant,
	access, refresh *types.MCPConnectToken, now time.Time,
) (bool, error) {
	ok := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(grant).Error; err != nil {
			return err
		}
		res := tx.Model(&types.MCPConnectCode{}).
			Where("id = ? AND replayed_at IS NULL AND grant_id = ''", codeID).
			Update("grant_id", grant.ID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errMCPConnectAbort
		}
		access.GrantID, refresh.GrantID = grant.ID, grant.ID
		if err := tx.Create(access).Error; err != nil {
			return err
		}
		if err := tx.Create(refresh).Error; err != nil {
			return err
		}
		if err := tx.Model(&types.MCPConnectClient{}).
			Where("id = ? AND first_grant_at IS NULL", grant.ClientID).
			Update("first_grant_at", now).Error; err != nil {
			return err
		}
		ok = true
		return nil
	})
	if errors.Is(err, errMCPConnectAbort) {
		return false, nil
	}
	return ok, err
}

// errMCPConnectAbort rolls a transaction back without being an error.
var errMCPConnectAbort = errors.New("mcp connect: precondition failed")

func liveGrants(q *gorm.DB, now time.Time) *gorm.DB {
	return q.Where("revoked_at IS NULL AND expires_at > ?", now)
}

func (r *mcpConnectRepository) CountLiveGrants(ctx context.Context, userID string, now time.Time) (int64, error) {
	var n int64
	err := liveGrants(r.db.WithContext(ctx).Model(&types.MCPConnectGrant{}), now).
		Where("user_id = ?", userID).Count(&n).Error
	return n, err
}

// mcpConnectTokenRow is the joined row of GetTokenWithGrant.
type mcpConnectTokenRow struct {
	types.MCPConnectToken
	GUserID        string
	GTenantID      uint64
	GClientID      string
	GClientName    string
	GRedirectURI   string
	GResource      string
	GScope         string
	GExpiresAt     time.Time
	GLastUsedAt    *time.Time
	GRevokedAt     *time.Time
	GCreatedAt     time.Time
	GRevokedReason string
}

func (r *mcpConnectRepository) GetTokenWithGrant(
	ctx context.Context, tokenHash string,
) (*types.MCPConnectTokenWithGrant, error) {
	if tokenHash == "" {
		return nil, nil
	}
	var rows []mcpConnectTokenRow
	err := r.db.WithContext(ctx).Table("mcp_connect_tokens AS t").
		Select(`t.*, g.user_id AS g_user_id, g.tenant_id AS g_tenant_id, g.client_id AS g_client_id,
			g.client_name AS g_client_name, g.redirect_uri AS g_redirect_uri, g.resource AS g_resource,
			g.scope AS g_scope, g.expires_at AS g_expires_at, g.last_used_at AS g_last_used_at,
			g.revoked_at AS g_revoked_at, g.created_at AS g_created_at, g.revoked_reason AS g_revoked_reason`).
		Joins("JOIN mcp_connect_grants AS g ON g.id = t.grant_id").
		Where("t.token_hash = ?", tokenHash).
		Limit(1).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	return &types.MCPConnectTokenWithGrant{
		Token: row.MCPConnectToken,
		Grant: types.MCPConnectGrant{
			ID: row.GrantID, UserID: row.GUserID, TenantID: row.GTenantID,
			ClientID: row.GClientID, ClientName: row.GClientName, RedirectURI: row.GRedirectURI,
			Resource: row.GResource, Scope: row.GScope, ExpiresAt: row.GExpiresAt,
			LastUsedAt: row.GLastUsedAt, RevokedAt: row.GRevokedAt, RevokedReason: row.GRevokedReason,
			CreatedAt: row.GCreatedAt,
		},
	}, nil
}

func (r *mcpConnectRepository) RotateRefresh(
	ctx context.Context, oldID string, grant *types.MCPConnectGrant,
	access, refresh *types.MCPConnectToken, now time.Time,
) (bool, error) {
	ok := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			// serialize against a concurrent revoke of the same grant
			var id string
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("mcp_connect_grants").
				Select("id").Where("id = ?", grant.ID).Take(&id).Error; err != nil {
				return err
			}
		}
		res := tx.Model(&types.MCPConnectToken{}).
			Where("id = ? AND rotated_at IS NULL AND revoked_at IS NULL", oldID).
			Update("rotated_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errMCPConnectAbort
		}
		res = liveGrants(tx.Model(&types.MCPConnectGrant{}), now).Where("id = ?", grant.ID).
			Updates(map[string]any{"expires_at": refresh.ExpiresAt, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errMCPConnectAbort
		}
		access.GrantID, refresh.GrantID = grant.ID, grant.ID
		if err := tx.Create(access).Error; err != nil {
			return err
		}
		if err := tx.Create(refresh).Error; err != nil {
			return err
		}
		// expired rows of this grant are dead weight
		if err := tx.Where("grant_id = ? AND expires_at < ?", grant.ID, now.Add(-24*time.Hour)).
			Delete(&types.MCPConnectToken{}).Error; err != nil {
			return err
		}
		ok = true
		return nil
	})
	if errors.Is(err, errMCPConnectAbort) {
		return false, nil
	}
	return ok, err
}

func (r *mcpConnectRepository) RevokeToken(ctx context.Context, id string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&types.MCPConnectToken{}).
		Where("id = ? AND revoked_at IS NULL", id).Update("revoked_at", now).Error
}

// revokeGrants ends the grants matched by where and every token under them.
func (r *mcpConnectRepository) revokeGrants(
	ctx context.Context, reason string, now time.Time, where string, args ...any,
) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []string
		if err := tx.Model(&types.MCPConnectGrant{}).Where("revoked_at IS NULL").
			Where(where, args...).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		res := tx.Model(&types.MCPConnectGrant{}).Where("id IN ? AND revoked_at IS NULL", ids).
			Updates(map[string]any{"revoked_at": now, "revoked_reason": reason, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		n = res.RowsAffected
		// The token check reads the grant too; revoking the tokens as well
		// keeps each row truthful on its own.
		return tx.Model(&types.MCPConnectToken{}).Where("grant_id IN ? AND revoked_at IS NULL", ids).
			Update("revoked_at", now).Error
	})
	return n, err
}

func (r *mcpConnectRepository) RevokeGrant(ctx context.Context, grantID, reason string, now time.Time) error {
	_, err := r.revokeGrants(ctx, reason, now, "id = ?", grantID)
	return err
}

func (r *mcpConnectRepository) RevokeGrantOfUser(ctx context.Context, userID, grantID string, now time.Time) (bool, error) {
	n, err := r.revokeGrants(ctx, "user", now, "id = ? AND user_id = ? AND expires_at > ?", grantID, userID, now)
	return n > 0, err
}

func (r *mcpConnectRepository) RevokeAllGrantsOfUser(
	ctx context.Context, userID, reason string, now time.Time,
) (int64, error) {
	return r.revokeGrants(ctx, reason, now, "user_id = ?", userID)
}

func (r *mcpConnectRepository) ListLiveGrants(
	ctx context.Context, userID string, now time.Time,
) ([]*types.MCPConnectGrant, error) {
	var rows []*types.MCPConnectGrant
	err := liveGrants(r.db.WithContext(ctx), now).Where("user_id = ?", userID).
		Order("created_at DESC").Order("id ASC").Find(&rows).Error
	return rows, err
}

func (r *mcpConnectRepository) TouchGrant(ctx context.Context, grantID string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&types.MCPConnectGrant{}).
		Where("id = ?", grantID).UpdateColumn("last_used_at", now).Error
}
