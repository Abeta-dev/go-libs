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
		if _, err := urlguard.Validate("http://example.com", urlguard.WithAllowHTTP(), urlguard.WithAllowedSchemes("https")); !errors.Is(err, urlguard.ErrSchemeNotAllowed) {
			t.Fatalf("expected WithAllowedSchemes(\"https\") after WithAllowHTTP() to reject http://, got %v", err)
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
			{"https://example.com:+443/", urlguard.ErrInvalidURL},
			{"https://example.com:99999999999999999999999/", urlguard.ErrInvalidURL},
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
			{"https://redis:6379/", urlguard.ErrHostNotAllowed},
			{"https://postgres:5432/", urlguard.ErrHostNotAllowed},
			{"https://intranet./", urlguard.ErrHostNotAllowed},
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

		// Opt-in WithAllowSingleLabelHost(true) permits non-reserved single-label hosts
		// while keeping reserved hostnames ("localhost", "metadata") blocked.
		if got := urlguard.Clean("https://redis:6379/cache", urlguard.WithAllowSingleLabelHost(true)); got != "https://redis:6379/cache" {
			t.Fatalf("expected single-label host allowed with opt-in, got %q", got)
		}
		if _, err := urlguard.Validate("https://localhost/", urlguard.WithAllowSingleLabelHost(true)); !errors.Is(err, urlguard.ErrHostNotAllowed) {
			t.Fatalf("expected localhost still blocked even with WithAllowSingleLabelHost(true), got %v", err)
		}
		if _, err := urlguard.Validate("https://metadata/", urlguard.WithAllowSingleLabelHost(true)); !errors.Is(err, urlguard.ErrHostNotAllowed) {
			t.Fatalf("expected metadata still blocked even with WithAllowSingleLabelHost(true), got %v", err)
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

	makeReq := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		return &http.Request{URL: u, Header: make(http.Header)}
	}

	t.Run("exact_max_redirects_0_1_3_and_negative_ignored", func(t *testing.T) {
		// maxRedirects = 0 rejects the very first redirect (len(via) == 1)
		check0 := urlguard.SafeCheckRedirect(urlguard.WithMaxRedirects(0), urlguard.WithMaxRedirects(-5))
		if err := check0(makeReq("https://b.example.com"), []*http.Request{makeReq("https://a.example.com")}); !errors.Is(err, urlguard.ErrTooManyRedirects) {
			t.Fatalf("maxRedirects=0: expected ErrTooManyRedirects on 1st redirect, got %v", err)
		}

		// maxRedirects = 1 allows 1st redirect (len(via)==1), rejects 2nd (len(via)==2)
		check1 := urlguard.SafeCheckRedirect(urlguard.WithMaxRedirects(1))
		if err := check1(makeReq("https://b.example.com"), []*http.Request{makeReq("https://a.example.com")}); err != nil {
			t.Fatalf("maxRedirects=1: expected 1st redirect allowed, got %v", err)
		}
		if err := check1(makeReq("https://c.example.com"), []*http.Request{makeReq("https://a.example.com"), makeReq("https://b.example.com")}); !errors.Is(err, urlguard.ErrTooManyRedirects) {
			t.Fatalf("maxRedirects=1: expected ErrTooManyRedirects on 2nd redirect, got %v", err)
		}

		// maxRedirects = 3 allows 1, 2, 3 redirects, rejects 4th (len(via)==4)
		check3 := urlguard.SafeCheckRedirect(urlguard.WithMaxRedirects(3))
		via3 := []*http.Request{makeReq("https://a.example.com"), makeReq("https://b.example.com"), makeReq("https://c.example.com")}
		if err := check3(makeReq("https://d.example.com"), via3); err != nil {
			t.Fatalf("maxRedirects=3: expected 3rd redirect allowed, got %v", err)
		}
		via4 := []*http.Request{makeReq("https://a.example.com"), makeReq("https://b.example.com"), makeReq("https://c.example.com"), makeReq("https://d.example.com")}
		if err := check3(makeReq("https://e.example.com"), via4); !errors.Is(err, urlguard.ErrTooManyRedirects) {
			t.Fatalf("maxRedirects=3: expected ErrTooManyRedirects on 4th redirect, got %v", err)
		}
	})

	t.Run("strip_sensitive_headers_cross_origin", func(t *testing.T) {
		check := urlguard.SafeCheckRedirect(urlguard.WithAllowHTTP())

		// Same-origin (including implicit :443 vs explicit :443) preserves auth headers
		sameReq := makeReq("https://example.com:443/next")
		sameReq.Header.Set("Authorization", "Bearer secret")
		sameReq.Header.Set("Cookie", "sid=abc")
		sameReq.Header.Set("Proxy-Authorization", "Basic p")
		if err := check(sameReq, []*http.Request{makeReq("https://example.com/start")}); err != nil {
			t.Fatalf("same-origin redirect failed: %v", err)
		}
		if sameReq.Header.Get("Authorization") != "Bearer secret" || sameReq.Header.Get("Cookie") != "sid=abc" || sameReq.Header.Get("Proxy-Authorization") != "Basic p" {
			t.Fatalf("same-origin redirect must preserve sensitive headers: %v", sameReq.Header)
		}

		// Cross-host redirect strips Authorization, Cookie, Proxy-Authorization
		crossHost := makeReq("https://cdn.example.com/file")
		crossHost.Header.Set("Authorization", "Bearer secret")
		crossHost.Header.Set("Cookie", "sid=abc")
		crossHost.Header.Set("Proxy-Authorization", "Basic p")
		crossHost.Header.Set("X-Trace", "keep-me")
		if err := check(crossHost, []*http.Request{makeReq("https://example.com/start")}); err != nil {
			t.Fatalf("cross-host redirect failed: %v", err)
		}
		if crossHost.Header.Get("Authorization") != "" || crossHost.Header.Get("Cookie") != "" || crossHost.Header.Get("Proxy-Authorization") != "" {
			t.Fatalf("cross-host redirect leaked sensitive headers: %v", crossHost.Header)
		}
		if crossHost.Header.Get("X-Trace") != "keep-me" {
			t.Fatalf("cross-host redirect stripped non-sensitive header")
		}

		// Cross-scheme (http -> https) and cross-port (443 -> 8443) strip sensitive headers
		crossScheme := makeReq("https://example.com/secure")
		crossScheme.Header.Set("Authorization", "Bearer secret")
		if err := check(crossScheme, []*http.Request{makeReq("http://example.com/start")}); err != nil {
			t.Fatalf("cross-scheme redirect failed: %v", err)
		}
		if crossScheme.Header.Get("Authorization") != "" {
			t.Fatal("cross-scheme redirect must strip Authorization")
		}

		crossPort := makeReq("https://example.com:8443/alt")
		crossPort.Header.Set("Authorization", "Bearer secret")
		if err := check(crossPort, []*http.Request{makeReq("https://example.com/start")}); err != nil {
			t.Fatalf("cross-port redirect failed: %v", err)
		}
		if crossPort.Header.Get("Authorization") != "" {
			t.Fatal("cross-port redirect must strip Authorization")
		}

		// Same-origin HTTP implicit :80 and custom scheme default port
		httpSame := makeReq("http://example.com:80/b")
		httpSame.Header.Set("Authorization", "Bearer keep")
		if err := check(httpSame, []*http.Request{makeReq("http://example.com/a")}); err != nil {
			t.Fatalf("http same-origin redirect failed: %v", err)
		}
		if httpSame.Header.Get("Authorization") != "Bearer keep" {
			t.Fatal("http implicit :80 same-origin should preserve Authorization")
		}

		wssCheck := urlguard.SafeCheckRedirect(urlguard.WithAllowedSchemes("wss"))
		wssSame := makeReq("wss://stream.example.com/b")
		wssSame.Header.Set("Authorization", "Bearer keep-wss")
		if err := wssCheck(wssSame, []*http.Request{makeReq("wss://stream.example.com/a")}); err != nil {
			t.Fatalf("wss same-origin redirect failed: %v", err)
		}
		if wssSame.Header.Get("Authorization") != "Bearer keep-wss" {
			t.Fatal("wss same-origin should preserve Authorization")
		}

		// Opt-out WithStripSensitiveHeadersOnRedirect(false) keeps headers cross-origin
		checkNoStrip := urlguard.SafeCheckRedirect(urlguard.WithStripSensitiveHeadersOnRedirect(false))
		keepCross := makeReq("https://other.example.com/next")
		keepCross.Header.Set("Authorization", "Bearer keep")
		if err := checkNoStrip(keepCross, []*http.Request{makeReq("https://example.com/start")}); err != nil {
			t.Fatalf("no-strip redirect failed: %v", err)
		}
		if keepCross.Header.Get("Authorization") != "Bearer keep" {
			t.Fatal("WithStripSensitiveHeadersOnRedirect(false) should preserve headers")
		}
	})

	t.Run("two_hop_subdomain_redirect_does_not_leak_credentials_on_hop2", func(t *testing.T) {
		// Empirical live http.Client PoC: Go's net/http copies Authorization/Cookie
		// from via[0] onto subdomain redirects on EVERY hop. Comparing only via[len(via)-1]
		// strips hop 1 (example.com -> sub.example.com) but leaks credentials on hop 2
		// (sub.example.com/1 -> sub.example.com/2).
		type capturedHop struct {
			url       string
			auth      string
			cookie    string
			proxyAuth string
			trace     string
		}
		var hops []capturedHop
		transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			hops = append(hops, capturedHop{
				url:       req.URL.String(),
				auth:      req.Header.Get("Authorization"),
				cookie:    req.Header.Get("Cookie"),
				proxyAuth: req.Header.Get("Proxy-Authorization"),
				trace:     req.Header.Get("X-Trace"),
			})
			switch req.URL.String() {
			case "https://example.com/start":
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": {"https://sub.example.com/hop1"}},
					Body:       http.NoBody,
					Request:    req,
				}, nil
			case "https://sub.example.com/hop1":
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": {"https://sub.example.com/hop2"}},
					Body:       http.NoBody,
					Request:    req,
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}
		})

		client := &http.Client{
			Transport:     transport,
			CheckRedirect: urlguard.SafeCheckRedirect(),
		}
		initReq, err := http.NewRequest(http.MethodGet, "https://example.com/start", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		initReq.Header.Set("Authorization", "Bearer top-secret")
		initReq.Header.Set("Cookie", "sid=super-secret")
		initReq.Header.Set("Proxy-Authorization", "Basic cHJveHk=")
		initReq.Header.Set("X-Trace", "keep-trace")

		resp, err := client.Do(initReq)
		if err != nil {
			t.Fatalf("client.Do failed: %v", err)
		}
		_ = resp.Body.Close()

		if len(hops) != 3 {
			t.Fatalf("expected 3 requests (start + 2 hops), got %d", len(hops))
		}
		if hops[0].auth != "Bearer top-secret" || hops[0].cookie != "sid=super-secret" {
			t.Fatalf("initial request lost credentials: %+v", hops[0])
		}
		for i := 1; i <= 2; i++ {
			if hops[i].auth != "" || hops[i].cookie != "" || hops[i].proxyAuth != "" {
				t.Fatalf("hop %d (%s) leaked credentials: %+v", i, hops[i].url, hops[i])
			}
			if hops[i].trace != "keep-trace" {
				t.Fatalf("hop %d stripped non-sensitive X-Trace header", i)
			}
		}

		// Nil hop entry in via fails closed and strips credentials
		check := urlguard.SafeCheckRedirect()
		nilHopReq := makeReq("https://example.com/next")
		nilHopReq.Header.Set("Authorization", "Bearer secret")
		if err := check(nilHopReq, []*http.Request{nil}); err != nil {
			t.Fatalf("check with nil via entry failed: %v", err)
		}
		if nilHopReq.Header.Get("Authorization") != "" {
			t.Fatal("nil via entry must fail closed and strip Authorization")
		}
	})

	t.Run("validation_failures", func(t *testing.T) {
		check := urlguard.SafeCheckRedirect(urlguard.WithMaxRedirects(2))

		if err := check(nil, nil); !errors.Is(err, urlguard.ErrInvalidURL) {
			t.Fatalf("expected ErrInvalidURL for nil req, got %v", err)
		}
		if err := check(&http.Request{}, nil); !errors.Is(err, urlguard.ErrInvalidURL) {
			t.Fatalf("expected ErrInvalidURL for nil URL, got %v", err)
		}
		if err := check(makeReq("http://example.com/downgrade"), nil); !errors.Is(err, urlguard.ErrSchemeNotAllowed) {
			t.Fatalf("expected ErrSchemeNotAllowed on HTTP downgrade, got %v", err)
		}
		if err := check(makeReq("https://169.254.169.254/latest/meta-data/"), nil); !errors.Is(err, urlguard.ErrBlockedIP) {
			t.Fatalf("expected ErrBlockedIP on metadata redirect, got %v", err)
		}
		if err := check(makeReq("https://user:pass@example.com/"), nil); !errors.Is(err, urlguard.ErrUserInfoNotAllowed) {
			t.Fatalf("expected ErrUserInfoNotAllowed on userinfo redirect, got %v", err)
		}
		if err := check(makeReq("https://redis:6379/"), nil); !errors.Is(err, urlguard.ErrHostNotAllowed) {
			t.Fatalf("expected ErrHostNotAllowed on single-label redirect, got %v", err)
		}
	})
}

