// SPDX-License-Identifier: MIT

// Package securityheaders provides an HTTP middleware that sets defensive
// security headers on every response. Apply it as the outermost middleware so
// no response can bypass it.
//
// Headers set:
//   - X-Frame-Options: DENY                (clickjacking)
//   - X-Content-Type-Options: nosniff      (MIME sniffing)
//   - X-XSS-Protection: 1; mode=block      (legacy XSS filter)
//   - Referrer-Policy: strict-origin-...   (leak prevention)
//   - Strict-Transport-Security            (HTTPS enforcement, 2 years)
//   - Permissions-Policy                   (feature restrictions)
//   - Content-Security-Policy              (configurable)
//   - Cache-Control: no-store              (prevent caching of API responses)
//   - Server: <custom>                     (removes Go version fingerprint)
//
// Usage:
//
//	// Default (strict CSP, no framing, HSTS 2 years)
//	router.Use(securityheaders.Default)
//
//	// Custom CSP
//	router.Use(securityheaders.New(
//	    securityheaders.WithCSP("default-src 'self'"),
//	    securityheaders.WithServerName("my-api"),
//	))
package securityheaders

import (
	"fmt"
	"net/http"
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
		c.CacheControl = value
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
	if cfg.ServerName == "" {
		cfg.ServerName = DefaultConfig.ServerName
	}
	if cfg.HSTSMaxAge == 0 {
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

	hsts := fmt.Sprintf("max-age=%d; includeSubDomains; preload", cfg.HSTSMaxAge)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Frame-Options", "DENY")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-XSS-Protection", "1; mode=block")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			if !cfg.DisableHSTS {
				h.Set("Strict-Transport-Security", hsts)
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
			next.ServeHTTP(w, r)
		})
	}
}
