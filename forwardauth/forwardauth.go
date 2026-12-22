// SPDX-License-Identifier: MIT

// Package forwardauth implements a zero-dependency __Host- HMAC-SHA256 SSO
// session cookie issuer/verifier and reverse-proxy forward_auth HTTP handler
// (Caddy, Traefik, Envoy ext_authz) with fail-closed revocation checking,
// trusted-proxy and host allowlist validation, spoofed header stripping,
// CR/LF and BiDi injection rejection, and open-redirect hardened login redirects.
package forwardauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MinSecretLength is the minimum required HMAC-SHA256 signing key length in bytes (256 bits).
	MinSecretLength = 32
	// DefaultCookieName is the default RFC 6265bis __Host- session cookie name.
	DefaultCookieName = "__Host-sso"
	// DefaultCookiePath is the default cookie path required by __Host- cookies.
	DefaultCookiePath = "/"
	// DefaultCookieTTL is the default SSO session cookie lifetime.
	DefaultCookieTTL = 2 * time.Hour
	// DefaultDomain is the default HMAC domain-separation tag bound into every cookie signature.
	DefaultDomain = "forwardauth.v1"
	// DefaultUserHeader is the default identity header carrying the authenticated subject.
	DefaultUserHeader = "X-WEBAUTH-USER"
	// DefaultEmailHeader is the default identity header carrying the authenticated email.
	DefaultEmailHeader = "X-WEBAUTH-EMAIL"
	// DefaultRoleHeader is the default identity header carrying the authenticated role.
	DefaultRoleHeader = "X-WEBAUTH-ROLE"
	// DefaultInternalAuthHeader is the default header verified when InternalAuthSecret is set.
	DefaultInternalAuthHeader = "X-Forward-Auth-Secret"
	// MaxCookieLength caps accepted session cookie values to prevent memory/CPU exhaustion.
	MaxCookieLength = 4096
	// MaxAllowedClockSkew caps Config.MaxClockSkew so misconfiguration cannot disable expiry.
	MaxAllowedClockSkew = time.Hour

	sessionJTIBytes    = 16
	maxReturnURILength = 2048
)

var (
	// ErrWeakSecret is returned when a primary or previous signing secret is blank, all-zero, or shorter than MinSecretLength.
	ErrWeakSecret = errors.New("forwardauth: secret must be at least 32 non-blank, non-zero bytes")
	// ErrInvalidCookieConfig is returned when CookieConfig violates __Host-/__Secure- or RFC 6265 invariants.
	ErrInvalidCookieConfig = errors.New("forwardauth: invalid cookie configuration")
	// ErrInvalidHeaderConfig is returned when an identity or internal auth header name is invalid.
	ErrInvalidHeaderConfig = errors.New("forwardauth: invalid HTTP header name")
	// ErrInvalidRedirectURL is returned when LoginRedirectURL is unsafe or malformed.
	ErrInvalidRedirectURL = errors.New("forwardauth: unsafe login redirect URL")
	// ErrInvalidConfig is returned when Config contains an invalid domain, skew, proxy CIDR, host allowlist, return parameter, or default role.
	ErrInvalidConfig = errors.New("forwardauth: invalid handler configuration")
	// ErrHandlerClosed is returned when operations are attempted on a nil or closed Handler.
	ErrHandlerClosed = errors.New("forwardauth: handler is closed")
	// ErrInvalidSession is returned when Sign or SetCookie receives invalid or unsafe Session fields.
	ErrInvalidSession = errors.New("forwardauth: invalid session")
	// ErrMissingCookie is returned when an inbound request does not carry the SSO session cookie.
	ErrMissingCookie = errors.New("forwardauth: missing session cookie")
	// ErrDuplicateCookie is returned when an inbound request carries multiple cookies with the SSO cookie name.
	ErrDuplicateCookie = errors.New("forwardauth: duplicate session cookie")
	// ErrInvalidCookie is returned when a cookie value fails HMAC verification, decoding, or CR/LF checks.
	ErrInvalidCookie = errors.New("forwardauth: invalid or tampered session cookie")
	// ErrExpiredCookie is returned when a verified session cookie has expired.
	ErrExpiredCookie = errors.New("forwardauth: session cookie expired")
	// ErrSessionRevoked is returned when RevocationChecker reports the session JTI or subject as revoked.
	ErrSessionRevoked = errors.New("forwardauth: session revoked")
	// ErrUnauthorized is returned when trusted-proxy, allowed-host, internal proxy secret, or Authorize checks reject the request.
	ErrUnauthorized = errors.New("forwardauth: unauthorized")
	// ErrNilResponseWriter is returned when SetCookie is called with a nil http.ResponseWriter.
	ErrNilResponseWriter = errors.New("forwardauth: response writer must not be nil")
)

