-- Migration: 000205_user_email_verification
-- Email ownership for local accounts.
--
-- users.email_verified_at: when the user proved the address (clicked the
-- link mailed at sign-up, or reset the password through a mailed link).
-- NULL = not verified yet; Login refuses the account while
-- auth.email_verification_required is on. Accounts that already exist
-- are grandfathered (set to their creation time): they were created
-- before the check, often by an administrator.
--
-- user_email_tokens: the one-time links. The mail carries the random
-- token, the row keeps only its SHA-256 (a database read-out cannot be
-- replayed). purpose = 'verify' (sign-up) or 'reset' (forgotten
-- password); used_at is set once, expired rows are purged on use.
DO $$ BEGIN RAISE NOTICE '[Migration 000205] users.email_verified_at + user_email_tokens'; END $$;

ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified_at TIMESTAMP WITH TIME ZONE NULL;
UPDATE users SET email_verified_at = COALESCE(created_at, CURRENT_TIMESTAMP) WHERE email_verified_at IS NULL;

CREATE TABLE IF NOT EXISTS user_email_tokens (
    id          VARCHAR(36)  PRIMARY KEY,
    user_id     VARCHAR(36)  NOT NULL,
    purpose     VARCHAR(16)  NOT NULL,
    token_hash  VARCHAR(64)  NOT NULL,
    email       VARCHAR(255) NOT NULL DEFAULT '',
    expires_at  TIMESTAMP WITH TIME ZONE NOT NULL,
    used_at     TIMESTAMP WITH TIME ZONE NULL,
    created_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_user_email_tokens_hash ON user_email_tokens (token_hash);
CREATE INDEX IF NOT EXISTS idx_user_email_tokens_user_purpose ON user_email_tokens (user_id, purpose);
