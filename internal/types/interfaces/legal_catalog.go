package interfaces

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// LegalCatalogRepository persists the platform-wide legal catalogue.
type LegalCatalogRepository interface {
	// NamedCopies returns the catalogue documents of the number keys (at
	// most limit) and, for each, its copies in the given knowledge bases
	// (one row per copy; a document without one has an empty KnowledgeID).
	NamedCopies(ctx context.Context, keys, kbIDs []string, limit int) ([]types.LegalNamedCopy, error)
	// ArticleChunkIDs returns, per knowledge id and article number, the ids
	// of the text chunks whose legal metadata lists that article, in
	// document order, at most perArticle each; key knowledgeID+"\x00"+article.
	ArticleChunkIDs(ctx context.Context, knowledgeIDs, articles []string, perArticle int) (map[string][]string, error)
	// UpsertDocuments inserts or refreshes documents by ID.
	UpsertDocuments(ctx context.Context, docs []*types.LegalDocument) error
	// SyncRelations brings the vbpl.vn relations to rels by difference in
	// one transaction (a catalogue import is a full snapshot of the
	// portal): only owned edges absent from rels are deleted, new ones
	// inserted, changed labels rewritten; edges read from a document's text
	// and edges leaving a document of another source (Party, TVPL, manual)
	// stay. Without opts.AllowMassRemoval it refuses (nothing written) to
	// remove more than repository.LegalRelationRemovalLimit of the owned
	// edges.
	SyncRelations(ctx context.Context, rels []*types.LegalDocumentRelation,
		opts types.LegalRelationSyncOptions) (types.LegalRelationSyncStats, error)
	// ReplaceRelations is SyncRelations without the removal guard (a caller
	// that holds the full list, the tests).
	ReplaceRelations(ctx context.Context, rels []*types.LegalDocumentRelation) error

	// FindByNumberKey returns documents whose number key equals key, or —
	// when none does — starts with key + "/" (a number typed without its
	// suffix, e.g. "30/2020"). Newest first.
	FindByNumberKey(ctx context.Context, key string, limit int) ([]*types.LegalDocument, error)
	// HasNumberKey reports whether a document's number key equals key
	// exactly (no prefix fallback); the answer number check uses it.
	HasNumberKey(ctx context.Context, key string) (bool, error)
	// FindByNumberPrefix returns documents whose number key starts with
	// key + "/" (every year and suffix of a bare number). Newest first.
	FindByNumberPrefix(ctx context.Context, key string, limit int) ([]*types.LegalDocument, error)
	// FindByNumberPrefixTypes is FindByNumberPrefix limited to documents
	// whose doc_type is one of docTypes (case-insensitive). Newest first.
	FindByNumberPrefixTypes(ctx context.Context, key string, docTypes []string, limit int) ([]*types.LegalDocument, error)
	// SearchByTitle returns documents whose title contains every word.
	// Newest first.
	SearchByTitle(ctx context.Context, words []string, limit int) ([]*types.LegalDocument, error)
	// ListLinks returns the relations of a document with the other side
	// loaded, limited to the given relations per direction.
	ListLinks(ctx context.Context, id string, outgoing, incoming []types.LegalRelation) ([]types.LegalRelationLink, error)
	// ListEdges returns the relations of the given kinds that touch ids:
	// with incoming, edges ending at an id (another document acts on it),
	// otherwise edges starting from one. One hop of a graph walk.
	ListEdges(ctx context.Context, ids []string, rels []types.LegalRelation, incoming bool) ([]types.LegalDocumentRelation, error)

	// FilterDocuments returns the documents matching every set field of f,
	// newest first, at most f.Limit.
	FilterDocuments(ctx context.Context, f types.LegalCatalogFilter) ([]*types.LegalDocument, error)
	// ExternalCopies returns, per catalogue document ID, the live parsed
	// knowledge of the given knowledge bases imported from vbpl.vn as that
	// document (knowledges.metadata source "vbpl" + external_id), leaving
	// out knowledge whose legal link a reviewer did not approve. The
	// metadata is not reviewed: pass only knowledge bases whose copies the
	// caller's own organization vouches for.
	ExternalCopies(ctx context.Context, documentIDs, kbIDs []string) (map[string][]types.LegalKnowledgeRef, error)
	// LatestSnapshot returns the newest source snapshot time of the rows
	// imported from vbpl.vn (nil when there is none): how fresh the
	// catalogue is.
	LatestSnapshot(ctx context.Context) (*time.Time, error)

	// GetByIDs returns the documents with the given IDs (any order).
	GetByIDs(ctx context.Context, ids []string) ([]*types.LegalDocument, error)
	// SaveDocument inserts or fully overwrites one row.
	SaveDocument(ctx context.Context, doc *types.LegalDocument) error
	// SetSourcePending records (or clears, with nil) portal values that
	// differ from a reviewed row.
	SetSourcePending(ctx context.Context, id string, pending types.JSON) error
}

