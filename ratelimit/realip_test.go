// SPDX-License-Identifier: MIT

package ratelimit

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestRealIP_DirectUntrustedClients verifies that when a request comes directly from an
// untrusted client (not in trusted proxies), all spoofed headers (X-Forwarded-For, X-Real-IP)
// are strictly ignored and RemoteAddr is returned.
func TestRealIP_DirectUntrustedClients(t *testing.T) {
	trusted := ParseTrustedProxies("10.0.0.0/8", "127.0.0.1/32", "172.16.0.0/12")

	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		xri        string
		trusted    []*net.IPNet
		want       string
	}{
		{
			name:       "untrusted direct client with spoofed XFF (no trusted proxies configured)",
			remoteAddr: "198.51.100.50:4321",
			xff:        "1.1.1.1",
			trusted:    nil,
			want:       "198.51.100.50",
		},
		{
			name:       "untrusted direct client with spoofed XFF (with trusted proxies configured)",
			remoteAddr: "198.51.100.50:4321",
			xff:        "1.1.1.1",
			trusted:    trusted,
			want:       "198.51.100.50",
		},
		{
			name:       "untrusted direct client with spoofed X-Real-IP",
			remoteAddr: "198.51.100.50:4321",
			xri:        "8.8.8.8",
			trusted:    trusted,
			want:       "198.51.100.50",
		},
		{
			name:       "untrusted direct client with both spoofed XFF and X-Real-IP",
			remoteAddr: "203.0.113.99:9999",
			xff:        "10.0.0.1, 192.168.1.1, 1.2.3.4",
			xri:        "9.9.9.9",
			trusted:    trusted,
			want:       "203.0.113.99",
		},
		{
			name:       "untrusted IPv6 direct client with spoofed headers",
			remoteAddr: "[2001:db8:cafe::1]:54321",
			xff:        "127.0.0.1",
			trusted:    trusted,
			want:       "2001:db8:cafe::1",
		},
		{
			name:       "untrusted direct client without port in RemoteAddr",
			remoteAddr: "203.0.113.100",
			xff:        "1.1.1.1",
			trusted:    trusted,
			want:       "203.0.113.100",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/secure", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}
			if tt.xri != "" {
				req.Header.Set("X-Real-IP", tt.xri)
			}

			got := RealIP(req, tt.trusted...)
			if got != tt.want {
				t.Errorf("RealIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRealIP_ProxyChainTraversal verifies RFC 7239 reverse-proxy traversal from right to left,
// correctly stopping at the first untrusted IP in the chain.
func TestRealIP_ProxyChainTraversal(t *testing.T) {
	// Proxies in our infrastructure: 10.0.0.0/8 (internal), 172.16.0.0/12 (ingress/edge)
	trusted := ParseTrustedProxies("10.0.0.0/8", "172.16.0.0/12", "127.0.0.1/32")

	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		want       string
	}{
		{
			name:       "single hop: client -> trusted proxy -> app",
			remoteAddr: "10.0.0.1:8080",
			xff:        "203.0.113.195",
			want:       "203.0.113.195",
		},
		{
			name:       "multi hop: client -> trusted edge -> trusted internal -> app",
			remoteAddr: "10.0.0.1:8080",
			xff:        "203.0.113.195, 172.16.10.5",
			want:       "203.0.113.195",
		},
		{
			name:       "spoofed prepend: attacker pretends to come from 1.1.1.1 through trusted chain",
			remoteAddr: "10.0.0.1:8080",
			// Attacker 203.0.113.195 sent XFF "1.1.1.1, 2.2.2.2" to edge 172.16.10.5
			xff:  "1.1.1.1, 2.2.2.2, 203.0.113.195, 172.16.10.5",
			want: "203.0.113.195", // Traversal stops at 203.0.113.195 because it is untrusted!
		},
		{
			name:       "untrusted intermediate proxy in chain",
			remoteAddr: "10.0.0.1:8080",
			// Attacker proxy 198.51.100.99 forwarded to trusted edge 172.16.10.5 claiming client 1.1.1.1
			xff:  "1.1.1.1, 198.51.100.99, 172.16.10.5",
			want: "198.51.100.99", // Stops at untrusted intermediate
		},
		{
			name:       "whitespace and tabs in XFF entries",
			remoteAddr: "10.0.0.1:8080",
			xff:        "  203.0.113.195 \t, \t 172.16.10.5  ",
			want:       "203.0.113.195",
		},
		{
			name:       "entries with ports stripped",
			remoteAddr: "10.0.0.1:8080",
			xff:        "203.0.113.195:12345, 172.16.10.5:80",
			want:       "203.0.113.195",
		},
		{
			name:       "all proxies in XFF are trusted -> returns leftmost valid IP",
			remoteAddr: "10.0.0.1:8080",
			xff:        "10.0.0.3, 10.0.0.2, 172.16.10.5",
			want:       "10.0.0.3",
		},
		{
			name:       "XFF with invalid IP in chain skips invalid entry safely",
			remoteAddr: "10.0.0.1:8080",
			xff:        "203.0.113.195, not-an-ip, 172.16.10.5",
			want:       "203.0.113.195",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api", nil)
			req.RemoteAddr = tt.remoteAddr
			req.Header.Set("X-Forwarded-For", tt.xff)

			got := RealIP(req, trusted...)
			if got != tt.want {
				t.Errorf("RealIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRealIP_Adversarial_CyclingSpoofedIPs_DirectClient demonstrates that an attacker
// cannot bypass rate limiting by rotating X-Forwarded-For headers when connecting directly.
func TestRealIP_Adversarial_CyclingSpoofedIPs_DirectClient(t *testing.T) {
	// Rate limit: 2 req/min, trusting only internal proxy 10.0.0.1
	mw := New(2, time.Minute, WithTrustedProxies("10.0.0.1/32"))
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	attackerIP := "198.51.100.77"

	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = attackerIP + ":54321"
		// Attacker cycles different spoofed IPs on each request
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("1.1.1.%d", i))
		req.Header.Set("X-Real-IP", fmt.Sprintf("2.2.2.%d", i))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if i <= 2 {
			if rec.Code != http.StatusOK {
				t.Fatalf("request %d: expected 200, got %d", i, rec.Code)
			}
		} else {
			// Requests 3, 4, 5 must be blocked because the rate limiter tracks attackerIP!
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("request %d: expected 429 RATE_LIMITED, got %d (attacker bypassed rate limiter with spoofed IP!)", i, rec.Code)
			}
		}
	}
}

// TestRealIP_Adversarial_CyclingSpoofedIPs_BehindProxy demonstrates that an attacker
// sending requests through a trusted reverse proxy cannot bypass rate limits by prepending spoofed IPs.
func TestRealIP_Adversarial_CyclingSpoofedIPs_BehindProxy(t *testing.T) {
	mw := New(2, time.Minute, WithTrustedProxies("10.0.0.1/32"))
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	proxyAddr := "10.0.0.1:443"
	realAttackerIP := "203.0.113.88"

	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = proxyAddr
		// Trusted proxy appends attacker's IP to XFF:
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("fake-%d.example.com, %s", i, realAttackerIP))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if i <= 2 {
			if rec.Code != http.StatusOK {
				t.Fatalf("request %d: expected 200, got %d", i, rec.Code)
			}
		} else {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("request %d: expected 429, got %d (attacker bypassed rate limiter behind proxy!)", i, rec.Code)
			}
		}
	}
}

// TestRealIP_Adversarial_DuplicateHeaders verifies handling of multiple X-Forwarded-For header lines.
func TestRealIP_Adversarial_DuplicateHeaders(t *testing.T) {
	trusted := ParseTrustedProxies("10.0.0.1/32")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	// Multiple header lines in HTTP request:
	req.Header.Add("X-Forwarded-For", "spoofed.client.1")
	req.Header.Add("X-Forwarded-For", "203.0.113.123")

	got := RealIP(req, trusted...)
	if got != "203.0.113.123" {
		t.Errorf("RealIP(duplicate headers) = %q, want 203.0.113.123", got)
	}
}

// TestRealIP_EdgeCases tests edge cases like nil request, empty strings, and IPv6 formatting.
func TestRealIP_EdgeCases(t *testing.T) {
	if got := RealIP(nil); got != "" {
		t.Errorf("RealIP(nil) = %q, want empty string", got)
	}

	reqEmpty := httptest.NewRequest(http.MethodGet, "/", nil)
	reqEmpty.RemoteAddr = ""
	if got := RealIP(reqEmpty); got != "" {
		t.Errorf("RealIP(empty RemoteAddr) = %q, want empty string", got)
	}

	// IPv6 bracketed RemoteAddr with port
	reqIPv6 := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIPv6.RemoteAddr = "[::1]:8080"
	if got := RealIP(reqIPv6); got != "::1" {
		t.Errorf("RealIP([::1]:8080) = %q, want ::1", got)
	}

	// IPv6 bracketed RemoteAddr without port
	reqIPv6NoPort := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIPv6NoPort.RemoteAddr = "[2001:db8::1]"
	if got := RealIP(reqIPv6NoPort); got != "2001:db8::1" {
		t.Errorf("RealIP([2001:db8::1]) = %q, want 2001:db8::1", got)
	}
}

// TestTrustedProxies_TypeAndHelpers tests the helper types, options, and methods.
func TestTrustedProxies_TypeAndHelpers(t *testing.T) {
	tp := TrustedProxies{"127.0.0.1/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128"}
	nets := tp.IPNets()
	if len(nets) != 5 {
		t.Fatalf("expected 5 IPNets, got %d", len(nets))
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.50")

	// tp.RealIP
	if got := tp.RealIP(req); got != "203.0.113.50" {
		t.Errorf("tp.RealIP() = %q, want 203.0.113.50", got)
	}

	// RealIPWithProxies
	if got := RealIPWithProxies(req, "10.0.0.0/8"); got != "203.0.113.50" {
		t.Errorf("RealIPWithProxies() = %q, want 203.0.113.50", got)
	}

	// WithTrustedIPNets
	mw := New(10, time.Minute, WithTrustedIPNets(nets...))
	if mw == nil {
		t.Fatal("WithTrustedIPNets returned nil middleware")
	}

	// WithDefaultTrustedProxies
	mwDefault := New(10, time.Minute, WithDefaultTrustedProxies())
	if mwDefault == nil {
		t.Fatal("WithDefaultTrustedProxies returned nil middleware")
	}

	// KeyFuncWithTrustedProxies
	kf := KeyFuncWithTrustedProxies("10.0.0.0/8")
	if key := kf(req); key != "203.0.113.50" {
		t.Errorf("KeyFuncWithTrustedProxies key = %q, want 203.0.113.50", key)
	}
}

// TestParseTrustedProxies_Comprehensive tests various valid and invalid CIDR notations.
func TestParseTrustedProxies_Comprehensive(t *testing.T) {
	tests := []struct {
		input string
		valid bool
	}{
		{"127.0.0.1/8", true},
		{"10.0.0.0/8", true},
		{"172.16.0.0/12", true},
		{"192.168.0.0/16", true},
		{"::1/128", true},
		{"192.168.1.1", true},
		{"::1", true},
		{"::ffff:10.0.0.1", true},
		{"", false},
		{"invalid", false},
		{"256.256.256.256", false},
		{"10.0.0.0/33", false},
		{"fe80::1%eth0", false},
	}

	for _, tt := range tests {
		ipNet, err := ParseCIDRorIP(tt.input)
		if tt.valid && (err != nil || ipNet == nil) {
			t.Errorf("ParseCIDRorIP(%q) failed unexpectedly: %v", tt.input, err)
		}
		if !tt.valid && err == nil {
			t.Errorf("ParseCIDRorIP(%q) succeeded unexpectedly", tt.input)
		}
	}

	// Regression: IPv4-mapped IPv6 single IP must produce an IPv4 /32 (10.0.0.1/32),
	// NOT an IPv6 /32 (::/32) that matches ::1 and fails to match 10.0.0.1.
	mappedNet, err := ParseCIDRorIP("::ffff:10.0.0.1")
	if err != nil {
		t.Fatalf("ParseCIDRorIP(::ffff:10.0.0.1) failed: %v", err)
	}
	if mappedNet.String() != "10.0.0.1/32" {
		t.Fatalf("ParseCIDRorIP(::ffff:10.0.0.1) = %q, want 10.0.0.1/32", mappedNet.String())
	}
	if !mappedNet.Contains(net.ParseIP("10.0.0.1")) || !mappedNet.Contains(net.ParseIP("::ffff:10.0.0.1")) {
		t.Fatalf("mappedNet %v must contain 10.0.0.1 and ::ffff:10.0.0.1", mappedNet)
	}
	if mappedNet.Contains(net.ParseIP("::1")) || mappedNet.Contains(net.ParseIP("10.0.0.2")) {
		t.Fatalf("mappedNet %v must NOT contain ::1 or 10.0.0.2", mappedNet)
	}
}

func TestRealIPWithOptions_StrictXFFAndIgnoreXRealIP(t *testing.T) {
	t.Run("ignore_x_real_ip_prevents_spoofed_fallback", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "10.0.0.1:443"
		req.Header.Set("X-Real-IP", "198.51.100.99")

		// Default RealIP accepts X-Real-IP from trusted proxy
		if got := RealIPWithOptions(req, nil, WithTrustedProxies("10.0.0.0/8")); got != "198.51.100.99" {
			t.Fatalf("expected X-Real-IP without opt-out, got %q", got)
		}

		// WithIgnoreXRealIP ignores X-Real-IP and falls back to RemoteAddr
		if got := RealIPWithOptions(req, WithTrustedProxies("10.0.0.0/8"), WithIgnoreXRealIP()); got != "10.0.0.1" {
			t.Fatalf("expected RemoteAddr 10.0.0.1 with WithIgnoreXRealIP, got %q", got)
		}

		// Multiple non-empty X-Real-IP headers (client spoofing + proxy append) fail closed to RemoteAddr
		reqMultiXRI := httptest.NewRequest(http.MethodGet, "/", nil)
		reqMultiXRI.RemoteAddr = "10.0.0.1:443"
		reqMultiXRI.Header.Add("X-Real-IP", "1.2.3.4")
		reqMultiXRI.Header.Add("X-Real-IP", "203.0.113.99")
		if got := RealIPWithOptions(reqMultiXRI, WithTrustedProxies("10.0.0.0/8")); got != "10.0.0.1" {
			t.Fatalf("multiple X-Real-IP headers must fail closed to RemoteAddr, got %q", got)
		}

		// Blank + single valid X-Real-IP resolves cleanly
		reqBlankAndValid := httptest.NewRequest(http.MethodGet, "/", nil)
		reqBlankAndValid.RemoteAddr = "10.0.0.1:443"
		reqBlankAndValid.Header.Add("X-Real-IP", "   ")
		reqBlankAndValid.Header.Add("X-Real-IP", "198.51.100.42")
		if got := RealIPWithOptions(reqBlankAndValid, WithTrustedProxies("10.0.0.0/8")); got != "198.51.100.42" {
			t.Fatalf("single valid X-Real-IP after blank = %q, want 198.51.100.42", got)
		}

		// Invalid single X-Real-IP falls back to RemoteAddr
		reqInvalidXRI := httptest.NewRequest(http.MethodGet, "/", nil)
		reqInvalidXRI.RemoteAddr = "10.0.0.1:443"
		reqInvalidXRI.Header.Set("X-Real-IP", "not-an-ip")
		if got := RealIPWithOptions(reqInvalidXRI, WithTrustedProxies("10.0.0.0/8")); got != "10.0.0.1" {
			t.Fatalf("invalid X-Real-IP must fall back to RemoteAddr, got %q", got)
		}
	})

	t.Run("strict_xff_suffix_stops_fail_closed_at_malformed_hop", func(t *testing.T) {
		opts := []RealIPOption{
			WithTrustedProxies("10.0.0.0/8", "172.16.0.0/12"),
			WithStrictXFFSuffix(),
			WithIgnoreXRealIP(),
		}

		// Attacker injects spoofed IP to the left of malformed entry behind trusted edge
		req1 := httptest.NewRequest(http.MethodGet, "/", nil)
		req1.RemoteAddr = "10.0.0.1:443"
		req1.Header.Set("X-Forwarded-For", "203.0.113.195, not-an-ip, 172.16.10.5")
		if got := RealIPWithOptions(req1, opts...); got != "172.16.10.5" {
			t.Fatalf("strict XFF must stop at malformed hop, got %q want 172.16.10.5", got)
		}

		// Malformed rightmost hop yields RemoteAddr (fail closed)
		req2 := httptest.NewRequest(http.MethodGet, "/", nil)
		req2.RemoteAddr = "10.0.0.1:443"
		req2.Header.Set("X-Forwarded-For", "203.0.113.195, garbage")
		req2.Header.Set("X-Real-IP", "1.2.3.4")
		if got := RealIPWithOptions(req2, opts...); got != "10.0.0.1" {
			t.Fatalf("strict XFF + IgnoreXRealIP must return RemoteAddr, got %q", got)
		}

		// Empty comma-separated element between entries stops fail-closed
		req3 := httptest.NewRequest(http.MethodGet, "/", nil)
		req3.RemoteAddr = "10.0.0.1:443"
		req3.Header.Set("X-Forwarded-For", "203.0.113.195, , 172.16.10.5")
		if got := RealIPWithOptions(req3, opts...); got != "172.16.10.5" {
			t.Fatalf("strict XFF must stop at empty hop, got %q want 172.16.10.5", got)
		}

		// Leading blank X-Forwarded-For header value does not break valid right-side suffix
		req4 := httptest.NewRequest(http.MethodGet, "/", nil)
		req4.RemoteAddr = "10.0.0.1:443"
		req4.Header.Add("X-Forwarded-For", "   ")
		req4.Header.Add("X-Forwarded-For", "203.0.113.55, 172.16.10.5")
		if got := RealIPWithOptions(req4, opts...); got != "203.0.113.55" {
			t.Fatalf("strict XFF valid chain = %q, want 203.0.113.55", got)
		}

		// Trailing blank second X-Forwarded-For header stops traversal fail-closed (just like "ip, ")
		reqTrailingEmpty := httptest.NewRequest(http.MethodGet, "/", nil)
		reqTrailingEmpty.RemoteAddr = "10.0.0.1:443"
		reqTrailingEmpty.Header.Add("X-Forwarded-For", "203.0.113.55, 172.16.10.5")
		reqTrailingEmpty.Header.Add("X-Forwarded-For", "   ")
		reqTrailingEmpty.Header.Set("X-Real-IP", "1.2.3.4")
		if got := RealIPWithOptions(reqTrailingEmpty, WithTrustedProxies("10.0.0.0/8", "172.16.0.0/12"), WithStrictXFFSuffix()); got != "10.0.0.1" {
			t.Fatalf("strict XFF with empty trailing header must fail closed to RemoteAddr, got %q", got)
		}

		// Malformed rightmost XFF hop fails closed to RemoteAddr even without WithIgnoreXRealIP
		reqMalformedWithXRI := httptest.NewRequest(http.MethodGet, "/", nil)
		reqMalformedWithXRI.RemoteAddr = "10.0.0.1:443"
		reqMalformedWithXRI.Header.Set("X-Forwarded-For", "203.0.113.195, garbage")
		reqMalformedWithXRI.Header.Set("X-Real-IP", "1.2.3.4")
		if got := RealIPWithOptions(reqMalformedWithXRI, WithTrustedProxies("10.0.0.0/8"), WithStrictXFFSuffix()); got != "10.0.0.1" {
			t.Fatalf("strict XFF malformed suffix must NOT fall through to X-Real-IP, got %q", got)
		}

		// KeyFuncWithRealIPOptions pre-compiles options
		kf := KeyFuncWithRealIPOptions(nil, WithTrustedProxies("10.0.0.0/8", "172.16.0.0/12"), WithStrictXFFSuffix(), WithIgnoreXRealIP())
		if got := kf(req1); got != "172.16.10.5" {
			t.Fatalf("KeyFuncWithRealIPOptions = %q, want 172.16.10.5", got)
		}
	})
}

func TestExtractIP_CanonicalizationAndEdgeCases(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"ipv4_with_port", "203.0.113.9:443", "203.0.113.9"},
		{"ipv4_plain", "203.0.113.9", "203.0.113.9"},
		{"ipv4_mapped_ipv6_bracketed_with_port", "[::ffff:203.0.113.9]:443", "203.0.113.9"},
		{"ipv4_mapped_ipv6_plain", "::ffff:203.0.113.9", "203.0.113.9"},
		{"ipv4_mapped_ipv6_hex", "[::FFFF:cb00:7109]:8443", "203.0.113.9"},
		{"ipv6_leading_zeros_with_port", "[2001:0db8::0001]:443", "2001:db8::1"},
		{"ipv6_uppercase", "2001:DB8::1", "2001:db8::1"},
		{"ipv6_expanded_zeros", "2001:0db8:0000:0000:0000:0000:0000:0001", "2001:db8::1"},
		{"unix_domain_socket_path", "/var/run/app.sock", "/var/run/app.sock"},
		{"unix_domain_socket_at", "@", "@"},
		{"empty", "", ""},
		{"whitespace_only", "   ", ""},
		{"non_ip_host_port", "localhost:8080", "localhost"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractIP(tt.input); got != tt.want {
				t.Fatalf("ExtractIP(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestRealIPWithOptions_IPv6PrefixMaskAndNormalization(t *testing.T) {
	t.Run("ipv6_prefix_mask_64_and_48_and_128_override_and_invalid", func(t *testing.T) {
		reqA := httptest.NewRequest(http.MethodGet, "/", nil)
		reqA.RemoteAddr = "[2001:0DB8:abcd:0012::0001]:443"
		reqB := httptest.NewRequest(http.MethodGet, "/", nil)
		reqB.RemoteAddr = "[2001:db8:abcd:12::ffff]:5555"
		reqOtherSubnet := httptest.NewRequest(http.MethodGet, "/", nil)
		reqOtherSubnet.RemoteAddr = "[2001:db8:abcd:13::1]:443"

		if got := RealIPWithOptions(reqA, WithIPv6PrefixMask(64)); got != "2001:db8:abcd:12::/64" {
			t.Fatalf("reqA /64 = %q, want 2001:db8:abcd:12::/64", got)
		}
		if got := RealIPWithOptions(reqB, WithIPv6PrefixMask(64)); got != "2001:db8:abcd:12::/64" {
			t.Fatalf("reqB /64 = %q, want 2001:db8:abcd:12::/64", got)
		}
		if got := RealIPWithOptions(reqOtherSubnet, WithIPv6PrefixMask(64)); got != "2001:db8:abcd:13::/64" {
			t.Fatalf("reqOtherSubnet /64 = %q, want 2001:db8:abcd:13::/64", got)
		}
		if got := RealIPWithOptions(reqA, WithIPv6PrefixMask(48)); got != "2001:db8:abcd::/48" {
			t.Fatalf("reqA /48 = %q, want 2001:db8:abcd::/48", got)
		}
		// 128 overrides an earlier mask back to exact canonical host IP.
		if got := RealIPWithOptions(reqA, WithIPv6PrefixMask(64), WithIPv6PrefixMask(128)); got != "2001:db8:abcd:12::1" {
			t.Fatalf("reqA /128 override = %q, want 2001:db8:abcd:12::1", got)
		}
		// Out-of-range mask values are ignored.
		if got := RealIPWithOptions(reqA, WithIPv6PrefixMask(64), WithIPv6PrefixMask(0), WithIPv6PrefixMask(-1), WithIPv6PrefixMask(129)); got != "2001:db8:abcd:12::/64" {
			t.Fatalf("invalid mask values should be ignored, got %q", got)
		}
		if got := RealIPWithOptions(reqA, WithIPv6PrefixMask(0), WithIPv6PrefixMask(129)); got != "2001:db8:abcd:12::1" {
			t.Fatalf("only invalid mask values should keep unmasked canonical IP, got %q", got)
		}
	})

	t.Run("ipv4_mapped_ipv4_unix_socket_and_empty_unaffected_by_ipv6_mask", func(t *testing.T) {
		cases := []struct {
			remote string
			want   string
		}{
			{"203.0.113.9:1234", "203.0.113.9"},
			{"[::ffff:203.0.113.9]:1234", "203.0.113.9"},
			{"/var/run/app.sock", "/var/run/app.sock"},
			{"", ""},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remote
			if got := RealIPWithOptions(req, WithIPv6PrefixMask(64)); got != tc.want {
				t.Fatalf("RealIPWithOptions(%q, /64) = %q, want %q", tc.remote, got, tc.want)
			}
		}
	})

	t.Run("trusted_proxy_checked_before_ipv6_mask_and_mapped_proxy_recognized", func(t *testing.T) {
		// Dual-stack socket reports IPv4 trusted proxy as ::ffff:10.0.0.1.
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "[::ffff:10.0.0.1]:443"
		req.Header.Set("X-Forwarded-For", "2001:0DB8:cafe:0042::99")

		got := RealIPWithOptions(req, WithTrustedProxies("10.0.0.0/8"), WithStrictXFFSuffix(), WithIgnoreXRealIP(), WithIPv6PrefixMask(64))
		if got != "2001:db8:cafe:42::/64" {
			t.Fatalf("trusted mapped proxy + XFF IPv6 /64 = %q, want 2001:db8:cafe:42::/64", got)
		}

		// IPv6 trusted proxy host /128 inside a /64 is verified BEFORE prefix masking.
		reqV6Proxy := httptest.NewRequest(http.MethodGet, "/", nil)
		reqV6Proxy.RemoteAddr = "[2001:db8:ffff::1]:443"
		reqV6Proxy.Header.Set("X-Forwarded-For", "2001:db8:1111:2222::abcd")
		gotV6 := RealIPWithOptions(reqV6Proxy, WithTrustedProxies("2001:db8:ffff::1/128"), WithStrictXFFSuffix(), WithIgnoreXRealIP(), WithIPv6PrefixMask(64))
		if gotV6 != "2001:db8:1111:2222::/64" {
			t.Fatalf("trusted IPv6 proxy + XFF IPv6 /64 = %q, want 2001:db8:1111:2222::/64", gotV6)
		}
	})

	t.Run("middleware_prevents_bucket_splitting_and_ipv6_slash64_rotation", func(t *testing.T) {
		h := New(1, time.Minute, WithIPv6PrefixMask(64))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// IPv4 + IPv4-mapped IPv6 share one bucket.
		for i, addr := range []string{"203.0.113.9:1000", "[::ffff:203.0.113.9]:2000"} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = addr
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			want := http.StatusOK
			if i == 1 {
				want = http.StatusTooManyRequests
			}
			if rec.Code != want {
				t.Fatalf("mapped IPv4 req %d (%s): got %d, want %d", i, addr, rec.Code, want)
			}
		}

		// IPv6 host-bit rotation within /64 shares one bucket.
		for i, addr := range []string{"[2001:db8:abcd:12::1]:1000", "[2001:db8:abcd:12::2]:2000", "[2001:db8:abcd:13::1]:3000"} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = addr
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			want := http.StatusOK
			if i == 1 {
				want = http.StatusTooManyRequests
			}
			if rec.Code != want {
				t.Fatalf("IPv6 /64 req %d (%s): got %d, want %d", i, addr, rec.Code, want)
			}
		}
	})
}

func TestRealIPStrict_AndStrictRealIPOptions(t *testing.T) {
	trusted := ParseTrustedProxies("10.0.0.0/8", "172.16.0.0/12", "127.0.0.1/32")

	if got := RealIPStrict(nil, trusted...); got != "" {
		t.Fatalf("RealIPStrict(nil) = %q, want empty string", got)
	}

	t.Run("fail_closed_behavior_and_x_real_ip_ignored", func(t *testing.T) {
		cases := []struct {
			name       string
			remoteAddr string
			xff        []string
			xri        string
			trusted    []*net.IPNet
			want       string
		}{
			{
				name:       "empty_trusted_returns_canonical_remote_addr",
				remoteAddr: "[::ffff:203.0.113.9]:443",
				xff:        []string{"1.1.1.1"},
				xri:        "2.2.2.2",
				trusted:    nil,
				want:       "203.0.113.9",
			},
			{
				name:       "nil_ipnet_entry_returns_canonical_ipv6_remote_addr",
				remoteAddr: "[2001:0DB8::0001]:443",
				xff:        []string{"1.1.1.1"},
				xri:        "2.2.2.2",
				trusted:    []*net.IPNet{nil},
				want:       "2001:db8::1",
			},
			{
				name:       "untrusted_peer_ignores_all_forwarded_headers",
				remoteAddr: "198.51.100.50:4321",
				xff:        []string{"203.0.113.195"},
				xri:        "8.8.8.8",
				trusted:    trusted,
				want:       "198.51.100.50",
			},
			{
				name:       "trusted_peer_with_only_x_real_ip_ignores_x_real_ip",
				remoteAddr: "10.0.0.1:443",
				xri:        "198.51.100.99",
				trusted:    trusted,
				want:       "10.0.0.1",
			},
			{
				name:       "trusted_peer_valid_xff_chain_returns_first_untrusted_right_to_left",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"1.1.1.1, 203.0.113.195, 172.16.10.5"},
				xri:        "9.9.9.9",
				trusted:    trusted,
				want:       "203.0.113.195",
			},
			{
				name:       "trusted_peer_malformed_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, not-an-ip, 172.16.10.5"},
				xri:        "9.9.9.9",
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "trusted_peer_empty_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, , 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "trusted_peer_malformed_rightmost_hop_fails_closed_to_remote_addr",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, garbage"},
				xri:        "1.2.3.4",
				trusted:    trusted,
				want:       "10.0.0.1",
			},
			{
				name:       "trusted_peer_trailing_blank_xff_header_fails_closed_to_remote_addr",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.55, 172.16.10.5", "   "},
				xri:        "1.2.3.4",
				trusted:    trusted,
				want:       "10.0.0.1",
			},
			{
				name:       "trusted_peer_all_xff_trusted_returns_leftmost_trusted",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"10.0.0.3, 172.16.10.5"},
				trusted:    trusted,
				want:       "10.0.0.3",
			},
			{
				name:       "trusted_peer_canonicalizes_ipv4_mapped_xff",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"::ffff:203.0.113.42, 172.16.10.5"},
				trusted:    trusted,
				want:       "203.0.113.42",
			},
			{
				name:       "empty_remote_addr_returns_empty_string",
				remoteAddr: "",
				xff:        []string{"203.0.113.195"},
				xri:        "8.8.8.8",
				trusted:    trusted,
				want:       "",
			},
			{
				name:       "ipv6_loopback_untrusted_peer_returns_canonical_remote_addr",
				remoteAddr: "[::1]:8080",
				xff:        []string{"203.0.113.195"},
				trusted:    trusted,
				want:       "::1",
			},
			{
				name:       "ipv6_loopback_trusted_peer_resolves_xff",
				remoteAddr: "[::1]:8080",
				xff:        []string{"203.0.113.195"},
				trusted:    ParseTrustedProxies("::1/128"),
				want:       "203.0.113.195",
			},
			{
				name:       "ipv4_mapped_ipv6_trusted_peer_resolves_xff",
				remoteAddr: "[::ffff:10.0.0.1]:8080",
				xff:        []string{"203.0.113.195, 172.16.10.5"},
				trusted:    ParseTrustedProxies("::ffff:10.0.0.1", "172.16.0.0/12"),
				want:       "203.0.113.195",
			},
			{
				name:       "single_header_trailing_comma_fails_closed_to_remote_addr",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195,"},
				xri:        "1.2.3.4",
				trusted:    trusted,
				want:       "10.0.0.1",
			},
			{
				name:       "multi_header_spoofed_left_xff_stops_at_first_untrusted_right_to_left",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"1.1.1.1, 2.2.2.2", "203.0.113.195, 172.16.10.5"},
				trusted:    trusted,
				want:       "203.0.113.195",
			},
			{
				name:       "malformed_port_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, 10.0.0.2:notaport, 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "empty_port_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, 10.0.0.2:, 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "out_of_range_port_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, 10.0.0.2:99999, 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "multi_bracket_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, [[[10.0.0.2]]], 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "bracketed_ipv4_without_port_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, [10.0.0.2], 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "bracketed_ipv4_with_port_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, [10.0.0.2]:8080, 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "zoned_ipv6_hop_stops_fail_closed",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"203.0.113.195, fe80::1%eth0, 172.16.10.5"},
				trusted:    trusted,
				want:       "172.16.10.5",
			},
			{
				name:       "valid_ipv4_and_ipv6_ports_and_bracketed_ipv6_accepted",
				remoteAddr: "10.0.0.1:443",
				xff:        []string{"[2001:0DB8::0001], [::ffff:172.16.10.5]:8080, 10.0.0.2:443"},
				trusted:    trusted,
				want:       "2001:db8::1",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/strict", nil)
				req.RemoteAddr = tc.remoteAddr
				for _, v := range tc.xff {
					req.Header.Add("X-Forwarded-For", v)
				}
				if tc.xri != "" {
					req.Header.Set("X-Real-IP", tc.xri)
				}

				gotStrict := RealIPStrict(req, tc.trusted...)
				if gotStrict != tc.want {
					t.Fatalf("RealIPStrict() = %q, want %q", gotStrict, tc.want)
				}

				gotOpts := RealIPWithOptions(req, StrictRealIPOptions(tc.trusted...)...)
				if gotOpts != tc.want {
					t.Fatalf("RealIPWithOptions(StrictRealIPOptions) = %q, want %q", gotOpts, tc.want)
				}
			})
		}
	})

	t.Run("strict_options_defensive_copy_and_middleware_composition", func(t *testing.T) {
		localTrusted := ParseTrustedProxies("10.0.0.0/8")
		opts := StrictRealIPOptions(localTrusted...)
		// Mutating caller slice must not affect returned StrictRealIPOptions.
		localTrusted[0] = nil

		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		req.RemoteAddr = "10.0.0.1:443"
		req.Header.Set("X-Forwarded-For", "2001:0DB8:abcd:0012::0001")
		req.Header.Set("X-Real-IP", "1.2.3.4")

		kf := KeyFuncWithRealIPOptions(append(opts, WithIPv6PrefixMask(64))...)
		if got := kf(req); got != "2001:db8:abcd:12::/64" {
			t.Fatalf("KeyFuncWithRealIPOptions(StrictRealIPOptions + /64) = %q, want 2001:db8:abcd:12::/64", got)
		}

		// Direct contrast with legacy RealIP on X-Real-IP-only request from trusted proxy.
		reqXRIOnly := httptest.NewRequest(http.MethodGet, "/api", nil)
		reqXRIOnly.RemoteAddr = "10.0.0.1:443"
		reqXRIOnly.Header.Set("X-Real-IP", "198.51.100.77")
		if got := RealIP(reqXRIOnly, trusted...); got != "198.51.100.77" {
			t.Fatalf("legacy RealIP() = %q, want 198.51.100.77", got)
		}
		if got := RealIPStrict(reqXRIOnly, trusted...); got != "10.0.0.1" {
			t.Fatalf("RealIPStrict() = %q, want 10.0.0.1", got)
		}
	})
}

