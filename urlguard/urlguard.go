// SPDX-License-Identifier: MIT

package urlguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	// DefaultMaxLength is the default maximum permitted URL length in bytes.
	DefaultMaxLength = 2048
	// DefaultMaxRedirects is the default maximum number of HTTP redirects followed by SafeCheckRedirect.
	DefaultMaxRedirects = 10
)

var (
	// ErrEmptyURL is returned when the input URL is empty or whitespace-only.
	ErrEmptyURL = errors.New("urlguard: empty url")
	// ErrURLTooLong is returned when the URL exceeds the configured maximum length.
	ErrURLTooLong = errors.New("urlguard: url exceeds maximum length")
	// ErrInvalidURL is returned when the URL syntax, port, or host is malformed.
	ErrInvalidURL = errors.New("urlguard: invalid url")
	// ErrSchemeNotAllowed is returned when the URL scheme is not in the allowlist.
	ErrSchemeNotAllowed = errors.New("urlguard: url scheme not allowed")
	// ErrUserInfoNotAllowed is returned when the URL contains embedded userinfo.
	ErrUserInfoNotAllowed = errors.New("urlguard: url userinfo not allowed")
	// ErrHostNotAllowed is returned when the hostname is reserved, local, or non-canonical.
	ErrHostNotAllowed = errors.New("urlguard: host is not allowed")
	// ErrBlockedIP is returned when the literal or resolved target IP is blocked.
	ErrBlockedIP = errors.New("urlguard: target ip address is blocked")
	// ErrResolutionFailed is returned when DNS resolution fails or returns no addresses.
	ErrResolutionFailed = errors.New("urlguard: dns resolution failed")
	// ErrTooManyRedirects is returned by SafeCheckRedirect when a redirect chain exceeds the configured limit.
	ErrTooManyRedirects = errors.New("urlguard: too many redirects")
)

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // RFC 1122 "this network"
	netip.MustParsePrefix("100.64.0.0/10"),      // RFC 6598 CGNAT
	netip.MustParsePrefix("169.254.169.254/32"), // Cloud instance metadata IPv4
	netip.MustParsePrefix("192.0.0.0/24"),       // RFC 6890 IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),       // RFC 5737 TEST-NET-1 documentation
	netip.MustParsePrefix("192.88.99.0/24"),     // RFC 7526 deprecated 6to4 relay anycast
	netip.MustParsePrefix("198.18.0.0/15"),      // RFC 2544 benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),    // RFC 5737 TEST-NET-2 documentation
	netip.MustParsePrefix("203.0.113.0/24"),     // RFC 5737 TEST-NET-3 documentation
	netip.MustParsePrefix("240.0.0.0/4"),        // RFC 1112 reserved / broadcast
	netip.MustParsePrefix("::/96"),              // RFC 4291 deprecated IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"),    // RFC 2765 IPv4-translated SIIT
	netip.MustParsePrefix("100::/64"),           // RFC 6666 discard-only
	netip.MustParsePrefix("2001::/32"),          // RFC 4380 Teredo
	netip.MustParsePrefix("2001:2::/48"),        // RFC 5180 IPv6 benchmarking
	netip.MustParsePrefix("2001:10::/28"),       // RFC 4843 ORCHID
	netip.MustParsePrefix("2001:20::/28"),       // RFC 7343 ORCHIDv2
	netip.MustParsePrefix("2001:db8::/32"),      // RFC 3849 IPv6 documentation
	netip.MustParsePrefix("2002::/16"),          // RFC 3056 6to4
	netip.MustParsePrefix("64:ff9b::/96"),       // RFC 6052 NAT64 well-known
	netip.MustParsePrefix("64:ff9b:1::/48"),     // RFC 8215 NAT64 local-use
	netip.MustParsePrefix("fc00::/7"),           // RFC 4193 IPv6 ULA
	netip.MustParsePrefix("fd00:ec2::254/128"),  // Cloud instance metadata IPv6
	netip.MustParsePrefix("fec0::/10"),          // RFC 3879 deprecated IPv6 site-local
}

var blockedHostExact = []string{
	"localhost",
	"ip6-localhost",
	"ip6-loopback",
	"metadata",
	"metadata.goog",
}

var blockedHostSuffixes = []string{
	".localhost",
	".local",
	".localdomain",
	".internal",
	".arpa",
	".metadata.goog",
}

// Resolver resolves hostnames to IP addresses for SafeDialContext.
// *net.Resolver satisfies this interface directly.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// DialFunc matches net.Dialer.DialContext and http.Transport.DialContext.
type DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

