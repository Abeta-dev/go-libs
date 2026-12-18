// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/ratelimit"
)

func serve(t *testing.T, h http.Handler, remote string, headers map[string]string) int {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	h.ServeHTTP(w, req)
	return w.Code
}

// UP-09: the default key ignores client-controlled forwarding headers, so an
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
