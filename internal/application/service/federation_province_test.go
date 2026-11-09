package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// fakeUpstream serves a fixed catalogue snapshot in pages.
type fakeUpstream struct {
	mu       sync.Mutex
	enabled  bool
	docs     []types.FederationLegalDocument
	rels     []types.FederationLegalRelation
	holdings []types.FederationHolding
	// health counts; healthSeq overrides them call by call when set
	health    types.FederationHealth
	healthSeq []types.FederationHealth
	healthN   int
	// stuckCursor makes the documents snapshot repeat its cursor
	stuckCursor bool
	healthErr   error
	filed       []*types.FederationDocumentRequest
	fileResult  *types.FederationDocumentRequestResult
	fileErr     error
}

func (f *fakeUpstream) Enabled(context.Context) bool { return f.enabled }
func (f *fakeUpstream) Search(context.Context, *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	return nil, errors.New("not used")
}
func (f *fakeUpstream) ReadDocument(context.Context, string, types.FederationReadParams) (*types.FederationDocumentResponse, error) {
	return nil, errors.New("not used")
}

func page[T any](items []T, after string, limit int) ([]T, string) {
	start := 0
	if after != "" {
		fmt.Sscanf(after, "%d", &start)
	}
	end := min(start+limit, len(items))
	if start >= len(items) {
		return nil, ""
	}
	next := ""
	if end < len(items) {
		next = fmt.Sprint(end)
	}
	return items[start:end], next
}

func (f *fakeUpstream) CatalogueDocuments(_ context.Context, after string, limit int) (*types.FederationDocumentsPage, error) {
	items, next := page(f.docs, after, limit)
	if f.stuckCursor && next != "" {
		next = "0"
		if after == "0" {
			next = "0"
		}
	}
	return &types.FederationDocumentsPage{ContractVersion: 1, Items: items, Count: len(items), NextAfter: next}, nil
}
func (f *fakeUpstream) CatalogueRelations(_ context.Context, after string, limit int) (*types.FederationRelationsPage, error) {
	items, next := page(f.rels, after, limit)
	return &types.FederationRelationsPage{ContractVersion: 1, Items: items, Count: len(items), NextAfter: next}, nil
}
func (f *fakeUpstream) CatalogueHoldings(_ context.Context, after string, limit int) (*types.FederationHoldingsPage, error) {
	items, next := page(f.holdings, after, limit)
	return &types.FederationHoldingsPage{ContractVersion: 1, Items: items, Count: len(items), NextAfter: next}, nil
}
func (f *fakeUpstream) Health(context.Context) (*types.FederationHealth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.healthErr != nil {
		return nil, f.healthErr
	}
	h := f.health
	if f.healthN < len(f.healthSeq) {
		h = f.healthSeq[f.healthN]
	}
	f.healthN++
	h.ContractVersion = 1
	return &h, nil
}
func (f *fakeUpstream) FileRequest(_ context.Context, r *types.FederationDocumentRequest) (*types.FederationDocumentRequestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filed = append(f.filed, r)
	return f.fileResult, f.fileErr
}
func (f *fakeUpstream) Status(context.Context) types.FederationUpstreamStatus {
	return types.FederationUpstreamStatus{Configured: f.enabled}
}

func (f *fakeUpstream) countHealth() {
	f.health = types.FederationHealth{Documents: int64(len(f.docs)), Relations: int64(len(f.rels)),
		Holdings: int64(len(f.holdings)), ServerVersion: "v-central"}
}

// memSettingStore is an in-memory SystemSettingRepository.
type memSettingStore struct {
	interfaces.SystemSettingRepository
	mu   sync.Mutex
	rows map[string]*types.SystemSetting
}

func (m *memSettingStore) Get(_ context.Context, key string) (*types.SystemSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.rows[key]; r != nil {
		c := *r
		return &c, nil
	}
	return nil, nil
}
func (m *memSettingStore) Upsert(_ context.Context, s *types.SystemSetting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]*types.SystemSetting{}
	}
	c := *s
	m.rows[s.Key] = &c
	return nil
}

type staticSettings map[string]string

