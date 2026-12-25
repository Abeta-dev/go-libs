// SPDX-License-Identifier: MIT

// Package ratelimit provides HTTP middleware for IP-based rate limiting using
// a token-bucket algorithm. It has zero external dependencies (stdlib only).
//
// Two pre-built constructors are provided for the most common web service patterns:
//   - NewGlobal — for API-wide protection (generous, flood prevention)
//   - NewAuth   — for login/sensitive endpoints (strict, brute-force prevention)
//
// Usage:
//
//	// Any chi/http router:
//	router.Use(ratelimit.NewGlobal())                      // 200/min per IP
//	router.With(ratelimit.NewAuth()).Post("/login", h)      // 10/min per IP
//
//	// Custom limits:
//	router.Use(ratelimit.New(500, time.Minute))
package ratelimit

import (
	"net"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
)

// ── Metrics & Options ─────────────────────────────────────────────────────────

// Metrics holds optional metrics collectors and lifecycle observer callbacks
// for rate limiter observability.
type Metrics struct {
	Allowed metrics.Counter
	Blocked metrics.Counter
	// OnAllow is an optional callback invoked whenever a request is permitted.
	OnAllow func(r *http.Request, key string, remaining int)
	// OnLimit is an optional callback invoked whenever a request is rate-limited.
	OnLimit func(r *http.Request, key string, retryAfter time.Duration)
}

type options struct {
	metrics        Metrics
	realIP         realIPConfig
	clock          clock.Clock
	keyFunc        KeyFunc
	onLimitHandler OnLimitHandler
	limitHeaders   bool
	maxKeys        int
	maxKeysSet     bool
}

// Option configures rate limiting middleware, limiters, and real-IP extraction.
type Option func(*options)

// WithClock sets an abstract time source for the rate limiter.
// If nil or not provided, clock.NewReal() is used.
func WithClock(c clock.Clock) Option {
	return func(o *options) {
		if c != nil {
			o.clock = c
		}
	}
}

// WithMetrics attaches metrics instrumentation and optional observer hooks to the rate limiter.
func WithMetrics(m Metrics) Option {
	return func(o *options) {
		o.metrics = m
	}
}

// WithTrustedProxies configures trusted reverse proxy CIDRs/IPs for real IP extraction.
func WithTrustedProxies(cidrs ...string) Option {
	proxies := ParseTrustedProxies(cidrs...)
	return func(o *options) {
		o.realIP.trustedProxies = append(o.realIP.trustedProxies, proxies...)
	}
}

// WithTrustedIPNets configures trusted reverse proxy *net.IPNet ranges directly.
func WithTrustedIPNets(nets ...*net.IPNet) Option {
	return func(o *options) {
		o.realIP.trustedProxies = append(o.realIP.trustedProxies, nets...)
	}
}

// WithDefaultTrustedProxies configures standard private and loopback networks as trusted proxies.
func WithDefaultTrustedProxies() Option {
	return WithTrustedProxies(DefaultTrustedCIDRs...)
}

// WithKeyFunc sets a custom rate-limit key extraction strategy (e.g. user ID,
// tenant ID, or composite route+IP key) overriding default client IP extraction.
func WithKeyFunc(fn func(*http.Request) string) Option {
	return func(o *options) {
		if fn != nil {
			o.keyFunc = fn
		}
	}
}

// WithOnLimitHandler overrides the default HTTP 429 JSON response writer when a
// request is rejected by the rate limiter.
func WithOnLimitHandler(fn func(w http.ResponseWriter, r *http.Request, retryAfter time.Duration)) Option {
	return func(o *options) {
		if fn != nil {
			o.onLimitHandler = fn
		}
	}
}

// WithLimitHeaders controls whether standard RateLimit-* / X-RateLimit-* and
// Retry-After headers are emitted by the rate-limiting middleware (default true).
func WithLimitHeaders(enabled bool) Option {
	return func(o *options) {
		o.limitHeaders = enabled
	}
}

// WithMaxKeys bounds the maximum number of active per-key buckets retained in
// memory by TokenBucketLimiter and SlidingWindowLimiter using LRU eviction to
// prevent OOM under distributed IP floods. Non-positive values are ignored.
func WithMaxKeys(n int) Option {
	return func(o *options) {
		if n > 0 {
			o.maxKeys = n
			o.maxKeysSet = true
		}
	}
}

// ── Middleware constructor ─────────────────────────────────────────────────────

// Middleware is an http.Handler middleware function.
type Middleware = func(http.Handler) http.Handler

// New returns an IP-based rate-limiting middleware.
//   - capacity: maximum requests allowed in window
//   - window: rolling time window for the capacity
//
// By default IPv6 clients are keyed by their /64 prefix (DefaultIPv6PrefixBits;
// override with WithIPv6PrefixMask) and at most DefaultMaxKeys buckets are kept
// (override with WithMaxKeys).
//
// Example: New(200, time.Minute) → 200 requests per minute per IP
func New(capacity int, window time.Duration, opts ...Option) Middleware {
	cfg := applyOptions(opts)

	if capacity <= 0 {
		capacity = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	refillRate := window / time.Duration(capacity)
	if refillRate <= 0 {
		refillRate = time.Nanosecond
	}
	limiter := NewTokenBucket(capacity, refillRate, WithClock(cfg.clock), WithMaxKeys(cfg.maxKeys))
	cfg.maxKeysSet = false
	return buildLimiterMiddleware(limiter, cfg)
}

// NewGlobal returns a middleware with the standard global API limit: 200 req/min per IP.
// Apply as the second or third middleware on every route (after security headers).
func NewGlobal(opts ...Option) Middleware {
	return New(200, time.Minute, opts...)
}

// NewAuth returns a middleware with a strict login limit: 10 req/min per IP.
// Apply only on authentication endpoints to prevent brute-force attacks.
func NewAuth(opts ...Option) Middleware {
	return New(10, time.Minute, opts...)
}
