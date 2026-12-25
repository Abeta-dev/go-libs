// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestRequireTenant_FromHeader(t *testing.T) {
	r := gin.New()
	r.Use(ginmw.RequireTenant(ginmw.WithUnverifiedTenantHeader()))
	r.GET("/test", func(c *gin.Context) {
		tenantID := c.GetString("tenant_id")
		c.String(http.StatusOK, tenantID)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("x-tenant-id", "tenant-123")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got: %d", rec.Code)
	}
	if rec.Body.String() != "tenant-123" {
		t.Fatalf("expected 'tenant-123', got: %s", rec.Body.String())
	}
}

func TestRequireTenant_FromQuery(t *testing.T) {
	r := gin.New()
	r.Use(ginmw.RequireTenant(ginmw.WithUnverifiedTenantHeader()))
	r.GET("/test", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/test?tenant_id=tenant-abc", nil)
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got: %d", rec.Code)
	}
}

func TestRequireTenant_Missing_Aborts(t *testing.T) {
	r := gin.New()
	r.Use(ginmw.RequireTenant())
	r.GET("/test", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got: %d", rec.Code)
	}
}

func TestRequireTenant_BypassRole(t *testing.T) {
	r := gin.New()
	// Middleware injecting super admin claims
	r.Use(func(c *gin.Context) {
		c.Set("claims", &ginmw.Claims{
			UserID: uuid.New(),
			Roles:  []string{"SUPERADMIN"},
		})
		c.Next()
	})
	r.Use(ginmw.RequireTenant(ginmw.WithBypassRoles("SUPERADMIN")))
	r.GET("/test", func(c *gin.Context) {
		c.String(http.StatusOK, "bypassed")
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for bypassed superadmin, got: %d", rec.Code)
	}
	if rec.Body.String() != "bypassed" {
		t.Fatalf("expected body 'bypassed', got: %s", rec.Body.String())
	}
}

func TestRequireTenant_CustomOptionsAndContext(t *testing.T) {
	r := gin.New()
	r.Use(ginmw.RequireTenant(
		ginmw.WithTenantContextKey("custom_tenant_key"),
		ginmw.WithTenantHeader("x-custom-tenant"),
		ginmw.WithTenantQuery("custom_tid"),
		ginmw.WithUnverifiedTenantHeader(),
	))
	r.GET("/custom", func(c *gin.Context) {
		val := c.GetString("custom_tenant_key")
		c.String(http.StatusOK, val)
	})

	// Test custom header
	req := httptest.NewRequest(http.MethodGet, "/custom", nil)
	req.Header.Set("x-custom-tenant", "cust-1")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "cust-1" {
		t.Fatalf("expected cust-1 from custom header, got %d %s", rec.Code, rec.Body.String())
	}

	// Test custom query
	req = httptest.NewRequest(http.MethodGet, "/custom?custom_tid=cust-2", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "cust-2" {
		t.Fatalf("expected cust-2 from custom query, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestExtractTenantID_ContextAndClaims(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	c.Request = req

	// 1. Context key lookup
	c.Set(ginmw.DefaultTenantContextKey, "ctx-tenant")
	if tid := ginmw.ExtractTenantID(c, "", "", ""); tid != "ctx-tenant" {
		t.Fatalf("expected ctx-tenant, got %s", tid)
	}

	// 2. Claims lookup
	c.Set(ginmw.DefaultTenantContextKey, "")
	claimsID := uuid.New()
	c.Set("claims", &ginmw.Claims{
		TenantID: claimsID,
	})
	if tid := ginmw.ExtractTenantID(c, "", "", ""); tid != claimsID.String() {
		t.Fatalf("expected %s from claims, got %s", claimsID.String(), tid)
	}
}

// Regression: with no membership verifier, a client-supplied tenant header or
// query parameter must not be bound as verified (review finding 7).
func TestRequireTenant_NoVerifier_RejectsClientSuppliedTenant(t *testing.T) {
	r := gin.New()
	r.Use(ginmw.RequireTenant())
	r.GET("/test", func(c *gin.Context) {
		c.String(http.StatusOK, c.GetString("tenant_id"))
	})

	for _, target := range []string{"/test?tenant_id=victim", "/test"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if target == "/test" {
			req.Header.Set("x-tenant-id", "victim")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403 without verifier, got %d %s", target, rec.Code, rec.Body.String())
		}
	}
}

// With no verifier, the tenant carried in the JWT claims is still admitted and
// a conflicting header cannot override it.
func TestRequireTenant_NoVerifier_UsesClaimsTenant(t *testing.T) {
	home := uuid.New()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("claims", &ginmw.Claims{UserID: uuid.New(), TenantID: home})
		c.Next()
	})
	r.Use(ginmw.RequireTenant())
	r.GET("/test", func(c *gin.Context) {
		c.String(http.StatusOK, c.GetString("tenant_id"))
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("x-tenant-id", uuid.NewString())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != home.String() {
		t.Fatalf("expected claims tenant %s, got %d %s", home, rec.Code, rec.Body.String())
	}
}

// ExtractTenantID still falls back to the header and query parameter (it is a
// lookup helper; RequireTenant decides whether those sources are trusted).
func TestExtractTenantID_HeaderAndQueryFallback(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/?tenant_id=from-query", nil)
	if tid := ginmw.ExtractTenantID(c, "", "", ""); tid != "from-query" {
		t.Fatalf("expected from-query, got %q", tid)
	}
	c.Request.Header.Set(ginmw.DefaultTenantHeader, "from-header")
	if tid := ginmw.ExtractTenantID(c, "", "", ""); tid != "from-header" {
		t.Fatalf("expected from-header, got %q", tid)
	}
}

func TestRequireTenant_HardeningBypassSwitchControlAndNoSniff(t *testing.T) {
	// 1. Bypass role switches to requested X-Tenant-ID even when claims carry a home tenant
	//    and no membership verifier is configured.
	home := uuid.New()
	target := uuid.New()
	rBypass := gin.New()
	rBypass.Use(func(c *gin.Context) {
		c.Set("claims", &ginmw.Claims{
			UserID:   uuid.New(),
			TenantID: home,
			Roles:    []string{"SUPERADMIN"},
		})
		c.Next()
	})
	rBypass.Use(ginmw.RequireTenant(ginmw.WithBypassRoles("SUPERADMIN")))
	rBypass.GET("/t", func(c *gin.Context) { c.String(http.StatusOK, c.GetString("tenant_id")) })

	req := httptest.NewRequest(http.MethodGet, "/t", nil)
	req.Header.Set("x-tenant-id", target.String())
	rec := httptest.NewRecorder()
	rBypass.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != target.String() {
		t.Fatalf("bypass role should switch to requested tenant %s, got %d %q", target, rec.Code, rec.Body.String())
	}

	// 2. Leading/trailing CR/LF and BiDi format chars rejected with 400 + nosniff.
	rStrict := gin.New()
	rStrict.Use(ginmw.RequireTenant(ginmw.WithUnverifiedTenantHeader()))
	rStrict.GET("/t", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, rawTarget := range []string{"/t?tenant_id=%0at1%0d", "/t?tenant_id=t%E2%80%AE1", "/t?tenant_id=%FF%FE"} {
		recBad := httptest.NewRecorder()
		rStrict.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, rawTarget, nil))
		if recBad.Code != http.StatusBadRequest || recBad.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: expected 400 + nosniff, got %d hdr=%q", rawTarget, recBad.Code, recBad.Header().Get("X-Content-Type-Options"))
		}
	}

	// 3. 403 TENANT_FORBIDDEN also emits X-Content-Type-Options: nosniff.
	rNoVer := gin.New()
	rNoVer.Use(ginmw.RequireTenant())
	rNoVer.GET("/t", func(c *gin.Context) { c.Status(http.StatusOK) })
	reqForbid := httptest.NewRequest(http.MethodGet, "/t", nil)
	reqForbid.Header.Set("x-tenant-id", "victim")
	recForbid := httptest.NewRecorder()
	rNoVer.ServeHTTP(recForbid, reqForbid)
	if recForbid.Code != http.StatusForbidden || recForbid.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected 403 + nosniff, got %d hdr=%q", recForbid.Code, recForbid.Header().Get("X-Content-Type-Options"))
	}
}
