package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

func legalReviewTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &types.Chunk{},
		&types.LegalDocument{}, &types.LegalDocumentRelation{}, &types.LegalDocumentLink{},
		&types.LegalDocumentRequest{}, &types.LegalDocumentDraft{}, &types.LegalProvisionLink{},
		&types.LegalProvisionLinkCandidate{}))
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb-pub", Name: "Văn bản tỉnh", Visibility: types.KBVisibilityPublic}).Error)
	return db
}

func reviewDay(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }

// reviewHeld adds a live knowledge of kb-pub with a link of the given status.
func reviewHeld(t *testing.T, db *gorm.DB, knowledgeID, docID string, status types.LegalReviewStatus) {
	t.Helper()
	require.NoError(t, db.Create(&types.Knowledge{ID: knowledgeID, KnowledgeBaseID: "kb-pub", Title: knowledgeID + ".html",
		ParseStatus: types.ParseStatusCompleted}).Error)
	require.NoError(t, db.Create(&types.LegalDocumentLink{KnowledgeID: knowledgeID, KnowledgeBaseID: "kb-pub",
		LegalDocumentID: docID, ReviewStatus: status}).Error)
}

func requireUpstreamReadOnly(t *testing.T, err error) {
	t.Helper()
	var appErr *apperrors.AppError
	require.True(t, stderrors.As(err, &appErr), "an AppError: %v", err)
	require.Equal(t, http.StatusConflict, appErr.HTTPCode)
	require.Equal(t, types.LegalUpstreamReadOnlyMessage, appErr.Message)
}