func (s staticSettings) GetString(_ context.Context, key, _ string, def string) string {
	if v, ok := s[key]; ok {
		return v
	}
	return def
}

func newProvinceDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &types.LegalDocument{},
		&types.LegalDocumentRelation{}, &types.LegalDocumentLink{}, &types.LegalUpstreamHolding{},
		&types.LegalDocumentRequest{}))
	return db
}

func fedDoc(id, num string) types.FederationLegalDocument {
	d := time.Date(2024, 1, 1, 0, 0, 0, 0, time.FixedZone("ICT", 7*3600))
	return types.FederationLegalDocument{ID: id, Source: "vbpl", DocumentNumber: num, NumberKey: strings.ToUpper(num),
		Title: "Văn bản " + num, DocType: "Nghị định", Status: "Còn hiệu lực", IssuedOn: &d}
}

func newSyncFixture(t *testing.T, docs int) (*federationSyncService, *fakeUpstream, *gorm.DB, *memSettingStore) {
	t.Helper()
	db := newProvinceDB(t)
	up := &fakeUpstream{enabled: true}
	for i := 0; i < docs; i++ {
		up.docs = append(up.docs, fedDoc(fmt.Sprintf("d%03d", i), fmt.Sprintf("%d/2024/NĐ-CP", i)))
	}
	if docs >= 2 {
		up.rels = []types.FederationLegalRelation{{FromID: "d001", ToID: "d000", Relation: types.LegalRelationGuides}}
		up.holdings = []types.FederationHolding{{LegalDocumentID: "d000", KnowledgeID: "k0", KnowledgeBaseID: "kb0",
			KnowledgeBaseName: "VBPL – Nghị định", Title: "Văn bản 0"}}
	}
	up.countHealth()
	store := &memSettingStore{}
	s := &federationSyncService{upstream: up, catalog: repository.NewLegalCatalogRepository(db),
		requests: repository.NewLegalRequestRepository(db), store: store, settings: staticSettings{},
		now: time.Now, loc: types.UsageLocation(), pageLimit: 2, tick: time.Hour}
	return s, up, db, store
}

func TestFederationSyncHappyPathPersistsState(t *testing.T) {
	s, _, db, store := newSyncFixture(t, 5)
	ctx := context.Background()
	run, err := s.Run(ctx, types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncSucceeded, run.Outcome, run.Error)
	require.Equal(t, int64(5), run.Downloaded.Documents)
	require.Equal(t, 5, run.Stats.Documents.Inserted)
	require.Equal(t, 1, run.Stats.Relations.Inserted)
	require.Equal(t, 1, run.Stats.Holdings.Inserted)
	require.Equal(t, "v-central", run.Upstream.ServerVersion)

	var n int64
	require.NoError(t, db.Model(&types.LegalDocument{}).Where("origin = ?", types.LegalOriginUpstream).Count(&n).Error)
	require.Equal(t, int64(5), n)

	// survives a restart: a new service on the same store reads it
	s2 := &federationSyncService{upstream: s.upstream, catalog: s.catalog, store: store, now: time.Now}
	st, err := s2.State(ctx)
	require.NoError(t, err)
	require.NotNil(t, st.LastSuccess)
	require.Equal(t, types.FederationSyncSucceeded, st.LastRun.Outcome)
	require.False(t, st.Running)
	raw, _ := store.Get(ctx, types.FederationSyncStateKey)
	require.Equal(t, "json", raw.ValueType)
}

func TestFederationSyncDateKeepsCalendarDay(t *testing.T) {
	// the central server serialised a +07:00 midnight; the JSON round trip
	// and the apply must keep 1 January whatever this server's zone is
	d := time.Date(2024, 1, 1, 0, 0, 0, 0, time.FixedZone("ICT", 7*3600))
	raw, err := json.Marshal(types.FederationLegalDocument{ID: "x", IssuedOn: &d, EffectiveOn: &d})
	require.NoError(t, err)
	require.Contains(t, string(raw), `"2024-01-01T00:00:00+07:00"`)
	var back types.FederationLegalDocument
	require.NoError(t, json.Unmarshal(raw, &back))
	docs, _, _ := convertFederationSnapshot(&federationSnapshot{docs: []types.FederationLegalDocument{back}})
	got := docs[0].IssuedOn
	require.Equal(t, "2024-01-01", got.Format("2006-01-02"))
	require.Equal(t, time.UTC, got.Location())
	// in UTC the instant is 31 Dec: a naive .UTC() would have lost a day
	require.Equal(t, 31, back.IssuedOn.UTC().Day())

	s, up, db, _ := newSyncFixture(t, 1)
	up.docs[0].IssuedOn = back.IssuedOn
	_, err = s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	var stored types.LegalDocument
	require.NoError(t, db.First(&stored, "id = ?", "d000").Error)
	require.Equal(t, "2024-01-01", stored.IssuedOn.Format("2006-01-02"))
}

