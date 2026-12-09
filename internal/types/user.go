package types

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
)

// UserPreferences holds per-user preferences persisted server-side
// so they sync across devices/browsers. Fields are pointers so we can
// distinguish "client didn't send this key" (leave existing value alone)
// from "client explicitly set false" — the partial-update merge in
// UpdateUserPreferences relies on this.
//
// Adding a new preference key:
//  1. Add a *T field below + JSON tag (snake_case, must match the front-end key).
//  2. Extend the merge logic in service.UserService.UpdateUserPreferences.
//  3. Surface the new knob in the frontend settings store.
//
// No DB DDL is required — preferences is a single jsonb column.
type UserPreferences struct {
	// BrowserSearchInstructions customizes browser search for this user. Nil/empty uses the platform default.
	BrowserSearchInstructions *string `json:"browser_search_instructions,omitempty"`

	// LastActiveTenantID remembers the last organization the user actively
	// switched into, so a fresh login (new device, cleared browser, new
	// refresh token) lands them back in that organization instead of always
	// bouncing to their home organization. Written by the SPA's preferences
	// PUT and by service-level SwitchTenant (including when switching
	// home, which stores the home ID). Login / RefreshToken validate that
	// the organization still exists and the user still has an active membership
	// (or is a SuperAdmin) before honouring this preference; an
	// invalid pointer is best-effort cleared and the user falls back to
	// home. Refresh JWT claims have no tenant_id, so RefreshToken
	// re-resolves from this field.
	//
	// nil  = no preference (use user.TenantID, i.e. home)
	// *0   = "clear preference" sentinel for the partial-update endpoint
	//        (UpdateUserPreferences turns this into nil). Otherwise treat
	//        a stored *0 the same as nil.
	// *N   = preferred organization id.
	LastActiveTenantID *uint64 `json:"last_active_tenant_id,omitempty"`

	// OidcOnlyLogin is set server-side when an account is auto-provisioned
	// via OIDC with a random password the user never received. The profile
	// UI hides self-service password rotation until the user sets a known
	// password via ChangePassword (which clears this flag).
	OidcOnlyLogin *bool `json:"oidc_only_login,omitempty"`

	// Language is the UI locale this user last picked (e.g. "en", "vi").
	// Persisted so the choice follows the account across browsers and
	// devices instead of living in one browser's localStorage.
	Language *string `json:"language,omitempty"`

	// WorkUnit is the user's agency or unit (đơn vị công tác), free text.
	// ProvinceID is the vbpl.vn unit ID of their province (types.Provinces).
	// Both reach the assistant as user context; the province is the default
	// for local document numbers every province reuses. "" clears.
	WorkUnit   *string `json:"work_unit,omitempty"`
	ProvinceID *string `json:"province_id,omitempty"`
}

// Value implements driver.Valuer so GORM persists UserPreferences as
// JSON text (Postgres jsonb column / SQLite TEXT). Empty struct serialises
// to "{}", matching the NOT NULL DEFAULT '{}' column constraint.
func (p UserPreferences) Value() (driver.Value, error) {
	return json.Marshal(p)
}

// Scan implements sql.Scanner so GORM can hydrate UserPreferences back
// from the underlying column. Accept []byte (Postgres jsonb / SQLite blob)
// and string (some drivers hand TEXT as string) for portability.
func (p *UserPreferences) Scan(value interface{}) error {
	if value == nil {
		*p = UserPreferences{}
		return nil
	}
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return errors.New("UserPreferences.Scan: unsupported type")
	}
	if len(data) == 0 {
		*p = UserPreferences{}
		return nil
	}
	return json.Unmarshal(data, p)
}

