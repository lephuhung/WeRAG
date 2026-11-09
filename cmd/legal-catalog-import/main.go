// legal-catalog-import loads a vbpl.vn snapshot into the platform-wide legal
// catalogue (legal_documents / legal_document_relations) read by the
// check_legal_status agent tool.
//
// Input is the JSONL pair written by scripts/legal_catalog/prepare_vbpl.py:
// one document per line (vbpl metadata field names) and one raw portal
// relation per line. Documents are upserted by vbpl id, except a second
// copy of a catalogued document (legalcatalog.ResolveTwins), whose edges
// go to the catalogued row; the relation table is replaced as a whole
// with the edges whose both ends were imported.
// With -merge (a partial import, e.g. the local documents of a few
// provinces) only the edges touching the imported documents are replaced,
// and an edge may end at any document already in the catalogue.
//
// On a server with an upstream (multi-server federation), rows copied from
// the upstream catalogue (origin "upstream") belong to the nightly sync:
// the import writes origin "local" rows and edges only, deletes and
// replaces only local ones, and leaves an imported id the upstream
// catalogue holds alone — except with -province-mode (the province's own
// crawl, always with -merge), where the province's document wins and the
// upstream row is claimed as local. A full import (without -merge) is
// refused on such a server: it would mirror the national catalogue as
// local rows next to the upstream copy.
// The database comes from the same DB_* environment as the server.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/legalcatalog"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

type vbplDocument struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	SoKyHieu         string `json:"so_ky_hieu"`
	LoaiVanBan       string `json:"loai_van_ban"`
	CoQuanBanHanh    string `json:"co_quan_ban_hanh"`
	NguoiKy          string `json:"nguoi_ky"`
	ChucDanh         string `json:"chuc_danh"`
	LinhVuc          string `json:"linh_vuc"`
	NgayBanHanh      string `json:"ngay_ban_hanh"`
	NgayCoHieuLuc    string `json:"ngay_co_hieu_luc"`
	NgayHetHieuLuc   string `json:"ngay_het_hieu_luc"`
	TinhTrangHieuLuc string `json:"tinh_trang_hieu_luc"`
	// MetadataOnly marks a row built from the portal's list alone (a
	// document outside the crawl scope, or one whose detail failed).
	MetadataOnly bool `json:"metadata_only"`
}

type vbplRelation struct {
	DocID        string `json:"doc_id"`
	OtherDocID   string `json:"other_doc_id"`
	Relationship string `json:"relationship"`
}

