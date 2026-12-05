package interfaces

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// MCPUserTokenRepository persists personal MCP tokens and the organization
// switch that lets members reach organization knowledge bases through them.
type MCPUserTokenRepository interface {
	// CreateWithinLimit inserts tok unless the user already holds limit
	// live tokens at now; ok=false means the limit was reached.
	CreateWithinLimit(ctx context.Context, tok *types.MCPUserToken, limit int, now time.Time) (ok bool, err error)
	GetByTokenHash(ctx context.Context, tokenHash string) (*types.MCPUserToken, error)
	// ListByUser lists the user's unrevoked tokens (expired ones included),
	// newest first.
	ListByUser(ctx context.Context, userID string) ([]*types.MCPUserToken, error)
	// Revoke revokes one unrevoked token of userID; false when none matched.
	Revoke(ctx context.Context, userID, id string, now time.Time) (bool, error)
	// RevokeAllByUser revokes every unrevoked token of userID.
	RevokeAllByUser(ctx context.Context, userID string, now time.Time) (int64, error)
	TouchLastUsed(ctx context.Context, id string) error
	GetTenantMemberKBAccess(ctx context.Context, tenantID uint64) (bool, error)
	SetTenantMemberKBAccess(ctx context.Context, tenantID uint64, enabled bool) error
}

// MCPUserTokenRevoker revokes every personal MCP token of a user (password
// change or reset). A web logout must never call it.
type MCPUserTokenRevoker interface {
	RevokeAllForUser(ctx context.Context, userID string) (int64, error)
}

// MCPUserTokenService manages a person's own MCP tokens and resolves them on
// the /mcp surface.
type MCPUserTokenService interface {
	MCPUserTokenRevoker
	// Create issues a token for userID in tenantID (0 = Guest) and returns
	// the one-time plaintext. expiresInDays 0 means no expiry.
	Create(ctx context.Context, userID string, tenantID uint64, name string, expiresInDays int) (*types.MCPUserToken, string, error)
	List(ctx context.Context, userID string) ([]*types.MCPUserToken, error)
	// Revoke revokes the user's own token; another user's id is not found.
	Revoke(ctx context.Context, userID, id string) error
	// Authenticate resolves a presented token to a live row.
	Authenticate(ctx context.Context, token string) (*types.MCPUserToken, error)
	// TouchLastUsed records activity on a token.
	TouchLastUsed(ctx context.Context, id string) error
	GetOrgMemberKBAccess(ctx context.Context, tenantID uint64) (bool, error)
	SetOrgMemberKBAccess(ctx context.Context, tenantID uint64, enabled bool) error
}
