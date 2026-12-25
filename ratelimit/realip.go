// SPDX-License-Identifier: MIT

package ratelimit

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// DefaultTrustedCIDRs contains standard RFC 1918 private subnets and loopback CIDR blocks.
var DefaultTrustedCIDRs = []string{
	"127.0.0.1/8",    // IPv4 loopback (CIDR notation)
	"10.0.0.0/8",     // RFC 1918 class A
	"172.16.0.0/12",  // RFC 1918 class B
	"192.168.0.0/16", // RFC 1918 class C
	"::1/128",        // IPv6 loopback
	"fc00::/7",       // RFC 4193 IPv6 unique local unicast
}

// TrustedProxies represents a list of trusted proxy CIDR blocks or IP strings.
type TrustedProxies []string

// IPNets parses the TrustedProxies slice into a slice of *net.IPNet.
func (tp TrustedProxies) IPNets() []*net.IPNet {
	return ParseTrustedProxies(tp...)
}

// RealIP extracts the client IP address from the request using this TrustedProxies list.
func (tp TrustedProxies) RealIP(r *http.Request) string {
	return RealIP(r, tp.IPNets()...)
}

// RealIPOption configures RealIPWithOptions behavior. It is an alias for Option
// so proxy and header-parsing options compose seamlessly across RealIPWithOptions,
// KeyFuncWithRealIPOptions, and HTTP middleware constructors.
type RealIPOption = Option

type platformHeaderMode uint8

const (
	platformHeaderNone platformHeaderMode = iota
	platformHeaderTrusted
	platformHeaderServerless
)

type realIPConfig struct {
	trustedProxies  []*net.IPNet
	platformMode    platformHeaderMode
	platformHeader  string
	ignoreXRealIP   bool
	strictXFFSuffix bool
	ipv6PrefixBits  int
}

func canonicalPlatformHeader(header string) string {
	trimmed := strings.Trim(header, " \t")
	if !isValidHTTPHeaderName(trimmed) {
		return ""
	}
	return http.CanonicalHeaderKey(trimmed)
}

// WithTrustedPlatformHeader configures a single edge-overwritten client IP header
// (for example, "CF-Connecting-IP", "Fly-Client-IP", or "X-Vercel-Forwarded-For").
// The header is honoured ONLY when the direct TCP peer (r.RemoteAddr) matches an
// explicitly configured trusted proxy range (WithTrustedProxies / WithTrustedIPNets).
// When configured and the peer is trusted, RealIP resolves exclusively from this
// header and fails closed to RemoteAddr if the header name is blank/invalid or if
// the header value is missing, malformed, or duplicated (never falling back to
// X-Forwarded-For or X-Real-IP). Overrides any earlier platform-header option.
func WithTrustedPlatformHeader(header string) Option {
	name := canonicalPlatformHeader(header)
	return func(o *options) {
		o.realIP.platformMode = platformHeaderTrusted
		o.realIP.platformHeader = name
	}
}

// WithServerlessPlatformHeader configures an ingress-overwritten client IP header
// for serverless platforms with no static proxy CIDR ranges (for example,
// "X-Vercel-Forwarded-For", "CF-Connecting-IP", or "Fly-Client-IP").
//
// Security warning: ONLY use this option when the hosting platform unconditionally
// strips and overwrites the named header on every external request and blocks
// direct internet access to the origin.
//
// When no trusted proxies are configured, RealIP resolves exclusively from this
// header; when trusted proxies are also configured, the direct peer must still
// match them first. For comma-separated header values, every hop must parse
// strictly as an IP (or IP:port) without zone identifiers, and the canonical
// leftmost IP is returned. Blank or invalid header names, missing headers,
// duplicate header lines, or any malformed hop fail closed to RemoteAddr (never
// falling back to X-Forwarded-For or X-Real-IP). Overrides any earlier
// platform-header option.
func WithServerlessPlatformHeader(header string) Option {
	name := canonicalPlatformHeader(header)
	return func(o *options) {
		o.realIP.platformMode = platformHeaderServerless
		o.realIP.platformHeader = name
	}
}

func isValidHTTPHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		isAlphaNum := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
		if !isAlphaNum && b != '-' && b != '_' {
			return false
		}
	}
	return true
}

// WithIgnoreXRealIP disables fallback to the X-Real-IP header when X-Forwarded-For
// is absent or yields no usable address.
func WithIgnoreXRealIP() Option {
	return func(o *options) {
		o.realIP.ignoreXRealIP = true
	}
}

