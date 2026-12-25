// SPDX-License-Identifier: MIT

package ratelimit_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/ratelimit"
)

func countAllowed(h http.Handler, n int, addr func(i int) string) int {
	allowed := 0
	for i := 0; i < n; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = addr(i)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			allowed++
		}
	}
	return allowed
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

// Regression for review finding 13: rotating host bits inside one IPv6 /64
// must not give each address its own login budget.
func TestNewAuth_MasksIPv6To64ByDefault(t *testing.T) {
	sameSubnet := func(i int) string { return fmt.Sprintf("[2001:db8:abcd:12::%x]:4000", i+1) }

	h := ratelimit.NewAuth()(okHandler())
	if got := countAllowed(h, 200, sameSubnet); got != 10 {
		t.Fatalf("expected the /64 to share 10 attempts, got %d allowed", got)
	}

	exact := ratelimit.NewAuth(ratelimit.WithIPv6PrefixMask(128))(okHandler())
	if got := countAllowed(exact, 20, sameSubnet); got != 20 {
		t.Fatalf("WithIPv6PrefixMask(128) should key exact addresses, got %d allowed", got)
	}

	v4 := ratelimit.NewAuth()(okHandler())
	if got := countAllowed(v4, 20, func(i int) string { return fmt.Sprintf("192.0.2.%d:4000", i+1) }); got != 20 {
		t.Fatalf("IPv4 clients must stay keyed per address, got %d allowed", got)
	}
}

// Regression for review finding 13: middleware limiters are bounded by
// default, and an explicit WithMaxKeys is still applied to custom limiters.
func TestNew_BoundsKeysByDefault(t *testing.T) {
	h := ratelimit.New(1, time.Hour)(okHandler())
	// Exhaust the first client's budget, then flood DefaultMaxKeys new clients.
	first := func(int) string { return "198.51.100.1:1" }
	if got := countAllowed(h, 2, first); got != 1 {
		t.Fatalf("expected 1 allowed, got %d", got)
	}
	countAllowed(h, ratelimit.DefaultMaxKeys, func(i int) string {
		return fmt.Sprintf("10.%d.%d.%d:1", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
	})
	if got := countAllowed(h, 1, first); got != 1 {
		t.Fatal("the oldest key should have been evicted once DefaultMaxKeys was exceeded")
	}

	custom := ratelimit.NewTokenBucket(1, time.Hour, ratelimit.WithMaxKeys(2))
	ch := ratelimit.NewWithLimiterOptions(custom)(okHandler())
	countAllowed(ch, 3, func(i int) string { return fmt.Sprintf("192.0.2.%d:1", i+1) })
	if got := countAllowed(ch, 1, func(int) string { return "192.0.2.1:1" }); got != 1 {
		t.Fatal("custom limiter's own WithMaxKeys(2) must be kept when the middleware is not given one")
	}

	// Explicit WithMaxKeys on NewWithLimiterOptions overrides the limiter's cap.
	override := ratelimit.NewTokenBucket(1, time.Hour, ratelimit.WithMaxKeys(10))
	oh := ratelimit.NewWithLimiterOptions(override, ratelimit.WithMaxKeys(2))(okHandler())
	countAllowed(oh, 3, func(i int) string { return fmt.Sprintf("192.0.2.%d:1", i+1) })
	if got := countAllowed(oh, 1, func(int) string { return "192.0.2.1:1" }); got != 1 {
		t.Fatal("explicit middleware WithMaxKeys(2) must override custom limiter cap")
	}
}

func TestDefaultIPv6Mask_IPv4MappedZonedAndHeaderParity(t *testing.T) {
	// IPv4-mapped IPv6 clients must be unmapped BEFORE /64 masking so distinct
	// IPv4 clients never collide in ::ffff:0:0/64, while IPv4 and its mapped
	// IPv6 representation share one bucket.
	h := ratelimit.New(1, time.Hour)(okHandler())
	if got := countAllowed(h, 2, func(i int) string {
		return []string{"[::ffff:192.0.2.1]:4000", "[::ffff:198.51.100.2]:4000"}[i]
	}); got != 2 {
		t.Fatalf("distinct IPv4-mapped IPv6 clients must not collide under default /64 mask, got %d allowed", got)
	}
	if got := countAllowed(h, 1, func(int) string { return "192.0.2.1:5000" }); got != 0 {
		t.Fatalf("192.0.2.1 must share bucket with ::ffff:192.0.2.1, got %d allowed", got)
	}

	// Rotating IPv6 zone identifiers must not bypass the default /64 bucket.
	zoned := ratelimit.New(1, time.Hour)(okHandler())
	if got := countAllowed(zoned, 3, func(i int) string {
		return fmt.Sprintf("[2001:db8:abcd:12::%x%%zone%d]:4000", i+1, i+1)
	}); got != 1 {
		t.Fatalf("zoned IPv6 rotation within /64 must share 1 bucket, got %d allowed", got)
	}
	if got := countAllowed(zoned, 2, func(i int) string {
		return fmt.Sprintf("[fe80::%x%%eth%d]:4000", i+1, i+1)
	}); got != 1 {
		t.Fatalf("link-local zoned IPv6 rotation within /64 must share 1 bucket, got %d allowed", got)
	}

	// DefaultKeyFunc matches middleware default /64 masking and IPv4-mapped unmapping.
	for _, tc := range []struct {
		remote string
		want   string
	}{
		{"[2001:db8:abcd:12::beef]:443", "2001:db8:abcd:12::/64"},
		{"[fe80::1%eth0]:443", "fe80::/64"},
		{"[::ffff:192.0.2.1]:443", "192.0.2.1"},
		{"192.0.2.1:443", "192.0.2.1"},
		{"[2001:db8:abcd:12::1]", "2001:db8:abcd:12::/64"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tc.remote
		if got := ratelimit.DefaultKeyFunc(req); got != tc.want {
			t.Fatalf("DefaultKeyFunc(%q) = %q, want %q", tc.remote, got, tc.want)
		}
	}

	// Default /64 masking applies equally behind trusted proxies (XFF) and
	// serverless platform headers.
	xffHandler := ratelimit.New(1, time.Hour, ratelimit.WithTrustedProxies("10.0.0.0/8"))(okHandler())
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "10.0.0.5:443"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("2001:db8:abcd:99::%x", i+1))
		rec := httptest.NewRecorder()
		xffHandler.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 1 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("XFF IPv6 /64 req %d: status=%d want=%d", i, rec.Code, want)
		}
	}

	serverlessHandler := ratelimit.NewWithLimiterOptions(
		ratelimit.NewSlidingWindow(1, time.Hour),
		ratelimit.WithServerlessPlatformHeader("X-Vercel-Forwarded-For"),
	)(okHandler())
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "198.51.100.50:443"
		req.Header.Set("X-Vercel-Forwarded-For", fmt.Sprintf("2001:db8:abcd:77::%x, 10.0.0.1", i+1))
		rec := httptest.NewRecorder()
		serverlessHandler.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 1 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("serverless IPv6 /64 req %d: status=%d want=%d", i, rec.Code, want)
		}
	}
}

