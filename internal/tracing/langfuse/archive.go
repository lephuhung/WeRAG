package langfuse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// ArchiveConfig is where the Langfuse archiver (docker/langfuse/archiver)
// keeps its Parquet copy of traces, observations and scores. The archive is
// kept forever, so erasing traces must also ask the archiver to rewrite the
// day files that hold them: EraseTraces writes a re-export marker
// <Prefix>_reexport/<name>.tsv (one trace id per line) before it deletes.
// The variables are the archiver's own (docker-compose passes the same
// fallbacks to the app).
type ArchiveConfig struct {
	Endpoint  string // e.g. http://langfuse-minio:9000; empty = no archive
	Bucket    string
	Prefix    string
	AccessKey string
	SecretKey string
}

// LoadArchiveConfigFromEnv reads LANGFUSE_ARCHIVE_S3_* (falling back to
// LANGFUSE_S3_*, as docker-compose does for the archiver).
func LoadArchiveConfigFromEnv() ArchiveConfig {
	env := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				return v
			}
		}
		return ""
	}
	c := ArchiveConfig{
		Endpoint:  env("LANGFUSE_ARCHIVE_S3_ENDPOINT", "LANGFUSE_S3_ENDPOINT"),
		Bucket:    env("LANGFUSE_ARCHIVE_S3_BUCKET", "LANGFUSE_S3_BUCKET"),
		Prefix:    env("LANGFUSE_ARCHIVE_S3_PREFIX"),
		AccessKey: env("LANGFUSE_ARCHIVE_S3_ACCESS_KEY", "LANGFUSE_S3_ACCESS_KEY"),
		SecretKey: env("LANGFUSE_ARCHIVE_S3_SECRET_KEY", "LANGFUSE_S3_SECRET_KEY"),
	}
	if c.Bucket == "" {
		c.Bucket = "langfuse"
	}
	if c.Prefix == "" {
		c.Prefix = "archive/"
	}
	return c
}

// archiveMarkers writes re-export markers.
type archiveMarkers interface {
	put(ctx context.Context, key string, body []byte) error
}

type minioMarkers struct {
	client *minio.Client
	bucket string
}

func (m *minioMarkers) put(ctx context.Context, key string, body []byte) error {
	_, err := m.client.PutObject(ctx, m.bucket, key, bytes.NewReader(body), int64(len(body)),
		minio.PutObjectOptions{ContentType: "text/tab-separated-values"})
	return err
}

// brokenMarkers stands for an archive that is configured but cannot be
// written: every erase fails (and is retried) instead of leaving the
// deleted traces in the archive.
type brokenMarkers struct{ err error }

func (b brokenMarkers) put(context.Context, string, []byte) error { return b.err }

func newArchiveMarkers(c ArchiveConfig) archiveMarkers {
	if c.Endpoint == "" {
		return nil
	}
	if c.AccessKey == "" || c.SecretKey == "" {
		return brokenMarkers{fmt.Errorf("langfuse: archive at %s has no access key (set LANGFUSE_ARCHIVE_S3_ACCESS_KEY / _SECRET_KEY)", c.Endpoint)}
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Host == "" {
		return brokenMarkers{fmt.Errorf("langfuse: bad archive endpoint %q", c.Endpoint)}
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(c.AccessKey, c.SecretKey, ""),
		Secure: u.Scheme == "https",
	})
	if err != nil {
		return brokenMarkers{fmt.Errorf("langfuse: archive client: %w", err)}
	}
	return &minioMarkers{client: client, bucket: c.Bucket}
}

// reexportMarker returns the marker key and body for trace ids: the time
// and a hash of the ids, so every request is its own marker (the archiver
// records done markers by name; a retried sweep's extra marker is cheap).
func reexportMarker(prefix string, ids []string, now time.Time) (string, []byte) {
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	body := []byte(strings.Join(sorted, "\n") + "\n")
	sum := sha256.Sum256(body)
	return prefix + "_reexport/" + now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(sum[:8]) + ".tsv", body
}