// Session represents the authenticated identity carried inside a signed forward_auth cookie.
type Session struct {
	JTI       string
	Subject   string
	Email     string
	Role      string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// CookieConfig configures the issued and verified SSO session cookie.
// When Name starts with "__Host-", Secure=true, HttpOnly=true, Path="/",
// Domain="", and SameSite in {Lax, Strict} are strictly enforced.
type CookieConfig struct {
	Name     string
	Path     string
	Domain   string
	TTL      time.Duration
	Secure   bool
	HttpOnly bool //nolint:revive // mirrors stdlib net/http.Cookie.HttpOnly field name
	SameSite http.SameSite
}

// DefaultCookieConfig returns a hardened RFC 6265bis __Host- CookieConfig.
func DefaultCookieConfig() CookieConfig {
	return CookieConfig{
		Name:     DefaultCookieName,
		Path:     DefaultCookiePath,
		Domain:   "",
		TTL:      DefaultCookieTTL,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

// HeaderConfig configures the identity headers emitted on authenticated forward_auth responses
// and stripped from untrusted inbound requests.
type HeaderConfig struct {
	User  string
	Email string
	Role  string
}

// DefaultHeaderConfig returns the canonical X-WEBAUTH-* identity header names.
func DefaultHeaderConfig() HeaderConfig {
	return HeaderConfig{
		User:  DefaultUserHeader,
		Email: DefaultEmailHeader,
		Role:  DefaultRoleHeader,
	}
}

// RevocationChecker checks whether a session token (JTI) or subject has been revoked.
// It is structurally satisfied by *github.com/abeta-dev/go-libs/revocation.Checker
// without importing the revocation package.
type RevocationChecker interface {
	IsTokenRevoked(ctx context.Context, jti string) (bool, error)
	IsSubjectRevokedBefore(ctx context.Context, subject string, issuedAt time.Time) (bool, error)
}

// Config configures a forward_auth SSO Handler.
type Config struct {
	// Secret is the primary HMAC-SHA256 signing key (required, >= 32 bytes).
	Secret []byte
	// PreviousSecrets are optional rotated keys still accepted during cookie verification.
	PreviousSecrets [][]byte
	// Cookie configures cookie attributes. A completely zero CookieConfig uses DefaultCookieConfig().
	Cookie CookieConfig
	// Headers configures emitted identity headers. Blank entries fall back to DefaultHeaderConfig().
	Headers HeaderConfig
	// Revocations optionally checks JTI and subject revocations fail-closed.
	Revocations RevocationChecker
	// Authorize optionally applies a fail-closed authorization policy (such as an admin allowlist).
	Authorize func(ctx context.Context, s Session) bool
	// DefaultRole is emitted in Headers.Role when a verified Session has an empty Role.
	DefaultRole string
	// LoginRedirectURL optionally redirects unauthenticated/expired/revoked requests with 302 Found.
	// Must be either a single-leading-slash relative path ("/login") or an https:// URL without userinfo.
	LoginRedirectURL string
	// ReturnURLParam optionally appends a sanitized X-Forwarded-Uri relative path as a query parameter
	// (such as "rd") onto LoginRedirectURL. Requires LoginRedirectURL to be set. X-Forwarded-Host is
	// never trusted to construct cross-origin redirect targets.
	ReturnURLParam string
	// TrustedProxies optionally restricts ServeHTTP/VerifyRequest callers by peer IP CIDR (r.RemoteAddr).
	TrustedProxies []netip.Prefix
	// AllowedHosts optionally enforces an exact case-insensitive host allowlist against X-Forwarded-Host
	// (falling back to r.Host when X-Forwarded-Host is absent) to defend against host-header poisoning.
	AllowedHosts []string
	// InternalAuthHeader overrides DefaultInternalAuthHeader when InternalAuthSecret is set.
	InternalAuthHeader string
	// InternalAuthSecret optionally requires a shared proxy secret header on ServeHTTP/VerifyRequest.
	InternalAuthSecret string
	// Domain overrides DefaultDomain in the HMAC domain-separation tag.
	Domain string
	// MaxClockSkew sets the non-negative clock skew tolerance (up to MaxAllowedClockSkew) for iat/exp checks.
	MaxClockSkew time.Duration
	// Now overrides time.Now for deterministic testing.
	Now func() time.Time
	// RandReader overrides crypto/rand.Reader for deterministic JTI tests.
	RandReader io.Reader
}

// Handler issues/verifies HMAC-SHA256 SSO session cookies and serves reverse-proxy
// forward_auth verification requests.
type Handler struct {
	mu                 sync.RWMutex
	secrets            [][]byte
	closed             bool
	cookie             CookieConfig
	headers            HeaderConfig
	revocations        RevocationChecker
	authorize          func(ctx context.Context, s Session) bool
	defaultRole        string
	loginRedirectURL   string
	returnURLParam     string
	trustedProxies     []netip.Prefix
	allowedHosts       []string
	internalAuthHeader string
	internalAuthSecret []byte
	domain             string
	clockSkew          time.Duration
	nowFn              func() time.Time
	randReader         io.Reader
	marshalFn          func(any) ([]byte, error)
}

// NewHandler constructs a validated reverse-proxy forward_auth Handler.
func NewHandler(cfg Config) (*Handler, error) {
	cookieCfg, err := resolveCookieConfig(cfg.Cookie)
	if err != nil {
		return nil, err
	}
	headerCfg, err := resolveHeaderConfig(cfg.Headers)
	if err != nil {
		return nil, err
	}
	redirectURL, returnParam, err := resolveRedirectConfig(cfg.LoginRedirectURL, cfg.ReturnURLParam)
	if err != nil {
		return nil, err
	}
	trustedProxies, allowedHosts, err := resolveProxyAndHostConfig(cfg.TrustedProxies, cfg.AllowedHosts)
	if err != nil {
		return nil, err
	}
	internalHdr, internalSec, err := resolveInternalAuth(cfg.InternalAuthHeader, cfg.InternalAuthSecret)
	if err != nil {
		return nil, err
	}
	domain, defaultRole, err := resolveMiscConfig(cfg)
	if err != nil {
		clear(internalSec)
		return nil, err
	}
	secrets, err := cloneSecretSet(cfg.Secret, cfg.PreviousSecrets)
	if err != nil {
		clear(internalSec)
		return nil, err
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	reader := cfg.RandReader
	if reader == nil {
		reader = rand.Reader
	}

	return &Handler{
		secrets:            secrets,
		cookie:             cookieCfg,
		headers:            headerCfg,
		revocations:        cfg.Revocations,
		authorize:          cfg.Authorize,
		defaultRole:        defaultRole,
		loginRedirectURL:   redirectURL,
		returnURLParam:     returnParam,
		trustedProxies:     trustedProxies,
		allowedHosts:       allowedHosts,
		internalAuthHeader: internalHdr,
		internalAuthSecret: internalSec,
		domain:             domain,
		clockSkew:          cfg.MaxClockSkew,
		nowFn:              nowFn,
		randReader:         reader,
		marshalFn:          json.Marshal,
	}, nil
}

// SanitizeReturnURI validates that raw is a safe single-origin relative path
// suitable for login return-to parameters (such as "rd=" or X-Forwarded-Uri).
// It rejects scheme-relative ("//evil.com"), backslash ("/\evil.com"), absolute
// or scheme-injected URLs, whitespace, control/BiDi/invalid-UTF-8 characters,
// percent-encoded CR/LF/NUL/backslash escapes, and oversized URIs.
func SanitizeReturnURI(raw string) (string, bool) {
	if raw == "" || len(raw) > maxReturnURILength {
		return "", false
	}
	if hasUnsafeRedirectChars(raw) || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Opaque != "" || parsed.User != nil {
		return "", false
	}
	if !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") {
		return "", false
	}
	return raw, true
}

// Close zeroizes all signing and internal-auth secrets and marks the Handler closed.
func (h *Handler) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	zeroizeSecretSet(h.secrets)
	h.secrets = nil
	clear(h.internalAuthSecret)
	h.internalAuthSecret = nil
}

// VerifyRequest authenticates an inbound HTTP request by verifying optional
// trusted-proxy CIDRs, allowed hosts, internal proxy secret, single session
// cookie signature/expiry, optional Authorize hook, and fail-closed RevocationChecker.
func (h *Handler) VerifyRequest(r *http.Request) (Session, error) {
	if h == nil {
		return Session{}, ErrHandlerClosed
	}
	if err := h.checkOpenAndProxyAuth(r); err != nil {
		return Session{}, err
	}
	if r == nil {
		return Session{}, ErrMissingCookie
	}

	cookies := r.CookiesNamed(h.cookie.Name)
	if len(cookies) == 0 {
		return Session{}, ErrMissingCookie
	}
	if len(cookies) > 1 {
		return Session{}, ErrDuplicateCookie
	}
	if cookies[0].Value == "" {
		return Session{}, ErrMissingCookie
	}

	session, err := h.Verify(cookies[0].Value)
	if err != nil {
		return Session{}, err
	}
	if h.authorize != nil && !h.authorize(r.Context(), session) {
		return Session{}, ErrUnauthorized
	}
	if err := h.checkRevocation(r.Context(), session); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (h *Handler) checkOpenAndProxyAuth(r *http.Request) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || len(h.secrets) == 0 {
		return ErrHandlerClosed
	}
	if err := h.checkTrustedProxyLocked(r); err != nil {
		return err
	}
	if err := h.checkAllowedHostLocked(r); err != nil {
		return err
	}
	if len(h.internalAuthSecret) == 0 {
		return nil
	}
	if r == nil {
		return ErrUnauthorized
	}
	vals := r.Header.Values(h.internalAuthHeader)
	if len(vals) != 1 || subtle.ConstantTimeCompare([]byte(vals[0]), h.internalAuthSecret) != 1 {
		return ErrUnauthorized
	}
	return nil
}

func (h *Handler) checkTrustedProxyLocked(r *http.Request) error {
	if len(h.trustedProxies) == 0 {
		return nil
	}
	if r == nil {
		return ErrUnauthorized
	}
	addr, ok := parseRemoteIP(r.RemoteAddr)
	if !ok {
		return ErrUnauthorized
	}
	for _, prefix := range h.trustedProxies {
		if prefix.Contains(addr) {
			return nil
		}
	}
	return ErrUnauthorized
}

func (h *Handler) checkAllowedHostLocked(r *http.Request) error {
	if len(h.allowedHosts) == 0 {
		return nil
	}
	if r == nil {
		return ErrUnauthorized
	}
	vals := r.Header.Values("X-Forwarded-Host")
	if len(vals) > 1 {
		return ErrUnauthorized
	}
	rawHost := r.Host
	if len(vals) == 1 {
		rawHost = vals[0]
	}
	normalized, ok := normalizeHost(rawHost)
	if !ok {
		return ErrUnauthorized
	}
	matched := 0
	for _, allowed := range h.allowedHosts {
		if subtle.ConstantTimeCompare([]byte(normalized), []byte(allowed)) == 1 {
			matched = 1
		}
	}
	if matched != 1 {
		return ErrUnauthorized
	}
	return nil
}

func (h *Handler) checkRevocation(ctx context.Context, s Session) error {
	if h.revocations == nil {
		return nil
	}
	revoked, err := h.revocations.IsTokenRevoked(ctx, s.JTI)
	if err != nil {
		return fmt.Errorf("forwardauth: token revocation check failed: %w", err)
	}
	if revoked {
		return ErrSessionRevoked
	}
	revoked, err = h.revocations.IsSubjectRevokedBefore(ctx, s.Subject, s.IssuedAt)
	if err != nil {
		return fmt.Errorf("forwardauth: subject revocation check failed: %w", err)
	}
	if revoked {
		return ErrSessionRevoked
	}
	return nil
}

// ServeHTTP implements reverse-proxy forward_auth (Caddy, Traefik, Envoy ext_authz).
// It unconditionally strips any spoofed incoming/outgoing identity headers, sets
// Cache-Control: no-store, X-Content-Type-Options: nosniff, and Vary: Cookie,
// verifies the session cookie and fail-closed revocation status, and responds with
// 200 OK + sanitized X-WEBAUTH-* headers or 401 Unauthorized (or 302 Found to
// LoginRedirectURL on unauthenticated/expired/revoked sessions).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if w == nil {
		return
	}
	setAuthResponseSecurityHeaders(w)
	w.Header().Add("Vary", "Cookie")
	if h == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	h.stripIdentityHeaders(w, r)

	session, err := h.VerifyRequest(r)
	if err != nil {
		h.writeAuthFailure(w, r, err)
		return
	}

	w.Header().Set(h.headers.User, session.Subject)
	if session.Email != "" {
		w.Header().Set(h.headers.Email, session.Email)
	}
	role := session.Role
	if role == "" {
		role = h.defaultRole
	}
	if role != "" {
		w.Header().Set(h.headers.Role, role)
	}
	w.WriteHeader(http.StatusOK)
}

func setAuthResponseSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func (h *Handler) stripIdentityHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Del(h.headers.User)
	w.Header().Del(h.headers.Email)
	w.Header().Del(h.headers.Role)
	if r != nil && r.Header != nil {
		r.Header.Del(h.headers.User)
		r.Header.Del(h.headers.Email)
		r.Header.Del(h.headers.Role)
	}
}

func (h *Handler) writeAuthFailure(w http.ResponseWriter, r *http.Request, err error) {
	if h.loginRedirectURL != "" && isRedirectableAuthError(err) {
		w.Header().Set("Location", h.buildRedirectLocation(r))
		w.WriteHeader(http.StatusFound)
		return
	}
	w.WriteHeader(http.StatusUnauthorized)
}

func (h *Handler) buildRedirectLocation(r *http.Request) string {
	if h.returnURLParam == "" || r == nil {
		return h.loginRedirectURL
	}
	vals := r.Header.Values("X-Forwarded-Uri")
	if len(vals) != 1 {
		return h.loginRedirectURL
	}
	safeURI, ok := SanitizeReturnURI(vals[0])
	if !ok {
		return h.loginRedirectURL
	}
	parsed, _ := url.Parse(h.loginRedirectURL)
	q := parsed.Query()
	q.Set(h.returnURLParam, safeURI)
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

func isRedirectableAuthError(err error) bool {
	return errors.Is(err, ErrMissingCookie) ||
		errors.Is(err, ErrDuplicateCookie) ||
		errors.Is(err, ErrInvalidCookie) ||
		errors.Is(err, ErrExpiredCookie) ||
		errors.Is(err, ErrSessionRevoked)
}

func resolveHeaderConfig(cfg HeaderConfig) (HeaderConfig, error) {
	out := DefaultHeaderConfig()
	if cfg.User != "" {
		out.User = cfg.User
	}
	if cfg.Email != "" {
		out.Email = cfg.Email
	}
	if cfg.Role != "" {
		out.Role = cfg.Role
	}
	if !isHTTPToken(out.User) || !isHTTPToken(out.Email) || !isHTTPToken(out.Role) {
		return HeaderConfig{}, ErrInvalidHeaderConfig
	}
	return out, nil
}

func resolveRedirectConfig(rawURL, rawParam string) (redirectURL, returnParam string, err error) {
	redirectURL, err = validateRedirectURL(rawURL)
	if err != nil {
		return "", "", err
	}
	if rawParam == "" {
		return redirectURL, "", nil
	}
	if redirectURL == "" || !isHTTPToken(rawParam) {
		return "", "", fmt.Errorf("%w: invalid ReturnURLParam or missing LoginRedirectURL", ErrInvalidConfig)
	}
	return redirectURL, rawParam, nil
}

func resolveProxyAndHostConfig(proxies []netip.Prefix, hosts []string) ([]netip.Prefix, []string, error) {
	var proxyCopy []netip.Prefix
	if len(proxies) > 0 {
		proxyCopy = make([]netip.Prefix, 0, len(proxies))
		for _, p := range proxies {
			if !p.IsValid() {
				return nil, nil, fmt.Errorf("%w: invalid trusted proxy CIDR prefix", ErrInvalidConfig)
			}
			proxyCopy = append(proxyCopy, p)
		}
	}
	var hostCopy []string
	if len(hosts) > 0 {
		hostCopy = make([]string, 0, len(hosts))
		for _, h := range hosts {
			norm, ok := normalizeHost(h)
			if !ok {
				return nil, nil, fmt.Errorf("%w: invalid allowed host", ErrInvalidConfig)
			}
			hostCopy = append(hostCopy, norm)
		}
	}
	return proxyCopy, hostCopy, nil
}

func resolveInternalAuth(headerName, secret string) (hdr string, sec []byte, err error) {
	if secret == "" {
		return "", nil, nil
	}
	if hasUnsafeString(secret) || strings.TrimSpace(secret) == "" {
		return "", nil, fmt.Errorf("%w: internal auth secret is blank or contains unsafe characters", ErrInvalidConfig)
	}
	hdr = headerName
	if hdr == "" {
		hdr = DefaultInternalAuthHeader
	}
	if !isHTTPToken(hdr) {
		return "", nil, ErrInvalidHeaderConfig
	}
	sec = make([]byte, len(secret))
	copy(sec, secret)
	return hdr, sec, nil
}

func resolveMiscConfig(cfg Config) (domain, defaultRole string, err error) {
	if cfg.MaxClockSkew < 0 || cfg.MaxClockSkew > MaxAllowedClockSkew {
		return "", "", fmt.Errorf("%w: max clock skew must be between 0 and %s", ErrInvalidConfig, MaxAllowedClockSkew)
	}
	domain = DefaultDomain
	if cfg.Domain != "" {
		if hasUnsafeString(cfg.Domain) {
			return "", "", fmt.Errorf("%w: domain must not contain control or BiDi characters", ErrInvalidConfig)
		}
		domain = strings.TrimSpace(cfg.Domain)
	}
	if domain == "" {
		return "", "", fmt.Errorf("%w: domain must be non-empty", ErrInvalidConfig)
	}
	if hasUnsafeString(cfg.DefaultRole) {
		return "", "", fmt.Errorf("%w: default role must not contain control or BiDi characters", ErrInvalidConfig)
	}
	defaultRole = strings.TrimSpace(cfg.DefaultRole)
	return domain, defaultRole, nil
}

func validateRedirectURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if hasUnsafeRedirectChars(raw) {
		return "", ErrInvalidRedirectURL
	}
	if strings.HasPrefix(raw, "/") {
		if safe, ok := SanitizeReturnURI(raw); ok {
			return safe, nil
		}
		return "", ErrInvalidRedirectURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" {
		return "", ErrInvalidRedirectURL
	}
	return raw, nil
}

func hasUnsafeRedirectChars(raw string) bool {
	if hasUnsafeString(raw) || strings.ContainsAny(raw, "\\ \t") {
		return true
	}
	return hasForbiddenPercentEscape(raw)
}

func hasForbiddenPercentEscape(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		a := lowerASCII(s[i+1])
		b := lowerASCII(s[i+2])
		if (a == '0' && (b == '0' || b == 'a' || b == 'd')) || (a == '5' && b == 'c') {
			return true
		}
	}
	return false
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func parseRemoteIP(remoteAddr string) (netip.Addr, bool) {
	host := strings.TrimSpace(remoteAddr)
	if host == "" {
		return netip.Addr{}, false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func normalizeHost(raw string) (string, bool) {
	if raw == "" || hasUnsafeString(raw) || strings.ContainsAny(raw, " \t,/\\@?#") {
		return "", false
	}
	parsed, err := url.Parse("https://" + raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" {
		return "", false
	}
	return strings.ToLower(parsed.Host), true
}

func hasUnsafeString(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) ||
			r == 0x061c || r == 0x200e || r == 0x200f || r == 0x2028 || r == 0x2029 {
			return true
		}
	}
	return false
}
