// SPDX-License-Identifier: MIT

package urlguard_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/urlguard"
)

type stubResolver struct {
	ips []netip.Addr
	err error
}

func (s stubResolver) LookupNetIP(_ context.Context, _, _ string) ([]netip.Addr, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.ips, nil
}

func TestIsBlockedIP(t *testing.T) {
	t.Parallel()

	if !urlguard.IsBlockedIP(netip.Addr{}) {
		t.Fatal("invalid Addr must fail closed as blocked")
	}

	blocked := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.1.1",
		"169.254.169.254",
		"fe80::1",
		"224.0.0.1",
		"239.0.0.1",
		"ff01::1",
		"ff02::1",
		"ff05::1",
		"0.0.0.0",
		"0.1.2.3",
		"::",
		"100.64.0.1",
		"100.127.255.254",
		"192.0.0.1",
		"192.0.2.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"240.0.0.1",
		"255.255.255.255",
		"192.88.99.1",
		"::127.0.0.1",
		"::169.254.169.254",
		"::ffff:0:127.0.0.1",
		"100::1",
		"2001::1",
		"2001:2::1",
		"2001:10::1",
		"2001:20::1",
		"2001:db8::1",
		"2002::1",
		"64:ff9b::1",
		"64:ff9b:1::1",
		"fc00::1",
		"fd00:ec2::254",
		"fec0::1",
		"64:ff9b::1%eth0",
		"2001:db8::1%eth0",
		"2606:4700:4700::1111%eth0",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:10.0.0.1",
	}
	for _, raw := range blocked {
		ip := netip.MustParseAddr(raw)
		if !urlguard.IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%s) = false, want true", raw)
		}
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"93.184.216.34",
		"2606:4700:4700::1111",
		"::ffff:8.8.8.8",
	}
	for _, raw := range allowed {
		ip := netip.MustParseAddr(raw)
		if urlguard.IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%s) = true, want false", raw)
		}
	}
}

