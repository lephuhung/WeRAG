package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/models/rerank"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
)

// federationPublicKBPage is the page size used to list the platform public
// knowledge bases (a handful in practice).
const federationPublicKBPage = 100

// federationService serves the central side of the federation API
// (docs/plans/2026-11-09-multi-server-federation-plan.md §3). Search and
// read run the agent tools themselves, wired as the agent service wires
// them (legal catalogue expansion, current wording), so a province gets the
// same passages the central assistant would read.
type federationService struct {
	db               *gorm.DB
	cfg              *config.Config
	kbRepo           interfaces.KnowledgeBaseRepository
	kbService        interfaces.KnowledgeBaseService
	knowledgeService interfaces.KnowledgeService
	chunkService     interfaces.ChunkService
	modelService     interfaces.ModelService
	legalCatalog     interfaces.LegalCatalogService
	reviews          interfaces.LegalReviewRepository
	requests         interfaces.LegalRequestRepository
	repo             interfaces.FederationRepository
	settings         interfaces.SystemSettingService
}

// NewFederationService creates the federation service.
func NewFederationService(
	db *gorm.DB,
	cfg *config.Config,
	kbRepo interfaces.KnowledgeBaseRepository,
	kbService interfaces.KnowledgeBaseService,
	knowledgeService interfaces.KnowledgeService,
	chunkService interfaces.ChunkService,
	modelService interfaces.ModelService,
	legalCatalog interfaces.LegalCatalogService,
	reviews interfaces.LegalReviewRepository,
	requests interfaces.LegalRequestRepository,
	repo interfaces.FederationRepository,
	settings interfaces.SystemSettingService,
) interfaces.FederationService {
	return &federationService{
		db: db, cfg: cfg, kbRepo: kbRepo, kbService: kbService, knowledgeService: knowledgeService,
		chunkService: chunkService, modelService: modelService, legalCatalog: legalCatalog,
		reviews: reviews, requests: requests, repo: repo, settings: settings,
	}
}

// RateLimitPerMinute reads the per-peer budget live.
func (s *federationService) RateLimitPerMinute(ctx context.Context) int {
	if s.settings == nil {
		return types.FederationRateLimitDefault
	}
	n := s.settings.GetInt(ctx, types.FederationRateLimitSetting, "", types.FederationRateLimitDefault)
	if n < 0 {
		return 0
	}
	return int(n)
}

// publicKnowledgeBases lists the platform public knowledge bases (owner 0,
// visibility public) — the only data a peer may search or read.
func (s *federationService) publicKnowledgeBases(ctx context.Context) ([]*types.KnowledgeBase, error) {
	var out []*types.KnowledgeBase
	for offset := 0; ; offset += federationPublicKBPage {
		page, total, err := s.kbRepo.ListPlatformPublicCatalog(ctx, "", federationPublicKBPage, offset)
		if err != nil {
			return nil, err
		}
		for _, kb := range page {
			if access.IsPlatformPublicKB(kb) {
				out = append(out, kb)
			}
		}
		if len(page) < federationPublicKBPage || int64(offset+len(page)) >= total {
			return out, nil
		}
	}
}

// rerankModel resolves the model the central passages are ranked with:
// the system setting, else the first rerank model of the platform
// organization. nil (retrieval order) when none can be built.
func (s *federationService) rerankModel(ctx context.Context) rerank.Reranker {
	if s.modelService == nil {
		return nil
	}
	modelID := ""
	if s.settings != nil {
		modelID = strings.TrimSpace(s.settings.GetString(ctx, types.FederationRerankModelSetting, "", ""))
	}
	if modelID == "" {
		models, err := s.modelService.ListModels(ctx)
		if err != nil {
			logger.Warnf(ctx, "[Federation] listing models for rerank: %v", err)
			return nil
		}
		for _, m := range models {
			if m != nil && m.Type == types.ModelTypeRerank {
				modelID = m.ID
				break
			}
		}
	}
	if modelID == "" {
		logger.Warnf(ctx, "[Federation] no rerank model configured; passages keep the retrieval order")
		return nil
	}
	reranker, err := s.modelService.GetRerankModel(ctx, modelID)
	if err != nil {
		logger.Warnf(ctx, "[Federation] rerank model %s unavailable: %v", modelID, err)
		return nil
	}
	return reranker
}

