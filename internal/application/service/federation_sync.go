package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Tencent/WeKnora/internal/common/redislock"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	// federationSyncLockKey makes one replica run a sync at a time.
	federationSyncLockKey = "federation:catalogue_sync:lock"
	federationSyncLease   = 15 * time.Minute
	federationSyncRenew   = time.Minute
	// federationSyncRunTimeout bounds one run (download + apply).
	federationSyncRunTimeout = 30 * time.Minute
	// federationSyncPageLimit is the snapshot page size (the contract max).
	federationSyncPageLimit = types.FederationCatalogueMaxLimit
	// federationSyncMaxPages guards a cursor that never ends.
	federationSyncMaxPages = 10000
	// federationSyncShrinkRatio: a snapshot with fewer documents than this
	// share of the stored upstream documents is refused unless forced.
	federationSyncShrinkRatio = 0.5
	// federationSyncTick is how often the scheduler looks at the clock; the
	// first look (the after-boot run) comes one tick after start.
	federationSyncTick = time.Minute
	// federationSyncCatchUp: a nightly slot missed (server down) is still
	// run within this long after its time, else it waits for the next night.
	federationSyncCatchUp = 6 * time.Hour
	// federationSyncRetryAfter spaces scheduled attempts: after a scheduled
	// run (whatever its outcome) the scheduler waits this long from its
	// start, measured on the persisted state so every replica agrees.
	federationSyncRetryAfter = 30 * time.Minute
	federationSyncActor      = "federation-sync"
)

// syncSettings is the part of the settings service the sync reads.
type syncSettings interface {
	GetString(ctx context.Context, key string, envName string, def string) string
}

type federationSyncService struct {
	upstream interfaces.FederationUpstream
	catalog  interfaces.LegalCatalogRepository
	requests interfaces.LegalRequestRepository
	store    interfaces.SystemSettingRepository
	settings syncSettings
	rdb      redis.UniversalClient

	now       func() time.Time
	loc       *time.Location
	pageLimit int
	tick      time.Duration

	running      atomic.Bool
	mu           sync.Mutex
	runningSince *time.Time
	wg           sync.WaitGroup
}

// NewFederationSyncService creates the catalogue sync. rdb may be nil (one
// replica: an in-process flag serialises runs).
func NewFederationSyncService(
	upstream interfaces.FederationUpstream, catalog interfaces.LegalCatalogRepository,
	requests interfaces.LegalRequestRepository, store interfaces.SystemSettingRepository,
	settings interfaces.SystemSettingService, rdb *redis.Client,
) interfaces.FederationSyncService {
	s := &federationSyncService{upstream: upstream, catalog: catalog, requests: requests, store: store,
		settings: settings, now: time.Now, loc: types.UsageLocation(),
		pageLimit: federationSyncPageLimit, tick: federationSyncTick}
	if rdb != nil {
		s.rdb = rdb
	}
	return s
}

