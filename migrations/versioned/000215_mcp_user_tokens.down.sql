ALTER TABLE tenants DROP COLUMN IF EXISTS mcp_member_kb_access;
DROP INDEX IF EXISTS idx_mcp_user_tokens_user_live;
DROP INDEX IF EXISTS idx_mcp_user_tokens_token_hash;
DROP TABLE IF EXISTS mcp_user_tokens;
