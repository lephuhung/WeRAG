package mcpserver

import (
	"context"
	"regexp"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

var askOrWiki = regexp.MustCompile(`(?i)\bask\b|wiki`)

func initializeParams() map[string]any {
	return map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "1"},
	}
}

func instructionsOf(t *testing.T, resp map[string]any) string {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	s, _ := result["instructions"].(string)
	return s
}

// newOrgEngine serves an organization endpoint: endpoint in context, no
// personal token (what MCPEndpointAuth leaves).
func newOrgEngine(t *testing.T, ep *types.MCPEndpoint) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &recordingEndpointRepo{touched: make(chan string, 8)}
	srv := NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, repo, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.POST("/mcp", func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.MCPEndpointContextKey, ep)
		ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(7))
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}, gin.WrapH(srv.Handler()))
	return r
}

func TestPersonalInitializeHasPersonalInstructions(t *testing.T) {
	ep := types.MCPUserTokenEndpoint(&types.MCPUserToken{ID: "tok-1"}, 7)
	r, _, _ := newPersonalEngine(t, ep)
	got := instructionsOf(t, personalRPC(t, r, "initialize", initializeParams()))
	if got != personalServerInstructions {
		t.Fatalf("personal instructions = %q", got)
	}
	if askOrWiki.MatchString(got) {
		t.Fatalf("personal instructions mention ask/wiki: %q", got)
	}
	for _, name := range types.MCPPersonalTools() {
		if !regexp.MustCompile(`\b` + name + `\b`).MatchString(got) {
			t.Fatalf("personal instructions do not name %s", name)
		}
	}
}

func TestOrgInitializeInstructionsUnchanged(t *testing.T) {
	ep := &types.MCPEndpoint{ID: "ep-1", TenantID: 7, Enabled: true, Tools: types.StringArray(types.DefaultMCPEndpointTools())}
	got := instructionsOf(t, personalRPC(t, newOrgEngine(t, ep), "initialize", initializeParams()))
	if got != serverInstructions {
		t.Fatalf("org instructions changed: %q", got)
	}
}

// No personal tool may be advertised as destructive; mcp-go defaults an
// unset destructiveHint to true.
func TestPersonalToolsAdvertisedReadOnly(t *testing.T) {
	ep := types.MCPUserTokenEndpoint(&types.MCPUserToken{ID: "tok-1"}, 7)
	r, _, _ := newPersonalEngine(t, ep)
	resp := personalRPC(t, r, "tools/list", map[string]any{})
	list, _ := resp["result"].(map[string]any)["tools"].([]any)
	if len(list) != len(types.MCPPersonalTools()) {
		t.Fatalf("got %d tools", len(list))
	}
	for _, raw := range list {
		tool := raw.(map[string]any)
		ann, _ := tool["annotations"].(map[string]any)
		if ann["readOnlyHint"] != true || ann["destructiveHint"] != false {
			t.Fatalf("%v annotations = %v", tool["name"], ann)
		}
	}
}

// Across the shared catalogue, a read-only tool is never also destructive,
// and the write tools keep their destructive hint.
func TestCatalogueReadOnlyToolsNotDestructive(t *testing.T) {
	srv := NewServer(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	destructive := map[string]bool{}
	for _, def := range types.MCPEndpointToolCatalog() {
		destructive[def.Name] = def.Destructive
	}
	for _, st := range srv.toolCatalog() {
		a := st.Tool.Annotations
		ro := a.ReadOnlyHint != nil && *a.ReadOnlyHint
		de := a.DestructiveHint == nil || *a.DestructiveHint
		if ro && de {
			t.Errorf("%s is read-only but advertised destructive", st.Tool.Name)
		}
		if destructive[st.Tool.Name] && (ro || !de) {
			t.Errorf("write tool %s lost its destructive hint", st.Tool.Name)
		}
	}
}
