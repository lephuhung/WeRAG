-- Migration: 000216_mcp_connect_oauth
-- OAuth 2.1 sign-in for the personal /mcp surface ("MCP connect"): an MCP
-- client registers (or names a client metadata document URL), the person
-- consents on the web page /oauth/authorize, and the client exchanges a
-- single-use code (PKCE S256) for an access token (mcpa_, 1 h) and a
-- refresh token (mcpr_, 90 days, rotated on every use). On /mcp the access
-- token acts exactly like the person's personal token (mcp_user_tokens),
-- bound to the organization chosen at consent (tenant_id; 0 = Guest), but
-- it never counts toward the personal-token limit.
--
-- Separate from mcp_oauth_tokens, which stores tokens of the outbound MCP
-- client feature (WeKnora signing in to other MCP servers).
-- Every secret (code, access, refresh token) is stored as a SHA-256 hex.
DO $$ BEGIN RAISE NOTICE '[Migration 000216] Creating mcp_connect_clients, mcp_connect_codes, mcp_connect_grants, mcp_connect_tokens'; END $$;

CREATE TABLE IF NOT EXISTS mcp_connect_clients (
    id VARCHAR(64) PRIMARY KEY,
    client_name VARCHAR(200) NOT NULL DEFAULT '',
    redirect_uris JSONB NOT NULL DEFAULT '[]',
    first_grant_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_mcp_connect_clients_unused
    ON mcp_connect_clients (created_at)
    WHERE first_grant_at IS NULL;

COMMENT ON TABLE mcp_connect_clients IS 'Dynamically registered public OAuth clients (RFC 7591) of /mcp; metadata-document clients are not stored';
COMMENT ON COLUMN mcp_connect_clients.id IS 'client_id (mcpc_ prefix)';
COMMENT ON COLUMN mcp_connect_clients.first_grant_at IS 'First grant issued to the client; registrations never used are pruned after 7 days';

CREATE TABLE IF NOT EXISTS mcp_connect_codes (
    id VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    code_hash VARCHAR(64) NOT NULL,
    client_id TEXT NOT NULL,
    client_name VARCHAR(200) NOT NULL DEFAULT '',
    redirect_uri TEXT NOT NULL,
    code_challenge VARCHAR(128) NOT NULL,
    resource TEXT NOT NULL,
    scope VARCHAR(200) NOT NULL DEFAULT '',
    user_id VARCHAR(36) NOT NULL,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    used_at TIMESTAMP WITH TIME ZONE,
    replayed_at TIMESTAMP WITH TIME ZONE,
    grant_id VARCHAR(36) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_connect_codes_code_hash ON mcp_connect_codes (code_hash);
CREATE INDEX IF NOT EXISTS idx_mcp_connect_codes_expires ON mcp_connect_codes (expires_at);
CREATE INDEX IF NOT EXISTS idx_mcp_connect_codes_user ON mcp_connect_codes (user_id);

COMMENT ON TABLE mcp_connect_codes IS 'Single-use OAuth authorization codes of /mcp (TTL 5 min), bound to client, redirect URI, PKCE challenge, resource, person and organization';
COMMENT ON COLUMN mcp_connect_codes.code_hash IS 'SHA-256 hex of the code; the code itself is only in the redirect';
COMMENT ON COLUMN mcp_connect_codes.used_at IS 'First exchange attempt; the code is spent from then on';
COMMENT ON COLUMN mcp_connect_codes.replayed_at IS 'A later exchange attempt: the grant the first one issued is revoked';
COMMENT ON COLUMN mcp_connect_codes.grant_id IS 'Grant issued by the first exchange; empty when none';

CREATE TABLE IF NOT EXISTS mcp_connect_grants (
    id VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id VARCHAR(36) NOT NULL,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    client_id TEXT NOT NULL,
    client_name VARCHAR(200) NOT NULL DEFAULT '',
    redirect_uri TEXT NOT NULL,
    resource TEXT NOT NULL,
    scope VARCHAR(200) NOT NULL DEFAULT '',
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    last_used_at TIMESTAMP WITH TIME ZONE,
    revoked_at TIMESTAMP WITH TIME ZONE,
    revoked_reason VARCHAR(32) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_mcp_connect_grants_user ON mcp_connect_grants (user_id);

COMMENT ON TABLE mcp_connect_grants IS 'One consent = one connected app: person, organization, client; revoking it ends every token under it';
COMMENT ON COLUMN mcp_connect_grants.tenant_id IS 'Organization the access is bound to; 0 when approved as a Guest (public portal)';
COMMENT ON COLUMN mcp_connect_grants.expires_at IS 'Expiry of the newest refresh token; past it the grant is dead';
COMMENT ON COLUMN mcp_connect_grants.revoked_reason IS 'user, password, client_revoked, code_replay or refresh_reuse';

CREATE TABLE IF NOT EXISTS mcp_connect_tokens (
    id VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    token_hash VARCHAR(64) NOT NULL,
    grant_id VARCHAR(36) NOT NULL REFERENCES mcp_connect_grants (id) ON DELETE CASCADE,
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('access', 'refresh')),
    audience TEXT NOT NULL,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    rotated_at TIMESTAMP WITH TIME ZONE,
    revoked_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_connect_tokens_token_hash ON mcp_connect_tokens (token_hash);
CREATE INDEX IF NOT EXISTS idx_mcp_connect_tokens_grant ON mcp_connect_tokens (grant_id);

COMMENT ON TABLE mcp_connect_tokens IS 'OAuth access (mcpa_) and refresh (mcpr_) tokens of /mcp; one lookup by hash joined to the grant';
COMMENT ON COLUMN mcp_connect_tokens.token_hash IS 'SHA-256 hex of the token; plaintext is sent once and never stored';
COMMENT ON COLUMN mcp_connect_tokens.audience IS 'Resource the token was issued for (<public origin>/mcp); checked on every /mcp call';
COMMENT ON COLUMN mcp_connect_tokens.rotated_at IS 'Refresh tokens: when exchanged; a second use revokes the grant';
