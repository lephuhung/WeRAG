package types

import "time"

// LegalDocument is one row of the platform-wide legal catalogue: the
// metadata of a Vietnamese legal document (no full text), imported from a
// vbpl.vn snapshot. Not tenant-scoped — public law is the same for everyone.
//
// Status is the portal's wording at SourceUpdatedAt ("Còn hiệu lực",
// "Hết hiệu lực toàn bộ", …); it is a snapshot, not a live mirror.
type LegalDocument struct {
	ID              string     `json:"id"                gorm:"type:varchar(64);primaryKey"`
	Source          string     `json:"source"            gorm:"type:varchar(32);not null;default:'vbpl'"`
	DocumentNumber  string     `json:"document_number"   gorm:"type:varchar(128);not null;default:''"`
	NumberKey       string     `json:"-"                 gorm:"type:varchar(128);not null;default:'';index"`
	Title           string     `json:"title"             gorm:"type:text;not null;default:''"`
	DocType         string     `json:"doc_type"          gorm:"type:varchar(64);not null;default:''"`
	Issuer          string     `json:"issuer"            gorm:"type:varchar(255);not null;default:''"`
	Signer          string     `json:"signer"            gorm:"type:varchar(255);not null;default:''"`
	SignerTitle     string     `json:"signer_title"      gorm:"type:varchar(255);not null;default:''"`
	Field           string     `json:"field"             gorm:"type:text;not null;default:''"`
	IssuedOn        *time.Time `json:"issued_on"         gorm:"type:date"`
	EffectiveOn     *time.Time `json:"effective_on"      gorm:"type:date"`
	ExpiredOn       *time.Time `json:"expired_on"        gorm:"type:date"`
	Status          string     `json:"status"            gorm:"type:varchar(64);not null;default:''"`
	SourceUpdatedAt *time.Time `json:"source_updated_at"`
	// ReviewedAt is set once a SuperAdmin confirmed the row: from then on
	// it is the curated truth and a re-import parks differing portal
	// values in SourcePending instead of overwriting.
	ReviewedBy    string     `json:"reviewed_by"    gorm:"type:varchar(36);not null;default:''"`
	ReviewedAt    *time.Time `json:"reviewed_at"`
	SourcePending JSON       `json:"source_pending" gorm:"type:jsonb"`
	// Origin tells who owns the row (LegalOriginLocal / LegalOriginUpstream).
	Origin    string    `json:"origin"     gorm:"type:varchar(16);not null;default:'local'"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Catalogue row owners (legal_documents.origin, legal_document_relations.origin).
const (
	// LegalOriginLocal: written by this server — its vbpl import, a legal
	// feed, a SuperAdmin review. Every row of a server without an upstream.
	LegalOriginLocal = "local"
	// LegalOriginUpstream: copied from the upstream server's catalogue by
	// the nightly federation sync, the only writer of these rows. Local
	// writers leave them alone, except the province's own import claiming
	// a document of its province (LegalCatalogRepository.ClaimUpstreamDocuments).
	LegalOriginUpstream = "upstream"
)

// IsUpstream reports whether the row was copied from the upstream server.
func (d *LegalDocument) IsUpstream() bool { return d != nil && d.Origin == LegalOriginUpstream }

// LegalSupersededScoreFactor scales the rerank score of a search result
// whose reviewed legal document was replaced or ended: it stays findable
// (questions about the old rule) but ranks after in-force law.
const LegalSupersededScoreFactor = 0.75

// LegalDocumentSourceManual marks catalogue rows a reviewer added by hand.
const LegalDocumentSourceManual = "manual"

// LegalDocumentSourceVBPL marks catalogue rows imported from vbpl.vn.
const LegalDocumentSourceVBPL = "vbpl"

// LegalStatusUnknown is the catalogue status of a document whose validity
// no source stated ("Chưa xác định"; the portal uses the same words).
const LegalStatusUnknown = "Chưa xác định"

// IsFeedRow reports whether the row was created by a legal feed push (a
// document vbpl.vn did not list yet, e.g. source "tvpl"): a provisional row
// that a later vbpl import of the same document replaces.
func (d *LegalDocument) IsFeedRow() bool {
	if d == nil {
		return false
	}
	s := d.Source
	return s != "" && s != LegalDocumentSourceVBPL && s != LegalDocumentSourceManual
}

// Unverified reports whether the row's values come only from a legal feed:
// a feed row no SuperAdmin has confirmed yet.
func (d *LegalDocument) Unverified() bool { return d.IsFeedRow() && d.ReviewedAt == nil }

// LegalSourceLabel names a catalogue source for a reader ("tvpl" →
// "thuvienphapluat.vn"; "vbpl" and other names as they are).
func LegalSourceLabel(source string) string {
	switch source {
	case "tvpl":
		return "thuvienphapluat.vn"
	case "":
		return "nguồn"
	}
	return source
}

// LegalUnverifiedNote is how an answer qualifies an Unverified row.
func LegalUnverifiedNote(d *LegalDocument) string {
	return "dòng danh mục lấy từ " + LegalSourceLabel(d.Source) +
		", chưa có trên vbpl.vn và chưa được SuperAdmin đối chiếu: trạng thái, ngày tháng chỉ để tham khảo"
}

// LegalReviewerVBPL is the reviewed_by of links approved without a reviewer:
// the knowledge was imported from vbpl.vn and names its catalogue row.
const LegalReviewerVBPL = "vbpl-import"

// TableName returns the table name for LegalDocument.
func (LegalDocument) TableName() string { return "legal_documents" }

// LegalRelation names what a document does to another one. Edges are stored
// in one direction only: FromID <relation> ToID (e.g. FromID replaces ToID).
type LegalRelation string

const (
	LegalRelationReplaces         LegalRelation = "replaces"
	LegalRelationRepeals          LegalRelation = "repeals"
	LegalRelationExpires          LegalRelation = "expires"
	LegalRelationPartiallyExpires LegalRelation = "partially_expires"
	LegalRelationSuspends         LegalRelation = "suspends"
	LegalRelationAmends           LegalRelation = "amends"
	LegalRelationGuides           LegalRelation = "guides"
	LegalRelationInterprets       LegalRelation = "interprets"
	LegalRelationConsolidates     LegalRelation = "consolidates"
	LegalRelationCorrects         LegalRelation = "corrects"
	LegalRelationBasedOn          LegalRelation = "based_on"
	LegalRelationReferences       LegalRelation = "references"
	LegalRelationRelated          LegalRelation = "related"
)

// LegalDocumentRelation is one directed edge of the legal catalogue.
type LegalDocumentRelation struct {
	FromID      string        `json:"from_id"      gorm:"type:varchar(64);primaryKey"`
	ToID        string        `json:"to_id"        gorm:"type:varchar(64);primaryKey;index"`
	Relation    LegalRelation `json:"relation"     gorm:"type:varchar(32);primaryKey"`
	SourceLabel string        `json:"source_label" gorm:"type:varchar(128);not null;default:''"`
	// Origin tells who owns the edge (LegalOriginLocal / LegalOriginUpstream).
	Origin    string    `json:"origin"     gorm:"type:varchar(16);not null;default:'local'"`
	CreatedAt time.Time `json:"created_at"`
}

// TableName returns the table name for LegalDocumentRelation.
func (LegalDocumentRelation) TableName() string { return "legal_document_relations" }

// LegalUpstreamHolding records that the upstream server holds the full
// text of a catalogue document in one of its public KBs. The ids are the
// upstream server's; one document may be held by several knowledges.
type LegalUpstreamHolding struct {
	LegalDocumentID   string    `json:"legal_document_id"   gorm:"type:varchar(64);primaryKey"`
	KnowledgeID       string    `json:"knowledge_id"        gorm:"type:varchar(36);primaryKey"`
	KnowledgeBaseID   string    `json:"knowledge_base_id"   gorm:"type:varchar(36);not null;default:''"`
	KnowledgeBaseName string    `json:"knowledge_base_name" gorm:"type:text;not null;default:''"`
	Title             string    `json:"title"               gorm:"type:text;not null;default:''"`
	SyncedAt          time.Time `json:"synced_at"`
}

// TableName returns the table name for LegalUpstreamHolding.
func (LegalUpstreamHolding) TableName() string { return "legal_upstream_holdings" }

// LegalUpstreamApplyCount counts what one snapshot apply did to one table.
type LegalUpstreamApplyCount struct {
	Inserted  int `json:"inserted"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Deleted   int `json:"deleted"`
	// SkippedLocal: snapshot rows left out because this server owns the
	// id (a local document, or for relations a local end or a local edge
	// under the same key).
	SkippedLocal int `json:"skipped_local"`
	// SkippedMissing: relations whose ends are not both upstream documents
	// after the apply; invalid rows (empty ids) are counted here too.
	SkippedMissing int `json:"skipped_missing"`
}

