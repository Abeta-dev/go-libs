// SPDX-License-Identifier: MIT

package securityheaders_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/abeta-dev/go-libs/securityheaders"
)

func roundTrip(mw func(http.Handler) http.Handler) *httptest.ResponseRecorder {
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDefault_SetsAllHeaders(t *testing.T) {
	w := roundTrip(securityheaders.Default)

	hdr := w.Header()
	assert.Equal(t, "DENY", hdr.Get("X-Frame-Options"))
	assert.Equal(t, "nosniff", hdr.Get("X-Content-Type-Options"))
	assert.Equal(t, "0", hdr.Get("X-XSS-Protection"), "legacy XSS auditor must be turned off, not enabled")
	assert.Equal(t, "strict-origin-when-cross-origin", hdr.Get("Referrer-Policy"))
	assert.Contains(t, hdr.Get("Strict-Transport-Security"), "max-age=63072000")
	assert.Contains(t, hdr.Get("Strict-Transport-Security"), "includeSubDomains")
	assert.NotContains(t, hdr.Get("Strict-Transport-Security"), "preload", "preload must be opt-in")
	assert.NotEmpty(t, hdr.Get("Permissions-Policy"))
	assert.NotEmpty(t, hdr.Get("Content-Security-Policy"))
	assert.Equal(t, "no-store", hdr.Get("Cache-Control"))
	assert.Equal(t, "api", hdr.Get("Server"), "Server banner must be masked")
}

func TestNew_CustomServerName(t *testing.T) {
	mw := securityheaders.New(securityheaders.WithServerName("core-platform"))
	w := roundTrip(mw)
	assert.Equal(t, "core-platform", w.Header().Get("Server"))
}

func TestNew_CustomCSP(t *testing.T) {
	csp := "default-src 'self'; script-src 'self'"
	mw := securityheaders.New(securityheaders.WithCSP(csp))
	w := roundTrip(mw)
	assert.Equal(t, csp, w.Header().Get("Content-Security-Policy"))
}

func TestNew_CustomHSTSMaxAge(t *testing.T) {
	mw := securityheaders.New(securityheaders.WithHSTSMaxAge(31536000))
	w := roundTrip(mw)
	assert.Contains(t, w.Header().Get("Strict-Transport-Security"), "max-age=31536000")
}

func TestNew_CustomPermissionsPolicy(t *testing.T) {
	policy := "camera=()"
	mw := securityheaders.New(securityheaders.WithPermissionsPolicy(policy))
	w := roundTrip(mw)
	assert.Equal(t, policy, w.Header().Get("Permissions-Policy"))
}

func TestDefault_PropagatesResponseCode(t *testing.T) {
	h := securityheaders.Default(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	r := httptest.NewRequest("POST", "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	assert.Equal(t, http.StatusCreated, w.Code)
}

func TestNew_EmptyOptionsFallbackToDefault(t *testing.T) {
	mw := securityheaders.New(
		securityheaders.WithServerName(""),
		securityheaders.WithHSTSMaxAge(0),
		securityheaders.WithCSP(""),
		securityheaders.WithPermissionsPolicy(""),
	)
	w := roundTrip(mw)
	hdr := w.Header()
	assert.Equal(t, securityheaders.DefaultConfig.ServerName, hdr.Get("Server"))
	assert.Contains(t, hdr.Get("Strict-Transport-Security"), "max-age=63072000")
	assert.Equal(t, securityheaders.DefaultConfig.CSP, hdr.Get("Content-Security-Policy"))
	assert.Equal(t, securityheaders.DefaultConfig.PermissionsPolicy, hdr.Get("Permissions-Policy"))
}

func TestNew_DisableHSTSAndCustomCacheControl(t *testing.T) {
	t.Run("disable_hsts_and_sdui_cache_control", func(t *testing.T) {
		mw := securityheaders.New(
			nil,
			securityheaders.WithDisableHSTS(),
			securityheaders.WithCacheControl("private, no-cache"),
		)
		w := roundTrip(mw)
		hdr := w.Header()
		assert.Empty(t, hdr.Get("Strict-Transport-Security"))
		assert.Equal(t, "private, no-cache", hdr.Get("Cache-Control"))
		assert.Empty(t, hdr.Get("Pragma"))
	})

	t.Run("empty_cache_control_omits_headers", func(t *testing.T) {
		mw := securityheaders.New(
			securityheaders.WithDisableHSTS(),
			securityheaders.WithCacheControl(""),
		)
		w := roundTrip(mw)
		hdr := w.Header()
		assert.Empty(t, hdr.Get("Strict-Transport-Security"))
		assert.Empty(t, hdr.Get("Cache-Control"))
		assert.Empty(t, hdr.Get("Pragma"))
	})

	t.Run("empty_default_cache_control_fallback", func(t *testing.T) {
		orig := securityheaders.DefaultConfig.CacheControl
		securityheaders.DefaultConfig.CacheControl = ""
		defer func() { securityheaders.DefaultConfig.CacheControl = orig }()
		mw := securityheaders.New()
		w := roundTrip(mw)
		assert.Empty(t, w.Header().Get("Cache-Control"))
	})
}

func TestNew_WithCSPResolver(t *testing.T) {
	mw := securityheaders.New(
		securityheaders.WithCSP("default-src 'none'"),
		securityheaders.WithCSPResolver(func(r *http.Request) string {
			if r.URL.Path == "/docs" {
				return "default-src 'self'; style-src 'self'"
			}
			return ""
		}),
	)

	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	recDocs := httptest.NewRecorder()
	h.ServeHTTP(recDocs, httptest.NewRequest(http.MethodGet, "/docs", nil))
	assert.Equal(t, "default-src 'self'; style-src 'self'", recDocs.Header().Get("Content-Security-Policy"))

	recAPI := httptest.NewRecorder()
	h.ServeHTTP(recAPI, httptest.NewRequest(http.MethodGet, "/api", nil))
	assert.Equal(t, "default-src 'none'", recAPI.Header().Get("Content-Security-Policy"))
}

func TestNew_FrameOptionsCOOPHSTSOnlyOverHTTPSAndDisableXSS(t *testing.T) {
	t.Run("frame_options_resolver_sameorigin_and_omit", func(t *testing.T) {
		mw := securityheaders.New(
			securityheaders.WithFrameOptionsResolver(func(r *http.Request) string {
				if r.URL.Path == "/embed" {
					return ""
				}
				return "SAMEORIGIN"
			}),
			securityheaders.WithCOOP("same-origin"),
			securityheaders.WithDisableXSSProtection(),
		)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

		recEmbed := httptest.NewRecorder()
		h.ServeHTTP(recEmbed, httptest.NewRequest(http.MethodGet, "/embed", nil))
		assert.Empty(t, recEmbed.Header().Get("X-Frame-Options"))
		assert.Empty(t, recEmbed.Header().Get("X-XSS-Protection"))
		assert.Equal(t, "same-origin", recEmbed.Header().Get("Cross-Origin-Opener-Policy"))

		recOther := httptest.NewRecorder()
		h.ServeHTTP(recOther, httptest.NewRequest(http.MethodGet, "/app", nil))
		assert.Equal(t, "SAMEORIGIN", recOther.Header().Get("X-Frame-Options"))
	})

	t.Run("disable_frame_options_and_hsts_only_over_https", func(t *testing.T) {
		mw := securityheaders.New(
			securityheaders.WithDisableFrameOptions(),
			securityheaders.WithHSTSOnlyOverHTTPS(true),
		)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

		// Plain HTTP -> no HSTS, no X-Frame-Options
		recHTTP := httptest.NewRecorder()
		h.ServeHTTP(recHTTP, httptest.NewRequest(http.MethodGet, "/", nil))
		assert.Empty(t, recHTTP.Header().Get("X-Frame-Options"))
		assert.Empty(t, recHTTP.Header().Get("Strict-Transport-Security"))

		// Direct TLS -> emits HSTS
		reqTLS := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
		reqTLS.TLS = &tls.ConnectionState{}
		recTLS := httptest.NewRecorder()
		h.ServeHTTP(recTLS, reqTLS)
		assert.Contains(t, recTLS.Header().Get("Strict-Transport-Security"), "max-age=63072000")

		// Proxied X-Forwarded-Proto: https -> emits HSTS
		reqFwd := httptest.NewRequest(http.MethodGet, "/", nil)
		reqFwd.Header.Set("X-Forwarded-Proto", "https, http")
		recFwd := httptest.NewRecorder()
		h.ServeHTTP(recFwd, reqFwd)
		assert.Contains(t, recFwd.Header().Get("Strict-Transport-Security"), "max-age=63072000")

		// Nil request safely does not emit HSTS
		recNil := httptest.NewRecorder()
		h.ServeHTTP(recNil, nil)
		assert.Empty(t, recNil.Header().Get("Strict-Transport-Security"))

		// Multi-header X-Forwarded-Proto with empty leading header still detects https
		reqMulti := httptest.NewRequest(http.MethodGet, "/", nil)
		reqMulti.Header.Add("X-Forwarded-Proto", "   ")
		reqMulti.Header.Add("X-Forwarded-Proto", "https")
		recMulti := httptest.NewRecorder()
		h.ServeHTTP(recMulti, reqMulti)
		assert.Contains(t, recMulti.Header().Get("Strict-Transport-Security"), "max-age=63072000")

		// Negative HSTSMaxAge falls back to default & whitespace CacheControl omits header
		mwNeg := securityheaders.New(
			securityheaders.WithHSTSMaxAge(-5),
			securityheaders.WithCacheControl("   "),
		)
		recNeg := roundTrip(mwNeg)
		assert.Contains(t, recNeg.Header().Get("Strict-Transport-Security"), "max-age=63072000")
		assert.Empty(t, recNeg.Header().Get("Cache-Control"))
		assert.Empty(t, recNeg.Header().Get("Pragma"))
	})
}

func TestWithHSTSPreload(t *testing.T) {
	handler := securityheaders.New(securityheaders.WithHSTSPreload())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, "max-age=63072000; includeSubDomains; preload", rec.Header().Get("Strict-Transport-Security"))
}
