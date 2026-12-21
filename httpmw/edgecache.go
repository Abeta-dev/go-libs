// SPDX-License-Identifier: MIT

package httpmw

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/abeta-dev/go-libs/httputil"
)

// EdgeCacheConfig configures CDN and reverse-proxy caching headers applied by
// EdgeCacheWithConfig.
type EdgeCacheConfig struct {
	// MaxAge sets s-maxage in seconds. Non-positive values clamp the response
	// to Cache-Control: no-store.
	MaxAge int

	// StaleWhileRevalidate sets stale-while-revalidate in seconds when positive.
	StaleWhileRevalidate int

	// Vary lists header names appended to the Vary response header without
	// clobbering existing values. When empty, defaults to Accept-Encoding and Origin.
	Vary []string

	// IgnoreRequestCookies permits shared edge caching even when the incoming
	// request carries a non-blank Cookie header. Leave false (the secure default)
	// so cookie-authenticated requests clamp to Cache-Control: no-store. Enable
	// only on strictly anonymous public routes whose responses never vary by cookie.
	IgnoreRequestCookies bool
}

var defaultEdgeCacheVary = []string{"Accept-Encoding", "Origin"}

func hasRestrictiveCacheControl(h http.Header) bool {
	for _, headerVal := range h.Values("Cache-Control") {
		for part := range strings.SplitSeq(headerVal, ",") {
			directive := strings.TrimSpace(part)
			if eq := strings.IndexByte(directive, '='); eq >= 0 {
				directive = strings.TrimSpace(directive[:eq])
			}
			if strings.EqualFold(directive, "private") ||
				strings.EqualFold(directive, "no-store") ||
				strings.EqualFold(directive, "no-cache") {
				return true
			}
		}
	}
	return false
}

func clampNoStore(h http.Header) {
	if !hasRestrictiveCacheControl(h) {
		h.Set("Cache-Control", "no-store")
	}
	h.Del("Pragma")
}