// User represents a user in the system
type User struct {
	// Unique identifier of the user
	ID string `json:"id"         gorm:"type:varchar(36);primaryKey"`
	// Username of the user
	Username string `json:"username"   gorm:"type:varchar(100);uniqueIndex;not null"`
	// Email address of the user
	Email string `json:"email"      gorm:"type:varchar(255);uniqueIndex;not null"`
	// Hashed password of the user
	PasswordHash string `json:"-"          gorm:"type:varchar(255);not null"`
	// Avatar URL of the user
	Avatar string `json:"avatar"     gorm:"type:varchar(500)"`
	// Organization ID that the user belongs to
	TenantID uint64 `json:"tenant_id"  gorm:"index"`
	// Whether the user is active
	IsActive bool `json:"is_active"  gorm:"default:true"`
	// Whether the user can access all organizations (cross-organization access)
	CanAccessAllTenants bool `json:"can_access_all_tenants" gorm:"default:false"`
	// Whether the user is a system administrator (independent of organization roles)
	IsSystemAdmin bool `json:"is_system_admin" gorm:"default:false;index"`
	// Whether the user may upload legal documents from an external source
	// (docs/legal-document-feed-spec.md §9): the push endpoint, the queue of
	// legal-document requests, and closing a request as added. It grants no
	// other authority — no knowledge-base access, no review, no configuration.
	CanUploadLegalDocuments bool `json:"can_upload_legal_documents" gorm:"default:false"`
	// Per-user UI/feature preferences.
	// Stored as JSON (jsonb on Postgres, TEXT on SQLite) via the
	// driver.Valuer / sql.Scanner methods on UserPreferences.
	Preferences UserPreferences `json:"preferences" gorm:"type:jsonb;not null;default:'{}'"`
	// Base32 TOTP secret for two-factor authentication. Written by the
	// 2FA setup endpoint while enrolment is still pending; only honoured
	// once TwoFactorEnabled is true. Never serialised.
	TOTPSecret string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	// Whether TOTP two-factor authentication is enforced at login.
	TwoFactorEnabled bool `json:"two_factor_enabled" gorm:"not null;default:false"`
	// JSON array of bcrypt hashes of the one-time recovery codes minted
	// when 2FA was enabled. Empty when no codes are minted or all used.
	TwoFactorRecoveryCodes string `json:"-" gorm:"type:text;not null;default:''"`
	// EmailVerifiedAt is when the user proved the address (activation link
	// or password reset by mail). nil = not yet; Login refuses the account
	// while auth.email_verification_required is on (migration 000205).
	EmailVerifiedAt *time.Time `json:"email_verified_at"`
	// TermsAcceptedAt / TermsVersion record the consent given at sign-up
	// to the terms of use and the privacy policy (TermsVersion names the
	// version of those pages). nil/"" for accounts made by an
	// administrator, through OIDC, or before migration 000209.
	TermsAcceptedAt *time.Time `json:"terms_accepted_at"`
	TermsVersion    string     `json:"terms_version"    gorm:"type:varchar(32);not null;default:''"`
	// LastLoginAt is the last successful sign-in (password incl. the
	// two-factor step, OIDC, device login, register-by-invite); a token
	// refresh does not move it. nil = never (migration 000210). Written only
	// by UserRepository.RecordLogin, never by UpdateUser; shown to
	// SuperAdmin only, so it stays out of the JSON of the user object.
	LastLoginAt *time.Time `json:"-"`
	// Creation time of the user
	CreatedAt time.Time `json:"created_at"`
	// Last updated time of the user
	UpdatedAt time.Time `json:"updated_at"`
	// Deletion time of the user
	DeletedAt gorm.DeletedAt `json:"deleted_at" gorm:"index"`

	// Association relationship, not stored in the database
	Tenant *Tenant `json:"tenant,omitempty" gorm:"foreignKey:TenantID"`
}

