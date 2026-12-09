-- Migration: 000218_user_notification_expiry
-- A notification may expire: after expires_at it leaves the bell list and
-- the unread count (and is purged like a read one). First users: the
-- organization invitation notices, valid 3 days like the invitation.
DO $$ BEGIN RAISE NOTICE '[Migration 000218] Adding user_notifications.expires_at'; END $$;

ALTER TABLE user_notifications ADD COLUMN IF NOT EXISTS expires_at TIMESTAMP WITH TIME ZONE NULL;

CREATE INDEX IF NOT EXISTS idx_user_notifications_expires_at
    ON user_notifications (expires_at) WHERE expires_at IS NOT NULL;