func TestValidateAndClean(t *testing.T) {
	t.Parallel()

	t.Run("canonical_valid_urls", func(t *testing.T) {
		u, err := urlguard.Validate("  HTTPS://API.Example.COM/v1/items?a=1 ", nil, urlguard.WithMaxLength(0))
		if err != nil {
			t.Fatalf("Validate failed: %v", err)
		}
		if u.String() != "https://api.example.com/v1/items?a=1" {
			t.Fatalf("unexpected canonical URL: %q", u.String())
		}

		if got := urlguard.Clean("https://[2606:4700:4700::1111]/ok"); got != "https://[2606:4700:4700::1111]/ok" {
			t.Fatalf("unexpected IPv6 clean URL: %q", got)
		}
		if got := urlguard.Clean("https://[2606:4700:4700::1111]:8443/ok"); got != "https://[2606:4700:4700::1111]:8443/ok" {
			t.Fatalf("unexpected IPv6+port clean URL: %q", got)
		}
		if got := urlguard.Clean("https://8.8.8.8:443/dns"); got != "https://8.8.8.8:443/dns" {
			t.Fatalf("unexpected IPv4 clean URL: %q", got)
		}
		// Non-hex/5-part domains with 0x prefix pass host check
		if got := urlguard.Clean("https://0x.example.com/path"); got != "https://0x.example.com/path" {
			t.Fatalf("unexpected 0x domain: %q", got)
		}
		if got := urlguard.Clean("https://0xzz.example.com/path"); got != "https://0xzz.example.com/path" {
			t.Fatalf("unexpected 0xzz domain: %q", got)
		}
		if got := urlguard.Clean("https://1.2.3.4.5/path"); got != "https://1.2.3.4.5/path" {
			t.Fatalf("unexpected 5-label host: %q", got)
		}
	})

	t.Run("options", func(t *testing.T) {
		if _, err := urlguard.Validate("http://example.com"); !errors.Is(err, urlguard.ErrSchemeNotAllowed) {
			t.Fatalf("expected ErrSchemeNotAllowed for default HTTP, got %v", err)
		}
		if got := urlguard.Clean("http://example.com", urlguard.WithAllowHTTP()); got != "http://example.com" {
			t.Fatalf("expected http allowed, got %q", got)
		}
		if got := urlguard.Clean("wss://stream.example.com", urlguard.WithAllowedSchemes("WSS", ""), urlguard.WithAllowHTTP()); got != "wss://stream.example.com" {
			t.Fatalf("expected wss allowed, got %q", got)
		}
		if got := urlguard.Clean("http://stream.example.com", urlguard.WithAllowedSchemes("wss"), urlguard.WithAllowHTTP()); got != "http://stream.example.com" {
			t.Fatalf("expected http allowed alongside custom schemes, got %q", got)
		}
		if got := urlguard.Clean("https://example.com", urlguard.WithAllowedSchemes("  ")); got != "https://example.com" {
			t.Fatalf("empty WithAllowedSchemes should keep default https, got %q", got)
		}
		if got := urlguard.Clean("http://127.0.0.1:8080/health", urlguard.WithAllowHTTP(), urlguard.WithAllowPrivateIPs()); got != "http://127.0.0.1:8080/health" {
			t.Fatalf("expected private IP allowed, got %q", got)
		}
		if _, err := urlguard.Validate("https://example.com/very-long-path", urlguard.WithMaxLength(16)); !errors.Is(err, urlguard.ErrURLTooLong) {
			t.Fatalf("expected ErrURLTooLong, got %v", err)
		}
	})

	t.Run("blocked_and_invalid_urls", func(t *testing.T) {
		cases := []struct {
			raw  string
			want error
		}{
			{"", urlguard.ErrEmptyURL},
			{"   ", urlguard.ErrEmptyURL},
			{"https://example.com/\x00bad", urlguard.ErrInvalidURL},
			{"https://example.com/\x7fbad", urlguard.ErrInvalidURL},
			{"https://example.com/\u0085c1", urlguard.ErrInvalidURL},
			{`https://example.com\evil`, urlguard.ErrInvalidURL},
			{"https://example.com:", urlguard.ErrInvalidURL},
			{"https:opaque-path", urlguard.ErrInvalidURL},
			{"://missing-scheme", urlguard.ErrInvalidURL},
			{"ftp://example.com/file", urlguard.ErrSchemeNotAllowed},
			{"https://user:pass@example.com/", urlguard.ErrUserInfoNotAllowed},
			{"https:///no-host", urlguard.ErrInvalidURL},
			{"https://[fe80::1%25eth0]/", urlguard.ErrInvalidURL},
			{"https://example.com:0/", urlguard.ErrInvalidURL},
			{"https://example.com:70000/", urlguard.ErrInvalidURL},
			{"https://example.com:notaport/", urlguard.ErrInvalidURL},
			{"https://.example.com/", urlguard.ErrInvalidURL},
			{"https://a..b.com/", urlguard.ErrInvalidURL},
			{"https://./", urlguard.ErrInvalidURL},
			{"https://127.0.0.1/", urlguard.ErrBlockedIP},
			{"https://169.254.169.254/latest/meta-data/", urlguard.ErrBlockedIP},
			{"https://[::ffff:127.0.0.1]/", urlguard.ErrBlockedIP},
			{"https://[fd00:ec2::254]/", urlguard.ErrBlockedIP},
			{"https://0x7f000001/", urlguard.ErrHostNotAllowed},
			{"https://0X7f000001/", urlguard.ErrHostNotAllowed},
			{"https://0177.0.0.1/", urlguard.ErrHostNotAllowed},
			{"https://127.1/", urlguard.ErrHostNotAllowed},
			{"https://2130706433/", urlguard.ErrHostNotAllowed},
			{"https://localhost/", urlguard.ErrHostNotAllowed},
			{"https://localhost./", urlguard.ErrHostNotAllowed},
			{"https://localhost../", urlguard.ErrInvalidURL},
			{"https://metadata.google.internal../", urlguard.ErrInvalidURL},
			{"https://127.0.0.1../", urlguard.ErrInvalidURL},
			{"https://localhost.localdomain/", urlguard.ErrHostNotAllowed},
			{"https://ip6-localhost/", urlguard.ErrHostNotAllowed},
			{"https://ip6-loopback/", urlguard.ErrHostNotAllowed},
			{"https://metadata/", urlguard.ErrHostNotAllowed},
			{"https://metadata.goog/computeMetadata/v1/", urlguard.ErrHostNotAllowed},
			{"https://sub.metadata.goog/", urlguard.ErrHostNotAllowed},
			{"https://api.localhost/", urlguard.ErrHostNotAllowed},
			{"https://printer.local/", urlguard.ErrHostNotAllowed},
			{"https://metadata.google.internal/", urlguard.ErrHostNotAllowed},
			{"https://1.0.0.127.in-addr.arpa/", urlguard.ErrHostNotAllowed},
		}
		for _, tc := range cases {
			_, err := urlguard.Validate(tc.raw)
			if !errors.Is(err, tc.want) {
				t.Errorf("Validate(%q) error = %v, want %v", tc.raw, err, tc.want)
			}
			if cleaned := urlguard.Clean(tc.raw); cleaned != "" {
				t.Errorf("Clean(%q) = %q, want empty", tc.raw, cleaned)
			}
		}
	})
}

