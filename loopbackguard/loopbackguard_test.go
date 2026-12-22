// SPDX-License-Identifier: MIT

package loopbackguard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("entropy exhausted") }

func TestValidateLoopbackAddr(t *testing.T) {
	valid := []string{
		"127.0.0.1:8080",
		"127.0.0.1:0",
		"127.0.1.5:9090",
		"127.0.0.1",
		"[::1]:8080",
		"[::1]",
		"::1",
		"localhost:3000",
		"LOCALHOST",
	}
	for _, addr := range valid {
		if err := ValidateLoopbackAddr(addr); err != nil {
			t.Errorf("ValidateLoopbackAddr(%q) unexpected error: %v", addr, err)
		}
	}

	invalid := []struct {
		addr    string
		wantErr error
	}{
		{"", ErrInvalidAddress},
		{"   ", ErrInvalidAddress},
		{"127.0.0.1:badport", ErrInvalidAddress},
		{"127.0.0.1:70000", ErrInvalidAddress},
		{"[bad:ipv6", ErrInvalidAddress},
		{":8080", ErrNonLoopbackAddress},
		{"0.0.0.0:8080", ErrNonLoopbackAddress},
		{"[::]:8080", ErrNonLoopbackAddress},
		{"[2001:db8::1]", ErrNonLoopbackAddress},
		{"2001:db8::1", ErrNonLoopbackAddress},
		{"192.168.1.10:8080", ErrNonLoopbackAddress},
		{"example.com:8080", ErrNonLoopbackAddress},
	}
	for _, tc := range invalid {
		err := ValidateLoopbackAddr(tc.addr)
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("ValidateLoopbackAddr(%q) = %v, want %v", tc.addr, err, tc.wantErr)
		}
	}
}

func TestGenerateCSRFToken_ErrorBranch(t *testing.T) {
	tok, err := GenerateCSRFToken()
	if err != nil || len(tok) != DefaultCSRFTokenBytes*2 {
		t.Fatalf("GenerateCSRFToken failed: err=%v len=%d", err, len(tok))
	}

	if _, err := New(WithRandReader(errReader{})); err == nil {
		t.Fatal("expected error when entropy source fails")
	}
}

