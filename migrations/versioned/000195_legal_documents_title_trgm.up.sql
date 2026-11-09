-- Migration: 000195_legal_documents_title_trgm
-- A legal document cited by name only ("Luật Khiếu nại") is looked up in
-- the catalogue by its type and the first words of its title
-- (ResolveLegalDocumentName: lower(doc_type) = ? AND lower(title) LIKE
-- '%…%'). Without an index each lookup scanned all of legal_documents and
-- lower()ed every title (~113 ms on 47,541 rows), and the amendment history
-- and current wording issue it for every name a search result cites — 13
-- times (1.5 s) for one search on the central server. A trigram GIN index
-- on lower(title) serves the LIKE (fragments of 3+ characters; the doc_type
-- test is a cheap recheck on the few rows left).
--
-- pg_trgm is installed by 000002 / 000041. CONCURRENTLY keeps catalogue
-- imports flowing while the index builds; it cannot run inside a
-- transaction block, so this file must hold exactly this one statement (see
-- 000106, 000170). An interrupted build leaves an INVALID index behind:
-- drop it and rerun.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_legal_documents_title_trgm
    ON legal_documents USING gin (lower(title) gin_trgm_ops);