func TestFederationSyncCountMismatchRetriesThenFails(t *testing.T) {
	s, up, db, store := newSyncFixture(t, 3)
	bad := up.health
	bad.Documents++
	// attempt 1: before ok, after moved; attempt 2: before moved too
	up.healthSeq = []types.FederationHealth{up.health, bad, bad, bad}
	run, err := s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncFailed, run.Outcome)
	require.Equal(t, 2, run.Attempts)
	require.Contains(t, run.Error, "không khớp")
	var n int64
	require.NoError(t, db.Model(&types.LegalDocument{}).Count(&n).Error)
	require.Zero(t, n, "nothing applied")
	st, _ := (&federationSyncService{store: store}).loadState(context.Background())
	require.Nil(t, st.LastSuccess)
	require.Equal(t, types.FederationSyncFailed, st.LastRun.Outcome)

	// counts settle on the second attempt: applied
	s, up, _, _ = newSyncFixture(t, 3)
	bad = up.health
	bad.Holdings = 9
	up.healthSeq = []types.FederationHealth{bad, up.health, up.health, up.health}
	run, err = s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncSucceeded, run.Outcome, run.Error)
	require.Equal(t, 2, run.Attempts)
}

func TestFederationSyncStuckCursor(t *testing.T) {
	s, up, _, _ := newSyncFixture(t, 5)
	up.stuckCursor = true
	run, err := s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncFailed, run.Outcome)
	require.Contains(t, run.Error, "không tiến")
}

func TestFederationSyncShrinkGuardAndForce(t *testing.T) {
	s, up, db, _ := newSyncFixture(t, 6)
	ctx := context.Background()
	_, err := s.Run(ctx, types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	up.docs = up.docs[:2]
	up.countHealth()
	run, err := s.Run(ctx, types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncRefused, run.Outcome)
	var n int64
	require.NoError(t, db.Model(&types.LegalDocument{}).Count(&n).Error)
	require.Equal(t, int64(6), n)

	run, err = s.Run(ctx, types.FederationSyncTriggerManual, true)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncSucceeded, run.Outcome, run.Error)
	require.Equal(t, 4, run.Stats.Documents.Deleted)
}

func TestFederationSyncNotConfigured(t *testing.T) {
	s, up, _, store := newSyncFixture(t, 2)
	up.enabled = false
	run, err := s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncSkipped, run.Outcome)
	require.NotEmpty(t, run.Error)
	require.Empty(t, store.rows, "a skipped run is not persisted")
	_, err = s.Start(context.Background(), false)
	require.ErrorIs(t, err, types.ErrFederationUpstreamDisabled)
}

func TestFederationSyncUpstreamDown(t *testing.T) {
	s, up, _, _ := newSyncFixture(t, 2)
	up.healthErr = &types.FederationUpstreamError{Kind: types.FederationErrKeyRejected, Status: 401, Message: "từ chối"}
	run, err := s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncFailed, run.Outcome)
	require.Equal(t, types.FederationErrKeyRejected, run.ErrorKind)
}

