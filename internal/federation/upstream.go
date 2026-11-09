// Package federation holds the province-side client of the federation API
// (interfaces.FederationUpstream): the HTTP calls to the upstream (central)
// server, error classification and a circuit breaker.
package federation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Call budgets. Search, read and requests use the timeout setting.
const (
	catalogueTimeout = 60 * time.Second
	healthTimeout    = 5 * time.Second
	// maxBodyBytes bounds one response (a 5000-row catalogue page is a few MB).
	maxBodyBytes = 64 << 20
	// maxErrorMessageRunes bounds an upstream error message kept in errors.
	maxErrorMessageRunes = 300
	apiPrefix            = "/api/v1/federation"
)

// Circuit breaker parameters.
const (
	breakerThreshold = 3
	breakerOpenFor   = types.FederationUpstreamBreakerWindow
)

type bypassKey struct{}

// WithBreakerBypass marks ctx so calls made with it are attempted even when
// the circuit is open: the manual connection test and the catalogue sync
// use it to check whether the upstream is back. Their outcome still feeds
// the breaker (a success closes it).
func WithBreakerBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, bypassKey{}, true)
}

func bypassBreaker(ctx context.Context) bool {
	v, _ := ctx.Value(bypassKey{}).(bool)
	return v
}

// settingsReader is the part of interfaces.SystemSettingService the client
// reads (live, on every call).
type settingsReader interface {
	GetString(ctx context.Context, key string, envName string, def string) string
	GetInt(ctx context.Context, key string, envName string, def int64) int64
}

// Upstream is the HTTP implementation of interfaces.FederationUpstream.
type Upstream struct {
	settings settingsReader
	client   *http.Client
	now      func() time.Time

	mu sync.Mutex
	// stateURL is the upstream the state below belongs to; a new URL
	// starts over.
	stateURL      string
	failures      int
	openUntil     time.Time
	probing       bool
	lastOK        *time.Time
	lastErr       *time.Time
	lastError     string
	lastErrorKind string
	contract      int
	serverVersion string
}

var _ interfaces.FederationUpstream = (*Upstream)(nil)

// NewUpstream returns the upstream client reading the federation.* settings.
func NewUpstream(settings interfaces.SystemSettingService) interfaces.FederationUpstream {
	return newUpstream(settings, time.Now)
}

func newUpstream(settings settingsReader, now func() time.Time) *Upstream {
	return &Upstream{settings: settings, client: newHTTPClient(), now: now}
}

// newHTTPClient is the client's own transport: the upstream sits on a VPN
// or private address, so no SSRF allow-list applies, and no proxy from the
// environment either (an egress proxy cannot reach the VPN). TLS is
// verified; redirects are followed only on the same host (the API key
// header would otherwise travel to another server).
func newHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

type config struct {
	base    *url.URL
	key     string
	timeout time.Duration
}

// config reads the settings; ok false when no upstream is configured.
func (u *Upstream) config(ctx context.Context) (config, bool) {
	if u == nil || u.settings == nil {
		return config{}, false
	}
	raw := strings.TrimSpace(u.settings.GetString(ctx, types.FederationUpstreamURLSetting, "", ""))
	key := strings.TrimSpace(u.settings.GetString(ctx, types.FederationUpstreamKeySetting, "", ""))
	if raw == "" || key == "" {
		return config{}, false
	}
	base, err := ParseUpstreamURL(raw)
	if err != nil {
		return config{}, false
	}
	return config{base: base, key: key, timeout: u.CallTimeout(ctx)}, true
}

// CallTimeout is the timeout one search, read or request is given
// (federation.upstream_timeout_ms, default
// types.FederationUpstreamTimeoutDefaultMS); callers that wait on a call in
// the background size their own wait from it.
func (u *Upstream) CallTimeout(ctx context.Context) time.Duration {
	if u == nil || u.settings == nil {
		return time.Duration(types.FederationUpstreamTimeoutDefaultMS) * time.Millisecond
	}
	ms := u.settings.GetInt(ctx, types.FederationUpstreamTimeoutSetting, "", types.FederationUpstreamTimeoutDefaultMS)
	if ms <= 0 {
		ms = types.FederationUpstreamTimeoutDefaultMS
	}
	return time.Duration(ms) * time.Millisecond
}

