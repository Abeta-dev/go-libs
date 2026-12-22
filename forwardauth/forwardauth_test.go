// SPDX-License-Identifier: MIT

package forwardauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func testKey(seed byte) []byte {
	return bytes.Repeat([]byte{seed}, MinSecretLength)
}

type failingRand struct{}

func (failingRand) Read([]byte) (int, error) {
	return 0, errors.New("rand failure")
}

type stubRevocationChecker struct {
	tokenRevoked   bool
	tokenErr       error
	subjectRevoked bool
	subjectErr     error
	lastJTI        string
	lastSubject    string
	lastIssuedAt   time.Time
}

func (s *stubRevocationChecker) IsTokenRevoked(_ context.Context, jti string) (bool, error) {
	s.lastJTI = jti
	return s.tokenRevoked, s.tokenErr
}

func (s *stubRevocationChecker) IsSubjectRevokedBefore(_ context.Context, subject string, issuedAt time.Time) (bool, error) {
	s.lastSubject = subject
	s.lastIssuedAt = issuedAt
	return s.subjectRevoked, s.subjectErr
}

func TestNewHandlerConfigValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		cfg     Config
		wantErr error
	}{
		{name: "short secret", cfg: Config{Secret: []byte("short")}, wantErr: ErrWeakSecret},
		{name: "whitespace secret", cfg: Config{Secret: bytes.Repeat([]byte{' '}, 32)}, wantErr: ErrWeakSecret},
		{name: "all-zero secret", cfg: Config{Secret: make([]byte, 32)}, wantErr: ErrWeakSecret},
		{name: "weak previous secret", cfg: Config{Secret: testKey('a'), PreviousSecrets: [][]byte{[]byte("tiny")}}, wantErr: ErrWeakSecret},
		{name: "all-zero previous secret", cfg: Config{Secret: testKey('a'), PreviousSecrets: [][]byte{make([]byte, 32)}}, wantErr: ErrWeakSecret},
		{
			name: "non-host cookie relative path rejected",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "dev_sso", Path: "relative", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "__Host- without Secure",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Host-sso", Path: "/", Secure: false, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "__Host- without HttpOnly",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Host-sso", Path: "/", Secure: true, HttpOnly: false, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "__Host- wrong Path",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Host-sso", Path: "/obs", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "__Host- non-empty Domain",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Host-sso", Path: "/", Domain: "example.com", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "__Host- SameSite=None rejected",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Host-sso", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "lowercase __host- still enforces invariants",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__host-sso", Path: "/", Secure: false, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "__Secure- without Secure",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Secure-sso", Path: "/", Secure: false, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "SameSite=None without Secure",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "dev_sso", Path: "/", Secure: false, HttpOnly: true, SameSite: http.SameSiteNoneMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "unsupported SameSite",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "dev_sso", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSite(99)},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "invalid cookie name",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "bad;name", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "negative cookie TTL",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "__Host-sso", Path: "/", TTL: -time.Minute, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "semicolon in path",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "dev_sso", Path: "/;bad", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name: "space in domain",
			cfg: Config{
				Secret: testKey('a'),
				Cookie: CookieConfig{Name: "dev_sso", Path: "/", Domain: "bad domain", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode},
			},
			wantErr: ErrInvalidCookieConfig,
		},
		{
			name:    "invalid header name",
			cfg:     Config{Secret: testKey('a'), Headers: HeaderConfig{User: "Bad Header"}},
			wantErr: ErrInvalidHeaderConfig,
		},
		{
			name:    "protocol-relative redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "//evil.example/login"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "cleartext http redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "http://evil.example/login"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "javascript redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "javascript:alert(1)"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "backslash redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: `/\evil.example`},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "userinfo redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "https://user:pass@auth.example/login"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "empty host https redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "https:///login"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "hostless port-only https redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "https://:443/login"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "bidi override redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "/login\u202eevil"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "percent-encoded crlf redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "/login%0d%0aSet-Cookie:x=1"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "percent-encoded backslash redirect",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "/%5cevil.example"},
			wantErr: ErrInvalidRedirectURL,
		},
		{
			name:    "return url param without login redirect",
			cfg:     Config{Secret: testKey('a'), ReturnURLParam: "rd"},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "invalid return url param",
			cfg:     Config{Secret: testKey('a'), LoginRedirectURL: "/login", ReturnURLParam: "bad param"},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "invalid trusted proxy prefix",
			cfg:     Config{Secret: testKey('a'), TrustedProxies: []netip.Prefix{{}}},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "invalid allowed host",
			cfg:     Config{Secret: testKey('a'), AllowedHosts: []string{"bad host/path"}},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "excessive clock skew",
			cfg:     Config{Secret: testKey('a'), MaxClockSkew: MaxAllowedClockSkew + time.Second},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "invalid utf8 domain",
			cfg:     Config{Secret: testKey('a'), Domain: "bad\xffdomain"},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "bidi mark default role",
			cfg:     Config{Secret: testKey('a'), DefaultRole: "Admin\u200f"},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "blank internal auth secret",
			cfg:     Config{Secret: testKey('a'), InternalAuthSecret: "   "},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "invalid internal auth header",
			cfg:     Config{Secret: testKey('a'), InternalAuthSecret: "proxy-secret", InternalAuthHeader: "Bad\rHeader"},
			wantErr: ErrInvalidHeaderConfig,
		},
		{
			name:    "negative clock skew",
			cfg:     Config{Secret: testKey('a'), MaxClockSkew: -time.Second},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "whitespace domain",
			cfg:     Config{Secret: testKey('a'), Domain: "   "},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "control char domain",
			cfg:     Config{Secret: testKey('a'), Domain: "bad\ndomain"},
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "control char default role",
			cfg:     Config{Secret: testKey('a'), DefaultRole: "Admin\r\nX-Evil: 1"},
			wantErr: ErrInvalidConfig,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, err := NewHandler(tc.cfg)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("NewHandler() error = %v, want %v", err, tc.wantErr)
			}
			if h != nil {
				t.Fatalf("expected nil handler on error")
			}
		})
	}

	// Non-__Host- cookie defaults path/SameSite cleanly, and empty name in non-zero config defaults to __Host-sso.
	devH, err := NewHandler(Config{
		Secret:           testKey('a'),
		Cookie:           CookieConfig{Name: "dev_sso", Secure: false, HttpOnly: true},
		LoginRedirectURL: "https://auth.example.com/login",
		Domain:           "custom.forwardauth.v1",
	})
	if err != nil {
		t.Fatalf("dev NewHandler() error = %v", err)
	}
	devH.Close()

	strictH, err := NewHandler(Config{
		Secret: testKey('a'),
		Cookie: CookieConfig{Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode},
	})
	if err != nil {
		t.Fatalf("strict NewHandler() error = %v", err)
	}
	strictH.Close()
}

