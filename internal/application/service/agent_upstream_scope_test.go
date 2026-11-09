package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// enabledUpstream is the disabled placeholder reporting an upstream: only
// Enabled matters to tool registration.
type enabledUpstream struct{ interfaces.FederationUpstream }

func (enabledUpstream) Enabled(context.Context) bool { return true }

func TestCoversPlatformPublicClass(t *testing.T) {
	human := types.WithCaller(context.Background(), types.Caller{TenantID: 7, UserID: "u-1", Role: types.TenantRoleMember})
	agent := func(mode string, onlyMentioned bool) *types.CustomAgent {
		return &types.CustomAgent{Config: types.CustomAgentConfig{KBSelectionMode: mode, RetrieveKBOnlyWhenMentioned: onlyMentioned}}
	}
	keyCtx := types.WithTenantAPIKeyScope(human, types.TenantAPIKeyScope{KeyID: 1, KnowledgeBaseIDs: []string{"kb-1"}})
	cases := []struct {
		name string
		ctx  context.Context
		req  *types.QARequest
		want bool
	}{
		{"public mode", human, &types.QARequest{CustomAgent: agent(types.KBSelectionModePublic, false)}, true},
		{"public mode, documents mention (ignored by public scope)", human,
			&types.QARequest{CustomAgent: agent(types.KBSelectionModePublic, false), KnowledgeIDs: []string{"k"}}, true},
		{"public mode narrowed to bases", human,
			&types.QARequest{CustomAgent: agent(types.KBSelectionModePublic, false), KnowledgeBaseIDs: []string{"kb-1"}}, false},
		{"all mode", human, &types.QARequest{CustomAgent: agent("all", false)}, true},
		{"all mode with a mention", human,
			&types.QARequest{CustomAgent: agent("all", false), KnowledgeIDs: []string{"k"}}, false},
		{"all mode with a tag", human,
			&types.QARequest{CustomAgent: agent("all", false), TagScopes: []types.TagScope{{KnowledgeBaseID: "kb", TagIDs: []string{"t"}}}}, false},
		{"all mode, retrieve only when mentioned", human, &types.QARequest{CustomAgent: agent("all", true)}, false},
		{"selected mode", human, &types.QARequest{CustomAgent: agent("selected", false)}, false},
		{"none mode", human, &types.QARequest{CustomAgent: agent("none", false)}, false},
		{"no agent", human, &types.QARequest{}, false},
		{"KB-restricted API key", keyCtx, &types.QARequest{CustomAgent: agent(types.KBSelectionModePublic, false)}, false},
		{"anonymous", context.Background(), &types.QARequest{CustomAgent: agent(types.KBSelectionModePublic, false)}, false},
		{"MCP endpoint", types.WithNoUpstreamFanOut(human), &types.QARequest{CustomAgent: agent(types.KBSelectionModePublic, false)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, coversPlatformPublicClass(tc.ctx, tc.req))
		})
	}
}

// A province with no public base of its own still gets the knowledge tools
// when its turn covers the public class and an upstream is configured.
func TestAgentRegistersKnowledgeToolsForUpstreamOnlyScope(t *testing.T) {
	knowledgeTools := []string{tools.ToolSearchKnowledge, tools.ToolReadDocument, tools.ToolSearchDocumentSection}
	cases := []struct {
		name     string
		upstream interfaces.FederationUpstream
		class    bool
		want     bool
	}{
		{"upstream configured, public class", enabledUpstream{federation.NewUpstream(nil)}, true, true},
		{"upstream configured, hand-picked scope", enabledUpstream{federation.NewUpstream(nil)}, false, false},
		{"disabled placeholder", federation.NewUpstream(nil), true, false},
		{"no upstream", nil, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry := tools.NewToolRegistry()
			svc := &agentService{upstream: tc.upstream}
			config := &types.AgentConfig{
				AllowedTools:     []string{tools.ToolSearchKnowledge, tools.ToolReadDocument},
				PublicClassScope: tc.class,
			}
			require.NoError(t, svc.registerTools(t.Context(), registry, config, nil, nil, "s"))
			for _, name := range knowledgeTools {
				_, err := registry.GetTool(name)
				assert.Equal(t, tc.want, err == nil, name)
			}
		})
	}
}