func TestSafeDialContext(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("address_and_host_rejections", func(t *testing.T) {
		dial := urlguard.SafeDialContext(nil, urlguard.WithResolver(nil))
		if _, err := dial(ctx, "tcp", "no-port"); !errors.Is(err, urlguard.ErrInvalidURL) {
			t.Fatalf("expected ErrInvalidURL, got %v", err)
		}
		if _, err := dial(ctx, "tcp", "example.com:"); !errors.Is(err, urlguard.ErrInvalidURL) {
			t.Fatalf("expected ErrInvalidURL for empty port, got %v", err)
		}
		if _, err := dial(ctx, "tcp", "[fe80::1%eth0]:80"); !errors.Is(err, urlguard.ErrInvalidURL) {
			t.Fatalf("expected ErrInvalidURL for zone id, got %v", err)
		}
		if _, err := dial(ctx, "tcp", "localhost:80"); !errors.Is(err, urlguard.ErrHostNotAllowed) {
			t.Fatalf("expected ErrHostNotAllowed, got %v", err)
		}
		if _, err := dial(ctx, "tcp", "127.0.0.1:80"); !errors.Is(err, urlguard.ErrBlockedIP) {
			t.Fatalf("expected ErrBlockedIP, got %v", err)
		}
	})

	t.Run("dns_resolution_errors_and_rebinding_defense", func(t *testing.T) {
		dialErr := urlguard.SafeDialContext(nil, urlguard.WithResolver(stubResolver{err: errors.New("nxdomain")}))
		if _, err := dialErr(ctx, "tcp4", "example.com:443"); !errors.Is(err, urlguard.ErrResolutionFailed) {
			t.Fatalf("expected ErrResolutionFailed, got %v", err)
		}

		dialEmpty := urlguard.SafeDialContext(nil, urlguard.WithResolver(stubResolver{}))
		if _, err := dialEmpty(ctx, "tcp6", "example.com:443"); !errors.Is(err, urlguard.ErrResolutionFailed) {
			t.Fatalf("expected ErrResolutionFailed for empty results, got %v", err)
		}

		// Mixed public + private IP (DNS rebinding / multi-A record attack) must fail closed!
		dialRebind := urlguard.SafeDialContext(nil, urlguard.WithResolver(stubResolver{
			ips: []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("169.254.169.254"),
			},
		}))
		if _, err := dialRebind(ctx, "tcp", "rebind.example.com:443"); !errors.Is(err, urlguard.ErrBlockedIP) {
			t.Fatalf("expected ErrBlockedIP on mixed public/private resolution, got %v", err)
		}
	})

	t.Run("local_listener_direct_and_resolved_dial", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		defer func() { _ = ln.Close() }()

		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		_, port, err := net.SplitHostPort(ln.Addr().String())
		if err != nil {
			t.Fatalf("SplitHostPort: %v", err)
		}

		// Direct IP literal dial with WithAllowPrivateIPs
		dialer := &net.Dialer{Timeout: 2 * time.Second}
		dialDirect := urlguard.SafeDialContext(dialer, urlguard.WithAllowPrivateIPs())
		conn, err := dialDirect(ctx, "tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("direct dial failed: %v", err)
		}
		_ = conn.Close()

		// Resolved hostname dial via mock resolver
		dialResolved := urlguard.SafeDialContext(
			dialer,
			urlguard.WithAllowPrivateIPs(),
			urlguard.WithResolver(stubResolver{ips: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}),
		)
		conn2, err := dialResolved(ctx, "tcp", "service.example.com:"+port)
		if err != nil {
			t.Fatalf("resolved dial failed: %v", err)
		}
		_ = conn2.Close()

		// Closed port triggers fallback error return
		deadLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen dead: %v", err)
		}
		_, deadPort, _ := net.SplitHostPort(deadLn.Addr().String())
		_ = deadLn.Close()

		if _, err := dialResolved(ctx, "tcp", "service.example.com:"+deadPort); err == nil {
			t.Fatal("expected connection error dialing closed port")
		}
	})
}

