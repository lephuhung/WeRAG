package types

import (
	"context"
	"fmt"
	"unicode/utf8"
)

type queryLogRedactedKey struct{}

// WithQueryLogRedacted marks a request whose search query must not appear
// in info/warn/error logs: a federation peer's query (the plan logs its
// text at debug level only). LoggableQuery then prints the length instead.
func WithQueryLogRedacted(ctx context.Context) context.Context {
	return context.WithValue(ctx, queryLogRedactedKey{}, true)
}

// QueryLogRedacted reports whether ctx was marked by WithQueryLogRedacted.
func QueryLogRedacted(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(queryLogRedactedKey{}).(bool)
	return v
}

// LoggableQuery returns q unchanged, or "<N ký tự>" when ctx is marked by
// WithQueryLogRedacted. Unmarked requests log exactly as before.
func LoggableQuery(ctx context.Context, q string) string {
	if !QueryLogRedacted(ctx) {
		return q
	}
	return fmt.Sprintf("<%d ký tự>", utf8.RuneCountInString(q))
}
