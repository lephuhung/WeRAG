package repository

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newUpstreamCatalogRepo(t *testing.T) *legalCatalogRepository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&types.LegalDocument{}, &types.LegalDocumentRelation{},
		&types.LegalUpstreamHolding{}); err != nil {
		t.Fatalf("migrate legal catalog: %v", err)
	}
	return &legalCatalogRepository{db: db}
}

func upDoc(id, title, status string) *types.LegalDocument {
	snap := time.Date(2026, 11, 8, 19, 30, 0, 123456789, time.UTC)
	return &types.LegalDocument{
		ID: id, Source: "vbpl", DocumentNumber: id + "/2024/NĐ-CP", NumberKey: id + "/2024/ND-CP",
		Title: title, Status: status, IssuedOn: legalDay("2024-07-30"),
		EffectiveOn: func() *time.Time { // a +07 midnight, as a JSON snapshot may carry it
			d := time.Date(2024, 8, 1, 0, 0, 0, 0, time.FixedZone("ICT", 7*3600))
			return &d
		}(),
		SourceUpdatedAt: &snap,
	}
}

func upRel(from, to string, rel types.LegalRelation) *types.LegalDocumentRelation {
	return &types.LegalDocumentRelation{FromID: from, ToID: to, Relation: rel, SourceLabel: "label"}
}

type upstreamSnapshot struct {
	docs     []*types.LegalDocument
	rels     []*types.LegalDocumentRelation
	holdings []*types.LegalUpstreamHolding
}

// fresh copies, as each nightly download decodes new structs
func baseSnapshot() upstreamSnapshot {
	return upstreamSnapshot{
		docs: []*types.LegalDocument{
			upDoc("a", "Luật A", "Còn hiệu lực"),
			upDoc("b", "Nghị định B", "Còn hiệu lực"),
			upDoc("c", "Thông tư C", "Hết hiệu lực toàn bộ"),
			upDoc("p", "Quyết định của tỉnh P (bản trung ương)", "Còn hiệu lực"),
		},
		rels: []*types.LegalDocumentRelation{
			upRel("b", "a", types.LegalRelationGuides),
			upRel("c", "b", types.LegalRelationGuides),
			upRel("p", "a", types.LegalRelationBasedOn), // p is the province's own: skipped
			upRel("b", "zz", types.LegalRelationAmends), // zz not in the snapshot: skipped
			upRel("b", "a", types.LegalRelationGuides),  // a repeat
		},
		holdings: []*types.LegalUpstreamHolding{
			{LegalDocumentID: "a", KnowledgeID: "k-a1", KnowledgeBaseID: "kb1", KnowledgeBaseName: "VBPL – Luật", Title: "Luật A"},
			{LegalDocumentID: "a", KnowledgeID: "k-a2", KnowledgeBaseID: "kb2", KnowledgeBaseName: "VBPL – Khác", Title: "Luật A"},
			{LegalDocumentID: "b", KnowledgeID: "k-b", KnowledgeBaseID: "kb3", KnowledgeBaseName: "VBPL – Nghị định", Title: "Nghị định B"},
		},
	}
}

func (s upstreamSnapshot) apply(t *testing.T, repo *legalCatalogRepository) *types.LegalUpstreamApplyStats {
	t.Helper()
	stats, err := repo.ApplyUpstreamSnapshot(context.Background(), s.docs, s.rels, s.holdings)
	if err != nil {
		t.Fatalf("apply snapshot: %v", err)
	}
	return stats
}

func storedEdges(t *testing.T, repo *legalCatalogRepository) []string {
	t.Helper()
	var rows []types.LegalDocumentRelation
	if err := repo.db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.FromID+" "+string(r.Relation)+" "+r.ToID+" "+r.Origin)
	}
	sort.Strings(out)
	return out
}

func storedDoc(t *testing.T, repo *legalCatalogRepository, id string) *types.LegalDocument {
	t.Helper()
	var d types.LegalDocument
	if err := repo.db.Where("id = ?", id).Limit(1).Find(&d).Error; err != nil {
		t.Fatal(err)
	}
	if d.ID == "" {
		return nil
	}
	return &d
}

