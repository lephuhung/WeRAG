package types

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// "MCP connect" is OAuth 2.1 sign-in for the personal /mcp surface: an MCP
// client registers (or names a client metadata document), the person
// consents on the web, and the client receives an access token that acts on
// /mcp exactly like a personal token (MCPUserToken) of that person, bound to
// the organization chosen at consent time.

const (
	// MCPConnectAccessPrefix marks OAuth access tokens on /mcp; refresh
	// tokens carry their own prefix so one is never accepted as the other.
	MCPConnectAccessPrefix  = "mcpa_"
	MCPConnectRefreshPrefix = "mcpr_"
	// MCPConnectClientIDPrefix marks dynamically registered client ids
	// (a client id that is an https URL is a metadata document instead).
	MCPConnectClientIDPrefix = "mcpc_"

	// MCPConnectScope is the only scope: the personal read-only tools.
	MCPConnectScope = "mcp:read"

	MCPConnectCodeTTL    = 5 * time.Minute
	MCPConnectAccessTTL  = time.Hour
	MCPConnectRefreshTTL = 90 * 24 * time.Hour
	// MCPConnectRefreshReuseGrace: a rotated refresh token presented again
	// this soon after its rotation is refused without revoking the grant.
	// Honest clients do this (two processes sharing stored credentials, a
	// retry after a lost response); revoking would make one end the
	// other's session. Reuse after the window revokes the whole grant.
	MCPConnectRefreshReuseGrace = 60 * time.Second

	// MaxLiveMCPConnectGrants bounds the connected apps per person, so a
	// looping client cannot pile up grants; it is separate from (and does
	// not count toward) MaxLiveMCPUserTokens.
	MaxLiveMCPConnectGrants = 20

	MCPConnectTokenKindAccess  = "access"
	MCPConnectTokenKindRefresh = "refresh"
)

// MCPConnectClient is a dynamically registered public client (RFC 7591).
// Clients identified by a metadata document URL are not stored.
type MCPConnectClient struct {
	ID           string      `json:"client_id"     gorm:"type:varchar(64);primaryKey"`
	ClientName   string      `json:"client_name"   gorm:"type:varchar(200);not null;default:''"`
	RedirectURIs StringArray `json:"redirect_uris" gorm:"type:jsonb;not null;default:'[]'"`
	// FirstGrantAt is set when a grant is first issued to the client;
	// registrations that stay unused are pruned.
	FirstGrantAt *time.Time `json:"-"`
	CreatedAt    time.Time  `json:"-"`
}

// TableName returns the storage table.
func (MCPConnectClient) TableName() string { return "mcp_connect_clients" }

// MCPConnectCode is a single-use authorization code, stored hashed.
type MCPConnectCode struct {
	ID            string     `gorm:"type:varchar(36);primaryKey"`
	CodeHash      string     `gorm:"type:varchar(64);not null;uniqueIndex:idx_mcp_connect_codes_code_hash"`
	ClientID      string     `gorm:"type:text;not null"`
	ClientName    string     `gorm:"type:varchar(200);not null;default:''"`
	RedirectURI   string     `gorm:"type:text;not null"`
	CodeChallenge string     `gorm:"type:varchar(128);not null"`
	Resource      string     `gorm:"type:text;not null"`
	Scope         string     `gorm:"type:varchar(200);not null;default:''"`
	UserID        string     `gorm:"type:varchar(36);not null"`
	TenantID      uint64     `gorm:"not null;default:0"`
	ExpiresAt     time.Time  `gorm:"not null"`
	UsedAt        *time.Time // first exchange attempt
	ReplayedAt    *time.Time // a later exchange attempt
	GrantID       string     `gorm:"type:varchar(36);not null;default:''"`
	CreatedAt     time.Time
}

// TableName returns the storage table.
func (MCPConnectCode) TableName() string { return "mcp_connect_codes" }

// BeforeCreate assigns the id.
func (c *MCPConnectCode) BeforeCreate(_ *gorm.DB) error {
	if c.ID == "" {
		c.ID = uuid.New().String()
	}
	return nil
}