// WithStrictXFFSuffix enforces fail-closed right-to-left X-Forwarded-For parsing:
// traversal stops immediately at the first malformed or empty entry instead of
// skipping over invalid hops.
func WithStrictXFFSuffix() Option {
	return func(o *options) {
		o.realIP.strictXFFSuffix = true
	}
}

// WithIPv6PrefixMask masks resolved IPv6 client addresses to their /bits network
// prefix (for example, WithIPv6PrefixMask(64) maps 2001:db8:abcd:12::1 and
// 2001:db8:abcd:12::ffff to "2001:db8:abcd:12::/64") to mitigate IPv6 host-bit
// rotation bypass within a subscriber allocation. IPv4 addresses (including
// unmapped IPv4-mapped IPv6 addresses) and non-IP endpoints are unaffected.
// Valid values are 1..128 (128 restores exact host keying); out-of-range values
// are ignored.
func WithIPv6PrefixMask(bits int) Option {
	return func(o *options) {
		if bits > 0 && bits <= 128 {
			o.realIP.ipv6PrefixBits = bits
		}
	}
}

// RealIPWithOptions extracts the client IP address from an HTTP request using
// functional options such as WithTrustedProxies, WithTrustedIPNets,
// WithDefaultTrustedProxies, WithTrustedPlatformHeader,
// WithServerlessPlatformHeader, StrictRealIPOptions, WithIgnoreXRealIP,
// WithStrictXFFSuffix, and WithIPv6PrefixMask.
func RealIPWithOptions(r *http.Request, opts ...RealIPOption) string {
	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return realIPWithConfig(r, cfg.realIP)
}

// StrictRealIPOptions returns a fail-closed RealIPOption set configured with
// trusted proxies, WithStrictXFFSuffix(), and WithIgnoreXRealIP(). Combine it
// with WithIPv6PrefixMask when passing to RealIPWithOptions,
// KeyFuncWithRealIPOptions, or rate-limiting middleware constructors.
func StrictRealIPOptions(trusted ...*net.IPNet) []RealIPOption {
	return []RealIPOption{
		WithTrustedIPNets(slices.Clone(trusted)...),
		WithStrictXFFSuffix(),
		WithIgnoreXRealIP(),
	}
}

// RealIP extracts the client IP address from an HTTP request.
// Security rules:
//  1. Safe by default: If no trusted proxies are configured, it extracts the IP directly
//     from r.RemoteAddr and ignores all forwarding headers (X-Forwarded-For, X-Real-IP).
//  2. Untrusted peer check: If trusted proxies are configured, but the direct connection
//     peer (r.RemoteAddr) is NOT in the trusted proxy set, r.RemoteAddr IS the real client IP.
//     All forwarding headers are strictly ignored to prevent client IP spoofing.
//  3. Reverse-proxy chain traversal: If r.RemoteAddr IS a trusted proxy, it parses X-Forwarded-For
//     from right to left, stopping at the first untrusted IP (RFC 7239 reverse-proxy security model).
//     If all IPs in X-Forwarded-For are trusted, the leftmost valid IP is returned.
//  4. Fallback: If X-Forwarded-For is absent or contains only invalid IPs, X-Real-IP is checked
//     if the direct connection peer is a trusted proxy. Otherwise, r.RemoteAddr is returned.
//
// Untrusted-header hardening: RealIP preserves X-Real-IP fallback and lenient
// X-Forwarded-For parsing for backward compatibility. For hardened deployments
// behind reverse proxies where a client could inject X-Real-IP or malformed
// X-Forwarded-For hops, prefer RealIPStrict (or RealIPWithOptions with
// StrictRealIPOptions / WithIgnoreXRealIP() + WithStrictXFFSuffix()).
func RealIP(r *http.Request, trusted ...*net.IPNet) string {
	return realIPWithConfig(r, realIPConfig{trustedProxies: trusted})
}

// RealIPStrict extracts the client IP address fail-closed from an HTTP request.
// Unlike RealIP, it always ignores X-Real-IP and enforces strict right-to-left
// X-Forwarded-For suffix traversal (stopping fail-closed at the first malformed
// or empty hop). When trusted is empty, r.RemoteAddr is not in trusted, or
// X-Forwarded-For is absent or has a malformed rightmost hop, RealIPStrict
// returns canonical ExtractIP(r.RemoteAddr) (or "" when r == nil).
//
// Equivalent to RealIPWithOptions(r, StrictRealIPOptions(trusted...)...).
func RealIPStrict(r *http.Request, trusted ...*net.IPNet) string {
	return realIPWithConfig(r, realIPConfig{
		trustedProxies:  trusted,
		ignoreXRealIP:   true,
		strictXFFSuffix: true,
	})
}