func TestSafeDialFuncAndResolveAndValidateIPs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("SafeDialFunc_custom_dial_and_nil_default", func(t *testing.T) {
		var dialedAddr string
		dial := urlguard.SafeDialFunc(
			func(_ context.Context, _, addr string) (net.Conn, error) {
				dialedAddr = addr
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
			urlguard.WithResolver(stubResolver{ips: []netip.Addr{netip.MustParseAddr("93.184.216.34")}}),
		)

		conn, err := dial(ctx, "tcp", "example.com:443")
		if err != nil {
			t.Fatalf("SafeDialFunc failed: %v", err)
		}
		_ = conn.Close()
		if dialedAddr != "93.184.216.34:443" {
			t.Fatalf("dialedAddr = %q, want 93.184.216.34:443", dialedAddr)
		}

		// Nil dialFn uses default net.Dialer and still rejects blocked targets
		nilDial := urlguard.SafeDialFunc(nil)
		if _, err := nilDial(ctx, "tcp", "redis:6379"); !errors.Is(err, urlguard.ErrHostNotAllowed) {
			t.Fatalf("expected ErrHostNotAllowed for redis:6379, got %v", err)
		}
		// Control characters, whitespace, backslashes, and signed ports must be rejected by SafeDialFunc
		for _, badAddr := range []string{
			"example.com\r\n:443",
			"example.com\x00:443",
			`example.com\evil:443`,
			"example.com :443",
			"evil\u00a0.com:443",
			"example.com:+443",
			"example.com:-80",
		} {
			if _, err := nilDial(ctx, "tcp", badAddr); !errors.Is(err, urlguard.ErrInvalidURL) {
				t.Fatalf("SafeDialFunc(%q) = %v, want ErrInvalidURL", badAddr, err)
			}
		}
	})

	t.Run("SafeDialFunc_context_cancellation_fails_fast", func(t *testing.T) {
		multiIPs := []netip.Addr{
			netip.MustParseAddr("93.184.216.34"),
			netip.MustParseAddr("1.1.1.1"),
		}

		// 1. Already-canceled context fails fast before dialing any IP
		canceledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		dialCalls := 0
		dialPreCanceled := urlguard.SafeDialFunc(
			func(_ context.Context, _, _ string) (net.Conn, error) {
				dialCalls++
				return nil, errors.New("should not dial")
			},
			urlguard.WithResolver(stubResolver{ips: multiIPs}),
		)
		if _, err := dialPreCanceled(canceledCtx, "tcp", "example.com:443"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if dialCalls != 0 {
			t.Fatalf("expected 0 dial calls on pre-canceled context, got %d", dialCalls)
		}

		// 2. Context canceled during first IP dial breaks immediately without dialing second IP
		liveCtx, cancelDuring := context.WithCancel(context.Background())
		midDialCalls := 0
		dialMidCanceled := urlguard.SafeDialFunc(
			func(_ context.Context, _, _ string) (net.Conn, error) {
				midDialCalls++
				cancelDuring()
				return nil, errors.New("dial canceled")
			},
			urlguard.WithResolver(stubResolver{ips: multiIPs}),
		)
		if _, err := dialMidCanceled(liveCtx, "tcp", "example.com:443"); err == nil {
			t.Fatal("expected dial error when canceled mid-dial")
		}
		if midDialCalls != 1 {
			t.Fatalf("expected 1 dial call before breaking on canceled context, got %d", midDialCalls)
		}
	})

	t.Run("ResolveAndValidateIPs", func(t *testing.T) {
		// Control characters, whitespace, and backslashes rejected
		for _, badHost := range []string{"example.com\r\n", "example.com\x00", `example.com\evil`, "example.com ", "evil\u00a0.com"} {
			if _, err := urlguard.ResolveAndValidateIPs(ctx, badHost); !errors.Is(err, urlguard.ErrInvalidURL) {
				t.Fatalf("ResolveAndValidateIPs(%q) = %v, want ErrInvalidURL", badHost, err)
			}
		}
		// IP literal path
		ips, err := urlguard.ResolveAndValidateIPs(ctx, "93.184.216.34")
		if err != nil || len(ips) != 1 || ips[0].String() != "93.184.216.34" {
			t.Fatalf("ResolveAndValidateIPs literal = (%v, %v)", ips, err)
		}

		// Blocked IP literal
		if _, err := urlguard.ResolveAndValidateIPs(ctx, "127.0.0.1"); !errors.Is(err, urlguard.ErrBlockedIP) {
			t.Fatalf("expected ErrBlockedIP for 127.0.0.1, got %v", err)
		}

		// Blocked single-label host
		if _, err := urlguard.ResolveAndValidateIPs(ctx, "redis"); !errors.Is(err, urlguard.ErrHostNotAllowed) {
			t.Fatalf("expected ErrHostNotAllowed for redis, got %v", err)
		}

		// DNS resolution success
		resolved, err := urlguard.ResolveAndValidateIPs(
			ctx,
			"example.com",
			urlguard.WithResolver(stubResolver{ips: []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("2606:4700:4700::1111"),
			}}),
		)
		if err != nil || len(resolved) != 2 || resolved[0].String() != "93.184.216.34" {
			t.Fatalf("ResolveAndValidateIPs DNS = (%v, %v)", resolved, err)
		}

		// DNS resolution error / blocked IP
		if _, err := urlguard.ResolveAndValidateIPs(
			ctx,
			"rebind.example.com",
			urlguard.WithResolver(stubResolver{ips: []netip.Addr{netip.MustParseAddr("169.254.169.254")}}),
		); !errors.Is(err, urlguard.ErrBlockedIP) {
			t.Fatalf("expected ErrBlockedIP on rebind resolution, got %v", err)
		}
	})
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
