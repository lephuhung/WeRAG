package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

var (
	// errMCPTokenOrgUnavailable: the token's organization no longer serves
	// the person and they are not a Guest either.
	errMCPTokenOrgUnavailable = errors.New("mcp token organization unavailable")
	// errMCPTokenPortalUnavailable: the person is a Guest but no public
	// portal exists to serve them in.
	errMCPTokenPortalUnavailable = errors.New("public portal unavailable")
	// errMCPTokenUserInactive: the account is disabled, deleted or synthetic.
	errMCPTokenUserInactive = errors.New("account is disabled")
)

const mcpTokenOrgUnavailableMessage = "the organization this MCP token was created in is no longer available to you " +
	"(membership ended, or the organization is disabled); sign in on the web and create a new token. " +
	"A SuperAdmin's token works only inside an organization they are a member of."

// MCPUserTokenAuth authenticates the personal MCP surface (/mcp) with
// personal tokens only; MCPPersonalAuth adds OAuth access tokens.
func MCPUserTokenAuth(
	tokens interfaces.MCPUserTokenService,
	users interfaces.UserService,
	tenants interfaces.TenantService,
	members interfaces.TenantMemberService,
) gin.HandlerFunc {
	return MCPPersonalAuth(tokens, nil, users, tenants, members)
}

// MCPPersonalAuth authenticates the personal MCP surface (/mcp). The client
// presents "Authorization: Bearer mcpu_..." (a personal token) or
// "Bearer mcpa_..." (an OAuth access token from signing in; connect may be
// nil to accept personal tokens only). Either way the call then runs as
// that person — a human session with their membership role (or as a Guest
// in the public portal) and never any platform authority — and carries the
// token plus a synthetic endpoint limited to the personal read-only tools.
// An OAuth token is carried as an in-memory MCPUserToken of its grant
// (types.MCPUserTokenFromGrant), so what follows cannot tell them apart.
func MCPPersonalAuth(
	tokens interfaces.MCPUserTokenService,
	connect interfaces.MCPConnectService,
	users interfaces.UserService,
	tenants interfaces.TenantService,
	members interfaces.TenantMemberService,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		token := extractMCPEndpointToken(c)
		var tok *types.MCPUserToken
		var err error
		switch {
		case token != "" && strings.HasPrefix(token, types.MCPUserTokenPrefix) && tokens != nil:
			tok, err = tokens.Authenticate(ctx, token)
		case token != "" && strings.HasPrefix(token, types.MCPConnectAccessPrefix) && connect != nil:
			tok, err = connect.AuthenticateAccess(ctx, token, connect.Resource(c.Request))
		default:
			mcpPersonalUnauthorized(c, connect, "", "unauthorized: missing bearer token")
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, service.ErrMCPUserTokenExpired), errors.Is(err, service.ErrMCPConnectTokenExpired):
				mcpPersonalUnauthorized(c, connect, "invalid_token", "unauthorized: token expired")
			case errors.Is(err, service.ErrMCPUserTokenInvalid), errors.Is(err, service.ErrMCPConnectTokenInvalid):
				mcpPersonalUnauthorized(c, connect, "invalid_token", "unauthorized: invalid token")
			default:
				logger.Warnf(ctx, "[mcp-user-token] auth lookup failed: %v", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "authentication unavailable"})
				c.Abort()
			}
			return
		}
		// Loaded on every call, so a disabled or deleted account stops at once.
		user, err := users.GetUserByID(ctx, tok.UserID)
		if err != nil || user == nil || !user.IsActive {
			mcpPersonalUnauthorized(c, connect, "invalid_token", "unauthorized: "+errMCPTokenUserInactive.Error())
			return
		}
		// From the row just read (a lost role counts at once); a copy, so a
		// cached token value is never changed. Read by billing and by the
		// personal KB scope (the members' MCP switch does not narrow a
		// SuperAdmin's own organization); it grants no platform authority.
		billed := *tok
		billed.OwnerIsSystemAdmin = user.IsSystemAdmin
		tok = &billed
		session, err := resolveMCPUserTokenSession(ctx, tenants, members, tok, user)
		if err != nil {
			switch {
			case errors.Is(err, errMCPTokenOrgUnavailable) && tok.OAuthGrantID != "":
				// 401 + invalid_token, not 403: an OAuth client recovers
				// only by signing in again, which a 401 starts.
				mcpPersonalUnauthorized(c, connect, "invalid_token", mcpGrantOrgUnavailableMessage)
				return
			case errors.Is(err, errMCPTokenOrgUnavailable):
				c.JSON(http.StatusForbidden, gin.H{"error": mcpTokenOrgUnavailableMessage})
			case errors.Is(err, errMCPTokenUserInactive):
				mcpPersonalUnauthorized(c, connect, "invalid_token", "unauthorized: "+err.Error())
				return
			case errors.Is(err, errMCPTokenPortalUnavailable):
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "public portal unavailable"})
			default:
				logger.Warnf(ctx, "[mcp-user-token] session lookup failed for token %s: %v", tok.ID, err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "authentication unavailable"})
			}
			c.Abort()
			return
		}
		if session.Extra == nil {
			session.Extra = map[types.ContextKey]any{}
		}
		session.Extra[types.MCPUserTokenContextKey] = tok
		session.Extra[types.MCPEndpointContextKey] = types.MCPUserTokenEndpoint(tok, session.TenantID)
		applyAuthSession(c, session)
		c.Next()
	}
}

