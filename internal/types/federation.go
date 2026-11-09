package types

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

// Federation contract: the read-only API a central WeRAG server offers to
// provincial servers under /api/v1/federation/... (plan:
// docs/plans/2026-11-09-multi-server-federation-plan.md §3). Both sides run
// this codebase, so the province client decodes into these same types.
//
// Rules of the contract: every response carries ContractVersion; fields are
// only ever added, never renamed or given a new meaning; the central server
// is upgraded first. Only three things travel up: a rewritten search query,
// the id of a document to read and a missing document number.

// FederationContractVersion is the version of the federation contract this
// build serves. Raise it only when a field is added that a peer must know
// about; never reuse a field with another meaning.
const FederationContractVersion = 1

// Limits of the federation API.
const (
	// FederationSearchMaxLimit mirrors search_knowledge's own cap on ranked
	// passages per search. Legal expansion then appends up to 4 passages of
	// related documents (replacing, guiding, amending the hits), so a
	// response may hold up to FederationSearchMaxLimit + 4 results.
	FederationSearchMaxLimit = 10
	// FederationCatalogueDefaultLimit / FederationCatalogueMaxLimit page
	// the catalogue snapshots.
	FederationCatalogueDefaultLimit = 1000
	FederationCatalogueMaxLimit     = 5000
	// FederationSearchQueryMaxRunes caps a search query (as a chat question).
	FederationSearchQueryMaxRunes = 4000
	// FederationRequestNoteMaxRunes caps the free-text note of a request.
	FederationRequestNoteMaxRunes = 300
)

// System settings of the central side.
const (
	// FederationRateLimitSetting is the requests per minute one peer key
	// may make (all federation routes together); 0 = no limit.
	FederationRateLimitSetting = "federation.rate_limit_per_minute"
	// FederationRateLimitDefault is its built-in default.
	FederationRateLimitDefault = 120
	// FederationRerankModelSetting names the rerank model the central
	// server ranks its own passages with before answering a search; empty
	// = the first rerank model of the platform organization.
	FederationRerankModelSetting = "federation.rerank_model_id"
)

// FederationSearchRequest is the body of POST /federation/search. Query is
// searched literally: the asking server resolved abbreviations already.
type FederationSearchRequest struct {
	// Query is the rewritten search query (required).
	Query string `json:"query"`
	// Mode is hybrid (default), semantic or keyword.
	Mode string `json:"mode,omitempty"`
	// Limit is the number of ranked passages wanted,
	// 1..FederationSearchMaxLimit (default and cap 10); up to 4 passages of
	// related documents may follow them.
	Limit int `json:"limit,omitempty"`
}

// FederationSearchResult is one passage of a federation search: the
// retrieval row (types.SearchResult, flattened into the JSON object) plus
// what the central server knows about it that the asking server cannot
// compute (KB name, current wording, catalogue identity).
//
// Notable SearchResult fields: id (chunk id), knowledge_id,
// knowledge_base_id, knowledge_title, knowledge_filename, content (stored
// text), chunk_index, start_at, end_at, score (central composite score, not
// comparable with the asker's scores), match_type, metadata, chunk_metadata
// (legal citation metadata), knowledge_custom_metadata (reviewed legal
// identity and validity note, and for passages added by legal expansion the
// "Văn bản liên quan: ..." note), legal_superseded.
type FederationSearchResult struct {
	*SearchResult
	// Rank is the 1-based position in the central ranking.
	Rank int `json:"rank"`
	// KnowledgeBaseName is the name of the public knowledge base.
	KnowledgeBaseName string `json:"knowledge_base_name"`
	// ModelContent is the provision's current wording (in-place amendments
	// applied) when it differs from content; the model should read it.
	ModelContent string `json:"model_content,omitempty"`
	// LegalDocumentID is the legal catalogue (vbpl.vn) id of the document,
	// set when a SuperAdmin approved its legal identity link.
	LegalDocumentID string `json:"legal_document_id,omitempty"`
	// LegalCite is the provision citation ("Điều 5, khoản 2") from the
	// chunk's legal metadata, SourceURL the official page of the document.
	LegalCite string `json:"legal_cite,omitempty"`
	SourceURL string `json:"source_url,omitempty"`
	// QueryType is the retrieval path that produced the row when the
	// central server knows it (hybrid, semantic, keyword).
	QueryType string `json:"query_type,omitempty"`
	// LegalExpansion marks a passage of a document related to a hit
	// (replacing, guiding or amending it) that the central server added
	// after the relevance-ranked top-limit; LegalExpansionRelation says how
	// it relates ("quy định chi tiết, hướng dẫn Luật …"). Ranked rows leave
	// both empty.
	LegalExpansion         bool   `json:"legal_expansion,omitempty"`
	LegalExpansionRelation string `json:"legal_expansion_relation,omitempty"`
}

