package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"strings"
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
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
)

func federationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &types.LegalDocument{},
		&types.LegalDocumentRelation{}, &types.LegalDocumentLink{}, &types.LegalDocumentRequest{}))
	return db
}

func appErrorCode(err error) int {
	var app *apperrors.AppError
	if stderrors.As(err, &app) {
		return app.HTTPCode
	}
	return 0
}

// TestFederationCataloguePagination pages every snapshot with a small
// limit: no row is skipped or served twice, the last page ends the cursor,
// and the counts of /federation/health match.
func TestFederationCataloguePagination(t *testing.T) {
	db := federationTestDB(t)
	ctx := context.Background()
	catalog := repository.NewLegalCatalogRepository(db)
	updated := time.Date(2026, 11, 8, 2, 0, 0, 0, time.UTC)
	var docs []*types.LegalDocument
	for _, id := range []string{"100", "101", "102", "103", "104", "105", "106"} {
		docs = append(docs, &types.LegalDocument{ID: id, Source: types.LegalDocumentSourceVBPL,
			DocumentNumber: id + "/2026/NĐ-CP", NumberKey: vietnamese_legal.CatalogNumberKey(id + "/2026/NĐ-CP"),
			Title: "Nghị định " + id, Status: "Còn hiệu lực", SourceUpdatedAt: &updated,
			SourcePending: types.JSON(`{"status":"x"}`)})
	}
	require.NoError(t, catalog.UpsertDocuments(ctx, docs))
	// several edges share from_id (and from_id + to_id): the cursor must be
	// the whole composite key
	rels := []*types.LegalDocumentRelation{
		{FromID: "100", ToID: "101", Relation: types.LegalRelationAmends},
		{FromID: "100", ToID: "101", Relation: types.LegalRelationGuides},
		{FromID: "100", ToID: "102", Relation: types.LegalRelationAmends},
		{FromID: "100", ToID: "103", Relation: types.LegalRelationReplaces},
		{FromID: "101", ToID: "100", Relation: types.LegalRelationBasedOn},
		{FromID: "101", ToID: "100", Relation: types.LegalRelationReferences},
		{FromID: "105", ToID: "100", Relation: types.LegalRelationGuides},
	}
	require.NoError(t, catalog.ReplaceRelations(ctx, rels))

	// holdings: approved links of live knowledge in platform public KBs only
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb-pub", Name: "VBPL – Nghị định", TenantID: types.PlatformTenantID,
		Visibility: types.KBVisibilityPublic}).Error)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb-org", Name: "Kho tổ chức", TenantID: 10003,
		OwnerTenantID: 10003, Visibility: types.KBVisibilityPublic}).Error)
	addLink := func(kid, kbID, docID string, status types.LegalReviewStatus) {
		require.NoError(t, db.Create(&types.Knowledge{ID: kid, KnowledgeBaseID: kbID, Title: kid + ".html"}).Error)
		require.NoError(t, db.Create(&types.LegalDocumentLink{KnowledgeID: kid, KnowledgeBaseID: kbID,
			LegalDocumentID: docID, ReviewStatus: status}).Error)
	}
	addLink("k-1", "kb-pub", "100", types.LegalReviewApproved)
	addLink("k-2", "kb-pub", "101", types.LegalReviewApproved)
	addLink("k-3", "kb-pub", "102", types.LegalReviewApproved)
	addLink("k-4", "kb-pub", "103", types.LegalReviewPending)
	addLink("k-5", "kb-org", "104", types.LegalReviewApproved)
	addLink("k-6", "kb-pub", "105", types.LegalReviewApproved)
	require.NoError(t, db.Delete(&types.Knowledge{ID: "k-6"}).Error)

	svc := &federationService{db: db, repo: repository.NewFederationRepository(db)}

	var gotDocs []string
	after := ""
	for i := 0; i < 10; i++ {
		page, err := svc.CatalogueDocuments(ctx, after, 3)
		require.NoError(t, err)
		require.Equal(t, types.FederationContractVersion, page.ContractVersion)
		for _, d := range page.Items {
			gotDocs = append(gotDocs, d.ID)
			require.NotEmpty(t, d.NumberKey)
		}
		if page.NextAfter == "" {
			break
		}
		after = page.NextAfter
	}
	require.Equal(t, []string{"100", "101", "102", "103", "104", "105", "106"}, gotDocs)

	var gotRels []string
	after = ""
	for i := 0; i < 10; i++ {
		page, err := svc.CatalogueRelations(ctx, after, 2)
		require.NoError(t, err)
		for _, r := range page.Items {
			gotRels = append(gotRels, r.FromID+">"+r.ToID+":"+string(r.Relation))
		}
		if page.NextAfter == "" {
			break
		}
		after = page.NextAfter
	}
	require.Equal(t, []string{
		"100>101:amends", "100>101:guides", "100>102:amends", "100>103:replaces",
		"101>100:based_on", "101>100:references", "105>100:guides",
	}, gotRels)
	_, err := svc.CatalogueRelations(ctx, "not-a-cursor!", 2)
	require.Equal(t, 400, appErrorCode(err))

	var gotHold []string
	after = ""
	for i := 0; i < 10; i++ {
		page, err := svc.CatalogueHoldings(ctx, after, 2)
		require.NoError(t, err)
		for _, h := range page.Items {
			gotHold = append(gotHold, h.KnowledgeID+":"+h.LegalDocumentID+":"+h.KnowledgeBaseName)
		}
		if page.NextAfter == "" {
			break
		}
		after = page.NextAfter
	}
	require.Equal(t, []string{"k-1:100:VBPL – Nghị định", "k-2:101:VBPL – Nghị định", "k-3:102:VBPL – Nghị định"}, gotHold)

	health, err := svc.Health(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 7, health.Documents)
	require.EqualValues(t, 7, health.Relations)
	require.EqualValues(t, 3, health.Holdings)
	require.NotNil(t, health.CatalogueUpdatedAt)
	require.True(t, health.CatalogueUpdatedAt.Equal(updated))

	require.Equal(t, types.FederationCatalogueDefaultLimit, clampCatalogueLimit(0))
	require.Equal(t, types.FederationCatalogueMaxLimit, clampCatalogueLimit(1_000_000))
	require.Equal(t, 7, clampCatalogueLimit(7))
}

