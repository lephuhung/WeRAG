package interfaces

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// FederationSyncService copies the upstream server's legal catalogue down
// (documents, relations, holdings) into the upstream-origin rows of this
// server's catalogue: nightly, once after boot when no sync ever
// succeeded, and on demand. Exactly one run at a time across replicas.
type FederationSyncService interface {
	// Run runs one sync in the caller's goroutine. trigger is one of
	// types.FederationSyncTrigger*; force applies a snapshot the shrink
	// guard would refuse. Returns types.ErrFederationSyncRunning while
	// another run holds the lock. A run without an upstream configured
	// comes back with outcome skipped (not persisted).
	Run(ctx context.Context, trigger string, force bool) (*types.FederationSyncRun, error)
	// Start runs a manual sync in the background and returns the state at
	// once (Running true). types.ErrFederationSyncRunning while another
	// run holds the lock, types.ErrFederationUpstreamDisabled without an
	// upstream.
	Start(ctx context.Context, force bool) (*types.FederationSyncState, error)
	// State returns the persisted runs and whether one is running now.
	State(ctx context.Context) (*types.FederationSyncState, error)
	// StartScheduler starts the nightly / after-boot loop; stop ends it.
	StartScheduler() (stop func())
}
