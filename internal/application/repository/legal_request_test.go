package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

func newLegalRequestRepo(t *testing.T) (*legalRequestRepository, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&types.LegalDocumentRequest{}, &types.LegalRequestRequester{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Exec(`CREATE TABLE knowledges (id TEXT, knowledge_base_id TEXT, title TEXT, file_name TEXT, deleted_at DATETIME, metadata TEXT, parse_status TEXT DEFAULT 'completed')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE knowledge_bases (id TEXT, name TEXT, owner_tenant_id INTEGER, deleted_at DATETIME)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE legal_documents (id TEXT PRIMARY KEY, doc_type TEXT)`).Error; err != nil {
		t.Fatal(err)
	}
	return &legalRequestRepository{db: db}, db
}

// TestLegalRequestListByDocType: the type is the catalogue row's when it has
// one, else the request's own; the per-type counts follow the same rule.
func TestLegalRequestListByDocType(t *testing.T) {
	repo, db := newLegalRequestRepo(t)
	ctx := context.Background()
	now := time.Now()
	db.Exec(`INSERT INTO legal_documents VALUES ('d1','Thông tư'),('d2',''),('d3','Nghị định')`)
	for _, r := range [][]string{
		{"a", "d1", "Quyết định", "requested"}, // catalogue wins
		{"b", "d2", "Thông tư", "requested"},   // catalogue blank → own type
		{"c", "", " Thông tư ", "requested"},   // not in catalogue
		{"d", "d3", "", "requested"},
		{"e", "", "", "requested"}, // untyped
		{"f", "d1", "", "added"},
	} {
		if err := db.Exec(`INSERT INTO legal_document_requests
			(id, number_key, legal_document_id, doc_type, status, request_count, first_requested_at, last_requested_at)
			VALUES (?, ?, ?, ?, ?, 1, ?, ?)`, r[0], r[0], r[1], r[2], r[3], now, now).Error; err != nil {
			t.Fatal(err)
		}
	}
	rows, total, err := repo.List(ctx, types.LegalRequestRequested, "Thông tư", 0, 10)
	if err != nil || total != 3 || len(rows) != 3 {
		t.Fatalf("Thông tư rows = %+v, total = %d, err = %v", rows, total, err)
	}
	if _, total, _ := repo.List(ctx, "", "Thông tư", 0, 10); total != 4 {
		t.Fatalf("all statuses total = %d, want 4", total)
	}
	if _, total, _ := repo.List(ctx, types.LegalRequestRequested, "Quyết định", 0, 10); total != 0 {
		t.Fatalf("the request's own type must not win over the catalogue's, total = %d", total)
	}
	counts, err := repo.CountByDocType(ctx, types.LegalRequestRequested)
	want := []types.LegalRequestTypeCount{{DocType: "Thông tư", Count: 3}, {DocType: "Nghị định", Count: 1}}
	if err != nil || len(counts) != len(want) || counts[0] != want[0] || counts[1] != want[1] {
		t.Fatalf("type counts = %+v, err = %v", counts, err)
	}
}

func TestLegalRequestRecordCountsSessionsOnce(t *testing.T) {
	repo, _ := newLegalRequestRepo(t)
	ctx := context.Background()
	ask := func(session string) *types.LegalDocumentRequest {
		t.Helper()
		row, err := repo.Record(ctx, &types.LegalDocumentRequest{
			NumberKey: "53/2022/ND-CP", DocumentNumber: "53/2022/NĐ-CP", LegalDocumentID: "155366",
			Source: types.LegalRequestSourceCatalogue, LastSessionID: session, LastQuery: "Nghị định 53/2022/NĐ-CP quy định gì?",
		})
		if err != nil {
			t.Fatalf("record: %v", err)
		}
		return row
	}
	first := ask("s1")
	if first.RequestCount != 1 || first.Status != types.LegalRequestRequested {
		t.Fatalf("first = %+v", first)
	}
	if again := ask("s1"); again.RequestCount != 1 || again.ID != first.ID {
		t.Fatalf("same session must not bump: %+v", again)
	}
	if other := ask("s2"); other.RequestCount != 2 || other.LastSessionID != "s2" {
		t.Fatalf("another session bumps: %+v", other)
	}
	// a number the catalogue does not know is its own row
	unknown, err := repo.Record(ctx, &types.LegalDocumentRequest{NumberKey: "53/2022/ND-CP", LastSessionID: "s3"})
	if err != nil || unknown.ID == first.ID || unknown.RequestCount != 1 {
		t.Fatalf("unknown row = %+v %v", unknown, err)
	}

	// rejected rows stay rejected and keep their count
	if _, err := repo.Decide(ctx, first.ID, types.LegalRequestRejected, "admin", "không thuộc phạm vi", "", ""); err != nil {
		t.Fatal(err)
	}
	if rej := ask("s9"); rej.Status != types.LegalRequestRejected || rej.RequestCount != 2 || rej.DecisionNote != "không thuộc phạm vi" {
		t.Fatalf("rejected = %+v", rej)
	}

	// added rows flip with MarkAddedByDocument and reopen when asked again
	if _, err := repo.Decide(ctx, first.ID, types.LegalRequestRequested, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	n, err := repo.MarkAddedByDocument(ctx, "155366", "k1", "kb1", "ep")
	if err != nil || n != 1 {
		t.Fatalf("mark added = %d %v", n, err)
	}
	got, _ := repo.Get(ctx, first.ID)
	if got.Status != types.LegalRequestAdded || got.KnowledgeID != "k1" || got.DecidedAt == nil {
		t.Fatalf("added = %+v", got)
	}
	if reopened := ask("s10"); reopened.Status != types.LegalRequestRequested || reopened.RequestCount != 3 || reopened.KnowledgeID != "" {
		t.Fatalf("reopened = %+v", reopened)
	}

	counts, err := repo.CountByStatus(ctx)
	if err != nil || counts[types.LegalRequestRequested] != 2 || counts[types.LegalRequestRejected] != 0 {
		t.Fatalf("counts = %v %v", counts, err)
	}
	rows, total, err := repo.List(ctx, types.LegalRequestRequested, "", 0, 10)
	if err != nil || total != 2 || len(rows) != 2 || rows[0].ID != first.ID {
		t.Fatalf("list = %d %v (%v)", total, rows, err)
	}
}

func TestLegalRequestKnowledgeNamed(t *testing.T) {
	repo, db := newLegalRequestRepo(t)
	ctx := context.Background()
	db.Exec(`INSERT INTO knowledges (id, knowledge_base_id, title, file_name, deleted_at) VALUES ('k1','kb1','Nghị định 53-2022-ND-CP về an ninh mạng','x.pdf',NULL),
		('k2','kb2','53/2022/NĐ-CP','y.pdf',NULL), ('k3','kb1','01/2024/TT-BCA','z.pdf','2026-01-01')`)
	db.Exec(`INSERT INTO knowledge_bases VALUES ('kb1','VBPL – Nghị định',0,NULL),('kb2','Kho riêng',10003,NULL)`)
	ok, err := repo.KnowledgeNamed(ctx, []string{"kb1"}, []string{"53/2022/NĐ-CP", "53-2022-nd-cp"})
	if err != nil || !ok {
		t.Fatalf("dash-folded file name must match: %v %v", ok, err)
	}
	if ok, _ := repo.KnowledgeNamed(ctx, []string{"kb1"}, []string{"01/2024/TT-BCA"}); ok {
		t.Fatal("deleted knowledge must not count")
	}
	if ok, _ := repo.KnowledgeNamed(ctx, []string{"kb3"}, []string{"53/2022/NĐ-CP"}); ok {
		t.Fatal("other KBs must not count")
	}
	db.Exec(`UPDATE knowledges SET metadata = '{"external_id":"155366"}' WHERE id = 'k1'`)
	db.Exec(`UPDATE knowledges SET metadata = '{"external_id":"777"}' WHERE id = 'k2'`)
	db.Exec(`UPDATE knowledges SET metadata = '{"external_id":"888"}' WHERE id = 'k3'`)
	held, err := repo.PublicKnowledgeByExternalIDs(ctx, []string{"155366", "777", "888", "999"})
	// k2 is in a tenant KB, k3 is deleted
	if err != nil || len(held) != 1 || !held["155366"] {
		t.Fatalf("public by external id = %v %v", held, err)
	}
	kbs, err := repo.PublicKnowledgeBases(ctx)
	if err != nil || len(kbs) != 1 || kbs[0].ID != "kb1" {
		t.Fatalf("public KBs = %v %v", kbs, err)
	}
}

func TestLegalRequestUpdateDetailMergesAndParseStatus(t *testing.T) {
	repo, db := newLegalRequestRepo(t)
	ctx := context.Background()
	row, err := repo.Record(ctx, &types.LegalDocumentRequest{NumberKey: "74/2022/TT-BTC", LegalDocumentID: "179132",
		Detail: types.JSON(`{"catalogue":{"status":"Còn hiệu lực"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.UpdateDetail(ctx, row.ID, map[string]any{"portal": map[string]any{"html": false, "pdf_file": "VanBanGoc_74.TT.pdf"}})
	if err != nil || got == nil {
		t.Fatalf("update: %+v %v", got, err)
	}
	var detail map[string]map[string]any
	if err := json.Unmarshal(got.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	if detail["catalogue"]["status"] != "Còn hiệu lực" || detail["portal"]["pdf_file"] != "VanBanGoc_74.TT.pdf" {
		t.Fatalf("detail = %s", got.Detail)
	}
	if missing, err := repo.UpdateDetail(ctx, "nope", map[string]any{"portal": nil}); err != nil || missing != nil {
		t.Fatalf("missing: %+v %v", missing, err)
	}

	// knowledges.parse_status comes with newLegalRequestRepo
	db.Exec(`INSERT INTO knowledges (id, parse_status) VALUES ('k1', 'processing'), ('k2', 'completed')`)
	db.Exec(`INSERT INTO knowledges (id, parse_status, deleted_at) VALUES ('k3', 'failed', CURRENT_TIMESTAMP)`)
	st, err := repo.KnowledgeParseStatuses(ctx, []string{"k1", "k2", "k3"})
	if err != nil || len(st) != 2 || st["k1"] != "processing" || st["k2"] != "completed" {
		t.Fatalf("statuses = %v %v", st, err)
	}
}

func TestLegalRequestListByNumberKey(t *testing.T) {
	repo, _ := newLegalRequestRepo(t)
	ctx := context.Background()
	for _, docID := range []string{"", "155366"} {
		if _, err := repo.Record(ctx, &types.LegalDocumentRequest{
			NumberKey: "53/2022/ND-CP", DocumentNumber: "53/2022/NĐ-CP", LegalDocumentID: docID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.Record(ctx, &types.LegalDocumentRequest{NumberKey: "1/2020/QH14"}); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.ListByNumberKey(ctx, "53/2022/ND-CP")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows, _ := repo.ListByNumberKey(ctx, " "); len(rows) != 0 {
		t.Fatalf("blank key must match nothing, got %d", len(rows))
	}
}

// TestLegalRequestListPutsPeopleFirst: a request the import queued by itself
// (count 0) never comes before one a person made, however recent it is.
func TestLegalRequestListPutsPeopleFirst(t *testing.T) {
	repo, db := newLegalRequestRepo(t)
	ctx := context.Background()
	asked, err := repo.Record(ctx, &types.LegalDocumentRequest{NumberKey: "1/2026/ND-CP", LastSessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO legal_document_requests
		(id, number_key, legal_document_id, status, request_count, first_requested_at, last_requested_at)
		VALUES ('auto', '2/2026/ND-CP', '', 'requested', 0, ?, ?)`,
		asked.LastRequestedAt.Add(time.Hour), asked.LastRequestedAt.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	rows, total, err := repo.List(ctx, types.LegalRequestRequested, "", 0, 10)
	if err != nil || total != 2 || rows[0].ID != asked.ID || rows[1].ID != "auto" {
		t.Fatalf("rows = %+v, total = %d, err = %v", rows, total, err)
	}
}

// TestLegalRequestRecordCountsTheFirstRealAskWithoutASession: a queued row
// (count 0, no session) is counted when a legal feed, which has no session
// either, names the document.
func TestLegalRequestRecordCountsTheFirstRealAskWithoutASession(t *testing.T) {
	repo, db := newLegalRequestRepo(t)
	ctx := context.Background()
	now := time.Now()
	if err := db.Exec(`INSERT INTO legal_document_requests
		(id, number_key, legal_document_id, source, status, request_count, first_requested_at, last_requested_at)
		VALUES ('auto', '2/2026/ND-CP', '10', ?, 'requested', 0, ?, ?)`, types.LegalRequestSourceNoFullText, now, now).Error; err != nil {
		t.Fatal(err)
	}
	row, err := repo.Record(ctx, &types.LegalDocumentRequest{NumberKey: "2/2026/ND-CP", LegalDocumentID: "10", Source: "feed:tvpl"})
	if err != nil || row.ID != "auto" || row.RequestCount != 1 {
		t.Fatalf("row = %+v, err = %v", row, err)
	}
}