// LegalUpstreamApplyStats is the result of applying one upstream snapshot.
type LegalUpstreamApplyStats struct {
	Documents LegalUpstreamApplyCount `json:"documents"`
	Relations LegalUpstreamApplyCount `json:"relations"`
	Holdings  LegalUpstreamApplyCount `json:"holdings"`
}

// Changed reports whether the apply wrote anything.
func (s LegalUpstreamApplyStats) Changed() bool {
	for _, c := range []LegalUpstreamApplyCount{s.Documents, s.Relations, s.Holdings} {
		if c.Inserted+c.Updated+c.Deleted > 0 {
			return true
		}
	}
	return false
}

// LegalOriginCounts counts catalogue rows by owner, for a status page.
type LegalOriginCounts struct {
	LocalDocuments    int64 `json:"local_documents"`
	UpstreamDocuments int64 `json:"upstream_documents"`
	LocalRelations    int64 `json:"local_relations"`
	UpstreamRelations int64 `json:"upstream_relations"`
	UpstreamHoldings  int64 `json:"upstream_holdings"`
}

// LegalRelationLink is a relation seen from one catalogue document: the
// other document and whether it acts on this one (Incoming) or this one
// acts on it.
type LegalRelationLink struct {
	Relation LegalRelation  `json:"relation"`
	Incoming bool           `json:"incoming"`
	Other    *LegalDocument `json:"other"`
}

