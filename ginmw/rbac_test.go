// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/rbaccontext"
	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// MockProvider implements ginmw.PermissionProvider
type MockProvider struct {
	Perms map[string][]string // userID:accountID -> permissions
	Err   error
}

func (m *MockProvider) GetPermissionsForUser(ctx context.Context, userID, tenantID uuid.UUID) ([]string, error) {
	if m.Err != nil {
		return nil, m.Err
	}
	key := userID.String() + ":" + tenantID.String()
	return m.Perms[key], nil
}

func setupEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	return gin.New()
}

func TestRBAC(t *testing.T) {
	uID := uuid.New()
	aID := uuid.New()
	key := uID.String() + ":" + aID.String()

	t.Run("Unauthenticated Request", func(t *testing.T) {
		r := setupEngine()
		r.Use(ginmw.RBAC(&MockProvider{}))
		r.GET("/test", func(c *gin.Context) {
			assert.False(t, rbaccontext.Can(c.Request.Context(), "foo:bar"))
			c.Status(200)
		})
		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Authenticated Claims Found", func(t *testing.T) {
		provider := &MockProvider{
			Perms: map[string][]string{key: {"foo:bar"}},
		}
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{
				UserID:   uID,
				TenantID: aID,
				Roles:    []string{"admin"},
			})
		})
		r.Use(ginmw.RBAC(provider))
		r.GET("/test", func(c *gin.Context) {
			assert.True(t, rbaccontext.Can(c.Request.Context(), "foo:bar"))
			assert.False(t, rbaccontext.Can(c.Request.Context(), "foo:baz"))
			c.Status(200)
		})
		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Provider Error", func(t *testing.T) {
		provider := &MockProvider{Err: errors.New("db error")}
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{
				UserID:   uID,
				TenantID: aID,
			})
		})
		r.Use(ginmw.RBAC(provider))
		r.GET("/test", func(c *gin.Context) { c.Status(200) })
		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 500, w.Code)
	})
}

func TestRequireRole(t *testing.T) {
	r := setupEngine()
	r.Use(func(c *gin.Context) {
		c.Set("claims", &ginmw.Claims{Roles: []string{"superuser"}})
	})
	r.Use(ginmw.RequireRole("superuser", "manager"))
	r.GET("/test", func(c *gin.Context) { c.Status(200) })

	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 200, w.Code)
}

func TestRequireRole_Forbidden(t *testing.T) {
	r := setupEngine()
	r.Use(func(c *gin.Context) {
		c.Set("claims", &ginmw.Claims{Roles: []string{"guest"}})
	})
	r.Use(ginmw.RequireRole("superuser", "manager"))
	r.GET("/test", func(c *gin.Context) { c.Status(200) })

	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 403, w.Code)
}

func TestAdminOnly(t *testing.T) {
	t.Run("Default Roles - ADMIN", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{Roles: []string{"ADMIN"}})
		})
		r.Use(ginmw.AdminOnly())
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Default Roles - SUPERADMIN", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{Roles: []string{"SUPERADMIN"}})
		})
		r.Use(ginmw.AdminOnly())
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Default Roles - PLATFORM_ADMIN", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{Roles: []string{"PLATFORM_ADMIN"}})
		})
		r.Use(ginmw.AdminOnly())
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Default Roles - Rejected", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{Roles: []string{"VIEWER"}})
		})
		r.Use(ginmw.AdminOnly())
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 403, w.Code)
	})

	t.Run("Custom Roles Specified", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Set("claims", &ginmw.Claims{Roles: []string{"ORG_SECURITY_ADMIN"}})
		})
		r.Use(ginmw.AdminOnly("ORG_SECURITY_ADMIN"))
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})
}

func TestRequireRole_NoClaims(t *testing.T) {
	r := setupEngine()
	// No claims set
	r.Use(ginmw.RequireRole("superuser"))
	r.GET("/test", func(c *gin.Context) { c.Status(200) })

	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 403, w.Code)
}

func TestRequirePermission(t *testing.T) {
	t.Run("Allowed", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{"users:read"}))
		})
		r.Use(ginmw.RequirePermission("users:read"))
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Forbidden", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{"users:read"}))
		})
		r.Use(ginmw.RequirePermission("users:write"))
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 403, w.Code)
	})
}

func TestRequireAnyPermission(t *testing.T) {
	t.Run("Allowed", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{"users:read"}))
		})
		r.Use(ginmw.RequireAnyPermission("users:read", "users:write"))
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 200, w.Code)
	})

	t.Run("Forbidden", func(t *testing.T) {
		r := setupEngine()
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{"none"}))
		})
		r.Use(ginmw.RequireAnyPermission("users:read", "users:write"))
		r.GET("/test", func(c *gin.Context) { c.Status(200) })

		req := httptest.NewRequest("GET", "/test", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, 403, w.Code)
	})
}

