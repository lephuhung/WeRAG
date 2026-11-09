package service

import (
	"context"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
)

// LegalReviewStatusBasisExpired lists approved local documents still in
// force whose upstream basis (a document they are based on, detail or
// guide) no longer applies: "văn bản của tỉnh có căn cứ trung ương đã hết
// hiệu lực". Read-only: the SuperAdmin decides what to do.
const LegalReviewStatusBasisExpired = "basis_expired"

// legalBasisLabels words a basis edge from the local document.
var legalBasisLabels = map[types.LegalRelation]string{
	types.LegalRelationBasedOn: "Căn cứ",
	types.LegalRelationGuides:  "Quy định chi tiết, hướng dẫn thi hành",
}

// legalStatusFullyExpired reports whether a catalogue status says the
// document no longer applies at all ("Hết hiệu lực toàn bộ").
func legalStatusFullyExpired(status string) bool {
	return strings.HasPrefix(status, LegalExpiredStatusPrefix)
}

// legalLinkEnds reports whether an incoming superseding edge
// (legalSupersedingRelations) ends the document now: the acting document
// is in effect and replaces or expires it. A repeal may be partial, so it
// does not end the document on its own. The basis_expired SQL
// (repository legalEndedSQL) is the same rule.
func legalLinkEnds(l types.LegalRelationLink, now time.Time) bool {
	o := l.Other
	if o == nil || !l.Incoming || l.Relation == types.LegalRelationRepeals {
		return false
	}
	return o.EffectiveOn == nil || !o.EffectiveOn.After(now)
}

// legalUpstreamReadOnly refuses a local write on an upstream catalogue row.
func legalUpstreamReadOnly(id string) error {
	return errors.NewConflictError(types.LegalUpstreamReadOnlyMessage).WithDetails(map[string]any{
		"reason": types.LegalUpstreamReadOnlyReason, "legal_document_id": id,
	})
}

// legalFieldsChange reports whether applying the reviewer's fields would
// change the row (the review form sends the picked row's own values back
// when the reviewer edited nothing).
func legalFieldsChange(doc *types.LegalDocument, f *types.LegalDocumentFields) bool {
	day := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format("2006-01-02")
	}
	pairs := [][2]string{
		{doc.DocumentNumber, f.DocumentNumber}, {doc.Title, f.Title}, {doc.DocType, f.DocType},
		{doc.Issuer, f.Issuer}, {doc.Signer, f.Signer}, {doc.Field, f.Field}, {doc.Status, f.Status},
		{day(doc.IssuedOn), f.IssuedOn}, {day(doc.EffectiveOn), f.EffectiveOn}, {day(doc.ExpiredOn), f.ExpiredOn},
	}
	for _, p := range pairs {
		if strings.TrimSpace(p[0]) != strings.TrimSpace(p[1]) {
			return true
		}
	}
	return false
}

// addExpiredBases fills item.ExpiredBases: the upstream documents the
// linked local document is based on / details (outgoing based_on, guides)
// that no longer apply, each with the documents acting on it.
func (s *legalReviewService) addExpiredBases(ctx context.Context, item *types.LegalReviewItem) error {
	if item.Document == nil {
		return nil
	}
	bases, err := s.catalog.ListLinks(ctx, item.Document.ID, repository.LegalBasisRelations, nil)
	if err != nil {
		return err
	}
	now := time.Now()
	seen := map[string]bool{}
	for _, b := range bases {
		basis := b.Other
		if !basis.IsUpstream() || seen[basis.ID+"|"+string(b.Relation)] {
			continue
		}
		seen[basis.ID+"|"+string(b.Relation)] = true
		acting, err := s.catalog.ListLinks(ctx, basis.ID, nil, legalSupersedingRelations)
		if err != nil {
			return err
		}
		ended := legalStatusFullyExpired(basis.Status)
		for _, l := range acting {
			ended = ended || legalLinkEnds(l, now)
		}
		if !ended {
			continue
		}
		eb := types.LegalExpiredBasis{
			Relation: b.Relation, RelationLabel: legalBasisLabels[b.Relation], Document: basis,
			ReplacedBy: []types.LegalSupersession{},
		}
		if len(acting) > 0 {
			ids := make([]string, 0, len(acting))
			for _, l := range acting {
				ids = append(ids, l.Other.ID)
			}
			inKB, err := s.reviews.ApprovedDocumentIDs(ctx, ids)
			if err != nil {
				return err
			}
			for _, l := range acting {
				eb.ReplacedBy = append(eb.ReplacedBy, types.LegalSupersession{
					Relation: l.Relation, Document: l.Other, InKB: inKB[l.Other.ID],
				})
			}
		}
		item.ExpiredBases = append(item.ExpiredBases, eb)
	}
	return nil
}