// ParseUpstreamURL validates an upstream base URL
// (types.ParseFederationUpstreamURL).
func ParseUpstreamURL(raw string) (*url.URL, error) { return types.ParseFederationUpstreamURL(raw) }

// Enabled reports whether an upstream URL and key are set.
func (u *Upstream) Enabled(ctx context.Context) bool {
	_, ok := u.config(ctx)
	return ok
}

func (u *Upstream) Search(ctx context.Context, req *types.FederationSearchRequest) (*types.FederationSearchResponse, error) {
	if req == nil {
		return nil, errors.New("federation search: request is required")
	}
	var out types.FederationSearchResponse
	if err := u.do(ctx, http.MethodPost, "/search", nil, req, 0, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (u *Upstream) ReadDocument(
	ctx context.Context, id string, p types.FederationReadParams,
) (*types.FederationDocumentResponse, error) {
	id = types.FederationRemoteID(id)
	if id == "" {
		return nil, errors.New("federation read: id is required")
	}
	q := url.Values{}
	setInt := func(k string, v int) {
		if v > 0 {
			q.Set(k, strconv.Itoa(v))
		}
	}
	setInt("offset", p.Offset)
	setInt("limit", p.Limit)
	setInt("context", p.Context)
	if s := strings.TrimSpace(p.Query); s != "" {
		q.Set("query", s)
	}
	if s := strings.TrimSpace(p.Section); s != "" {
		q.Set("section", s)
	}
	var out types.FederationDocumentResponse
	if err := u.do(ctx, http.MethodGet, "/documents/"+url.PathEscape(id), q, nil, 0, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func pageQuery(after string, limit int) url.Values {
	q := url.Values{}
	if after != "" {
		q.Set("after", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return q
}

func (u *Upstream) CatalogueDocuments(ctx context.Context, after string, limit int) (*types.FederationDocumentsPage, error) {
	var out types.FederationDocumentsPage
	if err := u.do(ctx, http.MethodGet, "/catalogue/documents", pageQuery(after, limit), nil, catalogueTimeout, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (u *Upstream) CatalogueRelations(ctx context.Context, after string, limit int) (*types.FederationRelationsPage, error) {
	var out types.FederationRelationsPage
	if err := u.do(ctx, http.MethodGet, "/catalogue/relations", pageQuery(after, limit), nil, catalogueTimeout, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (u *Upstream) CatalogueHoldings(ctx context.Context, after string, limit int) (*types.FederationHoldingsPage, error) {
	var out types.FederationHoldingsPage
	if err := u.do(ctx, http.MethodGet, "/catalogue/holdings", pageQuery(after, limit), nil, catalogueTimeout, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (u *Upstream) Health(ctx context.Context) (*types.FederationHealth, error) {
	var out types.FederationHealth
	if err := u.do(ctx, http.MethodGet, "/health", nil, nil, healthTimeout, &out); err != nil {
		return nil, err
	}
	u.mu.Lock()
	u.serverVersion = out.ServerVersion
	u.mu.Unlock()
	return &out, nil
}

func (u *Upstream) FileRequest(
	ctx context.Context, req *types.FederationDocumentRequest,
) (*types.FederationDocumentRequestResult, error) {
	if req == nil || strings.TrimSpace(req.DocumentNumber) == "" {
		return nil, errors.New("federation request: document number is required")
	}
	var out types.FederationDocumentRequestResult
	if err := u.do(ctx, http.MethodPost, "/requests", nil, req, 0, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Status returns the link state without calling the upstream.
func (u *Upstream) Status(ctx context.Context) types.FederationUpstreamStatus {
	cfg, ok := u.config(ctx)
	st := types.FederationUpstreamStatus{Configured: ok}
	if !ok {
		if u != nil && u.settings != nil {
			st.URL = strings.TrimSpace(u.settings.GetString(ctx, types.FederationUpstreamURLSetting, "", ""))
		}
		return st
	}
	st.URL = cfg.base.String()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.resetIfMovedLocked(st.URL)
	st.LastOKAt, st.LastErrorAt = copyTime(u.lastOK), copyTime(u.lastErr)
	st.LastError, st.LastErrorKind = u.lastError, u.lastErrorKind
	st.ContractVersion, st.ServerVersion = u.contract, u.serverVersion
	if u.failures >= breakerThreshold && u.now().Before(u.openUntil) {
		st.CircuitOpen = true
		retry := u.openUntil
		st.RetryAt = &retry
	}
	return st
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

// resetIfMovedLocked forgets the state of another upstream URL.
func (u *Upstream) resetIfMovedLocked(target string) {
	if u.stateURL == target {
		return
	}
	u.stateURL = target
	u.failures, u.openUntil, u.probing = 0, time.Time{}, false
	u.lastOK, u.lastErr, u.lastError, u.lastErrorKind = nil, nil, "", ""
	u.contract, u.serverVersion = 0, ""
}

// admit decides whether a call may go out. probe reports a half-open
// trial call whose result decides the circuit.
func (u *Upstream) admit(ctx context.Context, target string) (probe bool, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.resetIfMovedLocked(target)
	if u.failures < breakerThreshold || bypassBreaker(ctx) {
		return false, nil
	}
	if u.now().Before(u.openUntil) || u.probing {
		retry := u.openUntil
		if retry.Before(u.now()) {
			retry = u.now().Add(breakerOpenFor)
		}
		return false, &types.FederationUpstreamError{Kind: types.FederationErrCircuitOpen,
			Message: fmt.Sprintf("tạm ngừng gọi máy chủ cấp trên sau %d lần lỗi liên tiếp, thử lại lúc %s",
				u.failures, retry.Format(time.RFC3339))}
	}
	u.probing = true
	return true, nil
}

// record feeds a call's outcome into the breaker and the status.
func (u *Upstream) record(target string, probe bool, err error, key string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stateURL != target {
		return // the URL changed while the call ran
	}
	if probe {
		u.probing = false
	}
	now := u.now()
	var fe *types.FederationUpstreamError
	if err == nil || (errors.As(err, &fe) && fe.Kind == types.FederationErrClient) {
		// reachable: a 4xx is the upstream answering
		u.failures, u.openUntil = 0, time.Time{}
		u.lastOK = &now
		return
	}
	if errors.Is(err, context.Canceled) {
		return // the caller gave up; says nothing about the upstream
	}
	u.failures++
	if u.failures >= breakerThreshold {
		u.openUntil = now.Add(breakerOpenFor)
	}
	u.lastErr = &now
	u.lastError = redact(err.Error(), key)
	u.lastErrorKind = types.FederationErrNetwork
	if fe != nil {
		u.lastErrorKind = fe.Kind
	}
}

// redact removes the key from a text (defence in depth: no message built
// here carries it).
func redact(s, key string) string {
	if key != "" {
		s = strings.ReplaceAll(s, key, "***")
	}
	return s
}

// do performs one call and decodes the envelope's data into out.
func (u *Upstream) do(ctx context.Context, method, path string, q url.Values, body any,
	timeout time.Duration, out any) error {
	cfg, ok := u.config(ctx)
	if !ok {
		return types.ErrFederationUpstreamDisabled
	}
	target := cfg.base.String()
	probe, err := u.admit(ctx, target)
	if err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = cfg.timeout
	}
	err = u.call(ctx, cfg, method, path, q, body, timeout, out)
	var fe *types.FederationUpstreamError
	if errors.As(err, &fe) {
		fe.Message = redact(fe.Message, cfg.key) // an upstream echoing the key
	}
	u.record(target, probe, err, cfg.key)
	return err
}

func (u *Upstream) call(ctx context.Context, cfg config, method, path string, q url.Values, body any,
	timeout time.Duration, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := *cfg.base
	endpoint.Path = cfg.base.Path + apiPrefix + path
	if len(q) > 0 {
		endpoint.RawQuery = q.Encode()
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), rd)
	if err != nil {
		return &types.FederationUpstreamError{Kind: types.FederationErrNetwork, Message: "không tạo được yêu cầu"}
	}
	req.Header.Set("X-API-Key", cfg.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return transportError(ctx, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return transportError(ctx, err)
	}
	if len(raw) > maxBodyBytes {
		return &types.FederationUpstreamError{Kind: types.FederationErrBadResponse, Status: resp.StatusCode,
			Message: "phản hồi quá lớn"}
	}
	if err := statusError(resp.StatusCode, raw); err != nil {
		return err
	}
	return u.decode(resp.StatusCode, raw, out)
}

// transportError classifies a failed round trip. A canceled caller ctx
// stays context.Canceled (still unavailable for the caller's errors.Is).
func transportError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", types.ErrFederationUpstreamUnavailable, context.Canceled)
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return &types.FederationUpstreamError{Kind: types.FederationErrTimeout, Message: "máy chủ cấp trên không trả lời kịp"}
	}
	msg := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		msg = ue.Err.Error() // without the URL
	}
	return &types.FederationUpstreamError{Kind: types.FederationErrNetwork, Message: truncate(msg)}
}

func truncate(s string) string {
	if r := []rune(s); len(r) > maxErrorMessageRunes {
		return string(r[:maxErrorMessageRunes]) + "…"
	}
	return s
}

// envelope is the response shape of the federation API.
type envelope struct {
	Success *bool           `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   json.RawMessage `json:"error"`
}

// errorMessage reads an error body: {"error":"…"} or
// {"error":{"message":"…"}}.
func errorMessage(raw []byte) string {
	var env envelope
	if json.Unmarshal(raw, &env) != nil || len(env.Error) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(env.Error, &s) == nil {
		return truncate(s)
	}
	var obj struct {
		Message string `json:"message"`
		Details any    `json:"details"`
	}
	if json.Unmarshal(env.Error, &obj) == nil {
		msg := obj.Message
		if d, ok := obj.Details.(string); ok && d != "" {
			msg += ": " + d
		}
		return truncate(msg)
	}
	return ""
}

func statusError(code int, raw []byte) error {
	if code >= 200 && code < 300 {
		return nil
	}
	msg := errorMessage(raw)
	kind := types.FederationErrClient
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		kind = types.FederationErrKeyRejected
		if msg == "" {
			msg = "máy chủ cấp trên từ chối khoá API"
		}
	case code == http.StatusTooManyRequests:
		kind = types.FederationErrRateLimited
	case code >= 500:
		kind = types.FederationErrServer
	case code >= 300 && code < 400:
		kind = types.FederationErrBadResponse
		msg = "máy chủ cấp trên chuyển hướng sang địa chỉ khác"
	}
	if msg == "" {
		msg = http.StatusText(code)
	}
	return &types.FederationUpstreamError{Kind: kind, Status: code, Message: msg}
}

func (u *Upstream) decode(code int, raw []byte, out any) error {
	bad := func(msg string) error {
		return &types.FederationUpstreamError{Kind: types.FederationErrBadResponse, Status: code, Message: msg}
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return bad("phản hồi không phải JSON của API liên máy chủ")
	}
	if env.Success == nil || len(env.Data) == 0 || string(env.Data) == "null" {
		return bad("phản hồi thiếu trường success/data")
	}
	if !*env.Success {
		if msg := errorMessage(raw); msg != "" {
			return &types.FederationUpstreamError{Kind: types.FederationErrClient, Status: code, Message: msg}
		}
		return bad("máy chủ cấp trên báo lỗi không rõ lý do")
	}
	var head struct {
		ContractVersion int `json:"contract_version"`
	}
	if err := json.Unmarshal(env.Data, &head); err != nil || head.ContractVersion <= 0 {
		return bad("phản hồi thiếu contract_version: máy chủ cấp trên không đúng hợp đồng liên máy chủ")
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return bad("không đọc được dữ liệu phản hồi")
	}
	u.mu.Lock()
	u.contract = head.ContractVersion
	u.mu.Unlock()
	return nil
}
