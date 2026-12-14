// SPDX-License-Identifier: MIT

package ginmw

import (
	"net/http"
	"strings"
	"unicode"

	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Default tenant extraction constants.
const (
	DefaultTenantContextKey = "tenant_id"
	DefaultTenantHeader     = "x-tenant-id"
	DefaultTenantQuery      = "tenant_id"
)

type tenantOptions struct {
	contextKey         string
	headerName         string
	queryParam         string
	bypassRoles        map[string]bool
	errorMessage       string
	checker            tenantguard.MembershipChecker
	resolver           tenantguard.MembershipResolver
	principalExtractor func(*gin.Context) tenantguard.Principal
}

// TenantOption configures RequireTenant middleware behavior.
type TenantOption func(*tenantOptions)

// WithTenantContextKey sets the context key used to store/retrieve the tenant ID.
// Empty or whitespace-only values are ignored.
func WithTenantContextKey(key string) TenantOption {
	return func(o *tenantOptions) {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			o.contextKey = trimmed
		}
	}
}

// WithTenantHeader sets the HTTP request header used for tenant ID extraction.
// Empty or whitespace-only values are ignored.
func WithTenantHeader(header string) TenantOption {
	return func(o *tenantOptions) {
		if trimmed := strings.TrimSpace(header); trimmed != "" {
			o.headerName = trimmed
		}
	}
}

// WithTenantQuery sets the URL query parameter used for tenant ID extraction.
// Empty or whitespace-only values are ignored.
func WithTenantQuery(param string) TenantOption {
	return func(o *tenantOptions) {
		if trimmed := strings.TrimSpace(param); trimmed != "" {
			o.queryParam = trimmed
		}
	}
}

// WithBypassRoles defines roles that are permitted to bypass the mandatory tenant check
// (e.g. cross-tenant platform administrators).
func WithBypassRoles(roles ...string) TenantOption {
	return func(o *tenantOptions) {
		for _, r := range roles {
			o.bypassRoles[strings.ToUpper(strings.TrimSpace(r))] = true
		}
	}
}

// WithMembershipChecker enforces cross-tenant membership verification via checker
// before admitting the resolved (including header/query-switched) tenant ID.
func WithMembershipChecker(checker tenantguard.MembershipChecker) TenantOption {
	return func(o *tenantOptions) {
		o.checker = checker
	}
}

// WithMembershipResolver enforces cross-tenant membership verification via resolver
// before admitting the resolved (including header/query-switched) tenant ID.
// Takes precedence over WithMembershipChecker when both are configured.
func WithMembershipResolver(resolver tenantguard.MembershipResolver) TenantOption {
	return func(o *tenantOptions) {
		o.resolver = resolver
	}
}

// WithPrincipalExtractor customizes how the authenticated tenantguard.Principal is
// extracted from the Gin context during membership verification.
// When omitted, the principal is derived from JWT claims via GetClaims(c).
func WithPrincipalExtractor(fn func(*gin.Context) tenantguard.Principal) TenantOption {
	return func(o *tenantOptions) {
		o.principalExtractor = fn
	}
}

