-- Migration: 000217_usage_subscription_cycles
-- A package's month limits are counted per quota cycle starting on the
-- purchase date, not per Vietnam calendar month (usage_cycle.go).
-- cycle_anchor starts the cycles when set (NULL = starts_at): a lapsed
-- subscription brought back restarts them. When the subscription replaced
-- a current paid one, its window starts at cycle_carry_from (the replaced
-- one's window start) until cycle_carry_until (the end of the replaced
-- one's cycle), so switching plans never hands out a fresh quota and the
-- new plan's own cycle takes over at that boundary.
DO $$ BEGIN RAISE NOTICE '[Migration 000217] Adding usage_subscriptions.cycle_anchor, cycle_carry_from, cycle_carry_until'; END $$;

ALTER TABLE usage_subscriptions ADD COLUMN IF NOT EXISTS cycle_anchor TIMESTAMP WITH TIME ZONE;
ALTER TABLE usage_subscriptions ADD COLUMN IF NOT EXISTS cycle_carry_from TIMESTAMP WITH TIME ZONE;
ALTER TABLE usage_subscriptions ADD COLUMN IF NOT EXISTS cycle_carry_until TIMESTAMP WITH TIME ZONE;
