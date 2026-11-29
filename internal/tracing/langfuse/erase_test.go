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