func TestFederationSyncRefusesConcurrentRun(t *testing.T) {
	s, _, _, _ := newSyncFixture(t, 2)
	release, ok := s.lock(context.Background())
	require.True(t, ok)
	_, err := s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.ErrorIs(t, err, types.ErrFederationSyncRunning)
	_, err = s.Start(context.Background(), false)
	require.ErrorIs(t, err, types.ErrFederationSyncRunning)
	st, err := s.State(context.Background())
	require.NoError(t, err)
	require.True(t, st.Running)
	release()

	st, err = s.Start(context.Background(), false)
	require.NoError(t, err)
	require.True(t, st.Running)
	s.waitIdle()
	st, _ = s.State(context.Background())
	require.False(t, st.Running)
	require.Equal(t, types.FederationSyncSucceeded, st.LastRun.Outcome)
	require.Equal(t, types.FederationSyncTriggerManual, st.LastRun.Trigger)
}

func TestFederationSyncClosesRequestsHeldUpstream(t *testing.T) {
	s, _, db, _ := newSyncFixture(t, 3)
	ctx := context.Background()
	reqs := repository.NewLegalRequestRepository(db)
	held, err := reqs.Record(ctx, &types.LegalDocumentRequest{NumberKey: "0/2024/ND-CP", LegalDocumentID: "d000", LastSessionID: "s"})
	require.NoError(t, err)
	notHeld, err := reqs.Record(ctx, &types.LegalDocumentRequest{NumberKey: "2/2024/ND-CP", LegalDocumentID: "d002", LastSessionID: "s"})
	require.NoError(t, err)
	run, err := s.Run(ctx, types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, 1, run.RequestsClosed)
	got, _ := reqs.Get(ctx, held.ID)
	require.Equal(t, types.LegalRequestAdded, got.Status)
	require.Equal(t, types.FederationRequestHeld, forwardOf(got).Status)
	got, _ = reqs.Get(ctx, notHeld.ID)
	require.Equal(t, types.LegalRequestRequested, got.Status)
}

// schedHarness drives scheduled ticks on a fake clock and records which
// ticks made an attempt (a new LastRun.StartedAt in the shared state).
type schedHarness struct {
	t     *testing.T
	s     *federationSyncService
	up    *fakeUpstream
	store *memSettingStore
	clock time.Time
	last  time.Time
}

func newSchedHarness(t *testing.T) *schedHarness {
	s, up, _, store := newSyncFixture(t, 2)
	h := &schedHarness{t: t, s: s, up: up, store: store}
	s.settings = staticSettings{types.FederationSyncTimeSetting: "04:00"}
	s.now = func() time.Time { return h.clock }
	return h
}

func vn(day, hh, mm int) time.Time {
	return time.Date(2026, 11, day, hh, mm, 0, 0, types.UsageLocation())
}

// tick runs one scheduler tick of svc at t; reports whether it attempted.
func (h *schedHarness) tick(svc *federationSyncService, at time.Time) bool {
	h.t.Helper()
	h.clock = at
	svc.scheduledTick(context.Background())
	st, err := svc.loadState(context.Background())
	require.NoError(h.t, err)
	if st.LastRun == nil || !st.LastRun.StartedAt.After(h.last) {
		return false
	}
	h.last = st.LastRun.StartedAt
	return true
}

func (h *schedHarness) fail(on bool) {
	if on {
		h.up.healthErr = &types.FederationUpstreamError{Kind: types.FederationErrNetwork, Message: "down"}
	} else {
		h.up.healthErr = nil
	}
}

func (h *schedHarness) state() *types.FederationSyncState {
	st, err := h.s.loadState(context.Background())
	require.NoError(h.t, err)
	return st
}

// seedSuccess stores a past successful sync, so the boot run is not due.
func (h *schedHarness) seedSuccess(at time.Time) {
	raw, _ := json.Marshal(types.FederationSyncState{
		LastSuccess: &types.FederationSyncRun{Trigger: types.FederationSyncTriggerNightly, StartedAt: at, Outcome: types.FederationSyncSucceeded},
		LastRun:     &types.FederationSyncRun{Trigger: types.FederationSyncTriggerNightly, StartedAt: at, Outcome: types.FederationSyncSucceeded},
	})
	require.NoError(h.t, h.store.Upsert(context.Background(), &types.SystemSetting{Key: types.FederationSyncStateKey, Value: raw}))
	h.last = at
}

