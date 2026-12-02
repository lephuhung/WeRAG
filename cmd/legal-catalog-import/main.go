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
	"github.com/Tencent/WeKnora/internal/application/service"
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
	// HasHTML is whether the portal published a full text; nil in a file
	// from an older crawl, which says nothing either way.
	HasHTML *bool `json:"has_html"`
	// HTMLMD5 is the hash of the published full text ("" when none).
	HTMLMD5 string `json:"html_md5"`
	// FetchFailed marks a list-only row of a document in the crawl scope
	// whose detail never came and failed several runs in a row
	// (crawl_vbpl.py FETCH_FAILED_RUNS): asked of another source like a
	// document without full text.
	FetchFailed bool `json:"fetch_failed"`
}

// importSets sorts the documents of an import by what the portal gave.
type importSets struct {
	ids, listOnly, noFullText, hasHTML map[string]bool
	htmlMD5                            map[string]string
	// fetchFailed counts the list-only rows also in noFullText.
	fetchFailed int
}

func newImportSets() *importSets {
	return &importSets{ids: map[string]bool{}, listOnly: map[string]bool{}, noFullText: map[string]bool{},
		hasHTML: map[string]bool{}, htmlMD5: map[string]string{}}
}

// add files one row; false for a row without id or a repeat. A
// fetch_failed row is list-only (its metadata handled as any list row) and
// also without full text, so enqueueNoFullText's rules decide on it.
func (s *importSets) add(d vbplDocument) bool {
	if strings.TrimSpace(d.ID) == "" || s.ids[d.ID] {
		return false
	}
	s.ids[d.ID] = true
	if d.MetadataOnly {
		s.listOnly[d.ID] = true
		if d.FetchFailed {
			s.noFullText[d.ID] = true
			s.fetchFailed++
		}
	} else if d.HasHTML != nil {
		if *d.HasHTML {
			s.hasHTML[d.ID] = true
			s.htmlMD5[d.ID] = d.HTMLMD5
		} else {
			s.noFullText[d.ID] = true
		}
	}
	return true
}

// catalogRow is the catalogue row of an imported document.
func catalogRow(d vbplDocument, snap time.Time) *types.LegalDocument {
	return &types.LegalDocument{
		ID:              d.ID,
		Source:          "vbpl",
		DocumentNumber:  legalcatalog.CleanVBPLNumber(d.SoKyHieu),
		NumberKey:       vietnamese_legal.CatalogNumberKey(legalcatalog.CleanVBPLNumber(d.SoKyHieu)),
		Title:           strings.Join(strings.Fields(d.Title), " "), // the portal's titles hold line breaks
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
	}
}

