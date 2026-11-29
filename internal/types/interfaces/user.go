package interfaces

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// UserService defines the user service interface
type UserService interface {
	// Register creates a new user account
	Register(ctx context.Context, req *types.RegisterRequest) (*types.User, error)
	// Login authenticates a user and returns tokens
	Login(ctx context.Context, req *types.LoginRequest) (*types.LoginResponse, error)
	// GetOIDCAuthorizationURL builds the third-party OIDC authorization URL
	GetOIDCAuthorizationURL(ctx context.Context, redirectURI string) (*types.OIDCAuthURLResponse, error)
	// LoginWithOIDC exchanges the callback code, auto-provisions users if needed
	// (a new account has no organization), and completes login.
	LoginWithOIDC(ctx context.Context, code, redirectURI string) (*types.OIDCCallbackResponse, error)
	// GetUserByID gets a user by ID
	GetUserByID(ctx context.Context, id string) (*types.User, error)
	// GetUsersByIDs batch-fetches users by id, returning a map keyed by
	// user id. Missing ids are simply absent from the result; the call
	// is not an error when some ids resolve to no row. Used on hot list
	// endpoints (tenant members, audit logs) to avoid N+1 queries.
	GetUsersByIDs(ctx context.Context, ids []string) (map[string]*types.User, error)
	// GetUserByEmail gets a user by email
	GetUserByEmail(ctx context.Context, email string) (*types.User, error)
	// GetUserByUsername gets a user by username
	GetUserByUsername(ctx context.Context, username string) (*types.User, error)
	// GetUserByTenantID returns the user an organization API key acts as:
	// the earliest active admin member, else the earliest home user
	// (users.tenant_id); deterministic, inactive rows included.
	GetUserByTenantID(ctx context.Context, tenantID uint64) (*types.User, error)
	// UpdateUser updates user information
	UpdateUser(ctx context.Context, user *types.User) error
	// DeleteUser deletes a user
	DeleteUser(ctx context.Context, id string) error
	// ChangePassword changes user password
	ChangePassword(ctx context.Context, userID string, oldPassword, newPassword string) error
	// TwoFactorStatus reports whether the account enforces TOTP 2FA.
	TwoFactorStatus(ctx context.Context, userID string) (bool, error)
	// BeginTwoFactorSetup mints and stores a pending TOTP secret, returning
	// it with the otpauth:// provisioning URI for QR rendering.
	BeginTwoFactorSetup(ctx context.Context, userID string) (secret, otpauthURL string, err error)
	// EnableTwoFactor verifies a live TOTP code against the pending secret,
	// enforces 2FA and returns the plaintext one-time recovery codes.
	EnableTwoFactor(ctx context.Context, userID, code string) ([]string, error)
	// DisableTwoFactor turns 2FA off after verifying a live TOTP or
	// recovery code, clearing the enrolment state.
	DisableTwoFactor(ctx context.Context, userID, code string) error
	// AdminResetPassword replaces a user's password without requiring the old
	// password and revokes all of that user's existing sessions. Callers must
	// enforce the system-admin and cannot-reset-self guards before invoking it.
	AdminResetPassword(ctx context.Context, userID string, newPassword string) error
	// ValidatePassword validates user password
	ValidatePassword(ctx context.Context, userID string, password string) error
	// RecordSignIn stamps the user's last sign-in time (users.last_login_at)
	// after a successful sign-in that minted tokens outside Login /
	// LoginWithOIDC (device login, register-by-invite). Best effort: a
	// failure is logged, never fails the sign-in. Not for token refresh.
	RecordSignIn(ctx context.Context, user *types.User)
	// GenerateTokens generates access and refresh tokens for user
	GenerateTokens(ctx context.Context, user *types.User) (accessToken, refreshToken string, err error)
	// BuildLoginMemberships projects the user's tenant memberships into
	// the login-response shape. activeTenant is reused (without an extra
	// lookup) for the matching row's TenantName. The slice is guaranteed
	// non-nil so callers can serialise it as an empty JSON array when the
	// membership table is unavailable.
	BuildLoginMemberships(ctx context.Context, user *types.User, activeTenant *types.Tenant) []types.Membership
	// SwitchTenant issues a new token pair scoped to targetTenantID and
	// returns the corresponding LoginResponse. The caller's previous
	// refresh token (passed in for revocation) is invalidated. Membership
	// is verified via the TenantMember service before tokens are issued.
	// On success the target is recorded as the user's last-active-tenant
	// preference (next login and refresh land there). A preference-write
	// failure fails the switch so no token pair is issued.
	SwitchTenant(ctx context.Context, user *types.User, targetTenantID uint64, currentRefreshToken string) (*types.LoginResponse, error)
	// ValidateToken validates an access token. It returns the user
	// referenced by the token plus the active tenant ID encoded in the
	// JWT's `tenant_id` claim — the latter lets the auth middleware
	// honour /auth/switch-tenant sessions that were minted with a
	// non-home tenant. Falls back to user.TenantID when the claim is
	// missing (old tokens issued before tenant-level RBAC).
	ValidateToken(ctx context.Context, token string) (*types.User, uint64, error)
	// GetAccessTokenByValue looks up the stored access-token row for a JWT
	// string. The Token field is redacted. Used to bind a sandbox-terminal
	// ticket to the minting session without putting the JWT in the ticket.
	GetAccessTokenByValue(ctx context.Context, token string) (*types.AuthToken, error)
	// GetAccessTokenByID looks up a stored access-token row by primary key.
	// The Token field is redacted. Used by the sandbox-terminal recheck.
	GetAccessTokenByID(ctx context.Context, id string) (*types.AuthToken, error)
	// RefreshToken refreshes access token using refresh token
	RefreshToken(ctx context.Context, refreshToken string) (accessToken, newRefreshToken string, err error)
	// RevokeToken revokes a token
	RevokeToken(ctx context.Context, token string) error
	// Logout revokes every outstanding access/refresh token for the user
	// identified by the presented JWT.
	Logout(ctx context.Context, token string) error
	// GetCurrentUser gets current user from context
	GetCurrentUser(ctx context.Context) (*types.User, error)
	// SearchUsers searches users by username or email
	SearchUsers(ctx context.Context, query string, limit int) ([]*types.User, error)
	// ListSystemAdmins lists users with IsSystemAdmin=true.
	// Returns the page of admins plus the total count (for pagination UI);
	// callers pass offset/limit to page through results. Used by the
	// /api/v1/system/admin/list endpoint, gated to SystemAdmin callers.
	ListSystemAdmins(ctx context.Context, offset, limit int) ([]*types.User, int64, error)
	// ListUsers lists every user (admins and regular users alike) for the
	// system-admin user-management endpoint. query optionally filters on
	// username/email and status by account state (empty = all). Returns
	// the page plus the total count.
	ListUsers(ctx context.Context, offset, limit int, query string, status types.UserStatusFilter) ([]*types.User, int64, error)
	// SetUserActive locks (active=false) or unlocks an account for a
	// SuperAdmin. Locking yourself or the last active SuperAdmin is refused;
	// locking revokes every session of the account. changed=false when the
	// account already had the requested state.
	SetUserActive(ctx context.Context, userID, actorID string, active bool) (user *types.User, changed bool, err error)
	// MarkEmailVerified confirms an account's address on a SuperAdmin's
	// word. changed=false when it was already confirmed.
	MarkEmailVerified(ctx context.Context, userID string) (user *types.User, changed bool, err error)
	// PromoteSystemAdmin grants the SuperAdmin role to an active account
	// (actor re-checked in the transaction). changed=false when it already
	// was a SuperAdmin.
	PromoteSystemAdmin(ctx context.Context, userID, actorID string) (user *types.User, changed bool, err error)
	// GrantFirstSystemAdmin promotes userID only while the platform has no
	// SuperAdmin (startup bootstrap, no actor). false = nothing written.
	GrantFirstSystemAdmin(ctx context.Context, userID string) (bool, error)
	// AdminCreateUser provisions a new local user on behalf of a
	// SystemAdmin. When req.Password is nil, a random password is generated
	// and returned exactly once as the second result. The new account has no
	// organization until it is added to one.
	AdminCreateUser(ctx context.Context, req *types.AdminCreateUserRequest) (*types.User, string, error)
	// RevokeSystemAdmin removes system-admin privileges with the
	// last-admin/self-revoke checks performed atomically.
	RevokeSystemAdmin(ctx context.Context, userID, actorID string) (*types.User, error)
	// CurrentSessionKey returns the sign-in session of the caller's access
	// token ("" when unknown or not userID's).
	CurrentSessionKey(ctx context.Context, userID, accessToken string) string
	// ListSessions returns userID's live sign-in sessions (devices), the
	// current one first and marked.
	ListSessions(ctx context.Context, userID, currentSessionKey string) ([]types.AuthSession, error)
	// RevokeSession signs out one of user's own sessions
	// (service.ErrSessionNotFound when user has no live session of that id).
	RevokeSession(ctx context.Context, user *types.User, sessionID string) error
	// RevokeOtherSessions signs out every session of user but the current
	// one; returns how many tokens were revoked.
	RevokeOtherSessions(ctx context.Context, user *types.User, currentSessionKey string) (int64, error)
	// UpdateUserPreferences partially updates the calling user's
	// preferences blob (PATCH semantics: only keys present in `patch`
	// overwrite existing values). Returns the updated, persisted prefs.
	UpdateUserPreferences(ctx context.Context, userID string, patch types.UserPreferences) (types.UserPreferences, error)
}