// fakeFederationKBs serves one platform public KB and one organization KB.
type fakeFederationKBs struct {
	interfaces.KnowledgeBaseService
	kbs      []*types.KnowledgeBase
	queries  []string
	results  []*types.SearchResult
	redacted []bool
}

// fakeFederationKBRepo lists the public catalog of the same KBs.
type fakeFederationKBRepo struct {
	interfaces.KnowledgeBaseRepository
	kbs *fakeFederationKBs
}

func (f *fakeFederationKBRepo) ListPlatformPublicCatalog(context.Context, string, int, int) ([]*types.KnowledgeBase, int64, error) {
	var out []*types.KnowledgeBase
	for _, kb := range f.kbs.kbs {
		if kb.OwnerTenantID == 0 && kb.Visibility == types.KBVisibilityPublic {
			out = append(out, kb)
		}
	}
	return out, int64(len(out)), nil
}

func (f *fakeFederationKBs) GetKnowledgeBasesByIDsOnly(_ context.Context, ids []string) ([]*types.KnowledgeBase, error) {
	var out []*types.KnowledgeBase
	for _, kb := range f.kbs {
		for _, id := range ids {
			if kb.ID == id {
				out = append(out, kb)
			}
		}
	}
	return out, nil
}

func (f *fakeFederationKBs) GetKnowledgeBaseByIDOnly(_ context.Context, id string) (*types.KnowledgeBase, error) {
	for _, kb := range f.kbs {
		if kb.ID == id {
			return kb, nil
		}
	}
	return nil, stderrors.New("not found")
}

func (f *fakeFederationKBs) ResolveEmbeddingModelKeys(context.Context, []*types.KnowledgeBase) map[string]string {
	return map[string]string{}
}