type config struct {
	allowHTTP             bool
	allowPrivateIPs       bool
	allowSingleLabelHost  bool
	stripSensitiveHeaders bool
	maxLength             int
	maxRedirects          int
	allowedSchemes        map[string]struct{}
	resolver              Resolver
}

// Option configures Validate, Clean, SafeDialContext, SafeDialFunc,
// ResolveAndValidateIPs, and SafeCheckRedirect.
type Option func(*config)

// WithAllowHTTP permits the "http" scheme in addition to "https".
func WithAllowHTTP() Option {
	return func(c *config) {
		c.allowHTTP = true
	}
}

// WithAllowPrivateIPs permits loopback, private, link-local, and internal
// addresses. Intended only for controlled local testing or trusted networks.
func WithAllowPrivateIPs() Option {
	return func(c *config) {
		c.allowPrivateIPs = true
	}
}

// WithAllowSingleLabelHost controls whether single-label hostnames (such as
// "redis" or "intranet") are permitted when private IPs are disallowed.
// Defaults to false (rejecting single-label internal DNS names). Reserved
// hostnames such as "localhost" and "metadata" remain blocked unless
// WithAllowPrivateIPs is also set.
func WithAllowSingleLabelHost(allow bool) Option {
	return func(c *config) {
		c.allowSingleLabelHost = allow
	}
}

// WithStripSensitiveHeadersOnRedirect controls whether SafeCheckRedirect strips
// sensitive authentication headers (Authorization, Cookie, Proxy-Authorization)
// on cross-origin redirects (different scheme, host, or effective port).
// Defaults to true per RFC 9110 security best practices.
func WithStripSensitiveHeadersOnRedirect(strip bool) Option {
	return func(c *config) {
		c.stripSensitiveHeaders = strip
	}
}

// WithMaxLength overrides DefaultMaxLength (2048 bytes). Non-positive values are ignored.
func WithMaxLength(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.maxLength = n
		}
	}
}

// WithMaxRedirects overrides DefaultMaxRedirects (10) for SafeCheckRedirect.
// Zero disables following redirects altogether; negative values are ignored.
//
// Exact semantics (pinned by tests since v0.13.0): n is the number of redirect
// hops that are allowed. The first n redirects pass, the (n+1)th is rejected with
// ErrTooManyRedirects. For example n=3 lets a 3-hop chain through and blocks a 4-hop chain.
func WithMaxRedirects(n int) Option {
	return func(c *config) {
		if n >= 0 {
			c.maxRedirects = n
		}
	}
}

// WithAllowedSchemes replaces the default scheme allowlist with the provided
// case-insensitive scheme names. Empty entries are ignored.
func WithAllowedSchemes(schemes ...string) Option {
	return func(c *config) {
		set := make(map[string]struct{}, len(schemes))
		for _, s := range schemes {
			if norm := strings.ToLower(strings.TrimSpace(s)); norm != "" {
				set[norm] = struct{}{}
			}
		}
		if len(set) > 0 {
			c.allowedSchemes = set
			c.allowHTTP = false
		}
	}
}

// WithResolver injects a custom DNS Resolver for SafeDialContext.
// When unset, net.DefaultResolver is used.
func WithResolver(r Resolver) Option {
	return func(c *config) {
		if r != nil {
			c.resolver = r
		}
	}
}

