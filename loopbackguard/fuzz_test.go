// SPDX-License-Identifier: MIT

package loopbackguard_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/loopbackguard"
)

func FuzzCheckHost(f *testing.F) {
	seeds := []string{
		"",
		"localhost",
		"localhost:8080",
		"127.0.0.1",
		"127.0.0.1:8080",
		"::1",
		"[::1]",
		"[::1]:8080",
		"[::ffff:127.0.0.1]:8080",
		"0.0.0.0:8080",
		"[::]:8080",
		"[2001:db8::1]",
		"evil.example.com:8080",
		"[bad:ipv6",
		":8080",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	g, err := loopbackguard.New(loopbackguard.WithDisableCSRF())
	if err != nil {
		f.Fatalf("New() failed: %v", err)
	}
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	f.Fuzz(func(t *testing.T, host string) {
		_ = loopbackguard.ValidateLoopbackAddr(host)
		_ = loopbackguard.IsLoopbackRemoteAddr(host)

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code == http.StatusOK {
			trimmed := strings.TrimSpace(host)
			if trimmed == "" {
				t.Fatalf("accepted empty Host %q", host)
			}
			// If it parses as a bare IP literal, it must be loopback.
			unbracketed := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
			if ip, parseErr := netip.ParseAddr(unbracketed); parseErr == nil && !ip.Unmap().IsLoopback() {
				t.Fatalf("accepted non-loopback IP Host %q", host)
			}
		}
	})
}

func FuzzValidateOrigin(f *testing.F) {
	f.Add("127.0.0.1:8080", "http://127.0.0.1:8080", "")
	f.Add("[::1]:8080", "http://[::1]:8080", "")
	f.Add("[::1]", "http://[::1]", "")
	f.Add("127.0.0.1:8080", "https://evil.example.com", "")
	f.Add("127.0.0.1:8080", "null", "")
	f.Add("127.0.0.1:8080", "javascript://127.0.0.1:8080", "")
	f.Add("127.0.0.1:8080", "", "http://127.0.0.1:8080/page")
	f.Add("127.0.0.1:8080", "", "https://evil.example.com/attack")

	g, err := loopbackguard.New(
		loopbackguard.WithStrictReferer(true),
		loopbackguard.WithAutoNativeBypass(true),
		loopbackguard.WithCSRFToken("fuzz-csrf-token"),
	)
	if err != nil {
		f.Fatalf("New() failed: %v", err)
	}
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	f.Fuzz(func(t *testing.T, host, origin, referer string) {
		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		req.Host = host
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code == http.StatusOK && strings.EqualFold(strings.TrimSpace(origin), "null") {
			t.Fatalf("accepted null Origin for host=%q", host)
		}
	})
}
