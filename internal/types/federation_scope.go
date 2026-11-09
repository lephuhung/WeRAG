package types

import "context"

// noUpstreamFanOutKey marks a request that must never ask the upstream
// server (federation): a call served for a peer server or an MCP client.
// Each server has at most one upstream and the central server has none, but
// a misconfigured pair pointing at each other would otherwise loop.
type noUpstreamFanOutKey struct{}

// WithNoUpstreamFanOut marks ctx: nothing under it asks the upstream.
func WithNoUpstreamFanOut(ctx context.Context) context.Context {
	return context.WithValue(ctx, noUpstreamFanOutKey{}, true)
}

// NoUpstreamFanOut reports whether ctx was marked by WithNoUpstreamFanOut.
func NoUpstreamFanOut(ctx context.Context) bool {
	v, _ := ctx.Value(noUpstreamFanOutKey{}).(bool)
	return v
}
