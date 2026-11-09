-- Migration: 000193_legal_catalog_origin
-- Multi-server federation (docs/plans/2026-11-09-multi-server-federation-plan.md,
-- block B2). A provincial server copies the national legal catalogue down from
-- its upstream (central) server every night and imports its own province's
-- documents itself; both sets live in the same two tables:
--   origin = 'local'    written by this server (vbpl import, legal feed,
--                       SuperAdmin review). Every existing row, and every row
--                       of a server without an upstream (the central one too).
--   origin = 'upstream' copied from the upstream catalogue snapshot; only the
--                       nightly sync writes or deletes these rows.
-- The sync never touches a 'local' row; local writers never delete or
-- overwrite an 'upstream' row (the province's own import may claim one).
DO $$ BEGIN RAISE NOTICE '[Migration 000193] Adding legal catalogue origin and upstream holdings'; END $$;

ALTER TABLE legal_documents
    ADD COLUMN IF NOT EXISTS origin VARCHAR(16) NOT NULL DEFAULT 'local';
ALTER TABLE legal_document_relations
    ADD COLUMN IF NOT EXISTS origin VARCHAR(16) NOT NULL DEFAULT 'local';

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_legal_documents_origin') THEN
        ALTER TABLE legal_documents ADD CONSTRAINT chk_legal_documents_origin
            CHECK (origin IN ('local', 'upstream'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_legal_document_relations_origin') THEN
        ALTER TABLE legal_document_relations ADD CONSTRAINT chk_legal_document_relations_origin
            CHECK (origin IN ('local', 'upstream'));
    END IF;
END $$;

-- "All upstream rows" (sync diff, status counts) without scanning the local
-- ones; empty on a standalone server, so practically free.
CREATE INDEX IF NOT EXISTS ix_legal_documents_upstream
    ON legal_documents (id) WHERE origin = 'upstream';
CREATE INDEX IF NOT EXISTS ix_legal_document_relations_upstream
    ON legal_document_relations (from_id, to_id, relation) WHERE origin = 'upstream';

-- Which upstream catalogue documents have full text on the upstream server,
-- and under which knowledge (ids are the upstream server's, not ours). One
-- document may sit in more than one upstream KB, hence the pair key.
-- Replaced as a whole by the nightly sync.
CREATE TABLE IF NOT EXISTS legal_upstream_holdings (
    legal_document_id   VARCHAR(64) NOT NULL,
    knowledge_id        VARCHAR(36) NOT NULL,
    knowledge_base_id   VARCHAR(36) NOT NULL DEFAULT '',
    knowledge_base_name TEXT        NOT NULL DEFAULT '',
    title               TEXT        NOT NULL DEFAULT '',
    synced_at           TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (legal_document_id, knowledge_id)
);
