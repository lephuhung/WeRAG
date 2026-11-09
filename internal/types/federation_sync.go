package types

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Province side of the federation, continued (federation_upstream.go): the
// error classes of the upstream client, the catalogue sync and its state.

// FederationSyncTimeSetting is the Vietnam-time clock ("HH:MM") of the
// nightly catalogue sync; the central importer runs at 02:30.
const (
	FederationSyncTimeSetting = "federation.sync_time"
	FederationSyncTimeDefault = "04:00"
	// FederationSyncStateKey is the system_settings row holding the last
	// sync runs (FederationSyncState). Internal: not in the settings
	// registry, so the settings API neither lists nor writes it.
	FederationSyncStateKey = "federation.sync_state"
)

// Kinds of upstream failures (FederationUpstreamError.Kind,
// FederationUpstreamStatus.LastErrorKind).
const (
	// FederationErrNetwork: the connection failed (refused, DNS, TLS, reset).
	FederationErrNetwork = "network"
	// FederationErrTimeout: no answer within the timeout.
	FederationErrTimeout = "timeout"
	// FederationErrServer: the upstream answered 5xx.
	FederationErrServer = "server_error"
	// FederationErrRateLimited: the upstream answered 429.
	FederationErrRateLimited = "rate_limited"
	// FederationErrKeyRejected: the upstream answered 401/403: the key is
	// wrong, revoked or lacks the federation capability.
	FederationErrKeyRejected = "key_rejected"
	// FederationErrBadResponse: the body was not the contract (not JSON,
	// no envelope, no contract_version, a redirect).
	FederationErrBadResponse = "bad_response"
	// FederationErrCircuitOpen: recent calls failed in a row; the call was
	// not attempted.
	FederationErrCircuitOpen = "circuit_open"
	// FederationErrClient: another 4xx (bad request, not found). The
	// upstream is reachable; the error does not match
	// ErrFederationUpstreamUnavailable.
	FederationErrClient = "client_error"
)

// FederationUpstreamError is an error of a call to the upstream. Kinds
// other than FederationErrClient unwrap to ErrFederationUpstreamUnavailable.
// Message never carries the API key.
type FederationUpstreamError struct {
	Kind string
	// Status is the HTTP status when the upstream answered (0 otherwise).
	Status  int
	Message string
}

func (e *FederationUpstreamError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("federation upstream %s (HTTP %d): %s", e.Kind, e.Status, e.Message)
	}
	return fmt.Sprintf("federation upstream %s: %s", e.Kind, e.Message)
}

// Unwrap makes errors.Is(err, ErrFederationUpstreamUnavailable) hold for
// every kind but a plain client error.
func (e *FederationUpstreamError) Unwrap() error {
	if e.Kind == FederationErrClient {
		return nil
	}
	return ErrFederationUpstreamUnavailable
}

// Triggers of a catalogue sync run.
const (
	FederationSyncTriggerManual  = "manual"
	FederationSyncTriggerNightly = "nightly"
	FederationSyncTriggerBoot    = "boot"
)

// Outcomes of a catalogue sync run.
const (
	// FederationSyncSucceeded: the snapshot was applied.
	FederationSyncSucceeded = "succeeded"
	// FederationSyncFailed: download or apply failed; nothing applied.
	FederationSyncFailed = "failed"
	// FederationSyncRefused: the shrink guard refused the snapshot (run
	// again with force to apply it).
	FederationSyncRefused = "refused"
	// FederationSyncSkipped: no upstream configured.
	FederationSyncSkipped = "skipped"
)

// FederationSyncCounts are row counts of the three catalogue snapshots.
type FederationSyncCounts struct {
	Documents int64 `json:"documents"`
	Relations int64 `json:"relations"`
	Holdings  int64 `json:"holdings"`
}

// FederationSyncUpstream is what the upstream reported during a run.
type FederationSyncUpstream struct {
	ContractVersion    int                  `json:"contract_version"`
	ServerVersion      string               `json:"server_version,omitempty"`
	ServerCommit       string               `json:"server_commit,omitempty"`
	CatalogueUpdatedAt *time.Time           `json:"catalogue_updated_at,omitempty"`
	Counts             FederationSyncCounts `json:"counts"`
}

