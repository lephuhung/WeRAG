package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// Client ID Metadata Documents (MCP 2025-11-25, draft-ietf-oauth-client-
// id-metadata-document): a client_id that is an https URL names a JSON
// document the client hosts; we fetch it instead of a registration.

const (
	cimdMaxBytes    = 16 << 10
	cimdTimeout     = 5 * time.Second
	cimdCacheTTL    = 5 * time.Minute
	cimdCacheMaxLen = 500
)

type cimdClient struct {
	ClientID     string
	ClientName   string
	RedirectURIs []string
}

type cimdEntry struct {
	client  *cimdClient
	fetched time.Time
}

// cimdResolver fetches and caches metadata documents. transport is the
// test seam: it sits under the SSRF-validating round tripper, so a blocked
// target never reaches it.
type cimdResolver struct {
	transport http.RoundTripper
	now       func() time.Time
	mu        sync.Mutex
	cache     map[string]cimdEntry
}

func newCIMDResolver() *cimdResolver {
	return &cimdResolver{now: time.Now, cache: map[string]cimdEntry{}}
}

// isCIMDClientID: an https URL with a path (the spec's requirement for a
// metadata-document client id).
func isCIMDClientID(clientID string) bool {
	return strings.HasPrefix(clientID, "https://")
}

func validateCIMDURL(raw string) error {
	if len(raw) > mcpConnectMaxURILen || strings.ContainsAny(raw, "# \t\r\n\\") {
		return fmt.Errorf("client_id URL is too long or has a fragment")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("client_id URL must be https with a host")
	}
	if u.Path == "" || u.Path == "/" {
		return fmt.Errorf("client_id URL must have a path")
	}
	return nil
}

func (r *cimdResolver) resolve(ctx context.Context, clientID string) (*cimdClient, error) {
	if err := validateCIMDURL(clientID); err != nil {
		return nil, err
	}
	now := r.now()
	r.mu.Lock()
	if e, ok := r.cache[clientID]; ok && now.Sub(e.fetched) < cimdCacheTTL {
		r.mu.Unlock()
		return e.client, nil
	}
	r.mu.Unlock()

	c, err := r.fetch(ctx, clientID)
	if err != nil {
		return nil, err // failures are not cached
	}
	r.mu.Lock()
	if len(r.cache) >= cimdCacheMaxLen {
		for k, e := range r.cache {
			if now.Sub(e.fetched) >= cimdCacheTTL || len(r.cache) >= cimdCacheMaxLen {
				delete(r.cache, k)
			}
		}
	}
	r.cache[clientID] = cimdEntry{client: c, fetched: now}
	r.mu.Unlock()
	return c, nil
}

func (r *cimdResolver) fetch(ctx context.Context, clientID string) (*cimdClient, error) {
	cfg := secutils.DefaultSSRFSafeHTTPClientConfig()
	cfg.Timeout = cimdTimeout
	cfg.MaxRedirects = 3
	cfg.SameOriginRedirectsOnly = true
	var client *http.Client
	if r.transport != nil {
		client = secutils.NewSSRFSafeHTTPClientWithTransport(cfg, r.transport)
	} else {
		client = secutils.NewSSRFSafeHTTPClient(cfg)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil, fmt.Errorf("client metadata request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("client metadata unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("client metadata answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cimdMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("client metadata read: %w", err)
	}
	if len(body) > cimdMaxBytes {
		return nil, fmt.Errorf("client metadata exceeds %d bytes", cimdMaxBytes)
	}
	var doc struct {
		ClientID                string   `json:"client_id"`
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("client metadata is not valid JSON")
	}
	if doc.ClientID != clientID {
		return nil, fmt.Errorf("client metadata client_id does not match its URL")
	}
	if doc.TokenEndpointAuthMethod != "" && doc.TokenEndpointAuthMethod != "none" {
		return nil, fmt.Errorf("only public clients (token_endpoint_auth_method none) are supported")
	}
	name := strings.TrimSpace(doc.ClientName)
	if name == "" || len(name) > mcpConnectMaxClientNameLen {
		return nil, fmt.Errorf("client metadata client_name is missing or too long")
	}
	if len(doc.RedirectURIs) == 0 || len(doc.RedirectURIs) > mcpConnectMaxRedirectURIs {
		return nil, fmt.Errorf("client metadata needs 1 to %d redirect_uris", mcpConnectMaxRedirectURIs)
	}
	for _, u := range doc.RedirectURIs {
		if msg := validateRedirectURI(u); msg != "" {
			return nil, fmt.Errorf("client metadata: %s", msg)
		}
	}
	return &cimdClient{ClientID: clientID, ClientName: name, RedirectURIs: doc.RedirectURIs}, nil
}
