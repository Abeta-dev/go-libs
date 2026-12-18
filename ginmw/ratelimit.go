// SPDX-License-Identifier: MIT

// Package ginmw — ratelimit adapters (gin-native wrappers).
package ginmw

import (
	"net/http"
	"strconv"

	"github.com/abeta-dev/go-libs/ratelimit"
	"github.com/gin-gonic/gin"
)

// GlobalRateLimit applies standard API protection: 200 req/min per IP.
func GlobalRateLimit() gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewGlobal())
}

// AuthRateLimit applies strict brute-force protection: 10 req/min per IP.
func AuthRateLimit() gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewAuth())
}

func wrapRateLimitMiddleware(mw func(http.Handler) http.Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		allowed := false
		h := mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			allowed = true
			c.Request = r
		}))
		h.ServeHTTP(c.Writer, c.Request)
		if !allowed {
			c.Abort()
			return
		}
		c.Next()
	}
}

// RateLimitWithLimiter applies rate limiting using any ratelimit.Limiter implementation.
// An optional keyFunc can be supplied. The secure default key is the direct TCP peer
// address (r.RemoteAddr) via ratelimit.DefaultKeyFunc: client-controlled X-Forwarded-For
// and X-Real-IP headers are ignored. Behind a reverse proxy use RateLimitWithLimiterOptions
// with ratelimit.WithTrustedProxies. Since v0.16.0 this no longer honours gin's
// c.ClientIP() (which trusts every proxy unless Engine.SetTrustedProxies is called);
// pass LegacyClientIPKeyFunc to restore the old behavior explicitly.
func RateLimitWithLimiter(limiter ratelimit.Limiter, keyFunc ...func(*gin.Context) string) gin.HandlerFunc {
	kf := func(c *gin.Context) string {
		return ratelimit.DefaultKeyFunc(c.Request)
	}
	if len(keyFunc) > 0 && keyFunc[0] != nil {
		kf = keyFunc[0]
	}
	return func(c *gin.Context) {
		key := kf(c)
		if !limiter.Allow(key) {
			c.Header("RateLimit-Remaining", "0")
			c.Header("X-RateLimit-Remaining", "0")
			c.Header("Retry-After", "1")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "too many requests",
				"code":  "RATE_LIMITED",
			})
			return
		}
		rem := limiter.Remaining(key)
		c.Header("RateLimit-Remaining", strconv.Itoa(rem))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(rem))
		c.Next()
	}
}

// GlobalRateLimitWithOptions is GlobalRateLimit (200 req/min per client) configured with
// ratelimit options such as WithTrustedProxies, WithIgnoreXRealIP, WithStrictXFFSuffix,
// WithMaxKeys, WithKeyFunc, and WithMetrics.
func GlobalRateLimitWithOptions(opts ...ratelimit.Option) gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewGlobal(opts...))
}

// AuthRateLimitWithOptions is AuthRateLimit (10 req/min per client) configured with
// ratelimit options such as WithTrustedProxies, WithIgnoreXRealIP, and WithStrictXFFSuffix.
func AuthRateLimitWithOptions(opts ...ratelimit.Option) gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewAuth(opts...))
}

// RateLimitWithLimiterOptions applies rate limiting using any ratelimit.Limiter with the
// client key resolved by ratelimit.KeyFuncWithRealIPOptions. Forwarding headers are only
// honoured when the direct peer is inside an explicitly configured trusted proxy range
// (ratelimit.WithTrustedProxies / WithTrustedIPNets / WithDefaultTrustedProxies).
func RateLimitWithLimiterOptions(limiter ratelimit.Limiter, opts ...ratelimit.RealIPOption) gin.HandlerFunc {
	kf := ratelimit.KeyFuncWithRealIPOptions(opts...)
	return RateLimitWithLimiter(limiter, func(c *gin.Context) string {
		return kf(c.Request)
	})
}

// LegacyClientIPKeyFunc keys rate limits by gin's c.ClientIP(), which honours
// X-Forwarded-For / X-Real-IP according to the engine's trusted-proxy configuration
// (gin trusts every proxy by default, so clients can spoof their key).
//
// Deprecated: Since v0.16.0 (remove in >= v0.18.0). Use RateLimitWithLimiterOptions with ratelimit.WithTrustedProxies instead.
func LegacyClientIPKeyFunc(c *gin.Context) string {
	return c.ClientIP()
}