func (f *fakeFederationKBs) HybridSearch(ctx context.Context, _ string, p types.SearchParams) ([]*types.SearchResult, error) {
	f.redacted = append(f.redacted, types.QueryLogRedacted(ctx))
	if len(p.KnowledgeIDs) > 0 {
		// legal expansion: one chunk per related document
		var out []*types.SearchResult
		for _, id := range p.KnowledgeIDs {
			out = append(out, &types.SearchResult{ID: "c-" + id, KnowledgeID: id, KnowledgeBaseID: "kb-nd",
				KnowledgeTitle: id, Content: "Điều 4. Mức giảm trừ", Score: 0.5})
		}
		return out, nil
	}
	f.queries = append(f.queries, p.QueryText+"|"+strings.Join(p.KnowledgeBaseIDs, ","))
	return f.results, nil
}

type fakeFederationReviews struct {
	interfaces.LegalReviewRepository
	links map[string]*types.LegalDocumentLink
}

func (f *fakeFederationReviews) ApprovedLinksForKnowledge(_ context.Context, ids []string) (map[string]*types.LegalDocumentLink, error) {
	out := map[string]*types.LegalDocumentLink{}
	for _, id := range ids {
		if l, ok := f.links[id]; ok {
			out[id] = l
		}
	}
	return out, nil
}

type fakeFederationCatalog struct {
	interfaces.LegalCatalogService
	expansions []types.LegalExpansion
}

func (f *fakeFederationCatalog) ExpandRelated(context.Context, []string) ([]types.LegalExpansion, error) {
	return f.expansions, nil
}

func publicKB(id, name string) *types.KnowledgeBase {
	kb := &types.KnowledgeBase{ID: id, Name: name, TenantID: types.PlatformTenantID, Visibility: types.KBVisibilityPublic}
	kb.IndexingStrategy.VectorEnabled, kb.IndexingStrategy.KeywordEnabled = true, true
	return kb
}