func TestLegalReviewUpstreamRowsReadOnly(t *testing.T) {
	db := legalReviewTestDB(t)
	ctx := context.WithValue(context.Background(), types.UserIDContextKey, "province-admin")
	catalog := repository.NewLegalCatalogRepository(db)
	svc := NewLegalReviewService(catalog, repository.NewLegalReviewRepository(db), nil, nil)

	centralAt := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	upstream := types.LegalDocument{ID: "u-1", Source: "vbpl", DocumentNumber: "10/2025/NĐ-CP", NumberKey: "10/2025/NĐ-CP",
		Title: "Nghị định 10/2025/NĐ-CP", DocType: "Nghị định", Issuer: "Chính phủ", IssuedOn: reviewDay("2025-01-10"),
		Status: "Còn hiệu lực", ReviewedBy: "central-admin", ReviewedAt: &centralAt, Origin: types.LegalOriginUpstream}
	require.NoError(t, db.Create(&upstream).Error)
	require.NoError(t, db.Create(&types.LegalDocument{ID: "l-1", Source: "vbpl", DocumentNumber: "05/2025/QĐ-UBND",
		NumberKey: "05/2025/QĐ-UBND", Title: "Quyết định 05/2025/QĐ-UBND", Status: "Còn hiệu lực"}).Error)
	reviewHeld(t, db, "k-up", "u-1", types.LegalReviewPending)
	reviewHeld(t, db, "k-loc", "l-1", types.LegalReviewPending)
	var before types.LegalDocument
	require.NoError(t, db.First(&before, "id = ?", "u-1").Error)

	same := &types.LegalDocumentFields{DocumentNumber: "10/2025/NĐ-CP", Title: "Nghị định 10/2025/NĐ-CP",
		DocType: "Nghị định", Issuer: "Chính phủ", IssuedOn: "2025-01-10", Status: "Còn hiệu lực"}
	edited := *same
	edited.Status = "Hết hiệu lực toàn bộ"

	// editing the upstream row while approving: refused, nothing written
	_, err := svc.Decide(ctx, "k-up", &types.LegalReviewDecision{Action: "approve", LegalDocumentID: "u-1", Document: &edited})
	requireUpstreamReadOnly(t, err)
	var link types.LegalDocumentLink
	require.NoError(t, db.First(&link, "knowledge_id = ?", "k-up").Error)
	require.Equal(t, types.LegalReviewPending, link.ReviewStatus, "the refused approval left the link alone")

	// linking the local knowledge to the upstream row as it is: allowed,
	// the catalogue row is untouched
	item, err := svc.Decide(ctx, "k-up", &types.LegalReviewDecision{Action: "approve", LegalDocumentID: "u-1", Document: same})
	require.NoError(t, err)
	require.Equal(t, types.LegalReviewApproved, item.Link.ReviewStatus)
	require.Equal(t, "u-1", item.Link.LegalDocumentID)
	require.Equal(t, "province-admin", item.Link.ReviewedBy)
	var after types.LegalDocument
	require.NoError(t, db.First(&after, "id = ?", "u-1").Error)
	require.Equal(t, "central-admin", after.ReviewedBy)
	require.True(t, after.ReviewedAt.Equal(centralAt))
	require.True(t, after.UpdatedAt.Equal(before.UpdatedAt), "no SaveDocument on the upstream row")
	require.Equal(t, types.LegalOriginUpstream, after.Origin)
	// approving without fields (the KB page's quick approve) links too
	_, err = svc.Decide(ctx, "k-up", &types.LegalReviewDecision{Action: "approve", LegalDocumentID: "u-1"})
	require.NoError(t, err)
	require.NoError(t, db.First(&after, "id = ?", "u-1").Error)
	require.Equal(t, "central-admin", after.ReviewedBy)

	// the same edit on a local row is saved with the province's review
	local := edited
	local.DocumentNumber, local.Title = "05/2025/QĐ-UBND", "Quyết định 05/2025/QĐ-UBND"
	item, err = svc.Decide(ctx, "k-loc", &types.LegalReviewDecision{Action: "approve", LegalDocumentID: "l-1", Document: &local})
	require.NoError(t, err)
	require.Equal(t, "province-admin", item.Document.ReviewedBy)
	require.Equal(t, "Hết hiệu lực toàn bộ", item.Document.Status)
	require.Equal(t, types.LegalOriginLocal, item.Document.Origin)

	// origin on list items and the origin filter
	all, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: "approved"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	for _, it := range all {
		raw, err := json.Marshal(it)
		require.NoError(t, err)
		want := `"origin":"local"`
		if it.Link.KnowledgeID == "k-up" {
			want = `"origin":"upstream"`
		}
		require.Contains(t, string(raw), want)
	}
	up, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: "approved", Origin: "upstream"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, "k-up", up[0].Link.KnowledgeID)
	loc, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Origin: "local"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, "k-loc", loc[0].Link.KnowledgeID)
	alerts, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusAlerts, Origin: "local"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total, "the local row now says fully expired")
	require.Equal(t, "k-loc", alerts[0].Link.KnowledgeID)
	_, _, err = svc.ListFiltered(ctx, types.LegalReviewListFilter{Origin: "central"}, 0, 10)
	require.Error(t, err)

	// reviewer search shows the origin of each row
	found, err := svc.SearchCatalog(ctx, "10/2025/NĐ-CP", 10)
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, types.LegalOriginUpstream, found[0].Origin)
}

