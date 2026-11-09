package database

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func newTestGormLogger(buf *bytes.Buffer) gormlogger.Interface {
	return NewQueryRedactingLogger(gormlogger.New(log.New(buf, "", 0), gormlogger.Config{
		SlowThreshold: 200 * time.Millisecond,
		LogLevel:      gormlogger.Warn,
		Colorful:      false,
	}))
}

const secretSQL = `SELECT * FROM "embeddings" WHERE content ||| 'Người được trợ giúp pháp lý gồm những ai?'`

func slowTrace(l gormlogger.Interface, ctx context.Context) {
	l.Trace(ctx, time.Now().Add(-time.Second), func() (string, int64) { return secretSQL, 250 }, nil)
}

func TestQueryRedactingLoggerHidesSlowSQLOfRedactedRequest(t *testing.T) {
	var buf bytes.Buffer
	slowTrace(newTestGormLogger(&buf), types.WithQueryLogRedacted(context.Background()))
	out := buf.String()
	if strings.Contains(out, "trợ giúp") || strings.Contains(out, "embeddings") {
		t.Fatalf("slow SQL of a redacted request leaked the statement:\n%s", out)
	}
	for _, want := range []string{"SLOW SQL", "rows:250", RedactedSQLNote} {
		if !strings.Contains(out, want) {
			t.Fatalf("slow SQL line should keep %q:\n%s", want, out)
		}
	}
}

func TestQueryRedactingLoggerKeepsDebugModeRedacted(t *testing.T) {
	var buf bytes.Buffer
	l := newTestGormLogger(&buf).LogMode(gormlogger.Info) // what db.Debug() does
	l.Trace(types.WithQueryLogRedacted(context.Background()), time.Now(),
		func() (string, int64) { return secretSQL, 3 }, nil)
	if out := buf.String(); strings.Contains(out, "trợ giúp") || !strings.Contains(out, RedactedSQLNote) {
		t.Fatalf("debug trace of a redacted request:\n%s", out)
	}
}

func TestQueryRedactingLoggerUnmarkedRequestUnchanged(t *testing.T) {
	var got, want bytes.Buffer
	slowTrace(newTestGormLogger(&got), context.Background())
	slowTrace(gormlogger.New(log.New(&want, "", 0), gormlogger.Config{
		SlowThreshold: 200 * time.Millisecond, LogLevel: gormlogger.Warn,
	}), context.Background())
	if !strings.Contains(got.String(), "trợ giúp") {
		t.Fatalf("unmarked slow SQL must keep the statement:\n%s", got.String())
	}
	// Same output except the elapsed time: the first line carries the caller
	// ("file:line SLOW SQL >= …") and must match exactly — both traces run
	// from the same line of slowTrace, so a wrapper frame showing up as the
	// caller would differ here.
	firstLine := func(s string) string { return strings.SplitN(s, "\n", 2)[0] }
	if firstLine(got.String()) != firstLine(want.String()) ||
		!strings.Contains(firstLine(got.String()), "gorm_logger_test.go:") {
		t.Fatalf("unmarked caller line changed:\n got %q\nwant %q", firstLine(got.String()), firstLine(want.String()))
	}
	tail := func(s string) string { return s[strings.Index(s, "[rows"):] }
	if tail(got.String()) != tail(want.String()) {
		t.Fatalf("unmarked line changed:\n got %s\nwant %s", got.String(), want.String())
	}
}

// Through a real *gorm.DB the slow-SQL line names the line of THIS file that
// ran the query — for an unmarked request and for a redacted one (statement
// hidden, caller intact) — not the wrapper.
func TestQueryRedactingLoggerKeepsCallSite(t *testing.T) {
	var buf bytes.Buffer
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: NewQueryRedactingLogger(gormlogger.New(log.New(&buf, "", 0), gormlogger.Config{
			SlowThreshold: time.Nanosecond, LogLevel: gormlogger.Warn,
		})),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE notes (body TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"unmarked", context.Background()},
		{"redacted", types.WithQueryLogRedacted(context.Background())},
	} {
		buf.Reset()
		var n int64
		_, file, line, _ := runtime.Caller(0)
		db.WithContext(tc.ctx).Raw("SELECT count(*) FROM notes WHERE body = ?", "trợ giúp pháp lý").Scan(&n) // call site: line+1
		out := buf.String()
		want := fmt.Sprintf("%s:%d", file, line+1)
		if !strings.Contains(out, "SLOW SQL") || !strings.HasPrefix(out, want+" ") {
			t.Fatalf("%s: caller should be %s:\n%s", tc.name, want, out)
		}
		if strings.Contains(out, "gorm_logger") && !strings.Contains(out, "gorm_logger_test.go") {
			t.Fatalf("%s: the wrapper shows as caller:\n%s", tc.name, out)
		}
		hidden := !strings.Contains(out, "trợ giúp") && strings.Contains(out, RedactedSQLNote)
		if hidden != (tc.name == "redacted") {
			t.Fatalf("%s: statement hidden = %v:\n%s", tc.name, hidden, out)
		}
	}
}
