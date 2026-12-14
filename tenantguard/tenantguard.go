// SPDX-License-Identifier: MIT

// Package tenantguard provides framework-agnostic net/http middleware that
// prevents cross-tenant insecure direct object references (IDOR) by verifying
// caller membership against a tenant header before forwarding requests.
package tenantguard

import (
	"context"
	"net/http"
	"strings"
	"unicode"
)

// DefaultHeaderName is the HTTP request header inspected when Config.HeaderName
// is empty.
const DefaultHeaderName = "X-Tenant-ID"

type (
	tenantIDContextKey           struct{}
	membershipResolverContextKey struct{}
)

// Principal identifies an authenticated caller evaluated for tenant membership.
type Principal struct {
	UserID  string
	Subject string
	Roles   []string
}

// MembershipChecker reports whether userID belongs to tenantID.
// Implementations must return (false, nil) when membership is absent.
type MembershipChecker func(ctx context.Context, userID, tenantID string) (bool, error)

// MembershipResolver reports whether principal belongs to tenantID.
// Implementations must return (false, nil) when membership is absent.
type MembershipResolver interface {
	HasMembership(ctx context.Context, principal Principal, tenantID string) (bool, error)
}

// MembershipResolverFunc adapts a function to the MembershipResolver interface.
type MembershipResolverFunc func(ctx context.Context, principal Principal, tenantID string) (bool, error)

// HasMembership invokes f(ctx, principal, tenantID). A nil function fails closed
// by returning (false, nil).
func (f MembershipResolverFunc) HasMembership(ctx context.Context, principal Principal, tenantID string) (bool, error) {
	if f == nil {
		return false, nil
	}
	return f(ctx, principal, tenantID)
}

// Config configures the RequireTenant middleware.
type Config struct {
	// HeaderName specifies the HTTP header carrying the requested tenant ID.
	// Defaults to DefaultHeaderName ("X-Tenant-ID") when empty.
	HeaderName string

	// ExtractUserID extracts the authenticated caller's user ID from the request.
	ExtractUserID func(*http.Request) string

	// ExtractPrincipal optionally extracts the authenticated Principal from the request.
	// When nil, Principal{UserID: ExtractUserID(r)} is constructed if ExtractUserID is set.
	ExtractPrincipal func(*http.Request) Principal

	// Checker verifies whether the extracted user ID is a member of the
	// requested tenant ID.
	Checker MembershipChecker

	// Resolver optionally verifies whether the extracted Principal is a member of
	// the requested tenant ID. Takes precedence over Checker when non-nil; if both
	// Resolver and Checker are nil, MembershipResolverFromContext(r.Context()) is consulted.
	Resolver MembershipResolver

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

// WithMembershipResolver returns a derived context carrying resolver.
func WithMembershipResolver(ctx context.Context, resolver MembershipResolver) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, membershipResolverContextKey{}, resolver)
}

// MembershipResolverFromContext retrieves the MembershipResolver stored in ctx,
// or nil if absent.
func MembershipResolverFromContext(ctx context.Context) MembershipResolver {
	if ctx == nil {
		return nil
	}
	resolver, _ := ctx.Value(membershipResolverContextKey{}).(MembershipResolver)
	return resolver
}

func isValidTenantID(id string) bool {
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// RequireTenant returns standard net/http middleware that prevents cross-tenant
// IDOR by verifying the request's tenant header against cfg.Resolver, cfg.Checker,
// or MembershipResolverFromContext(r.Context()).
//
// Requests missing a tenant header, supplying multiple tenant headers, or
// containing control characters/whitespace in the tenant ID are rejected with
// HTTP 400. Requests with a missing user/principal identity, failed membership
// check, or resolver/checker error fail closed with HTTP 403. Verified tenant
// IDs are stored in the request context via WithTenantID and retrieved with
// TenantIDFromContext.
func RequireTenant(cfg Config) func(http.Handler) http.Handler {
	headerName := strings.TrimSpace(cfg.HeaderName)
	if headerName == "" {
		headerName = DefaultHeaderName
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			values := r.Header.Values(headerName)
			if len(values) > 1 {
				writeJSONError(w, http.StatusBadRequest, "INVALID_TENANT", "multiple tenant headers are not allowed")
				return
			}

			var tenantID string
			if len(values) == 1 {
				tenantID = strings.TrimSpace(values[0])
			}
			if tenantID != "" && !isValidTenantID(tenantID) {
				writeJSONError(w, http.StatusBadRequest, "INVALID_TENANT", "invalid tenant identifier")
				return
			}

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

			if msg, ok := verifyMembership(r, cfg, tenantID); !ok {
				writeJSONError(w, http.StatusForbidden, "TENANT_FORBIDDEN", msg)
				return
			}

			next.ServeHTTP(w, r.WithContext(WithTenantID(r.Context(), tenantID)))
		})
	}
}

func verifyMembership(r *http.Request, cfg Config, tenantID string) (string, bool) {
	resolver := cfg.Resolver
	if resolver == nil && cfg.Checker == nil {
		resolver = MembershipResolverFromContext(r.Context())
	}

	if resolver != nil {
		principal, ok := extractRequestPrincipal(r, cfg)
		if !ok {
			return "missing user identity for tenant verification", false
		}
		allowed, err := resolver.HasMembership(r.Context(), principal, tenantID)
		if err != nil || !allowed {
			return "access to requested tenant denied", false
		}
		return "", true
	}

	if cfg.ExtractUserID == nil || cfg.Checker == nil {
		return "tenant membership verification unavailable", false
	}

	userID := strings.TrimSpace(cfg.ExtractUserID(r))
	if userID == "" {
		return "missing user identity for tenant verification", false
	}

	allowed, err := cfg.Checker(r.Context(), userID, tenantID)
	if err != nil || !allowed {
		return "access to requested tenant denied", false
	}
	return "", true
}

func extractRequestPrincipal(r *http.Request, cfg Config) (Principal, bool) {
	var p Principal
	if cfg.ExtractPrincipal != nil {
		p = cfg.ExtractPrincipal(r)
	} else if cfg.ExtractUserID != nil {
		p.UserID = cfg.ExtractUserID(r)
	}
	p.UserID = strings.TrimSpace(p.UserID)
	p.Subject = strings.TrimSpace(p.Subject)
	if p.UserID == "" && p.Subject == "" {
		return Principal{}, false
	}
	return p, true
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"success":false,"error":{"code":"` + code + `","message":"` + message + `"}}`))
}
