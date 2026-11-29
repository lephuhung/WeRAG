-- Migration: 000210_user_last_login
-- users.last_login_at: when the account last signed in (password form incl.
-- the two-factor step, OIDC, browser device login of the Word add-in, the
-- automatic sign-in after registering by invitation). A refresh of the
-- token pair is not a sign-in and does not move it. Shown to SuperAdmin in
-- the user list ("Đăng nhập gần nhất"). NULL = never signed in (or nothing
-- recorded before this migration).
--
-- Written only by a targeted UPDATE (userRepository.RecordLogin);
-- UpdateUser never saves it, so a stale whole-row save cannot move it back.
--
-- Backfill, best effort: a sign-in time is not stored before this
-- migration, so the value is the latest of
--   * the audit row of a successful sign-in (auth.login_succeeded, tenant 0;
--     only as old as audit retention);
--   * the first token minted in each sign-in session of auth_tokens
--     (refreshes carry session_id on); a row older than sessions
--     (session_id = '') counts by itself, so for those the value may be the
--     last token minted (a refresh), not the sign-in. Expired tokens that
--     were cleaned up leave nothing; such accounts stay NULL.
DO $$ BEGIN RAISE NOTICE '[Migration 000210] users.last_login_at'; END $$;

ALTER TABLE users ADD COLUMN IF NOT EXISTS last_login_at TIMESTAMP WITH TIME ZONE NULL;

WITH session_starts AS (
    SELECT user_id, MIN(created_at) AS started_at
    FROM auth_tokens
    WHERE session_id <> ''
    GROUP BY user_id, session_id
    UNION ALL
    SELECT user_id, created_at AS started_at
    FROM auth_tokens
    WHERE session_id = ''
    UNION ALL
    SELECT target_user_id AS user_id, created_at AS started_at
    FROM audit_logs
    WHERE tenant_id = 0 AND action = 'auth.login_succeeded' AND outcome = 'success'
      AND target_user_id <> ''
),
latest AS (
    SELECT user_id, MAX(started_at) AS at
    FROM session_starts
    WHERE started_at IS NOT NULL
    GROUP BY user_id
)
UPDATE users u
SET last_login_at = latest.at
FROM latest
WHERE u.id = latest.user_id AND u.last_login_at IS NULL;

COMMENT ON COLUMN users.last_login_at IS 'Last successful sign-in (not token refresh); NULL = never / unknown';
