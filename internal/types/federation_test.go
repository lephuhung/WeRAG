package types

import (
	"context"
	"testing"
)

func TestLoggableQuery(t *testing.T) {
	ctx := context.Background()
	if got := LoggableQuery(ctx, "thuế khoán"); got != "thuế khoán" {
		t.Fatalf("unmarked ctx changed the query: %q", got)
	}
	if got := LoggableQuery(WithQueryLogRedacted(ctx), "thuế khoán"); got != "<10 ký tự>" {
		t.Fatalf("redacted = %q", got)
	}
}

func TestFederationRelationCursorRoundTrip(t *testing.T) {
	c := FederationRelationCursor{FromID: "100", ToID: "101", Relation: "guides"}
	back, err := ParseFederationRelationCursor(c.Encode())
	if err != nil || back == nil || *back != c {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	if c, err := ParseFederationRelationCursor(""); c != nil || err != nil {
		t.Fatal("empty cursor is the start")
	}
	if _, err := ParseFederationRelationCursor("%%%"); err == nil {
		t.Fatal("garbage must fail")
	}
}
