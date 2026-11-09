package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// upstreamReviewFixture: a province's reviewed decree "old" ended by three
// national (upstream) documents — "up-only" held only by the upstream
// server, "both" held here and upstream, "none" held nowhere — and a
// provincial decision "l-1" based on the national "basis" that "up-only"
// replaced.
func upstreamReviewFixture(t *testing.T) *gorm.DB {
	t.Helper()
	db := newProvinceDB(t)
	require.NoError(t, db.AutoMigrate(&types.Chunk{}))
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb-pub", Name: "Văn bản tỉnh", Visibility: types.KBVisibilityPublic}).Error)
	up, loc := types.LegalOriginUpstream, types.LegalOriginLocal
	d := func(id, origin, status, effective string) types.LegalDocument {
		return types.LegalDocument{ID: id, Source: "vbpl", DocType: "Nghị định", DocumentNumber: id, NumberKey: id,
			Title: "Văn bản " + id, Status: status, EffectiveOn: reviewDay(effective), Origin: origin}
	}
	require.NoError(t, db.Create(&[]types.LegalDocument{
		d("old", up, "Còn hiệu lực", "2015-01-01"),
		d("up-only", up, "Còn hiệu lực", "2025-01-01"),
		d("both", up, "Còn hiệu lực", "2025-02-01"),
		d("none", up, "Còn hiệu lực", "2025-03-01"),
		d("basis", up, "Còn hiệu lực", "2016-01-01"),
		d("l-1", loc, "Còn hiệu lực", "2020-01-01"),
	}).Error)
	require.NoError(t, db.Create(&[]types.LegalDocumentRelation{
		{FromID: "up-only", ToID: "old", Relation: types.LegalRelationReplaces, Origin: up},
		{FromID: "both", ToID: "old", Relation: types.LegalRelationRepeals, Origin: up},
		{FromID: "none", ToID: "old", Relation: types.LegalRelationExpires, Origin: up},
		{FromID: "up-only", ToID: "basis", Relation: types.LegalRelationReplaces, Origin: up},
		{FromID: "l-1", ToID: "basis", Relation: types.LegalRelationBasedOn, Origin: loc},
	}).Error)
	require.NoError(t, db.Create(&[]types.LegalUpstreamHolding{
		{LegalDocumentID: "up-only", KnowledgeID: "k-up", KnowledgeBaseID: "kb-up", KnowledgeBaseName: "VBPL – Nghị định"},
		{LegalDocumentID: "both", KnowledgeID: "k-up-2", KnowledgeBaseID: "kb-up", KnowledgeBaseName: "VBPL – Nghị định"},
	}).Error)
	reviewHeld(t, db, "k-old", "old", types.LegalReviewApproved)
	reviewHeld(t, db, "k-both", "both", types.LegalReviewApproved)
	reviewHeld(t, db, "k-l1", "l-1", types.LegalReviewApproved)
	return db
}

func supersessionsByID(s []types.LegalSupersession) map[string]types.LegalSupersession {
	out := map[string]types.LegalSupersession{}
	for _, x := range s {
		out[x.Document.ID] = x
	}
	return out
}

