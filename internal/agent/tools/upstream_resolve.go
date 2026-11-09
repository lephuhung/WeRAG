package tools

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
)

// A provincial server holds no national legal text, only the national
// catalogue (legal_documents rows of origin "upstream") and the upstream's
// holdings (legal_upstream_holdings). When the model names a document by số
// hiệu or by name instead of an id — search_document_section(document_number=…)
// or read_document(id="02/2011/QH13") — and this server has no copy of its
// own, the reference is resolved through that catalogue to the upstream's
// copy ("tw-" knowledge id) and the read is proxied to the upstream, so the
// province answers what a single server holding the document would.
// Local copies always come first: the tools try them before this.

// UpstreamReferenceCatalog is what the resolution needs of the legal
// catalogue (interfaces.LegalCatalogService satisfies it): Lookup fills
// LegalStatusReport.UpstreamKnowledge with the upstream copies.
type UpstreamReferenceCatalog interface {
	Lookup(ctx context.Context, documentNumber, title string, limit int) ([]*types.LegalStatusReport, error)
	Candidates(ctx context.Context, documentNumber, docType string, limit int) ([]*types.LegalDocument, int, error)
}

// LegalNameResolveFunc resolves a document cited by name ("Luật Khiếu
// nại", "Luật Đất đai 2013") to the catalogue document in force today:
// chosen when the name is unambiguous, else the candidates (newest first).
type LegalNameResolveFunc func(ctx context.Context, name string) (chosen *types.LegalDocument,
	candidates []*types.LegalDocument, err error)

// upstreamCandidateRefCap bounds the candidates whose upstream copy is
// looked up one by one (the others are listed by số hiệu only).
const upstreamCandidateRefCap = 5

// upstreamDocMatch is one catalogue document and the upstream copy to
// read (Ref.KnowledgeID empty when not looked up or not held).
type upstreamDocMatch struct {
	Document *types.LegalDocument
	Ref      types.LegalKnowledgeRef
}

// upstreamResolution is the outcome of resolving a reference.
type upstreamResolution struct {
	// Chosen is the document meant, with an upstream copy.
	Chosen *upstreamDocMatch
	// Candidates: the reference fits several documents (ambiguous).
	Candidates []upstreamDocMatch
	// Unheld: the catalogue knows a matching document but the upstream
	// holds no full text of it.
	Unheld bool
}

// upstreamResolver resolves document references for one tool.
type upstreamResolver struct {
	catalog UpstreamReferenceCatalog
	names   LegalNameResolveFunc
}

func (r upstreamResolver) configured() bool { return r.catalog != nil }

// resolve maps a written reference to the upstream copy of the catalogue
// document it names. Disambiguation follows the local path
// (documentNumberScore: exact số hiệu, doc type, year) plus the issuer and
// the validity the catalogue records; a name goes through the name
// resolver (the law of that name in force today).
func (r upstreamResolver) resolve(ctx context.Context, reference string) (upstreamResolution, error) {
	var none upstreamResolution
	reference = strings.TrimSpace(reference)
	if !r.configured() || reference == "" {
		return none, nil
	}
	parsed := vietnamese_legal.ParseReference(reference)
	switch {
	case strings.Contains(parsed.DocumentNumber, "/"):
		reports, err := r.catalog.Lookup(ctx, parsed.DocumentNumber, "", 0)
		if err != nil {
			return none, err
		}
		return pickUpstreamReports(reports, parsed), nil
	case parsed.NumberRaw != "":
		docType := ""
		if dt := vietnamese_legal.DocTypeBySlug(parsed.DocTypeSlug); dt != nil {
			docType = dt.Name
		}
		if docType == "" {
			// a bare number with no type ("số 53") names nothing in a
			// catalogue of 47 000 documents
			return none, nil
		}
		docs, _, err := r.catalog.Candidates(ctx, parsed.NumberRaw, docType, sectionSearchAmbiguityCap*5)
		if err != nil {
			return none, err
		}
		var kept []*types.LegalDocument
		for _, d := range docs {
			if d != nil && legalDocHasYear(d, parsed.Year) {
				kept = append(kept, d)
			}
		}
		return r.withRefs(ctx, kept)
	default:
		name := reference
		if sec := parsed.SectionReference; sec != "" {
			// "Điều 28 Luật Khiếu nại": the citation is not part of the name
			name = strings.Join(strings.Fields(strings.Replace(name, sec, " ", 1)), " ")
		}
		if r.names != nil {
			chosen, candidates, err := r.names(ctx, name)
			if err != nil {
				return none, err
			}
			if chosen != nil {
				candidates = []*types.LegalDocument{chosen}
			}
			return r.withRefs(ctx, candidates)
		}
		reports, err := r.catalog.Lookup(ctx, "", name, 0)
		if err != nil {
			return none, err
		}
		return pickUpstreamReports(reports, parsed), nil
	}
}