// UserRepository defines the user repository interface
type UserRepository interface {
	// CreateUser creates a user
	CreateUser(ctx context.Context, user *types.User) error
	// GetUserByID gets a user by ID
	GetUserByID(ctx context.Context, id string) (*types.User, error)
	// GetUsersByIDs batch-fetches users by id, returning a map keyed by
	// user id. Missing ids are simply absent from the result.
	GetUsersByIDs(ctx context.Context, ids []string) (map[string]*types.User, error)
	// GetUserByEmail gets a user by email
	GetUserByEmail(ctx context.Context, email string) (*types.User, error)
	// GetUserByUsername gets a user by username
	GetUserByUsername(ctx context.Context, username string) (*types.User, error)
	// GetUserByTenantID returns the user an organization API key acts as:
	// the earliest active admin member, else the earliest home user
	// (users.tenant_id); deterministic, inactive rows included.
	GetUserByTenantID(ctx context.Context, tenantID uint64) (*types.User, error)
	// UpdateUser updates a user
	UpdateUser(ctx context.Context, user *types.User) error
	// RecordLogin stamps users.last_login_at (targeted write, forward only).
	RecordLogin(ctx context.Context, userID string, at time.Time) error
	// DeleteUser deletes a user
	DeleteUser(ctx context.Context, id string) error
	// ListUsers lists users with pagination. query optionally filters on
	// username/email (ILIKE). Returns the page plus the total count for
	// pagination metadata — mirrors ListSystemAdmins. SystemAdmin only.
	// status narrows by account state (empty = all).
	ListUsers(ctx context.Context, offset, limit int, query string, status types.UserStatusFilter) ([]*types.User, int64, error)
	// SetUserActive sets users.is_active in a transaction that refuses
	// locking yourself and the last active SuperAdmin. Tokens are not
	// touched here (the service revokes them).
	SetUserActive(ctx context.Context, userID, actorID string, active bool) (*types.User, bool, error)
	// MarkEmailVerified stamps email_verified_at when it is still empty.
	MarkEmailVerified(ctx context.Context, userID string, at time.Time) (*types.User, bool, error)
	// IsAbandonedSignup reports an unconfirmed sign-up that was never used
	// (no home organization, membership or session).
	IsAbandonedSignup(ctx context.Context, userID string) (bool, error)
	// ReleaseUser anonymizes, locks and soft-deletes an unconfirmed account
	// whose address goes to someone else, with its memberships, sessions
	// and pending links.
	ReleaseUser(ctx context.Context, userID string) error
	// PromoteSystemAdmin grants the SuperAdmin role (targeted write, actor
	// re-checked, locked target refused). changed=false when already admin.
	PromoteSystemAdmin(ctx context.Context, userID, actorID string) (*types.User, bool, error)
	// TakeOverUnverifiedUser replaces name, email, password and created_at
	// of a stale unconfirmed row in one conditional UPDATE (still
	// unconfirmed, active, created_at == readCreatedAt). false = lost race.
	TakeOverUnverifiedUser(ctx context.Context, user *types.User, readCreatedAt time.Time) (bool, error)
	// GrantFirstSystemAdmin promotes userID only while no SuperAdmin exists
	// (startup bootstrap); false = nothing written.
	GrantFirstSystemAdmin(ctx context.Context, userID string) (bool, error)
	// ListSystemAdmins lists users where is_system_admin = true.
	// Walks the partial-friendly idx_users_is_system_admin index. Returns
	// the slice plus the total count for pagination metadata. Used by
	// the system-admin management endpoint.
	ListSystemAdmins(ctx context.Context, offset, limit int) ([]*types.User, int64, error)
	// RevokeSystemAdmin removes system-admin privileges with the
	// last-admin/self-revoke checks performed atomically.
	RevokeSystemAdmin(ctx context.Context, userID, actorID string) (*types.User, error)
	// SearchUsers searches users by username or email
	SearchUsers(ctx context.Context, query string, limit int) ([]*types.User, error)
	// ListGuestUsers lists the active accounts that are Guests: not a
	// SuperAdmin and without an active membership of a live tenant (the
	// rule of types.CountsAsMembership), with id, username, email and
	// created_at only.
	ListGuestUsers(ctx context.Context) ([]*types.User, error)
}

