// SPDX-License-Identifier: MIT

package ginmw

import (
	"math"
	"net/http"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/gin-gonic/gin"
)

// EdgeCacheConfig configures CDN and reverse-proxy caching headers applied by
// EdgeCacheWithConfig.
type EdgeCacheConfig = httpmw.EdgeCacheConfig

// EdgeCache returns a Gin middleware configured for shared edge/CDN caching.
// For positive maxAgeSeconds (N), cacheable GET/HEAD 2xx/304 responses without
// Authorization or Set-Cookie receive:
//
//	Cache-Control: public, s-maxage=N, stale-while-revalidate=2N
//
// It removes any Pragma header and appends Accept-Encoding, Origin to Vary
// without clobbering existing response headers. Non-positive values, error
// statuses, mutating methods, Authorization requests, and Set-Cookie responses
// clamp to Cache-Control: no-store.
func EdgeCache(maxAgeSeconds int) gin.HandlerFunc {
	swr := 0
	if maxAgeSeconds > 0 {
		if maxAgeSeconds > math.MaxInt/2 {
			swr = math.MaxInt
		} else {
			swr = maxAgeSeconds * 2
		}
	}
	return EdgeCacheWithConfig(EdgeCacheConfig{
		MaxAge:               maxAgeSeconds,
		StaleWhileRevalidate: swr,
	})
}

// EdgeCacheWithConfig returns a Gin middleware that applies edge-caching
// Cache-Control and Vary headers according to cfg without clobbering existing
// response headers. Non-positive MaxAge, non-GET/HEAD methods, non-2xx/304 statuses,
// Authorization requests, and Set-Cookie responses clamp to Cache-Control: no-store.
func EdgeCacheWithConfig(cfg EdgeCacheConfig) gin.HandlerFunc {
	apply := httpmw.NewEdgeCacheHeaderApplier(cfg)
	if cfg.MaxAge <= 0 {
		return func(c *gin.Context) {
			apply(c.Writer.Header())
			c.Next()
		}
	}
	return func(c *gin.Context) {
		gw := &ginEdgeCacheWriter{
			ResponseWriter: c.Writer,
			req:            c.Request,
			cfg:            cfg,
			apply:          apply,
		}
		c.Writer = gw
		c.Next()
		if !gw.applied {
			gw.applyOnce(gw.Status())
		}
	}
}

type ginEdgeCacheWriter struct {
	gin.ResponseWriter
	req     *http.Request
	cfg     EdgeCacheConfig
	apply   func(http.Header)
	applied bool
}

var clampEdgeCacheNoStore = httpmw.NewEdgeCacheHeaderApplier(EdgeCacheConfig{})

func (w *ginEdgeCacheWriter) applyOnce(code int) {
	if w.applied {
		return
	}
	w.applied = true
	if httpmw.ShouldEdgeCacheResponseWithConfig(w.req, code, w.Header(), w.cfg) {
		w.apply(w.Header())
		return
	}
	clampEdgeCacheNoStore(w.Header())
}

func (w *ginEdgeCacheWriter) WriteHeaderNow() {
	w.applyOnce(w.Status())
	w.ResponseWriter.WriteHeaderNow()
}

func (w *ginEdgeCacheWriter) Write(p []byte) (int, error) {
	w.applyOnce(w.Status())
	return w.ResponseWriter.Write(p)
}

func (w *ginEdgeCacheWriter) WriteString(s string) (int, error) {
	w.applyOnce(w.Status())
	return w.ResponseWriter.WriteString(s)
}

func (w *ginEdgeCacheWriter) Flush() {
	w.applyOnce(w.Status())
	w.ResponseWriter.Flush()
}
