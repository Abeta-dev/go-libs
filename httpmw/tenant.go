// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"

	"github.com/abeta-dev/go-libs/tenantguard"
)

// Default tenant extraction constants (parity with ginmw).
const (
	DefaultTenantHeader = "x-tenant-id"
	DefaultTenantQuery  = "tenant_id"
	maxTenantIDLength   = 128
)

type tenantConfig struct {
	headerName         string
	queryParam         string
	bypassRoles        map[string]bool
	checker            tenantguard.MembershipChecker
	resolver           tenantguard.MembershipResolver
	principalExtractor func(*http.Request) tenantguard.Principal
	errorWriter        ErrorWriter
}

// TenantOption configures RequireTenant middleware.
type TenantOption func(*tenantConfig)

// WithTenantHeader overrides the HTTP header inspected for tenant IDs.
func WithTenantHeader(header string) TenantOption {
	return func(c *tenantConfig) {
		if trimmed := strings.TrimSpace(header); trimmed != "" {
			c.headerName = trimmed
		}
	}
}

// WithTenantQuery overrides the URL query parameter inspected for tenant IDs.
func WithTenantQuery(param string) TenantOption {
	return func(c *tenantConfig) {
		if trimmed := strings.TrimSpace(param); trimmed != "" {
			c.queryParam = trimmed
		}
	}
}

// WithBypassRoles defines roles permitted to bypass mandatory tenant enforcement
// (for example, cross-tenant platform administrators).
func WithBypassRoles(roles ...string) TenantOption {
	return func(c *tenantConfig) {
		for _, r := range roles {
			if normalized := strings.ToUpper(strings.TrimSpace(r)); normalized != "" {
				c.bypassRoles[normalized] = true
			}
		}
	}
}

// WithMembershipChecker enforces cross-tenant membership verification via checker
// before admitting the resolved (including header/query-switched) tenant ID.
func WithMembershipChecker(checker tenantguard.MembershipChecker) TenantOption {
	return func(c *tenantConfig) {
		c.checker = checker
	}
}

// WithMembershipResolver enforces cross-tenant membership verification via resolver
// before admitting the resolved (including header/query-switched) tenant ID.
// Takes precedence over WithMembershipChecker when both are configured.
func WithMembershipResolver(resolver tenantguard.MembershipResolver) TenantOption {
	return func(c *tenantConfig) {
		c.resolver = resolver
	}
}

// WithPrincipalExtractor customizes how the authenticated tenantguard.Principal
// is extracted from r during membership verification and bypass-role evaluation.
func WithPrincipalExtractor(fn func(*http.Request) tenantguard.Principal) TenantOption {
	return func(c *tenantConfig) {
		c.principalExtractor = fn
	}
}

// WithTenantErrorWriter overrides the default JSON error response written when
// RequireTenant rejects a request (HTTP 400 INVALID_TENANT / TENANT_REQUIRED or
// HTTP 403 TENANT_FORBIDDEN).
func WithTenantErrorWriter(fn ErrorWriter) TenantOption {
	return func(c *tenantConfig) {
		if fn != nil {
			c.errorWriter = fn
		}
	}
}

// WithTenantContext binds tenantID to ctx using tenantguard.WithTenantID so all
// stdlib and Gin middlewares read and write one unified context key.
func WithTenantContext(ctx context.Context, tenantID string) context.Context {
	return tenantguard.WithTenantID(ctx, tenantID)
}

// TenantIDFromContext retrieves the tenant ID stored in ctx via tenantguard.TenantIDFromContext.
func TenantIDFromContext(ctx context.Context) string {
	return tenantguard.TenantIDFromContext(ctx)
}

// CheckDuplicateTenantSources returns an error message if r carries more than one
// tenant header, more than one tenant query parameter, or conflicting header and
// query tenant values.
func CheckDuplicateTenantSources(r *http.Request, headerName, queryParam string) string {
	headerVals := r.Header.Values(headerName)
	if len(headerVals) > 1 {
		return "multiple tenant headers are not allowed"
	}
	var queryVals []string
	if r.URL != nil && r.URL.RawQuery != "" {
		queryVals = r.URL.Query()[queryParam]
		if len(queryVals) > 1 {
			return "multiple tenant query parameters are not allowed"
		}
	}
	if len(headerVals) == 1 && len(queryVals) == 1 {
		h := strings.TrimSpace(headerVals[0])
		q := strings.TrimSpace(queryVals[0])
		if h != "" && q != "" && h != q {
			return "conflicting tenant header and query parameter"
		}
	}
	return ""
}