// AuthTokenRepository defines the auth token repository interface
type AuthTokenRepository interface {
	// CreateToken creates an auth token
	CreateToken(ctx context.Context, token *types.AuthToken) error
	// GetTokenByValue gets a token by its value
	GetTokenByValue(ctx context.Context, tokenValue string) (*types.AuthToken, error)
	// GetTokenByID gets a token by its primary key
	GetTokenByID(ctx context.Context, id string) (*types.AuthToken, error)
	// GetTokensByUserID gets all tokens for a user
	GetTokensByUserID(ctx context.Context, userID string) ([]*types.AuthToken, error)
	// UpdateToken updates a token
	UpdateToken(ctx context.Context, token *types.AuthToken) error
	// DeleteToken deletes a token
	DeleteToken(ctx context.Context, id string) error
	// DeleteExpiredTokens deletes all expired tokens
	DeleteExpiredTokens(ctx context.Context) error
	// RevokeTokensByUserID revokes all tokens for a user
	RevokeTokensByUserID(ctx context.Context, userID string) error
	// ListLiveTokens returns the user's tokens that are neither revoked nor
	// expired at now, newest first (the sign-in sessions list).
	ListLiveTokens(ctx context.Context, userID string, now time.Time) ([]*types.AuthToken, error)
	// RevokeSession revokes the user's live tokens of one session
	// (types.AuthToken.SessionKey); returns how many. Another user's
	// session matches nothing.
	RevokeSession(ctx context.Context, userID, sessionKey string) (int64, error)
	// RevokeOtherSessions revokes the user's live tokens of every session
	// but the keep ones (none = all); returns how many.
	RevokeOtherSessions(ctx context.Context, userID string, keepSessionKeys ...string) (int64, error)
	// RotateRefreshToken claims refresh token oldID (is_revoked false →
	// true) and stores the rows of its successor pair in one transaction;
	// false (nothing stored) when oldID was already revoked or used.
	RotateRefreshToken(ctx context.Context, oldID string, successors ...*types.AuthToken) (bool, error)
	// RevokeLegacyTokens revokes the user's live tokens minted before
	// sessions were recorded (session_id ''); returns how many.
	RevokeLegacyTokens(ctx context.Context, userID string) (int64, error)
	// TouchToken sets last_used_at = at on token id when it is unset or
	// before staleBefore (one write per token every few minutes at most).
	TouchToken(ctx context.Context, id string, at, staleBefore time.Time) error
}