func TestLegalReviewCountsUpstreamHoldings(t *testing.T) {
	db := upstreamReviewFixture(t)
	ctx := context.Background()
	catalog := repository.NewLegalCatalogRepository(db)
	newSvc := func(enabled bool) *legalReviewService {
		svc := NewLegalReviewService(catalog, repository.NewLegalReviewRepository(db), nil, nil).(*legalReviewService)
		svc.SetUpstreamHoldings(NewLegalUpstreamHoldings(catalog, &fakeUpstream{enabled: enabled}))
		return svc
	}

	t.Run("upstream configured", func(t *testing.T) {
		svc := newSvc(true)
		item, err := svc.buildItem(ctx, rowFor(t, svc, "k-old"))
		require.NoError(t, err)
		by := supersessionsByID(item.SupersededBy)
		require.Len(t, by, 3)
		require.Equal(t, types.LegalSupersession{Relation: types.LegalRelationReplaces, Document: by["up-only"].Document,
			InKB: true, InUpstream: true}, by["up-only"], "an upstream holding is readable from here")
		require.True(t, by["both"].InKB)
		require.False(t, by["both"].InUpstream, "a local copy wins")
		require.False(t, by["none"].InKB)
		require.False(t, by["none"].InUpstream)
		raw, err := json.Marshal(by["up-only"])
		require.NoError(t, err)
		require.Contains(t, string(raw), `"in_kb":true,"in_upstream":true`)
		raw, err = json.Marshal(by["both"])
		require.NoError(t, err)
		require.NotContains(t, string(raw), "in_upstream")

		results := []*types.SearchResult{{KnowledgeID: "k-old"}}
		svc.AnnotateSearchResults(ctx, results)
		note := results[0].KnowledgeCustomMetadata
		t.Logf("note:\n%s", note)
		require.Contains(t, note, "Bị thay thế bởi Văn bản up-only, có hiệu lực từ 01/01/2025 — văn bản này có toàn văn trong Kho pháp luật trung ương (đọc được từ máy chủ này).")
		require.Contains(t, note, "Văn bản both, có hiệu lực từ 01/02/2025 — văn bản này có trong kho tài liệu.")
		require.Contains(t, note, "Văn bản none, có hiệu lực từ 01/03/2025 — văn bản này CHƯA có trong kho tài liệu")

		basis := &types.LegalReviewItem{Document: &types.LegalDocument{ID: "l-1"}}
		require.NoError(t, svc.addExpiredBases(ctx, basis))
		require.Len(t, basis.ExpiredBases, 1)
		require.Len(t, basis.ExpiredBases[0].ReplacedBy, 1)
		repl := basis.ExpiredBases[0].ReplacedBy[0]
		require.True(t, repl.InKB)
		require.True(t, repl.InUpstream)
	})

	t.Run("no upstream: as before", func(t *testing.T) {
		svc := newSvc(false)
		item, err := svc.buildItem(ctx, rowFor(t, svc, "k-old"))
		require.NoError(t, err)
		by := supersessionsByID(item.SupersededBy)
		require.False(t, by["up-only"].InKB)
		require.False(t, by["up-only"].InUpstream)
		require.True(t, by["both"].InKB)
		raw, err := json.Marshal(item.SupersededBy)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "in_upstream")

		results := []*types.SearchResult{{KnowledgeID: "k-old"}}
		svc.AnnotateSearchResults(ctx, results)
		note := results[0].KnowledgeCustomMetadata
		t.Logf("note:\n%s", note)
		require.Contains(t, note, "Văn bản up-only, có hiệu lực từ 01/01/2025 — văn bản này CHƯA có trong kho tài liệu: "+
			"hãy nói rõ với người dùng rằng nội dung trên có thể đã bị thay đổi.")
		require.NotContains(t, note, types.FederationUpstreamStoreName)

		basis := &types.LegalReviewItem{Document: &types.LegalDocument{ID: "l-1"}}
		require.NoError(t, svc.addExpiredBases(ctx, basis))
		require.False(t, basis.ExpiredBases[0].ReplacedBy[0].InKB)
	})

	t.Run("no holdings reader at all", func(t *testing.T) {
		svc := NewLegalReviewService(catalog, repository.NewLegalReviewRepository(db), nil, nil).(*legalReviewService)
		item, err := svc.buildItem(ctx, rowFor(t, svc, "k-old"))
		require.NoError(t, err)
		require.False(t, supersessionsByID(item.SupersededBy)["up-only"].InKB)
	})
}

// rowFor loads the review row of an approved knowledge as List does.
func rowFor(t *testing.T, svc *legalReviewService, knowledgeID string) interfaces.LegalLinkRow {
	t.Helper()
	link, err := svc.reviews.GetLink(context.Background(), knowledgeID)
	require.NoError(t, err)
	require.NotNil(t, link)
	return interfaces.LegalLinkRow{Link: link}
}