func TestParseCIDRorIP_IPv4MappedIPv6AndZoneRejection(t *testing.T) {
	// "::ffff:10.0.0.1" previously became "::/32" (trusting 4B+ addresses).
	ipNet, err := ParseCIDRorIP("::ffff:10.0.0.1")
	if err != nil {
		t.Fatalf("ParseCIDRorIP(::ffff:10.0.0.1) unexpected err: %v", err)
	}
	if ipNet.String() != "10.0.0.1/32" {
		t.Fatalf("ParseCIDRorIP(::ffff:10.0.0.1) = %q, want 10.0.0.1/32", ipNet.String())
	}
	if !ipNet.Contains(net.ParseIP("10.0.0.1")) || !ipNet.Contains(net.ParseIP("::ffff:10.0.0.1")) {
		t.Fatal("10.0.0.1/32 must match both IPv4 and IPv4-mapped IPv6 forms of 10.0.0.1")
	}
	for _, untrusted := range []string{"10.0.0.2", "::1", "::ffff:203.0.113.5", "203.0.113.5", "0:0:1::1"} {
		if ipNet.Contains(net.ParseIP(untrusted)) {
			t.Fatalf("10.0.0.1/32 must NOT contain %s", untrusted)
		}
	}

	// Zone IDs must be rejected.
	for _, zoned := range []string{"fe80::1%eth0", "::1%lo0"} {
		if got, err := ParseCIDRorIP(zoned); err == nil {
			t.Fatalf("ParseCIDRorIP(%q) = %v, want parse error", zoned, got)
		}
	}

	// End-to-end: WithTrustedProxies("::ffff:10.0.0.1") must not trust arbitrary peers.
	reqUntrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	reqUntrusted.RemoteAddr = "[::1]:1234"
	reqUntrusted.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := RealIPWithOptions(reqUntrusted, WithTrustedProxies("::ffff:10.0.0.1")); got != "::1" {
		t.Fatalf("untrusted ::1 must not be trusted by ::ffff:10.0.0.1 proxy rule, got %q", got)
	}

	reqTrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	reqTrusted.RemoteAddr = "[::ffff:10.0.0.1]:443"
	reqTrusted.Header.Set("X-Forwarded-For", "203.0.113.77")
	if got := RealIPWithOptions(reqTrusted, WithTrustedProxies("::ffff:10.0.0.1")); got != "203.0.113.77" {
		t.Fatalf("trusted ::ffff:10.0.0.1 proxy = %q, want 203.0.113.77", got)
	}
}

