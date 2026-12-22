// SPDX-License-Identifier: MIT

// Package forwardauth implements a zero-dependency __Host- HMAC-SHA256 SSO
// session cookie issuer/verifier and reverse-proxy forward_auth HTTP handler
// (Caddy, Traefik, Envoy ext_authz) with fail-closed revocation checking,
// spoofed header stripping, CR/LF injection rejection, and safe login redirects.
package forwardauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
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

	sessionJTIBytes = 16
)

var (
	// ErrWeakSecret is returned when a primary or previous signing secret is blank or shorter than MinSecretLength.
	ErrWeakSecret = errors.New("forwardauth: secret must be at least 32 non-whitespace bytes")
	// ErrInvalidCookieConfig is returned when CookieConfig violates __Host-/__Secure- or RFC 6265 invariants.
	ErrInvalidCookieConfig = errors.New("forwardauth: invalid cookie configuration")
	// ErrInvalidHeaderConfig is returned when an identity or internal auth header name is invalid.
	ErrInvalidHeaderConfig = errors.New("forwardauth: invalid HTTP header name")
	// ErrInvalidRedirectURL is returned when LoginRedirectURL is unsafe or malformed.
	ErrInvalidRedirectURL = errors.New("forwardauth: unsafe login redirect URL")
	// ErrInvalidConfig is returned when Config contains an invalid domain, skew, or default role.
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
	// ErrUnauthorized is returned when internal proxy authentication or Authorize rejects the request.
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
	// InternalAuthHeader overrides DefaultInternalAuthHeader when InternalAuthSecret is set.
	InternalAuthHeader string
	// InternalAuthSecret optionally requires a shared proxy secret header on ServeHTTP/VerifyRequest.
	InternalAuthSecret string
	// Domain overrides DefaultDomain in the HMAC domain-separation tag.
	Domain string
	// MaxClockSkew sets the non-negative clock skew tolerance for IssuedAt and ExpiresAt checks.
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
	redirectURL, err := validateRedirectURL(cfg.LoginRedirectURL)
	if err != nil {
		return nil, err
	}
	internalHdr, internalSec, err := resolveInternalAuth(cfg.InternalAuthHeader, cfg.InternalAuthSecret)
	if err != nil {
		return nil, err
	}
	domain, defaultRole, err := resolveMiscConfig(cfg)
	if err != nil {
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
		internalAuthHeader: internalHdr,
		internalAuthSecret: internalSec,
		domain:             domain,
		clockSkew:          cfg.MaxClockSkew,
		nowFn:              nowFn,
		randReader:         reader,
		marshalFn:          json.Marshal,
	}, nil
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

// VerifyRequest authenticates an inbound HTTP request by verifying the optional
// internal proxy secret, single session cookie signature/expiry, optional Authorize
// hook, and fail-closed RevocationChecker.
func (h *Handler) VerifyRequest(r *http.Request) (Session, error) {
	if h == nil {
		return Session{}, ErrHandlerClosed
	}
	if err := h.checkOpenAndInternalAuth(r); err != nil {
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

func (h *Handler) checkOpenAndInternalAuth(r *http.Request) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || len(h.secrets) == 0 {
		return ErrHandlerClosed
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
// Cache-Control: no-store, verifies the session cookie and fail-closed revocation
// status, and responds with 200 OK + sanitized X-WEBAUTH-* headers or 401 Unauthorized
// (or 302 Found to LoginRedirectURL on unauthenticated/expired/revoked sessions).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if w == nil {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if h == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	h.stripIdentityHeaders(w, r)

	session, err := h.VerifyRequest(r)
	if err != nil {
		h.writeAuthFailure(w, err)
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

func (h *Handler) writeAuthFailure(w http.ResponseWriter, err error) {
	if h.loginRedirectURL != "" && isRedirectableAuthError(err) {
		w.Header().Set("Location", h.loginRedirectURL)
		w.WriteHeader(http.StatusFound)
		return
	}
	w.WriteHeader(http.StatusUnauthorized)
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

func resolveInternalAuth(headerName, secret string) (hdr string, sec []byte, err error) {
	if secret == "" {
		return "", nil, nil
	}
	if hasControlChar(secret) || strings.TrimSpace(secret) == "" {
		return "", nil, fmt.Errorf("%w: internal auth secret is blank or contains control characters", ErrInvalidConfig)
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
	if cfg.MaxClockSkew < 0 {
		return "", "", fmt.Errorf("%w: max clock skew must be non-negative", ErrInvalidConfig)
	}
	domain = DefaultDomain
	if cfg.Domain != "" {
		if hasControlChar(cfg.Domain) {
			return "", "", fmt.Errorf("%w: domain must not contain control characters", ErrInvalidConfig)
		}
		domain = strings.TrimSpace(cfg.Domain)
	}
	if domain == "" {
		return "", "", fmt.Errorf("%w: domain must be non-empty", ErrInvalidConfig)
	}
	if hasControlChar(cfg.DefaultRole) {
		return "", "", fmt.Errorf("%w: default role must not contain control characters", ErrInvalidConfig)
	}
	defaultRole = strings.TrimSpace(cfg.DefaultRole)
	return domain, defaultRole, nil
}

func validateRedirectURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if hasControlChar(raw) || strings.Contains(raw, "\\") || strings.TrimSpace(raw) != raw {
		return "", ErrInvalidRedirectURL
	}
	if strings.HasPrefix(raw, "/") {
		if strings.HasPrefix(raw, "//") {
			return "", ErrInvalidRedirectURL
		}
		return raw, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.User != nil {
		return "", ErrInvalidRedirectURL
	}
	return raw, nil
}
