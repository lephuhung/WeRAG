package langfuse

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// fakeMarkers records the markers and what the fake Langfuse had deleted
// when each was written.
type fakeMarkers struct {
	keys      []string
	bodies    []string
	deletedAt []int
	lf        *fakeLangfuse
	err       error
}

func (f *fakeMarkers) put(_ context.Context, key string, body []byte) error {
	if f.err != nil {
		return f.err
	}
	f.keys = append(f.keys, key)
	f.bodies = append(f.bodies, string(body))
	f.lf.mu.Lock()
	f.deletedAt = append(f.deletedAt, len(f.lf.deleted))
	f.lf.mu.Unlock()
	return nil
}

func newArchiveTestManager(t *testing.T, host string, markers archiveMarkers) *Manager {
	t.Helper()
	m, err := Init(Config{
		Enabled: true, Host: host, PublicKey: "pk", SecretKey: "sk", SampleRate: 1,
		RequestTimeout: 2 * time.Second, testExporter: tracetest.NewInMemoryExporter(),
		Archive: ArchiveConfig{Prefix: "archive/"}, testArchive: markers,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	return m
}

// The re-export marker (the found trace ids) is written before anything is
// deleted; a marker that cannot be written stops the erase.
func TestEraseTracesWritesArchiveMarkerFirst(t *testing.T) {
	lf := &fakeLangfuse{byUser: map[string][]string{"u1": {"t2", "t1"}}, bySession: map[string][]string{}}
	srv := httptest.NewServer(lf)
	defer srv.Close()
	markers := &fakeMarkers{lf: lf}
	m := newArchiveTestManager(t, srv.URL, markers)

	res, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"u1"}})
	if err != nil || res.Deleted != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(markers.keys) != 1 || markers.deletedAt[0] != 0 {
		t.Fatalf("marker must be written once, before the delete: %+v", markers)
	}
	if !strings.HasPrefix(markers.keys[0], "archive/_reexport/") || !strings.HasSuffix(markers.keys[0], ".tsv") || res.Marker != markers.keys[0] {
		t.Fatalf("marker key %q (result %q)", markers.keys[0], res.Marker)
	}
	if markers.bodies[0] != "t1\nt2\n" {
		t.Fatalf("marker body %q", markers.bodies[0])
	}

	// nothing found: no marker
	if _, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"nobody"}}); err != nil {
		t.Fatal(err)
	}
	if len(markers.keys) != 1 {
		t.Fatalf("no marker expected for an empty erase: %v", markers.keys)
	}

	// marker refused: nothing deleted, the error asks for a retry
	markers.err = errors.New("minio down")
	before := len(lf.deleted)
	if _, err := m.EraseTraces(context.Background(), TraceSelector{UserIDs: []string{"u1"}}); err == nil {
		t.Fatal("want an error")
	}
	if len(lf.deleted) != before {
		t.Fatal("traces were deleted although the archive was not told")
	}
}

func TestArchiveConfigFromEnvAndBrokenCredentials(t *testing.T) {
	t.Setenv("LANGFUSE_ARCHIVE_ENABLED", "")
	t.Setenv("LANGFUSE_HOST", "http://langfuse-web:3000")
	t.Setenv("LANGFUSE_ARCHIVE_S3_ENDPOINT", "")
	t.Setenv("LANGFUSE_S3_ENDPOINT", "http://langfuse-minio:9000")
	t.Setenv("LANGFUSE_ARCHIVE_S3_BUCKET", "")
	t.Setenv("LANGFUSE_S3_BUCKET", "")
	t.Setenv("LANGFUSE_ARCHIVE_S3_PREFIX", "")
	t.Setenv("LANGFUSE_ARCHIVE_S3_ACCESS_KEY", "")
	t.Setenv("LANGFUSE_S3_ACCESS_KEY", "ak")
	t.Setenv("LANGFUSE_ARCHIVE_S3_SECRET_KEY", "")
	t.Setenv("LANGFUSE_S3_SECRET_KEY", "")
	c := LoadArchiveConfigFromEnv()
	if c.Endpoint != "http://langfuse-minio:9000" || c.Bucket != "langfuse" || c.Prefix != "archive/" || c.AccessKey != "ak" {
		t.Fatalf("config %+v", c)
	}
	// configured without a secret: erasing must fail, not skip the archive
	if err := newArchiveMarkers(c).put(context.Background(), "k", nil); err == nil {
		t.Fatal("want an error for missing credentials")
	}
	if newArchiveMarkers(ArchiveConfig{}) != nil {
		t.Fatal("no endpoint = no archive")
	}
	c.SecretKey = "sk"
	if _, ok := newArchiveMarkers(c).(*minioMarkers); !ok {
		t.Fatal("want a MinIO writer")
	}
}