// lock takes the run lock; ok false when another run holds it.
func (s *federationSyncService) lock(ctx context.Context) (release func(), ok bool) {
	if !s.running.CompareAndSwap(false, true) {
		return nil, false
	}
	now := s.now()
	s.mu.Lock()
	s.runningSince = &now
	s.mu.Unlock()
	local := func() {
		s.mu.Lock()
		s.runningSince = nil
		s.mu.Unlock()
		s.running.Store(false)
	}
	if s.rdb == nil {
		return local, true
	}
	token, err := redislock.NewToken()
	if err == nil {
		var got bool
		got, err = redislock.TryAcquire(ctx, s.rdb, federationSyncLockKey, token, federationSyncLease)
		if err == nil && !got {
			local()
			return nil, false
		}
	}
	if err != nil {
		// Redis down: run anyway; the snapshot apply serialises itself in
		// Postgres (advisory lock), so a double run only costs time.
		logger.Warnf(ctx, "[FederationSync] sync lock unavailable, running without it: %v", err)
		return local, true
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(federationSyncRenew)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if ok, err := redislock.Renew(context.Background(), s.rdb, federationSyncLockKey, token, federationSyncLease); err != nil || !ok {
					logger.Warnf(context.Background(), "[FederationSync] lost the sync lock (renewed=%v): %v", ok, err)
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if _, err := redislock.Release(rctx, s.rdb, federationSyncLockKey, token); err != nil {
			logger.Warnf(rctx, "[FederationSync] releasing the sync lock: %v", err)
		}
		cancel()
		local()
	}, true
}

func (s *federationSyncService) Run(ctx context.Context, trigger string, force bool) (*types.FederationSyncRun, error) {
	if !s.upstream.Enabled(ctx) {
		return skippedRun(trigger, force, s.now()), nil
	}
	release, ok := s.lock(ctx)
	if !ok {
		return nil, types.ErrFederationSyncRunning
	}
	defer release()
	return s.runLocked(ctx, trigger, force, nil), nil
}

func skippedRun(trigger string, force bool, now time.Time) *types.FederationSyncRun {
	return &types.FederationSyncRun{Trigger: trigger, Force: force, StartedAt: now, FinishedAt: &now,
		Outcome: types.FederationSyncSkipped,
		Error:   "chưa cấu hình máy chủ cấp trên (federation.upstream_url và federation.upstream_key)"}
}

func (s *federationSyncService) Start(ctx context.Context, force bool) (*types.FederationSyncState, error) {
	if !s.upstream.Enabled(ctx) {
		return nil, types.ErrFederationUpstreamDisabled
	}
	release, ok := s.lock(ctx)
	if !ok {
		return nil, types.ErrFederationSyncRunning
	}
	bg := context.WithoutCancel(ctx)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer release()
		s.runLocked(bg, types.FederationSyncTriggerManual, force, nil)
	}()
	return s.State(ctx)
}