// FederationSyncRun is the record of one catalogue sync.
type FederationSyncRun struct {
	Trigger    string     `json:"trigger"`
	Force      bool       `json:"force,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Outcome    string     `json:"outcome"`
	// Error is the Vietnamese reason of a failed, refused or skipped run;
	// ErrorKind the upstream failure class when the upstream was at fault.
	Error     string `json:"error,omitempty"`
	ErrorKind string `json:"error_kind,omitempty"`
	// Attempts is the number of downloads (2 when the counts moved).
	Attempts   int                      `json:"attempts"`
	Downloaded FederationSyncCounts     `json:"downloaded"`
	Upstream   *FederationSyncUpstream  `json:"upstream,omitempty"`
	Stats      *LegalUpstreamApplyStats `json:"stats,omitempty"`
	// RequestsClosed counts this server's open document requests closed
	// because the upstream now holds the document.
	RequestsClosed int `json:"requests_closed,omitempty"`
}

// FederationSyncState is the persisted sync state (FederationSyncStateKey).
type FederationSyncState struct {
	LastRun *FederationSyncRun `json:"last_run,omitempty"`
	// LastSuccess is the last run that applied a snapshot.
	LastSuccess *FederationSyncRun `json:"last_success,omitempty"`
	// LastNightlySlot is the scheduled time of the last nightly run started.
	LastNightlySlot *time.Time `json:"last_nightly_slot,omitempty"`
	// Running is live (not persisted): a run holds the sync lock on some
	// replica. RunningSince is known only on the replica running it.
	Running      bool       `json:"running"`
	RunningSince *time.Time `json:"running_since,omitempty"`
}

// ParseFederationSyncTime reads an "HH:MM" clock.
func ParseFederationSyncTime(v string) (hour, minute int, err error) {
	v = strings.TrimSpace(v)
	t, err := time.Parse("15:04", v)
	if err != nil || len(v) != 5 {
		return 0, 0, fmt.Errorf("giờ đồng bộ phải có dạng HH:MM, ví dụ 04:00")
	}
	return t.Hour(), t.Minute(), nil
}

// LegalRequestDetailUpstream is the Detail key of a document request
// holding what the upstream answered when the request was forwarded
// (FederationRequestForward).
const LegalRequestDetailUpstream = "upstream"

// FederationRequestForward is the Detail[LegalRequestDetailUpstream] value.
type FederationRequestForward struct {
	// Status is the upstream's answer (FederationRequestRecorded, …) or
	// "error" when the call failed.
	Status      string    `json:"status"`
	ForwardedAt time.Time `json:"forwarded_at"`
	// Error / ErrorKind describe a failed call.
	Error     string `json:"error,omitempty"`
	ErrorKind string `json:"error_kind,omitempty"`
	// RequestCount is the upstream queue's count for the number.
	RequestCount int `json:"request_count,omitempty"`
	// HeldAt is set by the catalogue sync when the upstream's holdings
	// came to include the document (the request was then closed).
	HeldAt *time.Time `json:"held_at,omitempty"`
}

// ParseFederationUpstreamURL validates an upstream base URL: http or https, a host,
// no credentials, query or fragment; an optional base path is kept.
func ParseFederationUpstreamURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("địa chỉ máy chủ cấp trên không hợp lệ")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("địa chỉ máy chủ cấp trên phải bắt đầu bằng http:// hoặc https://")
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("địa chỉ máy chủ cấp trên thiếu tên máy")
	}
	if u.User != nil {
		return nil, errors.New("không ghi tài khoản hay mật khẩu trong địa chỉ máy chủ cấp trên; dùng khoá API")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("địa chỉ máy chủ cấp trên chỉ gồm giao thức, tên máy, cổng và đường dẫn gốc (nếu có)")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if strings.Contains(u.Path, "/api/v1/federation") {
		return nil, errors.New("chỉ nhập địa chỉ gốc của máy chủ cấp trên, không kèm /api/v1/federation")
	}
	u.RawPath = ""
	return u, nil
}

// ErrFederationSyncRunning: a catalogue sync is already running (on this or
// another replica).
var ErrFederationSyncRunning = errors.New("đang đồng bộ danh mục từ máy chủ cấp trên; thử lại khi lượt hiện tại xong")