// tenantSwitchFixture builds an admin-in-A, viewer-in-B user and a membership
// resolver that admits the user to both tenants.
func tenantSwitchFixture() (uuid.UUID, uuid.UUID, uuid.UUID, *MockProvider, ginmw.TenantOption) {
	user, tenantA, tenantB := uuid.New(), uuid.New(), uuid.New()
	provider := &MockProvider{Perms: map[string][]string{
		user.String() + ":" + tenantA.String(): {"docs:read", "docs:delete"},
		user.String() + ":" + tenantB.String(): {"docs:read"},
	}}
	resolver := ginmw.WithMembershipResolver(tenantguard.MembershipResolverFunc(
		func(_ context.Context, _ tenantguard.Principal, tid string) (bool, error) {
			return strings.EqualFold(tid, tenantA.String()) || strings.EqualFold(tid, tenantB.String()), nil
		}))
	return user, tenantA, tenantB, provider, resolver
}

func claimsFor(user, tenant uuid.UUID) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set("claims", &ginmw.Claims{UserID: user, TenantID: tenant})
		c.Next()
	}
}

func deleteAs(r *gin.Engine, tenant string) int {
	req := httptest.NewRequest("DELETE", "/docs", nil)
	if tenant != "" {
		req.Header.Set("X-Tenant-ID", tenant)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

// Regression for review finding 1: an admin in tenant A who switches to tenant
// B (where they are only a viewer) must be authorised with B's permissions.
func TestRBAC_TenantSwitch_UsesBoundTenant(t *testing.T) {
	user, tenantA, tenantB, provider, resolver := tenantSwitchFixture()
	r := setupEngine()
	r.Use(claimsFor(user, tenantA), ginmw.RequireTenant(resolver), ginmw.RBAC(provider))
	r.DELETE("/docs", ginmw.RequirePermission("docs:delete"), func(c *gin.Context) { c.Status(204) })

	assert.Equal(t, 403, deleteAs(r, tenantB.String()), "viewer in B must not delete in B")
	assert.Equal(t, 204, deleteAs(r, tenantA.String()), "admin in A may delete in A")
}

// If RBAC runs before RequireTenant switches tenant, the home-tenant
// permissions must be discarded so checks fail closed.
func TestRBAC_TenantSwitchAfterRBAC_FailsClosed(t *testing.T) {
	user, tenantA, tenantB, provider, resolver := tenantSwitchFixture()
	r := setupEngine()
	r.Use(claimsFor(user, tenantA), ginmw.RBAC(provider), ginmw.RequireTenant(resolver))
	r.DELETE("/docs", ginmw.RequirePermission("docs:delete"), func(c *gin.Context) {
		c.Status(204)
	})
	r.GET("/docs", func(c *gin.Context) {
		assert.False(t, rbaccontext.Can(c.Request.Context(), "docs:read"))
		c.Status(200)
	})

	assert.Equal(t, 403, deleteAs(r, tenantB.String()))
	assert.Equal(t, 204, deleteAs(r, strings.ToUpper(tenantA.String())), "re-binding the same tenant keeps permissions")

	req := httptest.NewRequest("GET", "/docs", nil)
	req.Header.Set("X-Tenant-ID", tenantB.String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 200, w.Code)
}

// A tenant bound by some other layer after RBAC ran also fails closed in
// RequirePermission and RequireAnyPermission.
func TestRBAC_TenantBoundElsewhereAfterRBAC_FailsClosed(t *testing.T) {
	user, tenantA, tenantB, provider, _ := tenantSwitchFixture()
	for _, bound := range []string{tenantB.String(), "not-a-uuid"} {
		r := setupEngine()
		r.Use(claimsFor(user, tenantA), ginmw.RBAC(provider), func(c *gin.Context) {
			c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), bound))
			c.Next()
		})
		r.DELETE("/docs", ginmw.RequirePermission("docs:read"), func(c *gin.Context) { c.Status(204) })
		r.GET("/docs", ginmw.RequireAnyPermission("docs:read"), func(c *gin.Context) { c.Status(200) })

		assert.Equal(t, 403, deleteAs(r, ""), bound)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/docs", nil))
		assert.Equal(t, 403, w.Code, bound)
	}
}

// A bound tenant that is not a UUID cannot be passed to the provider, so RBAC
// fails closed instead of falling back to the home tenant.
func TestRBAC_InvalidBoundTenant_FailsClosed(t *testing.T) {
	user, tenantA, _, provider, _ := tenantSwitchFixture()
	r := setupEngine()
	r.Use(claimsFor(user, tenantA), func(c *gin.Context) {
		c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), "acme"))
		c.Next()
	}, ginmw.RBAC(provider))
	r.DELETE("/docs", func(c *gin.Context) { c.Status(204) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("DELETE", "/docs", nil))
	assert.Equal(t, 403, w.Code)
	assert.Contains(t, w.Body.String(), "RBAC_TENANT_INVALID")
}

