package types

import (
	"errors"
	"strings"
	"time"
)

// Province side of the federation (plan:
// docs/plans/2026-11-09-multi-server-federation-plan.md §4): this server
// asks an upstream (central) server for national legal text and copies its
// legal catalogue down. Nothing here is used by a server without an
// upstream.

// System settings of the province side. An empty URL means "no upstream":
// the server behaves exactly as a standalone one.
const (
	// FederationUpstreamURLSetting is the base URL of the upstream server,
	// e.g. "https://central.example:8080" (the client appends
	// /api/v1/federation/...).
	FederationUpstreamURLSetting = "federation.upstream_url"
	// FederationUpstreamKeySetting is the API key the upstream issued to
	// this server (capability "federation"); stored masked.
	FederationUpstreamKeySetting = "federation.upstream_key"
	// FederationUpstreamTimeoutSetting is the time one search or read may
	// take before the turn goes on without the upstream, in milliseconds.
	FederationUpstreamTimeoutSetting = "federation.upstream_timeout_ms"
	// FederationUpstreamTimeoutDefaultMS is its built-in default: one
	// federation search over the full national corpus costs 4–5 s on the
	// central server (BM25 + rerank + name lookups), so 10 s leaves room.
	FederationUpstreamTimeoutDefaultMS = 10000
)

// FederationUpstreamIDPrefix marks an id (chunk, knowledge, knowledge base)
// that lives on the upstream server. Ids of this server never start with
// it (they are UUIDs), so one prefix check routes a read to the upstream.
const FederationUpstreamIDPrefix = "tw-"

// IsFederationUpstreamID reports whether id names an upstream object.
func IsFederationUpstreamID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), FederationUpstreamIDPrefix)
}

// FederationUpstreamID returns id with the upstream prefix (idempotent;
// "" stays "").
func FederationUpstreamID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || IsFederationUpstreamID(id) {
		return id
	}
	return FederationUpstreamIDPrefix + id
}

// FederationRemoteID strips the upstream prefix: the id as the upstream
// server knows it.
func FederationRemoteID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), FederationUpstreamIDPrefix)
}

var (
	// ErrFederationUpstreamDisabled: no upstream is configured.
	ErrFederationUpstreamDisabled = errors.New("federation: no upstream server configured")
	// ErrFederationUpstreamUnavailable: the upstream is configured but
	// could not answer (timeout, transport error, 5xx, 429, open circuit,
	// contract mismatch). Callers go on without it and MUST surface the
	// fact to the user; errors.Is matches wrapped causes.
	ErrFederationUpstreamUnavailable = errors.New("federation: upstream server unavailable")
)

// FederationUpstreamBreakerWindow is how long the upstream client's circuit
// stays open after repeated failures; GET /upstream/status also waits this
// long after a failure before it starts a background health probe.
const FederationUpstreamBreakerWindow = 30 * time.Second

// FederationUpstreamStatus is what this server knows about its link to the
// upstream, for the SuperAdmin status page and the chat banner.
type FederationUpstreamStatus struct {
	// Configured: an upstream URL and key are set.
	Configured bool   `json:"configured"`
	URL        string `json:"url,omitempty"`
	// LastOKAt / LastErrorAt are the last successful and failed calls.
	LastOKAt    *time.Time `json:"last_ok_at,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	// LastErrorKind classifies LastError (FederationErrKeyRejected, …).
	LastErrorKind string `json:"last_error_kind,omitempty"`
	// CircuitOpen: recent calls failed in a row; calls are skipped until
	// RetryAt.
	CircuitOpen bool       `json:"circuit_open"`
	RetryAt     *time.Time `json:"retry_at,omitempty"`
	// ContractVersion / ServerVersion as last reported by the upstream.
	ContractVersion int    `json:"contract_version,omitempty"`
	ServerVersion   string `json:"server_version,omitempty"`
}