func realIPWithConfig(r *http.Request, cfg realIPConfig) string {
	return applyIPv6PrefixMask(resolveRealIP(r, cfg), cfg.ipv6PrefixBits)
}

func resolveRealIP(r *http.Request, cfg realIPConfig) string {
	if r == nil {
		return ""
	}
	remoteIP := ExtractIP(r.RemoteAddr)
	if len(cfg.trustedProxies) == 0 {
		if cfg.platformMode == platformHeaderServerless {
			return resolvePlatformIP(r, cfg.platformHeader, true, remoteIP)
		}
		return remoteIP
	}

	directIP := net.ParseIP(remoteIP)
	if directIP == nil || !IsTrusted(directIP, cfg.trustedProxies) {
		return remoteIP
	}

	// Direct connection is trusted: if an edge-overwritten platform header is
	// explicitly configured, resolve exclusively from it and fail closed to remoteIP.
	if cfg.platformMode != platformHeaderNone {
		return resolvePlatformIP(r, cfg.platformHeader, cfg.platformMode == platformHeaderServerless, remoteIP)
	}

	// Direct connection is trusted: parse X-Forwarded-For right-to-left.
	xffValues := r.Header.Values("X-Forwarded-For")
	if ip := parseXFF(xffValues, cfg.trustedProxies, cfg.strictXFFSuffix); ip != "" {
		return ip
	}
	if cfg.strictXFFSuffix && len(xffValues) > 0 {
		return remoteIP
	}

	// Fall back to X-Real-IP if present, permitted, and direct connection is trusted.
	// Multiple non-empty X-Real-IP headers are ambiguous (potential client header
	// injection ahead of a proxy) and fail closed to remoteIP.
	if !cfg.ignoreXRealIP {
		if ip := parseSingleIPHeader(r.Header.Values("X-Real-IP")); ip != "" {
			return ip
		}
	}

	return remoteIP
}

func resolvePlatformIP(r *http.Request, header string, allowCommaList bool, fallback string) string {
	if header == "" {
		return fallback
	}
	values := r.Header.Values(header)
	var ip string
	if allowCommaList {
		ip = parseLeftmostIPHeader(values)
	} else {
		ip = parseSingleIPHeader(values)
	}
	if ip != "" {
		return ip
	}
	return fallback
}

func extractUniqueHeaderValue(values []string) string {
	var candidate string
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if candidate != "" {
			return ""
		}
		candidate = trimmed
	}
	return candidate
}

func parseSingleIPHeader(values []string) string {
	candidate := extractUniqueHeaderValue(values)
	if candidate == "" {
		return ""
	}
	return parseStrictSingleIP(candidate)
}

func parseLeftmostIPHeader(values []string) string {
	candidate := extractUniqueHeaderValue(values)
	if candidate == "" {
		return ""
	}
	var leftmost string
	for part := range strings.SplitSeq(candidate, ",") {
		ip := parseStrictSingleIP(strings.TrimSpace(part))
		if ip == "" {
			return ""
		}
		if leftmost == "" {
			leftmost = ip
		}
	}
	return leftmost
}

func parseStrictSingleIP(raw string) string {
	addr, ok := parseStrictAddrOrAddrPort(raw)
	if !ok || addr.Zone() != "" {
		return ""
	}
	return addr.Unmap().String()
}

func parseXFF(xffValues []string, trusted []*net.IPNet, strictSuffix bool) string {
	var xffParts []string
	for _, h := range xffValues {
		for _, part := range strings.Split(h, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" || strictSuffix {
				xffParts = append(xffParts, trimmed)
			}
		}
	}

	var leftmostValid string
	for i := len(xffParts) - 1; i >= 0; i-- {
		var ip net.IP
		if strictSuffix {
			parsed, ok := parseStrictXFFHost(xffParts[i])
			if !ok {
				break
			}
			ip = parsed
		} else {
			ip = net.ParseIP(ExtractIP(xffParts[i]))
			if ip == nil {
				continue
			}
		}
		leftmostValid = ip.String()
		if !IsTrusted(ip, trusted) {
			return ip.String()
		}
	}
	return leftmostValid
}