func TestGuard_MiddlewareDefenseInDepth(t *testing.T) {
	g, err := New(
		nil,
		WithAllowedHosts("bff.local", " "),
		WithAllowedOrigins("http://localhost:5173", " "),
		WithCSRFHeader("X-CSRF-Token"),
		WithExemptPaths("/api/bootstrap", " "),
		WithSafeMethods("GET", "HEAD", "OPTIONS"),
		WithRequireLoopbackPeer(true),
	)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	if len(g.Token()) != DefaultCSRFTokenBytes*2 {
		t.Fatalf("unexpected token length %d", len(g.Token()))
	}
	if g.VerifyToken("") || g.VerifyToken("wrong") || !g.VerifyToken(g.Token()) {
		t.Fatal("VerifyToken failed basic checks")
	}

	okHandler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	makeReq := func(method, target, host string) *http.Request {
		r := httptest.NewRequest(method, target, nil)
		r.Host = host
		r.RemoteAddr = "127.0.0.1:54321"
		return r
	}

	// 1. Non-loopback peer rejected (with nosniff security header)
	t.Run("non_loopback_peer_blocked", func(t *testing.T) {
		r := makeReq(http.MethodGet, "/", "127.0.0.1:8080")
		r.RemoteAddr = "192.168.1.50:9999"
		rec := httptest.NewRecorder()
		okHandler.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "NON_LOOPBACK_PEER") {
			t.Fatalf("expected NON_LOOPBACK_PEER 403, got %d %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", got)
		}
	})

	// 2. DNS-rebinding Host allowlist
	t.Run("dns_rebinding_host_check", func(t *testing.T) {
		for _, badHost := range []string{"", ":8080", "evil.example.com:8080", "192.168.1.5:8080", "[2001:db8::1]", "[127.0.0.1]", "[bad", "a:b:c"} {
			rec := httptest.NewRecorder()
			okHandler.ServeHTTP(rec, makeReq(http.MethodGet, "/", badHost))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "DNS_REBINDING_BLOCKED") {
				t.Fatalf("host %q: expected DNS_REBINDING_BLOCKED 403, got %d %s", badHost, rec.Code, rec.Body.String())
			}
		}
		for _, goodHost := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080", "[::1]", "::1", "bff.local:8080", "localhost"} {
			rec := httptest.NewRecorder()
			okHandler.ServeHTTP(rec, makeReq(http.MethodGet, "/", goodHost))
			if rec.Code != http.StatusOK {
				t.Fatalf("host %q: expected 200, got %d %s", goodHost, rec.Code, rec.Body.String())
			}
		}
	})

	// 3. Origin Same-Origin & allowlist check
	t.Run("origin_check", func(t *testing.T) {
		// Exact Same-Origin passes
		rSame := makeReq(http.MethodGet, "/", "127.0.0.1:8080")
		rSame.Header.Set("Origin", "http://127.0.0.1:8080")
		recSame := httptest.NewRecorder()
		okHandler.ServeHTTP(recSame, rSame)
		if recSame.Code != http.StatusOK {
			t.Fatalf("same-origin expected 200, got %d", recSame.Code)
		}

		// Explicitly allowed Origin passes
		rAllowed := makeReq(http.MethodGet, "/", "127.0.0.1:8080")
		rAllowed.Header.Set("Origin", "http://localhost:5173")
		recAllowed := httptest.NewRecorder()
		okHandler.ServeHTTP(recAllowed, rAllowed)
		if recAllowed.Code != http.StatusOK {
			t.Fatalf("allowed origin expected 200, got %d", recAllowed.Code)
		}

		// Evil / invalid / non-http scheme Origin blocked
		for _, badOrigin := range []string{"https://evil.com", "null", "javascript://127.0.0.1:8080", "http://[::1"} {
			rBad := makeReq(http.MethodGet, "/", "127.0.0.1:8080")
			rBad.Header.Set("Origin", badOrigin)
			recBad := httptest.NewRecorder()
			okHandler.ServeHTTP(recBad, rBad)
			if recBad.Code != http.StatusForbidden || !strings.Contains(recBad.Body.String(), "ORIGIN_MISMATCH") {
				t.Fatalf("origin %q: expected ORIGIN_MISMATCH 403, got %d", badOrigin, recBad.Code)
			}
		}
	})

	// 4. Sec-Fetch-Site checks
	t.Run("sec_fetch_site_checks", func(t *testing.T) {
		// Mutating cross-site or same-site blocked
		for _, site := range []string{"cross-site", "same-site"} {
			r := makeReq(http.MethodPost, "/api/write", "127.0.0.1:8080")
			r.Header.Set("Sec-Fetch-Site", site)
			r.Header.Set(DefaultCSRFHeader, g.Token())
			rec := httptest.NewRecorder()
			okHandler.ServeHTTP(rec, r)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CROSS_SITE_BLOCKED") {
				t.Fatalf("POST Sec-Fetch-Site=%q: expected 403, got %d", site, rec.Code)
			}
		}

		// Safe GET cross-site navigate allowed when not strict, subresource blocked
		rNav := makeReq(http.MethodGet, "/", "127.0.0.1:8080")
		rNav.Header.Set("Sec-Fetch-Site", "cross-site")
		rNav.Header.Set("Sec-Fetch-Mode", "navigate")
		recNav := httptest.NewRecorder()
		okHandler.ServeHTTP(recNav, rNav)
		if recNav.Code != http.StatusOK {
			t.Fatalf("expected top-level GET navigate 200, got %d", recNav.Code)
		}

		rSub := makeReq(http.MethodGet, "/api/data", "127.0.0.1:8080")
		rSub.Header.Set("Sec-Fetch-Site", "cross-site")
		rSub.Header.Set("Sec-Fetch-Mode", "cors")
		recSub := httptest.NewRecorder()
		okHandler.ServeHTTP(recSub, rSub)
		if recSub.Code != http.StatusForbidden {
			t.Fatalf("expected cross-site subresource 403, got %d", recSub.Code)
		}

		// Safe GET same-site allowed
		rSameSite := makeReq(http.MethodGet, "/", "127.0.0.1:8080")
		rSameSite.Header.Set("Sec-Fetch-Site", "same-site")
		recSS := httptest.NewRecorder()
		okHandler.ServeHTTP(recSS, rSameSite)
		if recSS.Code != http.StatusOK {
			t.Fatalf("expected safe GET same-site 200, got %d", recSS.Code)
		}

		// Strict Sec-Fetch-Site blocks cross-site navigate too
		strictGuard, _ := New(WithStrictSecFetchSite(true), WithDisableCSRF())
		strictH := strictGuard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		recStrict := httptest.NewRecorder()
		strictH.ServeHTTP(recStrict, rNav)
		if recStrict.Code != http.StatusForbidden {
			t.Fatalf("expected strict cross-site navigate 403, got %d", recStrict.Code)
		}
		// Disabled CSRF allows POST with valid Host/Same-Origin
		rPostNoCSRF := makeReq(http.MethodPost, "/api/x", "127.0.0.1:8080")
		recNoCSRF := httptest.NewRecorder()
		strictH.ServeHTTP(recNoCSRF, rPostNoCSRF)
		if recNoCSRF.Code != http.StatusOK {
			t.Fatalf("expected 200 when CSRF disabled, got %d", recNoCSRF.Code)
		}
	})

	// 5. CSRF token validation & exempt paths
	t.Run("csrf_token_and_exempt_paths", func(t *testing.T) {
		// Missing CSRF -> 403
		rMiss := makeReq(http.MethodPost, "/api/write", "127.0.0.1:8080")
		recMiss := httptest.NewRecorder()
		okHandler.ServeHTTP(recMiss, rMiss)
		if recMiss.Code != http.StatusForbidden || !strings.Contains(recMiss.Body.String(), "CSRF_INVALID") {
			t.Fatalf("expected CSRF_INVALID 403, got %d", recMiss.Code)
		}

		// Valid CSRF -> 200
		rValid := makeReq(http.MethodPost, "/api/write", "127.0.0.1:8080")
		rValid.Header.Set(DefaultCSRFHeader, g.Token())
		rValid.Header.Set("Sec-Fetch-Site", "same-origin")
		recValid := httptest.NewRecorder()
		okHandler.ServeHTTP(recValid, rValid)
		if recValid.Code != http.StatusOK {
			t.Fatalf("expected 200 with valid CSRF token, got %d", recValid.Code)
		}

		// Exempt path -> 200 without CSRF token
		rExempt := makeReq(http.MethodPost, "/api/bootstrap", "127.0.0.1:8080")
		recExempt := httptest.NewRecorder()
		okHandler.ServeHTTP(recExempt, rExempt)
		if recExempt.Code != http.StatusOK {
			t.Fatalf("expected 200 for exempt path, got %d", recExempt.Code)
		}

		// Explicit token option
		gExplicit, err := New(WithCSRFToken("fixed-test-token"))
		if err != nil || gExplicit.Token() != "fixed-test-token" {
			t.Fatalf("WithCSRFToken failed: err=%v token=%q", err, gExplicit.Token())
		}
	})
}

