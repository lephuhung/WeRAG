package service

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/config"
)

// Pure helpers of the /mcp authorization server: the public origin, the
// canonical resource, redirect URI rules and PKCE.

const (
	mcpConnectMaxRedirectURIs   = 10
	mcpConnectMaxURILen         = 2000
	mcpConnectMaxClientNameLen  = 200
	mcpConnectMaxStateLen       = 2048
	mcpConnectMaxScopeLen       = 1000
	mcpConnectResourcePath      = "/mcp"
	mcpConnectDefaultClientName = "MCP client"
)

// hostPortRe is a bare host[:port] (DNS name, IPv4, or [IPv6]) and nothing
// else: no path, userinfo, quote or space can ride in on a Host header.
var hostPortRe = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?$`)

// MCPPublicOrigin is the one source of the public origin used in the OAuth
// metadata, the WWW-Authenticate challenge and the audience check.
//
// The configured FRONTEND_BASE_URL (config.FrontendBaseURL, else the
// environment variable) always wins, so a forged Host or X-Forwarded-*
// header cannot move the issuer or the resource. Only when no base URL is
// configured (a LAN or dev install) does it fall back to the request: the
// Host header, syntax-checked, and X-Forwarded-Proto for the scheme. An
// install reachable from outside must set FRONTEND_BASE_URL.
func MCPPublicOrigin(cfg *config.Config, r *http.Request) string {
	base := ""
	if cfg != nil {
		base = strings.TrimSpace(cfg.FrontendBaseURL)
	}
	if base == "" {
		base = strings.TrimSpace(os.Getenv("FRONTEND_BASE_URL"))
	}
	if base != "" {
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !hostPortRe.MatchString(u.Host) {
			return "" // misconfigured: refuse rather than guess
		}
		return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	}
	if r == nil {
		return ""
	}
	host := strings.TrimSpace(r.Host)
	if !hostPortRe.MatchString(host) {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	return scheme + "://" + strings.ToLower(host)
}

// mcpResourceFor is the protected resource of origin.
func mcpResourceFor(origin string) string {
	if origin == "" {
		return ""
	}
	return origin + mcpConnectResourcePath
}

// canonicalResource normalizes a resource indicator for comparison:
// lowercase scheme and host, no trailing slash; "" when it is not an
// absolute http(s) URI without fragment (RFC 8707).
func canonicalResource(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil ||
		(u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
		return ""
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + path
}

// resourcesMatch reports whether every requested resource names ours; no
// resource at all means ours (the parameter is optional).
func resourcesMatch(requested []string, ours string) bool {
	if ours == "" {
		return false
	}
	for _, r := range requested {
		if canonicalResource(r) != ours {
			return false
		}
	}
	return true
}

// refusedRedirectSchemes can run code in, or read from, the browser or the
// local machine; never a place to send an authorization code.
var refusedRedirectSchemes = map[string]bool{
	"javascript": true, "data": true, "file": true, "about": true, "blob": true,
	"vbscript": true, "filesystem": true, "view-source": true, "ftp": true,
	"ws": true, "wss": true, "mailto": true, "tel": true, "sms": true, "intent": true,
}

var schemeRe = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)

// isLoopbackHost: the hosts RFC 8252 §7.3 loopback redirects use.
func isLoopbackHost(host string) bool {
	h := strings.ToLower(host)
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}

// validateRedirectURI checks a redirect URI at registration (and in a
// metadata document): https; http only to a loopback host; or a
// private-use app scheme (cursor://, vscode://, com.example.app:/...).
// Never a fragment, userinfo, or a scheme in refusedRedirectSchemes.
func validateRedirectURI(raw string) string {
	if raw == "" || len(raw) > mcpConnectMaxURILen {
		return "redirect URI is empty or too long"
	}
	if strings.ContainsAny(raw, "# \t\r\n\\") {
		return "redirect URI must not contain a fragment, whitespace or backslash"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "redirect URI is not an absolute URI"
	}
	// url.Parse lowercases the scheme; the registered string must already
	// be lowercase, since requests are matched against it byte for byte.
	scheme := raw[:strings.IndexByte(raw, ':')]
	if !schemeRe.MatchString(scheme) {
		return "redirect URI scheme must be lowercase"
	}
	if refusedRedirectSchemes[scheme] {
		return "redirect URI scheme " + scheme + " is not allowed"
	}
	if u.User != nil {
		return "redirect URI must not carry user information"
	}
	switch scheme {
	case "https":
		if u.Hostname() == "" {
			return "https redirect URI needs a host"
		}
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "http redirect URIs are allowed only to 127.0.0.1, [::1] or localhost"
		}
	default:
		// private-use scheme (RFC 8252 §7.1): an app on the device
	}
	return ""
}

// redirectURIMatches compares a requested redirect URI with a registered
// one: exact string match, except that a loopback http URI may use any
// port (RFC 8252 §7.3) — same host spelling, path and query.
func redirectURIMatches(registered, requested string) bool {
	if registered == requested {
		return true
	}
	ru, err1 := url.Parse(registered)
	qu, err2 := url.Parse(requested)
	if err1 != nil || err2 != nil || ru.Scheme != "http" || qu.Scheme != "http" ||
		strings.Contains(requested, "#") || qu.User != nil {
		return false
	}
	if !isLoopbackHost(ru.Hostname()) || ru.Hostname() != qu.Hostname() {
		return false
	}
	return ru.EscapedPath() == qu.EscapedPath() && ru.RawQuery == qu.RawQuery
}

func redirectRegistered(registered []string, requested string) bool {
	for _, r := range registered {
		if redirectURIMatches(r, requested) {
			return true
		}
	}
	return false
}

// redirectHost is what the consent page shows prominently: the host for
// http(s); scheme + authority for an app scheme, so cursor://anysphere...
// does not read like a website.
func redirectHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return u.Host
	}
	if u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return u.Scheme + ":" // private-use scheme without authority
}

var codeChallengeRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// pkceS256Matches checks a verifier against an S256 challenge in constant
// time (RFC 7636 §4.6).
func pkceS256Matches(verifier, challenge string) bool {
	if !codeChallengeRe.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

// appendQuery adds params to a redirect URI, keeping its own query.
func appendQuery(raw string, params url.Values) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	q := u.Query()
	for k, vs := range params {
		for _, v := range vs {
			if v != "" {
				q.Set(k, v)
			}
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}