func main() {
	docsPath := flag.String("documents", "", "JSONL file of vbpl documents (required)")
	relsPath := flag.String("relations", "", "JSONL file of raw vbpl relations (required)")
	snapshot := flag.String("snapshot", "", "Snapshot date of the source, YYYY-MM-DD (required)")
	prune := flag.Bool("prune", false, "Delete vbpl documents absent from this import")
	report := flag.String("report", "", "Write the Ð twins left unreachable by number (TSV) to this file")
	merge := flag.Bool("merge", false,
		"Partial import: replace only the relations touching these documents, keep the rest of the catalogue")
	provinceMode := flag.Bool("province-mode", false,
		"The province's own documents (needs -merge): an imported id the upstream catalogue also holds "+
			"becomes this server's (local) row")
	flag.Parse()
	if *docsPath == "" || *relsPath == "" || *snapshot == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *merge && *prune {
		log.Fatal("-merge and -prune exclude each other")
	}
	if *provinceMode && !*merge {
		log.Fatal("-province-mode needs -merge")
	}
	snap, err := time.Parse("2006-01-02", *snapshot)
	if err != nil {
		log.Fatalf("bad -snapshot: %v", err)
	}

	db, err := openDB()
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	ctx := context.Background()
	repo := repository.NewLegalCatalogRepository(db)
	var upstreamRows int64
	if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
		Where("origin = ?", types.LegalOriginUpstream).Count(&upstreamRows).Error; err != nil {
		log.Fatalf("count upstream documents: %v", err)
	}
	if err := checkUpstreamMode(upstreamRows, *merge); err != nil {
		log.Fatal(err)
	}

	var docs []*types.LegalDocument
	ids := map[string]bool{}
	listOnly := map[string]bool{}
	if err := readJSONL(*docsPath, func(raw []byte) error {
		var d vbplDocument
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		if strings.TrimSpace(d.ID) == "" || ids[d.ID] {
			return nil
		}
		ids[d.ID] = true
		if d.MetadataOnly {
			listOnly[d.ID] = true
		}
		docs = append(docs, &types.LegalDocument{
			ID:              d.ID,
			Source:          "vbpl",
			Origin:          types.LegalOriginLocal,
			DocumentNumber:  legalcatalog.CleanVBPLNumber(d.SoKyHieu),
			NumberKey:       vietnamese_legal.CatalogNumberKey(legalcatalog.CleanVBPLNumber(d.SoKyHieu)),
			Title:           strings.TrimSpace(d.Title),
			DocType:         strings.TrimSpace(d.LoaiVanBan),
			Issuer:          strings.TrimSpace(d.CoQuanBanHanh),
			Signer:          strings.TrimSpace(d.NguoiKy),
			SignerTitle:     strings.TrimSpace(d.ChucDanh),
			Field:           strings.TrimSpace(d.LinhVuc),
			IssuedOn:        parseVNDate(d.NgayBanHanh),
			EffectiveOn:     parseVNDate(d.NgayCoHieuLuc),
			ExpiredOn:       parseVNDate(d.NgayHetHieuLuc),
			Status:          strings.TrimSpace(d.TinhTrangHieuLuc),
			SourceUpdatedAt: &snap,
		})
		return nil
	}); err != nil {
		log.Fatalf("read documents: %v", err)
	}

	// A list-only row never replaces a row already in the catalogue: that
	// one came from a full detail (an earlier snapshot or crawl) and the
	// list lacks signer and field. The document stays known for relations.
	if len(listOnly) > 0 {
		keep, err := existingIDs(ctx, db, listOnly)
		if err != nil {
			log.Fatalf("load existing documents: %v", err)
		}
		kept := docs[:0]
		for _, d := range docs {
			if !keep[d.ID] {
				kept = append(kept, d)
			}
		}
		log.Printf("%d list-only documents, %d of them kept as already catalogued", len(listOnly), len(docs)-len(kept))
		docs = kept
	}

	// Imported ids the upstream catalogue holds: the province's own crawl
	// takes them over (claimed below, just before the write); any other
	// import leaves the upstream row alone and links to it like to any
	// catalogued document.
	var claim []string
	if upstreamRows > 0 {
		held, err := upstreamIDs(ctx, db, ids)
		if err != nil {
			log.Fatalf("load upstream documents: %v", err)
		}
		docs, claim = splitUpstream(docs, ids, held, *provinceMode)
		log.Printf("%d imported ids are upstream rows: %d claimed (province mode), the rest left to the upstream sync",
			len(held), len(claim))
	}

	// One document under two vbpl ids (an Eth "Ð" or Cyrillic copy of a
	// Latin row) stays one row: a new twin is not imported, a catalogued
	// twin keeps its look-alike key, and their edges move to the surviving
	// row. Ð rows that are no twin of a holder stay as migration 000175 left
	// them (-report lists them).
	var catalogued []*types.LegalDocument
	if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
		Select("id", "source", "document_number", "number_key", "doc_type", "title", "issuer", "issued_on", "status", "reviewed_at", "origin").Order("id").
		Find(&catalogued).Error; err != nil {
		log.Fatalf("load catalogue keys: %v", err)
	}
	twins := legalcatalog.ResolveTwins(catalogued, docs)
	docs, alias := twins.Keep, twins.Alias
	log.Printf("%d twin documents attached to their catalogue row", len(alias))
	if err := reportTwins(*report, twins); err != nil {
		log.Fatalf("write twin report: %v", err)
	}

	// A merge may link the imported documents to any catalogued one.
	known := ids
	if *merge {
		others := map[string]bool{}
		for _, s := range alias {
			if !ids[s] {
				others[s] = true
			}
		}
		if err := readJSONL(*relsPath, func(raw []byte) error {
			var r vbplRelation
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			for _, id := range []string{r.DocID, r.OtherDocID} {
				if id != "" && !ids[id] {
					others[id] = true
				}
			}
			return nil
		}); err != nil {
			log.Fatalf("read relations: %v", err)
		}
		found, err := existingIDs(ctx, db, others)
		if err != nil {
			log.Fatalf("load existing documents: %v", err)
		}
		for id := range ids {
			found[id] = true
		}
		known = found
	}

	edges := newEdgeBuilder(ids, known, alias)
	if err := readJSONL(*relsPath, func(raw []byte) error {
		var r vbplRelation
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		edges.add(r)
		return nil
	}); err != nil {
		log.Fatalf("read relations: %v", err)
	}
	rels, skipped := edges.rels, edges.skipped

	if len(claim) > 0 {
		n, err := repo.ClaimUpstreamDocuments(ctx, claim)
		if err != nil {
			log.Fatalf("claim upstream documents: %v", err)
		}
		log.Printf("province mode: %d upstream documents of this import became local", n)
	}

	// Reviewed rows are the curated truth: the portal never overwrites them.
	// Differing portal values are parked in source_pending for the reviewer.
	// Upstream rows are reviewed upstream and never written here.
	var reviewed []*types.LegalDocument
	if err := db.WithContext(ctx).Where("reviewed_at IS NOT NULL AND origin = ?", types.LegalOriginLocal).
		Find(&reviewed).Error; err != nil {
		log.Fatalf("load reviewed documents: %v", err)
	}
	reviewedByID := make(map[string]*types.LegalDocument, len(reviewed))
	for _, d := range reviewed {
		reviewedByID[d.ID] = d
	}
	fresh := docs[:0:0]
	conflicts := 0
	for _, d := range docs {
		cur := reviewedByID[d.ID]
		if cur == nil {
			fresh = append(fresh, d)
			continue
		}
		var pending types.JSON
		if diff := legalcatalog.ReviewDiff(cur, d); len(diff) > 0 {
			raw, err := json.Marshal(diff)
			if err != nil {
				log.Fatalf("encode pending values: %v", err)
			}
			pending = types.JSON(raw)
			conflicts++
		}
		if err := repo.SetSourcePending(ctx, d.ID, pending); err != nil {
			log.Fatalf("park pending values: %v", err)
		}
	}
	if err := repo.UpsertDocuments(ctx, fresh); err != nil {
		log.Fatalf("upsert documents: %v", err)
	}
	// A legal feed's row of a document the portal now lists hands its
	// references (KB copy, links, requests) to the portal row and goes.
	adoptFeedRows(ctx, db, feedAdoptions(catalogued, alias))
	log.Printf("kept %d reviewed documents, %d of them differ from the portal", len(reviewedByID), conflicts)
	if *prune {
		var existing []string
		if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
			Where("source = ? AND origin = ?", "vbpl", types.LegalOriginLocal).Pluck("id", &existing).Error; err != nil {
			log.Fatalf("list documents: %v", err)
		}
		gone := pruneCandidates(existing, ids, alias, reviewedByID)
		for start := 0; start < len(gone); start += 1000 {
			end := min(start+1000, len(gone))
			if err := db.WithContext(ctx).Where("origin = ? AND id IN ?", types.LegalOriginLocal, gone[start:end]).
				Delete(&types.LegalDocument{}).Error; err != nil {
				log.Fatalf("prune documents: %v", err)
			}
		}
		log.Printf("pruned %d documents absent from this import", len(gone))
	}
	if *merge {
		if err := mergeRelations(ctx, db, ids, alias, edges.survivor, rels); err != nil {
			log.Fatalf("merge relations: %v", err)
		}
	} else {
		// A full import without a single edge is a broken or partial file,
		// not a catalogue without relations: replacing would wipe the table.
		if len(rels) == 0 {
			log.Fatal("no relation between imported documents: refusing to clear the relation table " +
				"(partial import? use -merge)")
		}
		if err := repo.ReplaceRelations(ctx, rels); err != nil {
			log.Fatalf("replace relations: %v", err)
		}
	}
	log.Printf("imported %d documents and %d relations (snapshot %s)", len(docs), len(rels), *snapshot)
	for reason, n := range skipped {
		log.Printf("skipped %d relation rows: %s", n, reason)
	}
}

