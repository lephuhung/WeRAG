-- Migration: 000211_usage_refunds
-- Refunds of paid orders (types/usage_refund.go). The amount is computed by
-- the system pro rata to the tokens used, a SuperAdmin approves, the money
-- is then HELD until the requester gives payout details in the refund
-- thread and a SuperAdmin marks the transfer made outside the system.
--
-- usage_refunds: one row per refund; orders stay immutable (the refund
-- points at its order). At most one open refund (requested or
-- awaiting_payout_info) per order, enforced by a partial unique index.
-- breakdown is the computation (paid, tokens included/used, ratio, amount)
-- as of the request, then as of the approval.
--
-- usage_orders.refund_id / refunded_at: set when a SuperAdmin approves a
-- refund that takes back what the order bought (the plan order and the
-- add-on / seat orders refunded with it). The order stays 'paid'; credit
-- and the refund checks skip refunded orders.
--
-- usage_refund_messages: the thread between the requester's side and the
-- SuperAdmins; a requester's message may carry payout details.
DO $$ BEGIN RAISE NOTICE '[Migration 000211] Creating usage_refunds, usage_refund_messages'; END $$;

CREATE TABLE IF NOT EXISTS usage_refunds (
    id                   VARCHAR(36)  PRIMARY KEY,
    refund_code          VARCHAR(24)  NOT NULL,
    order_id             VARCHAR(36)  NOT NULL,
    order_code           VARCHAR(24)  NOT NULL DEFAULT '',
    scope_type           VARCHAR(16)  NOT NULL,
    scope_id             VARCHAR(64)  NOT NULL,
    plan_name            VARCHAR(128) NOT NULL DEFAULT '',
    status               VARCHAR(24)  NOT NULL DEFAULT 'requested',
    requested_by         VARCHAR(36)  NOT NULL DEFAULT '',
    by_admin             BOOLEAN      NOT NULL DEFAULT FALSE,
    reason               TEXT         NOT NULL DEFAULT '',
    amount_vnd           BIGINT       NOT NULL DEFAULT 0 CHECK (amount_vnd >= 0),
    breakdown            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    decided_by           VARCHAR(36)  NOT NULL DEFAULT '',
    decided_at           TIMESTAMP WITH TIME ZONE NULL,
    decision_note        TEXT         NOT NULL DEFAULT '',
    payout_bank_name     VARCHAR(128) NOT NULL DEFAULT '',
    payout_account_no    VARCHAR(64)  NOT NULL DEFAULT '',
    payout_account_name  VARCHAR(128) NOT NULL DEFAULT '',
    payout_info_at       TIMESTAMP WITH TIME ZONE NULL,
    payout_set_by        VARCHAR(36)  NOT NULL DEFAULT '',
    paid_by              VARCHAR(36)  NOT NULL DEFAULT '',
    paid_at              TIMESTAMP WITH TIME ZONE NULL,
    transfer_ref         VARCHAR(128) NOT NULL DEFAULT '',
    transferred_at       TIMESTAMP WITH TIME ZONE NULL,
    paid_note            TEXT         NOT NULL DEFAULT '',
    cancelled_by         VARCHAR(36)  NOT NULL DEFAULT '',
    cancelled_at         TIMESTAMP WITH TIME ZONE NULL,
    cancel_reason        TEXT         NOT NULL DEFAULT '',
    created_at           TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at           TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_usage_refunds_status CHECK (status IN
        ('requested', 'awaiting_payout_info', 'paid', 'rejected', 'cancelled'))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_refunds_code ON usage_refunds (refund_code);
CREATE INDEX IF NOT EXISTS idx_usage_refunds_order ON usage_refunds (order_id);
CREATE INDEX IF NOT EXISTS idx_usage_refunds_scope ON usage_refunds (scope_type, scope_id);
CREATE INDEX IF NOT EXISTS idx_usage_refunds_status ON usage_refunds (status, created_at DESC);
-- one open refund per order
CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_refunds_open_order
    ON usage_refunds (order_id) WHERE status IN ('requested', 'awaiting_payout_info');

CREATE TABLE IF NOT EXISTS usage_refund_messages (
    id            VARCHAR(36)  PRIMARY KEY,
    refund_id     VARCHAR(36)  NOT NULL REFERENCES usage_refunds (id) ON DELETE CASCADE,
    author_id     VARCHAR(36)  NOT NULL DEFAULT '',
    author_role   VARCHAR(16)  NOT NULL,
    body          TEXT         NOT NULL DEFAULT '',
    bank_name     VARCHAR(128) NOT NULL DEFAULT '',
    account_no    VARCHAR(64)  NOT NULL DEFAULT '',
    account_name  VARCHAR(128) NOT NULL DEFAULT '',
    created_at    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_usage_refund_messages_refund
    ON usage_refund_messages (refund_id, created_at);

ALTER TABLE usage_orders ADD COLUMN IF NOT EXISTS refund_id VARCHAR(36) NULL;
ALTER TABLE usage_orders ADD COLUMN IF NOT EXISTS refunded_at TIMESTAMP WITH TIME ZONE NULL;