// UserEmailTokenRepository stores the mailed one-time links
// (user_email_tokens): sign-up activation and password reset.
type UserEmailTokenRepository interface {
	// Create inserts t after deleting the other unused tokens of the same
	// user and purpose, so only the latest mail works.
	Create(ctx context.Context, t *types.UserEmailToken) error
	// LatestCreatedAt returns when the last unused token of this user and
	// purpose was made (zero time when none): the resend cooldown.
	LatestCreatedAt(ctx context.Context, userID, purpose string) (time.Time, error)
	// FindByHash returns the token of this hash and purpose, used or not,
	// or nil when there is none.
	FindByHash(ctx context.Context, purpose, tokenHash string) (*types.UserEmailToken, error)
	// MarkUsed sets used_at once; false when it was already used (or gone).
	MarkUsed(ctx context.Context, id string, at time.Time) (bool, error)
	// DeleteExpired removes tokens that expired before `before`.
	DeleteExpired(ctx context.Context, before time.Time) (int64, error)
	// DeleteUnused removes every unused token of the user (all purposes):
	// the pending links stop working.
	DeleteUnused(ctx context.Context, userID string) error
	// LatestUnused returns the newest unused token of this user and
	// purpose, or nil.
	LatestUnused(ctx context.Context, userID, purpose string) (*types.UserEmailToken, error)
}