func TestSafeCheckRedirect(t *testing.T) {
	t.Parallel()

	check := urlguard.SafeCheckRedirect(urlguard.WithMaxRedirects(0), urlguard.WithMaxRedirects(2))

	makeReq := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		return &http.Request{URL: u}
	}

	// Safe HTTPS redirect within hop budget succeeds.
	if err := check(makeReq("https://cdn.example.com/file"), []*http.Request{makeReq("https://example.com/")}); err != nil {
		t.Fatalf("expected safe redirect to succeed, got %v", err)
	}

	// Exceeding max redirect hops fails closed.
	viaTwo := []*http.Request{makeReq("https://a.example.com"), makeReq("https://b.example.com")}
	if err := check(makeReq("https://c.example.com"), viaTwo); !errors.Is(err, urlguard.ErrTooManyRedirects) {
		t.Fatalf("expected ErrTooManyRedirects, got %v", err)
	}

	// Nil request or nil URL fails closed.
	if err := check(nil, nil); !errors.Is(err, urlguard.ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for nil req, got %v", err)
	}
	if err := check(&http.Request{}, nil); !errors.Is(err, urlguard.ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for nil URL, got %v", err)
	}

	// HTTPS -> HTTP protocol downgrade, metadata target, and userinfo injection are blocked.
	if err := check(makeReq("http://example.com/downgrade"), nil); !errors.Is(err, urlguard.ErrSchemeNotAllowed) {
		t.Fatalf("expected ErrSchemeNotAllowed on HTTP downgrade, got %v", err)
	}
	if err := check(makeReq("https://169.254.169.254/latest/meta-data/"), nil); !errors.Is(err, urlguard.ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP on metadata redirect, got %v", err)
	}
	if err := check(makeReq("https://user:pass@example.com/"), nil); !errors.Is(err, urlguard.ErrUserInfoNotAllowed) {
		t.Fatalf("expected ErrUserInfoNotAllowed on userinfo redirect, got %v", err)
	}

	// Respects WithAllowHTTP when explicitly enabled.
	checkHTTP := urlguard.SafeCheckRedirect(urlguard.WithAllowHTTP())
	if err := checkHTTP(makeReq("http://example.com/ok"), nil); err != nil {
		t.Fatalf("expected HTTP redirect with WithAllowHTTP to succeed, got %v", err)
	}
}