func TestReexportMarkerName(t *testing.T) {
	now := time.Date(2026, 11, 29, 7, 5, 9, 0, time.UTC)
	k1, b1 := reexportMarker("archive/", []string{"b", "a"}, now)
	k2, _ := reexportMarker("archive/", []string{"a", "b"}, now)
	if k1 != k2 || string(b1) != "a\nb\n" || !strings.HasPrefix(k1, "archive/_reexport/20261129T070509Z-") {
		t.Fatalf("k1=%q k2=%q body=%q", k1, k2, b1)
	}
}

// The archive is on with the bundled Langfuse (or when asked), then with
// the archiver's default endpoint; a Langfuse elsewhere has none.
func TestArchiveEnabledAndDefaultEndpoint(t *testing.T) {
	for _, k := range []string{"LANGFUSE_ARCHIVE_S3_ENDPOINT", "LANGFUSE_S3_ENDPOINT", "LANGFUSE_ARCHIVE_ENABLED"} {
		t.Setenv(k, "")
	}
	t.Setenv("LANGFUSE_HOST", "http://langfuse-web:3000")
	if c := LoadArchiveConfigFromEnv(); c.Endpoint != defaultArchiveEndpoint {
		t.Fatalf("bundled Langfuse: endpoint %q", c.Endpoint)
	}
	t.Setenv("LANGFUSE_HOST", "https://cloud.langfuse.com")
	t.Setenv("LANGFUSE_S3_ENDPOINT", "http://langfuse-minio:9000")
	if c := LoadArchiveConfigFromEnv(); c.Endpoint != "" {
		t.Fatalf("cloud Langfuse: endpoint %q, want none", c.Endpoint)
	}
	t.Setenv("LANGFUSE_ARCHIVE_ENABLED", "true")
	if c := LoadArchiveConfigFromEnv(); c.Endpoint != "http://langfuse-minio:9000" {
		t.Fatalf("enabled: endpoint %q", c.Endpoint)
	}
	t.Setenv("LANGFUSE_HOST", "http://langfuse-web:3000")
	t.Setenv("LANGFUSE_ARCHIVE_ENABLED", "false")
	if c := LoadArchiveConfigFromEnv(); c.Endpoint != "" {
		t.Fatalf("disabled: endpoint %q", c.Endpoint)
	}
}

// Endpoint errors never quote userinfo; a path is refused.
func TestArchiveEndpointErrorsHideUserinfo(t *testing.T) {
	for _, ep := range []string{"http://user:hunter2@minio:9000/sub", "http://user:hunter2@minio:9000", "ftp://user:hunter2@minio"} {
		c := ArchiveConfig{Endpoint: ep, Bucket: "b"}
		err := newArchiveMarkers(c).put(context.Background(), "k", nil)
		if err == nil {
			t.Fatalf("%s: want an error", ep)
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "user") {
			t.Fatalf("%s: error leaks userinfo: %v", ep, err)
		}
	}
	c := ArchiveConfig{Endpoint: "http://minio:9000/sub", Bucket: "b", AccessKey: "a", SecretKey: "s"}
	if _, ok := newArchiveMarkers(c).(brokenMarkers); !ok {
		t.Fatal("an endpoint with a path must be refused")
	}
	c.Endpoint = "http://user:pw@minio:9000/"
	if _, ok := newArchiveMarkers(c).(*minioMarkers); !ok {
		t.Fatal("userinfo is ignored, a trailing slash is fine")
	}
}