// TestFederationSearchServesLegalAnnotations: the search covers only the
// platform public KBs, keeps the query literally (an unknown abbreviation
// never turns into a clarification card), and each passage carries the KB
// name, the approved catalogue id, the superseded flag and the validity
// note; the response carries the related-documents note.
func TestFederationSearchServesLegalAnnotations(t *testing.T) {
	orgKB := publicKB("kb-org", "Kho tổ chức")
	orgKB.OwnerTenantID, orgKB.TenantID = 10003, 10003
	meta, _ := json.Marshal(types.DocumentChunkMetadata{})
	kbs := &fakeFederationKBs{kbs: []*types.KnowledgeBase{publicKB("kb-nd", "VBPL – Nghị định"), orgKB},
		results: []*types.SearchResult{{
			ID: "c-1", KnowledgeID: "k-old", KnowledgeBaseID: "kb-nd", KnowledgeTitle: "65/2013/NĐ-CP",
			Content: "Điều 3. Giảm trừ gia cảnh", Score: 0.8, ChunkIndex: 4, MatchType: types.MatchTypeKeywords,
			LegalSuperseded: true, ChunkMetadata: types.JSON(meta),
			KnowledgeCustomMetadata: "Văn bản pháp lý (đã được quản trị duyệt): Nghị định 65/2013/NĐ-CP; tình trạng: Hết hiệu lực toàn bộ.",
		}}}
	law := &types.LegalDocument{ID: "old", DocType: "Nghị định", DocumentNumber: "65/2013/NĐ-CP", Title: "Nghị định 65/2013/NĐ-CP"}
	catalog := &fakeFederationCatalog{expansions: []types.LegalExpansion{{
		// not held: only named in the note
		Anchor: law, AnchorKnowledgeID: "k-old", Related: types.LegalRelatedDocument{
			Document: &types.LegalDocument{ID: "new", DocType: "Nghị định", DocumentNumber: "12/2026/NĐ-CP",
				Title: "Nghị định 12/2026/NĐ-CP", Status: "Còn hiệu lực"},
			Depth: 1, ParentID: "old", Relation: types.LegalRelationReplaces, Incoming: true,
		},
	}, {
		// held in the searched public KB: added as a passage after the hits
		Anchor: law, AnchorKnowledgeID: "k-old", Related: types.LegalRelatedDocument{
			Document: &types.LegalDocument{ID: "tt", DocType: "Thông tư", DocumentNumber: "40/2026/TT-BTC",
				Title: "Thông tư 40/2026/TT-BTC", Status: "Còn hiệu lực"},
			Depth: 1, ParentID: "old", Relation: types.LegalRelationGuides, Incoming: true,
			Knowledge: []types.LegalKnowledgeRef{{KnowledgeID: "k-tt", KnowledgeBaseID: "kb-nd"}},
		},
	}}}
	svc := &federationService{kbRepo: &fakeFederationKBRepo{kbs: kbs}, kbService: kbs, legalCatalog: catalog,
		reviews: &fakeFederationReviews{links: map[string]*types.LegalDocumentLink{
			"k-old": {KnowledgeID: "k-old", LegalDocumentID: "old", ReviewStatus: types.LegalReviewApproved},
		}}}

	resp, err := svc.Search(context.Background(), &types.FederationSearchRequest{Query: " ATTT giảm trừ gia cảnh ", Limit: 50})
	require.NoError(t, err)
	require.Equal(t, types.FederationContractVersion, resp.ContractVersion)
	require.Equal(t, []string{"ATTT giảm trừ gia cảnh|kb-nd"}, kbs.queries, "literal query over the public KB only")
	require.Equal(t, 2, resp.Count)
	for _, redacted := range kbs.redacted {
		require.True(t, redacted, "the peer's query must be logged redacted down the retrieval stack")
	}
	exp := resp.Results[1]
	require.Equal(t, "k-tt", exp.KnowledgeID)
	require.True(t, exp.LegalExpansion)
	require.Equal(t, "quy định chi tiết, hướng dẫn Nghị định 65/2013/NĐ-CP", exp.LegalExpansionRelation)
	require.Equal(t, 2, exp.Rank)
	r := resp.Results[0]
	require.False(t, r.LegalExpansion)
	require.Empty(t, r.LegalExpansionRelation)
	require.Equal(t, "c-1", r.ID)
	require.Equal(t, 1, r.Rank)
	require.Equal(t, "VBPL – Nghị định", r.KnowledgeBaseName)
	require.Equal(t, "old", r.LegalDocumentID)
	require.True(t, r.LegalSuperseded)
	require.Equal(t, 4, r.ChunkIndex)
	require.Contains(t, r.KnowledgeCustomMetadata, "Hết hiệu lực toàn bộ")
	require.Contains(t, resp.LegalRelatedNote, "12/2026/NĐ-CP")
	require.Contains(t, resp.LegalRelatedNote, "chưa có trong kho tài liệu")

	// the JSON a province decodes keeps SearchResult flat
	raw, err := json.Marshal(r)
	require.NoError(t, err)
	var flat map[string]any
	require.NoError(t, json.Unmarshal(raw, &flat))
	for _, k := range []string{"id", "knowledge_id", "content", "legal_superseded", "legal_document_id", "knowledge_base_name", "rank"} {
		require.Contains(t, flat, k)
	}
	var back types.FederationSearchResult
	require.NoError(t, json.Unmarshal(raw, &back))
	require.Equal(t, "c-1", back.ID)

	_, err = svc.Search(context.Background(), &types.FederationSearchRequest{Query: "x", Mode: "fuzzy"})
	require.Equal(t, 400, appErrorCode(err))
	_, err = svc.Search(context.Background(), &types.FederationSearchRequest{Query: strings.Repeat("a", types.FederationSearchQueryMaxRunes+1)})
	require.Equal(t, 400, appErrorCode(err))
	_, err = svc.Search(context.Background(), &types.FederationSearchRequest{Query: "  "})
	require.Equal(t, 400, appErrorCode(err))
}

type fakeFederationKnowledge struct {
	interfaces.KnowledgeService
	rows map[string]*types.Knowledge
}

