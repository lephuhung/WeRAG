package mcpserver

import (
	"context"
	"sort"

	"github.com/Tencent/WeKnora/internal/types"
)

// legalCompactMaxLinks bounds the relations listed per document in
// legal_check_status: a code has dozens of guiding documents, and each one
// costs the client context. legal_find_related lists them all.
const legalCompactMaxLinks = 15

// legalLinkRank orders relations by how much they say about validity:
// replacing, repealing and amending documents before guidance and basis.
var legalLinkRank = map[types.LegalRelation]int{
	types.LegalRelationReplaces:         0,
	types.LegalRelationRepeals:          0,
	types.LegalRelationExpires:          0,
	types.LegalRelationPartiallyExpires: 0,
	types.LegalRelationSuspends:         0,
	types.LegalRelationSucceeds:         1,
	types.LegalRelationAmends:           1,
	types.LegalRelationCorrects:         1,
}

// legalRefRow is the short form of a related catalogue row: enough to cite
// it and judge its validity, without the row's bookkeeping columns.
func legalRefRow(d *types.LegalDocument) map[string]any {
	if d == nil {
		return nil
	}
	row := map[string]any{
		"id":              d.ID,
		"document_number": d.DocumentNumber,
		"title":           d.Title,
		"status":          d.Status,
	}
	if v := legalDate(d.EffectiveOn); v != "" {
		row["effective_on"] = v
	}
	if v := legalDate(d.ExpiredOn); v != "" {
		row["expired_on"] = v
	}
	return row
}

// compactLegalToolData rewrites the agent tool's data for MCP clients:
// catalogue rows (document, links, related) lose the columns only the
// platform uses (signer, review and sync bookkeeping, timestamps), links
// are capped per document, and the card fields the web chat renders are
// dropped (final_message already lists the choices).
func (s *Server) compactLegalToolData(ctx context.Context, data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range data {
		switch k {
		case "reports", "candidates", "display_type", "query", "reference", "number", "doc_type", "total":
		default:
			out[k] = v
		}
	}
	var docs []*types.LegalDocument
	switch reports := data["reports"].(type) {
	case []*types.LegalStatusReport:
		for _, r := range reports {
			if r != nil {
				docs = append(docs, r.Document)
			}
		}
		urls := s.legalSourceURLs(ctx, docs)
		rows := make([]map[string]any, 0, len(reports))
		for _, r := range reports {
			if r == nil || r.Document == nil {
				continue
			}
			rows = append(rows, compactLegalStatusReport(r, urls[r.Document.ID]))
		}
		out["reports"] = rows
	case []*types.LegalRelatedReport:
		for _, r := range reports {
			if r != nil {
				docs = append(docs, r.Document)
			}
		}
		urls := s.legalSourceURLs(ctx, docs)
		rows := make([]map[string]any, 0, len(reports))
		for _, r := range reports {
			if r == nil || r.Document == nil {
				continue
			}
			rows = append(rows, compactLegalRelatedReport(r, urls[r.Document.ID]))
		}
		out["reports"] = rows
	default:
		if v, ok := data["reports"]; ok {
			out["reports"] = v
		}
	}
	return out
}

func compactLegalStatusReport(r *types.LegalStatusReport, sourceURL string) map[string]any {
	links := make([]types.LegalRelationLink, 0, len(r.Links))
	for _, l := range r.Links {
		if l.Other != nil {
			links = append(links, l)
		}
	}
	sort.SliceStable(links, func(i, j int) bool {
		return legalLinkOrder(links[i]) < legalLinkOrder(links[j])
	})
	row := map[string]any{"document": legalDocRow(r.Document, sourceURL)}
	if len(links) > legalCompactMaxLinks {
		row["links_total"] = len(links)
		row["links_note"] = "only the first relations are listed (replacing, repealing and amending documents " +
			"first); call legal_find_related for every guiding or amending document"
		links = links[:legalCompactMaxLinks]
	}
	rows := make([]map[string]any, 0, len(links))
	for _, l := range links {
		link := legalRefRow(l.Other)
		link["relation"] = l.Relation
		link["incoming"] = l.Incoming
		rows = append(rows, link)
	}
	row["links"] = rows
	return row
}

// legalLinkOrder: validity relations first, guidance and basis after.
func legalLinkOrder(l types.LegalRelationLink) int {
	if r, ok := legalLinkRank[l.Relation]; ok {
		return r
	}
	return 2
}

func compactLegalRelatedReport(r *types.LegalRelatedReport, sourceURL string) map[string]any {
	rows := make([]map[string]any, 0, len(r.Related))
	for _, rel := range r.Related {
		if rel.Document == nil {
			continue
		}
		row := legalRefRow(rel.Document)
		row["depth"] = rel.Depth
		row["parent_id"] = rel.ParentID
		row["relation"] = rel.Relation
		row["incoming"] = rel.Incoming
		if len(rel.Knowledge) > 0 {
			row["knowledge"] = rel.Knowledge
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"document":  legalDocRow(r.Document, sourceURL),
		"mode":      r.Mode,
		"related":   rows,
		"truncated": r.Truncated,
	}
}