func TestRealIPWithOptions_TrustedPlatformHeader(t *testing.T) {
	t.Run("requires_trusted_proxy_and_ignores_spoofed_untrusted_peer", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.9:443"
		req.Header.Set("CF-Connecting-IP", "198.51.100.1")

		// No trusted proxies -> ignored.
		if got := RealIPWithOptions(req, WithTrustedPlatformHeader("CF-Connecting-IP")); got != "203.0.113.9" {
			t.Fatalf("without trusted proxies = %q, want 203.0.113.9", got)
		}
		// Untrusted peer -> ignored.
		if got := RealIPWithOptions(req, WithTrustedProxies("10.0.0.0/8"), WithTrustedPlatformHeader("CF-Connecting-IP")); got != "203.0.113.9" {
			t.Fatalf("untrusted peer = %q, want 203.0.113.9", got)
		}
	})

	t.Run("trusted_peer_honours_platform_header_and_fails_closed", func(t *testing.T) {
		opts := []RealIPOption{
			WithTrustedProxies("10.0.0.0/8"),
			WithTrustedPlatformHeader("x-vercel-forwarded-for"),
			WithIPv6PrefixMask(64),
		}

		// Valid platform header wins over spoofed XFF and X-Real-IP.
		reqValid := httptest.NewRequest(http.MethodGet, "/", nil)
		reqValid.RemoteAddr = "10.0.0.5:443"
		reqValid.Header.Set("X-Vercel-Forwarded-For", "2001:0DB8:abcd:12::99")
		reqValid.Header.Set("X-Forwarded-For", "1.1.1.1")
		reqValid.Header.Set("X-Real-IP", "2.2.2.2")
		if got := RealIPWithOptions(reqValid, opts...); got != "2001:db8:abcd:12::/64" {
			t.Fatalf("valid platform header = %q, want 2001:db8:abcd:12::/64", got)
		}

		// Missing platform header fails closed to RemoteAddr (no fallback to spoofed XFF/X-Real-IP).
		reqMissing := httptest.NewRequest(http.MethodGet, "/", nil)
		reqMissing.RemoteAddr = "10.0.0.5:443"
		reqMissing.Header.Set("X-Forwarded-For", "1.1.1.1")
		reqMissing.Header.Set("X-Real-IP", "2.2.2.2")
		if got := RealIPWithOptions(reqMissing, opts...); got != "10.0.0.5" {
			t.Fatalf("missing platform header = %q, want 10.0.0.5", got)
		}

		// Duplicate or malformed platform header fails closed to RemoteAddr.
		reqDup := httptest.NewRequest(http.MethodGet, "/", nil)
		reqDup.RemoteAddr = "10.0.0.5:443"
		reqDup.Header.Add("X-Vercel-Forwarded-For", "198.51.100.1")
		reqDup.Header.Add("X-Vercel-Forwarded-For", "198.51.100.2")
		if got := RealIPWithOptions(reqDup, opts...); got != "10.0.0.5" {
			t.Fatalf("duplicate platform header = %q, want 10.0.0.5", got)
		}

		reqComma := httptest.NewRequest(http.MethodGet, "/", nil)
		reqComma.RemoteAddr = "10.0.0.5:443"
		reqComma.Header.Set("X-Vercel-Forwarded-For", "198.51.100.1, 198.51.100.2")
		if got := RealIPWithOptions(reqComma, opts...); got != "10.0.0.5" {
			t.Fatalf("comma-list platform header = %q, want 10.0.0.5", got)
		}

		// Bracketed IPv6 and host:port forms succeed cleanly; malformed brackets,
		// invalid ports, and IPv6 zone IDs fail closed to RemoteAddr.
		for _, tc := range []struct {
			raw  string
			want string
		}{
			{"[2001:db8:abcd:12::77]", "2001:db8:abcd:12::/64"},
			{"198.51.100.44:54321", "198.51.100.44"},
			{"::ffff:198.51.100.44", "198.51.100.44"},
			{"[[198.51.100.44]]", "10.0.0.5"},
			{"[198.51.100.44]", "10.0.0.5"},
			{"198.51.100.44:notaport", "10.0.0.5"},
			{"[fe80::1%eth0]", "10.0.0.5"},
			{"fe80::1%eth0", "10.0.0.5"},
		} {
			reqCase := httptest.NewRequest(http.MethodGet, "/", nil)
			reqCase.RemoteAddr = "10.0.0.5:443"
			reqCase.Header.Set("X-Vercel-Forwarded-For", tc.raw)
			if got := RealIPWithOptions(reqCase, opts...); got != tc.want {
				t.Fatalf("platform header %q = %q, want %q", tc.raw, got, tc.want)
			}
		}
	})

	t.Run("blank_or_invalid_header_names_fail_closed_to_remote_addr", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "10.0.0.5:443"
		req.Header.Set("X-Forwarded-For", "198.51.100.42")
		req.Header.Set("X-Real-IP", "198.51.100.43")

		for _, bad := range []string{"", "   ", "Bad Header", "X-Bad\r\n"} {
			got := RealIPWithOptions(req, WithTrustedProxies("10.0.0.0/8"), WithTrustedPlatformHeader(bad))
			if got != "10.0.0.5" {
				t.Fatalf("invalid platform header %q must fail closed to RemoteAddr; got %q, want 10.0.0.5", bad, got)
			}
		}
	})
}

