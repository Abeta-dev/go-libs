// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/ratelimit"
)

func serveRecorder(t *testing.T, h http.Handler, remote string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	h.ServeHTTP(w, req)
	return w
}

func serve(t *testing.T, h http.Handler, remote string, headers map[string]string) int {
	t.Helper()
	return serveRecorder(t, h, remote, headers).Code
}

// The default key ignores client-controlled forwarding headers, so an
// attacker cannot mint a fresh bucket per request by rotating X-Forwarded-For.
func TestRateLimitWithLimiter_SecureDefaultIgnoresSpoofedForwardedHeaders(t *testing.T) {
	limiter := ratelimit.NewTokenBucket(1, time.Minute)
	r := newRouter(ginmw.RateLimitWithLimiter(limiter))

	assert.Equal(t, 200, serve(t, r, "203.0.113.9:1000", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	assert.Equal(t, 429, serve(t, r, "203.0.113.9:1000", map[string]string{"X-Forwarded-For": "198.51.100.2", "X-Real-IP": "198.51.100.3"}))
}

// Legacy gin c.ClientIP() behavior stays reachable, explicitly, during the N+2 window.
func TestRateLimitWithLimiter_LegacyClientIPKeyFuncIsSpoofable(t *testing.T) {
	limiter := ratelimit.NewTokenBucket(1, time.Minute)
	r := newRouter(ginmw.RateLimitWithLimiter(limiter, ginmw.LegacyClientIPKeyFunc)) //nolint:staticcheck // exercising deprecated legacy escape hatch
	assert.Equal(t, 200, serve(t, r, "203.0.113.9:1000", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	assert.Equal(t, 200, serve(t, r, "203.0.113.9:1000", map[string]string{"X-Forwarded-For": "198.51.100.2"}))
}

func TestRateLimitWithLimiterOptions_TrustedProxyHonoursForwardedClient(t *testing.T) {
	limiter := ratelimit.NewTokenBucket(1, time.Minute)
	r := newRouter(ginmw.RateLimitWithLimiterOptions(limiter, ratelimit.WithTrustedProxies("10.0.0.0/8"), ratelimit.WithIgnoreXRealIP()))

	// Trusted proxy: distinct real clients get distinct buckets.
	assert.Equal(t, 200, serve(t, r, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	assert.Equal(t, 200, serve(t, r, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.2"}))
	assert.Equal(t, 429, serve(t, r, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}))

	// Untrusted peer cannot spoof: both requests share the peer bucket.
	assert.Equal(t, 200, serve(t, r, "203.0.113.9:1", map[string]string{"X-Forwarded-For": "198.51.100.7"}))
	assert.Equal(t, 429, serve(t, r, "203.0.113.9:1", map[string]string{"X-Forwarded-For": "198.51.100.8"}))
}

func TestRateLimitWithLimiterOptions_NoOptionsIsSecureDefault(t *testing.T) {
	limiter := ratelimit.NewTokenBucket(1, time.Minute)
	r := newRouter(ginmw.RateLimitWithLimiterOptions(limiter))
	assert.Equal(t, 200, serve(t, r, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	assert.Equal(t, 429, serve(t, r, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.2"}))
}

func TestGlobalAndAuthRateLimitWithOptions_TrustedProxies(t *testing.T) {
	opts := []ratelimit.Option{ratelimit.WithTrustedProxies("10.0.0.0/8"), ratelimit.WithIgnoreXRealIP()}

	auth := newRouter(ginmw.AuthRateLimitWithOptions(opts...))
	for i := 0; i < 10; i++ {
		assert.Equal(t, 200, serve(t, auth, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	}
	assert.Equal(t, 429, serve(t, auth, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}))
	// A different forwarded client behind the same trusted proxy is unaffected.
	assert.Equal(t, 200, serve(t, auth, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.2"}))

	global := newRouter(ginmw.GlobalRateLimitWithOptions(opts...))
	assert.Equal(t, 200, serve(t, global, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.1"}))

	// Without options the proxy address is the key (secure default).
	plain := newRouter(ginmw.AuthRateLimitWithOptions())
	for i := 0; i < 10; i++ {
		assert.Equal(t, 200, serve(t, plain, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100." + string(rune('1'+i))}))
	}
	assert.Equal(t, 429, serve(t, plain, "10.0.0.5:1", map[string]string{"X-Forwarded-For": "198.51.100.99"}))
}

type spyCounter struct {
	n atomic.Int64
}

func (c *spyCounter) Inc()          { c.n.Add(1) }
func (c *spyCounter) Add(v float64) { c.n.Add(int64(v)) }

type atomicSpyLimiter struct {
	inner               *ratelimit.TokenBucketLimiter
	allowCalls          atomic.Int64
	remainingCalls      atomic.Int64
	allowRemainingCalls atomic.Int64
}

func (s *atomicSpyLimiter) Allow(key string) bool {
	s.allowCalls.Add(1)
	return s.inner.Allow(key)
}

func (s *atomicSpyLimiter) AllowN(key string, n int) bool {
	return s.inner.AllowN(key, n)
}

func (s *atomicSpyLimiter) Remaining(key string) int {
	s.remainingCalls.Add(1)
	return s.inner.Remaining(key)
}

func (s *atomicSpyLimiter) Reset(key string) {
	s.inner.Reset(key)
}

func (s *atomicSpyLimiter) AllowRemaining(key string) (bool, int, time.Duration) {
	s.allowRemainingCalls.Add(1)
	return s.inner.AllowRemaining(key)
}

func (s *atomicSpyLimiter) Limit() int {
	return s.inner.Limit()
}

// Regression PoC: RateLimitWithLimiterOptions must honour all ratelimit.Option
// settings (WithKeyFunc, WithOnLimitHandler, WithLimitHeaders, WithMetrics), not
// silently drop non-RealIP options.
func TestRateLimitWithLimiterOptions_HonoursAllRatelimitOptions(t *testing.T) {
	t.Run("keyfunc_onlimit_metrics_and_dynamic_headers", func(t *testing.T) {
		limiter := ratelimit.NewTokenBucket(1, 30*time.Second)
		allowedCounter := &spyCounter{}
		blockedCounter := &spyCounter{}
		var allowedKeys, blockedKeys []string
		var customCalled bool
		var gotRetry time.Duration
		downstreamRuns := 0

		r := gin.New()
		r.Use(ginmw.RateLimitWithLimiterOptions(
			limiter,
			ratelimit.WithKeyFunc(func(req *http.Request) string {
				return req.Header.Get("X-API-Key")
			}),
			ratelimit.WithMetrics(ratelimit.Metrics{
				Allowed: allowedCounter,
				Blocked: blockedCounter,
				OnAllow: func(_ *http.Request, key string, _ int) {
					allowedKeys = append(allowedKeys, key)
				},
				OnLimit: func(_ *http.Request, key string, retryAfter time.Duration) {
					blockedKeys = append(blockedKeys, key)
					gotRetry = retryAfter
				},
			}),
			ratelimit.WithOnLimitHandler(func(w http.ResponseWriter, _ *http.Request, retryAfter time.Duration) {
				customCalled = true
				w.Header().Set("X-Custom-Retry", retryAfter.String())
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte("custom-gin-429"))
			}),
		))
		r.GET("/test", func(c *gin.Context) {
			downstreamRuns++
			c.String(http.StatusOK, "ok")
		})

		// First request for api-key-1 succeeds.
		w1 := serveRecorder(t, r, "203.0.113.1:1000", map[string]string{"X-API-Key": "api-key-1"})
		assert.Equal(t, http.StatusOK, w1.Code)
		assert.Equal(t, "1", w1.Header().Get("RateLimit-Limit"))
		assert.Equal(t, "1", w1.Header().Get("X-RateLimit-Limit"))
		assert.Equal(t, "0", w1.Header().Get("RateLimit-Remaining"))

		// Second request from a different IP with the SAME X-API-Key is blocked via WithKeyFunc + WithOnLimitHandler.
		w2 := serveRecorder(t, r, "203.0.113.2:2000", map[string]string{"X-API-Key": "api-key-1"})
		assert.Equal(t, http.StatusTooManyRequests, w2.Code)
		assert.True(t, customCalled)
		assert.Equal(t, "custom-gin-429", w2.Body.String())
		assert.Equal(t, "30", w2.Header().Get("Retry-After"))
		assert.Equal(t, "30", w2.Header().Get("RateLimit-Reset"))
		assert.NotEmpty(t, w2.Header().Get("X-RateLimit-Reset"))
		assert.Equal(t, 1, downstreamRuns)
		assert.Equal(t, int64(1), allowedCounter.n.Load())
		assert.Equal(t, int64(1), blockedCounter.n.Load())
		assert.Equal(t, []string{"api-key-1"}, allowedKeys)
		assert.Equal(t, []string{"api-key-1"}, blockedKeys)
		assert.Greater(t, gotRetry, 25*time.Second)

		// Different API key gets its own bucket even from the same IP.
		w3 := serveRecorder(t, r, "203.0.113.1:3000", map[string]string{"X-API-Key": "api-key-2"})
		assert.Equal(t, http.StatusOK, w3.Code)
		assert.Equal(t, 2, downstreamRuns)
	})

	t.Run("with_limit_headers_false_suppresses_headers", func(t *testing.T) {
		limiter := ratelimit.NewTokenBucket(1, time.Minute)
		r := newRouter(ginmw.RateLimitWithLimiterOptions(limiter, ratelimit.WithLimitHeaders(false)))

		w1 := serveRecorder(t, r, "203.0.113.10:1000", nil)
		assert.Equal(t, http.StatusOK, w1.Code)
		assert.Empty(t, w1.Header().Get("RateLimit-Limit"))
		assert.Empty(t, w1.Header().Get("RateLimit-Remaining"))
		assert.Empty(t, w1.Header().Get("X-RateLimit-Remaining"))

		w2 := serveRecorder(t, r, "203.0.113.10:1000", nil)
		assert.Equal(t, http.StatusTooManyRequests, w2.Code)
		assert.Empty(t, w2.Header().Get("Retry-After"))
		assert.Empty(t, w2.Header().Get("RateLimit-Reset"))
		assert.Empty(t, w2.Header().Get("RateLimit-Remaining"))
	})
}

// Regression PoC: RateLimitWithLimiter (default, nil keyFunc, and custom Gin keyFunc)
// delegates atomically to ratelimit.NewWithLimiterOptions — zero TOCTOU double-locking
// and dynamic Retry-After / RateLimit-Limit / RateLimit-Reset headers.
func TestRateLimitWithLimiter_AtomicEvaluationAndDynamicRetryAfter(t *testing.T) {
	cases := []struct {
		name string
		mw   func(l ratelimit.Limiter) gin.HandlerFunc
	}{
		{
			name: "default_key",
			mw:   func(l ratelimit.Limiter) gin.HandlerFunc { return ginmw.RateLimitWithLimiter(l) },
		},
		{
			name: "nil_keyfunc",
			mw:   func(l ratelimit.Limiter) gin.HandlerFunc { return ginmw.RateLimitWithLimiter(l, nil) },
		},
		{
			name: "custom_gin_keyfunc",
			mw: func(l ratelimit.Limiter) gin.HandlerFunc {
				return ginmw.RateLimitWithLimiter(l, func(c *gin.Context) string {
					return c.GetHeader("X-Tenant-ID")
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &atomicSpyLimiter{inner: ratelimit.NewTokenBucket(1, 30*time.Second)}
			r := newRouter(tc.mw(spy))
			hdrs := map[string]string{"X-Tenant-ID": "tenant-atomic"}

			w1 := serveRecorder(t, r, "198.51.100.44:1234", hdrs)
			assert.Equal(t, http.StatusOK, w1.Code)
			assert.Equal(t, "1", w1.Header().Get("RateLimit-Limit"))
			assert.Equal(t, "1", w1.Header().Get("X-RateLimit-Limit"))
			assert.Equal(t, "0", w1.Header().Get("RateLimit-Remaining"))
			assert.Equal(t, "0", w1.Header().Get("X-RateLimit-Remaining"))

			w2 := serveRecorder(t, r, "198.51.100.44:1234", hdrs)
			assert.Equal(t, http.StatusTooManyRequests, w2.Code)
			assert.Equal(t, "1", w2.Header().Get("RateLimit-Limit"))
			assert.Equal(t, "0", w2.Header().Get("RateLimit-Remaining"))
			assert.Equal(t, "30", w2.Header().Get("Retry-After"))
			assert.Equal(t, "30", w2.Header().Get("RateLimit-Reset"))
			assert.NotEmpty(t, w2.Header().Get("X-RateLimit-Reset"))
			assert.Contains(t, w2.Body.String(), "RATE_LIMITED")

			// Atomic ResultLimiter path: AllowRemaining called once per request, zero Allow/Remaining double-locks.
			assert.Equal(t, int64(2), spy.allowRemainingCalls.Load())
			assert.Zero(t, spy.allowCalls.Load())
			assert.Zero(t, spy.remainingCalls.Load())
		})
	}
}

func TestRateLimitWithLimiter_IPNormalizationAndIPv6PrefixMask(t *testing.T) {
	t.Run("ipv4_mapped_ipv6_and_canonical_ipv6_share_bucket", func(t *testing.T) {
		limiter := ratelimit.NewTokenBucket(1, time.Minute)
		r := newRouter(ginmw.RateLimitWithLimiter(limiter))

		// IPv4 and IPv4-mapped IPv6 share the same canonical bucket.
		assert.Equal(t, http.StatusOK, serve(t, r, "203.0.113.9:1000", nil))
		assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "[::ffff:203.0.113.9]:2000", nil))

		// Non-canonical IPv6 representations share the same canonical bucket.
		assert.Equal(t, http.StatusOK, serve(t, r, "[2001:0db8::0001]:1000", nil))
		assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "[2001:DB8::1]:2000", nil))
		assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "[2001:db8:0:0:0:0:0:1]:3000", nil))
	})

	t.Run("ipv6_prefix_mask_blocks_slash64_host_rotation_and_handles_edge_addrs", func(t *testing.T) {
		limiter := ratelimit.NewTokenBucket(1, time.Minute)
		r := newRouter(ginmw.RateLimitWithLimiterOptions(limiter, ratelimit.WithIPv6PrefixMask(64)))

		// Two hosts inside the same IPv6 /64 share a bucket.
		assert.Equal(t, http.StatusOK, serve(t, r, "[2001:db8:abcd:12::1]:1000", nil))
		assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "[2001:db8:abcd:12::ffff]:2000", nil))

		// Different /64 subnet gets its own bucket.
		assert.Equal(t, http.StatusOK, serve(t, r, "[2001:db8:abcd:13::1]:3000", nil))

		// Unix socket and empty RemoteAddr degrade gracefully.
		assert.Equal(t, http.StatusOK, serve(t, r, "/var/run/app.sock", nil))
		assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "/var/run/app.sock", nil))
		assert.Equal(t, http.StatusOK, serve(t, r, "", nil))
		assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "", nil))
	})
}

func TestRateLimitWithLimiter_NilLimiterFailsClosed(t *testing.T) {
	for _, mw := range []gin.HandlerFunc{
		ginmw.RateLimitWithLimiter(nil),
		ginmw.RateLimitWithLimiterOptions(nil),
	} {
		r := newRouter(mw)
		w := serveRecorder(t, r, "203.0.113.10:1234", nil)
		assert.Equal(t, http.StatusTooManyRequests, w.Code)
		assert.Contains(t, w.Body.String(), "RATE_LIMITED")
	}
}

func TestRateLimitWithLimiterOptions_HonoursWithMaxKeysAndServerlessHeader(t *testing.T) {
	limiter := ratelimit.NewTokenBucket(1, time.Minute)
	r := newRouter(ginmw.RateLimitWithLimiterOptions(
		limiter,
		ratelimit.WithMaxKeys(2),
		ratelimit.WithServerlessPlatformHeader("X-Vercel-Forwarded-For"),
	))

	// Populate 2 keys (k1, k2) via serverless platform header.
	assert.Equal(t, http.StatusOK, serve(t, r, "198.51.100.1:1000", map[string]string{"X-Vercel-Forwarded-For": "203.0.113.1, 10.0.0.1"}))
	assert.Equal(t, http.StatusOK, serve(t, r, "198.51.100.1:1000", map[string]string{"X-Vercel-Forwarded-For": "203.0.113.2, 10.0.0.1"}))
	// Adding k3 evicts oldest key k1 because WithMaxKeys(2) was wired through RateLimitWithLimiterOptions.
	assert.Equal(t, http.StatusOK, serve(t, r, "198.51.100.1:1000", map[string]string{"X-Vercel-Forwarded-For": "203.0.113.3, 10.0.0.1"}))
	// k2 is still present and rate-limited.
	assert.Equal(t, http.StatusTooManyRequests, serve(t, r, "198.51.100.1:1000", map[string]string{"X-Vercel-Forwarded-For": "203.0.113.2, 10.0.0.1"}))
	// Evicted k1 gets a fresh bucket.
	assert.Equal(t, http.StatusOK, serve(t, r, "198.51.100.1:1000", map[string]string{"X-Vercel-Forwarded-For": "203.0.113.1, 10.0.0.1"}))
}