// LegalPublicKnowledge is a knowledge of a platform public KB.
type LegalPublicKnowledge struct {
	KnowledgeID     string
	KnowledgeBaseID string
	// ExternalID is the source's own ID when the document was imported with
	// one (knowledges.metadata.external_id, e.g. the vbpl.vn ID).
	ExternalID string
}

// LegalReviewRepository persists the review of legal identities of
// documents in platform public KBs.
type LegalReviewRepository interface {
	// UnlinkedPublicKnowledge lists parsed knowledge of platform public KBs
	// that has no link row yet.
	UnlinkedPublicKnowledge(ctx context.Context, limit int) ([]LegalPublicKnowledge, error)
	// HeaderText returns the start of a knowledge's text (its first text
	// chunks in order), at most maxChars bytes.
	HeaderText(ctx context.Context, knowledgeID string, maxChars int) (string, error)
	// SaveLink inserts or overwrites a link.
	SaveLink(ctx context.Context, link *types.LegalDocumentLink) error
	// GetLink returns one link, or nil when absent.
	GetLink(ctx context.Context, knowledgeID string) (*types.LegalDocumentLink, error)
	// ListLinks pages links of live knowledge, filtered by status (empty =
	// all) and KB (empty = every KB), newest first, with each knowledge's
	// title and KB name.
	ListLinks(ctx context.Context, status types.LegalReviewStatus, kbID string, offset, limit int) ([]LegalLinkRow, int64, error)
	// ListSupersededLinks pages approved links whose document was
	// replaced, repealed or ended by another catalogue document, or whose
	// status says it expired. kbID "" = every KB.
	ListSupersededLinks(ctx context.Context, kbID string, offset, limit int) ([]LegalLinkRow, int64, error)
	// ListSourceChangedLinks pages approved links whose reviewed catalogue
	// row holds newer portal values in source_pending (only rows that do
	// not come from vbpl.vn: an import updates those), so the SuperAdmin
	// can settle them.
	// kbID "" = every KB.
	ListSourceChangedLinks(ctx context.Context, kbID string, offset, limit int) ([]LegalLinkRow, int64, error)
	// ApprovedDocumentIDs returns which of ids have an approved link.
	ApprovedDocumentIDs(ctx context.Context, ids []string) (map[string]bool, error)
	// ApprovedLinksForKnowledge returns approved links of the given
	// knowledge IDs keyed by knowledge ID.
	ApprovedLinksForKnowledge(ctx context.Context, knowledgeIDs []string) (map[string]*types.LegalDocumentLink, error)
	// KnowledgeForDocuments returns the live public-KB copies with an
	// approved link of the given catalogue documents, keyed by document ID.
	KnowledgeForDocuments(ctx context.Context, documentIDs []string) (map[string][]types.LegalKnowledgeRef, error)
}

// LegalLinkRow is a link with the knowledge title and KB name.
type LegalLinkRow struct {
	Link              *types.LegalDocumentLink
	KnowledgeTitle    string
	KnowledgeBaseName string
}