func parseStrictXFFHost(raw string) (net.IP, bool) {
	if raw == "" {
		return nil, false
	}
	addr, ok := parseStrictAddrOrAddrPort(raw)
	if !ok || addr.Zone() != "" {
		return nil, false
	}
	addr = addr.Unmap()
	return net.IP(addr.AsSlice()), true
}

func parseStrictAddrOrAddrPort(raw string) (netip.Addr, bool) {
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		addr, err := netip.ParseAddr(raw[1 : len(raw)-1])
		if err != nil || !addr.Is6() {
			return netip.Addr{}, false
		}
		return addr, true
	}
	if addr, err := netip.ParseAddr(raw); err == nil {
		return addr, true
	}
	if ap, err := netip.ParseAddrPort(raw); err == nil {
		return ap.Addr(), true
	}
	return netip.Addr{}, false
}

// RealIPWithProxies is a convenience helper that parses CIDR/IP strings and extracts the real IP.
func RealIPWithProxies(r *http.Request, trustedCIDRs ...string) string {
	return RealIP(r, ParseTrustedProxies(trustedCIDRs...)...)
}

// IsTrusted checks if an IP matches any of the trusted IPNet ranges.
func IsTrusted(ip net.IP, trusted []*net.IPNet) bool {
	for _, n := range trusted {
		if n != nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

func applyIPv6PrefixMask(ip string, bits int) string {
	if bits <= 0 || bits >= 128 {
		return ip
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap().WithZone("")
	if !addr.Is6() {
		return ip
	}
	return netip.PrefixFrom(addr, bits).Masked().String()
}

// ExtractIP parses and canonicalizes the host IP portion from a RemoteAddr
// (e.g. "127.0.0.1:8080" -> "127.0.0.1", "[::1]:80" -> "::1",
// "[::ffff:203.0.113.9]:443" -> "203.0.113.9", "2001:0DB8::0001" -> "2001:db8::1").
// Non-IP endpoints (such as Unix domain sockets) are returned trimmed unchanged.
func ExtractIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.Trim(host, "[]")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// ParseCIDRorIP parses a string as either a CIDR (e.g. "10.0.0.0/8", "127.0.0.1/8")
// or a single IP (e.g. "127.0.0.1", "::1", "::ffff:10.0.0.1").
// Single IPv4-mapped IPv6 addresses are unmapped to canonical IPv4 /32 networks,
// and IPv6 zone identifiers are rejected.
func ParseCIDRorIP(s string) (*net.IPNet, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, &net.ParseError{Type: "IP address or CIDR", Text: s}
	}
	if strings.Contains(s, "/") {
		_, ipNet, err := net.ParseCIDR(s)
		return ipNet, err
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || addr.Zone() != "" {
		return nil, &net.ParseError{Type: "IP address", Text: s}
	}
	addr = addr.Unmap()
	bits := addr.BitLen()
	return &net.IPNet{
		IP:   net.IP(addr.AsSlice()),
		Mask: net.CIDRMask(bits, bits),
	}, nil
}

// ParseTrustedProxies parses multiple CIDRs or IP strings (including comma-separated lists).
func ParseTrustedProxies(cidrs ...string) []*net.IPNet {
	var res []*net.IPNet
	for _, raw := range cidrs {
		for _, c := range strings.Split(raw, ",") {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if ipNet, err := ParseCIDRorIP(c); err == nil && ipNet != nil {
				res = append(res, ipNet)
			}
		}
	}
	return res
}

// KeyFuncWithTrustedProxies returns a KeyFunc that extracts the real client IP
// honoring the specified trusted proxy CIDRs.
func KeyFuncWithTrustedProxies(cidrs ...string) KeyFunc {
	trusted := ParseTrustedProxies(cidrs...)
	return func(r *http.Request) string {
		return RealIP(r, trusted...)
	}
}

// KeyFuncWithRealIPOptions returns a KeyFunc that extracts the real client IP
// using pre-compiled RealIPOption settings (such as WithTrustedProxies,
// WithTrustedPlatformHeader, StrictRealIPOptions, WithIgnoreXRealIP,
// WithStrictXFFSuffix, and WithIPv6PrefixMask).
func KeyFuncWithRealIPOptions(opts ...RealIPOption) KeyFunc {
	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return func(r *http.Request) string {
		return realIPWithConfig(r, cfg.realIP)
	}
}
