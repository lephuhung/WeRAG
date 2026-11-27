DROP INDEX IF EXISTS idx_user_notifications_expires_at;
ALTER TABLE user_notifications DROP COLUMN IF EXISTS expires_at;