func buildConfig(opts []Option) config {
	cfg := config{
		stripSensitiveHeaders: true,
		maxLength:             DefaultMaxLength,
		maxRedirects:          DefaultMaxRedirects,
		resolver:              net.DefaultResolver,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if len(cfg.allowedSchemes) == 0 {
		cfg.allowedSchemes = map[string]struct{}{"https": {}}
		if cfg.allowHTTP {
			cfg.allowedSchemes["http"] = struct{}{}
		}
	} else if cfg.allowHTTP {
		cfg.allowedSchemes["http"] = struct{}{}
	}
	return cfg
}

// IsBlockedIP reports whether addr belongs to any non-public or SSRF-sensitive
// network range (loopback, RFC 1918 private, link-local, multicast, unspecified,
// CGNAT 100.64.0.0/10, cloud metadata, benchmarking, documentation/TEST-NET,
// IPv6 ULA fc00::/7, NAT64/6to4/Teredo, deprecated IPv4-compatible/translated/
// site-local IPv6, or reserved ranges). IPv4-mapped IPv6 addresses (such as
// ::ffff:127.0.0.1) are unmapped prior to evaluation. Invalid addresses and
// zoned IPv6 addresses fail closed and return true.
func IsBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Validate parses, canonicalizes, and verifies rawURL against SSRF defenses.
// By default, only HTTPS URLs targeting public hosts are permitted.
func Validate(rawURL string, opts ...Option) (*url.URL, error) {
	return validateWithConfig(rawURL, buildConfig(opts))
}

func validateWithConfig(rawURL string, cfg config) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, ErrEmptyURL
	}
	if len(trimmed) > cfg.maxLength {
		return nil, ErrURLTooLong
	}
	if hasControlChars(trimmed) {
		return nil, ErrInvalidURL
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidURL, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if _, ok := cfg.allowedSchemes[scheme]; !ok {
		return nil, ErrSchemeNotAllowed
	}
	if u.User != nil {
		return nil, ErrUserInfoNotAllowed
	}
	if u.Opaque != "" || strings.Contains(u.Host, "%") || strings.HasSuffix(u.Host, ":") {
		return nil, ErrInvalidURL
	}

	canonicalHost, err := validateHostAndPort(u.Hostname(), u.Port(), cfg)
	if err != nil {
		return nil, err
	}

	u.Scheme = scheme
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(canonicalHost, port)
	} else if strings.Contains(canonicalHost, ":") {
		u.Host = "[" + canonicalHost + "]"
	} else {
		u.Host = canonicalHost
	}
	return u, nil
}

// Clean returns the canonicalized URL string if Validate succeeds, or "" if blocked.
func Clean(rawURL string, opts ...Option) string {
	u, err := Validate(rawURL, opts...)
	if err != nil {
		return ""
	}
	return u.String()
}

// SafeCheckRedirect returns an http.Client CheckRedirect callback that bounds
// redirect chains (default DefaultMaxRedirects = 10, configurable via
// WithMaxRedirects, including 0 to disallow all redirects), re-validates every
// redirect destination with Validate using opts, and strips sensitive auth
// headers (Authorization, Cookie, Proxy-Authorization) on cross-origin
// redirects unless disabled with WithStripSensitiveHeadersOnRedirect(false).
//
// Hop accounting: net/http passes every request already issued in via, so
// len(via) equals the ordinal of the redirect being evaluated (1 for the first
// redirect). A redirect is rejected with ErrTooManyRedirects only when
// len(via) > maxRedirects, i.e. WithMaxRedirects(N) permits N hops and blocks hop N+1.
func SafeCheckRedirect(opts ...Option) func(req *http.Request, via []*http.Request) error {
	cfg := buildConfig(opts)
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > cfg.maxRedirects {
			return ErrTooManyRedirects
		}
		if req == nil || req.URL == nil {
			return ErrInvalidURL
		}
		validated, err := validateWithConfig(req.URL.String(), cfg)
		if err != nil {
			return err
		}
		if cfg.stripSensitiveHeaders && req.Header != nil && len(via) > 0 && hasCrossOriginHop(via, validated) {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("Proxy-Authorization")
		}
		return nil
	}
}

func hasCrossOriginHop(via []*http.Request, target *url.URL) bool {
	for _, v := range via {
		if v == nil || v.URL == nil || !sameOrigin(v.URL, target) {
			return true
		}
	}
	return false
}

func sameOrigin(a, b *url.URL) bool {
	schemeA := strings.ToLower(a.Scheme)
	schemeB := strings.ToLower(b.Scheme)
	if schemeA != schemeB {
		return false
	}
	hostA := strings.ToLower(strings.TrimSuffix(a.Hostname(), "."))
	hostB := strings.ToLower(strings.TrimSuffix(b.Hostname(), "."))
	if hostA != hostB {
		return false
	}
	return effectivePort(schemeA, a.Port()) == effectivePort(schemeB, b.Port())
}

func effectivePort(scheme, port string) string {
	if port != "" {
		return port
	}
	switch scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// SafeDialContext wraps dialer to resolve DNS via the configured Resolver and
// refuse connections if any resolved IP address is blocked (preventing DNS
// rebinding attacks). Dialing connects directly to the validated IP literal.
func SafeDialContext(dialer *net.Dialer, opts ...Option) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{}
	}
	return SafeDialFunc(dialer.DialContext, opts...)
}

