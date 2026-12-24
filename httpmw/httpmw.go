// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/abeta-dev/go-libs/bodylimit"
	"github.com/abeta-dev/go-libs/compress"
	"github.com/abeta-dev/go-libs/etag"
	"github.com/abeta-dev/go-libs/httputil"
	"github.com/abeta-dev/go-libs/loopbackguard"
	"github.com/abeta-dev/go-libs/ratelimit"
	"github.com/abeta-dev/go-libs/rbaccontext"
	"github.com/abeta-dev/go-libs/requestid"
	"github.com/abeta-dev/go-libs/securityheaders"
	"github.com/abeta-dev/go-libs/sse"
)

// Middleware is the standard net/http middleware function signature.
type Middleware = func(http.Handler) http.Handler

// ErrorWriter is a uniform Strategy hook for customizing HTTP error responses
// across httpmw middlewares (for example, RFC 9457 Problem Details or binary/custom
// application envelopes).
type ErrorWriter func(w http.ResponseWriter, r *http.Request, status int, code, message string)

// Chain wraps h with mws in left-to-right execution order:
// Chain(h, m1, m2) executes m1 first, then m2, then h.
// Nil middleware entries are safely skipped.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	wrapped := h
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			wrapped = mws[i](wrapped)
		}
	}
	return wrapped
}

// Use composes multiple middlewares into a single reusable Middleware that
// executes mws in left-to-right order.
func Use(mws ...Middleware) Middleware {
	return func(next http.Handler) http.Handler {
		return Chain(next, mws...)
	}
}

// RequestID injects or propagates X-Request-ID in headers and request context.
func RequestID() Middleware {
	return requestid.Middleware
}

// LimitBody limits incoming request bodies to maxBytes bytes.
func LimitBody(maxBytes int64) Middleware {
	return bodylimit.New(maxBytes)
}

// LimitBodyDefault limits incoming request bodies to 2 MB.
func LimitBodyDefault() Middleware {
	return bodylimit.MB(2)
}

// LimitBodyAuth limits incoming authentication request bodies to 4 KB.
func LimitBodyAuth() Middleware {
	return bodylimit.KB(4)
}

// Compress negotiates Brotli ("br") or Gzip ("gzip") response compression and
// optionally decompresses incoming request bodies (excluding SSE streams).
func Compress(cfg ...compress.Config) Middleware {
	return compress.Middleware(cfg...)
}

// PrecompressedFileServer serves static and SPA assets from rootDir using
// build-time .br / .gz sidecars with optional SPA fallback and CSRF meta injection.
func PrecompressedFileServer(rootDir string, opts ...compress.FileServerOption) http.Handler {
	return compress.PrecompressedFileServer(rootDir, opts...)
}

// PrecompressedFS serves static and SPA assets from fsys (such as embed.FS)
// using build-time .br / .gz sidecars with optional SPA fallback and CSRF meta injection.
func PrecompressedFS(fsys fs.FS, opts ...compress.FileServerOption) http.Handler {
	return compress.PrecompressedFS(fsys, opts...)
}

// ETag computes deterministic ETags, stamps X-App-Version / X-Page-Version headers,
// auto-busts on X-Client-App-Version mismatch, and serves 304 Not Modified.
func ETag(opts ...etag.Option) Middleware {
	return etag.Middleware(opts...)
}

// SecurityHeaders applies OWASP defensive HTTP security headers.
func SecurityHeaders(opts ...securityheaders.Option) Middleware {
	return securityheaders.New(opts...)
}

// LoopbackGuard enforces DNS-rebinding Host allowlisting, Same-Origin checks,
// and constant-time per-boot ephemeral CSRF token validation.
func LoopbackGuard(g *loopbackguard.Guard) Middleware {
	if g == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return g.Middleware
}

type loopbackOnlyConfig struct {
	rejectStatus   int
	allowForwarded bool
	errorWriter    ErrorWriter
}

// LoopbackOnlyOption configures the LoopbackOnly middleware.
type LoopbackOnlyOption func(*loopbackOnlyConfig)

// WithLoopbackOnlyStatus overrides the HTTP status returned for rejected requests.
// Defaults to http.StatusNotFound (404) so internal operational endpoints remain hidden.
func WithLoopbackOnlyStatus(code int) LoopbackOnlyOption {
	return func(c *loopbackOnlyConfig) {
		if code >= 400 && code < 600 {
			c.rejectStatus = code
		}
	}
}

// WithLoopbackOnlyAllowForwarded permits requests carrying proxy forwarding headers
// (X-Forwarded-For, X-Real-IP, Forwarded, X-Forwarded-Host, X-Forwarded-Proto)
// when r.RemoteAddr is loopback.
// Defaults to false (rejecting proxied traffic to prevent reverse-proxy bypass).
func WithLoopbackOnlyAllowForwarded(allow bool) LoopbackOnlyOption {
	return func(c *loopbackOnlyConfig) {
		c.allowForwarded = allow
	}
}

// WithLoopbackOnlyErrorWriter overrides the response written when LoopbackOnly rejects a request.
func WithLoopbackOnlyErrorWriter(fn ErrorWriter) LoopbackOnlyOption {
	return func(c *loopbackOnlyConfig) {
		if fn != nil {
			c.errorWriter = fn
		}
	}
}

