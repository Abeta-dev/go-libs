// SPDX-License-Identifier: MIT

package ginmw

import (
	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/gin-gonic/gin"
)

// EdgeCacheConfig configures CDN and reverse-proxy caching headers applied by
// EdgeCacheWithConfig.
type EdgeCacheConfig = httpmw.EdgeCacheConfig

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
	})
}

// EdgeCacheWithConfig returns a Gin middleware that applies edge-caching
// Cache-Control and Vary headers according to cfg without clobbering existing
// response headers. Non-positive MaxAge clamps to Cache-Control: no-store.
func EdgeCacheWithConfig(cfg EdgeCacheConfig) gin.HandlerFunc {
	apply := httpmw.NewEdgeCacheHeaderApplier(cfg)
	return func(c *gin.Context) {
		apply(c.Writer.Header())
		c.Next()
	}
}