func (f *fakeFederationKnowledge) GetKnowledgeByIDOnly(_ context.Context, id string) (*types.Knowledge, error) {
	if k, ok := f.rows[id]; ok {
		return k, nil
	}
	return nil, stderrors.New("not found")
}

type fakeFederationChunks struct {
	interfaces.ChunkService
	rows map[string]*types.Chunk
}

func (f *fakeFederationChunks) GetChunkByIDOnly(_ context.Context, id string) (*types.Chunk, error) {
	if c, ok := f.rows[id]; ok {
		return c, nil
	}
	return nil, stderrors.New("not found")
}

// TestFederationReadDocumentOutsidePublicKBIsNotFound: a document (or a
// chunk of one) of an organization KB, a temporary public KB, or an unknown
// id is a 404, never a 403 that would confirm it exists.
func TestFederationReadDocumentOutsidePublicKBIsNotFound(t *testing.T) {
	orgKB := publicKB("kb-org", "Kho tổ chức")
	orgKB.OwnerTenantID, orgKB.TenantID = 10003, 10003
	tmpKB := publicKB("kb-tmp", "tạm")
	tmpKB.IsTemporary = true
	kbs := &fakeFederationKBs{kbs: []*types.KnowledgeBase{orgKB, tmpKB}}
	svc := &federationService{kbService: kbs,
		knowledgeService: &fakeFederationKnowledge{rows: map[string]*types.Knowledge{
			"k-org": {ID: "k-org", KnowledgeBaseID: "kb-org", TenantID: 10003},
			"k-tmp": {ID: "k-tmp", KnowledgeBaseID: "kb-tmp", TenantID: types.PlatformTenantID},
		}},
		chunkService: &fakeFederationChunks{rows: map[string]*types.Chunk{
			"c-org": {ID: "c-org", KnowledgeID: "k-org", KnowledgeBaseID: "kb-org"},
		}},
	}
	for _, id := range []string{"k-org", "c-org", "k-tmp", "missing", ""} {
		_, err := svc.ReadDocument(context.Background(), id, types.FederationReadParams{})
		require.Equal(t, 404, appErrorCode(err), id)
	}
}

// federationRequestRepo is the real queue repository with the public-copy
// lookup stubbed (it joins tables the test schema does not need).
type federationRequestRepo struct {
	interfaces.LegalRequestRepository
	ingested map[string]bool
}

func (r *federationRequestRepo) PublicKnowledgeByExternalIDs(_ context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		if r.ingested[id] {
			out[id] = true
		}
	}
	return out, nil
}