func TestRealIPWithOptions_ServerlessPlatformHeader(t *testing.T) {
	t.Run("resolves_without_trusted_proxies_and_extracts_leftmost_ip", func(t *testing.T) {
		opts := []RealIPOption{
			WithServerlessPlatformHeader("x-vercel-forwarded-for"),
			WithIPv6PrefixMask(64),
		}

		// Single IPv4 and IPv6 + comma-separated list (leftmost wins).
		for _, tc := range []struct {
			name   string
			values []string
			want   string
		}{
			{"single_ipv4", []string{"203.0.113.5"}, "203.0.113.5"},
			{"comma_separated_leftmost", []string{"203.0.113.5, 198.51.100.2, 10.0.0.1"}, "203.0.113.5"},
			{"comma_separated_ipv6_masked", []string{"2001:0DB8:abcd:0012::99, 10.0.0.1"}, "2001:db8:abcd:12::/64"},
			{"ipv4_mapped_ipv6", []string{"::ffff:203.0.113.7, 10.0.0.1"}, "203.0.113.7"},
			{"ipv4_with_port", []string{"203.0.113.8:54321, 10.0.0.1"}, "203.0.113.8"},
			{"blank_then_valid_header", []string{"   ", "203.0.113.9, 10.0.0.1"}, "203.0.113.9"},
			{"missing_header_fails_closed", nil, "198.51.100.99"},
			{"empty_header_fails_closed", []string{"   "}, "198.51.100.99"},
			{"malformed_leftmost_fails_closed", []string{"garbage, 203.0.113.5"}, "198.51.100.99"},
			{"malformed_trailing_hop_fails_closed", []string{"203.0.113.5, garbage"}, "198.51.100.99"},
			{"trailing_comma_empty_hop_fails_closed", []string{"203.0.113.5, "}, "198.51.100.99"},
			{"zoned_ipv6_trailing_hop_fails_closed", []string{"203.0.113.5, fe80::1%eth0"}, "198.51.100.99"},
			{"leading_comma_fails_closed", []string{", 203.0.113.5"}, "198.51.100.99"},
			{"duplicate_header_lines_fail_closed", []string{"203.0.113.5", "203.0.113.6"}, "198.51.100.99"},
			{"zoned_ipv6_fails_closed", []string{"fe80::1%eth0, 10.0.0.1"}, "198.51.100.99"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api", nil)
				req.RemoteAddr = "198.51.100.99:443"
				req.Header.Set("X-Forwarded-For", "1.1.1.1")
				req.Header.Set("X-Real-IP", "2.2.2.2")
				for _, v := range tc.values {
					req.Header.Add("X-Vercel-Forwarded-For", v)
				}
				if got := RealIPWithOptions(req, opts...); got != tc.want {
					t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
				}
			})
		}
	})

	t.Run("blank_or_invalid_header_name_fails_closed_to_remote_addr", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		req.RemoteAddr = "198.51.100.99:443"
		req.Header.Set("X-Forwarded-For", "203.0.113.5")
		req.Header.Set("X-Real-IP", "203.0.113.6")

		for _, bad := range []string{"", "   ", "Bad Header", "X-Bad\r\n"} {
			if got := RealIPWithOptions(req, WithServerlessPlatformHeader(bad)); got != "198.51.100.99" {
				t.Fatalf("bad serverless header %q = %q, want 198.51.100.99", bad, got)
			}
			// Even when trusted proxies are configured, blank/invalid serverless header fails closed (never falls back to XFF).
			reqTrusted := httptest.NewRequest(http.MethodGet, "/api", nil)
			reqTrusted.RemoteAddr = "10.0.0.5:443"
			reqTrusted.Header.Set("X-Forwarded-For", "203.0.113.5")
			if got := RealIPWithOptions(reqTrusted, WithTrustedProxies("10.0.0.0/8"), WithServerlessPlatformHeader(bad)); got != "10.0.0.5" {
				t.Fatalf("bad serverless header %q with trusted proxy = %q, want 10.0.0.5", bad, got)
			}
		}
	})

	t.Run("honours_trusted_proxies_when_also_configured", func(t *testing.T) {
		opts := []RealIPOption{
			WithTrustedProxies("10.0.0.0/8"),
			WithServerlessPlatformHeader("X-Vercel-Forwarded-For"),
		}
		// Untrusted peer cannot spoof when trusted proxies are configured.
		reqUntrusted := httptest.NewRequest(http.MethodGet, "/api", nil)
		reqUntrusted.RemoteAddr = "198.51.100.50:443"
		reqUntrusted.Header.Set("X-Vercel-Forwarded-For", "203.0.113.10, 10.0.0.1")
		if got := RealIPWithOptions(reqUntrusted, opts...); got != "198.51.100.50" {
			t.Fatalf("untrusted peer = %q, want 198.51.100.50", got)
		}

		// Trusted peer resolves leftmost IP from serverless header.
		reqTrusted := httptest.NewRequest(http.MethodGet, "/api", nil)
		reqTrusted.RemoteAddr = "10.0.0.2:443"
		reqTrusted.Header.Set("X-Vercel-Forwarded-For", "203.0.113.10, 10.0.0.1")
		if got := RealIPWithOptions(reqTrusted, opts...); got != "203.0.113.10" {
			t.Fatalf("trusted peer = %q, want 203.0.113.10", got)
		}

		// Last platform-header option wins: WithTrustedPlatformHeader overrides earlier WithServerlessPlatformHeader.
		reqOverride := httptest.NewRequest(http.MethodGet, "/api", nil)
		reqOverride.RemoteAddr = "10.0.0.2:443"
		reqOverride.Header.Set("X-Vercel-Forwarded-For", "203.0.113.10, 10.0.0.1")
		reqOverride.Header.Set("CF-Connecting-IP", "198.51.100.77")
		if got := RealIPWithOptions(
			reqOverride,
			WithTrustedProxies("10.0.0.0/8"),
			WithServerlessPlatformHeader("X-Vercel-Forwarded-For"),
			WithTrustedPlatformHeader("CF-Connecting-IP"),
		); got != "198.51.100.77" {
			t.Fatalf("trusted platform header override = %q, want 198.51.100.77", got)
		}
	})
}