const mcpGrantOrgUnavailableMessage = "the organization this app was connected in is no longer available to you " +
	"(membership ended, or the organization is disabled); connect the app again."

// mcpPersonalUnauthorized answers 401 with the challenge that starts OAuth
// discovery (RFC 9728 §5.1): resource_metadata points at our protected
// resource metadata, built from the same public origin as the metadata.
func mcpPersonalUnauthorized(c *gin.Context, connect interfaces.MCPConnectService, oauthError, msg string) {
	challenge := `Bearer realm="weknora-mcp"`
	if connect != nil {
		if origin := connect.PublicOrigin(c.Request); origin != "" {
			challenge += `, resource_metadata="` + origin + `/.well-known/oauth-protected-resource/mcp"` +
				`, scope="` + types.MCPConnectScope + `"`
		}
	}
	if oauthError != "" {
		challenge += `, error="` + oauthError + `"`
	}
	c.Header("WWW-Authenticate", challenge)
	c.JSON(http.StatusUnauthorized, gin.H{"error": msg})
	c.Abort()
}

// resolveMCPUserTokenSession decides who a personal-token call runs as:
//
//   - the token's organization, when the person still holds an active
//     membership there and it is a live, visible organization: a human
//     session with the membership role;
//   - otherwise, when the person is a Guest: the public portal, no role,
//     exactly as attachPublicPortalGuest builds it;
//   - otherwise errMCPTokenOrgUnavailable (a new token is needed).
//
// The session is always a human one (web principal, real user, no API-key
// scope) so DecideKB treats the caller as the person, but SystemAdmin and
// LegalUploader are always false and the user copy carries no platform
// flags: a SuperAdmin's token resolves KBs with its membership role like
// anyone's (only the members' MCP switch is lifted for its own
// organization, see mcpserver.personalOrgTenantID).
func resolveMCPUserTokenSession(
	ctx context.Context,
	tenants interfaces.TenantService,
	members interfaces.TenantMemberService,
	tok *types.MCPUserToken,
	user *types.User,
) (authSession, error) {
	if tok == nil || user == nil || !user.IsActive || user.ID != tok.UserID || types.IsSyntheticUserID(user.ID) {
		return authSession{}, errMCPTokenUserInactive
	}
	if tenants == nil || members == nil {
		return authSession{}, errors.New("tenant or member service missing")
	}
	person := mcpTokenPerson(user)
	if tok.TenantID != 0 {
		m, err := members.GetMembership(ctx, user.ID, tok.TenantID)
		if err != nil {
			return authSession{}, fmt.Errorf("membership of %s in %d: %w", user.ID, tok.TenantID, err)
		}
		if m != nil && m.Status == types.TenantMemberStatusActive {
			tenant, err := tenants.GetTenantByID(ctx, tok.TenantID)
			// Only a missing (deleted) organization falls through to the
			// Guest check; a failed lookup must not advise a new token.
			if err != nil && !errors.Is(err, apprepo.ErrTenantNotFound) {
				return authSession{}, fmt.Errorf("organization %d: %w", tok.TenantID, err)
			}
			if err == nil && tenant != nil && !tenant.IsHiddenTenant() && !tenantInactive(tenant) {
				return authSession{
					User:      person,
					Principal: types.Principal{Type: types.PrincipalWebUser, ID: user.ID},
					TenantID:  tenant.ID,
					Tenant:    tenant,
					Role:      m.Role,
				}, nil
			}
		}
	}
	// The real flags decide: a SuperAdmin is never a Guest. A failed lookup
	// is an error here, not "not a Guest" (that would advise a new token).
	guest, err := guestStatus(ctx, user, members, tenants)
	if err != nil {
		return authSession{}, err
	}
	if guest {
		resolver, ok := tenants.(interfaces.PublicPortalResolver)
		if !ok {
			return authSession{}, errMCPTokenPortalUnavailable
		}
		portal, err := resolver.GetPublicPortal(ctx)
		if err != nil || portal == nil {
			return authSession{}, errMCPTokenPortalUnavailable
		}
		return publicPortalGuestSession(portal, person), nil
	}
	return authSession{}, errMCPTokenOrgUnavailable
}

// mcpTokenPerson copies user without platform authority, so code reading the
// user row from the context cannot widen a personal-token call either.
func mcpTokenPerson(user *types.User) *types.User {
	cp := *user
	cp.IsSystemAdmin = false
	cp.CanAccessAllTenants = false
	cp.CanUploadLegalDocuments = false
	return &cp
}

func tenantInactive(t *types.Tenant) bool {
	return strings.EqualFold(t.Status, "inactive") || strings.EqualFold(t.Status, "disabled")
}