func TestHandlerSetClearCookieAndForwardAuthFlow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	rev := &stubRevocationChecker{}
	h, err := NewHandler(Config{
		Secret:      testKey('s'),
		Revocations: rev,
		DefaultRole: "Viewer",
		Headers:     HeaderConfig{User: "X-WEBAUTH-USER", Email: "X-WEBAUTH-EMAIL", Role: "X-WEBAUTH-ROLE"},
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	defer h.Close()

	// SetCookie writes hardened __Host- cookie and Cache-Control: no-store.
	rec := httptest.NewRecorder()
	err = h.SetCookie(rec, Session{
		Subject: "ops-user",
		Email:   "ops@example.com",
	})
	if err != nil {
		t.Fatalf("SetCookie() error = %v", err)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("SetCookie security headers missing: %+v", rec.Header())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	ck := cookies[0]
	if ck.Name != DefaultCookieName || ck.Path != "/" || ck.Domain != "" || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.MaxAge <= 0 {
		t.Fatalf("unexpected cookie attributes: %+v", ck)
	}

	// ServeHTTP strips spoofed incoming headers, verifies cookie + revocations, emits sanitized X-WEBAUTH-* headers.
	req := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	req.Header.Set("X-WEBAUTH-USER", "spoofed-root")
	req.Header.Set("X-WEBAUTH-EMAIL", "spoofed@evil.example")
	req.Header.Set("X-WEBAUTH-ROLE", "SuperAdmin")
	req.AddCookie(ck)

	authRec := httptest.NewRecorder()
	authRec.Header().Set("X-WEBAUTH-ROLE", "PreExistingStale")
	h.ServeHTTP(authRec, req)
	if authRec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP status = %d, want 200", authRec.Code)
	}
	if authRec.Header().Get("Cache-Control") != "no-store" ||
		authRec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(authRec.Header().Get("Vary"), "Cookie") {
		t.Fatalf("ServeHTTP security headers missing: %+v", authRec.Header())
	}
	if req.Header.Get("X-WEBAUTH-USER") != "" || req.Header.Get("X-WEBAUTH-EMAIL") != "" || req.Header.Get("X-WEBAUTH-ROLE") != "" {
		t.Fatalf("expected spoofed request headers to be stripped")
	}
	if authRec.Header().Get("X-WEBAUTH-USER") != "ops-user" ||
		authRec.Header().Get("X-WEBAUTH-EMAIL") != "ops@example.com" ||
		authRec.Header().Get("X-WEBAUTH-ROLE") != "Viewer" {
		t.Fatalf("unexpected identity headers: %+v", authRec.Header())
	}
	if rev.lastJTI == "" || rev.lastSubject != "ops-user" || !rev.lastIssuedAt.Equal(now) {
		t.Fatalf("revocation checker not invoked with expected session: %+v", rev)
	}

	// ClearCookie expires cookie with exact __Host- attributes and security headers.
	clearRec := httptest.NewRecorder()
	h.ClearCookie(clearRec)
	if clearRec.Header().Get("Cache-Control") != "no-store" || clearRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("ClearCookie security headers missing: %+v", clearRec.Header())
	}
	cleared := clearRec.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge != -1 || !cleared[0].Secure || !cleared[0].HttpOnly || cleared[0].Path != "/" {
		t.Fatalf("unexpected ClearCookie output: %+v", cleared)
	}
}

