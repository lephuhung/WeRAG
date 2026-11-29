-- Sign-in sessions (devices) of the auth tokens: the pairs of one sign-in
-- share session_id (a login mints it, refreshes carry it on), the device
-- that minted the row, and when it was last used. Older rows keep '' and
-- count as a session of their own.
ALTER TABLE auth_tokens ADD COLUMN IF NOT EXISTS session_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE auth_tokens ADD COLUMN IF NOT EXISTS user_agent VARCHAR(512) NOT NULL DEFAULT '';
ALTER TABLE auth_tokens ADD COLUMN IF NOT EXISTS ip_address VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE auth_tokens ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMP WITH TIME ZONE;

CREATE INDEX IF NOT EXISTS idx_auth_tokens_session_id ON auth_tokens(session_id) WHERE session_id <> '';

COMMENT ON COLUMN auth_tokens.session_id IS 'Sign-in session shared by a login''s token pair and the pairs its refreshes mint ('''' = row predates sessions)';
COMMENT ON COLUMN auth_tokens.user_agent IS 'User-Agent of the request that minted the token';
COMMENT ON COLUMN auth_tokens.ip_address IS 'Client IP of the request that minted the token';
COMMENT ON COLUMN auth_tokens.last_used_at IS 'Last refresh (refresh token) or last request, throttled (access token)';
