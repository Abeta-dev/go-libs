// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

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
	allowUnverified    bool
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

// WithUnverifiedTenantHeader admits a tenant ID taken from the request header or
// query parameter even when no membership checker or resolver is configured.
//
// Without this option, RequireTenant fails closed (403 TENANT_FORBIDDEN) when
// the only tenant source is client-supplied and nothing can verify it. Use it
// only behind a trusted gateway that strips and re-sets the tenant header.
func WithUnverifiedTenantHeader() TenantOption {
	return func(c *tenantConfig) {
		c.allowUnverified = true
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
	if r == nil {
		return ""
	}
	headerVals := r.Header.Values(headerName)
	if len(headerVals) > 1 {
		return "multiple tenant headers are not allowed"
	}
	var queryVals []string
	if r.URL != nil && r.URL.RawQuery != "" && queryMayContainParam(r.URL.RawQuery, queryParam) {
		queryVals = r.URL.Query()[queryParam]
		if len(queryVals) > 1 {
			return "multiple tenant query parameters are not allowed"
		}
	}
	if len(headerVals) == 1 && len(queryVals) == 1 {
		h := strings.Trim(headerVals[0], " \t")
		q := strings.Trim(queryVals[0], " \t")
		if h != "" && q != "" && h != q {
			return "conflicting tenant header and query parameter"
		}
	}
	return ""
}

func queryMayContainParam(rawQuery, param string) bool {
	return strings.ContainsRune(rawQuery, '%') || strings.Contains(rawQuery, param)
}

// IsValidTenantID reports whether id is valid UTF-8, non-empty, at most 128
// bytes, and contains no control, whitespace, or Unicode format/BiDi characters.
func IsValidTenantID(id string) bool {
	if id == "" || len(id) > maxTenantIDLength || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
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
//
// With no verifier configured, only a tenant already bound to the request
// context is admitted; a tenant that comes only from the header or query
// parameter is rejected with 403 TENANT_FORBIDDEN unless
// WithUnverifiedTenantHeader is set.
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
			principal := extractHTTPPrincipal(r, cfg.principalExtractor)
			isBypass := HasBypassRole(principal.Roles, cfg.bypassRoles)

			tenantID, fromRequest := resolveHTTPTenant(r, cfg.headerName, cfg.queryParam, hasVerifier || isBypass)
			if tenantID != "" && !IsValidTenantID(tenantID) {
				writeTenantError(w, r, cfg.errorWriter, http.StatusBadRequest, "INVALID_TENANT", "invalid tenant identifier")
				return
			}

			if isBypass {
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
			} else if fromRequest && !cfg.allowUnverified {
				writeTenantError(w, r, cfg.errorWriter, http.StatusForbidden, "TENANT_FORBIDDEN", "missing tenant membership verifier")
				return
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

// resolveHTTPTenant returns the tenant to enforce and whether it came from the
// client-controlled header or query parameter.
func resolveHTTPTenant(r *http.Request, headerName, queryParam string, preferRequested bool) (string, bool) {
	requested := func() string {
		if h := strings.Trim(r.Header.Get(headerName), " \t"); h != "" {
			return h
		}
		if r.URL != nil && r.URL.RawQuery != "" && queryMayContainParam(r.URL.RawQuery, queryParam) {
			return strings.Trim(r.URL.Query().Get(queryParam), " \t")
		}
		return ""
	}
	if preferRequested {
		if req := requested(); req != "" {
			return req, true
		}
	}
	if id := TenantIDFromContext(r.Context()); id != "" {
		return id, false
	}
	if preferRequested {
		return "", false
	}
	req := requested()
	return req, req != ""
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
