ALTER TABLE usage_orders DROP COLUMN IF EXISTS refunded_at;
ALTER TABLE usage_orders DROP COLUMN IF EXISTS refund_id;
DROP TABLE IF EXISTS usage_refund_messages;
DROP TABLE IF EXISTS usage_refunds;
