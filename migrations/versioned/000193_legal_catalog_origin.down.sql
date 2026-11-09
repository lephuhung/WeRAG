-- Reverses 000193: upstream rows cannot be told apart once the column goes,
-- so they are deleted first (the next sync after re-applying 000193 copies
-- them again).
DELETE FROM legal_document_relations WHERE origin = 'upstream';
DELETE FROM legal_documents WHERE origin = 'upstream';
DROP TABLE IF EXISTS legal_upstream_holdings;
DROP INDEX IF EXISTS ix_legal_document_relations_upstream;
DROP INDEX IF EXISTS ix_legal_documents_upstream;
ALTER TABLE legal_document_relations DROP CONSTRAINT IF EXISTS chk_legal_document_relations_origin;
ALTER TABLE legal_documents DROP CONSTRAINT IF EXISTS chk_legal_documents_origin;
ALTER TABLE legal_document_relations DROP COLUMN IF EXISTS origin;
ALTER TABLE legal_documents DROP COLUMN IF EXISTS origin;