// AuthToken represents an authentication token
type AuthToken struct {
	// Unique identifier of the token
	ID string `json:"id"         gorm:"type:varchar(36);primaryKey"`
	// User ID that owns this token
	UserID string `json:"user_id"    gorm:"type:varchar(36);index;not null"`
	// Token value (JWT or other format)
	Token string `json:"token"      gorm:"type:text;not null"`
	// Token type (access_token, refresh_token)
	TokenType string `json:"token_type" gorm:"type:varchar(50);not null"`
	// Token expiration time
	ExpiresAt time.Time `json:"expires_at"`
	// Whether the token is revoked
	IsRevoked bool `json:"is_revoked" gorm:"default:false"`
	// SessionID groups the token pairs of one sign-in: the pair a login
	// mints and every pair its refreshes make share it (migration 000207;
	// "" on older rows, whose session is the row itself — SessionKey).
	SessionID string `json:"session_id" gorm:"type:varchar(36);not null;default:'';index"`
	// UserAgent / IPAddress: the device of the request that minted the row.
	UserAgent string `json:"user_agent" gorm:"type:varchar(512);not null;default:''"`
	IPAddress string `json:"ip_address" gorm:"type:varchar(64);not null;default:''"`
	// LastUsedAt: last refresh (refresh rows) or last request, at most every
	// few minutes (access rows); nil when never used since it was minted.
	LastUsedAt *time.Time `json:"last_used_at"`
	// Creation time of the token
	CreatedAt time.Time `json:"created_at"`
	// Last updated time of the token
	UpdatedAt time.Time `json:"updated_at"`

	// Association relationship
	User *User `json:"user,omitempty" gorm:"foreignKey:UserID"`
}

// LoginRequest represents a login request
type LoginRequest struct {
	Email    string `json:"email"    binding:"required,email"`
	Password string `json:"password" binding:"required,min=6"`
	// TwoFactorCode is the 6-digit TOTP code (or a one-time recovery code)
	// required when the account has 2FA enabled. Empty for accounts
	// without 2FA.
	TwoFactorCode string `json:"two_factor_code"`
}

type OIDCAuthURLResponse struct {
	Success             bool   `json:"success"`
	ProviderDisplayName string `json:"provider_display_name,omitempty"`
	AuthorizationURL    string `json:"authorization_url,omitempty"`
	State               string `json:"state,omitempty"`
	// Nonce is bound to an HttpOnly cookie on /auth/oidc/url and verified
	// on callback; omitted from JSON so clients cannot replay it alone.
	Nonce string `json:"-"`
}

type OIDCConfigResponse struct {
	Success             bool   `json:"success"`
	Enabled             bool   `json:"enabled"`
	ProviderDisplayName string `json:"provider_display_name,omitempty"`
}

type OIDCCallbackResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	User    *User  `json:"user,omitempty"`
	// Tenant carries the active tenant for the issued token. The field
	// name is preserved for backward compatibility with existing frontend
	// OIDC callback handling; LoginResponse uses ActiveTenant for the
	// same data.
	Tenant *Tenant `json:"tenant,omitempty"`
	// Memberships mirrors LoginResponse.Memberships so the OIDC flow
	// produces the same role information available to password logins.
	// Always populated (length >= 1 for an authenticated user).
	Memberships  []Membership `json:"memberships"`
	Token        string       `json:"token,omitempty"`
	RefreshToken string       `json:"refresh_token,omitempty"`
	IsNewUser    bool         `json:"is_new_user,omitempty"`
}

type OIDCUserInfo struct {
	Subject  string                 `json:"subject,omitempty"`
	Username string                 `json:"username,omitempty"`
	Email    string                 `json:"email,omitempty"`
	Claims   map[string]interface{} `json:"claims,omitempty"`
}

// RegisterRequest represents a registration request
type RegisterRequest struct {
	Username string `json:"username" binding:"required,min=2,max=50"`
	Email    string `json:"email"    binding:"required,email"`
	Password string `json:"password" binding:"required,min=6"`
	// AcceptTerms is the sign-up consent checkbox; the public sign-up and
	// register-by-invite refuse the request without it. When true the
	// account records the time and TermsVersion.
	AcceptTerms bool `json:"accept_terms"`
	// EmailVerified marks the address as already proven (an administrator
	// typed it, an OIDC provider vouched for it, or verification is off).
	// Never read from the request body: the public sign-up decides it.
	EmailVerified bool `json:"-"`
	// ReferralCode (optional): the referral code of the link the person
	// came by. An unknown, own or disabled code never fails the sign-up.
	ReferralCode string `json:"referral_code" binding:"omitempty,max=32"`
}

