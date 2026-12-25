// SPDX-License-Identifier: MIT

package ginmw

import (
	"net/http"
	"strings"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Default tenant extraction constants.
const (
	DefaultTenantContextKey = "tenant_id"
	DefaultTenantHeader     = httpmw.DefaultTenantHeader
	DefaultTenantQuery      = httpmw.DefaultTenantQuery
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
	allowUnverified    bool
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
			if normalized := strings.ToUpper(strings.TrimSpace(r)); normalized != "" {
				o.bypassRoles[normalized] = true
			}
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

// WithUnverifiedTenantHeader admits a tenant ID taken from the request header or
// query parameter even when no membership checker or resolver is configured.
//
// Without this option, RequireTenant fails closed (403 TENANT_FORBIDDEN) when
// the only tenant source is client-supplied and nothing can verify it. Use it
// only behind a trusted gateway that strips and re-sets the tenant header.
func WithUnverifiedTenantHeader() TenantOption {
	return func(o *tenantOptions) {
		o.allowUnverified = true
	}
}

// RequireTenant ensures that the incoming request has a non-empty tenant identifier
// and, when a membership checker or resolver is configured (directly or via
// tenantguard.WithMembershipResolver on the request context), verifies caller
// membership before admitting the tenant (including switched tenants).
//
// With no verifier configured, only a tenant that is already bound to the
// request or carried in the JWT claims is admitted; a tenant that comes only
// from the header or query parameter is rejected with 403 TENANT_FORBIDDEN
// unless WithUnverifiedTenantHeader is set.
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
		if msg := httpmw.CheckDuplicateTenantSources(c.Request, cfg.headerName, cfg.queryParam); msg != "" {
			abortTenantError(c, http.StatusBadRequest, "INVALID_TENANT", msg)
			return
		}

		resolver, hasVerifier := resolveTenantVerifier(c, cfg)
		principal := extractGinPrincipal(c, cfg)
		isBypass := httpmw.HasBypassRole(principal.Roles, cfg.bypassRoles)

		tenantID, fromRequest := resolveRequestTenant(c, cfg, hasVerifier || isBypass)
		if tenantID != "" && !httpmw.IsValidTenantID(tenantID) {
			abortTenantError(c, http.StatusBadRequest, "INVALID_TENANT", "invalid tenant identifier")
			return
		}

		if isBypass {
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
			if msg, ok := httpmw.VerifyTenantMembership(c.Request.Context(), principal, tenantID, resolver, cfg.checker); !ok {
				abortTenantError(c, http.StatusForbidden, "TENANT_FORBIDDEN", msg)
				return
			}
		} else if fromRequest && !cfg.allowUnverified {
			abortTenantError(c, http.StatusForbidden, "TENANT_FORBIDDEN", "missing tenant membership verifier")
			return
		}

		bindTenant(c, cfg.contextKey, tenantID)
		c.Next()
	}
}

func resolveTenantVerifier(c *gin.Context, cfg *tenantOptions) (tenantguard.MembershipResolver, bool) {
	resolver := cfg.resolver
	if resolver == nil && cfg.checker == nil {
		resolver = tenantguard.MembershipResolverFromContext(c.Request.Context())
	}
	return resolver, resolver != nil || cfg.checker != nil
}

// resolveRequestTenant returns the tenant to enforce and whether it came from
// the client-controlled header or query parameter.
func resolveRequestTenant(c *gin.Context, cfg *tenantOptions, preferRequested bool) (string, bool) {
	requested := func() string {
		if h := strings.Trim(c.GetHeader(cfg.headerName), " \t"); h != "" {
			return h
		}
		return strings.Trim(c.Query(cfg.queryParam), " \t")
	}
	if preferRequested {
		if r := requested(); r != "" {
			return r, true
		}
	}
	if t := trustedGinTenant(c, cfg.contextKey); t != "" {
		return t, false
	}
	if preferRequested {
		return "", false
	}
	r := requested()
	return r, r != ""
}

// trustedGinTenant returns a tenant ID from server-controlled sources only:
// the gin context key, the tenantguard request context, or JWT claims.
func trustedGinTenant(c *gin.Context, contextKey string) string {
	if val, exists := c.Get(contextKey); exists {
		if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if c.Request != nil {
		if tid := tenantguard.TenantIDFromContext(c.Request.Context()); tid != "" {
			return tid
		}
	}
	if claims := GetClaims(c); claims != nil && claims.TenantID != uuid.Nil {
		return claims.TenantID.String()
	}
	return ""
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

func bindTenant(c *gin.Context, contextKey, tenantID string) {
	discardStaleRBAC(c, tenantID)
	c.Set(contextKey, tenantID)
	c.Request = c.Request.WithContext(tenantguard.WithTenantID(c.Request.Context(), tenantID))
}

func abortTenantError(c *gin.Context, status int, code, message string) {
	abortJSON(c, status, gin.H{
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

	if t := trustedGinTenant(c, contextKey); t != "" {
		return t
	}

	if h := strings.TrimSpace(c.GetHeader(headerName)); h != "" {
		return h
	}

	return strings.TrimSpace(c.Query(queryParam))
}
