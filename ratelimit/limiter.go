// SPDX-License-Identifier: MIT

package ratelimit

import (
	"net/http"
	"strconv"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
)

// Limiter is the universal interface implemented by all rate limiting algorithms.
type Limiter interface {
	// Allow checks if 1 event is permitted for the given key.
	Allow(key string) bool
	// AllowN checks if n events are permitted for the given key.
	AllowN(key string, n int) bool
	// Remaining returns the estimated number of permitted requests remaining in the current period.
	Remaining(key string) int
	// Reset clears rate limit state for the given key.
	Reset(key string)
}

// ResultLimiter is an optional extension of Limiter that atomically evaluates a
// request and returns the remaining budget and retry-after duration without TOCTOU races.
type ResultLimiter interface {
	Limiter
	AllowRemaining(key string) (allowed bool, remaining int, retryAfter time.Duration)
}

// LimitReporter is an optional interface implemented by limiters that expose
// their configured request capacity for RateLimit-Limit / X-RateLimit-Limit headers.
type LimitReporter interface {
	Limit() int
}

// MaxKeysSetter is an optional interface implemented by in-memory limiters
// (such as *TokenBucketLimiter and *SlidingWindowLimiter) that support applying
// WithMaxKeys LRU key-capacity limits through middleware constructors such as
// NewWithLimiterOptions and ginmw.RateLimitWithLimiterOptions.
type MaxKeysSetter interface {
	SetMaxKeys(n int)
}

// KeyFunc extracts a rate limit identifier from an HTTP request.
type KeyFunc func(r *http.Request) string

// OnLimitHandler handles rate-limited HTTP requests with the computed retry-after duration.
type OnLimitHandler func(w http.ResponseWriter, r *http.Request, retryAfter time.Duration)

// DefaultKeyFunc extracts the client IP address from the request, masking IPv6
// clients to their /64 prefix (DefaultIPv6PrefixBits) to match the default
// middleware key strategy.
func DefaultKeyFunc(r *http.Request) string {
	return realIPWithConfig(r, realIPConfig{ipv6PrefixBits: DefaultIPv6PrefixBits})
}

// NewWithLimiter creates standard net/http middleware using any Limiter implementation.
func NewWithLimiter(limiter Limiter, keyFunc ...KeyFunc) func(http.Handler) http.Handler {
	var opts []Option
	if len(keyFunc) > 0 && keyFunc[0] != nil {
		opts = append(opts, WithKeyFunc(keyFunc[0]))
	}
	return NewWithLimiterOptions(limiter, opts...)
}

// NewWithLimiterOptions creates standard net/http middleware using any Limiter
// implementation configured with functional options (WithKeyFunc, WithMetrics,
// WithOnLimitHandler, WithLimitHeaders, WithMaxKeys, WithClock,
// WithTrustedProxies, WithTrustedPlatformHeader, WithServerlessPlatformHeader,
// WithIgnoreXRealIP, WithStrictXFFSuffix, WithIPv6PrefixMask).
//
// By default IPv6 client addresses are masked to their /64 prefix
// (DefaultIPv6PrefixBits; pass WithIPv6PrefixMask(128) for exact host keys).
// When WithMaxKeys is supplied explicitly and limiter implements MaxKeysSetter
// (including *TokenBucketLimiter and *SlidingWindowLimiter), SetMaxKeys is
// applied to override the limiter's key-capacity bound; otherwise the limiter's
// own bound is preserved (DefaultMaxKeys for NewTokenBucket/NewSlidingWindow).
// External limiters that do not implement MaxKeysSetter manage their own
// storage bounds.
func NewWithLimiterOptions(limiter Limiter, opts ...Option) Middleware {
	cfg := applyOptions(opts)
	return buildLimiterMiddleware(limiter, cfg)
}

// DefaultMaxKeys is the default cap on per-key buckets kept by the in-memory
// limiters; the least recently used keys are evicted beyond it.
const DefaultMaxKeys = 100_000

