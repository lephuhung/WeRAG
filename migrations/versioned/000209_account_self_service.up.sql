-- Migration: 000209_account_self_service
-- Self-service account rights (Decree 13/2023/NĐ-CP): consent to the terms,
-- and changing the sign-in address by a mailed link.
--
-- users.terms_accepted_at / terms_version: when the person ticked "Tôi đồng
-- ý với Điều khoản sử dụng và Chính sách bảo mật" at sign-up, and which
-- version of the pages that was (types.TermsVersion). NULL for accounts
-- created before this migration, by an administrator or through OIDC.
--
-- user_email_tokens.pending_email: the new address of a 'change_email'
-- link. The link is mailed to that address; confirming it moves the account
-- there. '' for the other purposes.
DO $$ BEGIN RAISE NOTICE '[Migration 000209] users.terms_accepted_at/terms_version + user_email_tokens.pending_email'; END $$;

ALTER TABLE users ADD COLUMN IF NOT EXISTS terms_accepted_at TIMESTAMP WITH TIME ZONE NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS terms_version VARCHAR(32) NOT NULL DEFAULT '';

ALTER TABLE user_email_tokens ADD COLUMN IF NOT EXISTS pending_email VARCHAR(255) NOT NULL DEFAULT '';
