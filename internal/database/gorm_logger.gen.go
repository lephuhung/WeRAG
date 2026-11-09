// File name: this file is hand-written and maintained like any other; it is
// NOT the output of a generator. It is named *.gen.go on purpose: GORM's
// logger prints the caller of a SQL line by walking the stack to the first
// frame outside GORM's own sources whose file does not end in ".gen.go"
// (gorm.io/gorm/utils.CallerFrame). queryRedactingLogger.Trace sits on that
// stack between GORM and the wrapped logger; under any other file name every
// slow-SQL / error line would name this file instead of the repository line
// that ran the query. Keep the wrapper (and only it) in this file, and keep
// the suffix. No tooling in this repo treats *.gen.go specially (checked:
// Makefile, scripts/, scripts/git-hooks, .golangci.yml, .gitattributes).
// TestQueryRedactingLoggerKeepsCallSite guards the behaviour.

package database

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	gormlogger "gorm.io/gorm/logger"
)

// RedactedSQLNote replaces the SQL text in GORM log lines of a request whose
// query must not be logged (types.WithQueryLogRedacted).
const RedactedSQLNote = "[SQL ẩn: câu truy vấn của máy chủ liên kết chỉ ghi ở mức debug]"

// queryRedactingLogger wraps GORM's logger. For a request marked by
// types.WithQueryLogRedacted (a federation peer's search) the SQL line —
// slow-query warning, error or a .Debug() trace — keeps the duration, row
// count and caller but not the statement, whose parameters carry the
// citizen's question. Unmarked requests log exactly as the wrapped logger.
type queryRedactingLogger struct {
	gormlogger.Interface
}

// NewQueryRedactingLogger wraps base (gormlogger.Default when nil).
func NewQueryRedactingLogger(base gormlogger.Interface) gormlogger.Interface {
	if base == nil {
		base = gormlogger.Default
	}
	return queryRedactingLogger{Interface: base}
}

// LogMode keeps the wrapper when GORM changes the level (db.Debug()).
func (l queryRedactingLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	return queryRedactingLogger{Interface: l.Interface.LogMode(level)}
}

// Trace hides the statement of a redacted request and forwards the rest.
func (l queryRedactingLogger) Trace(
	ctx context.Context, begin time.Time, fc func() (string, int64), err error,
) {
	if !types.QueryLogRedacted(ctx) {
		l.Interface.Trace(ctx, begin, fc, err)
		return
	}
	l.Interface.Trace(ctx, begin, func() (string, int64) {
		_, rows := fc()
		return RedactedSQLNote, rows
	}, err)
}