// LoopbackOnly restricts operational endpoints (such as /metrics or /readyz) to
// direct loopback peers using loopbackguard.IsLoopbackRemoteAddr and rejects
// proxied requests carrying X-Forwarded-For, X-Real-IP, or Forwarded headers
// by default.
func LoopbackOnly(opts ...LoopbackOnlyOption) Middleware {
	cfg := loopbackOnlyConfig{
		rejectStatus: http.StatusNotFound,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !loopbackguard.IsLoopbackRemoteAddr(r.RemoteAddr) || (!cfg.allowForwarded && hasProxyForwardedHeader(r)) {
				if cfg.errorWriter != nil {
					cfg.errorWriter(w, r, cfg.rejectStatus, "LOOPBACK_ONLY", "endpoint is restricted to loopback clients")
					return
				}
				w.WriteHeader(cfg.rejectStatus)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

var proxyForwardedHeaders = [...]string{
	"X-Forwarded-For",
	"X-Real-IP",
	"Forwarded",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
}

func hasProxyForwardedHeader(r *http.Request) bool {
	for _, name := range proxyForwardedHeaders {
		for _, v := range r.Header.Values(name) {
			if strings.TrimSpace(v) != "" {
				return true
			}
		}
	}
	return false
}

// CORS enforces Cross-Origin Resource Sharing using DefaultCORSConfig for allowedOrigins.
// When allowedOrigins contains "*", AllowCredentials is automatically disabled
// (matching ginmw.CORS) so uncredentialed wildcard access works safely without
// reflecting arbitrary origins with credentials.
func CORS(allowedOrigins ...string) Middleware {
	cfg := httputil.DefaultCORSConfig(allowedOrigins...)
	for _, o := range allowedOrigins {
		if strings.TrimSpace(o) == "*" {
			cfg.AllowCredentials = false
			break
		}
	}
	return httputil.CORS(cfg)
}

// CORSWithConfig enforces Cross-Origin Resource Sharing using an explicit CORSConfig.
func CORSWithConfig(cfg httputil.CORSConfig) Middleware {
	return httputil.CORS(cfg)
}

// RateLimit enforces a custom IP token-bucket rate limit with RFC RateLimit-* headers.
func RateLimit(capacity int, window time.Duration, opts ...ratelimit.Option) Middleware {
	return ratelimit.New(capacity, window, opts...)
}

// GlobalRateLimit enforces the standard global API limit (200 req/min per IP).
func GlobalRateLimit(opts ...ratelimit.Option) Middleware {
	return ratelimit.NewGlobal(opts...)
}

// AuthRateLimit enforces the strict authentication limit (10 req/min per IP).
func AuthRateLimit(opts ...ratelimit.Option) Middleware {
	return ratelimit.NewAuth(opts...)
}

// SSE adapts fn into a standard net/http Server-Sent Events HandlerFunc.
func SSE(fn func(ctx context.Context, stream *sse.Stream) error, opts ...sse.Option) http.HandlerFunc {
	return sse.Handler(fn, opts...)
}

type permissionConfig struct {
	errorWriter ErrorWriter
}

// PermissionOption configures RequirePermissionWithOptions and RequireAnyPermissionWithOptions.
type PermissionOption func(*permissionConfig)

// WithPermissionErrorWriter overrides the HTTP 403 error response written when a
// required RBAC permission is absent.
func WithPermissionErrorWriter(fn ErrorWriter) PermissionOption {
	return func(c *permissionConfig) {
		if fn != nil {
			c.errorWriter = fn
		}
	}
}

// RequirePermission aborts with HTTP 403 JSON if the request context lacks perm.
func RequirePermission(perm string) Middleware {
	return RequirePermissionWithOptions(perm)
}

// RequirePermissionWithOptions aborts with HTTP 403 (customizable via
// WithPermissionErrorWriter) if the request context lacks perm.
func RequirePermissionWithOptions(perm string, opts ...PermissionOption) Middleware {
	cfg := resolvePermissionConfig(opts...)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !rbaccontext.Can(r.Context(), perm) {
				writeMiddlewareError(w, r, cfg.errorWriter, http.StatusForbidden, "FORBIDDEN", "Forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAnyPermission aborts with HTTP 403 JSON unless the request context holds
// at least one of perms.
func RequireAnyPermission(perms ...string) Middleware {
	return RequireAnyPermissionWithOptions(perms)
}

// RequireAnyPermissionWithOptions aborts with HTTP 403 (customizable via
// WithPermissionErrorWriter) unless the request context holds at least one of perms.
func RequireAnyPermissionWithOptions(perms []string, opts ...PermissionOption) Middleware {
	cfg := resolvePermissionConfig(opts...)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !rbaccontext.CanAny(r.Context(), perms...) {
				writeMiddlewareError(w, r, cfg.errorWriter, http.StatusForbidden, "FORBIDDEN", "Forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func resolvePermissionConfig(opts ...PermissionOption) permissionConfig {
	var cfg permissionConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func writeMiddlewareError(w http.ResponseWriter, r *http.Request, custom ErrorWriter, status int, code, message string) {
	if custom != nil {
		custom(w, r, status, code, message)
		return
	}
	body, _ := json.Marshal(struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}{
		Error: message,
		Code:  code,
	})
	writeJSONStatus(w, status, string(body))
}

func writeJSONStatus(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}