func TestFederationFileRequest(t *testing.T) {
	db := federationTestDB(t)
	ctx := context.Background()
	repo := repository.NewLegalRequestRepository(db)
	report := func(id, num, status string) *types.LegalStatusReport {
		return &types.LegalStatusReport{Document: &types.LegalDocument{ID: id, DocumentNumber: num,
			DocType: "Nghị định", Title: "Nghị định " + num, Status: status}}
	}
	catalog := &gateCatalog{reports: map[string][]*types.LegalStatusReport{
		"53/2022/ND-CP": {report("155366", "53/2022/NĐ-CP", "Còn hiệu lực")},
		"10/2020/ND-CP": {report("held", "10/2020/NĐ-CP", "Còn hiệu lực")},
		"65/2013/ND-CP": {report("old", "65/2013/NĐ-CP", "Hết hiệu lực toàn bộ")},
		"11/2020/ND-CP": {report("ingested", "11/2020/NĐ-CP", "Còn hiệu lực")},
	}}
	svc := &federationService{legalCatalog: catalog,
		requests: &federationRequestRepo{LegalRequestRepository: repo, ingested: map[string]bool{"ingested": true}},
		reviews:  &gateReviews{approved: map[string]bool{"held": true}}}
	hatinh := types.FederationPeer{KeyID: 42, Name: "Hà Tĩnh"}
	nghean := types.FederationPeer{KeyID: 43, Name: "Nghệ An"}

	// a catalogued document: filed with its catalogue id
	res, err := svc.FileRequest(ctx, hatinh, &types.FederationDocumentRequest{DocumentNumber: "Nghị định 53/2022/NĐ-CP", Note: "người dùng hỏi"})
	require.NoError(t, err)
	require.Equal(t, types.FederationRequestRecorded, res.Status)
	require.Len(t, res.Requests, 1)
	require.Equal(t, "155366", res.Requests[0].LegalDocumentID)
	row, err := repo.Get(ctx, res.Requests[0].ID)
	require.NoError(t, err)
	require.Equal(t, types.LegalRequestSourceCatalogue, row.Source)
	require.Equal(t, "federation:42", row.LastSessionID)
	require.Equal(t, "", row.LastUserID)
	require.Contains(t, row.LastQuery, "Hà Tĩnh")
	require.Contains(t, string(row.Detail), `"peer_name":"Hà Tĩnh"`)

	// the same peer again counts once; another peer counts
	res, err = svc.FileRequest(ctx, hatinh, &types.FederationDocumentRequest{DocumentNumber: "53/2022/NĐ-CP"})
	require.NoError(t, err)
	require.Equal(t, 1, res.Requests[0].RequestCount)
	res, err = svc.FileRequest(ctx, nghean, &types.FederationDocumentRequest{DocumentNumber: "53/2022/NĐ-CP"})
	require.NoError(t, err)
	require.Equal(t, 2, res.Requests[0].RequestCount)

	// a normative number the catalogue does not know: filed without an id
	res, err = svc.FileRequest(ctx, hatinh, &types.FederationDocumentRequest{DocumentNumber: "99/2026/NĐ-CP", Title: "Nghị định mới"})
	require.NoError(t, err)
	require.Equal(t, types.FederationRequestRecorded, res.Status)
	require.Equal(t, "", res.Requests[0].LegalDocumentID)
	row, err = repo.Get(ctx, res.Requests[0].ID)
	require.NoError(t, err)
	require.Equal(t, "Nghị định mới", row.Title)

	for _, tc := range []struct{ number, want string }{
		{"10/2020/NĐ-CP", types.FederationRequestHeld},
		{"11/2020/NĐ-CP", types.FederationRequestHeld},
		{"65/2013/NĐ-CP", types.FederationRequestExpired},
		{"45/2025/TTr-CAT", types.FederationRequestIgnored},
	} {
		res, err := svc.FileRequest(ctx, hatinh, &types.FederationDocumentRequest{DocumentNumber: tc.number})
		require.NoError(t, err, tc.number)
		require.Equal(t, tc.want, res.Status, tc.number)
		require.Empty(t, res.Requests, tc.number)
	}
	var n int64
	require.NoError(t, db.Model(&types.LegalDocumentRequest{}).Count(&n).Error)
	require.EqualValues(t, 2, n)

	_, err = svc.FileRequest(ctx, hatinh, &types.FederationDocumentRequest{DocumentNumber: "không có số"})
	require.Equal(t, 400, appErrorCode(err))
}

// federationChunkService serves chunks from the real repository.
type federationChunkService struct {
	interfaces.ChunkService
	repo interfaces.ChunkRepository
}

func (f *federationChunkService) GetRepository() interfaces.ChunkRepository { return f.repo }

func (f *federationChunkService) GetChunkByIDOnly(ctx context.Context, id string) (*types.Chunk, error) {
	return f.repo.GetChunkByIDOnly(ctx, id)
}

