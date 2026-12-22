// SPDX-License-Identifier: MIT

package loopbackguard

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const (
	// DefaultCSRFHeader is the default HTTP header carrying the per-boot CSRF token.
	DefaultCSRFHeader = "X-CSRF-Token"
	// DefaultCSRFTokenBytes is the entropy length in bytes for ephemeral tokens (256-bit).
	DefaultCSRFTokenBytes = 32
)

var (
	// ErrInvalidAddress is returned when a listen address cannot be parsed as host or host:port.
	ErrInvalidAddress = errors.New("loopbackguard: invalid listen address")
	// ErrNonLoopbackAddress is returned when a listen address resolves outside loopback interfaces.
	ErrNonLoopbackAddress = errors.New("loopbackguard: listen address must bind to a loopback interface")
)

var randReader = rand.Reader

// ValidateLoopbackAddr verifies that addr binds exclusively to a loopback interface
// (localhost, 127.0.0.0/8, or ::1), optionally with a valid TCP port (0..65535).
// Wildcard binds (":8080", "0.0.0.0:8080", "[::]:8080") and non-loopback hosts are rejected.
func ValidateLoopbackAddr(addr string) error {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return ErrInvalidAddress
	}

	host := trimmed
	if strings.Contains(trimmed, ":") {
		h, portStr, err := net.SplitHostPort(trimmed)
		if err != nil {
			// Accept bare ("::1") or bracketed ("[::1]") IPv6 loopback literal without port.
			if ip, parseErr := netip.ParseAddr(stripIPv6Brackets(trimmed)); parseErr == nil {
				if ip.Unmap().IsLoopback() {
					return nil
				}
				return fmt.Errorf("%w: %s", ErrNonLoopbackAddress, trimmed)
			}
			return fmt.Errorf("%w: %w", ErrInvalidAddress, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 0 || port > 65535 {
			return fmt.Errorf("%w: invalid port %q", ErrInvalidAddress, portStr)
		}
		host = h
	}

	if host == "" {
		return fmt.Errorf("%w: empty host binds all interfaces", ErrNonLoopbackAddress)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Unmap().IsLoopback() {
		return fmt.Errorf("%w: %s", ErrNonLoopbackAddress, host)
	}
	return nil
}

// GenerateCSRFToken generates a cryptographically random 256-bit (64-hex-char)
// per-boot ephemeral CSRF token using crypto/rand.
func GenerateCSRFToken() (string, error) {
	return generateCSRFToken(randReader)
}

func generateCSRFToken(r io.Reader) (string, error) {
	buf := make([]byte, DefaultCSRFTokenBytes)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("loopbackguard: generate csrf token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

type config struct {
	allowedHosts        map[string]struct{}
	allowedOrigins      map[string]struct{}
	csrfToken           string
	csrfHeader          string
	fallbackCSRFHeaders []string
	csrfCookie          string
	disableCSRF         bool
	safeMethods         map[string]struct{}
	exemptPrefixes      []string
	strictSecFetchSite  bool
	strictReferer       bool
	autoNativeBypass    bool
	requireLoopbackPeer bool
	randReader          io.Reader
}

// Option configures a Guard instance.
type Option func(*config)

// WithAllowedHosts adds additional hostnames (without port) to the DNS-rebinding Host allowlist.
// Loopback hosts ("localhost", "127.0.0.1", "::1", and 127.0.0.0/8) are always allowed.
func WithAllowedHosts(hosts ...string) Option {
	return func(c *config) {
		for _, h := range hosts {
			if normalized := strings.ToLower(strings.TrimSpace(h)); normalized != "" {
				c.allowedHosts[normalized] = struct{}{}
			}
		}
	}
}

// WithAllowedOrigins registers additional explicitly trusted Origin values
// (e.g. "http://localhost:5173" for local dev servers) in addition to exact Same-Origin matches.
func WithAllowedOrigins(origins ...string) Option {
	return func(c *config) {
		for _, o := range origins {
			if normalized := strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/")); normalized != "" {
				c.allowedOrigins[normalized] = struct{}{}
			}
		}
	}
}

// WithCSRFToken configures an explicit CSRF token instead of auto-generating a
// fresh per-boot CSPRNG token.
func WithCSRFToken(token string) Option {
	return func(c *config) {
		c.csrfToken = strings.TrimSpace(token)
	}
}

// WithCSRFHeader overrides the HTTP header inspected for CSRF tokens.
// Defaults to DefaultCSRFHeader ("X-CSRF-Token").
func WithCSRFHeader(header string) Option {
	return func(c *config) {
		if trimmed := strings.TrimSpace(header); trimmed != "" {
			c.csrfHeader = trimmed
		}
	}
}

// WithFallbackCSRFHeaders configures additional HTTP headers checked in order
// after the primary CSRF header using constant-time token verification.
func WithFallbackCSRFHeaders(headers ...string) Option {
	return func(c *config) {
		for _, h := range headers {
			if trimmed := strings.TrimSpace(h); trimmed != "" {
				c.fallbackCSRFHeaders = append(c.fallbackCSRFHeaders, trimmed)
			}
		}
	}
}

// WithCSRFCookie configures an HTTP cookie inspected via r.Cookie(cookieName)
// using constant-time token verification when no CSRF header token is present.
func WithCSRFCookie(cookieName string) Option {
	return func(c *config) {
		c.csrfCookie = strings.TrimSpace(cookieName)
	}
}

// WithStrictReferer validates the Referer header's scheme://host[:port] against
// exact Same-Origin (r.Host) or allowedOrigins whenever Origin is absent and
// Referer is present. Cross-origin Referer values are rejected with ORIGIN_MISMATCH.
func WithStrictReferer(enabled bool) Option {
	return func(c *config) {
		c.strictReferer = enabled
	}
}

// WithAutoNativeBypass automatically distinguishes browser requests (carrying
// Origin, Referer, or any Sec-Fetch-* header) from native non-browser clients.
// Browser requests enforce full CSRF + Origin/Referer checks, while non-browser
// native requests still pass Loopback Peer and Host DNS-rebinding checks without
// requiring a browser CSRF token.
func WithAutoNativeBypass(enabled bool) Option {
	return func(c *config) {
		c.autoNativeBypass = enabled
	}
}

// WithDisableCSRF disables CSRF token verification while preserving DNS-rebinding
// Host allowlist and Sec-Fetch-Site / Origin checks.
func WithDisableCSRF() Option {
	return func(c *config) {
		c.disableCSRF = true
	}
}

// WithSafeMethods overrides HTTP methods exempt from CSRF token verification.
// Defaults to GET, HEAD, OPTIONS, and TRACE.
func WithSafeMethods(methods ...string) Option {
	return func(c *config) {
		m := make(map[string]struct{}, len(methods))
		for _, method := range methods {
			if trimmed := strings.ToUpper(strings.TrimSpace(method)); trimmed != "" {
				m[trimmed] = struct{}{}
			}
		}
		if len(m) > 0 {
			c.safeMethods = m
		}
	}
}

// WithExemptPaths configures URL path prefixes exempt from CSRF token verification
// (DNS-rebinding Host and Same-Origin checks still apply). Prefixes are normalized
// with path.Clean and matched strictly on path segment boundaries so "/health"
// exempts "/health" and "/health/live", never "/health-admin" or "/health/../admin".
func WithExemptPaths(prefixes ...string) Option {
	return func(c *config) {
		for _, p := range prefixes {
			if norm := normalizeExemptPath(p); norm != "" {
				c.exemptPrefixes = append(c.exemptPrefixes, norm)
			}
		}
	}
}

// WithStrictSecFetchSite rejects Sec-Fetch-Site: cross-site even on top-level
// GET/HEAD navigation requests (Sec-Fetch-Mode: navigate).
func WithStrictSecFetchSite(strict bool) Option {
	return func(c *config) {
		c.strictSecFetchSite = strict
	}
}

// WithRequireLoopbackPeer enforces that r.RemoteAddr originates from a loopback IP.
func WithRequireLoopbackPeer(require bool) Option {
	return func(c *config) {
		c.requireLoopbackPeer = require
	}
}

// WithRandReader overrides the randomness source used when auto-generating the
// per-boot ephemeral CSRF token. Defaults to crypto/rand.Reader.
func WithRandReader(r io.Reader) Option {
	return func(c *config) {
		if r != nil {
			c.randReader = r
		}
	}
}

// Guard enforces loopback DNS-rebinding protection, Same-Origin checks, and
// constant-time per-boot ephemeral CSRF token validation.
type Guard struct {
	cfg   config
	token []byte
}

// New constructs a Guard with an automatically generated 256-bit per-boot ephemeral
// CSRF token (unless WithCSRFToken or WithDisableCSRF is provided).
func New(opts ...Option) (*Guard, error) {
	cfg := config{
		allowedHosts:   make(map[string]struct{}),
		allowedOrigins: make(map[string]struct{}),
		csrfHeader:     DefaultCSRFHeader,
		safeMethods: map[string]struct{}{
			http.MethodGet:     {},
			http.MethodHead:    {},
			http.MethodOptions: {},
			http.MethodTrace:   {},
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	tokenStr := cfg.csrfToken
	if !cfg.disableCSRF && tokenStr == "" {
		reader := cfg.randReader
		if reader == nil {
			reader = randReader
		}
		var err error
		tokenStr, err = generateCSRFToken(reader)
		if err != nil {
			return nil, err
		}
	}

	return &Guard{
		cfg:   cfg,
		token: []byte(tokenStr),
	}, nil
}

// Token returns the active per-boot ephemeral CSRF token (or empty string when CSRF is disabled).
func (g *Guard) Token() string {
	return string(g.token)
}

// VerifyToken checks candidate against the guard's active CSRF token using
// constant-time comparison. Empty tokens always return false.
func (g *Guard) VerifyToken(candidate string) bool {
	if len(g.token) == 0 || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare(g.token, []byte(candidate)) == 1
}

// Middleware returns a standard net/http middleware enforcing loopback security guards.
func (g *Guard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.cfg.requireLoopbackPeer && !isLoopbackPeer(r.RemoteAddr) {
			writeForbidden(w, "NON_LOOPBACK_PEER", "requests must originate from loopback")
			return
		}
		if !g.isAllowedHost(r.Host) {
			writeForbidden(w, "DNS_REBINDING_BLOCKED", "forbidden Host header")
			return
		}
		if !g.isAllowedOrigin(r) {
			writeForbidden(w, "ORIGIN_MISMATCH", "cross-origin request blocked")
			return
		}
		if !g.isAllowedSecFetchSite(r) {
			writeForbidden(w, "CROSS_SITE_BLOCKED", "cross-site request blocked")
			return
		}
		if g.requiresCSRF(r) && !g.verifyRequestCSRF(r) {
			writeForbidden(w, "CSRF_INVALID", "invalid or missing CSRF token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeForbidden(w http.ResponseWriter, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"` + msg + `","code":"` + code + `"}`))
}

// IsLoopbackRemoteAddr reports whether remoteAddr (either "ip:port", bracketed
// "[ip]", or a bare IP literal such as "127.0.0.1", "::1", or IPv4-mapped IPv6
// "::ffff:127.0.0.1") parses to a loopback IP address.
func IsLoopbackRemoteAddr(remoteAddr string) bool {
	return isLoopbackPeer(remoteAddr)
}

func stripIPv6Brackets(s string) string {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return s[1 : len(s)-1]
	}
	return s
}

func isLoopbackPeer(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		host = stripIPv6Brackets(host)
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func extractHostname(hostHeader string) (string, bool) {
	trimmed := strings.TrimSpace(hostHeader)
	if trimmed == "" {
		return "", false
	}
	if strings.Contains(trimmed, ":") {
		h, _, err := net.SplitHostPort(trimmed)
		if err != nil {
			// Allow bare ("::1") or bracketed ("[::1]") IPv6 literal without port.
			if ip, parseErr := netip.ParseAddr(stripIPv6Brackets(trimmed)); parseErr == nil {
				return strings.ToLower(ip.String()), true
			}
			return "", false
		}
		return strings.ToLower(h), h != ""
	}
	return strings.ToLower(trimmed), true
}

func nonEmptyHeaderValues(r *http.Request, name string) []string {
	var out []string
	for _, v := range r.Header.Values(name) {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (g *Guard) isAllowedHost(hostHeader string) bool {
	host, ok := extractHostname(hostHeader)
	if !ok {
		return false
	}
	if host == "localhost" {
		return true
	}
	if _, ok := g.cfg.allowedHosts[host]; ok {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func (g *Guard) isAllowedOrigin(r *http.Request) bool {
	if origins := nonEmptyHeaderValues(r, "Origin"); len(origins) > 0 {
		if len(origins) > 1 {
			return false
		}
		return g.matchesAllowedOrigin(origins[0], r.Host)
	}
	if g.cfg.strictReferer {
		if referers := nonEmptyHeaderValues(r, "Referer"); len(referers) > 0 {
			if len(referers) > 1 {
				return false
			}
			return g.matchesAllowedReferer(referers[0], r.Host)
		}
	}
	return true
}

func (g *Guard) matchesAllowedOrigin(origin, reqHost string) bool {
	normOrigin := strings.ToLower(strings.TrimRight(origin, "/"))
	if _, ok := g.cfg.allowedOrigins[normOrigin]; ok {
		return true
	}
	parsed, err := url.Parse(normOrigin)
	if err != nil || parsed.Host == "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return strings.EqualFold(parsed.Host, strings.TrimSpace(reqHost))
}

func (g *Guard) matchesAllowedReferer(referer, reqHost string) bool {
	parsed, err := url.Parse(referer)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	return g.matchesAllowedOrigin(parsed.Scheme+"://"+parsed.Host, reqHost)
}

func (g *Guard) verifyRequestCSRF(r *http.Request) bool {
	headerPresent := false
	if candidate := strings.TrimSpace(r.Header.Get(g.cfg.csrfHeader)); candidate != "" {
		headerPresent = true
		if g.VerifyToken(candidate) {
			return true
		}
	}
	for _, hdr := range g.cfg.fallbackCSRFHeaders {
		if candidate := strings.TrimSpace(r.Header.Get(hdr)); candidate != "" {
			headerPresent = true
			if g.VerifyToken(candidate) {
				return true
			}
		}
	}
	if !headerPresent && g.cfg.csrfCookie != "" {
		if cookie, err := r.Cookie(g.cfg.csrfCookie); err == nil {
			return g.VerifyToken(strings.TrimSpace(cookie.Value))
		}
	}
	return false
}

func isBrowserRequest(r *http.Request) bool {
	if len(nonEmptyHeaderValues(r, "Origin")) > 0 || len(nonEmptyHeaderValues(r, "Referer")) > 0 {
		return true
	}
	for k, vals := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "sec-fetch-") {
			for _, v := range vals {
				if strings.TrimSpace(v) != "" {
					return true
				}
			}
		}
	}
	return false
}

func (g *Guard) isAllowedSecFetchSite(r *http.Request) bool {
	site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if site == "" || site == "same-origin" || site == "none" {
		return true
	}
	_, isSafe := g.cfg.safeMethods[r.Method]
	if !isSafe {
		return false
	}
	if site == "cross-site" {
		if g.cfg.strictSecFetchSite {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")), "navigate")
	}
	return true
}

func (g *Guard) requiresCSRF(r *http.Request) bool {
	if g.cfg.disableCSRF {
		return false
	}
	if _, safe := g.cfg.safeMethods[r.Method]; safe {
		return false
	}
	if g.isExemptPath(r.URL) {
		return false
	}
	if g.cfg.autoNativeBypass && !isBrowserRequest(r) {
		return false
	}
	return true
}

func (g *Guard) isExemptPath(u *url.URL) bool {
	if len(g.cfg.exemptPrefixes) == 0 || u == nil || u.Path == "" {
		return false
	}
	if !isSafeExemptRequestURL(u) {
		return false
	}
	cleanPath := normalizeExemptPath(u.Path)
	for _, prefix := range g.cfg.exemptPrefixes {
		if prefix == "/" || cleanPath == prefix || strings.HasPrefix(cleanPath, prefix+"/") {
			return true
		}
	}
	return false
}

func isSafeExemptRequestURL(u *url.URL) bool {
	if hasUnsafeExemptPathChars(u.Path) || hasResidualPercentEscape(u.Path) {
		return false
	}
	if u.RawPath == "" {
		return true
	}
	if hasUnsafeExemptPathChars(u.RawPath) {
		return false
	}
	decoded, err := url.PathUnescape(u.RawPath)
	if err != nil {
		return false
	}
	return !hasUnsafeExemptPathChars(decoded) && !hasResidualPercentEscape(decoded)
}

func normalizeExemptPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasUnsafeExemptPathChars(trimmed) {
		return ""
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	return path.Clean(trimmed)
}

func hasUnsafeExemptPathChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	for seg := range strings.SplitSeq(s, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasResidualPercentEscape(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' && isASCIIHexByte(s[i+1]) && isASCIIHexByte(s[i+2]) {
			return true
		}
	}
	return false
}

func isASCIIHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
