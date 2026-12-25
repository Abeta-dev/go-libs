// SPDX-License-Identifier: MIT

package ginmw

import (
	"context"
	"net/http"
	"strings"

	"github.com/abeta-dev/go-libs/rbaccontext"
	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// PermissionProvider abstracts the source of truth for Role-Based Access Control.
//
// GetPermissionsForUser returns the union of all permissions across every active
// role assigned to that user within the given account context.
// Implementations are expected to resolve permissions dynamically per-request
// to guarantee immediate invalidation when role assignments change.
type PermissionProvider interface {
	GetPermissionsForUser(ctx context.Context, userID, tenantID uuid.UUID) ([]string, error)
}

// rbacTenantKey is the gin context key recording the tenant UUID that the
// permissions loaded by RBAC belong to.
const rbacTenantKey = "ginmw.rbac_tenant"

// RBAC loads the union of permissions for the authenticated user and stores them
// in the request context via rbaccontext.WithPermissions.
// Must run AFTER AuthMiddleware in the middleware chain.
//
// Permissions are loaded for the tenant bound to the request by RequireTenant
// (or any other tenantguard.WithTenantID binder) when one is present, and for
// the token's home tenant (Claims.TenantID) otherwise. Place RequireTenant
// before RBAC when callers can switch tenants: if a different tenant is bound
// after RBAC has run, the loaded permissions are discarded and every
// RequirePermission/RequireAnyPermission check fails closed.
func RBAC(provider PermissionProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims := GetClaims(c)
		ctx := c.Request.Context()

		if claims == nil {
			// Unauthenticated: inject empty permission set — all Can() calls return false.
			c.Request = c.Request.WithContext(rbaccontext.WithPermissions(ctx, []string{}))
			c.Next()
			return
		}

		if provider == nil {
			abortJSON(c, http.StatusInternalServerError, gin.H{"error": "Permission check failed", "code": "RBAC_ERROR"})
			return
		}

		tenantID := claims.TenantID
		if bound := strings.TrimSpace(tenantguard.TenantIDFromContext(ctx)); bound != "" {
			parsed, err := uuid.Parse(bound)
			if err != nil || parsed == uuid.Nil {
				// The bound tenant cannot be expressed as a non-nil UUID: fail closed.
				abortJSON(c, http.StatusForbidden, gin.H{"error": "Forbidden", "code": "RBAC_TENANT_INVALID"})
				return
			}
			tenantID = parsed
		}

		perms, err := provider.GetPermissionsForUser(ctx, claims.UserID, tenantID)
		if err != nil {
			// Fail closed — never grant access on DB error.
			abortJSON(c, http.StatusInternalServerError, gin.H{"error": "Permission check failed", "code": "RBAC_ERROR"})
			return
		}

		c.Set(rbacTenantKey, tenantID)
		c.Request = c.Request.WithContext(rbaccontext.WithPermissions(ctx, perms))
		c.Next()
	}
}

// rbacTenantMismatch reports whether RBAC loaded permissions for a tenant other
// than the one currently active on the request.
func rbacTenantMismatch(c *gin.Context) bool {
	raw, exists := c.Get(rbacTenantKey)
	if !exists {
		return false
	}
	loaded, ok := raw.(uuid.UUID)
	if !ok {
		return true
	}
	bound := strings.TrimSpace(tenantguard.TenantIDFromContext(c.Request.Context()))
	if bound == "" {
		claims := GetClaims(c)
		return claims == nil || loaded != claims.TenantID
	}
	parsed, err := uuid.Parse(bound)
	return err != nil || parsed == uuid.Nil || parsed != loaded
}

// discardStaleRBAC drops permissions that RBAC loaded for a different tenant
// than tenantID, so later checks fail closed instead of applying another
// tenant's roles.
func discardStaleRBAC(c *gin.Context, tenantID string) {
	raw, exists := c.Get(rbacTenantKey)
	if !exists {
		return
	}
	if loaded, ok := raw.(uuid.UUID); ok {
		if parsed, err := uuid.Parse(tenantID); err == nil && parsed != uuid.Nil && parsed == loaded {
			return
		}
	}
	c.Request = c.Request.WithContext(rbaccontext.WithPermissions(c.Request.Context(), []string{}))
}

// RequirePermission aborts with 403 if the caller lacks the given "resource:action" permission.
// Use as an inline middleware on individual routes for fine-grained control.
//
// Example:
//
//	r.POST("/invoices/:id/approve", ginmw.RequirePermission("invoices:approve"), handler.ApproveInvoice)
func RequirePermission(perm string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rbacTenantMismatch(c) || !rbaccontext.Can(c.Request.Context(), perm) {
			abortJSON(c, http.StatusForbidden, gin.H{"error": "Forbidden", "code": "FORBIDDEN", "required": perm})
			return
		}
		c.Next()
	}
}

// RequireAnyPermission aborts with 403 unless the caller holds at least one of the given permissions.
func RequireAnyPermission(perms ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rbacTenantMismatch(c) || !rbaccontext.CanAny(c.Request.Context(), perms...) {
			abortJSON(c, http.StatusForbidden, gin.H{"error": "Forbidden", "code": "FORBIDDEN"})
			return
		}
		c.Next()
	}
}

// RequireRole aborts with 403 unless at least one of the caller's JWT roles matches.
// Note: RequireRole evaluates roles from JWT Claims (home-tenant/global roles)
// and does not re-evaluate roles for a switched tenant bound by RequireTenant.
// Prefer RequireTenant + RBAC + RequirePermission for tenant-scoped guards;
// use RequireRole only for coarse home-tenant or platform-level protection.
func RequireRole(roles ...string) gin.HandlerFunc {
	allowed := toSet(roles)
	return func(c *gin.Context) {
		claims := GetClaims(c)
		if claims == nil {
			abortJSON(c, http.StatusForbidden, gin.H{"error": "Forbidden", "code": "FORBIDDEN"})
			return
		}
		for _, r := range claims.Roles {
			if allowed[r] {
				c.Next()
				return
			}
		}
		abortJSON(c, http.StatusForbidden, gin.H{"error": "Forbidden: insufficient role", "code": "FORBIDDEN"})
	}
}

// AdminOnly restricts route access to administrative JWT roles.
// If no roles are provided, it defaults to "ADMIN", "SUPERADMIN", and "PLATFORM_ADMIN".
// See RequireRole regarding JWT-role vs switched-tenant permission scoping.
func AdminOnly(roles ...string) gin.HandlerFunc {
	if len(roles) == 0 {
		roles = []string{"ADMIN", "SUPERADMIN", "PLATFORM_ADMIN"}
	}
	return RequireRole(roles...)
}

// toSet converts a slice of strings into a map for O(1) lookup.
func toSet(ss []string) map[string]bool {
	m := make(map[string]bool, len(ss))
	for _, s := range ss {
		m[s] = true
	}
	return m
}
