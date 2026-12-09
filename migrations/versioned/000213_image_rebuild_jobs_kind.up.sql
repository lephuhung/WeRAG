-- Migration: 000213_image_rebuild_jobs_kind
-- Manual sync runs asked from the Telegram alert bot ("Chạy lại đồng bộ"
-- after a failed or stale vbpl.vn / Đảng sync) share image_rebuild_jobs:
-- kind 'rebuild' (an image rebuild, every job so far) or 'sync_run' (one
-- run of a sync container's sync.sh, services = that one service). The
-- one-active-job index covers both kinds, so a rebuild (which recreates
-- the sync containers) and a manual run never overlap.
DO $$ BEGIN RAISE NOTICE '[Migration 000213] Adding image_rebuild_jobs.kind'; END $$;

ALTER TABLE image_rebuild_jobs ADD COLUMN IF NOT EXISTS kind VARCHAR(16) NOT NULL DEFAULT 'rebuild';