func TestGuard_StrictRefererFallbackHeadersCookieAndAutoNativeBypass(t *testing.T) {
	g, err := New(
		WithCSRFToken("csrf-secret-token"),
		WithAllowedOrigins("http://localhost:5173"),
		WithStrictReferer(true),
		WithFallbackCSRFHeaders(" ", "X-XSRF-Token", "X-Alt-CSRF"),
		WithCSRFCookie("csrf_tok"),
		WithAutoNativeBypass(true),
		WithRequireLoopbackPeer(true),
	)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}

	okHandler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	makeReq := func(method, target string) *http.Request {
		r := httptest.NewRequest(method, target, nil)
		r.Host = "127.0.0.1:8080"
		r.RemoteAddr = "127.0.0.1:51234"
		return r
	}

	t.Run("strict_referer_checks", func(t *testing.T) {
		// Same-origin Referer passes
		rSame := makeReq(http.MethodGet, "/api/me")
		rSame.Header.Set("Referer", "http://127.0.0.1:8080/dashboard?tab=1")
		rec := httptest.NewRecorder()
		okHandler.ServeHTTP(rec, rSame)
		if rec.Code != http.StatusOK {
			t.Fatalf("same-origin Referer expected 200, got %d %s", rec.Code, rec.Body.String())
		}

		// Explicitly allowed origin Referer passes
		rAllowed := makeReq(http.MethodGet, "/api/me")
		rAllowed.Header.Set("Referer", "http://localhost:5173/settings")
		recAllowed := httptest.NewRecorder()
		okHandler.ServeHTTP(recAllowed, rAllowed)
		if recAllowed.Code != http.StatusOK {
			t.Fatalf("allowed-origin Referer expected 200, got %d %s", recAllowed.Code, recAllowed.Body.String())
		}

		// Cross-origin, malformed, relative, and non-http Referers blocked with ORIGIN_MISMATCH
		for _, badRef := range []string{
			"https://evil.example.com/attack",
			"http://[::1",
			"/relative/path",
			"javascript://127.0.0.1:8080/x",
		} {
			rBad := makeReq(http.MethodGet, "/api/me")
			rBad.Header.Set("Referer", badRef)
			recBad := httptest.NewRecorder()
			okHandler.ServeHTTP(recBad, rBad)
			if recBad.Code != http.StatusForbidden || !strings.Contains(recBad.Body.String(), "ORIGIN_MISMATCH") {
				t.Fatalf("Referer %q: expected ORIGIN_MISMATCH 403, got %d %s", badRef, recBad.Code, recBad.Body.String())
			}
		}

		// When Origin is present, Origin governs (and valid Origin passes)
		rOrigin := makeReq(http.MethodGet, "/api/me")
		rOrigin.Header.Set("Origin", "http://127.0.0.1:8080")
		rOrigin.Header.Set("Referer", "https://evil.example.com/ignored-when-origin-present")
		recOrigin := httptest.NewRecorder()
		okHandler.ServeHTTP(recOrigin, rOrigin)
		if recOrigin.Code != http.StatusOK {
			t.Fatalf("valid Origin with Referer expected 200, got %d", recOrigin.Code)
		}
	})

	t.Run("fallback_csrf_headers_and_cookie", func(t *testing.T) {
		// Primary header valid
		rPrimary := makeReq(http.MethodPost, "/api/save")
		rPrimary.Header.Set("Origin", "http://127.0.0.1:8080")
		rPrimary.Header.Set(DefaultCSRFHeader, g.Token())
		rec := httptest.NewRecorder()
		okHandler.ServeHTTP(rec, rPrimary)
		if rec.Code != http.StatusOK {
			t.Fatalf("primary header expected 200, got %d", rec.Code)
		}

		// Second fallback header valid when primary absent and first fallback wrong
		rFallback := makeReq(http.MethodPost, "/api/save")
		rFallback.Header.Set("Origin", "http://127.0.0.1:8080")
		rFallback.Header.Set("X-XSRF-Token", "wrong")
		rFallback.Header.Set("X-Alt-CSRF", g.Token())
		recFallback := httptest.NewRecorder()
		okHandler.ServeHTTP(recFallback, rFallback)
		if recFallback.Code != http.StatusOK {
			t.Fatalf("fallback header expected 200, got %d %s", recFallback.Code, recFallback.Body.String())
		}

		// Cookie fallback succeeds when no CSRF header is present
		rCookie := makeReq(http.MethodPost, "/api/save")
		rCookie.Header.Set("Origin", "http://127.0.0.1:8080")
		rCookie.AddCookie(&http.Cookie{Name: "csrf_tok", Value: g.Token()})
		recCookie := httptest.NewRecorder()
		okHandler.ServeHTTP(recCookie, rCookie)
		if recCookie.Code != http.StatusOK {
			t.Fatalf("cookie fallback expected 200, got %d %s", recCookie.Code, recCookie.Body.String())
		}

		// Invalid header does NOT fall through to valid cookie
		rBadHeaderGoodCookie := makeReq(http.MethodPost, "/api/save")
		rBadHeaderGoodCookie.Header.Set("Origin", "http://127.0.0.1:8080")
		rBadHeaderGoodCookie.Header.Set(DefaultCSRFHeader, "wrong-header")
		rBadHeaderGoodCookie.AddCookie(&http.Cookie{Name: "csrf_tok", Value: g.Token()})
		recBadHdr := httptest.NewRecorder()
		okHandler.ServeHTTP(recBadHdr, rBadHeaderGoodCookie)
		if recBadHdr.Code != http.StatusForbidden || !strings.Contains(recBadHdr.Body.String(), "CSRF_INVALID") {
			t.Fatalf("expected CSRF_INVALID when header is wrong even with valid cookie, got %d", recBadHdr.Code)
		}

		// Wrong cookie rejected
		rBadCookie := makeReq(http.MethodPost, "/api/save")
		rBadCookie.Header.Set("Origin", "http://127.0.0.1:8080")
		rBadCookie.AddCookie(&http.Cookie{Name: "csrf_tok", Value: "wrong"})
		recBadCookie := httptest.NewRecorder()
		okHandler.ServeHTTP(recBadCookie, rBadCookie)
		if recBadCookie.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for wrong cookie, got %d", recBadCookie.Code)
		}

		// Missing both headers and cookie rejected for browser request
		rMissing := makeReq(http.MethodPost, "/api/save")
		rMissing.Header.Set("Referer", "http://127.0.0.1:8080/app")
		recMissing := httptest.NewRecorder()
		okHandler.ServeHTTP(recMissing, rMissing)
		if recMissing.Code != http.StatusForbidden || !strings.Contains(recMissing.Body.String(), "CSRF_INVALID") {
			t.Fatalf("expected CSRF_INVALID for browser POST without token, got %d", recMissing.Code)
		}
	})

	t.Run("auto_native_bypass", func(t *testing.T) {
		// Native non-browser POST (no Origin, Referer, Sec-Fetch-*) passes without CSRF token
		rNative := makeReq(http.MethodPost, "/api/save")
		rNative.Header.Set("Sec-Fetch-Mode", "   ") // whitespace-only ignored
		recNative := httptest.NewRecorder()
		okHandler.ServeHTTP(recNative, rNative)
		if recNative.Code != http.StatusOK {
			t.Fatalf("native non-browser POST expected 200, got %d %s", recNative.Code, recNative.Body.String())
		}

		// Native non-browser POST still enforces Host DNS-rebinding check
		rEvilHost := makeReq(http.MethodPost, "/api/save")
		rEvilHost.Host = "evil.example.com:8080"
		recEvilHost := httptest.NewRecorder()
		okHandler.ServeHTTP(recEvilHost, rEvilHost)
		if recEvilHost.Code != http.StatusForbidden || !strings.Contains(recEvilHost.Body.String(), "DNS_REBINDING_BLOCKED") {
			t.Fatalf("native POST with evil Host expected DNS_REBINDING_BLOCKED 403, got %d", recEvilHost.Code)
		}

		// Native non-browser POST still enforces loopback peer check
		rEvilPeer := makeReq(http.MethodPost, "/api/save")
		rEvilPeer.RemoteAddr = "203.0.113.10:5000"
		recEvilPeer := httptest.NewRecorder()
		okHandler.ServeHTTP(recEvilPeer, rEvilPeer)
		if recEvilPeer.Code != http.StatusForbidden || !strings.Contains(recEvilPeer.Body.String(), "NON_LOOPBACK_PEER") {
			t.Fatalf("native POST with non-loopback peer expected NON_LOOPBACK_PEER 403, got %d", recEvilPeer.Code)
		}

		// Request with any Sec-Fetch-* header is treated as a browser request requiring CSRF
		rSecFetch := makeReq(http.MethodPost, "/api/save")
		rSecFetch.Header.Set("Sec-Fetch-Mode", "cors")
		recSecFetch := httptest.NewRecorder()
		okHandler.ServeHTTP(recSecFetch, rSecFetch)
		if recSecFetch.Code != http.StatusForbidden || !strings.Contains(recSecFetch.Body.String(), "CSRF_INVALID") {
			t.Fatalf("Sec-Fetch-* POST without CSRF expected CSRF_INVALID 403, got %d", recSecFetch.Code)
		}
	})
}

