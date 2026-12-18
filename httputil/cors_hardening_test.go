// SPDX-License-Identifier: MIT

package httputil_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/abeta-dev/go-libs/httputil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCORS_WildcardHardeningAndPatterns(t *testing.T) {
	previewRe, err := httputil.HTTPSPreviewOriginPattern(`my-app-[a-z0-9-]+\.preview\.example\.com`)
	require.NoError(t, err)

	anchoredRe, err := httputil.HTTPSPreviewOriginPattern(`^pr-[0-9]+\.staging\.example\.org$`)
	require.NoError(t, err)

	cfg := httputil.DefaultCORSConfig("*.example.com", "*.", "*..bad.com")
	cfg.AllowedOriginPatterns = []*regexp.Regexp{nil, previewRe, anchoredRe}
	cfg.RejectDisallowedPreflight = true

	mw := httputil.CORS(cfg)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	allowedOrigins := []string{
		"https://app.example.com",
		"https://a.b.example.com",
		"https://sub.example.com:8443",
		"https://my-app-abc123.preview.example.com",
		"https://pr-42.staging.example.org",
	}
	for _, origin := range allowedOrigins {
		t.Run("allowed_"+origin, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api", nil)
			req.Header.Set("Origin", origin)
			rec := httptest.NewRecorder()
			rec.Header().Set("Vary", "Accept-Encoding, Origin")
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, origin, rec.Header().Get("Access-Control-Allow-Origin"))
			assert.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
			assert.Len(t, rec.Header().Values("Vary"), 1)
		})
	}

	blockedOrigins := []string{
		"null",
		"NULL",
		"http://app.example.com",
		"HTTPS://app.example.com",
		"https://evil.com/.example.com",
		"https://user@.example.com",
		"https://user:pass@app.example.com",
		"https://evil.com?.example.com",
		"https://evil.com#.example.com",
		"https://app.example.com?",
		"https://app.example.com#",
		"https://app.example.com:0",
		"https://app.example.com:99999",
		"https://evil%2f.example.com",
		"https://-bad.example.com",
		"https://bad-.example.com",
		"https://foo_bar.example.com",
		"https://" + string(make([]byte, 64)) + ".example.com",
		"https://notexample.com",
		"https://example.com",
		"https://.example.com",
		"https://a..example.com",
		"https://app.example.com:",
		"ftp://app.example.com",
		"https://[::1",
		"http://my-app-abc123.preview.example.com",
		"https://evil.com/my-app-abc123.preview.example.com",
	}
	for _, origin := range blockedOrigins {
		t.Run("blocked_"+origin, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api", nil)
			req.Header.Set("Origin", origin)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
			assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
			assert.Contains(t, rec.Header().Get("Vary"), "Origin")
		})
	}

	t.Run("null origin never allowed even if listed in AllowedOrigins", func(t *testing.T) {
		nullCfg := httputil.DefaultCORSConfig("null")
		allowed, isStar := httputil.MatchCORSOrigin("null", nullCfg)
		assert.False(t, allowed)
		assert.False(t, isStar)
	})

	t.Run("overlong DNS label rejected in wildcard subdomain", func(t *testing.T) {
		longLabel := "https://" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + ".example.com"
		allowed, _ := httputil.MatchCORSOrigin(longLabel, cfg)
		assert.False(t, allowed)
	})

	t.Run("originless request still receives Vary Origin for origin-restricted policy", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Header().Get("Vary"), "Origin")
	})

	t.Run("reject disallowed preflight returns 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api", nil)
		req.Header.Set("Origin", "https://evil.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	})

	t.Run("allowed preflight returns 204", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api", nil)
		req.Header.Set("Origin", "https://my-app-42.preview.example.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusNoContent, rec.Code)
		assert.Equal(t, "https://my-app-42.preview.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	})

	t.Run("multi-header empty-first Origin preflight rejected with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api", nil)
		req.Header.Add("Origin", "")
		req.Header.Add("Origin", "https://evil.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	})

	t.Run("blank-only Origin headers are not treated as preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api", nil)
		req.Header.Add("Origin", "")
		req.Header.Add("Origin", "   ")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})
}

func TestHTTPSPreviewOriginPattern_Errors(t *testing.T) {
	_, err := httputil.HTTPSPreviewOriginPattern("")
	assert.Error(t, err)

	_, err = httputil.HTTPSPreviewOriginPattern("   ^$  ")
	assert.Error(t, err)

	_, err = httputil.HTTPSPreviewOriginPattern("https://preview.example.com")
	assert.Error(t, err)

	_, err = httputil.HTTPSPreviewOriginPattern("user@preview.example.com")
	assert.Error(t, err)

	_, err = httputil.HTTPSPreviewOriginPattern("[unclosed")
	assert.Error(t, err)
}
