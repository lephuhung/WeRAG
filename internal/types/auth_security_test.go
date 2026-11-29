package types

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8(t *testing.T) {
	if got := TruncateUTF8("abc", 5); got != "abc" {
		t.Fatalf("short: %q", got)
	}
	// "ạ" is 3 bytes: a cut inside it backs off to the rune start
	if got := TruncateUTF8("aạb", 3); got != "a" {
		t.Fatalf("mid-rune: %q", got)
	}
	if got := TruncateUTF8("aạb", 4); got != "aạ" {
		t.Fatalf("rune end: %q", got)
	}
}

func TestWithClientInfoCleansUserAgent(t *testing.T) {
	ua := "Mozilla\xff\xfe/5.0 " + strings.Repeat("ạ", 400)
	info := ClientInfoFromContext(WithClientInfo(context.Background(), ClientInfo{UserAgent: ua, IP: " 10.0.0.1 "}))
	if !utf8.ValidString(info.UserAgent) || len(info.UserAgent) > ClientUserAgentMaxLen {
		t.Fatalf("user agent not cleaned: valid=%v len=%d", utf8.ValidString(info.UserAgent), len(info.UserAgent))
	}
	if !strings.HasPrefix(info.UserAgent, "Mozilla/5.0") || info.IP != "10.0.0.1" {
		t.Fatalf("got %q %q", info.UserAgent[:12], info.IP)
	}
}

func TestNetworkKey(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7":                   "203.0.113.7",
		"::ffff:203.0.113.7":            "203.0.113.7",
		"2001:db8:1:2:aaaa:bbbb:cccc:1": "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::9":          "2001:db8:1:2::/64",
		"":                              "",
		"not-an-ip":                     "not-an-ip",
	}
	for in, want := range cases {
		if got := NetworkKey(in); got != want {
			t.Errorf("NetworkKey(%q) = %q, want %q", in, got, want)
		}
	}
}