// noFullTextPool is what enqueueNoFullText picks from: the imported rows
// and the list-only rows already catalogued (kept out of docs, so a
// fetch_failed document catalogued on an earlier night is still asked for).
func noFullTextPool(docs, listRows []*types.LegalDocument) []*types.LegalDocument {
	return append(append(make([]*types.LegalDocument, 0, len(docs)+len(listRows)), docs...), listRows...)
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
	allowRemoval := flag.Bool("allow-relation-removal", false,
		"Let this import remove more than max(1000, 10 %) of the vbpl.vn relations (refused otherwise as a broken or partial crawl)")
	enqueueNoText := flag.Bool("enqueue-no-fulltext", false,
		"Queue documents in force the portal publishes no full text for, so an operator can add them from another source")
	autoIngest := flag.Bool("auto-ingest-html", false,
		"Queue documents with a portal full text and no public KB copy for the backend's auto-ingest worker")
	rebuildText := flag.String("rebuild-text-relations", "",
		"Comma-separated sources (e.g. dangcongsan): re-read the \"toàn văn\" relations of their documents from the held copies' text, then exit")
	flag.Parse()
	if runControlRequested() {
		if err := runControl(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if strings.TrimSpace(*rebuildText) != "" {
		if err := rebuildTextRelations(*rebuildText); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *docsPath == "" || *relsPath == "" || *snapshot == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *merge && *prune {
		log.Fatal("-merge and -prune exclude each other")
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
	runs := repository.NewLegalSyncRunRepository(db)
	recordImportStart(ctx, runs)
	stat("snapshot", *snapshot)

	var docs []*types.LegalDocument
	sets := newImportSets()
	if err := readJSONL(*docsPath, func(raw []byte) error {
		var d vbplDocument
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		if sets.add(d) {
			docs = append(docs, catalogRow(d, snap))
		}
		return nil
	}); err != nil {
		log.Fatalf("read documents: %v", err)
	}
	ids, listOnly, noFullText, hasHTML, htmlMD5 := sets.ids, sets.listOnly, sets.noFullText, sets.hasHTML, sets.htmlMD5
	log.Printf("%d list-only documents the crawl failed to fetch for several runs, asked of another source like those without full text",
		sets.fetchFailed)
	stat("fetch_failed_no_full_text", sets.fetchFailed)

	// A list-only row never replaces a row already in the catalogue: that
	// one came from a full detail (an earlier snapshot or crawl) and the
	// list lacks signer and field. The document stays known for relations.
	var listRows []*types.LegalDocument
	if len(listOnly) > 0 {
		keep, err := existingIDs(ctx, db, listOnly)
		if err != nil {
			log.Fatalf("load existing documents: %v", err)
		}
		kept := make([]*types.LegalDocument, 0, len(docs))
		for _, d := range docs {
			if keep[d.ID] {
				listRows = append(listRows, d) // its validity still follows the portal
			} else {
				kept = append(kept, d)
			}
		}
		log.Printf("%d list-only documents, %d of them kept as already catalogued", len(listOnly), len(docs)-len(kept))
		stat("list_only", len(listOnly))
		docs = kept
	}

	// One document under two vbpl ids (an Eth "Ð" or Cyrillic copy of a
	// Latin row) stays one row: a new twin is not imported, a catalogued
	// twin keeps its look-alike key, and their edges move to the surviving
	// row. Ð rows that are no twin of a holder stay as migration 000175 left
	// them (-report lists them).
	var catalogued []*types.LegalDocument
	if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
		Select("id", "source", "document_number", "number_key", "doc_type", "title", "issuer", "issued_on",
			"effective_on", "expired_on", "status", "reviewed_at").Order("id").
		Find(&catalogued).Error; err != nil {
		log.Fatalf("load catalogue keys: %v", err)
	}
	twins := legalcatalog.ResolveTwins(catalogued, docs)
	docs, alias := twins.Keep, twins.Alias
	log.Printf("%d twin documents attached to their catalogue row", len(alias))
	stat("twins_attached", len(alias))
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

	// vbpl.vn is the standard: its values go straight onto reviewed vbpl rows.
	var reviewed []*types.LegalDocument
	if err := db.WithContext(ctx).Where("reviewed_at IS NOT NULL").Find(&reviewed).Error; err != nil {
		log.Fatalf("load reviewed documents: %v", err)
	}
	reviewedByID := make(map[string]*types.LegalDocument, len(reviewed))
	for _, d := range reviewed {
		reviewedByID[d.ID] = d
	}
	rec, err := reconcileReviewed(docs, reviewedByID)
	if err != nil {
		log.Fatalf("compare reviewed documents: %v", err)
	}
	fresh := rec.fresh
	// The old values first: nothing is overwritten without its record.
	if err := logPortalOverwrites(ctx, db, rec.overwritten); err != nil {
		log.Fatalf("log portal overwrites: %v", err)
	}
	for id, pending := range rec.pending {
		if err := repo.SetSourcePending(ctx, id, pending); err != nil {
			log.Fatalf("set pending values: %v", err)
		}
	}
	// what the upsert changes of the catalogued rows' validity, before it does
	validity.noteAll(fresh, catalogued)
	if err := repo.UpsertDocuments(ctx, fresh); err != nil {
		log.Fatalf("upsert documents: %v", err)
	}
	// A legal feed's row of a document the portal now lists hands its
	// references (KB copy, links, requests) to the portal row and goes.
	adoptFeedRows(ctx, db, feedAdoptions(catalogued, alias))
	log.Printf("%d reviewed documents: %d updated from the portal, %d not from the portal hold new values",
		len(reviewedByID), len(rec.overwritten), rec.parked)
	stat("reviewed_updated_from_portal", len(rec.overwritten))
	if *prune {
		var existing []string
		if err := db.WithContext(ctx).Model(&types.LegalDocument{}).
			Where("source = ?", "vbpl").Pluck("id", &existing).Error; err != nil {
			log.Fatalf("list documents: %v", err)
		}
		gone := pruneCandidates(existing, ids, alias, reviewedByID)
		for start := 0; start < len(gone); start += 1000 {
			end := min(start+1000, len(gone))
			if err := db.WithContext(ctx).Where("id IN ?", gone[start:end]).
				Delete(&types.LegalDocument{}).Error; err != nil {
				log.Fatalf("prune documents: %v", err)
			}
		}
		log.Printf("pruned %d documents absent from this import", len(gone))
		stat("pruned", len(gone))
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
		// by difference: only what changed since last night is written, and a
		// mass removal (a broken or partial file) is refused, nothing written
		st, err := repo.SyncRelations(ctx, rels, types.LegalRelationSyncOptions{AllowMassRemoval: *allowRemoval})
		if err != nil {
			log.Fatalf("update relations: %v", err)
		}
		log.Printf("relations: %d added, %d removed, %d relabelled, %d unchanged, %d held by a text or another source",
			st.Added, st.Removed, st.Relabelled, st.Unchanged, st.HeldElsewhere)
		stat("relations_added", st.Added)
		stat("relations_removed", st.Removed)
		stat("relations_relabelled", st.Relabelled)
		stat("relations_unchanged", st.Unchanged)
	}
	if n, err := updateListOnlyValidity(ctx, db, listRows, catalogued); err != nil {
		warnf("update validity of list-only documents: %v", err)
	} else {
		log.Printf("%d list-only documents took the portal's validity", n)
		stat("list_only_validity_updated", n)
	}
	if n, err := syncKnowledgeValidity(ctx, db); err != nil {
		warnf("copy validity to knowledge documents: %v", err)
	} else {
		log.Printf("%d knowledge documents took the catalogue's status", n)
		stat("knowledge_validity_updated", n)
	}
	if n, err := linkPortalKnowledge(ctx, db); err != nil {
		warnf("link portal documents: %v", err)
	} else {
		log.Printf("%d portal documents in public knowledge bases linked to their catalogue row", n)
		stat("knowledge_linked", n)
	}
	if *enqueueNoText {
		// The catalogue is already imported: a queue problem is not worth
		// failing the night's sync (and skipping its MinIO push).
		if n, err := enqueueNoFullText(ctx, db, noFullTextPool(docs, listRows), catalogued, noFullText, time.Now()); err != nil {
			warnf("queue documents without full text: %v", err)
		} else {
			log.Printf("%d documents without full text added to the request queue", n)
			stat("queued_no_full_text", n)
		}
	}
	if *autoIngest {
		if added, moved, err := queueAutoIngest(ctx, db, docs, catalogued, hasHTML, time.Now()); err != nil {
			warnf("queue documents for auto-ingest: %v", err)
		} else {
			log.Printf("%d new documents and %d waiting requests queued for auto-ingest", added, moved)
			stat("queued_auto_ingest", added)
			stat("requests_moved_to_auto_ingest", moved)
		}
		if n, err := queueChangedText(ctx, db, docs, htmlMD5, time.Now()); err != nil {
			warnf("queue documents with a changed text: %v", err)
		} else {
			log.Printf("%d documents whose text changed on the portal queued for re-ingest", n)
			stat("queued_text_changed", n)
		}
	}
	log.Printf("imported %d documents and %d relations (snapshot %s)", len(docs), len(rels), *snapshot)
	stat("documents", len(docs))
	stat("relations", len(rels))
	skippedRels := 0
	for reason, n := range skipped {
		log.Printf("skipped %d relation rows: %s", n, reason)
		skippedRels += n
	}
	stat("relations_skipped", skippedRels)
	recordImport(ctx, runs)
}

// feedAdoptions are the feed rows (types.LegalDocument.IsFeedRow) the
// import aliased to a portal row, feed id → portal id. A portal row two
// feed rows were aliased to adopts neither: two KB copies cannot share its
// id, a SuperAdmin picks (logged).
func feedAdoptions(catalogued []*types.LegalDocument, alias map[string]string) map[string]string {
	feed := map[string]bool{}
	for _, d := range catalogued {
		if d.IsFeedRow() {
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
		FromID: from, ToID: to, Relation: rel, SourceLabel: r.Relationship,
	})
}

// openDB connects to the Postgres database the server uses (DB_* env).
// Deployments are Postgres only, so the importer builds without cgo.
func openDB() (*gorm.DB, error) {
	return openDBWith(gormlogger.Default.LogMode(gormlogger.Warn))
}

// openDBWith opens the database with the given SQL logger (the run-control
// mode is silent: its stdout is the run id sync.sh captures).
func openDBWith(sqlLog gormlogger.Interface) (*gorm.DB, error) {
	return openDBWithTimeout(sqlLog, 0)
}

// openDBWithTimeout opens the database; connectTimeout (seconds, 0 = the
// driver's default) bounds the connection.
func openDBWithTimeout(sqlLog gormlogger.Interface, connectTimeout int) (*gorm.DB, error) {
	cfg := &gorm.Config{Logger: sqlLog}
	if d := os.Getenv("DB_DRIVER"); d != "" && d != "postgres" {
		return nil, fmt.Errorf("unsupported DB_DRIVER %q: Postgres only", d)
	}
	return gorm.Open(postgres.Open(postgresDSN(connectTimeout)), cfg)
}

// postgresDSN is the DSN of the DB_* env.
func postgresDSN(connectTimeout int) string {
	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable TimeZone=UTC",
		os.Getenv("DB_HOST"), os.Getenv("DB_PORT"), os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"), os.Getenv("DB_NAME"),
	)
	if connectTimeout > 0 {
		dsn += fmt.Sprintf(" connect_timeout=%d", connectTimeout)
	}
	return dsn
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
			// the portal's edges only: the ones read from the documents'
			// texts (types.LegalRelationSourceText) and the ones leaving a
			// document of another source (a Party document citing a vbpl
			// one) stay, see repository.ReplaceRelations
			if err := tx.Where("(from_id IN ? OR to_id IN ?) AND source_label <> ?", batch, batch, types.LegalRelationSourceText).
				Where("from_id NOT IN (?)", tx.Model(&types.LegalDocument{}).Select("id").Where("source <> ?", repository.LegalCatalogSourceVBPL)).
				Delete(&types.LegalDocumentRelation{}).Error; err != nil {
				return err
			}
		}
		var moved []*types.LegalDocumentRelation
		for start := 0; start < len(twins); start += 1000 {
			batch := twins[start:min(start+1000, len(twins))]
			var old []*types.LegalDocumentRelation
			if err := tx.Where("from_id IN ? OR to_id IN ?", batch, batch).Find(&old).Error; err != nil {
				return err
			}
			if err := tx.Where("from_id IN ? OR to_id IN ?", batch, batch).
				Delete(&types.LegalDocumentRelation{}).Error; err != nil {
				return err
			}
			moved = append(moved, old...)
		}
		rels = append(rels, repointEdges(moved, survivor)...)
		if len(rels) == 0 {
			return nil
		}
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
		out = append(out, &types.LegalDocumentRelation{FromID: from, ToID: to, Relation: r.Relation, SourceLabel: r.SourceLabel})
	}
	return out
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

// rebuildTextRelations re-reads the relations written in the documents' own
// texts (source label types.LegalRelationSourceText) for every document of
// each source. They are derived data: the held copies keep the text, so a
// rebuild restores exactly what an older importer's wholesale relation
// replace wiped (2026-11-20 and 2026-11-22). sync.sh runs it after every
// import so the edges survive even an importer image built before the fix.
func rebuildTextRelations(sources string) error {
	db, err := openDB()
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	ctx := context.Background()
	for _, src := range strings.Split(sources, ",") {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		st, err := service.BuildLegalTextRelations(ctx, db, src, nil)
		if err != nil {
			return fmt.Errorf("rebuild text relations of %s: %w", src, err)
		}
		log.Printf("text relations %s: documents=%d without_text=%d citations=%d unresolved=%d stored=%d",
			src, st.Documents, st.WithoutText, st.Citations, st.Unresolved, st.Relations)
	}
	return nil
}