// feedAdoptions are the feed rows (types.LegalDocument.IsFeedRow) the
// import aliased to a portal row, feed id → portal id. A portal row two
// feed rows were aliased to adopts neither: two KB copies cannot share its
// id, a SuperAdmin picks (logged).
func feedAdoptions(catalogued []*types.LegalDocument, alias map[string]string) map[string]string {
	feed := map[string]bool{}
	for _, d := range catalogued {
		// an upstream feed row is the sync's to delete, never adopted here
		if d.IsFeedRow() && !d.IsUpstream() {
			feed[d.ID] = true
		}
	}
	survivor := func(id string) string {
		for hop := 0; hop < 4; hop++ {
			s, ok := alias[id]
			if !ok || s == id {
				break
			}
			id = s
		}
		return id
	}
	byPortal := map[string][]string{}
	for twin := range alias {
		if feed[twin] {
			s := survivor(twin)
			if !feed[s] {
				byPortal[s] = append(byPortal[s], twin)
			}
		}
	}
	out := map[string]string{}
	for portal, twins := range byPortal {
		if len(twins) > 1 {
			log.Printf("feed rows %s are all the portal document %s: not adopted, a SuperAdmin decides",
				strings.Join(twins, ", "), portal)
			continue
		}
		out[twins[0]] = portal
	}
	return out
}