func federationSearchTargets(kbs []*types.KnowledgeBase) (types.SearchTargets, []string) {
	targets := make(types.SearchTargets, 0, len(kbs))
	ids := make([]string, 0, len(kbs))
	for _, kb := range kbs {
		targets = append(targets, &types.SearchTarget{
			Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: kb.ID, TenantID: kb.TenantID,
		})
		ids = append(ids, kb.ID)
	}
	return targets, ids
}

// Search runs search_knowledge over the platform public knowledge bases.
func (s *federationService) Search(
	ctx context.Context, req *types.FederationSearchRequest,
) (*types.FederationSearchResponse, error) {
	if req == nil || strings.TrimSpace(req.Query) == "" {
		return nil, errors.NewBadRequestError("query là bắt buộc")
	}
	query := strings.TrimSpace(req.Query)
	if utf8.RuneCountInString(query) > types.FederationSearchQueryMaxRunes {
		return nil, errors.NewBadRequestError(fmt.Sprintf("query dài quá %d ký tự", types.FederationSearchQueryMaxRunes))
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "":
		mode = tools.SearchModeHybrid
	case tools.SearchModeHybrid, tools.SearchModeSemantic, tools.SearchModeKeyword:
	default:
		return nil, errors.NewBadRequestError("mode phải là hybrid, semantic hoặc keyword")
	}
	limit := req.Limit
	if limit <= 0 || limit > types.FederationSearchMaxLimit {
		limit = types.FederationSearchMaxLimit
	}
	resp := &types.FederationSearchResponse{
		ContractVersion: types.FederationContractVersion,
		Query:           query, RequestedMode: mode, Mode: mode,
		Results: []types.FederationSearchResult{},
	}

	kbs, err := s.publicKnowledgeBases(ctx)
	if err != nil {
		return nil, errors.NewInternalServerError("không đọc được danh sách kho công khai").WithDetails(err.Error())
	}
	kbName := make(map[string]string, len(kbs))
	searchable := kbs[:0:0]
	for _, kb := range kbs {
		kbName[kb.ID] = kb.Name
		if kb.IsVectorEnabled() || kb.IsKeywordEnabled() {
			searchable = append(searchable, kb)
		}
	}
	if len(searchable) == 0 {
		return resp, nil
	}
	targets, kbIDs := federationSearchTargets(searchable)

	// No WithUpstream: a server answering a peer never fans out to its own
	// upstream (no loops between servers); WithResolvedQuery also disables
	// it inside the tool (SearchKnowledgeTool.upstreamAsked).
	tool := tools.NewSearchKnowledgeTool(
		s.kbService, s.knowledgeService, s.chunkService, targets, s.rerankModel(ctx), s.cfg,
	).WithLegalCatalog(s.legalCatalog).
		WithCurrentWording(newLegalWordingFunc(s.db, s.settings, kbIDs)).
		WithResolvedQuery()
	args, _ := json.Marshal(map[string]any{"query": query, "mode": mode, "limit": limit})
	res, hits, execErr := tool.SearchResults(ctx, args)
	if res == nil || !res.Success {
		msg := ""
		if res != nil {
			msg = res.Error
		}
		// the tool's error carries no query text, but keep it out of the
		// response and info logs anyway: logged here, generic to the peer
		logger.Warnf(ctx, "[Federation] search failed: %s %v", msg, execErr)
		return nil, errors.NewInternalServerError("tìm kiếm thất bại")
	}

	if m, ok := res.Data["mode"].(string); ok && m != "" {
		resp.Mode = m
	}
	if note, ok := res.Data["legal_related_note"].(string); ok {
		resp.LegalRelatedNote = note
	}
	if n, ok := res.Data["rerank_rejected"].(int); ok {
		resp.RerankRejected = n
	}
	rows, _ := res.Data["results"].([]map[string]interface{})
	if len(rows) != len(hits) {
		// formatOutput writes one row per result; a mismatch means the
		// tool changed shape — serve the results without the row extras.
		logger.Warnf(ctx, "[Federation] search returned %d results but %d rows", len(hits), len(rows))
		rows = nil
	}

	knowledgeIDs := make([]string, 0, len(hits))
	for _, h := range hits {
		if h.Result != nil && h.Result.KnowledgeID != "" {
			knowledgeIDs = append(knowledgeIDs, h.Result.KnowledgeID)
		}
	}
	links := s.approvedLinks(ctx, knowledgeIDs)

	for i, h := range hits {
		r := h.Result
		if r == nil {
			continue
		}
		item := types.FederationSearchResult{
			SearchResult:           r,
			Rank:                   i + 1,
			KnowledgeBaseName:      kbName[r.KnowledgeBaseID],
			LegalExpansion:         h.LegalExpansion,
			LegalExpansionRelation: h.LegalExpansionRelation,
		}
		if l := links[r.KnowledgeID]; l != nil {
			item.LegalDocumentID = l.LegalDocumentID
		}
		if rows != nil {
			row := rows[i]
			item.ModelContent, _ = row["model_content"].(string)
			item.LegalCite, _ = row["legal_cite"].(string)
			item.SourceURL, _ = row["source_url"].(string)
			item.QueryType, _ = row["query_type"].(string)
		}
		resp.Results = append(resp.Results, item)
	}
	resp.Count = len(resp.Results)
	return resp, nil
}