// FederationSearchResponse answers POST /federation/search.
type FederationSearchResponse struct {
	ContractVersion int `json:"contract_version"`
	// Query is the query searched (equal to the request's, trimmed).
	Query string `json:"query"`
	// RequestedMode is the mode asked for, Mode the one used (they differ
	// when every base fell back to its only index).
	RequestedMode string `json:"requested_mode"`
	Mode          string `json:"mode"`
	// Results are the ranked passages (at most Limit), best first, plus up
	// to 4 passages of related documents (legal expansion) after them, as
	// in the agent tool.
	Results []FederationSearchResult `json:"results"`
	Count   int                      `json:"count"`
	// LegalRelatedNote names related documents (replacing, guiding,
	// amending the hits) that the central server could not add as
	// passages: expired, not held, or outside the searched scope.
	LegalRelatedNote string `json:"legal_related_note,omitempty"`
	// RerankRejected is how many candidates the relevance model rejected
	// when none passed.
	RerankRejected int `json:"rerank_rejected,omitempty"`
}

// FederationDocumentSummary describes a document served by
// GET /federation/documents/:id.
type FederationDocumentSummary struct {
	KnowledgeID       string `json:"knowledge_id"`
	KnowledgeBaseID   string `json:"knowledge_base_id"`
	KnowledgeBaseName string `json:"knowledge_base_name"`
	Title             string `json:"title"`
	FileName          string `json:"file_name,omitempty"`
	FileType          string `json:"file_type,omitempty"`
	// LegalDocumentID is the catalogue id when the legal identity link is
	// approved.
	LegalDocumentID string `json:"legal_document_id,omitempty"`
	// UpdatedAt is the latest of the document's update and processing
	// times: a cache key for the asker (the current wording of amended
	// provisions can still change without it; keep cached pages short-lived).
	UpdatedAt time.Time `json:"updated_at"`
}