// adoptFeedRows runs repository.AdoptLegalDocument for every pair; a
// failure is logged and leaves that feed row for the next import.
func adoptFeedRows(ctx context.Context, db *gorm.DB, pairs map[string]string) {
	ids := make([]string, 0, len(pairs))
	for from := range pairs {
		ids = append(ids, from)
	}
	sort.Strings(ids)
	for _, from := range ids {
		to := pairs[from]
		res, err := repository.AdoptLegalDocument(ctx, db, from, to)
		if err != nil {
			log.Printf("adopt feed row %s → %s: %v", from, to, err)
			continue
		}
		log.Printf("feed row %s adopted by %s: %d knowledges (KBs %s: rebuild their wiki catalogue), %d chunks, "+
			"%d requests, %d provision links (%d merged), %d candidates, review inherited %v",
			from, to, len(res.KnowledgeIDs), strings.Join(res.KnowledgeBaseIDs, ","), res.Chunks,
			res.Requests, res.ProvisionLinks, res.LinksMerged, res.Candidates, res.ReviewInherited)
	}
	if len(ids) > 0 {
		log.Printf("%d feed rows adopted by their portal row; re-ingest their KB copies from vbpl.vn "+
			"(legal_ingest_document) to get the portal's provision ids", len(ids))
	}
}

// pruneCandidates are the catalogued vbpl rows a -prune import deletes:
// absent from the import, not reviewed (a SuperAdmin vouched for it) and
// not the surviving row of an imported twin (its document is in the
// import under the twin's id).
func pruneCandidates(existing []string, ids map[string]bool, alias map[string]string,
	reviewed map[string]*types.LegalDocument) []string {
	survivors := map[string]bool{}
	for twin, s := range alias {
		for hop := 0; ids[twin] && hop < 4 && s != ""; hop++ {
			survivors[s] = true
			s = alias[s]
		}
	}
	var gone []string
	for _, id := range existing {
		if !ids[id] && !survivors[id] && reviewed[id] == nil {
			gone = append(gone, id)
		}
	}
	return gone
}

// reportTwins logs the Ð twins kept out of the number lookup and the
// attached twins whose status is not their survivor's and, with a path,
// writes both as TSV sections for the SuperAdmin decision.
func reportTwins(path string, t legalcatalog.TwinResolution) error {
	log.Printf("%d Ð twins left unreachable by number (not the same document as a row of their folded key)", len(t.Unreachable))
	log.Printf("%d attached twins differ in status from their surviving row", len(t.StatusDiffers))
	if path == "" {
		return nil
	}
	clean := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	day := func(d *time.Time) string {
		if d == nil {
			return ""
		}
		return d.Format("2006-01-02")
	}
	var b strings.Builder
	b.WriteString("# unreachable Ð twins\nid\tdocument_number\tdoc_type\tissued_on\ttitle\tholders\n")
	for _, u := range t.Unreachable {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\n", u.Row.ID, clean(u.Row.DocumentNumber), clean(u.Row.DocType),
			day(u.Row.IssuedOn), clean(u.Row.Title), strings.Join(u.Holders, ","))
	}
	b.WriteString("\n# attached twins with another status\ntwin_id\ttwin_status\tsurvivor_id\tsurvivor_status\tdocument_number\ttitle\n")
	for _, a := range t.StatusDiffers {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\n", a.Twin.ID, clean(a.Twin.Status), a.Survivor.ID, clean(a.Survivor.Status),
			clean(a.Survivor.DocumentNumber), clean(a.Twin.Title))
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// edgeBuilder turns raw vbpl relation rows into catalogue edges: labels
// without legal effect dropped, an edge kept only when it touches an
// imported document (ids) and both ends, after a twin is replaced by its
// surviving row (alias, from legalcatalog.ResolveTwins), are known; a self
// edge or a repeat (two twins listing the same edge) is dropped.
type edgeBuilder struct {
	ids, known map[string]bool
	alias      map[string]string
	seen       map[edgeKey]bool
	rels       []*types.LegalDocumentRelation
	skipped    map[string]int
}

