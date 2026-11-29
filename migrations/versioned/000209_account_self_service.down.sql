ALTER TABLE user_email_tokens DROP COLUMN IF EXISTS pending_email;
ALTER TABLE users DROP COLUMN IF EXISTS terms_version;
ALTER TABLE users DROP COLUMN IF EXISTS terms_accepted_at;
