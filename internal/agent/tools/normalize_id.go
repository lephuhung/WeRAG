package tools

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

// maxToolCallIDLen is the maximum allowed length for a tool call ID.
// Some providers return very long IDs; others return empty ones.
const maxToolCallIDLen = 64

// validIDChars matches only alphanumeric and common safe characters.
var validIDChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// NormalizeToolCallID normalizes a tool call ID for cross-provider compatibility.
//
// Different LLM providers return IDs in different formats:
//   - OpenAI: "call_abc123" (well-formed)
//   - Some providers: "" (empty)
//   - Some providers: very long UUIDs or random strings
//   - Some providers: IDs with special characters
//
// This function ensures IDs are:
//   - Non-empty (generates deterministic ID from tool name + index if empty)
//   - Within length limits (truncated with hash suffix if too long)
//   - Alphanumeric-safe (special characters replaced)
func NormalizeToolCallID(id string, toolName string, index int) string {
	id = strings.TrimSpace(id)

	// Generate deterministic ID if empty
	if id == "" {
		hash := sha256.Sum256([]byte(fmt.Sprintf("%s_%d", toolName, index)))
		id = fmt.Sprintf("call_%x", hash[:6])
	}

	// Remove unsafe characters
	id = validIDChars.ReplaceAllString(id, "_")

	// Truncate if too long, preserving uniqueness with hash suffix
	if len(id) > maxToolCallIDLen {
		hash := sha256.Sum256([]byte(id))
		suffix := fmt.Sprintf("_%x", hash[:4])
		id = id[:maxToolCallIDLen-len(suffix)] + suffix
	}

	return id
}

// upstreamUUIDShape matches a bare UUID (any case), the shape of every id
// the upstream server issues.
var upstreamUUIDShape = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// upstreamIDRest matches what may follow the prefix: an id of letters,
// digits, dashes and underscores.
var upstreamIDRest = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]*$`)

// NormalizeUpstreamID repairs an upstream id ("tw-<uuid>") the model
// mangled and reports whether id names an upstream object at all. Repairs:
// surrounding whitespace and quotes, the prefix in any case ("TW-",
// "Tw-"), a lost or replaced dash ("tw<uuid>", "tw_<uuid>", "tw:<uuid>",
// "tw <uuid>", an en dash), and an upper-case UUID (the upstream issues
// lower case). Without a separator the rest must be a whole UUID, so
// ordinary words ("twelve") are never taken for upstream ids. Local ids
// never start with the prefix (they are UUIDs, hex only).
func NormalizeUpstreamID(id string) (string, bool) {
	s := strings.Trim(strings.TrimSpace(id), "\"'`")
	if len(s) < 3 || !strings.EqualFold(s[:2], "tw") {
		return id, false
	}
	rest := s[2:]
	separated := false
	for _, sep := range []string{"-", "_", ":", " ", "–", "—"} {
		if strings.HasPrefix(rest, sep) {
			rest = strings.TrimSpace(strings.TrimPrefix(rest, sep))
			separated = true
			break
		}
	}
	switch {
	case upstreamUUIDShape.MatchString(rest):
		rest = strings.ToLower(rest)
	case !separated || !upstreamIDRest.MatchString(rest):
		return id, false
	}
	return types.FederationUpstreamIDPrefix + rest, true
}