type edgeKey struct{ from, to, rel string }

func newEdgeBuilder(ids, known map[string]bool, alias map[string]string) *edgeBuilder {
	return &edgeBuilder{ids: ids, known: known, alias: alias, seen: map[edgeKey]bool{}, skipped: map[string]int{}}
}

// survivor follows the alias chain (a twin of a placeholder replaced by
// its full copy) to the row that keeps the edges.
func (b *edgeBuilder) survivor(id string) string {
	for hop := 0; hop < 4; hop++ {
		s, ok := b.alias[id]
		if !ok || s == id {
			break
		}
		id = s
	}
	return id
}

func (b *edgeBuilder) add(r vbplRelation) {
	from, to, rel, ok := legalcatalog.VBPLRelationEdge(r.DocID, r.OtherDocID, r.Relationship)
	if !ok {
		b.skipped["label:"+r.Relationship]++
		return
	}
	if !b.ids[from] && !b.ids[to] {
		b.skipped["outside catalogue"]++
		return
	}
	from, to = b.survivor(from), b.survivor(to)
	if !b.known[from] || !b.known[to] || from == to {
		b.skipped["outside catalogue"]++
		return
	}
	k := edgeKey{from, to, string(rel)}
	if b.seen[k] {
		return
	}
	b.seen[k] = true
	b.rels = append(b.rels, &types.LegalDocumentRelation{
		FromID: from, ToID: to, Relation: rel, SourceLabel: r.Relationship, Origin: types.LegalOriginLocal,
	})
}

// openDB connects to the Postgres database the server uses (DB_* env).
// Deployments are Postgres only, so the importer builds without cgo.
func openDB() (*gorm.DB, error) {
	cfg := &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Warn)}
	if d := os.Getenv("DB_DRIVER"); d != "" && d != "postgres" {
		return nil, fmt.Errorf("unsupported DB_DRIVER %q: Postgres only", d)
	}
	return gorm.Open(postgres.Open(fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable TimeZone=UTC",
		os.Getenv("DB_HOST"), os.Getenv("DB_PORT"), os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"), os.Getenv("DB_NAME"),
	)), cfg)
}

// mergeRelations replaces the edges touching the imported documents and
// leaves every other edge of the catalogue alone. An edge already stored
// at an aliased twin (alias, from legalcatalog.ResolveTwins) that is not
// in this import (a catalogued placeholder replaced by its full copy)
// moves to the surviving row (survivor) with the new edges: left at the
// twin it would be stored twice, at the twin and at the survivor.
func mergeRelations(ctx context.Context, db *gorm.DB, ids map[string]bool, alias map[string]string,
	survivor func(string) string, rels []*types.LegalDocumentRelation) error {
	all := make([]string, 0, len(ids))
	for id := range ids {
		all = append(all, id)
	}
	twins := make([]string, 0, len(alias))
	for id := range alias {
		if !ids[id] {
			twins = append(twins, id)
		}
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(all); start += 1000 {
			batch := all[start:min(start+1000, len(all))]
			if err := tx.Where("origin = ? AND (from_id IN ? OR to_id IN ?)", types.LegalOriginLocal, batch, batch).
				Delete(&types.LegalDocumentRelation{}).Error; err != nil {
				return err
			}
		}
		var moved []*types.LegalDocumentRelation
		for start := 0; start < len(twins); start += 1000 {
			batch := twins[start:min(start+1000, len(twins))]
			var old []*types.LegalDocumentRelation
			if err := tx.Where("origin = ? AND (from_id IN ? OR to_id IN ?)", types.LegalOriginLocal, batch, batch).
				Find(&old).Error; err != nil {
				return err
			}
			if err := tx.Where("origin = ? AND (from_id IN ? OR to_id IN ?)", types.LegalOriginLocal, batch, batch).
				Delete(&types.LegalDocumentRelation{}).Error; err != nil {
				return err
			}
			moved = append(moved, old...)
		}
		rels = append(rels, repointEdges(moved, survivor)...)
		if len(rels) == 0 {
			return nil
		}
		for _, r := range rels {
			r.Origin = types.LegalOriginLocal
		}
		// an edge the upstream catalogue stores already stays upstream
		return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rels, 1000).Error
	})
}