// Without any bound tenant, RBAC keeps using the home tenant from the claims.
func TestRBAC_NoBoundTenant_UsesClaimsTenant(t *testing.T) {
	user, tenantA, _, provider, resolver := tenantSwitchFixture()
	r := setupEngine()
	r.Use(claimsFor(user, tenantA), ginmw.RBAC(provider))
	r.DELETE("/docs", ginmw.RequirePermission("docs:delete"), func(c *gin.Context) { c.Status(204) })
	assert.Equal(t, 204, deleteAs(r, ""))

	// With a verifier configured but no tenant anywhere, RequireTenant rejects.
	r2 := setupEngine()
	r2.Use(func(c *gin.Context) { c.Set("claims", &ginmw.Claims{UserID: user}); c.Next() }, ginmw.RequireTenant(resolver))
	r2.DELETE("/docs", func(c *gin.Context) { c.Status(204) })
	assert.Equal(t, 400, deleteAs(r2, ""))
}

func TestRBAC_HardeningNilProviderNilUUIDAndClearedContext(t *testing.T) {
	user, tenantA, tenantB, provider, resolver := tenantSwitchFixture()

	// 1. Nil provider fails closed with 500 RBAC_ERROR + nosniff (no panic).
	rNil := setupEngine()
	rNil.Use(claimsFor(user, tenantA), ginmw.RBAC(nil))
	rNil.GET("/docs", func(c *gin.Context) { c.Status(200) })
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, httptest.NewRequest("GET", "/docs", nil))
	assert.Equal(t, 500, wNil.Code)
	assert.Equal(t, "nosniff", wNil.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, wNil.Body.String(), "RBAC_ERROR")

	// 2. Bound all-zero UUID is rejected with 403 RBAC_TENANT_INVALID + nosniff.
	rZero := setupEngine()
	rZero.Use(claimsFor(user, tenantA), func(c *gin.Context) {
		c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), uuid.Nil.String()))
		c.Next()
	}, ginmw.RBAC(provider))
	rZero.GET("/docs", func(c *gin.Context) { c.Status(200) })
	wZero := httptest.NewRecorder()
	rZero.ServeHTTP(wZero, httptest.NewRequest("GET", "/docs", nil))
	assert.Equal(t, 403, wZero.Code)
	assert.Equal(t, "nosniff", wZero.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, wZero.Body.String(), "RBAC_TENANT_INVALID")

	// 3. Clearing bound tenant or clearing claims after RBAC ran fails closed.
	rClear := setupEngine()
	rClear.Use(claimsFor(user, tenantA), ginmw.RequireTenant(resolver), ginmw.RBAC(provider), func(c *gin.Context) {
		c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), ""))
		c.Next()
	})
	rClear.DELETE("/docs", ginmw.RequirePermission("docs:read"), func(c *gin.Context) { c.Status(204) })
	assert.Equal(t, 403, deleteAs(rClear, tenantB.String()))

	rClearClaims := setupEngine()
	rClearClaims.Use(claimsFor(user, tenantA), ginmw.RBAC(provider), func(c *gin.Context) {
		c.Set("claims", nil)
		c.Next()
	})
	rClearClaims.DELETE("/docs", ginmw.RequirePermission("docs:delete"), func(c *gin.Context) { c.Status(204) })
	assert.Equal(t, 403, deleteAs(rClearClaims, ""))

	// 4. Corrupted non-UUID value under ginmw.rbac_tenant fails closed without panicking
	//    in both RequirePermission and RequireTenant (discardStaleRBAC).
	rCorrupt := setupEngine()
	rCorrupt.Use(claimsFor(user, tenantA), func(c *gin.Context) {
		c.Set("ginmw.rbac_tenant", 12345)
		c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{"docs:delete"}))
		c.Next()
	})
	rCorrupt.DELETE("/docs", ginmw.RequirePermission("docs:delete"), func(c *gin.Context) { c.Status(204) })
	assert.Equal(t, 403, deleteAs(rCorrupt, ""))

	rCorruptDiscard := setupEngine()
	rCorruptDiscard.Use(claimsFor(user, tenantA), func(c *gin.Context) {
		c.Set("ginmw.rbac_tenant", 12345)
		c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{"docs:delete"}))
		c.Next()
	}, ginmw.RequireTenant(resolver))
	rCorruptDiscard.DELETE("/docs", func(c *gin.Context) {
		assert.False(t, rbaccontext.Can(c.Request.Context(), "docs:delete"))
		c.Status(204)
	})
	assert.Equal(t, 204, deleteAs(rCorruptDiscard, tenantA.String()))
}
