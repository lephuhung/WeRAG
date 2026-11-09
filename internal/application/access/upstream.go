package access

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// CanReadUpstreamCorpus reports whether caller may read the upstream
// (central) server's corpus through this server: the national counterpart
// of the platform public knowledge bases, so the same readers. Humans
// (Guests of the public portal included) and SuperAdmins read public bases;
// a machine principal does only as the platform tenant (decideMachineKB),
// so API keys of other tenants are denied.
func CanReadUpstreamCorpus(ctx context.Context, caller types.Caller) bool {
	caller = caller.Normalize()
	if IsExplicitHumanSuperAdmin(ctx, caller) || IsAuthenticatedHuman(ctx, caller) {
		return true
	}
	return caller.TenantID != 0 && caller.TenantID == types.PlatformTenantID
}