// DefaultIPv6PrefixBits is the default prefix length IPv6 client addresses are
// masked to before keying, so one subscriber allocation cannot rotate host
// bits to get a fresh bucket per address. Use WithIPv6PrefixMask(128) to key
// on exact addresses.
const DefaultIPv6PrefixBits = 64

func applyOptions(opts []Option) options {
	cfg := options{
		limitHeaders: true,
		maxKeys:      DefaultMaxKeys,
		realIP:       realIPConfig{ipv6PrefixBits: DefaultIPv6PrefixBits},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.metrics.Allowed == nil {
		cfg.metrics.Allowed = metrics.NoopCounter{}
	}
	if cfg.metrics.Blocked == nil {
		cfg.metrics.Blocked = metrics.NoopCounter{}
	}
	if cfg.clock == nil {
		cfg.clock = clock.NewReal()
	}
	return cfg
}

func buildLimiterMiddleware(limiter Limiter, cfg options) Middleware {
	kf := cfg.keyFunc
	if kf == nil {
		realIPCfg := cfg.realIP
		kf = func(r *http.Request) string {
			return realIPWithConfig(r, realIPCfg)
		}
	}

	if cfg.maxKeysSet {
		if mk, ok := limiter.(MaxKeysSetter); ok {
			mk.SetMaxKeys(cfg.maxKeys)
		}
	}

	limit := 0
	if lr, ok := limiter.(LimitReporter); ok {
		limit = lr.Limit()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := kf(r)
			allowed, remaining, retryAfter := evaluateLimiter(limiter, key)
			if !allowed {
				cfg.metrics.Blocked.Inc()
				if cfg.metrics.OnLimit != nil {
					cfg.metrics.OnLimit(r, key, retryAfter)
				}
				if cfg.limitHeaders {
					writeBlockedHeaders(w.Header(), limit, cfg.clock.Now(), retryAfter)
				}
				if cfg.onLimitHandler != nil {
					cfg.onLimitHandler(w, r, retryAfter)
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"too many requests","code":"RATE_LIMITED"}`))
				return
			}

			cfg.metrics.Allowed.Inc()
			if cfg.metrics.OnAllow != nil {
				cfg.metrics.OnAllow(r, key, remaining)
			}
			if cfg.limitHeaders {
				writeAllowedHeaders(w.Header(), limit, remaining)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func evaluateLimiter(limiter Limiter, key string) (allowed bool, remaining int, retryAfter time.Duration) {
	if limiter == nil {
		return false, 0, time.Second
	}
	if rl, ok := limiter.(ResultLimiter); ok {
		return rl.AllowRemaining(key)
	}
	if !limiter.Allow(key) {
		return false, 0, time.Second
	}
	return true, limiter.Remaining(key), 0
}

func retryAfterSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 1
	}
	secs := int64(d / time.Second)
	if d%time.Second != 0 {
		secs++
	}
	return max(int64(1), secs)
}

func writeBlockedHeaders(h http.Header, limit int, now time.Time, retryAfter time.Duration) {
	if limit > 0 {
		limitStr := strconv.Itoa(limit)
		h.Set("RateLimit-Limit", limitStr)
		h.Set("X-RateLimit-Limit", limitStr)
	}
	secs := retryAfterSeconds(retryAfter)
	secsStr := strconv.FormatInt(secs, 10)
	resetUnix := strconv.FormatInt(now.Add(time.Duration(secs)*time.Second).Unix(), 10)
	h.Set("RateLimit-Remaining", "0")
	h.Set("X-RateLimit-Remaining", "0")
	h.Set("RateLimit-Reset", secsStr)
	h.Set("X-RateLimit-Reset", resetUnix)
	h.Set("Retry-After", secsStr)
}

func writeAllowedHeaders(h http.Header, limit, remaining int) {
	if limit > 0 {
		limitStr := strconv.Itoa(limit)
		h.Set("RateLimit-Limit", limitStr)
		h.Set("X-RateLimit-Limit", limitStr)
	}
	remStr := strconv.Itoa(remaining)
	h.Set("RateLimit-Remaining", remStr)
	h.Set("X-RateLimit-Remaining", remStr)
}