// repointEdges moves stored edges to the surviving rows of their ends,
// dropping the self edges (a twin and its survivor) and repeats.
func repointEdges(old []*types.LegalDocumentRelation, survivor func(string) string) []*types.LegalDocumentRelation {
	seen := map[edgeKey]bool{}
	var out []*types.LegalDocumentRelation
	for _, r := range old {
		from, to := survivor(r.FromID), survivor(r.ToID)
		k := edgeKey{from, to, string(r.Relation)}
		if from == to || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, &types.LegalDocumentRelation{FromID: from, ToID: to, Relation: r.Relation, SourceLabel: r.SourceLabel,
			Origin: types.LegalOriginLocal})
	}
	return out
}

// checkUpstreamMode refuses a full import on a server holding upstream
// rows: its relation replace and prune would run against a catalogue the
// import does not own, and the national documents would come in as local
// copies of the upstream rows.
func checkUpstreamMode(upstreamRows int64, merge bool) error {
	if upstreamRows > 0 && !merge {
		return fmt.Errorf("this server holds %d documents copied from its upstream server: "+
			"a full import is refused, import the province's documents with -merge -province-mode", upstreamRows)
	}
	return nil
}

// upstreamIDs returns which of ids are upstream rows.
func upstreamIDs(ctx context.Context, db *gorm.DB, ids map[string]bool) (map[string]bool, error) {
	all := make([]string, 0, len(ids))
	for id := range ids {
		all = append(all, id)
	}
	out := map[string]bool{}
	for start := 0; start < len(all); start += 1000 {
		var found []string
		if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
			Where("origin = ? AND id IN ?", types.LegalOriginUpstream, all[start:min(start+1000, len(all))]).
			Pluck("id", &found).Error; err != nil {
			return nil, err
		}
		for _, id := range found {
			out[id] = true
		}
	}
	return out, nil
}

// splitUpstream sorts the imported ids the upstream catalogue holds
// (held). With claim (province mode) a full document of the import is the
// province's and returned in claim; every other held id — all of them
// without claim, the list-only ones with it — is neither written nor
// counted as imported (removed from docs and ids): the edge builder then
// keeps only edges touching a document this import owns, and a -merge
// does not replace the local edges other documents have to it. A held
// document stays a valid end of an edge (-merge looks the ends up in the
// catalogue): the province's "căn cứ" link to a national document.
func splitUpstream(docs []*types.LegalDocument, ids, held map[string]bool, claim bool) (
	[]*types.LegalDocument, []string) {
	if len(held) == 0 {
		return docs, nil
	}
	var claimed []string
	kept := docs[:0]
	for _, d := range docs {
		if held[d.ID] && claim {
			claimed = append(claimed, d.ID)
		}
		if held[d.ID] && !claim {
			continue
		}
		kept = append(kept, d)
	}
	isClaimed := map[string]bool{}
	for _, id := range claimed {
		isClaimed[id] = true
	}
	for id := range held {
		if !isClaimed[id] {
			delete(ids, id)
		}
	}
	return kept, claimed
}

// existingIDs returns which of ids already have a catalogue row.
func existingIDs(ctx context.Context, db *gorm.DB, ids map[string]bool) (map[string]bool, error) {
	all := make([]string, 0, len(ids))
	for id := range ids {
		all = append(all, id)
	}
	out := map[string]bool{}
	for start := 0; start < len(all); start += 1000 {
		var found []string
		if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
			Where("id IN ?", all[start:min(start+1000, len(all))]).Pluck("id", &found).Error; err != nil {
			return nil, err
		}
		for _, id := range found {
			out[id] = true
		}
	}
	return out, nil
}

func readJSONL(path string, fn func([]byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	line := 0
	for sc.Scan() {
		line++
		if len(strings.TrimSpace(sc.Text())) == 0 {
			continue
		}
		if err := fn(sc.Bytes()); err != nil {
			return fmt.Errorf("%s:%d: %w", path, line, err)
		}
	}
	return sc.Err()
}

// parseVNDate reads the portal's dd/mm/yyyy dates; anything else (empty,
// typos such as year 3024) is dropped rather than guessed.
func parseVNDate(s string) *time.Time {
	t, err := time.Parse("02/01/2006", strings.TrimSpace(s))
	if err != nil || t.Year() < 1900 || t.Year() > 2100 {
		return nil
	}
	return &t
}
