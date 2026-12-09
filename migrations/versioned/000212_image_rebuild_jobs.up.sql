-- Migration: 000212_image_rebuild_jobs
-- Image rebuilds asked from the Telegram alert bot (types/image_rebuild.go).
-- A SuperAdmin presses "Dựng lại" on the alert of a stale image; the backend
-- (no Docker) queues a job here, the host's runner
-- (scripts/image-rebuild-runner.sh) claims it through the API, builds the
-- images from a clean checkout of HEAD, recreates the containers and
-- reports the result. At most one job pending or running at a time
-- (partial unique index).
DO $$ BEGIN RAISE NOTICE '[Migration 000212] Creating image_rebuild_jobs'; END $$;

CREATE TABLE IF NOT EXISTS image_rebuild_jobs (
    id                   BIGSERIAL    PRIMARY KEY,
    services             VARCHAR(255) NOT NULL,
    status               VARCHAR(16)  NOT NULL DEFAULT 'pending',
    requested_by         VARCHAR(36)  NOT NULL DEFAULT '',
    requested_via        VARCHAR(16)  NOT NULL DEFAULT '',
    telegram_chat_id     BIGINT       NOT NULL DEFAULT 0,
    telegram_message_id  BIGINT       NOT NULL DEFAULT 0,
    created_at           TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    started_at           TIMESTAMP WITH TIME ZONE NULL,
    finished_at          TIMESTAMP WITH TIME ZONE NULL,
    source_commit        VARCHAR(40)  NOT NULL DEFAULT '',
    importer_revision    INTEGER      NOT NULL DEFAULT 0,
    log                  TEXT         NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_image_rebuild_jobs_status ON image_rebuild_jobs (status);
CREATE UNIQUE INDEX IF NOT EXISTS uq_image_rebuild_jobs_active ON image_rebuild_jobs ((1))
    WHERE status IN ('pending', 'running');
