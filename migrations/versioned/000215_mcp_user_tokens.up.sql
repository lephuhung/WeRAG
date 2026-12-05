-- Migration: 000215_mcp_user_tokens
-- Personal MCP tokens: a signed-in person connects an outside agent (Claude
-- Code, Cursor, ...) to the fixed /mcp surface with a bearer token of their
-- own. The token acts as that person (read-only retrieval tools), bound to
-- the organization it was created in (tenant_id; 0 = created as a Guest).
--
-- tenants.mcp_member_kb_access: the organization's switch "members may read
-- organization knowledge bases through MCP" (default off). Off, a personal
-- token reaches platform-public knowledge bases only.
DO $$ BEGIN RAISE NOTICE '[Migration 000215] Creating mcp_user_tokens, tenants.mcp_member_kb_access'; END $$;

CREATE TABLE IF NOT EXISTS mcp_user_tokens (
    id VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id VARCHAR(36) NOT NULL,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    name VARCHAR(255) NOT NULL DEFAULT '',
    token_hash VARCHAR(64) NOT NULL,
    token_hint VARCHAR(16) NOT NULL DEFAULT '',
    last_used_at TIMESTAMP WITH TIME ZONE,
    expires_at TIMESTAMP WITH TIME ZONE,
    revoked_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_user_tokens_token_hash ON mcp_user_tokens (token_hash);
CREATE INDEX IF NOT EXISTS idx_mcp_user_tokens_user_live
    ON mcp_user_tokens (user_id)
    WHERE revoked_at IS NULL;

COMMENT ON TABLE mcp_user_tokens IS 'Personal bearer tokens (mcpu_ prefix) for the /mcp surface; each acts as its user';
COMMENT ON COLUMN mcp_user_tokens.tenant_id IS 'Organization the token was created in; 0 when created as a Guest (public portal)';
COMMENT ON COLUMN mcp_user_tokens.token_hash IS 'SHA-256 hex of the bearer token; plaintext is shown once and never stored';
COMMENT ON COLUMN mcp_user_tokens.token_hint IS 'Leading characters of the token for display only';
COMMENT ON COLUMN mcp_user_tokens.revoked_at IS 'Set when the owner revokes the token or changes/resets the password';

ALTER TABLE tenants ADD COLUMN IF NOT EXISTS mcp_member_kb_access BOOLEAN NOT NULL DEFAULT false;
COMMENT ON COLUMN tenants.mcp_member_kb_access IS 'Members may read the organization''s knowledge bases through personal MCP tokens';