// seedLocal is the province's own catalogue: its document p (also listed
// upstream), a local edge from p to the national a, and a local-only doc.
func seedLocal(t *testing.T, repo *legalCatalogRepository) {
	t.Helper()
	ctx := context.Background()
	if err := repo.UpsertDocuments(ctx, []*types.LegalDocument{
		{ID: "p", Source: "vbpl", DocumentNumber: "12/2024/QĐ-UBND", Title: "Quyết định của tỉnh P", Status: "Còn hiệu lực"},
		{ID: "q", Source: "vbpl", DocumentNumber: "13/2024/QĐ-UBND", Title: "Quyết định của tỉnh Q", Status: "Còn hiệu lực"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&[]*types.LegalDocumentRelation{
		{FromID: "p", ToID: "a", Relation: types.LegalRelationBasedOn, Origin: types.LegalOriginLocal},
		{FromID: "q", ToID: "p", Relation: types.LegalRelationAmends, Origin: types.LegalOriginLocal},
	}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestApplyUpstreamSnapshot(t *testing.T) {
	repo := newUpstreamCatalogRepo(t)
	ctx := context.Background()
	seedLocal(t, repo)

	// fresh apply
	st := baseSnapshot().apply(t, repo)
	want := types.LegalUpstreamApplyCount{Inserted: 3, SkippedLocal: 1}
	if st.Documents != want {
		t.Errorf("documents = %+v, want %+v", st.Documents, want)
	}
	// p→a is skipped (local end), b→zz misses an end, the repeat is dropped
	if st.Relations != (types.LegalUpstreamApplyCount{Inserted: 2, SkippedLocal: 1, SkippedMissing: 1}) {
		t.Errorf("relations = %+v", st.Relations)
	}
	if st.Holdings != (types.LegalUpstreamApplyCount{Inserted: 3}) {
		t.Errorf("holdings = %+v", st.Holdings)
	}
	p := storedDoc(t, repo, "p")
	if p.Origin != types.LegalOriginLocal || p.Title != "Quyết định của tỉnh P" {
		t.Errorf("local p overwritten: %+v", p)
	}
	a := storedDoc(t, repo, "a")
	if a.Origin != types.LegalOriginUpstream || a.Title != "Luật A" || a.EffectiveOn.Format("2006-01-02") != "2024-08-01" {
		t.Errorf("upstream a = %+v", a)
	}
	edges := storedEdges(t, repo)
	wantEdges := []string{
		"b guides a upstream", "c guides b upstream",
		"p based_on a local", "q amends p local",
	}
	if strings.Join(edges, "|") != strings.Join(wantEdges, "|") {
		t.Errorf("edges = %v, want %v", edges, wantEdges)
	}

	// the same snapshot again writes nothing
	firstUpdated := a.UpdatedAt
	st = baseSnapshot().apply(t, repo)
	if st.Changed() {
		t.Errorf("second apply changed rows: %+v", st)
	}
	if st.Documents.Unchanged != 3 || st.Relations.Unchanged != 2 || st.Holdings.Unchanged != 3 {
		t.Errorf("second apply unchanged counts: %+v", st)
	}
	if got := storedDoc(t, repo, "a"); !got.UpdatedAt.Equal(firstUpdated) {
		t.Errorf("updated_at moved on a no-op apply: %v → %v", firstUpdated, got.UpdatedAt)
	}

	// one changed row, one removed document, one changed holding
	s := baseSnapshot()
	s.docs[1].Status = "Hết hiệu lực một phần" // b
	s.docs = append(s.docs[:2], s.docs[3])     // c removed
	s.holdings = s.holdings[:2]                // k-b gone
	s.holdings[1].KnowledgeBaseName = "VBPL – Đổi tên"
	st = s.apply(t, repo)
	if st.Documents != (types.LegalUpstreamApplyCount{Updated: 1, Unchanged: 1, Deleted: 1, SkippedLocal: 1}) {
		t.Errorf("documents after change = %+v", st.Documents)
	}
	if st.Relations.Deleted != 1 || st.Relations.Inserted != 0 || st.Relations.Unchanged != 1 {
		t.Errorf("relations after change = %+v", st.Relations)
	}
	if st.Holdings != (types.LegalUpstreamApplyCount{Updated: 1, Unchanged: 1, Deleted: 1}) {
		t.Errorf("holdings after change = %+v", st.Holdings)
	}
	if storedDoc(t, repo, "c") != nil {
		t.Error("removed upstream document c is still there")
	}
	if got := storedDoc(t, repo, "b"); got.Status != "Hết hiệu lực một phần" || got.UpdatedAt.Equal(firstUpdated) {
		t.Errorf("b not updated: %+v", got)
	}
	if got := storedDoc(t, repo, "a"); !got.UpdatedAt.Equal(firstUpdated) {
		t.Error("unchanged a was rewritten")
	}
	edges = storedEdges(t, repo)
	wantEdges = []string{"b guides a upstream", "p based_on a local", "q amends p local"}
	if strings.Join(edges, "|") != strings.Join(wantEdges, "|") {
		t.Errorf("edges after change = %v, want %v", edges, wantEdges)
	}
	held, err := repo.ListUpstreamHoldings(ctx, []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if len(held["a"]) != 2 || len(held["b"]) != 0 || held["a"][0].KnowledgeBaseName != "VBPL – Luật" {
		t.Errorf("holdings = %+v", held)
	}

	counts, err := repo.CountByOrigin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if *counts != (types.LegalOriginCounts{LocalDocuments: 2, UpstreamDocuments: 2, LocalRelations: 2,
		UpstreamRelations: 1, UpstreamHoldings: 2}) {
		t.Errorf("counts = %+v", counts)
	}

	if _, err := repo.ApplyUpstreamSnapshot(ctx, nil, nil, nil); err == nil {
		t.Error("an empty snapshot must be refused")
	}
}

// A local edge under the key of an upstream edge stays local and is
// counted as skipped.
func TestApplyUpstreamSnapshotLocalEdgeKey(t *testing.T) {
	repo := newUpstreamCatalogRepo(t)
	s := baseSnapshot()
	s.apply(t, repo)
	// the province's import inserted b guides a before? emulate: flip it
	if err := repo.db.Model(&types.LegalDocumentRelation{}).Where("from_id = ? AND to_id = ?", "b", "a").
		Update("origin", types.LegalOriginLocal).Error; err != nil {
		t.Fatal(err)
	}
	st := baseSnapshot().apply(t, repo)
	if st.Relations.Inserted != 0 || st.Relations.SkippedLocal != 1 || st.Changed() {
		t.Errorf("relations = %+v", st.Relations)
	}
	edges := storedEdges(t, repo)
	if strings.Join(edges, "|") != "b guides a local|c guides b upstream|p based_on a upstream" {
		t.Errorf("edges = %v", edges)
	}
}

// Local writers never overwrite or delete upstream rows.
func TestLocalWritersLeaveUpstreamRows(t *testing.T) {
	repo := newUpstreamCatalogRepo(t)
	ctx := context.Background()
	baseSnapshot().apply(t, repo)

	// an import upsert meeting an upstream id leaves it alone
	if err := repo.UpsertDocuments(ctx, []*types.LegalDocument{
		{ID: "a", Source: "vbpl", Title: "Bản nhập cục bộ"},
		{ID: "n", Source: "vbpl", Title: "Văn bản mới của tỉnh"},
	}); err != nil {
		t.Fatal(err)
	}
	if a := storedDoc(t, repo, "a"); a.Origin != types.LegalOriginUpstream || a.Title != "Luật A" {
		t.Errorf("upstream a overwritten by an upsert: %+v", a)
	}
	if n := storedDoc(t, repo, "n"); n == nil || n.Origin != types.LegalOriginLocal {
		t.Errorf("local n = %+v", n)
	}

	// a full relation replace keeps the upstream edges
	if err := repo.ReplaceRelations(ctx, []*types.LegalDocumentRelation{
		{FromID: "n", ToID: "a", Relation: types.LegalRelationBasedOn},
		{FromID: "b", ToID: "a", Relation: types.LegalRelationGuides}, // stored upstream already
	}); err != nil {
		t.Fatal(err)
	}
	edges := storedEdges(t, repo)
	want := []string{"b guides a upstream", "c guides b upstream", "n based_on a local", "p based_on a upstream"}
	if strings.Join(edges, "|") != strings.Join(want, "|") {
		t.Errorf("edges = %v, want %v", edges, want)
	}
	// a second replace drops the local edges only
	if err := repo.ReplaceRelations(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if edges := storedEdges(t, repo); strings.Join(edges, "|") != "b guides a upstream|c guides b upstream|p based_on a upstream" {
		t.Errorf("edges after empty replace = %v", edges)
	}

	// a saved row keeps its origin; a new one is local
	a := storedDoc(t, repo, "a")
	a.Title = "Luật A (sửa)"
	if err := repo.SaveDocument(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := storedDoc(t, repo, "a"); got.Origin != types.LegalOriginUpstream {
		t.Errorf("save flipped origin: %+v", got)
	}
	if err := repo.SaveDocument(ctx, &types.LegalDocument{ID: "m", Source: types.LegalDocumentSourceManual}); err != nil {
		t.Fatal(err)
	}
	if got := storedDoc(t, repo, "m"); got.Origin != types.LegalOriginLocal {
		t.Errorf("manual row origin = %q", got.Origin)
	}
	// the next sync reverts a local edit of an upstream row
	if st := baseSnapshot().apply(t, repo); st.Documents.Updated != 1 {
		t.Errorf("sync after a local edit: %+v", st.Documents)
	}
}

// The province's import claims its document: the row and its upstream
// edges become local, and the sync then skips them.
func TestClaimUpstreamDocuments(t *testing.T) {
	repo := newUpstreamCatalogRepo(t)
	ctx := context.Background()
	baseSnapshot().apply(t, repo)
	n, err := repo.ClaimUpstreamDocuments(ctx, []string{"c", "zz", "c", ""})
	if err != nil || n != 1 {
		t.Fatalf("claim = %d, %v", n, err)
	}
	if got := storedDoc(t, repo, "c"); got.Origin != types.LegalOriginLocal {
		t.Errorf("c origin = %q", got.Origin)
	}
	if edges := storedEdges(t, repo); strings.Join(edges, "|") != "b guides a upstream|c guides b local|p based_on a upstream" {
		t.Errorf("edges = %v", edges)
	}
	st := baseSnapshot().apply(t, repo)
	if st.Documents.SkippedLocal != 1 || st.Relations.SkippedLocal != 1 || st.Changed() {
		t.Errorf("sync after claim = %+v", st)
	}
	if edges := storedEdges(t, repo); strings.Join(edges, "|") != "b guides a upstream|c guides b local|p based_on a upstream" {
		t.Errorf("edges after sync = %v", edges)
	}
}

// An upstream feed row is never adopted (deleted) by a local writer.
func TestAdoptRefusesUpstreamFeedRow(t *testing.T) {
	repo := newUpstreamCatalogRepo(t)
	ctx := context.Background()
	s := baseSnapshot()
	s.docs = append(s.docs, &types.LegalDocument{ID: "tvpl-9", Source: "tvpl", Title: "Bản từ nguồn ngoài"})
	s.apply(t, repo)
	_, err := AdoptLegalDocument(ctx, repo.db, "tvpl-9", "a")
	if err == nil || !strings.Contains(err.Error(), "upstream") {
		t.Fatalf("adopt upstream feed row: %v", err)
	}
	if storedDoc(t, repo, "tvpl-9") == nil {
		t.Error("upstream feed row deleted")
	}
}
