package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	agenttools "github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type parityUpstream struct {
	interfaces.FederationUpstream
	resp *types.FederationSearchResponse
}

func (u *parityUpstream) Enabled(context.Context) bool { return true }
func (u *parityUpstream) Search(context.Context, *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	return u.resp, nil
}

type parityKB struct {
	interfaces.KnowledgeBaseService
}

// The quick-answer pipeline emits an upstream row's reference with
// agenttools.UpstreamReference; it must equal what the assistant path
// stores for the same row (search_knowledge → chunkRowsAsReferences), so
// the frontend needs one code path. Only the score differs by design (each
// path ranks on its own).
func TestUpstreamReferenceMatchesAssistantPath(t *testing.T) {
	src := types.FederationSearchResult{
		SearchResult: &types.SearchResult{
			ID: "c-u1", KnowledgeID: "k-u1", KnowledgeBaseID: "kb-central", KnowledgeTitle: "Luật Thuế",
			Content: "Điều 5. Thuế suất", ChunkIndex: 3, ChunkType: string(types.ChunkTypeText), Score: 0.7,
			ChunkMetadata: types.JSON(`{"legal":{"article":"5","source_doc_id":"12345"}}`),
		},
		Rank: 1, KnowledgeBaseName: "Văn bản trung ương", ModelContent: "Điều 5. Thuế suất mới",
		LegalDocumentID: "12345", LegalCite: "Điều 5", SourceURL: "https://vbpl.vn/12345",
	}
	up := &parityUpstream{resp: &types.FederationSearchResponse{Mode: "hybrid", Results: []types.FederationSearchResult{src}}}
	tool := agenttools.NewSearchKnowledgeTool(parityKB{}, nil, nil, nil, nil, nil).WithUpstream(up, true)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"thuế suất"}`))
	require.NoError(t, err)
	require.True(t, res.Success, res.Error)
	assistant := chunkRowsAsReferences(res.Data)
	require.Len(t, assistant, 1)

	pipeline := agenttools.UpstreamReference(agenttools.UpstreamSearchResult(&src), &src)
	a, p := *assistant[0], *pipeline
	a.Score, p.Score = 0, 0
	require.Equal(t, a, p)
	require.Equal(t, "upstream", p.KnowledgeSource)
	require.Equal(t, "tw-c-u1", p.ID)
}