// IsValidTenantID reports whether id is non-empty, at most 128 bytes, and
// contains no control or whitespace characters.
func IsValidTenantID(id string) bool {
	if id == "" || len(id) > maxTenantIDLength {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// HasBypassRole reports whether any role in roles matches the normalized bypass set.
func HasBypassRole(roles []string, bypass map[string]bool) bool {
	if len(bypass) == 0 {
		return false
	}
	for _, r := range roles {
		if bypass[strings.ToUpper(strings.TrimSpace(r))] {
			return true
		}
	}
	return false
}

// VerifyTenantMembership validates that principal belongs to tenantID using
// resolver (when non-nil) or checker, failing closed on missing identity or error.
func VerifyTenantMembership(
	ctx context.Context,
	principal tenantguard.Principal,
	tenantID string,
	resolver tenantguard.MembershipResolver,
	checker tenantguard.MembershipChecker,
) (string, bool) {
	if resolver != nil {
		if principal.UserID == "" && principal.Subject == "" {
			return "missing user identity for tenant verification", false
		}
		allowed, err := resolver.HasMembership(ctx, principal, tenantID)
		if err != nil || !allowed {
			return "access to requested tenant denied", false
		}
		return "", true
	}

	if checker == nil {
		return "missing tenant membership verifier", false
	}
	userID := principal.UserID
	if userID == "" {
		userID = principal.Subject
	}
	if userID == "" {
		return "missing user identity for tenant verification", false
	}
	allowed, err := checker(ctx, userID, tenantID)
	if err != nil || !allowed {
		return "access to requested tenant denied", false
	}
	return "", true
}

// RequireTenant resolves a non-empty tenant identifier from context, request
// header (default "x-tenant-id"), or query parameter (default "tenant_id"),
// optionally verifies caller membership via WithMembershipResolver,
// WithMembershipChecker, or tenantguard.WithMembershipResolver on r.Context(),
// binds the verified tenant ID via tenantguard.WithTenantID, or aborts with
// HTTP 400 (INVALID_TENANT / TENANT_REQUIRED) or HTTP 403 (TENANT_FORBIDDEN).
func RequireTenant(opts ...TenantOption) Middleware {
	cfg := tenantConfig{
		headerName:  DefaultTenantHeader,
		queryParam:  DefaultTenantQuery,
		bypassRoles: make(map[string]bool),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if msg := CheckDuplicateTenantSources(r, cfg.headerName, cfg.queryParam); msg != "" {
				writeTenantError(w, r, cfg.errorWriter, http.StatusBadRequest, "INVALID_TENANT", msg)
				return
			}

			resolver, hasVerifier := resolveHTTPVerifier(r.Context(), cfg.resolver, cfg.checker)
			tenantID := resolveHTTPTenant(r, cfg.headerName, cfg.queryParam, hasVerifier)
			if tenantID != "" && !IsValidTenantID(tenantID) {
				writeTenantError(w, r, cfg.errorWriter, http.StatusBadRequest, "INVALID_TENANT", "invalid tenant identifier")
				return
			}

			principal := extractHTTPPrincipal(r, cfg.principalExtractor)
			if HasBypassRole(principal.Roles, cfg.bypassRoles) {
				if tenantID != "" {
					r = r.WithContext(WithTenantContext(r.Context(), tenantID))
				}
				next.ServeHTTP(w, r)
				return
			}

			if tenantID == "" {
				writeTenantError(w, r, cfg.errorWriter, http.StatusBadRequest, "TENANT_REQUIRED", "Tenant ID required")
				return
			}

			if hasVerifier {
				if msg, ok := VerifyTenantMembership(r.Context(), principal, tenantID, resolver, cfg.checker); !ok {
					writeTenantError(w, r, cfg.errorWriter, http.StatusForbidden, "TENANT_FORBIDDEN", msg)
					return
				}
			}

			next.ServeHTTP(w, r.WithContext(WithTenantContext(r.Context(), tenantID)))
		})
	}
}

func resolveHTTPVerifier(
	ctx context.Context,
	resolver tenantguard.MembershipResolver,
	checker tenantguard.MembershipChecker,
) (tenantguard.MembershipResolver, bool) {
	if resolver == nil && checker == nil {
		resolver = tenantguard.MembershipResolverFromContext(ctx)
	}
	return resolver, resolver != nil || checker != nil
}

func resolveHTTPTenant(r *http.Request, headerName, queryParam string, preferRequested bool) string {
	headerVal := strings.TrimSpace(r.Header.Get(headerName))
	var queryVal string
	if r.URL != nil && r.URL.RawQuery != "" {
		queryVal = strings.TrimSpace(r.URL.Query().Get(queryParam))
	}
	if preferRequested {
		if headerVal != "" {
			return headerVal
		}
		if queryVal != "" {
			return queryVal
		}
		return TenantIDFromContext(r.Context())
	}
	if id := TenantIDFromContext(r.Context()); id != "" {
		return id
	}
	if headerVal != "" {
		return headerVal
	}
	return queryVal
}

func extractHTTPPrincipal(r *http.Request, extractor func(*http.Request) tenantguard.Principal) tenantguard.Principal {
	if extractor == nil {
		return tenantguard.Principal{}
	}
	p := extractor(r)
	p.UserID = strings.TrimSpace(p.UserID)
	p.Subject = strings.TrimSpace(p.Subject)
	return p
}

func writeTenantError(w http.ResponseWriter, r *http.Request, custom ErrorWriter, status int, code, msg string) {
	if custom != nil {
		custom(w, r, status, code, msg)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"success": false,
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
	writeJSONStatus(w, status, string(body))
}
