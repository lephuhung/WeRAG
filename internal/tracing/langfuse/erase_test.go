package langfuse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// fakeLangfuse serves GET /api/public/traces (filtered by userId or
// sessionId, paged like Langfuse v3) and records DELETE /api/public/traces.
type fakeLangfuse struct {
	mu        sync.Mutex
	byUser    map[string][]string
	bySession map[string][]string
	deleted   [][]string
	queries   []string
	busyOnce  bool
}

func (f *fakeLangfuse) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, _ := r.BasicAuth(); u != "pk" || p != "sk" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/api/public/traces" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		f.queries = append(f.queries, r.URL.RawQuery)
		if q.Get("fromTimestamp") == "" || q.Get("fields") != "core" {
			http.Error(w, "missing fromTimestamp/fields", http.StatusBadRequest)
			return
		}
		var all []string
		if v := q.Get("userId"); v != "" {
			all = f.byUser[v]
		} else if v := q.Get("sessionId"); v != "" {
			all = f.bySession[v]
		}
		page, _ := strconv.Atoi(q.Get("page"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit > 100 {
			http.Error(w, "limit too large", http.StatusBadRequest)
			return
		}
		from := (page - 1) * limit
		var data []map[string]string
		for i := from; i < len(all) && i < from+limit; i++ {
			data = append(data, map[string]string{"id": all[i]})
		}
		total := (len(all) + limit - 1) / limit
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": data,
			"meta": map[string]any{"page": page, "limit": limit, "totalItems": len(all), "totalPages": total},
		})
	case http.MethodDelete:
		if f.busyOnce {
			f.busyOnce = false
			w.Header().Set("Retry-After", "1")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		var body struct {
			TraceIDs []string `json:"traceIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.TraceIDs) == 0 || len(body.TraceIDs) > 1000 {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		f.deleted = append(f.deleted, body.TraceIDs)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Traces deleted successfully"})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func traceIDs(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s-%04d", prefix, i)
	}
	return out
}

func TestEraseTracesListsEveryPageThenDeletes(t *testing.T) {
	userTraces := traceIDs("u", 1234)
	f := &fakeLangfuse{
		byUser: map[string][]string{"user-1": userTraces, "tenant:7": {"t-1", "t-2"}},
		// one trace of the session also carries the user id: counted once
		bySession: map[string][]string{"sess-1": {"s-1", userTraces[0]}, "sess-2": nil},
		busyOnce:  true,
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	m := newScoreTestManager(t, srv.URL)

	res, err := m.EraseTraces(context.Background(), TraceSelector{
		UserIDs:    []string{"user-1", "tenant:7", ""},
		SessionIDs: []string{"sess-1", "sess-2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := 1234 + 2 + 1
	if res.Found != want || res.Deleted != want || res.Truncated {
		t.Fatalf("result = %+v, want %d found and deleted", res, want)
	}
	got := map[string]bool{}
	for i, batch := range f.deleted {
		if i == 0 && len(batch) != 1000 {
			t.Fatalf("first batch = %d ids, want 1000", len(batch))
		}
		for _, id := range batch {
			if got[id] {
				t.Fatalf("trace %s deleted twice", id)
			}
			got[id] = true
		}
	}
	for _, id := range append(append([]string{}, userTraces...), "t-1", "t-2", "s-1") {
		if !got[id] {
			t.Fatalf("trace %s not deleted", id)
		}
	}
	// 13 pages of the user, 1 of the tenant label, 1 per session; the empty
	// user id is skipped
	if len(f.queries) != 13+1+2 {
		t.Fatalf("list calls = %d: %v", len(f.queries), f.queries)
	}
}

func TestEraseTracesNothingFound(t *testing.T) {
	f := &fakeLangfuse{byUser: map[string][]string{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	m := newScoreTestManager(t, srv.URL)
	res, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"nobody"}})
	if err != nil || res.Found != 0 || res.Deleted != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(f.deleted) != 0 {
		t.Fatalf("no delete call expected, got %v", f.deleted)
	}
}

func TestEraseTracesReportsServerErrorWithoutIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	m := newScoreTestManager(t, srv.URL)
	_, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"secret-user-id"}})
	if err == nil {
		t.Fatal("want an error")
	}
	if s := err.Error(); strings.Contains(s, "secret-user-id") {
		t.Fatalf("error leaks the query: %s", s)
	}
}

func TestEraseTracesDisabledIsNoop(t *testing.T) {
	m, err := Init(Config{Enabled: false, testExporter: tracetest.NewInMemoryExporter(), RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"u"}})
	if err != nil || res != (EraseResult{}) {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	var nilMgr *Manager
	if _, err := nilMgr.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"u"}}); err != nil {
		t.Fatal(err)
	}
}

// Paging ends on a short page, whatever meta.totalPages says.
func TestEraseTracesPagesUntilShortPage(t *testing.T) {
	ids := traceIDs("u", 250)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "ok"})
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var data []map[string]string
		for i := (page - 1) * 100; i < len(ids) && i < page*100; i++ {
			data = append(data, map[string]string{"id": ids[i]})
		}
		// a stale count: claims a single page
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "meta": map[string]any{"totalPages": 1}})
	}))
	defer srv.Close()
	m := newScoreTestManager(t, srv.URL)
	res, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"u"}})
	if err != nil || res.Found != 250 || res.Deleted != 250 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// A transport error does not quote the URL (its query holds the ids).
func TestEraseTracesTransportErrorHasNoQuery(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	host := srv.URL
	srv.Close() // connection refused from now on
	m := newScoreTestManager(t, host)
	_, err := m.EraseTraces(context.Background(), TraceSelector{SessionIDs: []string{"secret-session-id"}})
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "secret-session-id") || strings.Contains(err.Error(), "?") {
		t.Fatalf("error leaks the query: %s", err)
	}
}

// "tenant:<id>" labels are erased only when an environment separates
// deployments sharing the project, and only their listings carry the
// environment filter: user and session ids (UUIDs) are listed unfiltered,
// so traces recorded before the environment was set are erased too.
func TestEraseAccountTracesTenantLabelsNeedEnvironment(t *testing.T) {
	for _, env := range []string{"", "prod"} {
		f := &fakeLangfuse{
			byUser:    map[string][]string{"u1": {"a"}, "tenant:7": {"b"}},
			bySession: map[string][]string{"s1": {"c"}},
		}
		srv := httptest.NewServer(f)
		m, err := Init(Config{
			Enabled: true, Host: srv.URL, PublicKey: "pk", SecretKey: "sk", Environment: env,
			RequestTimeout: 2 * time.Second, SampleRate: 1, testExporter: tracetest.NewInMemoryExporter(),
		})
		if err != nil {
			t.Fatal(err)
		}
		found, _, labels, err := m.EraseAccountTraces(context.Background(), []string{"u1", "tenant:7"}, []string{"s1"})
		srv.Close()
		_ = m.Shutdown(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		wantFound, wantLabels := 2, 1
		if env != "" {
			wantFound, wantLabels = 3, 2
		}
		if found != wantFound || labels != wantLabels {
			t.Fatalf("env=%q: found %d labels %d, want %d and %d (queries %v)", env, found, labels, wantFound, wantLabels, f.queries)
		}
		for _, q := range f.queries {
			filtered := strings.Contains(q, "environment=")
			tenant := strings.Contains(q, "userId=tenant%3A")
			if filtered != (tenant && env != "") {
				t.Fatalf("env=%q: listing %q filtered=%v", env, q, filtered)
			}
		}
	}
}