// LegalCatalogService answers validity questions from the legal catalogue.
type LegalCatalogService interface {
	// Lookup finds documents by số ký hiệu (preferred) or title words and
	// returns each with the relations that bear on its validity.
	Lookup(ctx context.Context, documentNumber, title string, limit int) ([]*types.LegalStatusReport, error)
	// Related finds documents the same way as Lookup and walks the relation
	// graph from each, up to depth hops, marking the related documents a
	// public KB holds. Fully expired documents are skipped unless
	// includeExpired (history walks always keep them).
	Related(ctx context.Context, documentNumber, title string, mode types.LegalRelatedMode,
		depth int, includeExpired bool) ([]*types.LegalRelatedReport, error)
	// ExpandRelated returns the documents replacing (two hops), guiding (two
	// hops) or amending (one hop) the catalogue documents of the given
	// knowledge, those with an approved legal link, in the order of
	// knowledgeIDs. Expired documents are included: the caller decides what
	// to show of them.
	ExpandRelated(ctx context.Context, knowledgeIDs []string) ([]types.LegalExpansion, error)
	// KBGraph returns the relation graph of a KB's catalogued documents
	// (approved legal links) and their direct neighbours, at most limit nodes.
	KBGraph(ctx context.Context, kbID string, limit int) (*types.GraphView, error)
	// Candidates lists the documents a bare number fits ("53": every
	// 53/…), newest first, of the given doc type when docType is set: the
	// newest limit of them and how many there are in all.
	Candidates(ctx context.Context, documentNumber, docType string, limit int) ([]*types.LegalDocument, int, error)
	// NamedCopies resolves full số hiệu to their catalogue documents and the
	// copies the given knowledge bases hold (see LegalCatalogRepository).
	NamedCopies(ctx context.Context, numbers, kbIDs []string) ([]types.LegalNamedCopy, error)
	// ArticleChunkIDs finds the chunks of the given knowledge holding the
	// named articles (see LegalCatalogRepository).
	ArticleChunkIDs(ctx context.Context, knowledgeIDs, articles []string, perArticle int) (map[string][]string, error)
	// SearchTitles lists the newest limit documents whose title holds
	// every word (the broad-question gate measures a topic with it).
	SearchTitles(ctx context.Context, words []string, limit int) ([]*types.LegalDocument, error)
}

// LegalReviewService drives the SuperAdmin review of legal identities.
type LegalReviewService interface {
	// Scan creates pending suggestions for public-KB knowledge without a
	// link; returns how many were created.
	Scan(ctx context.Context) (int, error)
	// List pages the review queue. status "" lists all; "alerts" lists
	// approved documents superseded by a newer one. kbID "" = every KB.
	List(ctx context.Context, status, kbID string, offset, limit int) ([]*types.LegalReviewItem, int64, error)
	// Decide applies a SuperAdmin decision to one knowledge.
	Decide(ctx context.Context, knowledgeID string, d *types.LegalReviewDecision) (*types.LegalReviewItem, error)
	// SearchCatalog finds catalogue rows by number or title words, for the
	// reviewer to pick a match by hand.
	SearchCatalog(ctx context.Context, query string, limit int) ([]*types.LegalDocument, error)
	// AnnotateSearchResults prepends the reviewed legal identity and
	// validity of each result's document to KnowledgeCustomMetadata and
	// sets LegalSuperseded. Best effort: failures are logged, not returned.
	AnnotateSearchResults(ctx context.Context, results []*types.SearchResult)
	// Spellcheck proofreads chunk texts of a reviewed knowledge with its
	// KB's summary model. Nothing is saved: the reviewer applies fixes.
	Spellcheck(ctx context.Context, knowledgeID string, items []types.LegalSpellcheckItem) ([]types.LegalSpellcheckFinding, error)
}

