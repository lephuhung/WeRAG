package dto

import (
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTenantResponse_ViewerOmitsSecrets(t *testing.T) {
	tenant := sampleSecretTenant()
	body, err := json.Marshal(NewTenantResponse(viewerContext(), tenant))
	require.NoError(t, err)
	s := string(body)
	assert.NotContains(t, s, "tenant-api-key-123")
	assert.NotContains(t, s, "legacy-search-secret-999")
	assert.NotContains(t, s, "wk-app-secret-def")
	assert.NotContains(t, s, "parser-secret-123")
	assert.NotContains(t, s, "minio-secret-789")
	assert.NotContains(t, s, "web_search_config")
	assert.NotContains(t, s, "parser_engine_config")
	assert.NotContains(t, s, "storage_engine_config")
	assert.NotContains(t, s, "credentials")
}

func TestTenantResponse_AdminOmitsLegacyTenantAPIKey(t *testing.T) {
	tenant := sampleSecretTenant()
	body, err := json.Marshal(NewTenantResponse(adminContext(), tenant))
	require.NoError(t, err)
	s := string(body)
	assert.NotContains(t, s, `"api_key"`)
	assert.NotContains(t, s, "legacy-search-secret-999")
	assert.NotContains(t, s, "parser-secret-123")
	assert.Contains(t, s, "web_search_config")
}

func TestTenantResponse_AdminGetsRedactedIntegrationConfigs(t *testing.T) {
	tenant := sampleSecretTenant()
	resp := NewTenantResponse(adminContext(), tenant)
	require.NotNil(t, resp.WebSearchConfig)
	assert.Equal(t, types.RedactedSecretPlaceholder, resp.WebSearchConfig.ProxyURL)
	assert.Empty(t, resp.WebSearchConfig.APIKey)
	require.NotNil(t, resp.ParserEngineConfig)
	assert.Equal(t, types.RedactedSecretPlaceholder, resp.ParserEngineConfig.PaddleOCRVLAPIKey)
	require.NotNil(t, resp.StorageEngineConfig.MinIO)
	assert.Equal(t, types.RedactedSecretPlaceholder, resp.StorageEngineConfig.MinIO.SecretAccessKey)
}

func TestTenantResponse_MemberOmitsIntegrationConfigs(t *testing.T) {
	tenant := sampleSecretTenant()
	resp := NewTenantResponse(viewerContext(), tenant)
	assert.Nil(t, resp.WebSearchConfig)
	assert.Nil(t, resp.ParserEngineConfig)
	assert.Nil(t, resp.StorageEngineConfig)
}

func TestTenantResponsesCrossTenant_RedactsEvenForOwnerContext(t *testing.T) {
	tenant := sampleSecretTenant()
	body, err := json.Marshal(NewTenantResponsesCrossTenant([]*types.Tenant{tenant}))
	require.NoError(t, err)
	s := string(body)
	assert.NotContains(t, s, "tenant-api-key-123")
	assert.NotContains(t, s, "parser-secret-123")
}

func sampleSecretTenant() *types.Tenant {
	return &types.Tenant{
		ID:   42,
		Name: "tenant",
		WebSearchConfig: &types.WebSearchConfig{
			APIKey:   "legacy-search-secret-999",
			ProxyURL: "http://proxy.internal:8080",
		},
		Credentials: &types.CredentialsConfig{
			WeKnoraCloud: &types.WeKnoraCloudCredentials{
				AppID:     "wk-app-id-abc",
				AppSecret: "wk-app-secret-def",
			},
		},
		ParserEngineConfig: &types.ParserEngineConfig{
			PaddleOCRVLEndpoint: "http://vllm-ocr:8001/v1",
			PaddleOCRVLAPIKey:   "parser-secret-123",
		},
		StorageEngineConfig: &types.StorageEngineConfig{
			DefaultProvider: "minio",
			MinIO: &types.MinIOEngineConfig{
				AccessKeyID:     "minio-access-id",
				SecretAccessKey: "minio-secret-789",
			},
		},
	}
}

// Every member sees the MCP switch's state: their MCP page says whether
// their agent reaches the organization's knowledge bases.
func TestTenantResponse_MemberSeesMCPMemberKBAccess(t *testing.T) {
	tenant := sampleSecretTenant()
	tenant.MCPMemberKBAccess = true
	body, err := json.Marshal(NewTenantResponse(viewerContext(), tenant))
	require.NoError(t, err)
	assert.Contains(t, string(body), `"mcp_member_kb_access":true`)
	tenant.MCPMemberKBAccess = false
	body, err = json.Marshal(NewTenantResponse(viewerContext(), tenant))
	require.NoError(t, err)
	assert.Contains(t, string(body), `"mcp_member_kb_access":false`)
}