// approvedLinks returns the approved legal links of the knowledge, best
// effort (a failure only drops legal_document_id).
func (s *federationService) approvedLinks(
	ctx context.Context, knowledgeIDs []string,
) map[string]*types.LegalDocumentLink {
	if s.reviews == nil || len(knowledgeIDs) == 0 {
		return nil
	}
	links, err := s.reviews.ApprovedLinksForKnowledge(ctx, knowledgeIDs)
	if err != nil {
		logger.Warnf(ctx, "[Federation] legal links of %d knowledge: %v", len(knowledgeIDs), err)
		return nil
	}
	return links
}

// publicKnowledge resolves id (a knowledge id, or a chunk id) to a live
// knowledge of a platform public KB; anything else is not found, so a peer
// cannot even learn that a private document exists.
func (s *federationService) publicKnowledge(
	ctx context.Context, id string,
) (*types.Knowledge, *types.KnowledgeBase, error) {
	notFound := errors.NewNotFoundError("không tìm thấy văn bản")
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil, notFound
	}
	k, err := s.knowledgeService.GetKnowledgeByIDOnly(ctx, id)
	if err != nil || k == nil {
		if s.chunkService == nil {
			return nil, nil, notFound
		}
		chunk, cerr := s.chunkService.GetChunkByIDOnly(ctx, id)
		if cerr != nil || chunk == nil || chunk.KnowledgeID == "" {
			return nil, nil, notFound
		}
		k, err = s.knowledgeService.GetKnowledgeByIDOnly(ctx, chunk.KnowledgeID)
		if err != nil || k == nil || chunk.KnowledgeBaseID != k.KnowledgeBaseID {
			return nil, nil, notFound
		}
	}
	kb, err := s.kbService.GetKnowledgeBaseByIDOnly(ctx, k.KnowledgeBaseID)
	if err != nil || kb == nil || !access.IsPlatformPublicKB(kb) || kb.IsTemporary || kb.TenantID != k.TenantID {
		return nil, nil, notFound
	}
	return k, kb, nil
}