// SafeDialFunc wraps an arbitrary DialFunc to validate the target host/port,
// resolve DNS via the configured Resolver, reject any blocked resolved IP
// addresses (preventing DNS rebinding attacks), and dial validated IP literals
// directly. If dialFn is nil, (&net.Dialer{}).DialContext is used.
func SafeDialFunc(dialFn DialFunc, opts ...Option) DialFunc {
	cfg := buildConfig(opts)
	if dialFn == nil {
		dialFn = (&net.Dialer{}).DialContext
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidURL, err)
		}
		if port == "" {
			return nil, ErrInvalidURL
		}
		canonicalHost, err := validateHostAndPort(host, port, cfg)
		if err != nil {
			return nil, err
		}

		if ip, parseErr := netip.ParseAddr(canonicalHost); parseErr == nil {
			return dialFn(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		}

		ips, err := resolveAndValidateAddrs(ctx, cfg.resolver, ipNetwork(network), canonicalHost, cfg.allowPrivateIPs)
		if err != nil {
			return nil, err
		}

		var lastErr error
		for _, ip := range ips {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			conn, dialErr := dialFn(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
			if ctx.Err() != nil {
				break
			}
		}
		return nil, lastErr
	}
}

// ResolveAndValidateIPs validates host against SSRF rules, resolves DNS via the
// configured Resolver when host is not already an IP literal, and returns all
// validated IP addresses (failing closed if any resolved address is blocked).
func ResolveAndValidateIPs(ctx context.Context, host string, opts ...Option) ([]net.IP, error) {
	cfg := buildConfig(opts)
	canonicalHost, err := validateHostAndPort(host, "", cfg)
	if err != nil {
		return nil, err
	}
	if ip, parseErr := netip.ParseAddr(canonicalHost); parseErr == nil {
		return []net.IP{net.IP(ip.Unmap().AsSlice())}, nil
	}
	addrs, err := resolveAndValidateAddrs(ctx, cfg.resolver, "ip", canonicalHost, cfg.allowPrivateIPs)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, len(addrs))
	for i, addr := range addrs {
		ips[i] = net.IP(addr.AsSlice())
	}
	return ips, nil
}

func resolveAndValidateAddrs(ctx context.Context, r Resolver, network, host string, allowPrivate bool) ([]netip.Addr, error) {
	resolved, err := r.LookupNetIP(ctx, network, host)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrResolutionFailed, err)
	}
	if len(resolved) == 0 {
		return nil, ErrResolutionFailed
	}

	unmapped := make([]netip.Addr, 0, len(resolved))
	for _, ip := range resolved {
		if !allowPrivate && IsBlockedIP(ip) {
			return nil, ErrBlockedIP
		}
		unmapped = append(unmapped, ip.Unmap())
	}
	return unmapped, nil
}

func validateHostAndPort(host, port string, cfg config) (string, error) {
	if host == "" || strings.Contains(host, "%") || hasHostControlOrSpace(host) {
		return "", ErrInvalidURL
	}
	if err := validatePort(port); err != nil {
		return "", err
	}

	lower := strings.ToLower(host)
	if ip, err := netip.ParseAddr(lower); err == nil {
		if !cfg.allowPrivateIPs && IsBlockedIP(ip) {
			return "", ErrBlockedIP
		}
		return ip.Unmap().String(), nil
	}

	return validateHostname(lower, cfg)
}

func validatePort(port string) error {
	if port == "" {
		return nil
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return ErrInvalidURL
		}
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return ErrInvalidURL
	}
	return nil
}

func validateHostname(lower string, cfg config) (string, error) {
	if strings.Contains(lower, "..") || strings.HasPrefix(lower, ".") {
		return "", ErrInvalidURL
	}
	trimmedHost := strings.TrimSuffix(lower, ".")
	if isNonCanonicalIPv4(trimmedHost) {
		return "", ErrHostNotAllowed
	}
	if !cfg.allowPrivateIPs {
		if isBlockedHostname(trimmedHost) || (!cfg.allowSingleLabelHost && !strings.Contains(trimmedHost, ".")) {
			return "", ErrHostNotAllowed
		}
	}
	return trimmedHost, nil
}

func isBlockedHostname(host string) bool {
	if slices.Contains(blockedHostExact, host) {
		return true
	}
	for _, suffix := range blockedHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func isNonCanonicalIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if !isNumericIPv4Part(part) {
			return false
		}
	}
	return true
}

func isNumericIPv4Part(s string) bool {
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if len(s) == 2 {
			return false
		}
		for i := 2; i < len(s); i++ {
			c := s[i]
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || r == '\\' {
			return true
		}
	}
	return false
}

func hasHostControlOrSpace(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '\\' {
			return true
		}
	}
	return false
}

func ipNetwork(network string) string {
	switch network {
	case "tcp4", "udp4", "ip4":
		return "ip4"
	case "tcp6", "udp6", "ip6":
		return "ip6"
	default:
		return "ip"
	}
}