func TestFederationNightlyFailureRetriedEvery30Minutes(t *testing.T) {
	h := newSchedHarness(t)
	h.seedSuccess(vn(8, 4, 0))
	require.False(t, h.tick(h.s, vn(9, 3, 59)), "before the slot")
	h.fail(true)
	require.True(t, h.tick(h.s, vn(9, 4, 0)), "the nightly run at 04:00")
	require.Equal(t, types.FederationSyncFailed, h.state().LastRun.Outcome)
	for m := 1; m < 30; m++ {
		require.False(t, h.tick(h.s, vn(9, 4, m)), "04:%02d is within 30 min of the failed attempt", m)
	}
	h.fail(false)
	require.True(t, h.tick(h.s, vn(9, 4, 30)), "retry at 04:30")
	st := h.state()
	require.Equal(t, types.FederationSyncSucceeded, st.LastRun.Outcome)
	require.Equal(t, types.FederationSyncTriggerNightly, st.LastRun.Trigger)
	for m := 31; m < 6*60; m += 7 {
		require.False(t, h.tick(h.s, vn(9, 4+m/60, m%60)), "the slot is done")
	}
	// next night again
	require.True(t, h.tick(h.s, vn(10, 4, 5)))
}

func TestFederationNightlyKeepsFailingUntilTheWindowEnds(t *testing.T) {
	h := newSchedHarness(t)
	h.seedSuccess(vn(8, 4, 0))
	h.fail(true)
	var attempts []time.Time
	for at := vn(9, 4, 0); at.Before(vn(9, 12, 0)); at = at.Add(time.Minute) {
		if h.tick(h.s, at) {
			attempts = append(attempts, at)
		}
	}
	require.Len(t, attempts, 12, "04:00, 04:30, …, 09:30")
	require.Equal(t, vn(9, 4, 0), attempts[0])
	require.Equal(t, vn(9, 9, 30), attempts[len(attempts)-1], "last attempt before 10:00, none after")
	for i := 1; i < len(attempts); i++ {
		require.GreaterOrEqual(t, attempts[i].Sub(attempts[i-1]), 30*time.Minute)
	}
	require.Nil(t, h.state().LastNightlySlot, "a failed slot is never marked done")
}

func TestFederationBootRetriedUntilFirstSuccess(t *testing.T) {
	h := newSchedHarness(t)
	h.fail(true)
	require.True(t, h.tick(h.s, vn(9, 13, 0)), "boot run")
	require.Equal(t, types.FederationSyncTriggerBoot, h.state().LastRun.Trigger)
	require.False(t, h.tick(h.s, vn(9, 13, 10)))
	require.False(t, h.tick(h.s, vn(9, 13, 29)))
	h.fail(false)
	require.True(t, h.tick(h.s, vn(9, 13, 30)), "boot retried after 30 min")
	st := h.state()
	require.Equal(t, types.FederationSyncSucceeded, st.LastRun.Outcome)
	require.NotNil(t, st.LastSuccess)
	require.False(t, h.tick(h.s, vn(9, 14, 30)), "no boot run once a sync succeeded")
}

func TestFederationRefusedNightlyNotRetried(t *testing.T) {
	h := newSchedHarness(t)
	h.seedSuccess(vn(8, 4, 0))
	// 6 upstream documents stored, then a 2-document snapshot: the shrink guard refuses
	big := make([]types.FederationLegalDocument, 0, 6)
	for i := 0; i < 6; i++ {
		big = append(big, fedDoc(fmt.Sprintf("b%03d", i), fmt.Sprintf("%d/2023/NĐ-CP", i)))
	}
	small := h.up.docs
	h.up.docs = big
	h.up.rels, h.up.holdings = nil, nil
	h.up.countHealth()
	h.clock = vn(8, 5, 0)
	_, err := h.s.Run(context.Background(), types.FederationSyncTriggerManual, false) // stores 6
	require.NoError(t, err)
	h.last = h.state().LastRun.StartedAt
	h.up.docs = small
	h.up.countHealth()

	require.True(t, h.tick(h.s, vn(9, 4, 0)))
	require.Equal(t, types.FederationSyncRefused, h.state().LastRun.Outcome)
	for at := vn(9, 4, 30); at.Before(vn(9, 11, 0)); at = at.Add(10 * time.Minute) {
		require.False(t, h.tick(h.s, at), "refused needs a human: no retry at %s", at.Format("15:04"))
	}
}

