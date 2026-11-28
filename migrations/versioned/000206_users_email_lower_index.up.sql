-- Migration: 000206_users_email_lower_index
-- GetUserByEmail matches LOWER(email) (sign-up stores addresses lower-cased,
-- phones capitalise the first letter at login); this index keeps that
-- lookup indexed.
DO $$ BEGIN RAISE NOTICE '[Migration 000206] idx_users_email_lower'; END $$;

CREATE INDEX IF NOT EXISTS idx_users_email_lower ON users (LOWER(email));