func TestHandlerSpoofedHeaderStrippingOnFailureAndFailClosedRevocation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	rev := &stubRevocationChecker{}
	h, err := NewHandler(Config{
		Secret:           testKey('r'),
		Revocations:      rev,
		LoginRedirectURL: "/admin/login",
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	defer h.Close()

	val, err := h.Sign(Session{JTI: "jti-1", Subject: "admin", Email: "a@example.com", Role: "Admin"})
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}

	newReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
		r.Header.Set("X-WEBAUTH-USER", "spoofed")
		r.Header.Set("X-WEBAUTH-EMAIL", "spoofed@evil")
		r.Header.Set("X-WEBAUTH-ROLE", "Admin")
		r.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: val})
		return r
	}

	// 1. Token revocation checker error -> ALWAYS 401 (never redirect, fail-closed!).
	rev.tokenErr = errors.New("redis down")
	rec := httptest.NewRecorder()
	req := newReq()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("token revocation error status = %d, want 401", rec.Code)
	}
	if rec.Header().Get("X-WEBAUTH-USER") != "" || req.Header.Get("X-WEBAUTH-USER") != "" {
		t.Fatalf("spoofed header leaked on token revocation error")
	}

	// 2. Subject revocation checker error -> ALWAYS 401 (never redirect, fail-closed!).
	rev.tokenErr = nil
	rev.subjectErr = errors.New("db timeout")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, newReq())
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("subject revocation error status = %d, want 401", rec.Code)
	}

	// 3. Confirmed token revocation -> 302 redirect when LoginRedirectURL configured.
	rev.subjectErr = nil
	rev.tokenRevoked = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, newReq())
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("revoked token redirect = (%d, %q), want (302, /admin/login)", rec.Code, rec.Header().Get("Location"))
	}

	// 4. Confirmed subject revocation -> 302 redirect.
	rev.tokenRevoked = false
	rev.subjectRevoked = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, newReq())
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("revoked subject redirect = (%d, %q), want (302, /admin/login)", rec.Code, rec.Header().Get("Location"))
	}

	// 5. Missing cookie without LoginRedirectURL -> 401.
	noRedir, _ := NewHandler(Config{Secret: testKey('r'), Now: func() time.Time { return now }})
	rec = httptest.NewRecorder()
	noRedir.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing cookie without redirect status = %d, want 401", rec.Code)
	}
}