// LegalStatusReport is the catalogue's answer for one document.
type LegalStatusReport struct {
	Document *LegalDocument      `json:"document"`
	Links    []LegalRelationLink `json:"links"`
	// UpstreamKnowledge are the upstream server's copies of an upstream
	// document (federation; ids carry FederationUpstreamIDPrefix). Empty on
	// a server without an upstream.
	UpstreamKnowledge []LegalKnowledgeRef `json:"upstream_knowledge,omitempty"`
}

// LegalRelatedMode names a walk over the relation graph from one document.
type LegalRelatedMode string

const (
	// LegalRelatedGuidance follows "is guided by" down: Luật → Nghị định →
	// Thông tư that detail or guide it.
	LegalRelatedGuidance LegalRelatedMode = "guidance"
	// LegalRelatedAmendments lists what amends, corrects or consolidates it.
	LegalRelatedAmendments LegalRelatedMode = "amendments"
	// LegalRelatedHistory follows replacement and repeal both ways: the
	// versions before and after it.
	LegalRelatedHistory LegalRelatedMode = "history"
	// LegalRelatedBasis follows "based on" and "guides" up to the law it
	// implements.
	LegalRelatedBasis LegalRelatedMode = "basis"
)

// LegalKnowledgeRef is a copy of a catalogue document in a public KB, with
// an approved legal link. Upstream marks a copy held by the upstream
// (central) server — "Kho pháp luật trung ương": its knowledge and KB ids
// carry FederationUpstreamIDPrefix and are read through the federation API.
type LegalKnowledgeRef struct {
	KnowledgeID       string `json:"knowledge_id"`
	KnowledgeBaseID   string `json:"knowledge_base_id"`
	KnowledgeBaseName string `json:"knowledge_base_name"`
	Title             string `json:"title"`
	Upstream          bool   `json:"upstream,omitempty"`
}

// FederationUpstreamStoreName is how a copy held by the upstream server is
// named to users and the model.
const FederationUpstreamStoreName = "Kho pháp luật trung ương"

// LegalRelatedDocument is a document reached by a relation walk: Relation
// and Incoming describe the edge from ParentID (Incoming = this document
// acts on the parent).
type LegalRelatedDocument struct {
	Document  *LegalDocument      `json:"document"`
	Depth     int                 `json:"depth"`
	ParentID  string              `json:"parent_id"`
	Relation  LegalRelation       `json:"relation"`
	Incoming  bool                `json:"incoming"`
	Knowledge []LegalKnowledgeRef `json:"knowledge,omitempty"`
}

// LegalExpansion is a document related to a search hit through the relation
// graph: Anchor is the hit's catalogue document, AnchorKnowledgeID the hit.
type LegalExpansion struct {
	Anchor            *LegalDocument       `json:"anchor"`
	AnchorKnowledgeID string               `json:"anchor_knowledge_id"`
	Related           LegalRelatedDocument `json:"related"`
}

// LegalRelatedReport is the result of one relation walk.
type LegalRelatedReport struct {
	Document *LegalDocument         `json:"document"`
	Mode     LegalRelatedMode       `json:"mode"`
	Related  []LegalRelatedDocument `json:"related"`
	// Truncated reports that a level held more documents than the walk keeps.
	Truncated bool `json:"truncated"`
}

// LegalReviewStatus is the review state of a knowledge's legal identity.
type LegalReviewStatus string

const (
	// LegalReviewPending: suggested by the parser, not yet confirmed.
	LegalReviewPending LegalReviewStatus = "pending"
	// LegalReviewApproved: a SuperAdmin confirmed the linked catalogue row.
	LegalReviewApproved LegalReviewStatus = "approved"
	// LegalReviewRejected: not a legal document (or not worth tracking).
	LegalReviewRejected LegalReviewStatus = "rejected"
)

