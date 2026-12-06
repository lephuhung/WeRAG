package types

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MCPUserToken is a personal bearer token for the fixed /mcp surface. Unlike
// an MCPEndpoint (an organization's machine credential), it acts as the
// person who created it: every call runs as that user with their own
// knowledge-base rights, narrowed to the read-only personal tool set.
type MCPUserToken struct {
	ID     string `json:"id"      gorm:"type:varchar(36);primaryKey"`
	UserID string `json:"user_id" gorm:"type:varchar(36);not null;index:idx_mcp_user_tokens_user_live"`
	// TenantID is the organization the token was created in; 0 when the
	// creator was a Guest (the public portal).
	TenantID uint64 `json:"tenant_id" gorm:"not null;default:0"`
	Name     string `json:"name"      gorm:"type:varchar(255);not null;default:''"`
	// TokenHash is the SHA-256 hex of the token; the plaintext is shown once.
	TokenHash  string     `json:"-"          gorm:"type:varchar(64);not null;uniqueIndex:idx_mcp_user_tokens_token_hash"`
	TokenHint  string     `json:"token_hint" gorm:"type:varchar(16);not null;default:''"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	// OAuthGrantID is set (never stored) when the call came in with an
	// OAuth access token: the value then stands for that grant.
	OAuthGrantID string `json:"-" gorm:"-"`
	// OwnerIsSystemAdmin is set (never stored) on every call from the
	// current user row, before the session strips platform authority. It
	// feeds the usage-package lookup (the SuperAdmin package governs MCP as
	// it governs chat) and lifts the members' MCP switch for the session
	// organization's own KBs (mcpserver.personalOrgTenantID). It grants no
	// platform authority: KBs are still resolved for the session's role.
	OwnerIsSystemAdmin bool `json:"-" gorm:"-"`
}

// TableName returns the storage table.
func (MCPUserToken) TableName() string { return "mcp_user_tokens" }

// BeforeCreate assigns the id.
func (t *MCPUserToken) BeforeCreate(_ *gorm.DB) error {
	if t.ID == "" {
		t.ID = uuid.New().String()
	}
	return nil
}

// MCPUserTokenPrefix tells personal tokens apart from endpoint tokens
// (mcp_), API keys (sk-) and embed tokens (em_).
const MCPUserTokenPrefix = "mcpu_"

const (
	// MaxLiveMCPUserTokens bounds the unrevoked, unexpired tokens per person.
	MaxLiveMCPUserTokens = 5
	// MCPUserTokenRateLimitPerMinute bounds tool calls per person, across
	// all of their tokens (the limiter keys on the synthetic endpoint id,
	// which is per user), so more tokens never buy more calls.
	MCPUserTokenRateLimitPerMinute = 30
	// mcpUserTokenEndpointIDPrefix keeps the synthetic endpoint id (and so
	// the rate-limit key) apart from real endpoint UUIDs.
	mcpUserTokenEndpointIDPrefix = "user-token:"
)

// Expired reports whether the token has passed its expiry at now.
func (t *MCPUserToken) Expired(now time.Time) bool {
	return t != nil && t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)
}

// Live reports whether the token may authenticate at now.
func (t *MCPUserToken) Live(now time.Time) bool {
	return t != nil && t.RevokedAt == nil && !t.Expired(now)
}

// MCPUserTokenEndpoint builds the synthetic endpoint a personal-token call
// carries on MCPEndpointContextKey, so the MCP server's filter, guard and
// handlers work unchanged: personal tools only, no KB allowlist (the
// personal scope rule in mcpserver/scope.go applies instead), fixed rate.
// Its ID is per user, not per token: it is the rate-limit key.
func MCPUserTokenEndpoint(tok *MCPUserToken, sessionTenantID uint64) *MCPEndpoint {
	return &MCPEndpoint{
		ID:                 mcpUserTokenEndpointIDPrefix + tok.UserID,
		TenantID:           sessionTenantID,
		Name:               tok.Name,
		Enabled:            true,
		KnowledgeBaseIDs:   StringArray{},
		Tools:              StringArray(MCPPersonalTools()),
		RateLimitPerMinute: MCPUserTokenRateLimitPerMinute,
	}
}

// MCPUserTokenFromContext returns the personal token of this call, if the
// call came in through /mcp with a personal token.
func MCPUserTokenFromContext(ctx context.Context) (*MCPUserToken, bool) {
	if ctx == nil {
		return nil, false
	}
	tok, ok := ctx.Value(MCPUserTokenContextKey).(*MCPUserToken)
	return tok, ok && tok != nil
}