func TestIsLoopbackRemoteAddr(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:8080",
		"127.0.0.1",
		"[::1]:443",
		"::1",
		"[::1]",
		"127.1.2.3:9000",
		"[::ffff:127.0.0.1]:54321",
		"::ffff:127.0.0.1",
		"[::ffff:127.0.0.1]",
	} {
		if !IsLoopbackRemoteAddr(addr) {
			t.Fatalf("expected IsLoopbackRemoteAddr(%q) == true", addr)
		}
	}
	for _, addr := range []string{
		"",
		"192.168.1.1:8080",
		"203.0.113.5",
		"[::ffff:192.168.1.1]:54321",
		"::ffff:10.0.0.1",
		"not-an-ip",
	} {
		if IsLoopbackRemoteAddr(addr) {
			t.Fatalf("expected IsLoopbackRemoteAddr(%q) == false", addr)
		}
	}
}

func TestGuard_IPv6BracketedHostAndMultiValueOriginReferer(t *testing.T) {
	g, err := New(
		WithCSRFToken("secret-tok"),
		WithAllowedOrigins("http://localhost:5173"),
		WithStrictReferer(true),
		WithAutoNativeBypass(true),
		WithRequireLoopbackPeer(true),
	)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Bracketed IPv6 Host ([::1] and [::1]:8080) with matching Same-Origin succeeds.
	for _, tc := range []struct {
		host   string
		origin string
	}{
		{"[::1]", "http://[::1]"},
		{"[::1]:8080", "http://[::1]:8080"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.Host = tc.host
		req.RemoteAddr = "[::1]:54321"
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("host=%q origin=%q expected 200, got %d %s", tc.host, tc.origin, rec.Code, rec.Body.String())
		}
	}

	// 2. Multi-value Origin headers (empty-first evil, valid+evil, conflicting valid) are all rejected.
	for _, origins := range [][]string{
		{"", "https://evil.com"},
		{"http://127.0.0.1:8080", "https://evil.com"},
		{"http://127.0.0.1:8080", "http://localhost:5173"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.Host = "127.0.0.1:8080"
		req.RemoteAddr = "127.0.0.1:54321"
		for _, o := range origins {
			req.Header.Add("Origin", o)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ORIGIN_MISMATCH") {
			t.Fatalf("Origin=%v expected ORIGIN_MISMATCH 403, got %d %s", origins, rec.Code, rec.Body.String())
		}
	}

	// 3. Multi-value Referer headers (empty-first evil, valid+evil) are rejected under strictReferer.
	for _, refs := range [][]string{
		{"", "https://evil.com/x"},
		{"http://127.0.0.1:8080/a", "https://evil.com/b"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.Host = "127.0.0.1:8080"
		req.RemoteAddr = "127.0.0.1:54321"
		for _, ref := range refs {
			req.Header.Add("Referer", ref)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ORIGIN_MISMATCH") {
			t.Fatalf("Referer=%v expected ORIGIN_MISMATCH 403, got %d %s", refs, rec.Code, rec.Body.String())
		}
	}

	// 4. WithAutoNativeBypass inspects ALL Origin and Referer header values (empty-first still detected as browser).
	for _, hdr := range []struct {
		name string
		val  string
	}{
		{"Origin", "http://127.0.0.1:8080"},
		{"Referer", "http://127.0.0.1:8080/app"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/save", nil)
		req.Host = "127.0.0.1:8080"
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Add(hdr.name, "")
		req.Header.Add(hdr.name, hdr.val)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CSRF_INVALID") {
			t.Fatalf("multi-value %s POST without CSRF expected CSRF_INVALID 403, got %d %s", hdr.name, rec.Code, rec.Body.String())
		}
	}
}

func TestGuard_ExemptPathsNormalizationAndSegmentBoundary(t *testing.T) {
	g, err := New(
		WithCSRFToken("secret-tok"),
		WithExemptPaths("/health", "health-alt/", "  ", "/health/..", "..", `/bad\path`, "/bad\x00path"),
	)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	newPost := func(rawTarget string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, rawTarget, nil)
		r.Host = "127.0.0.1:8080"
		r.RemoteAddr = "127.0.0.1:54321"
		return r
	}

	// Exact segment and child segment paths (including dot/double-slash cleanable forms and safe percent-encoded space) are exempt.
	for _, exemptTarget := range []string{
		"/health",
		"/health/",
		"/health/live",
		"/health/./live",
		"//health/live",
		"/health/a%20b",
		"/health-alt",
		"/health-alt/ready",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newPost(exemptTarget))
		if rec.Code != http.StatusOK {
			t.Fatalf("exempt target %q expected 200, got %d %s", exemptTarget, rec.Code, rec.Body.String())
		}
	}

	// Sibling prefixes, path traversal (raw, collapsing into exempt, and double-encoded), backslashes, control chars, and nil/empty URLs MUST enforce CSRF.
	for _, blockedTarget := range []string{
		"/health-admin",
		"/healthz",
		"/health/../admin",
		"/admin/../health",
		"/health/%2e%2e/admin",
		"/health/%252e%252e/admin",
		"/health/%255c../admin",
		"/health/a/../../admin",
		"/health-alt-evil",
		"/unrelated/route",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newPost(blockedTarget))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CSRF_INVALID") {
			t.Fatalf("non-exempt target %q expected CSRF_INVALID 403, got %d %s", blockedTarget, rec.Code, rec.Body.String())
		}
	}

	// Backslash path, control bytes, malformed RawPath escapes, and empty/nil URL paths fail closed to CSRF enforcement.
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.URL.Path = `/health\..\admin` },
		func(r *http.Request) { r.URL.Path = "/health/x\x00admin" },
		func(r *http.Request) { r.URL.Path = "/health/ok"; r.URL.RawPath = "/health/%2e%2e/admin" },
		func(r *http.Request) { r.URL.Path = "/health/ok"; r.URL.RawPath = "/health/../ok" },
		func(r *http.Request) { r.URL.Path = "/health/ok"; r.URL.RawPath = "/health/%ZZ" },
		func(r *http.Request) { r.URL.Path = "/health/ok"; r.URL.RawPath = "/health/%252fadmin" },
		func(r *http.Request) { r.URL.Path = "/health/ok"; r.URL.RawPath = "/health/a%20b" },
		func(r *http.Request) { r.URL.Path = "" },
		func(r *http.Request) { r.URL = nil },
	} {
		req := newPost("/health")
		mutate(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		wantCode := http.StatusForbidden
		if req.URL != nil && req.URL.RawPath == "/health/a%20b" {
			wantCode = http.StatusOK
		}
		if rec.Code != wantCode {
			t.Fatalf("mutated request (%+v) got %d %s, want %d", req.URL, rec.Code, rec.Body.String(), wantCode)
		}
	}

	// Explicit root exemption ("/") exempts all normalized paths.
	gRoot, err := New(WithCSRFToken("secret-tok"), WithExemptPaths("/"))
	if err != nil {
		t.Fatalf("New(root exempt) failed: %v", err)
	}
	recRoot := httptest.NewRecorder()
	gRoot.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recRoot, newPost("/any/path"))
	if recRoot.Code != http.StatusOK {
		t.Fatalf("root exempt expected 200, got %d", recRoot.Code)
	}
}