func TestFederationManualSuccessSatisfiesTonight(t *testing.T) {
	h := newSchedHarness(t)
	h.seedSuccess(vn(8, 4, 0))
	h.fail(true)
	require.True(t, h.tick(h.s, vn(9, 4, 0)))
	h.fail(false)
	h.clock = vn(9, 4, 10)
	run, err := h.s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	require.Equal(t, types.FederationSyncSucceeded, run.Outcome)
	h.last = run.StartedAt
	require.False(t, h.tick(h.s, vn(9, 4, 40)), "a manual success after 04:00 counts for tonight")
	// a manual success before the slot does not
	h.clock = vn(10, 3, 0)
	_, err = h.s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	require.NoError(t, err)
	h.last = h.state().LastRun.StartedAt
	require.True(t, h.tick(h.s, vn(10, 4, 0)))
	// a failed manual run does not delay the scheduler either
	h.fail(true)
	h.clock = vn(11, 4, 0)
	_, _ = h.s.Run(context.Background(), types.FederationSyncTriggerManual, false)
	h.last = h.state().LastRun.StartedAt
	h.fail(false)
	require.True(t, h.tick(h.s, vn(11, 4, 1)))
}

func TestFederationTwoSchedulersShareTheRetryPace(t *testing.T) {
	h := newSchedHarness(t)
	h.seedSuccess(vn(8, 4, 0))
	// a second replica: own service, same persisted state, same catalogue
	other := &federationSyncService{upstream: h.up, catalog: h.s.catalog, requests: h.s.requests, store: h.store,
		settings: h.s.settings, now: h.s.now, loc: h.s.loc, pageLimit: 2, tick: time.Hour}
	h.fail(true)
	attempts := 0
	for at := vn(9, 4, 0); at.Before(vn(9, 10, 0)); at = at.Add(time.Minute) {
		if h.tick(h.s, at) {
			attempts++
		}
		if h.tick(other, at) {
			attempts++
		}
	}
	require.Equal(t, 12, attempts, "one attempt per 30 minutes for both replicas together")
}

func TestFederationSchedulerIdleWithoutUpstream(t *testing.T) {
	s, up, _, store := newSyncFixture(t, 2)
	up.enabled = false
	s.tick = time.Millisecond
	stop := s.StartScheduler()
	time.Sleep(20 * time.Millisecond)
	stop()
	s.waitIdle()
	require.Empty(t, store.rows)
	require.Zero(t, up.healthN)
}

// --- catalogue reads ---

