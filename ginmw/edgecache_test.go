// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/gin-gonic/gin"
)

func TestEdgeCache_DefaultsAndClamp(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Header("Pragma", "no-cache")
		c.Header("X-Existing", "preserved")
		c.Writer.Header().Add("Vary", "User-Agent, origin")
		c.Next()
	})
	r.GET("/cached", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/zero", ginmw.EdgeCache(0), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/negative", ginmw.EdgeCache(-15), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cached", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, s-maxage=60, stale-while-revalidate=120" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("Pragma"); got != "" {
		t.Fatalf("expected Pragma removed, got %q", got)
	}
	if got := rec.Header().Get("X-Existing"); got != "preserved" {
		t.Fatalf("expected X-Existing preserved, got %q", got)
	}
	if got := rec.Header().Get("Vary"); got != "User-Agent, origin, Accept-Encoding" {
		t.Fatalf("Vary = %q, want %q", got, "User-Agent, origin, Accept-Encoding")
	}

	for _, path := range []string{"/zero", "/negative"} {
		recClamp := httptest.NewRecorder()
		r.ServeHTTP(recClamp, httptest.NewRequest(http.MethodGet, path, nil))
		if got := recClamp.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", path, got)
		}
		if got := recClamp.Header().Get("Pragma"); got != "" {
			t.Fatalf("%s expected Pragma removed, got %q", path, got)
		}
		if got := recClamp.Header().Get("X-Existing"); got != "preserved" {
			t.Fatalf("%s expected X-Existing preserved, got %q", path, got)
		}
	}
}

func TestEdgeCacheWithConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/custom", ginmw.EdgeCacheWithConfig(ginmw.EdgeCacheConfig{
		MaxAge:               120,
		StaleWhileRevalidate: 30,
		Vary:                 []string{"Accept-Encoding", "X-Tenant-ID", " "},
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.GET("/default-vary-no-swr", ginmw.EdgeCacheWithConfig(ginmw.EdgeCacheConfig{
		MaxAge: 45,
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.GET("/blank-vary", ginmw.EdgeCacheWithConfig(ginmw.EdgeCacheConfig{
		MaxAge: 30,
		Vary:   []string{"   "},
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom", nil))
	if got := rec.Header().Get("Cache-Control"); got != "public, s-maxage=120, stale-while-revalidate=30" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("Vary"); got != "Accept-Encoding, X-Tenant-ID" {
		t.Fatalf("Vary = %q", got)
	}

	recDefault := httptest.NewRecorder()
	r.ServeHTTP(recDefault, httptest.NewRequest(http.MethodGet, "/default-vary-no-swr", nil))
	if got := recDefault.Header().Get("Cache-Control"); got != "public, s-maxage=45" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := recDefault.Header().Get("Vary"); got != "Accept-Encoding, Origin" {
		t.Fatalf("Vary = %q", got)
	}

	recBlank := httptest.NewRecorder()
	r.ServeHTTP(recBlank, httptest.NewRequest(http.MethodGet, "/blank-vary", nil))
	if got := recBlank.Header().Get("Vary"); got != "" {
		t.Fatalf("expected empty Vary for blank entries, got %q", got)
	}
}

func TestEdgeCache_SafetyGuardsAndWriterPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/err500", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.JSON(http.StatusInternalServerError, gin.H{"err": "boom"})
	})
	r.GET("/cookie", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.SetCookie("sid", "secret", 3600, "/", "", true, true)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.POST("/mutate", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.String(http.StatusOK, "created")
	})
	r.GET("/status-only", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.Status(http.StatusNotModified)
	})
	r.GET("/write-now", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.Status(http.StatusOK)
		c.Writer.WriteHeaderNow()
	})
	r.GET("/write-string", ginmw.EdgeCache(60), func(c *gin.Context) {
		_, _ = c.Writer.WriteString("hello")
		_, _ = c.Writer.WriteString(" world")
	})
	r.GET("/noop", ginmw.EdgeCache(math.MaxInt), func(_ *gin.Context) {})

	// 500 error clamped to no-store
	rec500 := httptest.NewRecorder()
	r.ServeHTTP(rec500, httptest.NewRequest(http.MethodGet, "/err500", nil))
	if got := rec500.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("500 Cache-Control = %q, want no-store", got)
	}

	// Set-Cookie clamped to no-store
	recCookie := httptest.NewRecorder()
	r.ServeHTTP(recCookie, httptest.NewRequest(http.MethodGet, "/cookie", nil))
	if got := recCookie.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Set-Cookie Cache-Control = %q, want no-store", got)
	}

	// Authorization request clamped to no-store
	reqAuth := httptest.NewRequest(http.MethodGet, "/write-string", nil)
	reqAuth.Header.Set("Authorization", "Bearer tok")
	recAuth := httptest.NewRecorder()
	r.ServeHTTP(recAuth, reqAuth)
	if got := recAuth.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Authorization Cache-Control = %q, want no-store", got)
	}

	// POST request clamped to no-store
	recPost := httptest.NewRecorder()
	r.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/mutate", nil))
	if got := recPost.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST Cache-Control = %q, want no-store", got)
	}

	// 304 Not Modified remains cacheable
	rec304 := httptest.NewRecorder()
	r.ServeHTTP(rec304, httptest.NewRequest(http.MethodGet, "/status-only", nil))
	if got := rec304.Header().Get("Cache-Control"); got != "public, s-maxage=60, stale-while-revalidate=120" {
		t.Fatalf("304 Cache-Control = %q", got)
	}

	// WriteHeaderNow path
	recNow := httptest.NewRecorder()
	r.ServeHTTP(recNow, httptest.NewRequest(http.MethodGet, "/write-now", nil))
	if got := recNow.Header().Get("Cache-Control"); got != "public, s-maxage=60, stale-while-revalidate=120" {
		t.Fatalf("WriteHeaderNow Cache-Control = %q", got)
	}

	// WriteString path (without Authorization)
	recStr := httptest.NewRecorder()
	r.ServeHTTP(recStr, httptest.NewRequest(http.MethodGet, "/write-string", nil))
	if got := recStr.Header().Get("Cache-Control"); got != "public, s-maxage=60, stale-while-revalidate=120" {
		t.Fatalf("WriteString Cache-Control = %q", got)
	}

	// math.MaxInt overflow clamped safely & empty handler post-Next path
	recMax := httptest.NewRecorder()
	r.ServeHTTP(recMax, httptest.NewRequest(http.MethodGet, "/noop", nil))
	if got := recMax.Header().Get("Cache-Control"); got == "" || got == "no-store" {
		t.Fatalf("MaxInt Cache-Control unexpected: %q", got)
	}
}

