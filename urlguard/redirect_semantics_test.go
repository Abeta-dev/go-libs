// SPDX-License-Identifier: MIT

package urlguard_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/abeta-dev/go-libs/urlguard"
)

// redirectChainServer serves /hop/<i> as a 302 to /hop/<i+1> until i == total,
// where it answers 200. Requesting /hop/0 therefore performs exactly `total` redirects.
func redirectChainServer(t *testing.T, total int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/hop/", func(w http.ResponseWriter, r *http.Request) {
		i, err := strconv.Atoi(r.URL.Path[len("/hop/"):])
		if err != nil {
			http.Error(w, "bad hop", http.StatusBadRequest)
			return
		}
		if i >= total {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/hop/"+strconv.Itoa(i+1), http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestSafeCheckRedirect_MaxRedirectsSemantics pins the v0.13.0 off-by-one fix:
// WithMaxRedirects(N) allows exactly N redirect hops and blocks hop N+1.
// A request that follows N redirects succeeds; N+1 redirects fail with ErrTooManyRedirects.
func TestSafeCheckRedirect_MaxRedirectsSemantics(t *testing.T) {
	t.Parallel()

	for _, maxRedirects := range []int{0, 1, 2, 3, 4, 10} {
		for _, hops := range []int{0, 1, 2, 3, 4, 5, 10, 11} {
			t.Run(fmt.Sprintf("max_%d_hops_%d", maxRedirects, hops), func(t *testing.T) {
				t.Parallel()
				srv := redirectChainServer(t, hops)
				client := srv.Client()
				client.CheckRedirect = urlguard.SafeCheckRedirect(
					urlguard.WithAllowHTTP(),
					urlguard.WithAllowPrivateIPs(),
					urlguard.WithMaxRedirects(maxRedirects),
				)
				resp, err := client.Get(srv.URL + "/hop/0") //nolint:noctx // deterministic local fixture
				if resp != nil {
					_ = resp.Body.Close()
				}
				if hops <= maxRedirects {
					if err != nil {
						t.Fatalf("max=%d hops=%d: expected success (N hops allowed), got %v", maxRedirects, hops, err)
					}
					return
				}
				if !errors.Is(err, urlguard.ErrTooManyRedirects) {
					t.Fatalf("max=%d hops=%d: expected ErrTooManyRedirects (hop N+1 blocked), got %v", maxRedirects, hops, err)
				}
			})
		}
	}
}

// TestSafeCheckRedirect_DefaultAllowsTenHops pins DefaultMaxRedirects semantics.
func TestSafeCheckRedirect_DefaultAllowsTenHops(t *testing.T) {
	t.Parallel()
	if urlguard.DefaultMaxRedirects != 10 {
		t.Fatalf("DefaultMaxRedirects changed to %d; update the migration notes", urlguard.DefaultMaxRedirects)
	}
	for hops, wantErr := range map[int]bool{10: false, 11: true} {
		srv := redirectChainServer(t, hops)
		client := srv.Client()
		client.CheckRedirect = urlguard.SafeCheckRedirect(urlguard.WithAllowHTTP(), urlguard.WithAllowPrivateIPs())
		resp, err := client.Get(srv.URL + "/hop/0") //nolint:noctx // deterministic local fixture
		if resp != nil {
			_ = resp.Body.Close()
		}
		if got := errors.Is(err, urlguard.ErrTooManyRedirects); got != wantErr {
			t.Fatalf("default limit hops=%d: ErrTooManyRedirects=%v want %v (err=%v)", hops, got, wantErr, err)
		}
	}
}

// ExampleSafeCheckRedirect_hopSemantics documents that WithMaxRedirects(N) permits
// N redirect hops and rejects the (N+1)th.
func ExampleSafeCheckRedirect_hopSemantics() {
	check := urlguard.SafeCheckRedirect(urlguard.WithMaxRedirects(3))
	start, _ := http.NewRequest(http.MethodGet, "https://93.184.216.34/start", nil)
	via := make([]*http.Request, 1, 5) // via holds every request already issued, so len(via) == redirect hop number
	via[0] = start
	for hop := 1; hop <= 4; hop++ {
		next, _ := http.NewRequest(http.MethodGet, "https://93.184.216.34/next", nil)
		err := check(next, via)
		fmt.Printf("hop %d allowed=%v\n", hop, !errors.Is(err, urlguard.ErrTooManyRedirects))
		via = append(via, next)
	}
	// Output:
	// hop 1 allowed=true
	// hop 2 allowed=true
	// hop 3 allowed=true
	// hop 4 allowed=false
}
