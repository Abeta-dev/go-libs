// SPDX-License-Identifier: MIT

// Package ginmw — CORS adapter for gin.
package ginmw

import (
	"net/http"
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

func addVaryHeader(h http.Header, value string) {
	for _, v := range h.Values("Vary") {
		for _, token := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(token), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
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

func hasOriginSpecificRule(cfg httputil.CORSConfig) bool {
	if len(cfg.AllowedOriginPatterns) > 0 || cfg.RejectDisallowedPreflight {
		return true
	}
	for _, o := range cfg.AllowedOrigins {
		trimmed := strings.TrimSpace(o)
		if trimmed != "" && trimmed != "*" {
			return true
		}
	}
	return false
}

// CORSWithConfig returns a Gin middleware enforcing full httputil.CORSConfig
// rules including AllowedOriginPatterns, strict HTTPS wildcard label matching,
// wildcard+credentials protection, and optional RejectDisallowedPreflight (403).
func CORSWithConfig(cfg httputil.CORSConfig) gin.HandlerFunc {
	methods := strings.Join(cfg.AllowedMethods, ", ")
	headers := strings.Join(cfg.AllowedHeaders, ", ")
	exposed := strings.Join(cfg.ExposeHeaders, ", ")
	variesByOrigin := hasOriginSpecificRule(cfg)

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		allowed, isStar := httputil.MatchCORSOrigin(origin, cfg)

		if variesByOrigin {
			addVaryHeader(c.Writer.Header(), "Origin")
		}

		if allowed {
			if isStar {
				c.Header("Access-Control-Allow-Origin", "*")
			} else {
				c.Header("Access-Control-Allow-Origin", origin)
				addVaryHeader(c.Writer.Header(), "Origin")
				if cfg.AllowCredentials {
					c.Header("Access-Control-Allow-Credentials", "true")
				}
			}
			if methods != "" {
				c.Header("Access-Control-Allow-Methods", methods)
			}
			if headers != "" {
				c.Header("Access-Control-Allow-Headers", headers)
			}
			if exposed != "" {
				c.Header("Access-Control-Expose-Headers", exposed)
			}
		}

		if c.Request.Method == http.MethodOptions {
			if cfg.RejectDisallowedPreflight && origin != "" && !allowed {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}