// FederationDocumentResponse answers GET /federation/documents/:id. Data is
// the read_document (or, with section, search_document_section) tool data
// verbatim: chunks with chunk_id, content, model_content, legal_cite,
// role, …, total_chunks, next_offset. Output is the tool's text output.
// Success false with Error reports a reading the tool refused (offset out of
// range, section not found); Data may still carry hints such as
// suggested_offset.
type FederationDocumentResponse struct {
	ContractVersion int                       `json:"contract_version"`
	Document        FederationDocumentSummary `json:"document"`
	// Tool is read_document or search_document_section.
	Tool    string         `json:"tool"`
	Success bool           `json:"success"`
	Error   string         `json:"error,omitempty"`
	Output  string         `json:"output,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

// FederationLegalDocument is one legal catalogue row as the asker stores it
// (legal_documents without source_pending, with number_key).
type FederationLegalDocument struct {
	ID              string     `json:"id"`
	Source          string     `json:"source"`
	DocumentNumber  string     `json:"document_number"`
	NumberKey       string     `json:"number_key"`
	Title           string     `json:"title"`
	DocType         string     `json:"doc_type"`
	Issuer          string     `json:"issuer"`
	Signer          string     `json:"signer"`
	SignerTitle     string     `json:"signer_title"`
	Field           string     `json:"field"`
	IssuedOn        *time.Time `json:"issued_on"`
	EffectiveOn     *time.Time `json:"effective_on"`
	ExpiredOn       *time.Time `json:"expired_on"`
	Status          string     `json:"status"`
	SourceUpdatedAt *time.Time `json:"source_updated_at"`
	ReviewedBy      string     `json:"reviewed_by"`
	ReviewedAt      *time.Time `json:"reviewed_at"`
}

// NewFederationLegalDocument projects a catalogue row.
func NewFederationLegalDocument(d *LegalDocument) FederationLegalDocument {
	return FederationLegalDocument{
		ID: d.ID, Source: d.Source, DocumentNumber: d.DocumentNumber, NumberKey: d.NumberKey,
		Title: d.Title, DocType: d.DocType, Issuer: d.Issuer, Signer: d.Signer, SignerTitle: d.SignerTitle,
		Field: d.Field, IssuedOn: d.IssuedOn, EffectiveOn: d.EffectiveOn, ExpiredOn: d.ExpiredOn,
		Status: d.Status, SourceUpdatedAt: d.SourceUpdatedAt, ReviewedBy: d.ReviewedBy, ReviewedAt: d.ReviewedAt,
	}
}

// FederationLegalRelation is one legal_document_relations row.
type FederationLegalRelation struct {
	FromID      string        `json:"from_id"`
	ToID        string        `json:"to_id"`
	Relation    LegalRelation `json:"relation"`
	SourceLabel string        `json:"source_label"`
}

// FederationHolding says the central server holds the full text of a
// catalogue document: an approved legal link of a live knowledge in a
// platform public knowledge base.
type FederationHolding struct {
	LegalDocumentID   string `json:"legal_document_id"`
	KnowledgeID       string `json:"knowledge_id"`
	KnowledgeBaseID   string `json:"knowledge_base_id"`
	KnowledgeBaseName string `json:"knowledge_base_name"`
	Title             string `json:"title"`
}

// FederationRelationCursor is the keyset position of the relation snapshot:
// the last (from_id, to_id, relation) served. It travels as an opaque string
// (Encode / ParseFederationRelationCursor).
type FederationRelationCursor struct {
	FromID   string `json:"f"`
	ToID     string `json:"t"`
	Relation string `json:"r"`
}

// Encode renders the cursor as the opaque after value of the next page.
func (c FederationRelationCursor) Encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// ParseFederationRelationCursor reads an after value; "" is the start.
func ParseFederationRelationCursor(after string) (*FederationRelationCursor, error) {
	if after == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(after)
	if err != nil {
		return nil, fmt.Errorf("invalid relations cursor")
	}
	var c FederationRelationCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.FromID == "" {
		return nil, fmt.Errorf("invalid relations cursor")
	}
	return &c, nil
}

// Catalogue snapshot pages. NextAfter is the after value of the next page,
// "" on the last page. A snapshot is complete when the pages were read until
// NextAfter is "" and the row count matches /federation/health.

// FederationDocumentsPage is one page of GET /federation/catalogue/documents.
type FederationDocumentsPage struct {
	ContractVersion int                       `json:"contract_version"`
	Items           []FederationLegalDocument `json:"items"`
	Count           int                       `json:"count"`
	NextAfter       string                    `json:"next_after"`
}

// FederationRelationsPage is one page of GET /federation/catalogue/relations.
type FederationRelationsPage struct {
	ContractVersion int                       `json:"contract_version"`
	Items           []FederationLegalRelation `json:"items"`
	Count           int                       `json:"count"`
	NextAfter       string                    `json:"next_after"`
}

// FederationHoldingsPage is one page of GET /federation/catalogue/holdings.
type FederationHoldingsPage struct {
	ContractVersion int                 `json:"contract_version"`
	Items           []FederationHolding `json:"items"`
	Count           int                 `json:"count"`
	NextAfter       string              `json:"next_after"`
}

// FederationHealth answers GET /federation/health.
type FederationHealth struct {
	ContractVersion int    `json:"contract_version"`
	ServerVersion   string `json:"server_version"`
	ServerCommit    string `json:"server_commit,omitempty"`
	// Documents, Relations and Holdings count the rows of the three
	// catalogue snapshots at this moment.
	Documents int64 `json:"documents"`
	Relations int64 `json:"relations"`
	Holdings  int64 `json:"holdings"`
	// CatalogueUpdatedAt is the newest source_updated_at of the catalogue:
	// the last vbpl.vn snapshot imported (nil when none).
	CatalogueUpdatedAt *time.Time `json:"catalogue_updated_at"`
	// ServerTime is the central server's clock.
	ServerTime time.Time `json:"server_time"`
}

// FederationCatalogueCounts are the snapshot row counts.
type FederationCatalogueCounts struct {
	Documents          int64
	Relations          int64
	Holdings           int64
	CatalogueUpdatedAt *time.Time
}

// FederationDocumentRequest is the body of POST /federation/requests: a
// province reports a central document number it lacks.
type FederationDocumentRequest struct {
	DocumentNumber string `json:"document_number"`
	Title          string `json:"title,omitempty"`
	Note           string `json:"note,omitempty"`
}

// Outcomes of a federation document request.
const (
	// FederationRequestRecorded: filed (or counted again) in the queue.
	FederationRequestRecorded = "recorded"
	// FederationRequestHeld: the central server already holds the full
	// text; nothing filed (refresh the holdings snapshot).
	FederationRequestHeld = "held"
	// FederationRequestRejected: a SuperAdmin turned the document down.
	FederationRequestRejected = "rejected"
	// FederationRequestExpired: the catalogue says it is fully expired;
	// nothing filed.
	FederationRequestExpired = "expired"
	// FederationRequestIgnored: not a normative document number (an
	// organization's own paperwork is never on vbpl.vn); nothing filed.
	FederationRequestIgnored = "ignored"
)

// FederationDocumentRequestResult answers POST /federation/requests.
type FederationDocumentRequestResult struct {
	ContractVersion int    `json:"contract_version"`
	Status          string `json:"status"`
	// NumberKey is the normalized số hiệu.
	NumberKey string `json:"number_key"`
	// Requests are the queue rows filed or found, one per catalogue
	// document the number names (one with legal_document_id "" when the
	// catalogue does not know it).
	Requests []FederationRequestRow `json:"requests,omitempty"`
}

// FederationRequestRow is the asker's view of one queue row.
type FederationRequestRow struct {
	ID              string `json:"id"`
	LegalDocumentID string `json:"legal_document_id"`
	Status          string `json:"status"`
	RequestCount    int    `json:"request_count"`
}

// FederationRequestPeerPrefix prefixes last_session_id of a queue row filed
// by a peer server ("federation:<key id>"): the queue counts one peer once
// per open request, as it counts one chat session once.
const FederationRequestPeerPrefix = "federation:"

// FederationRequestDetailOrigin is the Detail key naming the peer that first
// filed a request.
const FederationRequestDetailOrigin = "federation"

// FederationPeer identifies the calling peer server (its API key).
type FederationPeer struct {
	KeyID uint64
	Name  string
}

// FederationReadParams are the query parameters of
// GET /federation/documents/:id.
type FederationReadParams struct {
	// Offset / Limit page the chunks in reading order (limit max 100).
	Offset int
	Limit  int
	// Query returns the chunks containing the words, with context.
	Query string
	// Section fetches one Điều/Khoản/Điểm/Chương ("khoản 2 Điều 17")
	// through search_document_section instead of paging.
	Section string
	// Context adds neighbours around a chunk when id is a chunk id.
	Context int
}