func TestLegalFeedAdoptRefusesUpstreamRow(t *testing.T) {
	db := legalReviewTestDB(t)
	ctx := context.Background()
	doc := func(id, source, origin string) types.LegalDocument {
		return types.LegalDocument{ID: id, Source: source, DocumentNumber: "777/2026/NĐ-CP", NumberKey: "777/2026/NĐ-CP",
			DocType: "Nghị định", Issuer: "Chính phủ", IssuedOn: reviewDay("2026-11-05"),
			Title: "Nghị định 777/2026/NĐ-CP quy định chi tiết về thuế hộ kinh doanh", Origin: origin}
	}
	require.NoError(t, db.Create(&[]types.LegalDocument{
		doc("tvpl-777", "tvpl", types.LegalOriginLocal), doc("v777", "vbpl", types.LegalOriginUpstream),
	}).Error)
	feed := &LegalFeedService{db: db}
	err := feed.adoptFeedTwin(ctx, "v777", "777/2026/NĐ-CP", "kb-pub")
	var refusal *LegalFeedRefusal
	require.ErrorAs(t, err, &refusal)
	require.Contains(t, refusal.Error(), types.LegalUpstreamReadOnlyMessage)
	var n int64
	require.NoError(t, db.Model(&types.LegalDocument{}).Where("id = ?", "tvpl-777").Count(&n).Error)
	require.EqualValues(t, 1, n, "the feed row was not adopted")
	var up types.LegalDocument
	require.NoError(t, db.First(&up, "id = ?", "v777").Error)
	require.Equal(t, types.LegalOriginUpstream, up.Origin)
	require.Empty(t, up.ReviewedBy)

	// the same twin under a local portal row is still adopted
	require.NoError(t, db.Model(&types.LegalDocument{}).Where("id = ?", "v777").Update("origin", types.LegalOriginLocal).Error)
	require.NoError(t, feed.adoptFeedTwin(ctx, "v777", "777/2026/NĐ-CP", "kb-pub"))
	require.NoError(t, db.Model(&types.LegalDocument{}).Where("id = ?", "tvpl-777").Count(&n).Error)
	require.Zero(t, n)
}

func TestLegalRequestAndCandidateItemsCarryOrigin(t *testing.T) {
	db := legalReviewTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&types.LegalDocument{ID: "u-9", Source: "vbpl", DocumentNumber: "9/2025/NĐ-CP",
		Title: "Nghị định 9", Origin: types.LegalOriginUpstream}).Error)
	reqs := repository.NewLegalRequestRepository(db)
	rsvc := &legalRequestService{requests: reqs, catalog: repository.NewLegalCatalogRepository(db)}
	items, err := rsvc.items(ctx, []*types.LegalDocumentRequest{{ID: "r1", LegalDocumentID: "u-9"}})
	require.NoError(t, err)
	require.NotNil(t, items[0].Document)
	require.Equal(t, types.LegalOriginUpstream, items[0].Document.Origin)

	require.NoError(t, db.Create(&types.LegalProvisionLinkCandidate{TargetDocID: "u-9", TargetPath: "dieu:1",
		ReviewStatus: types.LegalLinkReviewPending, MatchStatus: types.LegalLinkMatched, Feed: "tvpl"}).Error)
	push := &LegalPushService{db: db}
	cands, _, _, err := push.ListCandidates(ctx, LegalLinkCandidateFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, cands, 1)
	require.NotNil(t, cands[0].Target)
	require.Equal(t, types.LegalOriginUpstream, cands[0].Target.Origin)
}

