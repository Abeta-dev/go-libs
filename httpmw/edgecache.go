// SPDX-License-Identifier: MIT

package httpmw

import (
	"fmt"
	"net/http"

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
}

var defaultEdgeCacheVary = []string{"Accept-Encoding", "Origin"}

// NewEdgeCacheHeaderApplier precomputes header mutations for cfg and returns a
// reusable header applier shared by stdlib httpmw and Gin ginmw middlewares.
func NewEdgeCacheHeaderApplier(cfg EdgeCacheConfig) func(http.Header) {
	if cfg.MaxAge <= 0 {
		return func(h http.Header) {
			h.Set("Cache-Control", "no-store")
			h.Del("Pragma")
		}
	}

	varyHeaders := cfg.Vary
	if len(varyHeaders) == 0 {
		varyHeaders = defaultEdgeCacheVary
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

// EdgeCache returns a stdlib net/http middleware configured for shared edge/CDN caching.
// For positive maxAgeSeconds (N), it sets:
//
//	Cache-Control: public, s-maxage=N, stale-while-revalidate=2N
//
// It removes any Pragma header and appends Accept-Encoding, Origin to Vary
// without clobbering existing response headers. Non-positive values clamp to
// Cache-Control: no-store.
func EdgeCache(maxAgeSeconds int) Middleware {
	return EdgeCacheWithConfig(EdgeCacheConfig{
		MaxAge:               maxAgeSeconds,
		StaleWhileRevalidate: maxAgeSeconds * 2,
		Vary:                 defaultEdgeCacheVary,
	})
}

// EdgeCacheWithConfig returns a stdlib net/http middleware that applies edge-caching
// Cache-Control and Vary headers according to cfg without clobbering existing
// response headers. Non-positive MaxAge clamps to Cache-Control: no-store.
func EdgeCacheWithConfig(cfg EdgeCacheConfig) Middleware {
	apply := NewEdgeCacheHeaderApplier(cfg)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apply(w.Header())
			next.ServeHTTP(w, r)
		})
	}
}
