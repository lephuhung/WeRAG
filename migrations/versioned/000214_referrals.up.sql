-- Migration: 000214_referrals
-- Referrals ("Giới thiệu", types/referral.go). Every account has one
-- referral code (created the first time it opens its referral page); a
-- later account bound to that code (at sign-up or within
-- referral.bind_days) earns its referrer a reward when its orders are paid.
-- The reward is a balance in VND that only pays the holder's own orders.
--
-- referral_codes: one code per account.
-- referrals: who referred whom; one referrer per account, never changed.
-- referral_ledger: every movement of a reward balance (signed amount_vnd):
--   earn (+, an order of a referee was paid), reversal (−, that order was
--   refunded), spend (−, an order of the holder used the balance), release
--   (+, that order was cancelled or expired), adjust (±, a SuperAdmin).
--   Balance = SUM(amount_vnd) per user. One earn and one reversal per order
--   (partial unique index); spend/release may repeat (an order reopened).
-- usage_orders.reward_vnd: the reward balance an order used (taken off its
--   total after the plan-change credit and the promo code).
DO $$ BEGIN RAISE NOTICE '[Migration 000214] Creating referral_codes, referrals, referral_ledger'; END $$;

CREATE TABLE IF NOT EXISTS referral_codes (
    user_id    VARCHAR(36) PRIMARY KEY,
    code       VARCHAR(16) NOT NULL UNIQUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS referrals (
    referee_user_id  VARCHAR(36) PRIMARY KEY,
    referrer_user_id VARCHAR(36) NOT NULL,
    code             VARCHAR(16) NOT NULL,
    source           VARCHAR(16) NOT NULL CHECK (source IN ('signup', 'manual')),
    created_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_referrals_referrer ON referrals (referrer_user_id);

CREATE TABLE IF NOT EXISTS referral_ledger (
    id              VARCHAR(36) PRIMARY KEY,
    user_id         VARCHAR(36) NOT NULL,
    kind            VARCHAR(16) NOT NULL CHECK (kind IN ('earn', 'reversal', 'spend', 'release', 'adjust')),
    amount_vnd      BIGINT      NOT NULL,
    order_id        VARCHAR(36) NULL,
    order_code      VARCHAR(24) NOT NULL DEFAULT '',
    referee_user_id VARCHAR(36) NULL,
    base_vnd        BIGINT      NOT NULL DEFAULT 0,
    rate_percent    INT         NOT NULL DEFAULT 0,
    note            TEXT        NOT NULL DEFAULT '',
    created_by      VARCHAR(36) NOT NULL DEFAULT '',
    created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_referral_ledger_user ON referral_ledger (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_referral_ledger_order ON referral_ledger (order_id) WHERE order_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_referral_ledger_referee ON referral_ledger (referee_user_id) WHERE referee_user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS ux_referral_ledger_order_kind ON referral_ledger (order_id, kind)
    WHERE kind IN ('earn', 'reversal');

ALTER TABLE usage_orders ADD COLUMN IF NOT EXISTS reward_vnd BIGINT NOT NULL DEFAULT 0;