// ReadDocument wraps read_document (or search_document_section) for a
// document of a platform public KB.
func (s *federationService) ReadDocument(
	ctx context.Context, id string, params types.FederationReadParams,
) (*types.FederationDocumentResponse, error) {
	k, kb, err := s.publicKnowledge(ctx, id)
	if err != nil {
		return nil, err
	}
	targets, kbIDs := federationSearchTargets([]*types.KnowledgeBase{kb})
	wording := newLegalWordingFunc(s.db, s.settings, kbIDs)

	resp := &types.FederationDocumentResponse{
		ContractVersion: types.FederationContractVersion,
		Document: types.FederationDocumentSummary{
			KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, KnowledgeBaseName: kb.Name,
			Title: strings.TrimSpace(k.Title), FileName: k.FileName, FileType: k.FileType,
			UpdatedAt: k.UpdatedAt,
		},
	}
	if k.ProcessedAt != nil && k.ProcessedAt.After(resp.Document.UpdatedAt) {
		resp.Document.UpdatedAt = *k.ProcessedAt
	}
	if l := s.approvedLinks(ctx, []string{k.ID})[k.ID]; l != nil {
		resp.Document.LegalDocumentID = l.LegalDocumentID
	}

	var res *types.ToolResult
	if section := strings.TrimSpace(params.Section); section != "" {
		resp.Tool = tools.ToolSearchDocumentSection
		tool := tools.NewSearchDocumentSectionTool(s.knowledgeService, s.chunkService, targets).
			WithCurrentWording(wording)
		args, _ := json.Marshal(map[string]any{"section": section, "knowledge_id": k.ID})
		res, _ = tool.Execute(ctx, args)
	} else {
		resp.Tool = tools.ToolReadDocument
		tool := tools.NewReadDocumentTool(s.knowledgeService, s.chunkService, targets).
			WithCurrentWording(wording)
		callArgs := map[string]any{"id": strings.TrimSpace(id)}
		if params.Offset > 0 {
			callArgs["offset"] = params.Offset
		}
		if params.Limit > 0 {
			callArgs["limit"] = params.Limit
		}
		if q := strings.TrimSpace(params.Query); q != "" {
			callArgs["query"] = q
		}
		if params.Context > 0 {
			callArgs["context"] = params.Context
		}
		args, _ := json.Marshal(callArgs)
		res, _ = tool.Execute(ctx, args)
	}
	if res == nil {
		return nil, errors.NewInternalServerError("đọc văn bản thất bại")
	}
	resp.Success, resp.Error, resp.Output, resp.Data = res.Success, res.Error, res.Output, res.Data
	return resp, nil
}

// clampCatalogueLimit applies the default and cap of a snapshot page.
func clampCatalogueLimit(limit int) int {
	if limit <= 0 {
		return types.FederationCatalogueDefaultLimit
	}
	if limit > types.FederationCatalogueMaxLimit {
		return types.FederationCatalogueMaxLimit
	}
	return limit
}

func (s *federationService) CatalogueDocuments(
	ctx context.Context, after string, limit int,
) (*types.FederationDocumentsPage, error) {
	limit = clampCatalogueLimit(limit)
	rows, err := s.repo.ListDocuments(ctx, after, limit)
	if err != nil {
		return nil, errors.NewInternalServerError("không đọc được danh mục").WithDetails(err.Error())
	}
	page := &types.FederationDocumentsPage{
		ContractVersion: types.FederationContractVersion,
		Items:           make([]types.FederationLegalDocument, 0, len(rows)),
	}
	for _, d := range rows {
		page.Items = append(page.Items, types.NewFederationLegalDocument(d))
	}
	page.Count = len(page.Items)
	if len(rows) == limit {
		page.NextAfter = rows[len(rows)-1].ID
	}
	return page, nil
}