// LegalRequestRepository persists the requests to add legal documents the
// system lacks (types.LegalDocumentRequest).
type LegalRequestRepository interface {
	// Record upserts req by (NumberKey, LegalDocumentID). A new row is
	// inserted with count 1. An open ("requested") row is bumped — count +1
	// and the last_* fields — only when the asking session differs from
	// the last one, so one session asking twice counts once. A row marked
	// "added" whose document is asked for again (it is missing after all)
	// is reopened, unless its requesters still wait for the "added" notice
	// and its copy is still coming (closed within types.LegalRequestNoticeWindow,
	// knowledge parsed or still parsing and not stale, someone who asked
	// before the closing not told yet): then it is only bumped. A "rejected" row is left as it is. Returns the stored row.
	Record(ctx context.Context, req *types.LegalDocumentRequest) (*types.LegalDocumentRequest, error)
	// Get returns one request, or nil when absent.
	Get(ctx context.Context, id string) (*types.LegalDocumentRequest, error)
	// ListByNumberKey returns every request (any status, any catalogue
	// id) recorded for a number key, oldest first.
	ListByNumberKey(ctx context.Context, numberKey string) ([]*types.LegalDocumentRequest, error)
	// List pages requests of a status ("" = all) and a document type ("" =
	// any; the catalogue row's type, else the request's own), newest last
	// request first.
	List(ctx context.Context, status, docType string, offset, limit int) ([]*types.LegalDocumentRequest, int64, error)
	// CountByDocType counts the requests of a status ("" = all) per
	// document type (as List filters it), most first; untyped rows are left out.
	CountByDocType(ctx context.Context, status string) ([]types.LegalRequestTypeCount, error)
	// Decide sets the status of one request with the decision fields. A
	// decision clears the operator lease.
	Decide(ctx context.Context, id, status, decidedBy, note, knowledgeID, kbID string) (*types.LegalDocumentRequest, error)
	// Claim takes (claim=true) or releases the operator lease. Claiming
	// succeeds when the lease is free, expired, or already held by the same
	// user; it returns nil when another operator holds it. Releasing only
	// clears the caller's own lease. A claim never changes the status.
	Claim(ctx context.Context, id, userID string, claim bool) (*types.LegalDocumentRequest, error)
	// NextAutoIngest returns the rows waiting for the auto-ingest worker,
	// least recently touched first.
	NextAutoIngest(ctx context.Context, limit int) ([]*types.LegalDocumentRequest, error)
	// ReturnToOperators gives an auto-ingest row back to the operators:
	// status requested with this source, lease cleared.
	ReturnToOperators(ctx context.Context, id, source string) error
	// UpdateDetail merges the top-level keys of detail into the request's
	// Detail JSON (other keys are kept) and returns the stored row, nil
	// when the request is absent.
	UpdateDetail(ctx context.Context, id string, detail map[string]any) (*types.LegalDocumentRequest, error)
	// KnowledgeParseStatuses returns knowledges.parse_status by knowledge id.
	KnowledgeParseStatuses(ctx context.Context, knowledgeIDs []string) (map[string]string, error)
	// MarkAddedByDocument marks the open requests of a catalogue document
	// (types.LegalRequestOpenStatuses) added after any ingest of that
	// vbpl.vn id; returns how many.
	MarkAddedByDocument(ctx context.Context, legalDocumentID, knowledgeID, kbID, actor string) (int64, error)
	// SetStatusByDocument moves the requests of a catalogue document whose
	// status is one of from to status to (the draft states); returns how many.
	SetStatusByDocument(ctx context.Context, legalDocumentID string, from []string, to string) (int64, error)
	// CountByStatus counts requests per status.
	CountByStatus(ctx context.Context) (map[string]int64, error)
	// KnowledgeNamed reports whether a live knowledge of the given KBs has a
	// title or file name containing one of needles (case-insensitive).
	KnowledgeNamed(ctx context.Context, kbIDs []string, needles []string) (bool, error)
	// PublicKnowledgeByExternalIDs reports which of ids (catalogue / vbpl.vn
	// ids) a live knowledge of a public KB carries as metadata.external_id:
	// an ingested document, before the review scan has linked it.
	PublicKnowledgeByExternalIDs(ctx context.Context, ids []string) (map[string]bool, error)
	// PublicKnowledgeBases lists the platform public KBs (no owner
	// organization), by name.
	PublicKnowledgeBases(ctx context.Context) ([]types.LegalPublicKB, error)
	// AddRequester records who asked for a request's document, one row per
	// (RequestID, UserID). Asking again moves the row to the latest
	// tenant, session, message and channel and, unless the request is
	// still added, clears NotifiedAt / NotifyStatus and moves UpdatedAt (the
	// ask time), so a person who still misses the document is told again
	// when it is added again. A new row given NotifyStatus
	// types.LegalRequesterNotifyOutOfScope is stored as already closed.
	// r.FirstWaiting reports whether the person became the request's first
	// requester waiting to be told (the SuperAdmins' request digest).
	AddRequester(ctx context.Context, r *types.LegalRequestRequester) error
	// CountRequesters returns how many people asked for each request id.
	CountRequesters(ctx context.Context, requestIDs []string) (map[string]int, error)
	// PendingAddedNotices lists the requesters not told yet of requests
	// closed as added at or after decidedSince whose document is usable (no
	// linked knowledge, or one that finished parsing), oldest closing first.
	PendingAddedNotices(ctx context.Context, decidedSince time.Time, limit int) ([]*types.LegalRequestAddedNotice, error)
	// DeliverAddedNotice inserts the requester's notification (nothing when
	// its dedupe key exists) and marks the requester notified, in one
	// transaction; false when the requester was already notified.
	DeliverAddedNotice(ctx context.Context, requesterID string, n *types.UserNotification) (bool, error)
	// RecordNoticeFailure counts a failed delivery; at maxAttempts the
	// requester is closed as types.LegalRequesterNotifyFailed (true).
	RecordNoticeFailure(ctx context.Context, requesterID string, maxAttempts int) (bool, error)
}

