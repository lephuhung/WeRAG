-- No-op: 000194 only repairs tenant 10000 into the platform organization.
-- Undoing it would hand the platform id back to the configuration profile,
-- the broken state it fixes; nothing meaningful to restore.
SELECT 1;