func TestLegalReviewBasisExpired(t *testing.T) {
	db := legalReviewTestDB(t)
	ctx := context.Background()
	svc := NewLegalReviewService(repository.NewLegalCatalogRepository(db), repository.NewLegalReviewRepository(db), nil, nil)

	inForce, expired := "Còn hiệu lực", "Hết hiệu lực toàn bộ"
	d := func(id, origin, status string, effective *time.Time) types.LegalDocument {
		return types.LegalDocument{ID: id, Source: "vbpl", DocumentNumber: id, NumberKey: id, Title: "Văn bản " + id,
			Status: status, EffectiveOn: effective, Origin: origin}
	}
	up, loc := types.LegalOriginUpstream, types.LegalOriginLocal
	exp := d("u-exp", up, expired, reviewDay("2015-01-01"))
	exp.ExpiredOn = reviewDay("2024-07-01")
	future := time.Now().AddDate(1, 0, 0)
	require.NoError(t, db.Create(&[]types.LegalDocument{
		exp,
		d("u-live", up, inForce, reviewDay("2018-01-01")),
		d("u-repl", up, inForce, reviewDay("2016-01-01")), // status stale, replaced by u-new
		d("u-new", up, inForce, reviewDay("2025-01-01")),
		d("u-fut", up, inForce, reviewDay("2017-01-01")), // replaced only from next year
		d("u-fut-new", up, inForce, &future),
		d("u-rep", up, inForce, reviewDay("2017-01-01")), // repealed (maybe in part) only
		d("u-rep-by", up, inForce, reviewDay("2024-01-01")),
		d("l-1", loc, inForce, nil),
		d("l-2", loc, inForce, nil),
		d("l-3", loc, inForce, nil),
		d("l-4", loc, expired, nil),
		d("l-5", loc, inForce, nil),
		d("l-6", loc, inForce, nil),
		d("l-7", loc, inForce, nil),
		d("l-exp", loc, expired, nil),
	}).Error)
	rel := func(from, to string, r types.LegalRelation, origin string) types.LegalDocumentRelation {
		return types.LegalDocumentRelation{FromID: from, ToID: to, Relation: r, Origin: origin}
	}
	require.NoError(t, db.Create(&[]types.LegalDocumentRelation{
		rel("l-1", "u-exp", types.LegalRelationBasedOn, loc),  // listed: expired upstream basis
		rel("l-1", "u-live", types.LegalRelationBasedOn, loc), // in-force basis: not in expired_bases
		rel("l-2", "u-repl", types.LegalRelationGuides, loc),  // listed: basis replaced
		rel("u-new", "u-repl", types.LegalRelationReplaces, up),
		rel("l-3", "l-exp", types.LegalRelationBasedOn, loc), // expired LOCAL basis: not this list
		rel("l-4", "u-exp", types.LegalRelationBasedOn, loc), // the local document itself expired
		rel("l-5", "u-exp", types.LegalRelationBasedOn, loc), // no held full text
		rel("l-6", "u-fut", types.LegalRelationBasedOn, loc), // replacement not in effect yet
		rel("u-fut-new", "u-fut", types.LegalRelationReplaces, up),
		rel("l-7", "u-rep", types.LegalRelationBasedOn, loc), // repeal alone may be partial
		rel("u-rep-by", "u-rep", types.LegalRelationRepeals, up),
		rel("l-7", "u-live", types.LegalRelationReferences, loc), // not a basis relation
	}).Error)
	reviewHeld(t, db, "k-1", "l-1", types.LegalReviewApproved)
	reviewHeld(t, db, "k-2", "l-2", types.LegalReviewApproved)
	reviewHeld(t, db, "k-3", "l-3", types.LegalReviewApproved)
	reviewHeld(t, db, "k-4", "l-4", types.LegalReviewApproved)
	reviewHeld(t, db, "k-5", "l-5", types.LegalReviewPending) // a pending link holds nothing yet
	reviewHeld(t, db, "k-6", "l-6", types.LegalReviewApproved)
	reviewHeld(t, db, "k-7", "l-7", types.LegalReviewApproved)
	// a deleted knowledge holds nothing either
	require.NoError(t, db.Create(&types.LegalDocument{ID: "l-8", Source: "vbpl", Status: inForce}).Error)
	require.NoError(t, db.Create(&types.LegalDocumentRelation{FromID: "l-8", ToID: "u-exp", Relation: types.LegalRelationBasedOn}).Error)
	reviewHeld(t, db, "k-8", "l-8", types.LegalReviewApproved)
	require.NoError(t, db.Model(&types.Knowledge{}).Where("id = ?", "k-8").Update("deleted_at", time.Now()).Error)

	items, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusBasisExpired}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	byKnowledge := map[string]*types.LegalReviewItem{}
	for _, it := range items {
		byKnowledge[it.Link.KnowledgeID] = it
	}
	require.Len(t, byKnowledge, 2)

	i1 := byKnowledge["k-1"]
	require.NotNil(t, i1)
	require.Equal(t, "l-1", i1.Document.ID)
	require.Equal(t, "Văn bản tỉnh", i1.KnowledgeBaseName)
	require.Len(t, i1.ExpiredBases, 1, "the in-force basis is not listed")
	b := i1.ExpiredBases[0]
	require.Equal(t, "u-exp", b.Document.ID)
	require.Equal(t, types.LegalRelationBasedOn, b.Relation)
	require.Equal(t, "Căn cứ", b.RelationLabel)
	require.Equal(t, expired, b.Document.Status)
	require.NotNil(t, b.Document.ExpiredOn)
	require.Empty(t, b.ReplacedBy)

	i2 := byKnowledge["k-2"]
	require.NotNil(t, i2)
	require.Len(t, i2.ExpiredBases, 1)
	require.Equal(t, "u-repl", i2.ExpiredBases[0].Document.ID)
	require.Equal(t, "Quy định chi tiết, hướng dẫn thi hành", i2.ExpiredBases[0].RelationLabel)
	require.Len(t, i2.ExpiredBases[0].ReplacedBy, 1)
	require.Equal(t, "u-new", i2.ExpiredBases[0].ReplacedBy[0].Document.ID)
	require.Equal(t, types.LegalRelationReplaces, i2.ExpiredBases[0].ReplacedBy[0].Relation)

	raw, err := json.Marshal(i2)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"expired_bases":[`)
	require.Contains(t, string(raw), `"origin":"upstream"`)

	// paging
	p1, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusBasisExpired}, 0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, p1, 1)
	p2, _, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusBasisExpired}, 1, 1)
	require.NoError(t, err)
	require.Len(t, p2, 1)
	require.NotEqual(t, p1[0].Link.KnowledgeID, p2[0].Link.KnowledgeID)

	// filters: KB and origin
	_, total, err = svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusBasisExpired, KnowledgeBaseID: "kb-x"}, 0, 10)
	require.NoError(t, err)
	require.Zero(t, total)
	_, total, err = svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusBasisExpired, Origin: "upstream"}, 0, 10)
	require.NoError(t, err)
	require.Zero(t, total)

	// read-only: nothing changed
	var reviewed int64
	require.NoError(t, db.Model(&types.LegalDocument{}).Where("reviewed_at IS NOT NULL").Count(&reviewed).Error)
	require.Zero(t, reviewed)
}

func TestLegalReviewBasisExpiredWithoutUpstreamRows(t *testing.T) {
	db := legalReviewTestDB(t)
	ctx := context.Background()
	reviews := repository.NewLegalReviewRepository(db)
	svc := NewLegalReviewService(repository.NewLegalCatalogRepository(db), reviews, nil, nil)
	require.NoError(t, db.Create(&[]types.LegalDocument{
		{ID: "l-1", Source: "vbpl", Status: "Còn hiệu lực"},
		{ID: "l-old", Source: "vbpl", Status: "Hết hiệu lực toàn bộ"},
	}).Error)
	require.NoError(t, db.Create(&types.LegalDocumentRelation{FromID: "l-1", ToID: "l-old", Relation: types.LegalRelationBasedOn}).Error)
	reviewHeld(t, db, "k-1", "l-1", types.LegalReviewApproved)

	items, total, err := svc.ListFiltered(ctx, types.LegalReviewListFilter{Status: LegalReviewStatusBasisExpired}, 0, 10)
	require.NoError(t, err)
	require.Zero(t, total)
	require.NotNil(t, items)
	require.Empty(t, items)

	// short-circuit: with no upstream row the repository answers before
	// any list query (a broken relations table would not be read)
	require.NoError(t, db.Migrator().DropTable(&types.LegalDocumentRelation{}))
	rows, total, err := reviews.ListLinksBy(ctx, interfaces.LegalLinkQuery{List: interfaces.LegalLinkListBasisExpired}, 0, 10)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, rows)
}