func (s *federationService) CatalogueRelations(
	ctx context.Context, after string, limit int,
) (*types.FederationRelationsPage, error) {
	limit = clampCatalogueLimit(limit)
	cursor, err := types.ParseFederationRelationCursor(after)
	if err != nil {
		return nil, errors.NewBadRequestError("after không hợp lệ")
	}
	rows, err := s.repo.ListRelations(ctx, cursor, limit)
	if err != nil {
		return nil, errors.NewInternalServerError("không đọc được quan hệ văn bản").WithDetails(err.Error())
	}
	page := &types.FederationRelationsPage{
		ContractVersion: types.FederationContractVersion,
		Items:           make([]types.FederationLegalRelation, 0, len(rows)),
	}
	for _, r := range rows {
		page.Items = append(page.Items, types.FederationLegalRelation{
			FromID: r.FromID, ToID: r.ToID, Relation: r.Relation, SourceLabel: r.SourceLabel,
		})
	}
	page.Count = len(page.Items)
	if len(rows) == limit {
		last := rows[len(rows)-1]
		page.NextAfter = types.FederationRelationCursor{
			FromID: last.FromID, ToID: last.ToID, Relation: string(last.Relation),
		}.Encode()
	}
	return page, nil
}

func (s *federationService) CatalogueHoldings(
	ctx context.Context, after string, limit int,
) (*types.FederationHoldingsPage, error) {
	limit = clampCatalogueLimit(limit)
	rows, err := s.repo.ListHoldings(ctx, after, limit)
	if err != nil {
		return nil, errors.NewInternalServerError("không đọc được danh sách văn bản có toàn văn").WithDetails(err.Error())
	}
	if rows == nil {
		rows = []types.FederationHolding{}
	}
	page := &types.FederationHoldingsPage{
		ContractVersion: types.FederationContractVersion, Items: rows, Count: len(rows),
	}
	if len(rows) == limit {
		page.NextAfter = rows[len(rows)-1].KnowledgeID
	}
	return page, nil
}

func (s *federationService) Health(ctx context.Context) (*types.FederationHealth, error) {
	counts, err := s.repo.Counts(ctx)
	if err != nil {
		return nil, errors.NewInternalServerError("không đếm được danh mục").WithDetails(err.Error())
	}
	return &types.FederationHealth{
		ContractVersion:    types.FederationContractVersion,
		Documents:          counts.Documents,
		Relations:          counts.Relations,
		Holdings:           counts.Holdings,
		CatalogueUpdatedAt: counts.CatalogueUpdatedAt,
		ServerTime:         time.Now(),
	}, nil
}

// federationRequestLookup caps the catalogue rows one reported number
// is matched to (as the chat gate).
const federationRequestLookup = legalRequestGateLookup

