package types

// LegalUpstreamReadOnlyMessage refuses a local write on a catalogue row the
// upstream server curates (origin upstream): the nightly sync owns it.
const LegalUpstreamReadOnlyMessage = "Dòng danh mục này do máy chủ cấp trên quản lý, chỉ đọc tại đây"

// LegalUpstreamReadOnlyReason is the details.reason of that refusal, for a
// client that tells it apart from other conflicts.
const LegalUpstreamReadOnlyReason = "upstream_read_only"

// LegalReviewListFilter selects one page of the SuperAdmin review list.
type LegalReviewListFilter struct {
	// Status is pending, approved, rejected, alerts, source_changed,
	// basis_expired or "" (every link).
	Status string
	// KnowledgeBaseID keeps one KB ("" = every KB).
	KnowledgeBaseID string
	// Origin keeps links whose catalogue row has this origin
	// (LegalOriginLocal / LegalOriginUpstream); "" = any, links without a
	// catalogue row included.
	Origin string
}

// LegalExpiredBasis is an upstream document a local one is based on (or
// details / guides) that no longer applies: fully expired, or ended by a
// newer document in force.
type LegalExpiredBasis struct {
	// Relation is the edge from the local document (based_on or guides).
	Relation LegalRelation `json:"relation"`
	// RelationLabel words Relation for the reviewer ("Căn cứ", …).
	RelationLabel string `json:"relation_label"`
	// Document is the upstream basis (status, expired_on, origin …).
	Document *LegalDocument `json:"document"`
	// ReplacedBy lists the documents replacing, repealing or ending the
	// basis, when the relation graph names any.
	ReplacedBy []LegalSupersession `json:"replaced_by"`
}
