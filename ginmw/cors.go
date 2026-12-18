// SPDX-License-Identifier: MIT

// Package ginmw — CORS adapter for gin.
package ginmw

import (
	"strings"

	"github.com/abeta-dev/go-libs/httputil"
	"github.com/gin-gonic/gin"
)

func hasWildcardOrigin(origins []string) bool {
	for _, o := range origins {
		if strings.TrimSpace(o) == "*" {
			return true
		}
	}
	return false
}

// CORS returns a Gin middleware that handles cross-origin requests.
// allowedOrigins may contain "*", exact origins, or strict HTTPS wildcard-prefix
// entries like "*.example.com".
//
// Security guarantee: when allowedOrigins contains "*", AllowCredentials is
// automatically disabled so arbitrary requesting origins are never reflected
// with Access-Control-Allow-Credentials: true.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	cfg := httputil.DefaultCORSConfig(allowedOrigins...)
	cfg.AllowedHeaders = []string{"Content-Type", "Authorization"}
	cfg.ExposeHeaders = []string{"Content-Disposition", "Content-Type", "Content-Length"}
	if hasWildcardOrigin(allowedOrigins) {
		cfg.AllowCredentials = false
	}
	return CORSWithConfig(cfg)
}

// CORSWithConfig returns a Gin middleware enforcing full httputil.CORSConfig
// rules including AllowedOriginPatterns, strict HTTPS wildcard label matching,
// wildcard+credentials protection, Access-Control-Max-Age, strict real-preflight
// detection, Vary header merging, and optional RejectDisallowedPreflight (403).
func CORSWithConfig(cfg httputil.CORSConfig) gin.HandlerFunc {
	apply := httputil.NewCORSApplier(cfg)
	return func(c *gin.Context) {
		if status, handled := apply(c.Writer, c.Request); handled {
			c.AbortWithStatus(status)
			return
		}
		c.Next()
	}
}