// TestFederationReadDocument reads a public-KB document by knowledge id
// (paged), by chunk id (with context) and by section.
func TestFederationReadDocument(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Chunk{}, &types.KnowledgeTag{}))
	ctx := context.Background()
	chunkRepo := repository.NewChunkRepository(db)
	texts := []string{
		"NGHỊ ĐỊNH 53/2022/NĐ-CP",
		"Điều 1. Phạm vi điều chỉnh\nNghị định này quy định chi tiết một số điều của Luật An ninh mạng.",
		"Điều 2. Đối tượng áp dụng\nNghị định này áp dụng đối với cơ quan, tổ chức, cá nhân.",
		"Điều 3. Giải thích từ ngữ\nTrong Nghị định này, các từ ngữ dưới đây được hiểu như sau.",
		"Điều 4. Hiệu lực thi hành\nNghị định này có hiệu lực từ ngày 01 tháng 10 năm 2022.",
	}
	var chunks []*types.Chunk
	for i, text := range texts {
		chunks = append(chunks, &types.Chunk{ID: "c-" + string(rune('a'+i)), TenantID: types.PlatformTenantID,
			KnowledgeBaseID: "kb-nd", KnowledgeID: "k-53", Content: text, ChunkIndex: i,
			ChunkType: types.ChunkTypeText, IsEnabled: true})
	}
	require.NoError(t, chunkRepo.CreateChunks(ctx, chunks))

	processed := time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC)
	kb := publicKB("kb-nd", "VBPL – Nghị định")
	svc := &federationService{
		kbService: &fakeFederationKBs{kbs: []*types.KnowledgeBase{kb}},
		knowledgeService: &fakeFederationKnowledge{rows: map[string]*types.Knowledge{
			"k-53": {ID: "k-53", KnowledgeBaseID: "kb-nd", TenantID: types.PlatformTenantID,
				Title: "Nghị định 53/2022/NĐ-CP", FileName: "53-2022-ND-CP.html", FileType: "html",
				UpdatedAt: processed.Add(-time.Hour), ProcessedAt: &processed},
		}},
		chunkService: &federationChunkService{repo: chunkRepo},
		reviews: &fakeFederationReviews{links: map[string]*types.LegalDocumentLink{
			"k-53": {KnowledgeID: "k-53", LegalDocumentID: "155366", ReviewStatus: types.LegalReviewApproved},
		}},
	}
	chunkIDs := func(resp *types.FederationDocumentResponse) []string {
		rows, _ := resp.Data["chunks"].([]map[string]interface{})
		var ids []string
		for _, r := range rows {
			id, _ := r["chunk_id"].(string)
			if id == "" {
				id, _ = r["id"].(string)
			}
			ids = append(ids, id)
		}
		return ids
	}

	// by knowledge id, one page
	resp, err := svc.ReadDocument(ctx, "k-53", types.FederationReadParams{Offset: 1, Limit: 2})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Error)
	require.Equal(t, types.FederationContractVersion, resp.ContractVersion)
	require.Equal(t, "read_document", resp.Tool)
	require.Equal(t, types.FederationDocumentSummary{
		KnowledgeID: "k-53", KnowledgeBaseID: "kb-nd", KnowledgeBaseName: "VBPL – Nghị định",
		Title: "Nghị định 53/2022/NĐ-CP", FileName: "53-2022-ND-CP.html", FileType: "html",
		LegalDocumentID: "155366", UpdatedAt: processed,
	}, resp.Document)
	require.Equal(t, []string{"c-b", "c-c"}, chunkIDs(resp))
	require.EqualValues(t, 3, resp.Data["next_offset"])
	require.EqualValues(t, 5, resp.Data["total_chunks"])

	// by chunk id, with a neighbour on each side
	resp, err = svc.ReadDocument(ctx, "c-c", types.FederationReadParams{Context: 1})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Error)
	require.Equal(t, "k-53", resp.Document.KnowledgeID)
	require.Equal(t, []string{"c-b", "c-c", "c-d"}, chunkIDs(resp))

	// a query inside the document
	resp, err = svc.ReadDocument(ctx, "k-53", types.FederationReadParams{Query: "hiệu lực thi hành"})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Error)
	require.Contains(t, chunkIDs(resp), "c-e")

	// a section: these chunks carry no legal metadata, so the lookup
	// matches the Điều heading in the body text
	resp, err = svc.ReadDocument(ctx, "k-53", types.FederationReadParams{Section: "Điều 3"})
	require.NoError(t, err)
	require.Equal(t, "search_document_section", resp.Tool)
	require.True(t, resp.Success, resp.Error)
	require.Equal(t, []string{"c-d"}, chunkIDs(resp))
}