// withRefs looks up the upstream copies of catalogue documents found
// without them (bare number, name): one is chosen when it alone is held.
func (r upstreamResolver) withRefs(ctx context.Context, docs []*types.LegalDocument) (upstreamResolution, error) {
	var res upstreamResolution
	var held []upstreamDocMatch
	var unlooked []upstreamDocMatch
	for i, d := range docs {
		if i >= upstreamCandidateRefCap {
			if d.IsUpstream() {
				unlooked = append(unlooked, upstreamDocMatch{Document: d})
			}
			continue
		}
		ref, ok, err := r.upstreamCopy(ctx, d)
		if err != nil {
			return res, err
		}
		if ok {
			held = append(held, upstreamDocMatch{Document: d, Ref: ref})
		}
	}
	switch {
	case len(held) == 1 && len(unlooked) == 0:
		res.Chosen = &held[0]
	case len(held)+len(unlooked) > 0:
		res.Candidates = append(held, unlooked...)
	default:
		res.Unheld = len(docs) > 0
	}
	return res, nil
}

// upstreamCopy is the first upstream copy of a catalogue document.
func (r upstreamResolver) upstreamCopy(ctx context.Context, d *types.LegalDocument) (types.LegalKnowledgeRef, bool, error) {
	if d == nil || !d.IsUpstream() || strings.TrimSpace(d.DocumentNumber) == "" {
		return types.LegalKnowledgeRef{}, false, nil
	}
	reports, err := r.catalog.Lookup(ctx, d.DocumentNumber, "", 0)
	if err != nil {
		return types.LegalKnowledgeRef{}, false, err
	}
	for _, rep := range reports {
		if rep != nil && rep.Document != nil && rep.Document.ID == d.ID && len(rep.UpstreamKnowledge) > 0 {
			return rep.UpstreamKnowledge[0], true, nil
		}
	}
	return types.LegalKnowledgeRef{}, false, nil
}

// pickUpstreamReports narrows catalogue matches of a số hiệu (or title
// words) to the document meant: exact số hiệu over a prefix, then doc type,
// year, issuer and validity; only documents the upstream holds count.
func pickUpstreamReports(reports []*types.LegalStatusReport, parsed vietnamese_legal.ParsedReference) upstreamResolution {
	var res upstreamResolution
	var docs []*types.LegalStatusReport
	wantType := ""
	if dt := vietnamese_legal.DocTypeBySlug(parsed.DocTypeSlug); dt != nil {
		wantType = vietnamese_legal.DocTypeClass(dt.Name)
	}
	for _, rep := range reports {
		if rep == nil || rep.Document == nil {
			continue
		}
		d := rep.Document
		if wantType != "" && d.DocType != "" && vietnamese_legal.DocTypeClass(d.DocType) != wantType {
			continue
		}
		if !legalDocHasYear(d, parsed.Year) {
			continue
		}
		docs = append(docs, rep)
	}
	if len(docs) == 0 {
		return res
	}
	if want := vietnamese_legal.NormalizeDocumentNumber(parsed.DocumentNumber); want != "" {
		docs = preferReports(docs, func(r *types.LegalStatusReport) bool {
			return vietnamese_legal.NormalizeDocumentNumber(r.Document.DocumentNumber) == want
		})
	}
	var held []*types.LegalStatusReport
	for _, r := range docs {
		if len(r.UpstreamKnowledge) > 0 {
			held = append(held, r)
		}
	}
	if len(held) == 0 {
		res.Unheld = true
		return res
	}
	if issuer := strings.ToLower(strings.TrimSpace(parsed.IssuingAgencyText)); issuer != "" {
		held = preferReports(held, func(r *types.LegalStatusReport) bool {
			return strings.Contains(strings.ToLower(r.Document.Issuer), issuer)
		})
	}
	held = preferReports(held, func(r *types.LegalStatusReport) bool { return legalDocInForce(r.Document) })
	if len(held) == 1 {
		res.Chosen = &upstreamDocMatch{Document: held[0].Document, Ref: held[0].UpstreamKnowledge[0]}
		return res
	}
	if len(held) > sectionSearchAmbiguityCap {
		held = held[:sectionSearchAmbiguityCap]
	}
	for _, r := range held {
		res.Candidates = append(res.Candidates, upstreamDocMatch{Document: r.Document, Ref: r.UpstreamKnowledge[0]})
	}
	return res
}