func TestInMemoryLimiters_BoundKeysByDefaultAndConcurrentSetMaxKeys(t *testing.T) {
	// Direct NewTokenBucket and NewSlidingWindow limiters (and NewWithLimiter)
	// default to DefaultMaxKeys without requiring WithMaxKeys.
	for _, tc := range []struct {
		name    string
		limiter ratelimit.Limiter
	}{
		{"token_bucket", ratelimit.NewTokenBucket(1, time.Hour)},
		{"sliding_window", ratelimit.NewSlidingWindow(1, time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.limiter.Allow("victim") {
				t.Fatal("expected initial key allowed")
			}
			if tc.limiter.Allow("victim") {
				t.Fatal("expected initial key rate-limited")
			}
			for i := 0; i < ratelimit.DefaultMaxKeys; i++ {
				tc.limiter.Allow(fmt.Sprintf("flood-%d", i))
			}
			if !tc.limiter.Allow("victim") {
				t.Fatalf("%s: expected oldest key evicted once DefaultMaxKeys was exceeded", tc.name)
			}
		})
	}

	// Concurrent SetMaxKeys + AllowRemaining + Remaining + Reset must be -race clean.
	tb := ratelimit.NewTokenBucket(5, time.Minute)
	sw := ratelimit.NewSlidingWindow(5, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("tb-%d", id%4)
			for j := 0; j < 50; j++ {
				if j%10 == 0 {
					tb.SetMaxKeys(4 + (j % 3))
				}
				_, _, _ = tb.AllowRemaining(key)
				_ = tb.Remaining(key)
				if j%15 == 0 {
					tb.Reset(key)
				}
			}
		}(i)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("sw-%d", id%4)
			for j := 0; j < 50; j++ {
				if j%10 == 0 {
					sw.SetMaxKeys(4 + (j % 3))
				}
				_, _, _ = sw.AllowRemaining(key)
				_ = sw.Remaining(key)
				if j%15 == 0 {
					sw.Reset(key)
				}
			}
		}(i)
	}
	wg.Wait()
}