// LegalRequestService drives the SuperAdmin queue of legal document requests.
type LegalRequestService interface {
	// List pages the queue by status ("requested", "added", "rejected",
	// "all"/"" = every status) and document type ("" = any), with the
	// per-status counts and the per-type counts of that status.
	List(ctx context.Context, status, docType string, offset, limit int) (*types.LegalRequestPage, error)
	// Decide applies a SuperAdmin decision; "ingest" fetches the document
	// from vbpl.vn into a public KB first.
	Decide(ctx context.Context, id string, d *types.LegalRequestDecision) (*types.LegalRequestItem, error)
	// Claim takes or releases the operator lease on one request so several
	// operators (the external-source feed) do not fetch the same document.
	Claim(ctx context.Context, id, action string, note string) (*types.LegalRequestItem, error)
	// PublicKnowledgeBases lists the KBs a request can be ingested into.
	PublicKnowledgeBases(ctx context.Context) ([]types.LegalPublicKB, error)
	// CheckPortal reads what vbpl.vn offers for the request's document
	// (HTML, original PDF, nothing) and stores it as detail.portal.
	CheckPortal(ctx context.Context, id string) (*types.LegalRequestItem, error)
	// Get returns one request as a queue item, nil when absent.
	Get(ctx context.Context, id string) (*types.LegalRequestItem, error)
}

// LegalDraftRepository stores the OCR drafts of scanned legal documents.
type LegalDraftRepository interface {
	Create(ctx context.Context, d *types.LegalDocumentDraft) error
	// Get returns one draft, nil when absent.
	Get(ctx context.Context, id string) (*types.LegalDocumentDraft, error)
	// GetByDocumentID returns the draft of a catalogue document, nil when none.
	GetByDocumentID(ctx context.Context, legalDocumentID string) (*types.LegalDocumentDraft, error)
	// ListByDocumentIDs returns the drafts of the given catalogue documents
	// without their OCR text.
	ListByDocumentIDs(ctx context.Context, legalDocumentIDs []string) ([]*types.LegalDocumentDraft, error)
	// List pages drafts of a status ("" = all), newest first, without their
	// OCR text.
	List(ctx context.Context, status string, offset, limit int) ([]*types.LegalDocumentDraft, int64, error)
	// Update sets columns of one draft (updated_at is set too).
	Update(ctx context.Context, id string, fields map[string]any) error
	Delete(ctx context.Context, id string) error
}

// LegalDraftService is the SuperAdmin review of OCR drafts: a document
// vbpl.vn has only as a scanned PDF is fetched and OCRed into a draft,
// edited in the embedded editor, checked for its legal structure and, once
// approved, converted to vbpl-style HTML and ingested. Errors are AppErrors
// (4xx for the caller's input, 503 when vbpl.vn or the OCR is unavailable).
type LegalDraftService interface {
	// FetchForRequest fetches the PDF of a request's document into a draft
	// and starts its OCR; an existing draft is returned as it is (a failed
	// one is fetched again).
	FetchForRequest(ctx context.Context, requestID string) (*types.LegalDocumentDraft, error)
	// FetchDocument is FetchForRequest by vbpl.vn id (the MCP feed); by
	// names who asked ("mcp:<endpoint id>").
	FetchDocument(ctx context.Context, vbplID, by string) (*types.LegalDocumentDraft, error)
	Get(ctx context.Context, id string) (*types.LegalDraftItem, error)
	List(ctx context.Context, status string, offset, limit int) ([]*types.LegalDraftItem, int64, error)
	// Open creates (first time) the draft's .docx, hidden session and
	// workspace and returns the editor config and a link to the PDF.
	Open(ctx context.Context, id string, viewer types.LegalDraftViewer) (*types.LegalDraftOpenResult, error)
	// Structure checks the legal structure of the draft's current text.
	Structure(ctx context.Context, id string) (*types.LegalDraftStructure, error)
	// Approve converts the reviewed draft to vbpl-style HTML and ingests it
	// into the public knowledge base opts.KnowledgeBaseID; opts.Identity
	// settles a header that disagrees with the catalogue row.
	Approve(ctx context.Context, id string, opts types.LegalDraftApproveOptions) (*types.LegalDraftApproveResult, error)
	// Discard deletes the draft (the PDF stays stored); its requests go
	// back to "requested".
	Discard(ctx context.Context, id string) error
	// Summaries returns the draft summary of each given vbpl.vn id that has one.
	Summaries(ctx context.Context, vbplIDs []string) (map[string]*types.LegalDraftSummary, error)
}