func hasNonBlankHeader(h http.Header, name string) bool {
	for _, v := range h.Values(name) {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func hasWildcardVary(h http.Header) bool {
	for _, headerVal := range h.Values("Vary") {
		for part := range strings.SplitSeq(headerVal, ",") {
			if strings.TrimSpace(part) == "*" {
				return true
			}
		}
	}
	return false
}

// ShouldEdgeCacheResponse reports whether a response with status and headers h
// to request r is safe for shared CDN/edge caching: method must be GET or HEAD,
// status must be 2xx or 304 Not Modified, the request must not carry a non-blank
// Authorization, Proxy-Authorization, or Cookie header, the response must not
// emit Set-Cookie or Vary: * headers, and the handler must not have already set
// a restrictive Cache-Control directive (private, no-store, or no-cache).
func ShouldEdgeCacheResponse(r *http.Request, status int, h http.Header) bool {
	return ShouldEdgeCacheResponseWithConfig(r, status, h, EdgeCacheConfig{})
}

// ShouldEdgeCacheResponseWithConfig reports whether a response with status and
// headers h to request r is safe for shared CDN/edge caching under cfg.
// Unless cfg.IgnoreRequestCookies is true, any request carrying a non-blank
// Cookie header returns false so cookie-authenticated responses are never shared.
func ShouldEdgeCacheResponseWithConfig(r *http.Request, status int, h http.Header, cfg EdgeCacheConfig) bool {
	if r != nil {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return false
		}
		if hasNonBlankHeader(r.Header, "Authorization") || hasNonBlankHeader(r.Header, "Proxy-Authorization") {
			return false
		}
		if !cfg.IgnoreRequestCookies && hasNonBlankHeader(r.Header, "Cookie") {
			return false
		}
	}
	if (status < 200 || status >= 300) && status != http.StatusNotModified {
		return false
	}
	if len(h.Values("Set-Cookie")) > 0 || hasWildcardVary(h) {
		return false
	}
	return !hasRestrictiveCacheControl(h)
}

// NewEdgeCacheHeaderApplier precomputes header mutations for cfg and returns a
// reusable header applier shared by stdlib httpmw and Gin ginmw middlewares.
func NewEdgeCacheHeaderApplier(cfg EdgeCacheConfig) func(http.Header) {
	if cfg.MaxAge <= 0 {
		return clampNoStore
	}

	var varyHeaders []string
	if len(cfg.Vary) == 0 {
		varyHeaders = defaultEdgeCacheVary
	} else {
		varyHeaders = slices.Clone(cfg.Vary)
	}

	cacheControl := fmt.Sprintf("public, s-maxage=%d", cfg.MaxAge)
	if cfg.StaleWhileRevalidate > 0 {
		cacheControl = fmt.Sprintf("%s, stale-while-revalidate=%d", cacheControl, cfg.StaleWhileRevalidate)
	}

	return func(h http.Header) {
		h.Set("Cache-Control", cacheControl)
		h.Del("Pragma")
		httputil.MergeVaryHeaders(h, varyHeaders...)
	}
}

func doubleMaxAgeSafe(maxAgeSeconds int) int {
	if maxAgeSeconds <= 0 {
		return 0
	}
	if maxAgeSeconds > math.MaxInt/2 {
		return math.MaxInt
	}
	return maxAgeSeconds * 2
}

// EdgeCache returns a stdlib net/http middleware configured for shared edge/CDN caching.
// For positive maxAgeSeconds (N), cacheable GET/HEAD 2xx/304 responses without
// Authorization or Set-Cookie receive:
//
//	Cache-Control: public, s-maxage=N, stale-while-revalidate=2N
//
// It removes any Pragma header and appends Accept-Encoding, Origin to Vary
// without clobbering existing response headers. Non-positive values, error
// statuses, mutating methods, Authorization requests, and Set-Cookie responses
// clamp to Cache-Control: no-store.
func EdgeCache(maxAgeSeconds int) Middleware {
	return EdgeCacheWithConfig(EdgeCacheConfig{
		MaxAge:               maxAgeSeconds,
		StaleWhileRevalidate: doubleMaxAgeSafe(maxAgeSeconds),
		Vary:                 defaultEdgeCacheVary,
	})
}

// EdgeCacheWithConfig returns a stdlib net/http middleware that applies edge-caching
// Cache-Control and Vary headers according to cfg without clobbering existing
// response headers. Non-positive MaxAge, non-GET/HEAD methods, non-2xx/304 statuses,
// Authorization requests, and Set-Cookie responses clamp to Cache-Control: no-store.
func EdgeCacheWithConfig(cfg EdgeCacheConfig) Middleware {
	apply := NewEdgeCacheHeaderApplier(cfg)
	if cfg.MaxAge <= 0 {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				apply(w.Header())
				next.ServeHTTP(w, r)
			})
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ecw := &edgeCacheResponseWriter{
				w:     w,
				req:   r,
				cfg:   cfg,
				apply: apply,
			}
			next.ServeHTTP(ecw, r)
			if !ecw.headerWritten {
				ecw.applyForStatus(http.StatusOK)
			}
		})
	}
}

type edgeCacheResponseWriter struct {
	w             http.ResponseWriter
	req           *http.Request
	cfg           EdgeCacheConfig
	apply         func(http.Header)
	headerWritten bool
}

func (w *edgeCacheResponseWriter) Header() http.Header {
	return w.w.Header()
}

func (w *edgeCacheResponseWriter) applyForStatus(code int) {
	if ShouldEdgeCacheResponseWithConfig(w.req, code, w.Header(), w.cfg) {
		w.apply(w.Header())
		return
	}
	clampNoStore(w.Header())
}

func (w *edgeCacheResponseWriter) WriteHeader(code int) {
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		w.w.WriteHeader(code)
		return
	}
	if !w.headerWritten {
		w.headerWritten = true
		w.applyForStatus(code)
	}
	w.w.WriteHeader(code)
}

func (w *edgeCacheResponseWriter) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	return w.w.Write(p)
}

func (w *edgeCacheResponseWriter) Flush() {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *edgeCacheResponseWriter) Unwrap() http.ResponseWriter {
	return w.w
}
