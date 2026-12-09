// SPDX-License-Identifier: MIT

package ginmw

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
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

// EdgeCache returns a Gin middleware configured for shared edge/CDN caching.
// For positive maxAgeSeconds (N), it sets:
//
//	Cache-Control: public, s-maxage=N, stale-while-revalidate=2N
//
// It removes any Pragma header and appends Accept-Encoding, Origin to Vary
// without clobbering existing response headers. Non-positive values clamp to
// Cache-Control: no-store.
func EdgeCache(maxAgeSeconds int) gin.HandlerFunc {
	return EdgeCacheWithConfig(EdgeCacheConfig{
		MaxAge:               maxAgeSeconds,
		StaleWhileRevalidate: maxAgeSeconds * 2,
		Vary:                 defaultEdgeCacheVary,
	})
}

// EdgeCacheWithConfig returns a Gin middleware that applies edge-caching
// Cache-Control and Vary headers according to cfg without clobbering existing
// response headers. Non-positive MaxAge clamps to Cache-Control: no-store.
func EdgeCacheWithConfig(cfg EdgeCacheConfig) gin.HandlerFunc {
	if cfg.MaxAge <= 0 {
		return func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Writer.Header().Del("Pragma")
			c.Next()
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

	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("Cache-Control", cacheControl)
		h.Del("Pragma")
		appendVaryHeaders(h, varyHeaders)
		c.Next()
	}
}

func appendVaryHeaders(h http.Header, extra []string) {
	seen := make(map[string]bool)
	var tokens []string

	addToken := func(raw string) {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			return
		}
		key := strings.ToLower(tok)
		if seen[key] {
			return
		}
		seen[key] = true
		tokens = append(tokens, tok)
	}

	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			addToken(part)
		}
	}
	for _, v := range extra {
		addToken(v)
	}
	if len(tokens) > 0 {
		h.Set("Vary", strings.Join(tokens, ", "))
	}
}