// AdminCreateUserRequest is the payload for a SystemAdmin provisioning a
// new local user via POST /api/v1/system/admin/users/create.
//
// Password is optional: when absent (or null), the service generates a
// random one and returns it exactly once. Any provided value, the
// empty string included, is subject to the password policy.
type AdminCreateUserRequest struct {
	Username string  `json:"username" binding:"required,min=2,max=50"`
	Email    string  `json:"email"    binding:"required,email"`
	Password *string `json:"password"`
}

// LoginResponse represents a login response
type LoginResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	// TwoFactorRequired is true when the credentials were correct but the
	// account has 2FA enabled and no/invalid code was supplied. The
	// frontend must prompt for a 6-digit code and retry with
	// two_factor_code set. No tokens are issued in that response.
	TwoFactorRequired bool `json:"two_factor_required,omitempty"`
	// EmailVerificationRequired is true when the credentials were correct
	// but the address of the account has not been confirmed yet (the
	// activation mail). No tokens are issued; the client offers a resend.
	EmailVerificationRequired bool  `json:"email_verification_required,omitempty"`
	User                      *User `json:"user,omitempty"`
	// ActiveTenant is the organization whose ID is encoded in the issued JWT;
	// future requests are scoped to it until the client calls /auth/switch-tenant.
	// Defaults to the user's home organization on a fresh login.
	ActiveTenant *Tenant `json:"active_tenant,omitempty"`
	// Memberships lists every organization the user can authenticate into,
	// along with their role in each. Always populated (length 1 for users
	// who only belong to their home organization) so frontends can render an
	// organization switcher without a follow-up request. Serialised without
	// omitempty so the field is always present as a JSON array (possibly
	// empty) — the "always populated" contract relies on the server side
	// guaranteeing a non-nil slice.
	Memberships  []Membership `json:"memberships"`
	Token        string       `json:"token,omitempty"`
	RefreshToken string       `json:"refresh_token,omitempty"`
}

// RegisterResponse represents a registration response
type RegisterResponse struct {
	Success bool    `json:"success"`
	Message string  `json:"message,omitempty"`
	User    *User   `json:"user,omitempty"`
	Tenant  *Tenant `json:"tenant,omitempty"`
	// EmailVerificationRequired: an activation mail was sent and the account
	// cannot sign in before the link in it is opened.
	EmailVerificationRequired bool `json:"email_verification_required,omitempty"`
}

// UserInfo represents user information for API responses
type UserInfo struct {
	ID                  string          `json:"id"`
	Username            string          `json:"username"`
	Email               string          `json:"email"`
	Avatar              string          `json:"avatar"`
	TenantID            uint64          `json:"tenant_id"`
	IsActive            bool            `json:"is_active"`
	CanAccessAllTenants bool            `json:"can_access_all_tenants"`
	IsSystemAdmin       bool            `json:"is_system_admin"`
	Preferences         UserPreferences `json:"preferences"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

// ToUserInfo converts User to UserInfo (without sensitive data)
func (u *User) ToUserInfo() *UserInfo {
	return &UserInfo{
		ID:                  u.ID,
		Username:            u.Username,
		Email:               u.Email,
		Avatar:              u.Avatar,
		TenantID:            u.TenantID,
		IsActive:            u.IsActive,
		CanAccessAllTenants: u.CanAccessAllTenants,
		IsSystemAdmin:       u.IsSystemAdmin,
		Preferences:         u.Preferences,
		CreatedAt:           u.CreatedAt,
		UpdatedAt:           u.UpdatedAt,
	}
}
