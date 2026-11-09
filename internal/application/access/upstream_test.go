package access

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tencent/WeKnora/internal/types"
)

// The upstream corpus has the readers of the platform public bases: a
// signed-in Guest of the public portal reads it (as on the central server),
// machine identities other than the platform tenant do not.
func TestCanReadUpstreamCorpus(t *testing.T) {
	portal := context.WithValue(context.Background(), types.TenantInfoContextKey,
		&types.Tenant{ID: 10012, Kind: types.TenantKindPublicPortal})
	guest := types.Caller{TenantID: 10012, UserID: "guest-1"}
	assert.True(t, IsPublicPortalGuest(portal, guest))
	assert.True(t, CanReadUpstreamCorpus(portal, guest))
	assert.True(t, CanReadUpstreamCorpus(context.Background(), types.Caller{TenantID: 7, UserID: "u-1", Role: types.TenantRoleMember}))

	assert.False(t, CanReadUpstreamCorpus(portal, types.Caller{TenantID: 10012}), "no user")
	assert.False(t, CanReadUpstreamCorpus(types.WithTenantAPIKeyScope(portal, types.TenantAPIKeyScope{KeyID: 1}),
		types.Caller{TenantID: 10012, UserID: "guest-1"}), "an API key is no Guest")
	assert.False(t, CanReadUpstreamCorpus(context.Background(), types.Caller{TenantID: 7}), "other tenant's machine principal")
}