func TestFederatedCatalogueReportsUpstreamHoldings(t *testing.T) {
	db := newProvinceDB(t)
	ctx := context.Background()
	repo := repository.NewLegalCatalogRepository(db)
	reviews := repository.NewLegalReviewRepository(db)
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	// a province: its own law (local) guided by a national decree (upstream)
	require.NoError(t, repo.UpsertDocuments(ctx, []*types.LegalDocument{{ID: "law", DocumentNumber: "01/2025/QH15",
		NumberKey: "01/2025/QH15", DocType: "Luật", Status: "Còn hiệu lực", IssuedOn: day("2025-01-01")}}))
	_, err := repo.ApplyUpstreamSnapshot(ctx, []*types.LegalDocument{
		{ID: "law", DocumentNumber: "01/2025/QH15", NumberKey: "01/2025/QH15"},
		{ID: "nd", DocumentNumber: "12/2026/NĐ-CP", NumberKey: "12/2026/ND-CP", DocType: "Nghị định",
			Status: "Còn hiệu lực", IssuedOn: day("2026-01-15")},
	}, []*types.LegalDocumentRelation{{FromID: "nd", ToID: "law", Relation: types.LegalRelationGuides}},
		[]*types.LegalUpstreamHolding{{LegalDocumentID: "nd", KnowledgeID: "k-up", KnowledgeBaseID: "kb-up",
			KnowledgeBaseName: "VBPL – Nghị định", Title: "Nghị định 12"}})
	require.NoError(t, err)
	// the relation touches a local document, so it is the import's: add it locally
	require.NoError(t, repo.ReplaceRelations(ctx, []*types.LegalDocumentRelation{{FromID: "nd", ToID: "law", Relation: types.LegalRelationGuides}}))
	// and the province also holds the decree locally
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb", Name: "Kho tỉnh", Visibility: types.KBVisibilityPublic}).Error)
	require.NoError(t, db.Create(&types.Knowledge{ID: "k-local", KnowledgeBaseID: "kb", Title: "nd.html"}).Error)
	require.NoError(t, db.Create(&types.LegalDocumentLink{KnowledgeID: "k-local", KnowledgeBaseID: "kb",
		LegalDocumentID: "nd", ReviewStatus: types.LegalReviewApproved}).Error)

	up := &fakeUpstream{enabled: true}
	fed := NewFederatedLegalCatalogService(repo, reviews, up)
	reps, err := fed.Related(ctx, "01/2025/QH15", "", types.LegalRelatedGuidance, 1, false)
	require.NoError(t, err)
	require.Len(t, reps, 1)
	require.Len(t, reps[0].Related, 1)
	k := reps[0].Related[0].Knowledge
	require.Len(t, k, 2)
	require.Equal(t, "k-local", k[0].KnowledgeID, "local copy first")
	require.False(t, k[0].Upstream)
	require.Equal(t, types.LegalKnowledgeRef{KnowledgeID: "tw-k-up", KnowledgeBaseID: "tw-kb-up",
		KnowledgeBaseName: "VBPL – Nghị định", Title: "Nghị định 12", Upstream: true}, k[1])

	looked, err := fed.Lookup(ctx, "12/2026/NĐ-CP", "", 0)
	require.NoError(t, err)
	require.Len(t, looked, 1)
	require.Len(t, looked[0].UpstreamKnowledge, 1)
	require.Equal(t, "tw-k-up", looked[0].UpstreamKnowledge[0].KnowledgeID)

	// the plain service and a disabled upstream answer as before
	for _, svc := range []interfaces.LegalCatalogService{NewLegalCatalogService(repo, reviews),
		NewFederatedLegalCatalogService(repo, reviews, &fakeUpstream{enabled: false})} {
		reps, err := svc.Related(ctx, "01/2025/QH15", "", types.LegalRelatedGuidance, 1, false)
		require.NoError(t, err)
		require.Len(t, reps[0].Related[0].Knowledge, 1)
		looked, err := svc.Lookup(ctx, "12/2026/NĐ-CP", "", 0)
		require.NoError(t, err)
		require.Empty(t, looked[0].UpstreamKnowledge)
		raw, _ := json.Marshal(looked[0])
		require.NotContains(t, string(raw), "upstream_knowledge")
	}
}

// --- chat gate and forwarding ---

func (r *gateRequests) UpdateDetail(_ context.Context, id string, detail map[string]any) (*types.LegalDocumentRequest, error) {
	for _, row := range r.stored {
		if row.ID == id {
			raw, _ := json.Marshal(detail)
			row.Detail = types.JSON(raw)
			return row, nil
		}
	}
	return nil, nil
}

