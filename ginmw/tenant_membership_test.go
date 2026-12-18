// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestRequireTenant_MembershipVerificationAndSwitchedTenants(t *testing.T) {
	userID := uuid.New()
	homeTenant := uuid.New()
	switchedTenant := uuid.New()
	forbiddenTenant := uuid.New()

	t.Run("WithMembershipResolver verifies switched tenant header and query", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{
				UserID:           userID,
				TenantID:         homeTenant,
				Roles:            []string{"USER"},
				RegisteredClaims: jwt.RegisteredClaims{Subject: "sub-user"},
			})
			c.Next()
		})
		r.Use(ginmw.RequireTenant(
			ginmw.WithMembershipResolver(tenantguard.MembershipResolverFunc(
				func(_ context.Context, p tenantguard.Principal, tid string) (bool, error) {
					if tid == "t-err" {
						return false, errors.New("backend down")
					}
					return p.UserID == userID.String() && (tid == homeTenant.String() || tid == switchedTenant.String()), nil
				},
			)),
		))
		r.GET("/data", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{
				"gin": c.GetString("tenant_id"),
				"ctx": tenantguard.TenantIDFromContext(c.Request.Context()),
			})
		})

		// Switched tenant via header -> allowed
		req := httptest.NewRequest(http.MethodGet, "/data", nil)
		req.Header.Set("x-tenant-id", switchedTenant.String())
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), switchedTenant.String())

		// Switched tenant via query -> allowed
		reqQ := httptest.NewRequest(http.MethodGet, "/data?tenant_id="+switchedTenant.String(), nil)
		wQ := httptest.NewRecorder()
		r.ServeHTTP(wQ, reqQ)
		assert.Equal(t, http.StatusOK, wQ.Code)
		assert.Contains(t, wQ.Body.String(), switchedTenant.String())

		// Unauthorized switched tenant -> 403 fail closed
		reqBad := httptest.NewRequest(http.MethodGet, "/data", nil)
		reqBad.Header.Set("x-tenant-id", forbiddenTenant.String())
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		assert.Equal(t, http.StatusForbidden, wBad.Code)
		assert.Contains(t, wBad.Body.String(), "TENANT_FORBIDDEN")

		// Resolver error -> 403 fail closed
		reqErr := httptest.NewRequest(http.MethodGet, "/data", nil)
		reqErr.Header.Set("x-tenant-id", "t-err")
		wErr := httptest.NewRecorder()
		r.ServeHTTP(wErr, reqErr)
		assert.Equal(t, http.StatusForbidden, wErr.Code)

		// Default to home tenant from JWT claims when header/query omitted
		reqHome := httptest.NewRequest(http.MethodGet, "/data", nil)
		wHome := httptest.NewRecorder()
		r.ServeHTTP(wHome, reqHome)
		assert.Equal(t, http.StatusOK, wHome.Code)
		assert.Contains(t, wHome.Body.String(), homeTenant.String())
	})

	t.Run("WithMembershipChecker and WithPrincipalExtractor", func(t *testing.T) {
		r := gin.New()
		r.Use(ginmw.RequireTenant(
			ginmw.WithPrincipalExtractor(func(c *gin.Context) tenantguard.Principal {
				return tenantguard.Principal{
					UserID:  c.GetHeader("X-User-ID"),
					Subject: c.GetHeader("X-Subject"),
					Roles:   []string{c.GetHeader("X-Role")},
				}
			}),
			ginmw.WithMembershipChecker(func(_ context.Context, uid, tid string) (bool, error) {
				if tid == "boom" {
					return false, errors.New("db err")
				}
				return (uid == "u-1" || uid == "sub-only") && tid == "t-1", nil
			}),
			ginmw.WithBypassRoles("PLATFORM_ADMIN"),
		))
		r.GET("/res", func(c *gin.Context) {
			c.String(http.StatusOK, c.GetString("tenant_id"))
		})

		// Allowed by UserID
		req1 := httptest.NewRequest(http.MethodGet, "/res", nil)
		req1.Header.Set("x-tenant-id", "t-1")
		req1.Header.Set("X-User-ID", "u-1")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)
		assert.Equal(t, http.StatusOK, w1.Code)
		assert.Equal(t, "t-1", w1.Body.String())

		// Allowed by Subject fallback when UserID empty
		req2 := httptest.NewRequest(http.MethodGet, "/res", nil)
		req2.Header.Set("x-tenant-id", "t-1")
		req2.Header.Set("X-Subject", "sub-only")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		assert.Equal(t, http.StatusOK, w2.Code)

		// Missing identity -> 403
		req3 := httptest.NewRequest(http.MethodGet, "/res", nil)
		req3.Header.Set("x-tenant-id", "t-1")
		w3 := httptest.NewRecorder()
		r.ServeHTTP(w3, req3)
		assert.Equal(t, http.StatusForbidden, w3.Code)

		// Checker error -> 403
		req4 := httptest.NewRequest(http.MethodGet, "/res", nil)
		req4.Header.Set("x-tenant-id", "boom")
		req4.Header.Set("X-User-ID", "u-1")
		w4 := httptest.NewRecorder()
		r.ServeHTTP(w4, req4)
		assert.Equal(t, http.StatusForbidden, w4.Code)

		// Bypass role with tenant header binds tenant without calling checker
		req5 := httptest.NewRequest(http.MethodGet, "/res", nil)
		req5.Header.Set("x-tenant-id", "any-tenant")
		req5.Header.Set("X-Role", "platform_admin")
		w5 := httptest.NewRecorder()
		r.ServeHTTP(w5, req5)
		assert.Equal(t, http.StatusOK, w5.Code)
		assert.Equal(t, "any-tenant", w5.Body.String())
	})

	t.Run("resolver injected via request context fails closed when identity missing", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			ctx := tenantguard.WithMembershipResolver(c.Request.Context(), tenantguard.MembershipResolverFunc(
				func(_ context.Context, p tenantguard.Principal, tid string) (bool, error) {
					return p.UserID == "u-ctx" && tid == "t-ctx", nil
				},
			))
			c.Request = c.Request.WithContext(ctx)
			c.Next()
		})
		r.Use(ginmw.RequireTenant())
		r.GET("/ctx", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequest(http.MethodGet, "/ctx", nil)
		req.Header.Set("x-tenant-id", "t-ctx")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("rejects duplicate headers, duplicate query params, and control chars", func(t *testing.T) {
		r := gin.New()
		r.Use(ginmw.RequireTenant(
			ginmw.WithTenantContextKey("   "),
			ginmw.WithTenantHeader(""),
			ginmw.WithTenantQuery(" "),
		))
		r.GET("/res", func(c *gin.Context) { c.Status(http.StatusOK) })

		// Duplicate headers -> 400
		reqDupH := httptest.NewRequest(http.MethodGet, "/res", nil)
		reqDupH.Header.Add("x-tenant-id", "t1")
		reqDupH.Header.Add("x-tenant-id", "t2")
		wDupH := httptest.NewRecorder()
		r.ServeHTTP(wDupH, reqDupH)
		assert.Equal(t, http.StatusBadRequest, wDupH.Code)
		assert.Contains(t, wDupH.Body.String(), "INVALID_TENANT")

		// Duplicate query params -> 400
		reqDupQ := httptest.NewRequest(http.MethodGet, "/res?tenant_id=t1&tenant_id=t2", nil)
		wDupQ := httptest.NewRecorder()
		r.ServeHTTP(wDupQ, reqDupQ)
		assert.Equal(t, http.StatusBadRequest, wDupQ.Code)
		assert.Contains(t, wDupQ.Body.String(), "INVALID_TENANT")

		// Control char / embedded whitespace -> 400
		reqCtrl := httptest.NewRequest(http.MethodGet, "/res", nil)
		reqCtrl.Header.Set("x-tenant-id", "t1\r\nbad")
		wCtrl := httptest.NewRecorder()
		r.ServeHTTP(wCtrl, reqCtrl)
		assert.Equal(t, http.StatusBadRequest, wCtrl.Code)
		assert.Contains(t, wCtrl.Body.String(), "INVALID_TENANT")

		// Conflicting header and query parameter -> 400
		reqConflict := httptest.NewRequest(http.MethodGet, "/res?tenant_id=t-query", nil)
		reqConflict.Header.Set("x-tenant-id", "t-header")
		wConflict := httptest.NewRecorder()
		r.ServeHTTP(wConflict, reqConflict)
		assert.Equal(t, http.StatusBadRequest, wConflict.Code)
		assert.Contains(t, wConflict.Body.String(), "INVALID_TENANT")

		// Blank bypass role must NOT allow empty-role principals to bypass tenant enforcement
		rBlank := gin.New()
		rBlank.Use(ginmw.RequireTenant(
			ginmw.WithBypassRoles("", "  "),
			ginmw.WithPrincipalExtractor(func(_ *gin.Context) tenantguard.Principal {
				return tenantguard.Principal{UserID: "u1", Roles: []string{""}}
			}),
		))
		rBlank.GET("/res", func(c *gin.Context) { c.Status(http.StatusOK) })
		wBlank := httptest.NewRecorder()
		rBlank.ServeHTTP(wBlank, httptest.NewRequest(http.MethodGet, "/res", nil))
		assert.Equal(t, http.StatusBadRequest, wBlank.Code)
	})

	t.Run("ExtractTenantID reads tenantguard request context fallback", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), "tenant-from-stdlib-ctx"))
			c.Next()
		})
		r.GET("/ctx-fallback", func(c *gin.Context) {
			c.String(http.StatusOK, ginmw.ExtractTenantID(c, "", "", ""))
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ctx-fallback", nil))
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "tenant-from-stdlib-ctx", w.Body.String())
	})
}
