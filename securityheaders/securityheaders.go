// SPDX-License-Identifier: MIT

// Package securityheaders provides an HTTP middleware that sets defensive
// security headers on every response. Apply it as the outermost middleware so
// no response can bypass it.
//
// Headers set:
//   - X-Frame-Options: DENY                (clickjacking; configurable or per-request resolver)
//   - X-Content-Type-Options: nosniff      (MIME sniffing)
//   - X-XSS-Protection: 0                  (turns off the legacy XSS auditor; opt-out via WithDisableXSSProtection)
//   - Referrer-Policy: strict-origin-...   (leak prevention)
//   - Strict-Transport-Security            (HTTPS enforcement; optional HTTPS-only, preload or disabled)
//   - Cross-Origin-Opener-Policy           (optional isolation via WithCOOP)
//   - Permissions-Policy                   (feature restrictions)
//   - Content-Security-Policy              (static or per-request resolver)
//   - Cache-Control: no-store              (prevent caching of API responses)
//   - Server: <custom>                     (removes Go version fingerprint)
//
// Usage:
//
//	// Default (strict CSP, no framing, HSTS 2 years)
//	router.Use(securityheaders.Default)
//
//	// Custom CSP & conditional HTTPS-only HSTS
//	router.Use(securityheaders.New(
//	    securityheaders.WithCSP("default-src 'self'"),
//	    securityheaders.WithCOOP("same-origin"),
//	    securityheaders.WithHSTSOnlyOverHTTPS(true),
//	    securityheaders.WithServerName("my-api"),
//	))
package securityheaders

import (
	"fmt"
	"net/http"
	"strings"
)

// Config controls which header values are applied.
type Config struct {
	// ServerName replaces the default Go server banner. Defaults to "api".
	ServerName string
	// HSTS max-age in seconds. Defaults to 63072000 (2 years).
	HSTSMaxAge int
	// DisableHSTS omits the Strict-Transport-Security header (recommended for
	// local-first http://127.0.0.1 desktop BFFs and non-TLS loopback listeners).
	DisableHSTS bool
	// HSTSOnlyOverHTTPS emits Strict-Transport-Security only when the incoming
	// request arrived over TLS (r.TLS != nil) or carries X-Forwarded-Proto: https.
	HSTSOnlyOverHTTPS bool
	// HSTSPreload adds the "preload" directive to Strict-Transport-Security.
	// Leave it off unless the domain (and every subdomain) is ready to be
	// submitted to the browser preload list, which is hard to undo.
	HSTSPreload bool
	// DisableFrameOptions omits the X-Frame-Options header on all responses.
	DisableFrameOptions bool
	// FrameOptionsResolver optionally resolves a per-request X-Frame-Options value
	// (such as "DENY" or "SAMEORIGIN"). Returning "" omits X-Frame-Options for
	// that request so CSP frame-ancestors governs framing.
	FrameOptionsResolver func(*http.Request) string
	// DisableXSSProtection omits the X-XSS-Protection header. By default it is
	// sent as "0", which turns off the legacy browser XSS auditor (current
	// OWASP guidance: the auditor itself enabled cross-site leaks).
	DisableXSSProtection bool
	// COOP sets the Cross-Origin-Opener-Policy header when non-empty
	// (for example, "same-origin" or "same-origin-allow-popups").
	COOP string
	// CSP is the Content-Security-Policy header value.
	// Defaults to a strict deny-all policy appropriate for REST APIs.
	CSP string
	// CSPResolver optionally resolves a per-request Content-Security-Policy value.
	// When it returns an empty string, the static CSP value is used as fallback.
	CSPResolver func(*http.Request) string
	// PermissionsPolicy value. Defaults to denying geo/mic/camera.
	PermissionsPolicy string
	// CacheControl overrides the default "no-store" Cache-Control header.
	// Use WithCacheControl("private, no-cache") for ETag-revalidating SDUI routes,
	// or WithCacheControl("") to omit Cache-Control and Pragma headers.
	CacheControl    string
	cacheControlSet bool
}

// Option configures defensive HTTP security headers.
type Option func(*Config)

// WithServerName sets a custom Server response header.
func WithServerName(name string) Option {
	return func(c *Config) {
		c.ServerName = name
	}
}

// WithHSTSMaxAge sets the max-age in seconds for Strict-Transport-Security.
func WithHSTSMaxAge(maxAge int) Option {
	return func(c *Config) {
		c.HSTSMaxAge = maxAge
	}
}

// WithDisableHSTS disables emission of the Strict-Transport-Security header,
// preventing HSTS breakage on plain HTTP loopback listeners (http://127.0.0.1).
func WithDisableHSTS() Option {
	return func(c *Config) {
		c.DisableHSTS = true
	}
}

// WithHSTSOnlyOverHTTPS configures Strict-Transport-Security to be emitted only
// on HTTPS requests (r.TLS != nil or X-Forwarded-Proto: https).
func WithHSTSOnlyOverHTTPS(enabled bool) Option {
	return func(c *Config) {
		c.HSTSOnlyOverHTTPS = enabled
	}
}

// WithHSTSPreload adds the "preload" directive to Strict-Transport-Security.
// Only enable it once the domain and all of its subdomains serve HTTPS and you
// intend to submit the domain to the browser HSTS preload list.
func WithHSTSPreload() Option {
	return func(c *Config) {
		c.HSTSPreload = true
	}
}

// WithDisableFrameOptions disables emission of the X-Frame-Options header on all responses.
func WithDisableFrameOptions() Option {
	return func(c *Config) {
		c.DisableFrameOptions = true
	}
}