func TestHandlerCRLFRejectionKeyRotationAndInternalSecret(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	oldKey := testKey('1')
	newKey := testKey('2')

	oldH, err := NewHandler(Config{Secret: oldKey, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("old NewHandler() error = %v", err)
	}
	oldCookie, err := oldH.Sign(Session{JTI: "jti-rot", Subject: "ops", Role: "Admin"})
	if err != nil {
		t.Fatalf("old Sign() error = %v", err)
	}

	var allowAuth bool
	h, err := NewHandler(Config{
		Secret:             newKey,
		PreviousSecrets:    [][]byte{oldKey},
		InternalAuthSecret: "internal-proxy-token",
		Authorize:          func(_ context.Context, _ Session) bool { return allowAuth },
		MaxClockSkew:       10 * time.Second,
		Now:                func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("rotated NewHandler() error = %v", err)
	}

	// Reject CR/LF in Session fields during Sign.
	for _, bad := range []Session{
		{Subject: ""},
		{Subject: "admin\r\nX-Injected: 1"},
		{Subject: "admin", Email: "a\nb@example.com"},
		{Subject: "admin", Role: "Admin\r"},
		{Subject: "admin", JTI: "jti\x00"},
		{Subject: "admin", IssuedAt: now, ExpiresAt: now},
		{Subject: "admin", IssuedAt: time.Unix(-5, 0).UTC(), ExpiresAt: now},
		{Subject: strings.Repeat("x", MaxCookieLength)},
	} {
		if _, err := h.Sign(bad); !errors.Is(err, ErrInvalidSession) {
			t.Fatalf("Sign(%+v) error = %v, want ErrInvalidSession", bad, err)
		}
	}

	// Reject validly-signed forged cookie carrying CR/LF in subject/email/role!
	signForged := func(payload string) string {
		b64 := base64.RawURLEncoding.EncodeToString([]byte(payload))
		tag := computeCookieMAC(newKey, DefaultDomain, DefaultCookieName, b64)
		return b64 + "." + base64.RawURLEncoding.EncodeToString(tag[:])
	}
	crlfCookie := signForged(`{"jti":"j1","sub":"admin\r\nX-Evil: 1","iat":1781532000000,"exp":1781535600000}`)
	if _, err := h.Verify(crlfCookie); !errors.Is(err, ErrInvalidCookie) {
		t.Fatalf("Verify(crlfCookie) error = %v, want ErrInvalidCookie", err)
	}
	reqCRLF := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqCRLF.Header.Set(DefaultInternalAuthHeader, "internal-proxy-token")
	reqCRLF.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: crlfCookie})
	recCRLF := httptest.NewRecorder()
	h.ServeHTTP(recCRLF, reqCRLF)
	if recCRLF.Code != http.StatusUnauthorized || recCRLF.Header().Get("X-WEBAUTH-USER") != "" {
		t.Fatalf("CRLF cookie should fail with 401 and zero headers, got %d %+v", recCRLF.Code, recCRLF.Header())
	}

	// Internal proxy secret missing / wrong / duplicate -> 401.
	reqNoSec := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqNoSec.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: oldCookie})
	if _, err := h.VerifyRequest(reqNoSec); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("missing internal secret error = %v, want ErrUnauthorized", err)
	}
	if _, err := h.VerifyRequest(nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("nil request with internal secret error = %v, want ErrUnauthorized", err)
	}

	// Authorize callback returning false -> 401.
	reqAuth := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqAuth.Header.Set(DefaultInternalAuthHeader, "internal-proxy-token")
	reqAuth.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: oldCookie})
	if _, err := h.VerifyRequest(reqAuth); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Authorize=false error = %v, want ErrUnauthorized", err)
	}

	// Authorize=true accepts rotated previous-key cookie and emits X-WEBAUTH-ROLE from session.
	allowAuth = true
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqAuth)
	if recOK.Code != http.StatusOK || recOK.Header().Get("X-WEBAUTH-ROLE") != "Admin" {
		t.Fatalf("rotated Verify status=%d role=%q", recOK.Code, recOK.Header().Get("X-WEBAUTH-ROLE"))
	}

	// Duplicate session cookies rejected fail-closed.
	reqDup := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqDup.Header.Set(DefaultInternalAuthHeader, "internal-proxy-token")
	reqDup.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: oldCookie})
	reqDup.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: oldCookie})
	if _, err := h.VerifyRequest(reqDup); !errors.Is(err, ErrDuplicateCookie) {
		t.Fatalf("duplicate cookie error = %v, want ErrDuplicateCookie", err)
	}

	// Empty cookie value rejected as ErrMissingCookie.
	reqEmptyVal := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqEmptyVal.Header.Set(DefaultInternalAuthHeader, "internal-proxy-token")
	reqEmptyVal.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: ""})
	if _, err := h.VerifyRequest(reqEmptyVal); !errors.Is(err, ErrMissingCookie) {
		t.Fatalf("empty cookie value error = %v, want ErrMissingCookie", err)
	}
}

