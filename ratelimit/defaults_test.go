// SPDX-License-Identifier: MIT

package ratelimit_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
}