func TestRealIPWithOptions_StrictAndTrustedPlatformHeaderCombined(t *testing.T) {
	trusted := ParseTrustedProxies("10.0.0.0/8", "172.16.0.0/12")
	strictWithPlatform := append(
		StrictRealIPOptions(trusted...),
		WithTrustedPlatformHeader("CF-Connecting-IP"),
		WithIPv6PrefixMask(64),
	)

	t.Run("platform_header_takes_precedence_over_spoofed_xff_and_x_real_ip", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/edge", nil)
		req.RemoteAddr = "10.0.0.7:443"
		req.Header.Set("CF-Connecting-IP", "2001:0DB8:abcd:0012::0099")
		req.Header.Set("X-Forwarded-For", "198.51.100.1, 172.16.10.5")
		req.Header.Set("X-Real-IP", "198.51.100.2")

		if got := RealIPWithOptions(req, strictWithPlatform...); got != "2001:db8:abcd:12::/64" {
			t.Fatalf("strict+platform header = %q, want 2001:db8:abcd:12::/64", got)
		}
		// RealIPStrict (without platform header) still traverses XFF fail-closed and ignores X-Real-IP.
		if got := RealIPStrict(req, trusted...); got != "198.51.100.1" {
			t.Fatalf("RealIPStrict() = %q, want 198.51.100.1", got)
		}
	})

	t.Run("missing_or_malformed_platform_header_fails_closed_even_with_valid_xff", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			values []string
		}{
			{name: "missing", values: nil},
			{name: "malformed", values: []string{"not-an-ip"}},
			{name: "duplicate", values: []string{"198.51.100.1", "198.51.100.2"}},
			{name: "zoned_ipv6", values: []string{"fe80::1%eth0"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/edge", nil)
				req.RemoteAddr = "10.0.0.7:443"
				for _, v := range tc.values {
					req.Header.Add("CF-Connecting-IP", v)
				}
				req.Header.Set("X-Forwarded-For", "203.0.113.50, 172.16.10.5")
				req.Header.Set("X-Real-IP", "203.0.113.60")

				if got := RealIPWithOptions(req, strictWithPlatform...); got != "10.0.0.7" {
					t.Fatalf("%s: got %q, want 10.0.0.7", tc.name, got)
				}
			})
		}
	})

	t.Run("untrusted_peer_ignores_platform_header_and_xff", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/edge", nil)
		req.RemoteAddr = "203.0.113.99:5000"
		req.Header.Set("CF-Connecting-IP", "198.51.100.1")
		req.Header.Set("X-Forwarded-For", "198.51.100.2")

		if got := RealIPWithOptions(req, strictWithPlatform...); got != "203.0.113.99" {
			t.Fatalf("untrusted peer = %q, want 203.0.113.99", got)
		}
	})

	t.Run("invalid_platform_header_name_fails_closed_without_xff_fallback", func(t *testing.T) {
		failClosedOpts := append(StrictRealIPOptions(trusted...), WithTrustedPlatformHeader("Bad Header"))

		reqXRIOnly := httptest.NewRequest(http.MethodGet, "/edge", nil)
		reqXRIOnly.RemoteAddr = "10.0.0.7:443"
		reqXRIOnly.Header.Set("X-Real-IP", "198.51.100.77")
		if got := RealIPWithOptions(reqXRIOnly, failClosedOpts...); got != "10.0.0.7" {
			t.Fatalf("X-Real-IP must remain ignored: got %q, want 10.0.0.7", got)
		}

		reqWithXFF := httptest.NewRequest(http.MethodGet, "/edge", nil)
		reqWithXFF.RemoteAddr = "10.0.0.7:443"
		reqWithXFF.Header.Set("X-Forwarded-For", "203.0.113.10, 172.16.10.5")
		if got := RealIPWithOptions(reqWithXFF, failClosedOpts...); got != "10.0.0.7" {
			t.Fatalf("invalid platform header must fail closed to RemoteAddr instead of XFF: got %q, want 10.0.0.7", got)
		}
	})

	t.Run("middleware_composition_enforces_strict_platform_header_bucket", func(t *testing.T) {
		h := New(1, time.Minute, strictWithPlatform...)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Two requests from the same /64 in CF-Connecting-IP with rotating XFF share one bucket.
		for i, xff := range []string{"198.51.100.1", "198.51.100.2"} {
			req := httptest.NewRequest(http.MethodGet, "/edge", nil)
			req.RemoteAddr = "10.0.0.7:443"
			req.Header.Set("CF-Connecting-IP", "2001:db8:abcd:12::1")
			req.Header.Set("X-Forwarded-For", xff)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			want := http.StatusOK
			if i == 1 {
				want = http.StatusTooManyRequests
			}
			if rec.Code != want {
				t.Fatalf("req %d: status = %d, want %d", i, rec.Code, want)
			}
		}
	})
}