// LegalDocumentLink ties a knowledge of a platform public KB to its
// catalogue row, with the parser's suggestion and the review state.
type LegalDocumentLink struct {
	KnowledgeID     string            `json:"knowledge_id"      gorm:"type:varchar(36);primaryKey"`
	KnowledgeBaseID string            `json:"knowledge_base_id" gorm:"type:varchar(36);not null"`
	LegalDocumentID string            `json:"legal_document_id" gorm:"type:varchar(64);not null;default:'';index"`
	ReviewStatus    LegalReviewStatus `json:"review_status"     gorm:"type:varchar(16);not null;default:'pending';index"`
	Suggestion      JSON              `json:"suggestion"        gorm:"type:jsonb"`
	ReviewedBy      string            `json:"reviewed_by"       gorm:"type:varchar(36);not null;default:''"`
	ReviewedAt      *time.Time        `json:"reviewed_at"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// TableName returns the table name for LegalDocumentLink.
func (LegalDocumentLink) TableName() string { return "legal_document_links" }

// LegalIdentitySuggestion is what the header parse proposes for a
// knowledge, stored on its link for the reviewer.
type LegalIdentitySuggestion struct {
	DocumentNumber string `json:"document_number,omitempty"`
	DocType        string `json:"doc_type,omitempty"`
	Issuer         string `json:"issuer,omitempty"`
	IssuedOn       string `json:"issued_on,omitempty"` // dd/mm/yyyy as printed
	// CatalogMatches are catalogue rows whose number key equals the parsed
	// số hiệu (several when the number is shared).
	CatalogMatches []string `json:"catalog_matches,omitempty"`
}

// LegalReviewItem is one row of the SuperAdmin review queue.
type LegalReviewItem struct {
	Link              *LegalDocumentLink       `json:"link"`
	KnowledgeTitle    string                   `json:"knowledge_title"`
	KnowledgeBaseName string                   `json:"knowledge_base_name"`
	Suggestion        *LegalIdentitySuggestion `json:"suggestion,omitempty"`
	Document          *LegalDocument           `json:"document,omitempty"`
	Candidates        []*LegalDocument         `json:"candidates,omitempty"`
	// SupersededBy lists catalogue documents that replace, repeal or end
	// the linked one; InKB tells whether each is itself in a public KB.
	SupersededBy []LegalSupersession `json:"superseded_by,omitempty"`
	// ExpiredBases (list basis_expired only) are the upstream documents the
	// linked local one is based on or details that no longer apply.
	ExpiredBases []LegalExpiredBasis `json:"expired_bases,omitempty"`
}

// LegalSupersession is a newer document acting on a linked one. InKB means
// its full text is readable from this server: an approved copy in a public
// KB here, or (federation) a copy held by the upstream server. InUpstream
// marks the second case only — no copy here, the upstream server's
// "Kho pháp luật trung ương" holds it.
type LegalSupersession struct {
	Relation   LegalRelation  `json:"relation"`
	Document   *LegalDocument `json:"document"`
	InKB       bool           `json:"in_kb"`
	InUpstream bool           `json:"in_upstream,omitempty"`
}

// LegalReviewDecision is the SuperAdmin's answer for one knowledge.
type LegalReviewDecision struct {
	// Action is "approve" or "reject".
	Action string `json:"action"`
	// LegalDocumentID picks an existing catalogue row; empty with a
	// Document creates a manual row.
	LegalDocumentID string `json:"legal_document_id"`
	// Document carries the reviewed fields written onto the row.
	Document *LegalDocumentFields `json:"document"`
}

// LegalDocumentFields are the reviewer-editable fields of a catalogue row.
// Dates are YYYY-MM-DD; empty clears.
type LegalDocumentFields struct {
	DocumentNumber string `json:"document_number"`
	Title          string `json:"title"`
	DocType        string `json:"doc_type"`
	Issuer         string `json:"issuer"`
	Signer         string `json:"signer"`
	Field          string `json:"field"`
	IssuedOn       string `json:"issued_on"`
	EffectiveOn    string `json:"effective_on"`
	ExpiredOn      string `json:"expired_on"`
	Status         string `json:"status"`
}

// LegalSpellcheckItem is one chunk text sent for proofreading — the text as
// the reviewer currently has it, saved or not.
type LegalSpellcheckItem struct {
	ChunkID string `json:"chunk_id"`
	Content string `json:"content"`
}

// LegalSpellcheckFinding is one spelling error in a chunk; Wrong is copied
// verbatim from the submitted content.
type LegalSpellcheckFinding struct {
	ChunkID string `json:"chunk_id"`
	Wrong   string `json:"wrong"`
	Correct string `json:"correct"`
	Reason  string `json:"reason"`
}
