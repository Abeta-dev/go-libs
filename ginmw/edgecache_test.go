// SPDX-License-Identifier: MIT

package ginmw_test

import (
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