// preferReports keeps the reports keep accepts, unless none does.
func preferReports(in []*types.LegalStatusReport, keep func(*types.LegalStatusReport) bool) []*types.LegalStatusReport {
	var out []*types.LegalStatusReport
	for _, r := range in {
		if keep(r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return in
	}
	return out
}

// legalDocHasYear reports whether a catalogue document fits a written year
// (in its số hiệu or its issue date); true when no year was written.
func legalDocHasYear(d *types.LegalDocument, year string) bool {
	if year == "" {
		return true
	}
	if strings.Contains(d.DocumentNumber, year) || strings.Contains(d.Title, year) {
		return true
	}
	return d.IssuedOn != nil && d.IssuedOn.Format("2006") == year
}

// legalDocInForce reports whether the catalogue holds a document wholly or
// partly in force.
func legalDocInForce(d *types.LegalDocument) bool {
	s := strings.TrimSpace(d.Status)
	return strings.EqualFold(s, legalStatusInForce) || strings.EqualFold(s, legalStatusPartlyExpired)
}

// looksLikeDocumentReference reports whether a read_document id is a
// written reference rather than a handle or id: a số hiệu ("02/2011/QH13")
// or a name of several words ("Luật Khiếu nại"). Handles (dN, cN) and ids
// (UUIDs) have neither a slash nor a space.
func looksLikeDocumentReference(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	if _, ok := NormalizeUpstreamID(id); ok {
		return false
	}
	hasLetter := false
	for _, r := range id {
		if unicode.IsLetter(r) {
			hasLetter = true
			break
		}
	}
	return hasLetter && (strings.Contains(id, "/") || strings.ContainsAny(id, " \t"))
}

// upstreamCandidateRow is the data row of an upstream candidate.
func upstreamCandidateRow(m upstreamDocMatch) map[string]interface{} {
	d := m.Document
	row := map[string]interface{}{
		"knowledge_id":      m.Ref.KnowledgeID,
		"title":             strings.TrimSpace(d.Title),
		"document_number":   d.DocumentNumber,
		"legal_document_id": d.ID,
		"origin":            UpstreamOrigin,
		"origin_label":      UpstreamOriginLabel,
		"is_faq":            false,
	}
	if m.Ref.KnowledgeBaseName != "" {
		row["knowledge_base_name"] = m.Ref.KnowledgeBaseName
	}
	if d.Status != "" {
		row["status"] = d.Status
	}
	if d.IssuedOn != nil {
		row["issued_on"] = d.IssuedOn.Format("2006-01-02")
	}
	return row
}

// writeUpstreamCandidateXML writes one upstream candidate line.
func writeUpstreamCandidateXML(b *strings.Builder, m upstreamDocMatch) {
	d := m.Document
	b.WriteString("<document")
	if m.Ref.KnowledgeID != "" {
		fmt.Fprintf(b, " knowledge_id=\"%s\"", xmlEscape(m.Ref.KnowledgeID))
	}
	fmt.Fprintf(b, " title=\"%s\"", xmlEscape(strings.TrimSpace(d.Title)))
	if d.DocumentNumber != "" {
		fmt.Fprintf(b, " document_number=\"%s\"", xmlEscape(d.DocumentNumber))
	}
	if d.Status != "" {
		fmt.Fprintf(b, " status=\"%s\"", xmlEscape(d.Status))
	}
	if d.IssuedOn != nil {
		fmt.Fprintf(b, " issued_on=\"%s\"", d.IssuedOn.Format("2006-01-02"))
	}
	fmt.Fprintf(b, " source=\"%s\" />\n", xmlEscape(UpstreamOriginLabel))
}

// upstreamCandidatesHint tells the model how to pick an upstream candidate.
const upstreamCandidatesHint = "Documents with source=\"" + UpstreamOriginLabel + "\" are read on the upstream " +
	"server: retry with their knowledge_id (tw-…), or with their full document_number when none is given."

// upstreamNotHeldNote is appended to a "not found" error when the turn may
// read the upstream but its catalogue resolution found nothing to read.
func upstreamNotHeldNote(unheld bool) string {
	if unheld {
		return " The catalogue knows this document but " + UpstreamOriginLabel + " holds no full text of it; " +
			"check_legal_status gives its identity and validity."
	}
	return " " + UpstreamOriginLabel + " has no document of this number or name either; find it with " +
		"search_knowledge or check_legal_status."
}

// readResolvedUpstream reads the upstream copy a reference resolved to and
// marks the result with the reference and the copy's id (the warning rule
// keys a read without an id argument by Data["knowledge_id"]).
func readResolvedUpstream(
	ctx context.Context, r upstreamReader, toolName, reference string, m *upstreamDocMatch,
	params types.FederationReadParams,
) *types.ToolResult {
	id := m.Ref.KnowledgeID
	logger.Infof(ctx, "[Tool][Upstream] %s: %q resolved to %s (%s) of %s", toolName, reference, id,
		m.Document.DocumentNumber, UpstreamOriginLabel)
	result := r.read(ctx, toolName, id, params)
	if result.Data == nil {
		result.Data = map[string]interface{}{}
	}
	if _, ok := result.Data["knowledge_id"].(string); !ok || result.Data["knowledge_id"] == "" {
		result.Data["knowledge_id"] = id
	}
	result.Data["resolved_reference"] = reference
	result.Data["resolved_document_number"] = m.Document.DocumentNumber
	if _, ok := result.Data["legal_document_id"]; !ok {
		result.Data["legal_document_id"] = m.Document.ID
	}
	note := fmt.Sprintf("<resolved reference=\"%s\" document_number=\"%s\" knowledge_id=\"%s\" source=\"%s\" />\n",
		xmlEscape(reference), xmlEscape(m.Document.DocumentNumber), xmlEscape(id), xmlEscape(UpstreamOriginLabel))
	if result.Success {
		result.Output = note + result.Output
	} else if result.Error != "" {
		result.Error = fmt.Sprintf("%s (%s, knowledge_id=%s)", result.Error,
			strings.TrimSpace(m.Document.DocumentNumber), id)
	}
	return result
}