// MCPConnectGrant is one consent: a person, an organization (0 = Guest), a
// client. It is what the person sees and revokes as a "connected app";
// revoking it ends every token issued under it.
type MCPConnectGrant struct {
	ID          string `json:"id"          gorm:"type:varchar(36);primaryKey"`
	UserID      string `json:"-"           gorm:"type:varchar(36);not null;index:idx_mcp_connect_grants_user"`
	TenantID    uint64 `json:"tenant_id"   gorm:"not null;default:0"`
	ClientID    string `json:"client_id"   gorm:"type:text;not null"`
	ClientName  string `json:"client_name" gorm:"type:varchar(200);not null;default:''"`
	RedirectURI string `json:"redirect_uri" gorm:"type:text;not null"`
	Resource    string `json:"-"           gorm:"type:text;not null"`
	Scope       string `json:"scope"       gorm:"type:varchar(200);not null;default:''"`
	// ExpiresAt follows the newest refresh token: past it the grant is dead.
	ExpiresAt     time.Time  `json:"expires_at"   gorm:"not null"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	RevokedAt     *time.Time `json:"-"`
	RevokedReason string     `json:"-"            gorm:"type:varchar(32);not null;default:''"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"-"`
}

// TableName returns the storage table.
func (MCPConnectGrant) TableName() string { return "mcp_connect_grants" }

// BeforeCreate assigns the id.
func (g *MCPConnectGrant) BeforeCreate(_ *gorm.DB) error {
	if g.ID == "" {
		g.ID = uuid.New().String()
	}
	return nil
}

// MCPConnectToken is an access or refresh token, stored hashed.
type MCPConnectToken struct {
	ID        string `gorm:"type:varchar(36);primaryKey"`
	TokenHash string `gorm:"type:varchar(64);not null;uniqueIndex:idx_mcp_connect_tokens_token_hash"`
	GrantID   string `gorm:"type:varchar(36);not null;index:idx_mcp_connect_tokens_grant"`
	Kind      string `gorm:"type:varchar(16);not null"`
	// Audience is the resource the token was issued for (<origin>/mcp).
	Audience  string     `gorm:"type:text;not null"`
	ExpiresAt time.Time  `gorm:"not null"`
	RotatedAt *time.Time // refresh tokens: when exchanged for a new pair
	RevokedAt *time.Time
	CreatedAt time.Time
}

// TableName returns the storage table.
func (MCPConnectToken) TableName() string { return "mcp_connect_tokens" }

// BeforeCreate assigns the id.
func (t *MCPConnectToken) BeforeCreate(_ *gorm.DB) error {
	if t.ID == "" {
		t.ID = uuid.New().String()
	}
	return nil
}

// MCPConnectTokenWithGrant is a token row joined with its grant, read in
// one lookup by token hash.
type MCPConnectTokenWithGrant struct {
	Token MCPConnectToken
	Grant MCPConnectGrant
}

// MCPUserTokenFromGrant builds the in-memory MCPUserToken an OAuth access
// token carries on /mcp, so the session, synthetic endpoint, scope rule,
// rate limit and charging are those of a personal token. It is never saved.
func MCPUserTokenFromGrant(g *MCPConnectGrant) *MCPUserToken {
	return &MCPUserToken{
		ID:           g.ID,
		UserID:       g.UserID,
		TenantID:     g.TenantID,
		Name:         g.ClientName,
		OAuthGrantID: g.ID,
		CreatedAt:    g.CreatedAt,
	}
}

// MCPConnectAuthorizeRequest is the authorization request as the consent
// page received it (the query string of /oauth/authorize).
type MCPConnectAuthorizeRequest struct {
	ResponseType        string   `json:"response_type"`
	ClientID            string   `json:"client_id"`
	RedirectURI         string   `json:"redirect_uri"`
	State               string   `json:"state"`
	Scope               string   `json:"scope"`
	CodeChallenge       string   `json:"code_challenge"`
	CodeChallengeMethod string   `json:"code_challenge_method"`
	Resource            []string `json:"resource"`
}

// MCPConnectAuthorization is a validated request: what the consent page
// shows and what an approval binds.
type MCPConnectAuthorization struct {
	ClientID     string `json:"client_id"`
	ClientName   string `json:"client_name"`
	ClientIDHost string `json:"client_id_host,omitempty"` // metadata-document clients
	RedirectURI  string `json:"redirect_uri"`
	RedirectHost string `json:"redirect_host"`
	// LocalhostRedirect: the client only redirects to this computer;
	// shown as a warning for metadata-document clients.
	LocalhostRedirect bool   `json:"localhost_redirect"`
	Scope             string `json:"scope"`
	Resource          string `json:"resource"`
	State             string `json:"-"`
	CodeChallenge     string `json:"-"`
}

// MCPConnectRegisterRequest is a dynamic client registration (RFC 7591);
// unknown members are ignored.
type MCPConnectRegisterRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
}

// MCPConnectTokenResponse is a successful token endpoint answer.
type MCPConnectTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// OAuthError is an OAuth error code with its description. Fatal marks an
// authorization request error that must not redirect (unknown client,
// redirect URI not registered): the page shows it instead.
type OAuthError struct {
	Code        string
	Description string
	Fatal       bool
}

func (e *OAuthError) Error() string { return e.Code + ": " + e.Description }