type ginFlushSnapRecorder struct {
	*httptest.ResponseRecorder
	ccAtFlush string
	flushed   bool
}

func (f *ginFlushSnapRecorder) Flush() {
	if !f.flushed {
		f.ccAtFlush = f.Header().Get("Cache-Control")
		f.flushed = true
	}
	f.ResponseRecorder.Flush()
}

func TestEdgeCache_RestrictiveCacheControlAndFlushBeforeWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/private", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, gin.H{"secret": true})
	})
	r.GET("/flush-ok", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.Writer.Flush()
	})
	r.GET("/flush-cookie", ginmw.EdgeCache(60), func(c *gin.Context) {
		c.SetCookie("sid", "secret", 3600, "/", "", true, true)
		c.Writer.Flush()
	})

	// 1. Restrictive handler Cache-Control preserved verbatim.
	recPriv := httptest.NewRecorder()
	r.ServeHTTP(recPriv, httptest.NewRequest(http.MethodGet, "/private", nil))
	if got := recPriv.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("expected private, no-store preserved, got %q", got)
	}

	// 2. Flush before WriteHeader applies EdgeCache headers prior to flushing.
	recFlushOK := &ginFlushSnapRecorder{ResponseRecorder: httptest.NewRecorder()}
	r.ServeHTTP(recFlushOK, httptest.NewRequest(http.MethodGet, "/flush-ok", nil))
	if !recFlushOK.flushed || recFlushOK.ccAtFlush != "public, s-maxage=60, stale-while-revalidate=120" {
		t.Fatalf("gin Flush missed EdgeCache header: flushed=%t ccAtFlush=%q", recFlushOK.flushed, recFlushOK.ccAtFlush)
	}

	// 3. Flush before WriteHeader with Set-Cookie clamps to no-store prior to flushing.
	recFlushCookie := &ginFlushSnapRecorder{ResponseRecorder: httptest.NewRecorder()}
	r.ServeHTTP(recFlushCookie, httptest.NewRequest(http.MethodGet, "/flush-cookie", nil))
	if !recFlushCookie.flushed || recFlushCookie.ccAtFlush != "no-store" {
		t.Fatalf("gin Flush with Set-Cookie missed no-store clamp: flushed=%t ccAtFlush=%q", recFlushCookie.flushed, recFlushCookie.ccAtFlush)
	}

	// 4. Incoming request Cookie header clamps to no-store by default; IgnoreRequestCookies opts in explicitly.
	r.GET("/public-ignore-cookies", ginmw.EdgeCacheWithConfig(ginmw.EdgeCacheConfig{
		MaxAge:               60,
		IgnoreRequestCookies: true,
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	reqWithCookie := httptest.NewRequest(http.MethodGet, "/flush-ok", nil)
	reqWithCookie.Header.Set("Cookie", "sid=user-secret")
	recWithCookie := httptest.NewRecorder()
	r.ServeHTTP(recWithCookie, reqWithCookie)
	if got := recWithCookie.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("gin EdgeCache with incoming Cookie = %q, want no-store", got)
	}

	reqIgnoreCookie := httptest.NewRequest(http.MethodGet, "/public-ignore-cookies", nil)
	reqIgnoreCookie.Header.Set("Cookie", "_ga=anon")
	recIgnoreCookie := httptest.NewRecorder()
	r.ServeHTTP(recIgnoreCookie, reqIgnoreCookie)
	if got := recIgnoreCookie.Header().Get("Cache-Control"); got != "public, s-maxage=60" {
		t.Fatalf("gin EdgeCache IgnoreRequestCookies = %q, want public, s-maxage=60", got)
	}
}