// WithFrameOptionsResolver configures a dynamic per-request X-Frame-Options resolver.
// Returning "" omits X-Frame-Options on that request so per-route CSP frame-ancestors
// controls embedding cleanly. Ignored when WithDisableFrameOptions is set.
func WithFrameOptionsResolver(fn func(*http.Request) string) Option {
	return func(c *Config) {
		c.FrameOptionsResolver = fn
	}
}

// WithDisableXSSProtection omits the X-XSS-Protection header (sent as "0" by default).
func WithDisableXSSProtection() Option {
	return func(c *Config) {
		c.DisableXSSProtection = true
	}
}

// WithCOOP sets the Cross-Origin-Opener-Policy header (for example, "same-origin"
// or "same-origin-allow-popups"). Blank values omit the header.
func WithCOOP(policy string) Option {
	return func(c *Config) {
		c.COOP = strings.TrimSpace(policy)
	}
}

// WithCSP sets the Content-Security-Policy header value.
func WithCSP(policy string) Option {
	return func(c *Config) {
		c.CSP = policy
	}
}

// WithCSPResolver configures a dynamic per-request Content-Security-Policy
// resolver. When fn returns an empty string, the static CSP configured via
// WithCSP (or DefaultConfig.CSP) is used as fallback.
func WithCSPResolver(fn func(*http.Request) string) Option {
	return func(c *Config) {
		c.CSPResolver = fn
	}
}

// WithPermissionsPolicy sets the Permissions-Policy header value.
func WithPermissionsPolicy(policy string) Option {
	return func(c *Config) {
		c.PermissionsPolicy = policy
	}
}

// WithCacheControl overrides the default Cache-Control ("no-store") header.
// Pass "private, no-cache" for ETag-revalidating routes, or "" to omit both
// Cache-Control and Pragma headers.
func WithCacheControl(value string) Option {
	return func(c *Config) {
		c.CacheControl = strings.TrimSpace(value)
		c.cacheControlSet = true
	}
}

// DefaultConfig is the recommended configuration for REST API services.
var DefaultConfig = Config{
	ServerName:        "api",
	HSTSMaxAge:        63072000, // 2 years
	CSP:               "default-src 'none'; frame-ancestors 'none';",
	PermissionsPolicy: "geolocation=(), microphone=(), camera=()",
	CacheControl:      "no-store",
}

// Default is a ready-to-use middleware with DefaultConfig.
// This is the one-liner option for most microservices.
var Default = New()

// New returns a middleware configured by the provided options.
// If no options are specified, DefaultConfig values are applied.
func New(opts ...Option) func(http.Handler) http.Handler {
	cfg := DefaultConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	applyConfigDefaults(&cfg)
	hsts := fmt.Sprintf("max-age=%d; includeSubDomains", cfg.HSTSMaxAge)
	if cfg.HSTSPreload {
		hsts += "; preload"
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			applySecurityHeaders(w.Header(), r, &cfg, hsts)
			next.ServeHTTP(w, r)
		})
	}
}

func applyConfigDefaults(cfg *Config) {
	if cfg.ServerName == "" {
		cfg.ServerName = DefaultConfig.ServerName
	}
	if cfg.HSTSMaxAge <= 0 {
		cfg.HSTSMaxAge = DefaultConfig.HSTSMaxAge
	}
	if cfg.CSP == "" {
		cfg.CSP = DefaultConfig.CSP
	}
	if cfg.PermissionsPolicy == "" {
		cfg.PermissionsPolicy = DefaultConfig.PermissionsPolicy
	}
	if !cfg.cacheControlSet && cfg.CacheControl == "" {
		cfg.CacheControl = DefaultConfig.CacheControl
	}
}

func applySecurityHeaders(h http.Header, r *http.Request, cfg *Config, hsts string) {
	if !cfg.DisableFrameOptions {
		if cfg.FrameOptionsResolver != nil {
			if val := strings.TrimSpace(cfg.FrameOptionsResolver(r)); val != "" {
				h.Set("X-Frame-Options", val)
			}
		} else {
			h.Set("X-Frame-Options", "DENY")
		}
	}
	h.Set("X-Content-Type-Options", "nosniff")
	if !cfg.DisableXSSProtection {
		h.Set("X-XSS-Protection", "0")
	}
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	if !cfg.DisableHSTS && (!cfg.HSTSOnlyOverHTTPS || isHTTPSRequest(r)) {
		h.Set("Strict-Transport-Security", hsts)
	}
	if cfg.COOP != "" {
		h.Set("Cross-Origin-Opener-Policy", cfg.COOP)
	}
	h.Set("Permissions-Policy", cfg.PermissionsPolicy)
	csp := cfg.CSP
	if cfg.CSPResolver != nil {
		if dynamicCSP := cfg.CSPResolver(r); dynamicCSP != "" {
			csp = dynamicCSP
		}
	}
	h.Set("Content-Security-Policy", csp)
	if cfg.CacheControl != "" {
		h.Set("Cache-Control", cfg.CacheControl)
		if cfg.CacheControl == "no-store" {
			h.Set("Pragma", "no-cache")
		}
	}
	h.Set("Server", cfg.ServerName)
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	for _, hdr := range r.Header.Values("X-Forwarded-Proto") {
		for part := range strings.SplitSeq(hdr, ",") {
			if tok := strings.TrimSpace(part); tok != "" {
				return strings.EqualFold(tok, "https")
			}
		}
	}
	return false
}