func (s *federationSyncService) State(ctx context.Context) (*types.FederationSyncState, error) {
	st, err := s.loadState(ctx)
	if err != nil {
		return nil, err
	}
	if s.running.Load() {
		st.Running = true
		s.mu.Lock()
		st.RunningSince = copyTimePtr(s.runningSince)
		s.mu.Unlock()
	} else if s.rdb != nil {
		if n, err := s.rdb.Exists(ctx, federationSyncLockKey).Result(); err == nil && n > 0 {
			st.Running = true
		}
	}
	return st, nil
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

func (s *federationSyncService) loadState(ctx context.Context) (*types.FederationSyncState, error) {
	st := &types.FederationSyncState{}
	row, err := s.store.Get(ctx, types.FederationSyncStateKey)
	if err != nil {
		return nil, err
	}
	if row != nil && len(row.Value) > 0 {
		if err := json.Unmarshal(row.Value, st); err != nil {
			logger.Warnf(ctx, "[FederationSync] stored sync state unreadable, starting over: %v", err)
			st = &types.FederationSyncState{}
		}
	}
	st.Running, st.RunningSince = false, nil
	return st, nil
}

// saveRun persists a finished run (only the lock holder writes).
func (s *federationSyncService) saveRun(ctx context.Context, run *types.FederationSyncRun, slot *time.Time) {
	st, err := s.loadState(ctx)
	if err != nil {
		logger.Warnf(ctx, "[FederationSync] reading sync state: %v", err)
		st = &types.FederationSyncState{}
	}
	st.LastRun = run
	if run.Outcome == types.FederationSyncSucceeded {
		st.LastSuccess = run
	}
	// a nightly slot is done once its run succeeded, or ended in a way a
	// retry cannot change (refused by the shrink guard: a human decides;
	// skipped: no upstream). A failed run leaves it open for a retry.
	if slot != nil && run.Outcome != types.FederationSyncFailed {
		st.LastNightlySlot = slot
	}
	raw, err := json.Marshal(st)
	if err != nil {
		logger.Warnf(ctx, "[FederationSync] encoding sync state: %v", err)
		return
	}
	if err := s.store.Upsert(ctx, &types.SystemSetting{
		Key: types.FederationSyncStateKey, Value: types.JSON(raw), ValueType: "json", Category: "federation",
		Description:    "Trạng thái nội bộ của đồng bộ danh mục từ máy chủ cấp trên (máy chủ tự ghi, không chỉnh tay).",
		LastModifiedBy: federationSyncActor,
	}); err != nil {
		logger.Warnf(ctx, "[FederationSync] saving sync state: %v", err)
	}
}

// federationSnapshot is one complete download.
type federationSnapshot struct {
	docs     []types.FederationLegalDocument
	rels     []types.FederationLegalRelation
	holdings []types.FederationHolding
}

// runLocked runs one sync; the caller holds the lock. slot is the nightly
// slot the run stands for (nil for others).
func (s *federationSyncService) runLocked(ctx context.Context, trigger string, force bool,
	slot *time.Time) *types.FederationSyncRun {
	ctx, cancel := context.WithTimeout(ctx, federationSyncRunTimeout)
	defer cancel()
	run := &types.FederationSyncRun{Trigger: trigger, Force: force, StartedAt: s.now()}
	if !s.upstream.Enabled(ctx) {
		return skippedRun(trigger, force, run.StartedAt)
	}
	logger.Infof(ctx, "[FederationSync] catalogue sync started (trigger=%s force=%v)", trigger, force)
	err := s.sync(federation.WithBreakerBypass(ctx), run)
	finished := s.now()
	run.FinishedAt = &finished
	if err != nil {
		if run.Outcome == "" {
			run.Outcome = types.FederationSyncFailed
		}
		run.Error = err.Error()
		var fe *types.FederationUpstreamError
		if errors.As(err, &fe) {
			run.ErrorKind = fe.Kind
		}
		logger.Warnf(ctx, "[FederationSync] catalogue sync %s: %v", run.Outcome, err)
	} else {
		run.Outcome = types.FederationSyncSucceeded
		logger.Infof(ctx, "[FederationSync] catalogue sync done in %s: %d documents, %d relations, %d holdings",
			finished.Sub(run.StartedAt).Round(time.Second), run.Downloaded.Documents, run.Downloaded.Relations,
			run.Downloaded.Holdings)
	}
	s.saveRun(context.WithoutCancel(ctx), run, slot)
	return run
}

func (s *federationSyncService) sync(ctx context.Context, run *types.FederationSyncRun) error {
	var snap *federationSnapshot
	for attempt := 1; attempt <= 2; attempt++ {
		run.Attempts = attempt
		got, consistent, err := s.download(ctx, run)
		if err != nil {
			return err
		}
		if consistent {
			snap = got
			break
		}
		logger.Warnf(ctx, "[FederationSync] snapshot counts moved during download (attempt %d)", attempt)
	}
	if snap == nil {
		return fmt.Errorf("số dòng bản chụp không khớp với số máy chủ cấp trên báo trước và sau khi tải " +
			"(máy chủ cấp trên có thể đang nhập danh mục); không áp dụng, thử lại sau")
	}
	counts, err := s.catalog.CountByOrigin(ctx)
	if err != nil {
		return fmt.Errorf("đếm danh mục hiện có: %w", err)
	}
	if !run.Force && counts.UpstreamDocuments > 0 &&
		float64(len(snap.docs)) < federationSyncShrinkRatio*float64(counts.UpstreamDocuments) {
		run.Outcome = types.FederationSyncRefused
		return fmt.Errorf("bản chụp chỉ có %d văn bản, chưa bằng một nửa %d văn bản cấp trên đang lưu; "+
			"không áp dụng (chạy lại với force nếu danh mục cấp trên thật sự thu nhỏ)",
			len(snap.docs), counts.UpstreamDocuments)
	}
	docs, rels, holdings := convertFederationSnapshot(snap)
	stats, err := s.catalog.ApplyUpstreamSnapshot(ctx, docs, rels, holdings)
	if err != nil {
		return fmt.Errorf("ghi danh mục: %w", err)
	}
	run.Stats = stats
	run.RequestsClosed = s.closeHeldRequests(ctx, holdings)
	return nil
}

// download reads the three snapshots between two health readings.
// consistent reports that the row counts equal both readings.
func (s *federationSyncService) download(ctx context.Context, run *types.FederationSyncRun) (
	*federationSnapshot, bool, error) {
	h1, err := s.upstream.Health(ctx)
	if err != nil {
		return nil, false, err
	}
	run.Upstream = &types.FederationSyncUpstream{ContractVersion: h1.ContractVersion, ServerVersion: h1.ServerVersion,
		ServerCommit: h1.ServerCommit, CatalogueUpdatedAt: h1.CatalogueUpdatedAt,
		Counts: types.FederationSyncCounts{Documents: h1.Documents, Relations: h1.Relations, Holdings: h1.Holdings}}
	snap := &federationSnapshot{}
	if snap.docs, err = fetchAllPages(ctx, "documents", func(after string) ([]types.FederationLegalDocument, string, error) {
		p, err := s.upstream.CatalogueDocuments(ctx, after, s.pageLimit)
		if err != nil {
			return nil, "", err
		}
		return p.Items, p.NextAfter, nil
	}); err != nil {
		return nil, false, err
	}
	if snap.rels, err = fetchAllPages(ctx, "relations", func(after string) ([]types.FederationLegalRelation, string, error) {
		p, err := s.upstream.CatalogueRelations(ctx, after, s.pageLimit)
		if err != nil {
			return nil, "", err
		}
		return p.Items, p.NextAfter, nil
	}); err != nil {
		return nil, false, err
	}
	if snap.holdings, err = fetchAllPages(ctx, "holdings", func(after string) ([]types.FederationHolding, string, error) {
		p, err := s.upstream.CatalogueHoldings(ctx, after, s.pageLimit)
		if err != nil {
			return nil, "", err
		}
		return p.Items, p.NextAfter, nil
	}); err != nil {
		return nil, false, err
	}
	run.Downloaded = types.FederationSyncCounts{Documents: int64(len(snap.docs)), Relations: int64(len(snap.rels)),
		Holdings: int64(len(snap.holdings))}
	h2, err := s.upstream.Health(ctx)
	if err != nil {
		return nil, false, err
	}
	d := run.Downloaded
	consistent := d.Documents == h1.Documents && d.Documents == h2.Documents &&
		d.Relations == h1.Relations && d.Relations == h2.Relations &&
		d.Holdings == h1.Holdings && d.Holdings == h2.Holdings
	return snap, consistent, nil
}

// fetchAllPages follows next_after until it is empty, refusing a cursor
// that does not advance.
func fetchAllPages[T any](ctx context.Context, what string, fetch func(after string) ([]T, string, error)) ([]T, error) {
	var out []T
	after := ""
	seen := map[string]bool{"": true}
	for page := 0; ; page++ {
		if page >= federationSyncMaxPages {
			return nil, fmt.Errorf("bản chụp %s quá %d trang: dừng", what, federationSyncMaxPages)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		items, next, err := fetch(after)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if next == "" {
			return out, nil
		}
		if seen[next] || len(items) == 0 {
			return nil, fmt.Errorf("con trỏ phân trang của bản chụp %s không tiến (after=%q): máy chủ cấp trên trả sai, dừng", what, next)
		}
		seen[next] = true
		after = next
	}
}

// federationCalendarDay keeps the calendar day a date was written with,
// whatever zone it travelled in ("2024-01-01T00:00:00+07:00" stays 1 Jan).
func federationCalendarDay(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return &d
}

func convertFederationSnapshot(snap *federationSnapshot) (
	[]*types.LegalDocument, []*types.LegalDocumentRelation, []*types.LegalUpstreamHolding) {
	docs := make([]*types.LegalDocument, 0, len(snap.docs))
	for _, d := range snap.docs {
		docs = append(docs, &types.LegalDocument{
			ID: d.ID, Source: d.Source, DocumentNumber: d.DocumentNumber, NumberKey: d.NumberKey, Title: d.Title,
			DocType: d.DocType, Issuer: d.Issuer, Signer: d.Signer, SignerTitle: d.SignerTitle, Field: d.Field,
			IssuedOn: federationCalendarDay(d.IssuedOn), EffectiveOn: federationCalendarDay(d.EffectiveOn),
			ExpiredOn: federationCalendarDay(d.ExpiredOn), Status: d.Status, SourceUpdatedAt: d.SourceUpdatedAt,
			ReviewedBy: d.ReviewedBy, ReviewedAt: d.ReviewedAt, Origin: types.LegalOriginUpstream,
		})
	}
	rels := make([]*types.LegalDocumentRelation, 0, len(snap.rels))
	for _, r := range snap.rels {
		rels = append(rels, &types.LegalDocumentRelation{FromID: r.FromID, ToID: r.ToID, Relation: r.Relation,
			SourceLabel: r.SourceLabel, Origin: types.LegalOriginUpstream})
	}
	holdings := make([]*types.LegalUpstreamHolding, 0, len(snap.holdings))
	for _, h := range snap.holdings {
		holdings = append(holdings, &types.LegalUpstreamHolding{LegalDocumentID: h.LegalDocumentID,
			KnowledgeID: h.KnowledgeID, KnowledgeBaseID: h.KnowledgeBaseID, KnowledgeBaseName: h.KnowledgeBaseName,
			Title: h.Title})
	}
	return docs, rels, holdings
}

// closeHeldRequests closes this server's open requests for upstream
// documents the upstream now holds: the turn reads them there. Best
// effort; returns how many requests were closed.
func (s *federationSyncService) closeHeldRequests(ctx context.Context, holdings []*types.LegalUpstreamHolding) int {
	if s.requests == nil || len(holdings) == 0 {
		return 0
	}
	held := make(map[string]bool, len(holdings))
	for _, h := range holdings {
		held[h.LegalDocumentID] = true
	}
	var open []*types.LegalDocumentRequest
	for _, status := range types.LegalRequestOpenStatuses {
		for offset := 0; ; {
			rows, total, err := s.requests.List(ctx, status, offset, 500)
			if err != nil {
				logger.Warnf(ctx, "[FederationSync] listing %s requests: %v", status, err)
				break
			}
			for _, r := range rows {
				if r.LegalDocumentID != "" && held[r.LegalDocumentID] {
					open = append(open, r)
				}
			}
			offset += len(rows)
			if len(rows) == 0 || int64(offset) >= total {
				break
			}
		}
	}
	if len(open) == 0 {
		return 0
	}
	ids := make([]string, 0, len(open))
	for _, r := range open {
		ids = append(ids, r.LegalDocumentID)
	}
	docs, err := s.catalog.GetByIDs(ctx, ids)
	if err != nil {
		logger.Warnf(ctx, "[FederationSync] reading requested documents: %v", err)
		return 0
	}
	upstream := map[string]bool{}
	for _, d := range docs {
		if d.IsUpstream() {
			upstream[d.ID] = true
		}
	}
	now := s.now()
	closed, marked := 0, map[string]bool{}
	for _, r := range open {
		if !upstream[r.LegalDocumentID] {
			continue // a local document: this server's own ingest closes it
		}
		if !marked[r.LegalDocumentID] {
			marked[r.LegalDocumentID] = true
			n, err := s.requests.MarkAddedByDocument(ctx, r.LegalDocumentID, "", "", federationSyncActor)
			if err != nil {
				logger.Warnf(ctx, "[FederationSync] closing requests of %s: %v", r.LegalDocumentID, err)
				continue
			}
			closed += int(n)
		}
		fw := forwardOf(r)
		fw.Status, fw.HeldAt = types.FederationRequestHeld, &now
		if _, err := s.requests.UpdateDetail(ctx, r.ID, map[string]any{types.LegalRequestDetailUpstream: fw}); err != nil {
			logger.Warnf(ctx, "[FederationSync] noting the upstream copy on request %s: %v", r.ID, err)
		}
	}
	return closed
}

// forwardOf reads the request's Detail upstream entry (zero when none).
func forwardOf(r *types.LegalDocumentRequest) types.FederationRequestForward {
	var fw types.FederationRequestForward
	var d map[string]json.RawMessage
	if len(r.Detail) > 0 && json.Unmarshal(r.Detail, &d) == nil && len(d[types.LegalRequestDetailUpstream]) > 0 {
		_ = json.Unmarshal(d[types.LegalRequestDetailUpstream], &fw)
	}
	return fw
}

// StartScheduler runs the sync once a little after boot when an upstream
// is configured and no sync ever succeeded, then nightly at
// federation.sync_time (Vietnam time). Without an upstream the loop only
// reads the (cached) settings once a minute.
func (s *federationSyncService) StartScheduler() (stop func()) {
	done := make(chan struct{})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx := context.Background()
		if !s.upstream.Enabled(ctx) {
			logger.Debugf(ctx, "[FederationSync] no upstream configured: catalogue sync idle")
		}
		t := time.NewTicker(s.tick)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			if !s.upstream.Enabled(ctx) {
				continue
			}
			s.scheduledTick(ctx)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
	}
}

// scheduledTick runs the boot or nightly sync when one is due.
func (s *federationSyncService) scheduledTick(ctx context.Context) {
	trigger, slot, due := s.due(ctx)
	if !due {
		return
	}
	release, ok := s.lock(ctx)
	if !ok {
		return // another replica (or a manual run) has it
	}
	defer release()
	// another replica may have run between the check and the lock: decide
	// again on the state it persisted before releasing the lock
	again, againSlot, ok := s.due(ctx)
	if !ok || again != trigger || (slot != nil && (againSlot == nil || !againSlot.Equal(*slot))) {
		return
	}
	s.runLocked(ctx, trigger, false, slot)
}

// due decides the next scheduled run from the persisted state alone, so
// all replicas agree:
//   - boot: no sync ever succeeded (a manual success counts) — retried
//     until one does;
//   - nightly: now is within the catch-up window of today's slot and the
//     slot is not done: no nightly run of the slot succeeded (or was
//     refused / skipped), and no run of any trigger succeeded since the
//     slot's time (a manual success after 04:00 satisfies tonight);
//   - either way, not sooner than federationSyncRetryAfter after the start
//     of the last scheduled run, so the scheduler never attempts more than
//     once per 30 minutes whatever the replica count.
func (s *federationSyncService) due(ctx context.Context) (string, *time.Time, bool) {
	st, err := s.loadState(ctx)
	if err != nil {
		logger.Warnf(ctx, "[FederationSync] reading sync state: %v", err)
		return "", nil, false
	}
	now := s.now().In(s.loc)
	if last := st.LastRun; last != nil && last.Trigger != types.FederationSyncTriggerManual &&
		now.Sub(last.StartedAt) < federationSyncRetryAfter {
		return "", nil, false
	}
	if st.LastSuccess == nil {
		return types.FederationSyncTriggerBoot, nil, true
	}
	h, m, err := types.ParseFederationSyncTime(s.settings.GetString(ctx, types.FederationSyncTimeSetting, "",
		types.FederationSyncTimeDefault))
	if err != nil {
		h, m, _ = types.ParseFederationSyncTime(types.FederationSyncTimeDefault)
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, s.loc)
	if now.Before(slot) || now.Sub(slot) >= federationSyncCatchUp {
		return "", nil, false
	}
	if st.LastNightlySlot != nil && !st.LastNightlySlot.Before(slot) {
		return "", nil, false
	}
	if !st.LastSuccess.StartedAt.Before(slot) {
		return "", nil, false // a run started after the slot's time succeeded
	}
	return types.FederationSyncTriggerNightly, &slot, true
}

// waitIdle blocks until background runs started by Start and the
// scheduler goroutine are done (tests).
func (s *federationSyncService) waitIdle() { s.wg.Wait() }