// DomainPackAgentRepository finds the custom agents that use a domain pack.
type DomainPackAgentRepository interface {
	// ListAgentsUsingPack returns the live custom agents of every
	// organization whose config.domain_packs contains name, with their
	// organization's name; ordered by organization then agent name.
	ListAgentsUsingPack(ctx context.Context, name string) ([]types.DomainPackAgent, error)
}

// DomainPackFormulaOverrideRepository keeps the SuperAdmin's edits of
// domain pack formulas.
type DomainPackFormulaOverrideRepository interface {
	// List returns every stored edit.
	List(ctx context.Context) ([]*types.DomainPackFormulaOverride, error)
	// Upsert creates or replaces the edit of (pack, formula).
	Upsert(ctx context.Context, o *types.DomainPackFormulaOverride) error
	// Delete removes the edit of (pack, formula); none is not an error.
	Delete(ctx context.Context, packName, formulaID string) error
}

// LegalGraphFocusService reads the focused legal graph of a KB page.
type LegalGraphFocusService interface {
	// KBFocus returns one catalogue document's relations and provision
	// links seen from a KB: docID must be held by the KB or a direct
	// neighbour of a held document (types.ErrLegalGraphFocusNotFound
	// otherwise); empty, the best-connected held document is focused, or
	// with q set only the candidates are returned. q filters the
	// held-document candidates of the picker; without q the best-
	// connected ones come only with an empty docID (the first load).
	KBFocus(ctx context.Context, kbID, docID, q string) (*types.LegalGraphFocus, error)
}

// LegalValidityLookupService answers the validity lookup page: members and
// guests look a document up by số hiệu or title without the chat (no LLM,
// no usage quota).
// LegalGraphExploreService draws the catalogue map around one document.
type LegalGraphExploreService interface {
	// Explore walks depth steps (1–3, default 2) out of docID on both
	// sides over the whole catalogue and returns the reached documents
	// with every relation between them; types.ErrLegalGraphFocusNotFound
	// when the catalogue has no such document.
	Explore(ctx context.Context, docID string, depth int) (*types.LegalGraphExplore, error)
}

type LegalValidityLookupService interface {
	// LookupValidity finds the catalogue documents query names (a số hiệu,
	// a bare number, or title words), at most limit, newest first, each
	// with its status and the documents replacing, ending or amending it.
	LookupValidity(ctx context.Context, query string, limit int) (*types.LegalValidityLookup, error)
	// Suggest names the catalogue documents query may mean, for a search
	// box typing ahead: the same matching as LookupValidity, at most limit,
	// without the validity work and without recording a miss.
	Suggest(ctx context.Context, query string, limit int) ([]types.LegalValidityRef, error)
}

// LegalLookupMissRepository counts validity lookups that found nothing.
type LegalLookupMissRepository interface {
	// Record inserts a miss or, for a known query, bumps its count and
	// last-seen fields.
	Record(ctx context.Context, miss *types.LegalLookupMiss) error
	// List pages misses, most frequent first (byCount) or most recent first.
	List(ctx context.Context, byCount bool, offset, limit int) ([]*types.LegalLookupMiss, int64, error)
	// Delete removes one miss (the SuperAdmin settled it).
	Delete(ctx context.Context, id uint64) error
	// Prune deletes misses seen once and last before staleBefore, then
	// all but keep rows: repeated misses first, then the most recent.
	Prune(ctx context.Context, staleBefore time.Time, keep int) error
}

// LegalLookupMissService serves the SuperAdmin list of catalogue gaps.
type LegalLookupMissService interface {
	ListMisses(ctx context.Context, byCount bool, offset, limit int) ([]*types.LegalLookupMiss, int64, error)
	DeleteMiss(ctx context.Context, id uint64) error
}
