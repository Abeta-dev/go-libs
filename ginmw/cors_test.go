// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/httputil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCORS_WildcardHardeningAndCORSWithConfig(t *testing.T) {
	t.Run("wildcard star never reflects origin with credentials", func(t *testing.T) {
		r := newRouter(ginmw.CORS([]string{"*"}))
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Origin", "https://untrusted.example.org")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"))
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"))
	})

	t.Run("CORSWithConfig rejects star when AllowCredentials is true", func(t *testing.T) {
		cfg := httputil.CORSConfig{
			AllowedOrigins:   []string{"*"},
			AllowCredentials: true,
		}
		r := newRouter(ginmw.CORSWithConfig(cfg))
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Origin", "https://untrusted.example.org")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"))
	})

	t.Run("wildcard subdomain blocks http, path, and userinfo attacks", func(t *testing.T) {
		r := newRouter(ginmw.CORS([]string{"*.example.com"}))
		for _, bad := range []string{
			"http://sub.example.com",
			"https://evil.com/.example.com",
			"https://user@.example.com",
		} {
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			req.Header.Set("Origin", bad)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "should block %s", bad)
		}
	})

	t.Run("CORSWithConfig supports preview regex and RejectDisallowedPreflight", func(t *testing.T) {
		previewRe, err := httputil.HTTPSPreviewOriginPattern(`app-[a-z0-9-]+\.preview\.example\.com`)
		require.NoError(t, err)

		cfg := httputil.DefaultCORSConfig("https://console.example.com")
		cfg.AllowedOriginPatterns = []*regexp.Regexp{previewRe}
		cfg.RejectDisallowedPreflight = true

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Header("Vary", "Accept-Encoding, Origin")
			c.Next()
		})
		r.Use(ginmw.CORSWithConfig(cfg))
		r.Any("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		// Allowed preview origin
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Origin", "https://app-pr12.preview.example.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "https://app-pr12.preview.example.com", w.Header().Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
		assert.Len(t, w.Header().Values("Vary"), 1)

		// Disallowed preflight -> 403 and preserves Vary: Origin + preflight Vary headers
		preReq := httptest.NewRequest(http.MethodOptions, "/test", nil)
		preReq.Header.Set("Origin", "https://evil.example.net")
		preReq.Header.Set("Access-Control-Request-Method", "POST")
		preW := httptest.NewRecorder()
		r.ServeHTTP(preW, preReq)
		assert.Equal(t, http.StatusForbidden, preW.Code)
		assert.Empty(t, preW.Header().Get("Access-Control-Allow-Origin"))
		assert.Contains(t, preW.Header().Get("Vary"), "Origin")
		assert.Contains(t, preW.Header().Get("Vary"), "Access-Control-Request-Method")
		assert.Contains(t, preW.Header().Get("Vary"), "Access-Control-Request-Headers")

		// Origin: null is never allowed
		nullReq := httptest.NewRequest(http.MethodGet, "/test", nil)
		nullReq.Header.Set("Origin", "null")
		nullW := httptest.NewRecorder()
		r.ServeHTTP(nullW, nullReq)
		assert.Empty(t, nullW.Header().Get("Access-Control-Allow-Origin"))
		assert.Contains(t, nullW.Header().Get("Vary"), "Origin")
	})

	t.Run("disallowed origin on exact allowlist still emits Vary Origin", func(t *testing.T) {
		r := newRouter(ginmw.CORS([]string{"https://console.example.com"}))
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Origin", "https://evil.example.net")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "Origin", w.Header().Get("Vary"))
	})
}
