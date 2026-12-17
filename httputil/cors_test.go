// SPDX-License-Identifier: MIT

package httputil_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/httputil"
	"github.com/stretchr/testify/assert"
)

func TestCORS_AllowedOrigins(t *testing.T) {
	cfg := httputil.DefaultCORSConfig("https://app.example.com", "*.sub.example.com", "https://api.test.com")
	mw := httputil.CORS(cfg)

	nextCalled := false
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	t.Run("exact match allowed", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("Origin", "https://app.example.com")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.True(t, nextCalled)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "https://app.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
		assert.Contains(t, rec.Header().Get("Access-Control-Allow-Methods"), "GET")
	})

	t.Run("wildcard suffix match allowed", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("Origin", "https://tenant.sub.example.com")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.True(t, nextCalled)
		assert.Equal(t, "https://tenant.sub.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	})

	t.Run("disallowed origin", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("Origin", "https://malicious.org")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.True(t, nextCalled)
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	})

	t.Run("no origin header", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.True(t, nextCalled)
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	})

	t.Run("preflight options request returns 204 without next", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodOptions, "/data", nil)
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.False(t, nextCalled, "preflight OPTIONS should not call downstream handler")
		assert.Equal(t, http.StatusNoContent, rec.Code)
		assert.Equal(t, "https://app.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "Origin, Access-Control-Request-Method, Access-Control-Request-Headers", rec.Header().Get("Vary"))
	})

	t.Run("non-preflight options passes through to next", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodOptions, "/data", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.True(t, nextCalled, "non-CORS OPTIONS must pass through")
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("star origin allowed without credentials sets star header", func(t *testing.T) {
		starCfg := httputil.DefaultCORSConfig("*")
		starCfg.AllowCredentials = false
		starMw := httputil.CORS(starCfg)
		starHandler := starMw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("Origin", "https://any.site.io")
		rec := httptest.NewRecorder()
		starHandler.ServeHTTP(rec, req)
		assert.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
		assert.Contains(t, rec.Header().Get("Access-Control-Allow-Methods"), "GET")
	})

	t.Run("wildcard with credentials does not reflect untrusted origin", func(t *testing.T) {
		cfg := httputil.CORSConfig{
			AllowedOrigins:   []string{"*"},
			AllowCredentials: true,
		}
		mw := httputil.CORS(cfg)
		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("Origin", "https://untrusted.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
	})

	t.Run("explicit origin with credentials reflects properly", func(t *testing.T) {
		cfg := httputil.CORSConfig{
			AllowedOrigins:   []string{"*", "https://trusted.com"},
			AllowCredentials: true,
		}
		mw := httputil.CORS(cfg)
		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("Origin", "https://trusted.com")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, "https://trusted.com", rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
	})

	t.Run("MaxAge and Vary merging on real preflight", func(t *testing.T) {
		maxCfg := httputil.DefaultCORSConfig("https://app.example.com")
		maxCfg.MaxAge = 600
		mw := httputil.CORS(maxCfg)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodOptions, "/data", nil)
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Access-Control-Request-Method", "DELETE")
		rec := httptest.NewRecorder()
		rec.Header().Set("Vary", "Accept-Encoding, , origin")

		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusNoContent, rec.Code)
		assert.Equal(t, "600", rec.Header().Get("Access-Control-Max-Age"))
		assert.Equal(t, "Accept-Encoding, origin, Access-Control-Request-Method, Access-Control-Request-Headers", rec.Header().Get("Vary"))
	})

	t.Run("multiple Origin headers rejected and config slice defensively cloned", func(t *testing.T) {
		origins := []string{"https://app.example.com"}
		cCfg := httputil.DefaultCORSConfig(origins...)
		cCfg.RejectDisallowedPreflight = true
		mw := httputil.CORS(cCfg)
		// Mutate caller slice after construction; must not affect middleware.
		origins[0] = "https://evil.example.com"

		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Original allowed origin still works despite caller mutation.
		reqOK := httptest.NewRequest(http.MethodGet, "/data", nil)
		reqOK.Header.Set("Origin", "https://app.example.com")
		recOK := httptest.NewRecorder()
		h.ServeHTTP(recOK, reqOK)
		assert.Equal(t, "https://app.example.com", recOK.Header().Get("Access-Control-Allow-Origin"))

		// Mutated evil origin rejected.
		reqMut := httptest.NewRequest(http.MethodGet, "/data", nil)
		reqMut.Header.Set("Origin", "https://evil.example.com")
		recMut := httptest.NewRecorder()
		h.ServeHTTP(recMut, reqMut)
		assert.Empty(t, recMut.Header().Get("Access-Control-Allow-Origin"))

		// Multiple Origin headers rejected on GET and preflight OPTIONS.
		reqMulti := httptest.NewRequest(http.MethodGet, "/data", nil)
		reqMulti.Header.Add("Origin", "https://app.example.com")
		reqMulti.Header.Add("Origin", "https://evil.example.com")
		recMulti := httptest.NewRecorder()
		h.ServeHTTP(recMulti, reqMulti)
		assert.Empty(t, recMulti.Header().Get("Access-Control-Allow-Origin"))

		reqMultiPre := httptest.NewRequest(http.MethodOptions, "/data", nil)
		reqMultiPre.Header.Add("Origin", "https://app.example.com")
		reqMultiPre.Header.Add("Origin", "https://evil.example.com")
		reqMultiPre.Header.Set("Access-Control-Request-Method", "POST")
		recMultiPre := httptest.NewRecorder()
		h.ServeHTTP(recMultiPre, reqMultiPre)
		assert.Equal(t, http.StatusForbidden, recMultiPre.Code)
		assert.Empty(t, recMultiPre.Header().Get("Access-Control-Allow-Origin"))
	})
}
