// SPDX-License-Identifier: MIT

// Package tenantguard provides framework-agnostic net/http middleware that
// prevents cross-tenant insecure direct object references (IDOR) by verifying
// caller membership against a tenant header before forwarding requests.
package tenantguard

import (
	"context"
	"net/http"
	"strings"
)

// DefaultHeaderName is the HTTP request header inspected when Config.HeaderName
// is empty.
const DefaultHeaderName = "X-Tenant-ID"

type tenantIDContextKey struct{}

// MembershipChecker reports whether userID belongs to tenantID.
// Implementations must return (false, nil) when membership is absent.
type MembershipChecker func(ctx context.Context, userID, tenantID string) (bool, error)

// Config configures the RequireTenant middleware.
type Config struct {
	// HeaderName specifies the HTTP header carrying the requested tenant ID.
	// Defaults to DefaultHeaderName ("X-Tenant-ID") when empty.
	HeaderName string

	// ExtractUserID extracts the authenticated caller's user ID from the request.
	ExtractUserID func(*http.Request) string

	// Checker verifies whether the extracted user ID is a member of the
	// requested tenant ID.
	Checker MembershipChecker

	// AllowBypass optionally permits selected requests (for example,
	// platform-level administrative routes) to skip tenant enforcement.
	AllowBypass func(*http.Request) bool
}

// WithTenantID returns a derived context carrying the trimmed tenant ID.
func WithTenantID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tenantIDContextKey{}, strings.TrimSpace(id))
}

// TenantIDFromContext retrieves the verified tenant ID stored in ctx, or "" if
// absent.
func TenantIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(tenantIDContextKey{}).(string)
	return id
}

// RequireTenant returns standard net/http middleware that prevents cross-tenant
// IDOR by verifying the request's tenant header against cfg.Checker.
//
// Requests missing a tenant header are rejected with HTTP 400. Requests with a
// missing user identity, failed membership check, or checker error fail closed
// with HTTP 403. Verified tenant IDs are stored in the request context via
// WithTenantID and retrieved with TenantIDFromContext.
func RequireTenant(cfg Config) func(http.Handler) http.Handler {
	headerName := strings.TrimSpace(cfg.HeaderName)
	if headerName == "" {
		headerName = DefaultHeaderName
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenantID := strings.TrimSpace(r.Header.Get(headerName))

			if cfg.AllowBypass != nil && cfg.AllowBypass(r) {
				if tenantID != "" {
					r = r.WithContext(WithTenantID(r.Context(), tenantID))
				}
				next.ServeHTTP(w, r)
				return
			}

			if tenantID == "" {
				writeJSONError(w, http.StatusBadRequest, "TENANT_REQUIRED", "missing tenant identifier")
				return
			}

			if cfg.ExtractUserID == nil || cfg.Checker == nil {
				writeJSONError(w, http.StatusForbidden, "TENANT_FORBIDDEN", "tenant membership verification unavailable")
				return
			}

			userID := strings.TrimSpace(cfg.ExtractUserID(r))
			if userID == "" {
				writeJSONError(w, http.StatusForbidden, "TENANT_FORBIDDEN", "missing user identity for tenant verification")
				return
			}

			allowed, err := cfg.Checker(r.Context(), userID, tenantID)
			if err != nil || !allowed {
				writeJSONError(w, http.StatusForbidden, "TENANT_FORBIDDEN", "access to requested tenant denied")
				return
			}

			next.ServeHTTP(w, r.WithContext(WithTenantID(r.Context(), tenantID)))
		})
	}
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"success":false,"error":{"code":"` + code + `","message":"` + message + `"}}`))
}
