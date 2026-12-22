// SPDX-License-Identifier: MIT

// Package ginmw — ratelimit adapters (gin-native wrappers).
package ginmw

import (
	"context"
	"net/http"

	"github.com/abeta-dev/go-libs/ratelimit"
	"github.com/gin-gonic/gin"
)

type rateLimitKeyCtxKey struct{}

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
	if len(keyFunc) == 0 || keyFunc[0] == nil {
		return wrapRateLimitMiddleware(ratelimit.NewWithLimiterOptions(limiter))
	}
	kf := keyFunc[0]
	wrapped := wrapRateLimitMiddleware(ratelimit.NewWithLimiterOptions(limiter, ratelimit.WithKeyFunc(func(r *http.Request) string {
		key, _ := r.Context().Value(rateLimitKeyCtxKey{}).(string)
		return key
	})))
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), rateLimitKeyCtxKey{}, kf(c)))
		wrapped(c)
	}
}

// GlobalRateLimitWithOptions is GlobalRateLimit (200 req/min per client) configured with
// ratelimit options such as WithTrustedProxies, WithIgnoreXRealIP, WithStrictXFFSuffix,
// WithIPv6PrefixMask, WithMaxKeys, WithKeyFunc, and WithMetrics.
func GlobalRateLimitWithOptions(opts ...ratelimit.Option) gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewGlobal(opts...))
}

// AuthRateLimitWithOptions is AuthRateLimit (10 req/min per client) configured with
// ratelimit options such as WithTrustedProxies, WithIgnoreXRealIP, WithStrictXFFSuffix,
// and WithIPv6PrefixMask.
func AuthRateLimitWithOptions(opts ...ratelimit.Option) gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewAuth(opts...))
}

// RateLimitWithLimiterOptions applies rate limiting using any ratelimit.Limiter configured
// with ratelimit options (RealIPOption is an alias for Option), including
// WithTrustedProxies, WithTrustedIPNets, WithDefaultTrustedProxies,
// WithTrustedPlatformHeader, WithServerlessPlatformHeader, WithIgnoreXRealIP,
// WithStrictXFFSuffix, WithIPv6PrefixMask, WithMaxKeys, WithKeyFunc,
// WithOnLimitHandler, WithLimitHeaders, WithMetrics, and WithClock. Forwarding
// headers are only honoured when the direct peer is inside an explicitly configured
// trusted proxy range (or when WithServerlessPlatformHeader is explicitly set).
// When WithMaxKeys is provided and limiter implements ratelimit.MaxKeysSetter
// (including *ratelimit.TokenBucketLimiter and *ratelimit.SlidingWindowLimiter),
// SetMaxKeys is applied automatically.
func RateLimitWithLimiterOptions(limiter ratelimit.Limiter, opts ...ratelimit.RealIPOption) gin.HandlerFunc {
	return wrapRateLimitMiddleware(ratelimit.NewWithLimiterOptions(limiter, opts...))
}

// LegacyClientIPKeyFunc keys rate limits by gin's c.ClientIP(), which honours
// X-Forwarded-For / X-Real-IP according to the engine's trusted-proxy configuration
// (gin trusts every proxy by default, so clients can spoof their key).
//
// Deprecated: Since v0.16.0 (remove in >= v0.18.0). Use RateLimitWithLimiterOptions with ratelimit.WithTrustedProxies instead.
func LegacyClientIPKeyFunc(c *gin.Context) string {
	return c.ClientIP()
}
