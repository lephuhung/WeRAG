-- the code before 000213 would take a manual sync run for an image rebuild
DELETE FROM image_rebuild_jobs WHERE kind = 'sync_run';
ALTER TABLE image_rebuild_jobs DROP COLUMN IF EXISTS kind;