func TestHandlerEdgeCasesNilClosedAndConcurrency(t *testing.T) {
	t.Parallel()

	baseNow := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	curNow := baseNow
	sec := testKey('x')
	h, err := NewHandler(Config{Secret: sec, Now: func() time.Time { return curNow }})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	// Nil handler and nil response writer safety.
	if isHTTPToken("") {
		t.Fatalf("isHTTPToken(\"\") = true, want false")
	}
	var nilH *Handler
	nilH.Close()
	nilH.ClearCookie(httptest.NewRecorder())
	h.ClearCookie(nil)
	h.ServeHTTP(nil, nil)
	recNilH := httptest.NewRecorder()
	nilH.ServeHTTP(recNilH, nil)
	if recNilH.Code != http.StatusUnauthorized {
		t.Fatalf("nil handler ServeHTTP status = %d, want 401", recNilH.Code)
	}
	if _, err := nilH.Sign(Session{Subject: "u"}); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("nil Sign error = %v", err)
	}
	if _, err := nilH.Verify("v"); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("nil Verify error = %v", err)
	}
	if err := nilH.SetCookie(httptest.NewRecorder(), Session{Subject: "u"}); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("nil SetCookie error = %v", err)
	}
	if err := h.SetCookie(nil, Session{Subject: "u"}); !errors.Is(err, ErrNilResponseWriter) {
		t.Fatalf("SetCookie(nil) error = %v", err)
	}
	if _, err := nilH.VerifyRequest(nil); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("nil VerifyRequest error = %v", err)
	}
	if _, err := h.VerifyRequest(nil); !errors.Is(err, ErrMissingCookie) {
		t.Fatalf("VerifyRequest(nil) error = %v, want ErrMissingCookie", err)
	}

	// SetCookie rejects already-expired session and invalid session.
	if err := h.SetCookie(httptest.NewRecorder(), Session{Subject: ""}); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("SetCookie invalid session error = %v", err)
	}
	if err := h.SetCookie(httptest.NewRecorder(), Session{
		Subject:   "u",
		IssuedAt:  baseNow.Add(-2 * time.Hour),
		ExpiresAt: baseNow.Add(-time.Hour),
	}); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("SetCookie expired session error = %v", err)
	}

	// Rand failure and marshal failure.
	failRandH, _ := NewHandler(Config{Secret: sec, RandReader: failingRand{}, Now: func() time.Time { return curNow }})
	if _, err := failRandH.Sign(Session{Subject: "u"}); err == nil {
		t.Fatalf("expected error on failing rand reader")
	}
	failMarshalH, _ := NewHandler(Config{Secret: sec, Now: func() time.Time { return curNow }})
	failMarshalH.marshalFn = func(any) ([]byte, error) { return nil, errors.New("boom") }
	if _, err := failMarshalH.Sign(Session{Subject: "u", JTI: "j1"}); err == nil {
		t.Fatalf("expected error on failing marshalFn")
	}

	// Verify malformed cookies, expiry, future iat, bad base64/json/fields.
	for _, bad := range []string{
		"",
		strings.Repeat("a", MaxCookieLength+1),
		"a\nb." + strings.Repeat("A", 43),
		"nodot",
		".tag",
		"body.",
		"a.b.c",
		"body.short",
		"body." + strings.Repeat("!", 43),
		"body." + strings.Repeat("A", 43),
	} {
		if _, err := h.Verify(bad); !errors.Is(err, ErrInvalidCookie) {
			t.Fatalf("Verify(%q) error = %v, want ErrInvalidCookie", bad, err)
		}
	}
	signRaw := func(body string) string {
		tag := computeCookieMAC(sec, DefaultDomain, DefaultCookieName, body)
		return body + "." + base64.RawURLEncoding.EncodeToString(tag[:])
	}
	for _, forged := range []string{
		signRaw("!!!not-base64!!!"),
		signRaw(base64.RawURLEncoding.EncodeToString([]byte("{bad-json"))),
		signRaw(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"","sub":"u","iat":1000,"exp":2000}`))),
	} {
		if _, err := h.Verify(forged); !errors.Is(err, ErrInvalidCookie) {
			t.Fatalf("Verify(forged) error = %v, want ErrInvalidCookie", err)
		}
	}

	// Expiry & future iat.
	tok, err := h.Sign(Session{Subject: "u1", IssuedAt: baseNow, ExpiresAt: baseNow.Add(time.Minute)})
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	curNow = baseNow.Add(-time.Second)
	if _, err := h.Verify(tok); !errors.Is(err, ErrInvalidCookie) {
		t.Fatalf("future iat error = %v, want ErrInvalidCookie", err)
	}
	curNow = baseNow.Add(time.Minute)
	if _, err := h.Verify(tok); !errors.Is(err, ErrExpiredCookie) {
		t.Fatalf("expired error = %v, want ErrExpiredCookie", err)
	}
	curNow = baseNow

	// Concurrent Sign/Verify/Close under -race.
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 20 {
				v, err := h.Sign(Session{Subject: "u"})
				if err == nil {
					_, _ = h.Verify(v)
				}
				if id == 11 {
					h.Close()
				}
			}
		}(i)
	}
	wg.Wait()

	// Closed handler checks.
	if _, err := h.Sign(Session{Subject: "u"}); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("closed Sign error = %v", err)
	}
	if _, err := h.Verify(tok); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("closed Verify error = %v", err)
	}
	if err := h.SetCookie(httptest.NewRecorder(), Session{Subject: "u"}); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("closed SetCookie error = %v", err)
	}
	if _, err := h.VerifyRequest(httptest.NewRequest(http.MethodGet, "/", nil)); !errors.Is(err, ErrHandlerClosed) {
		t.Fatalf("closed VerifyRequest error = %v", err)
	}
}

func TestHandlerTrustedProxiesAllowedHostsReturnURIAndZeroClock(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	sec := testKey('p')
	h, err := NewHandler(Config{
		Secret:           sec,
		TrustedProxies:   []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("10.0.0.0/8")},
		AllowedHosts:     []string{"Obs.Example.com", "admin.example.com:8443"},
		LoginRedirectURL: "https://auth.example.com/login?mode=sso",
		ReturnURLParam:   "rd",
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	defer h.Close()

	// SanitizeReturnURI edge cases.
	for _, good := range []string{"/", "/grafana/d/abc?orgId=1#panel", "/obs/logs"} {
		if got, ok := SanitizeReturnURI(good); !ok || got != good {
			t.Fatalf("SanitizeReturnURI(%q) = (%q, %v), want valid", good, got, ok)
		}
	}
	for _, bad := range []string{
		"",
		strings.Repeat("/a", maxReturnURILength),
		"//evil.example/steal",
		`/\evil.example`,
		"https://evil.example/p",
		"javascript:alert(1)",
		"/bad path",
		"/bad\r\nheader",
		"/bad\u202epath",
		"/bad%0d%0a",
		"/bad%0D%0A",
		"/bad%00",
		"/bad%5cevil",
		"/%2f/evil.example",
		"/%zz",
		"relative/path",
	} {
		if got, ok := SanitizeReturnURI(bad); ok || got != "" {
			t.Fatalf("SanitizeReturnURI(%q) = (%q, %v), want rejected", bad, got, ok)
		}
	}
	if _, err := validateRedirectURL("/%zz"); !errors.Is(err, ErrInvalidRedirectURL) {
		t.Fatalf("validateRedirectURL invalid relative err = %v", err)
	}
	if _, ok := normalizeHost(":443"); ok {
		t.Fatal("normalizeHost(:443) must fail")
	}
	if _, ok := normalizeHost("bad@host"); ok {
		t.Fatal("normalizeHost(bad@host) must fail")
	}
	if _, ok := normalizeHost("host:badport"); ok {
		t.Fatal("normalizeHost(host:badport) must fail")
	}
	if _, ok := parseRemoteIP(""); ok {
		t.Fatal("parseRemoteIP empty must fail")
	}
	if _, ok := parseRemoteIP("not-an-ip"); ok {
		t.Fatal("parseRemoteIP invalid must fail")
	}

	val, err := h.Sign(Session{Subject: "ops", Role: "Admin"})
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}

	// Untrusted proxy IP -> 401.
	reqUntrusted := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqUntrusted.RemoteAddr = "203.0.113.9:4321"
	reqUntrusted.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: val})
	if _, err := h.VerifyRequest(reqUntrusted); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("untrusted proxy err = %v, want ErrUnauthorized", err)
	}
	if _, err := h.VerifyRequest(nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("nil req with trusted proxy err = %v, want ErrUnauthorized", err)
	}
	reqBadAddr := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqBadAddr.RemoteAddr = "invalid-addr"
	if _, err := h.VerifyRequest(reqBadAddr); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("invalid remote addr err = %v, want ErrUnauthorized", err)
	}

	// Trusted IPv4-mapped IPv6 proxy with poisoned / duplicate / disallowed X-Forwarded-Host -> 401.
	reqBadHost := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqBadHost.RemoteAddr = "[::ffff:127.0.0.1]:50000"
	reqBadHost.Header.Set("X-Forwarded-Host", "evil.example.com")
	reqBadHost.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: val})
	if _, err := h.VerifyRequest(reqBadHost); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("disallowed X-Forwarded-Host err = %v, want ErrUnauthorized", err)
	}
	reqDupHost := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqDupHost.RemoteAddr = "127.0.0.1:50000"
	reqDupHost.Header.Add("X-Forwarded-Host", "obs.example.com")
	reqDupHost.Header.Add("X-Forwarded-Host", "evil.example.com")
	if _, err := h.VerifyRequest(reqDupHost); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("duplicate X-Forwarded-Host err = %v, want ErrUnauthorized", err)
	}
	reqMalformedHost := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqMalformedHost.RemoteAddr = "127.0.0.1:50000"
	reqMalformedHost.Header.Set("X-Forwarded-Host", "obs.example.com, evil.com")
	if _, err := h.VerifyRequest(reqMalformedHost); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("comma X-Forwarded-Host err = %v, want ErrUnauthorized", err)
	}

	// Nil request against AllowedHosts-only handler -> ErrUnauthorized.
	hostOnlyH, err := NewHandler(Config{Secret: sec, AllowedHosts: []string{"obs.example.com"}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("hostOnly NewHandler error = %v", err)
	}
	if _, err := hostOnlyH.VerifyRequest(nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("nil req with allowed hosts err = %v, want ErrUnauthorized", err)
	}

	// Trusted proxy + allowed host + valid cookie -> 200 OK.
	reqValid := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqValid.RemoteAddr = "10.1.2.3:8080"
	reqValid.Header.Set("X-Forwarded-Host", "OBS.EXAMPLE.COM")
	reqValid.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: val})
	recValid := httptest.NewRecorder()
	h.ServeHTTP(recValid, reqValid)
	if recValid.Code != http.StatusOK {
		t.Fatalf("trusted proxy valid status = %d, want 200", recValid.Code)
	}

	// Missing cookie with safe X-Forwarded-Uri -> 302 with encoded rd=.
	reqSafeRD := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	reqSafeRD.RemoteAddr = "127.0.0.1:1234"
	reqSafeRD.Header.Set("X-Forwarded-Uri", "/grafana/dash?a=1")
	recSafeRD := httptest.NewRecorder()
	h.ServeHTTP(recSafeRD, reqSafeRD)
	if recSafeRD.Code != http.StatusFound || recSafeRD.Header().Get("Location") != "https://auth.example.com/login?mode=sso&rd=%2Fgrafana%2Fdash%3Fa%3D1" {
		t.Fatalf("safe rd redirect = (%d, %q)", recSafeRD.Code, recSafeRD.Header().Get("Location"))
	}

	// Hostile / duplicate / missing X-Forwarded-Uri falls back cleanly to bare LoginRedirectURL.
	for _, xfu := range [][]string{nil, {"//evil.example/p"}, {"/a", "/b"}} {
		reqHostile := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
		reqHostile.RemoteAddr = "127.0.0.1:1234"
		for _, v := range xfu {
			reqHostile.Header.Add("X-Forwarded-Uri", v)
		}
		recHostile := httptest.NewRecorder()
		h.ServeHTTP(recHostile, reqHostile)
		if recHostile.Code != http.StatusFound || recHostile.Header().Get("Location") != "https://auth.example.com/login?mode=sso" {
			t.Fatalf("hostile X-Forwarded-Uri %v redirect = (%d, %q)", xfu, recHostile.Code, recHostile.Header().Get("Location"))
		}
	}
	if got := h.buildRedirectLocation(nil); got != "https://auth.example.com/login?mode=sso" {
		t.Fatalf("buildRedirectLocation(nil) = %q", got)
	}

	// Far-future MaxAge clamps to math.MaxInt32 and sub-second clamps to 1.
	if got := clampMaxAgeSeconds(500 * time.Millisecond); got != 1 {
		t.Fatalf("clampMaxAgeSeconds(500ms) = %d, want 1", got)
	}
	if got := clampMaxAgeSeconds(time.Duration(1 << 62)); got != 2147483647 {
		t.Fatalf("clampMaxAgeSeconds(huge) = %d, want MaxInt32", got)
	}

	// Zero-clock fails closed on SetCookie and Verify.
	zeroH, err := NewHandler(Config{Secret: sec, Now: func() time.Time { return time.Time{} }})
	if err != nil {
		t.Fatalf("zeroH NewHandler error = %v", err)
	}
	if err := zeroH.SetCookie(httptest.NewRecorder(), Session{Subject: "ops"}); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("zero-clock SetCookie err = %v, want ErrInvalidSession", err)
	}
	if _, err := zeroH.Verify(val); !errors.Is(err, ErrInvalidCookie) {
		t.Fatalf("zero-clock Verify err = %v, want ErrInvalidCookie", err)
	}
	if _, err := zeroH.Sign(Session{Subject: "ops"}); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("zero-clock Sign err = %v, want ErrInvalidSession", err)
	}
}

func FuzzVerifyCookie(f *testing.F) {
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	h, err := NewHandler(Config{Secret: testKey('f'), Now: func() time.Time { return now }})
	if err != nil {
		f.Fatal(err)
	}
	valid, err := h.Sign(Session{Subject: "ops", Email: "ops@example.com", Role: "Admin"})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid)
	f.Add("invalid.cookie")
	f.Add("")

	f.Fuzz(func(t *testing.T, raw string) {
		s, err := h.Verify(raw)
		if err == nil {
			if s.Subject == "" || s.JTI == "" || hasControlChar(s.Subject) || hasControlChar(s.Email) || hasControlChar(s.Role) {
				t.Fatalf("verified unsafe session: %+v", s)
			}
		}
	})
}