// RequireTenant ensures that the incoming request has a non-empty tenant identifier
// and, when a membership checker or resolver is configured (directly or via
// tenantguard.WithMembershipResolver on the request context), verifies caller
// membership before admitting the tenant (including switched tenants).
//
// Without membership verification configured, the tenant ID is resolved from:
//  1. Existing Gin context key (e.g. set by prior auth middleware)
//  2. JWT claims (if present in context)
//  3. HTTP header (defaults to "x-tenant-id")
//  4. URL query parameter (defaults to "tenant_id")
//
// When membership verification is configured, an explicit header or query tenant ID
// takes precedence so switched-tenant requests are strictly verified before admission.
// Missing tenant IDs abort with HTTP 400 ("TENANT_REQUIRED"). Missing caller identity,
// denied membership, or verifier errors fail closed with HTTP 403 ("TENANT_FORBIDDEN").
func RequireTenant(opts ...TenantOption) gin.HandlerFunc {
	cfg := &tenantOptions{
		contextKey:   DefaultTenantContextKey,
		headerName:   DefaultTenantHeader,
		queryParam:   DefaultTenantQuery,
		bypassRoles:  make(map[string]bool),
		errorMessage: "Tenant ID required via header (" + DefaultTenantHeader + ") or query parameter (" + DefaultTenantQuery + ")",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	return func(c *gin.Context) {
		if msg := checkDuplicateTenantSources(c, cfg); msg != "" {
			abortTenantError(c, http.StatusBadRequest, "INVALID_TENANT", msg)
			return
		}

		resolver, hasVerifier := resolveTenantVerifier(c, cfg)
		tenantID := resolveRequestTenant(c, cfg, hasVerifier)
		if tenantID != "" && !isValidTenantID(tenantID) {
			abortTenantError(c, http.StatusBadRequest, "INVALID_TENANT", "invalid tenant identifier")
			return
		}
		principal := extractGinPrincipal(c, cfg)

		if hasBypassRole(principal.Roles, cfg.bypassRoles) {
			if tenantID != "" {
				bindTenant(c, cfg.contextKey, tenantID)
			}
			c.Next()
			return
		}

		if tenantID == "" {
			abortTenantError(c, http.StatusBadRequest, "TENANT_REQUIRED", cfg.errorMessage)
			return
		}

		if hasVerifier {
			if msg, ok := verifyGinTenantMembership(c, principal, tenantID, resolver, cfg.checker); !ok {
				abortTenantError(c, http.StatusForbidden, "TENANT_FORBIDDEN", msg)
				return
			}
		}

		bindTenant(c, cfg.contextKey, tenantID)
		c.Next()
	}
}

func checkDuplicateTenantSources(c *gin.Context, cfg *tenantOptions) string {
	if len(c.Request.Header.Values(cfg.headerName)) > 1 {
		return "multiple tenant headers are not allowed"
	}
	if c.Request.URL != nil && len(c.Request.URL.Query()[cfg.queryParam]) > 1 {
		return "multiple tenant query parameters are not allowed"
	}
	return ""
}

func resolveTenantVerifier(c *gin.Context, cfg *tenantOptions) (tenantguard.MembershipResolver, bool) {
	resolver := cfg.resolver
	if resolver == nil && cfg.checker == nil {
		resolver = tenantguard.MembershipResolverFromContext(c.Request.Context())
	}
	return resolver, resolver != nil || cfg.checker != nil
}

func isValidTenantID(id string) bool {
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func resolveRequestTenant(c *gin.Context, cfg *tenantOptions, preferRequested bool) string {
	if preferRequested {
		if h := strings.TrimSpace(c.GetHeader(cfg.headerName)); h != "" {
			return h
		}
		if q := strings.TrimSpace(c.Query(cfg.queryParam)); q != "" {
			return q
		}
	}
	return ExtractTenantID(c, cfg.contextKey, cfg.headerName, cfg.queryParam)
}

func extractGinPrincipal(c *gin.Context, cfg *tenantOptions) tenantguard.Principal {
	var p tenantguard.Principal
	if cfg.principalExtractor != nil {
		p = cfg.principalExtractor(c)
	} else if claims := GetClaims(c); claims != nil {
		if claims.UserID != uuid.Nil {
			p.UserID = claims.UserID.String()
		}
		p.Subject = claims.Subject
		p.Roles = append([]string(nil), claims.Roles...)
	}
	p.UserID = strings.TrimSpace(p.UserID)
	p.Subject = strings.TrimSpace(p.Subject)
	return p
}

func hasBypassRole(roles []string, bypass map[string]bool) bool {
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

func verifyGinTenantMembership(
	c *gin.Context,
	principal tenantguard.Principal,
	tenantID string,
	resolver tenantguard.MembershipResolver,
	checker tenantguard.MembershipChecker,
) (string, bool) {
	if resolver != nil {
		if principal.UserID == "" && principal.Subject == "" {
			return "missing user identity for tenant verification", false
		}
		allowed, err := resolver.HasMembership(c.Request.Context(), principal, tenantID)
		if err != nil || !allowed {
			return "access to requested tenant denied", false
		}
		return "", true
	}

	userID := principal.UserID
	if userID == "" {
		userID = principal.Subject
	}
	if userID == "" {
		return "missing user identity for tenant verification", false
	}
	allowed, err := checker(c.Request.Context(), userID, tenantID)
	if err != nil || !allowed {
		return "access to requested tenant denied", false
	}
	return "", true
}

func bindTenant(c *gin.Context, contextKey, tenantID string) {
	c.Set(contextKey, tenantID)
	c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), tenantID))
}

func abortTenantError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"success": false,
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}

// ExtractTenantID retrieves the active tenant identifier from context, claims, headers, or query.
func ExtractTenantID(c *gin.Context, contextKey, headerName, queryParam string) string {
	if contextKey == "" {
		contextKey = DefaultTenantContextKey
	}
	if headerName == "" {
		headerName = DefaultTenantHeader
	}
	if queryParam == "" {
		queryParam = DefaultTenantQuery
	}

	// 1. Direct Gin context lookup
	if val, exists := c.Get(contextKey); exists {
		if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}

	// 2. JWT claims lookup
	if claims := GetClaims(c); claims != nil && claims.TenantID.String() != "00000000-0000-0000-0000-000000000000" && claims.TenantID.String() != "" {
		return claims.TenantID.String()
	}

	// 3. Request Header lookup
	if h := strings.TrimSpace(c.GetHeader(headerName)); h != "" {
		return h
	}

	// 4. URL query lookup
	return strings.TrimSpace(c.Query(queryParam))
}
