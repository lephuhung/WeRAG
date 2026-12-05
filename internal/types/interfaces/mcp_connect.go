package interfaces

import (
	"context"
	"net/http"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// MCPConnectRepository persists OAuth sign-in for /mcp: registered clients,
// authorization codes, grants and their tokens (all secrets hashed).
type MCPConnectRepository interface {
	CreateClient(ctx context.Context, c *types.MCPConnectClient) error
	GetClient(ctx context.Context, id string) (*types.MCPConnectClient, error)
	// PruneUnusedClients deletes registrations never used for a grant and
	// created before the cutoff.
	PruneUnusedClients(ctx context.Context, before time.Time) (int64, error)

	CreateCode(ctx context.Context, code *types.MCPConnectCode) error
	// PruneCodes deletes codes that expired before the cutoff.
	PruneCodes(ctx context.Context, before time.Time) error
	// ConsumeCode marks the code used and returns it; first is false when
	// it had been used before (a replay). Unknown codes return nil.
	ConsumeCode(ctx context.Context, codeHash string, now time.Time) (code *types.MCPConnectCode, first bool, err error)
	// MarkCodeReplayed records a replay and returns the grant the first
	// exchange issued ("" when none, or not yet).
	MarkCodeReplayed(ctx context.Context, codeID string, now time.Time) (grantID string, err error)
	// CreateGrantFromCode stores the grant and its first token pair, unless
	// the code was replayed meanwhile (ok false: nothing stored).
	CreateGrantFromCode(ctx context.Context, codeID string, grant *types.MCPConnectGrant,
		access, refresh *types.MCPConnectToken, now time.Time) (ok bool, err error)
	CountLiveGrants(ctx context.Context, userID string, now time.Time) (int64, error)

	// GetTokenWithGrant is the single lookup behind every token check.
	GetTokenWithGrant(ctx context.Context, tokenHash string) (*types.MCPConnectTokenWithGrant, error)
	// RotateRefresh retires the refresh token and stores the new pair,
	// unless it was rotated or revoked meanwhile (ok false: nothing stored).
	RotateRefresh(ctx context.Context, oldID string, grant *types.MCPConnectGrant,
		access, refresh *types.MCPConnectToken, now time.Time) (ok bool, err error)
	RevokeToken(ctx context.Context, id string, now time.Time) error
	RevokeGrant(ctx context.Context, grantID, reason string, now time.Time) error
	// RevokeGrantOfUser revokes one live grant of userID; false when there
	// is none with that id.
	RevokeGrantOfUser(ctx context.Context, userID, grantID string, now time.Time) (bool, error)
	RevokeAllGrantsOfUser(ctx context.Context, userID, reason string, now time.Time) (int64, error)
	ListLiveGrants(ctx context.Context, userID string, now time.Time) ([]*types.MCPConnectGrant, error)
	TouchGrant(ctx context.Context, grantID string, now time.Time) error
}

// MCPConnectGrantToucher records last use of a connected app.
type MCPConnectGrantToucher interface {
	TouchGrant(ctx context.Context, grantID string) error
}

// MCPConnectService is the OAuth 2.1 authorization server of /mcp.
// Errors meant for the client are *types.OAuthError.
type MCPConnectService interface {
	MCPUserTokenRevoker
	MCPConnectGrantToucher

	// PublicOrigin is the site's public origin (scheme://host[:port]),
	// "" when it cannot be determined safely. Resource is <origin>/mcp.
	PublicOrigin(r *http.Request) string
	Resource(r *http.Request) string

	Register(ctx context.Context, req types.MCPConnectRegisterRequest) (*types.MCPConnectClient, error)
	ValidateAuthorize(ctx context.Context, origin string, req types.MCPConnectAuthorizeRequest) (*types.MCPConnectAuthorization, error)
	// Approve issues a code for the validated request and returns the
	// redirect URL carrying it; Deny returns the access_denied redirect.
	Approve(ctx context.Context, origin string, req types.MCPConnectAuthorizeRequest, userID string, tenantID uint64) (string, error)
	Deny(ctx context.Context, origin string, req types.MCPConnectAuthorizeRequest) (string, error)
	// ErrorRedirect is the client redirect for a non-fatal error that
	// ValidateAuthorize returned for req ("" for a fatal one).
	ErrorRedirect(origin string, req types.MCPConnectAuthorizeRequest, err error) string

	ExchangeCode(ctx context.Context, origin, code, clientID, redirectURI, verifier string, resources []string) (*types.MCPConnectTokenResponse, error)
	Refresh(ctx context.Context, origin, refreshToken, clientID string, resources []string) (*types.MCPConnectTokenResponse, error)
	// RevokeToken implements RFC 7009: unknown tokens are not an error.
	RevokeToken(ctx context.Context, token, clientID string) error

	// AuthenticateAccess resolves an access token presented on /mcp whose
	// expected audience is resource.
	AuthenticateAccess(ctx context.Context, token, resource string) (*types.MCPUserToken, error)

	ListGrants(ctx context.Context, userID string) ([]*types.MCPConnectGrant, error)
	RevokeGrant(ctx context.Context, userID, grantID string) error
}