// FileRequest files a peer's missing central document into the legal
// document request queue, deciding like the chat gate
// (legalMissingDocumentGate): a held document is not filed, a fully
// expired one neither, a number the catalogue does not know only when it is
// a normative one. The peer stands where a chat stores its session
// (last_session_id "federation:<key id>", so one peer counts once per open
// request) and is named in last_query and, on a new row, in detail.
func (s *federationService) FileRequest(
	ctx context.Context, peer types.FederationPeer, req *types.FederationDocumentRequest,
) (*types.FederationDocumentRequestResult, error) {
	if s.requests == nil || s.legalCatalog == nil {
		return nil, errors.NewServiceUnavailableError("hàng yêu cầu bổ sung văn bản chưa sẵn sàng")
	}
	if req == nil {
		return nil, errors.NewBadRequestError("document_number là bắt buộc")
	}
	number, _, _ := vietnamese_legal.FindDocumentNumberIndex(norm.NFC.String(strings.TrimSpace(req.DocumentNumber)))
	key := vietnamese_legal.CatalogNumberKey(number)
	if number == "" || key == "" {
		return nil, errors.NewBadRequestError("document_number không phải số hiệu văn bản")
	}
	out := &types.FederationDocumentRequestResult{ContractVersion: types.FederationContractVersion, NumberKey: key}

	reports, err := s.legalCatalog.Lookup(ctx, number, "", federationRequestLookup)
	if err != nil {
		return nil, errors.NewInternalServerError("không tra được danh mục").WithDetails(err.Error())
	}
	reports = legalDropExpiredBesideLive(legalExactReports(reports, key, ""))

	title := capRunes(strings.TrimSpace(req.Title), types.FederationRequestNoteMaxRunes)
	note := capRunes(strings.TrimSpace(req.Note), types.FederationRequestNoteMaxRunes)
	detail, _ := json.Marshal(map[string]any{types.FederationRequestDetailOrigin: map[string]any{
		"peer_key_id": peer.KeyID, "peer_name": peer.Name, "title": title, "note": note,
	}})
	query := "Máy chủ cấp dưới \"" + peer.Name + "\" báo thiếu văn bản " + number
	if title != "" {
		query += ": " + title
	}
	if note != "" {
		query += " (" + note + ")"
	}
	base := types.LegalDocumentRequest{
		NumberKey: key, DocumentNumber: number,
		LastSessionID: types.FederationRequestPeerPrefix + strconv.FormatUint(peer.KeyID, 10),
		LastQuery:     query, Detail: types.JSON(detail),
	}

	if len(reports) == 0 {
		if !vietnamese_legal.IsNormativeDocumentNumber(number) {
			out.Status = types.FederationRequestIgnored
			return out, nil
		}
		base.Title = title
		row, err := s.requests.Record(ctx, &base)
		if err != nil {
			return nil, errors.NewInternalServerError("không ghi được yêu cầu").WithDetails(err.Error())
		}
		out.Requests = append(out.Requests, federationRequestRow(row))
		out.Status = federationRequestStatus(out.Requests)
		return out, nil
	}

	ids := make([]string, 0, len(reports))
	for _, r := range reports {
		ids = append(ids, r.Document.ID)
	}
	if s.reviews != nil {
		approved, err := s.reviews.ApprovedDocumentIDs(ctx, ids)
		if err != nil {
			return nil, errors.NewInternalServerError("không tra được văn bản đã có").WithDetails(err.Error())
		}
		if len(approved) > 0 {
			out.Status = types.FederationRequestHeld
			return out, nil
		}
	}
	ingested, err := s.requests.PublicKnowledgeByExternalIDs(ctx, ids)
	if err != nil {
		return nil, errors.NewInternalServerError("không tra được văn bản đã có").WithDetails(err.Error())
	}
	if len(ingested) > 0 {
		out.Status = types.FederationRequestHeld
		return out, nil
	}
	if legalAllExpired(reports) {
		out.Status = types.FederationRequestExpired
		return out, nil
	}
	for _, r := range reports {
		d := r.Document
		item := base
		item.LegalDocumentID, item.Source = d.ID, types.LegalRequestSourceCatalogue
		item.Title, item.DocType = d.Title, d.DocType
		if n := strings.TrimSpace(d.DocumentNumber); n != "" {
			item.DocumentNumber = n
		}
		row, err := s.requests.Record(ctx, &item)
		if err != nil {
			return nil, errors.NewInternalServerError("không ghi được yêu cầu").WithDetails(err.Error())
		}
		out.Requests = append(out.Requests, federationRequestRow(row))
	}
	out.Status = federationRequestStatus(out.Requests)
	return out, nil
}

func federationRequestRow(row *types.LegalDocumentRequest) types.FederationRequestRow {
	return types.FederationRequestRow{
		ID: row.ID, LegalDocumentID: row.LegalDocumentID, Status: row.Status, RequestCount: row.RequestCount,
	}
}

// federationRequestStatus is rejected when a SuperAdmin turned down every
// row, recorded otherwise.
func federationRequestStatus(rows []types.FederationRequestRow) string {
	for _, r := range rows {
		if r.Status != types.LegalRequestRejected {
			return types.FederationRequestRecorded
		}
	}
	if len(rows) == 0 {
		return types.FederationRequestRecorded
	}
	return types.FederationRequestRejected
}