func TestLegalGateFederation(t *testing.T) {
	up := func(id string) *types.LegalDocument {
		return &types.LegalDocument{ID: id, DocumentNumber: "53/2022/NĐ-CP", DocType: "Nghị định",
			Title: "Nghị định an ninh mạng", Status: "Còn hiệu lực", Origin: types.LegalOriginUpstream}
	}
	newSvc := func(report *types.LegalStatusReport) (*sessionService, *gateRequests, *fakeUpstream) {
		cat := &gateCatalog{reports: map[string][]*types.LegalStatusReport{}}
		if report != nil {
			cat.reports["53/2022/ND-CP"] = []*types.LegalStatusReport{report}
		}
		reqs := &gateRequests{}
		s := &sessionService{legalCatalog: cat}
		s.SetLegalRequests(reqs, &gateReviews{approved: map[string]bool{}})
		upstream := &fakeUpstream{enabled: true, fileResult: &types.FederationDocumentRequestResult{
			ContractVersion: 1, Status: types.FederationRequestRecorded,
			Requests: []types.FederationRequestRow{{RequestCount: 4}}}}
		s.SetFederationRequestForwarder(NewFederationRequestForwarder(upstream, reqs))
		return s, reqs, upstream
	}

	t.Run("held upstream: no card, nothing recorded", func(t *testing.T) {
		s, reqs, upstream := newSvc(&types.LegalStatusReport{Document: up("155366"),
			UpstreamKnowledge: []types.LegalKnowledgeRef{{KnowledgeID: "tw-k", Upstream: true}}})
		out := runGate(t, s, "Nghị định 53/2022/NĐ-CP quy định gì?", "s1")
		require.False(t, out.handled)
		require.Empty(t, reqs.recorded)
		s.federationForwarder.wait()
		require.Empty(t, upstream.filed)
	})

	t.Run("upstream document not held: card and forwarded without identity", func(t *testing.T) {
		s, reqs, upstream := newSvc(&types.LegalStatusReport{Document: up("155366")})
		out := runGate(t, s, "Nghị định 53/2022/NĐ-CP quy định gì?", "s1")
		require.True(t, out.handled)
		require.Equal(t, tools.LegalRequestModeRequested, out.data["mode"])
		s.federationForwarder.wait()
		require.Len(t, upstream.filed, 1)
		f := upstream.filed[0]
		require.Equal(t, "53/2022/NĐ-CP", f.DocumentNumber)
		require.Equal(t, "Nghị định an ninh mạng", f.Title)
		require.NotContains(t, f.Note, "s1")
		require.NotContains(t, f.Note, "quy định gì")
		row := reqs.stored["53/2022/ND-CP|155366"]
		fw := forwardOf(row)
		require.Equal(t, types.FederationRequestRecorded, fw.Status)
		require.Equal(t, 4, fw.RequestCount)
		// asked again within 24 h: not forwarded again
		runGate(t, s, "Nghị định 53/2022/NĐ-CP quy định gì?", "s2")
		s.federationForwarder.wait()
		require.Len(t, upstream.filed, 1)
	})

	t.Run("local document: never forwarded", func(t *testing.T) {
		d := up("155366")
		d.Origin = types.LegalOriginLocal
		s, _, upstream := newSvc(&types.LegalStatusReport{Document: d})
		out := runGate(t, s, "Nghị định 53/2022/NĐ-CP quy định gì?", "s1")
		require.True(t, out.handled)
		s.federationForwarder.wait()
		require.Empty(t, upstream.filed)
	})

	t.Run("unknown number: forwarded", func(t *testing.T) {
		s, _, upstream := newSvc(nil)
		out := runGate(t, s, "Nghị định 53/2022/NĐ-CP quy định gì?", "s1")
		require.False(t, out.handled)
		s.federationForwarder.wait()
		require.Len(t, upstream.filed, 1)
		require.Empty(t, upstream.filed[0].Title)
	})

	t.Run("no upstream: nothing forwarded", func(t *testing.T) {
		s, _, upstream := newSvc(&types.LegalStatusReport{Document: up("155366")})
		upstream.enabled = false
		runGate(t, s, "Nghị định 53/2022/NĐ-CP quy định gì?", "s1")
		s.federationForwarder.wait()
		require.Empty(t, upstream.filed)
	})
}

func TestFederationForwardFailureRetriesAfterAnHour(t *testing.T) {
	now := time.Now()
	row := &types.LegalDocumentRequest{ID: "r", Status: types.LegalRequestRequested}
	set := func(status string, at time.Time) {
		raw, _ := json.Marshal(map[string]any{types.LegalRequestDetailUpstream: types.FederationRequestForward{
			Status: status, ForwardedAt: at}})
		row.Detail = raw
	}
	set("error", now.Add(-30*time.Minute))
	require.True(t, recentlyForwarded(row, now))
	set("error", now.Add(-2*time.Hour))
	require.False(t, recentlyForwarded(row, now))
	set(types.FederationRequestRecorded, now.Add(-2*time.Hour))
	require.True(t, recentlyForwarded(row, now))
	set(types.FederationRequestRecorded, now.Add(-25*time.Hour))
	require.False(t, recentlyForwarded(row, now))
}
