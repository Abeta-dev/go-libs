// SPDX-License-Identifier: MIT

package httputil

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// CORSConfig configures Cross-Origin Resource Sharing (CORS) behavior.
type CORSConfig struct {
	AllowedOrigins            []string
	AllowedOriginPatterns     []*regexp.Regexp
	AllowedMethods            []string
	AllowedHeaders            []string
	ExposeHeaders             []string
	MaxAge                    int
	AllowCredentials          bool
	RejectDisallowedPreflight bool
}

// DefaultCORSConfig provides standard REST API cross-origin defaults for the provided origins.
func DefaultCORSConfig(allowedOrigins ...string) CORSConfig {
	return CORSConfig{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "Authorization", "X-Requested-With", "Idempotency-Key"},
		ExposeHeaders:    []string{"Content-Disposition", "Content-Type", "Content-Length", "X-RateLimit-Remaining"},
		AllowCredentials: true,
	}
}

// HTTPSPreviewOriginPattern compiles a strict HTTPS-only anchored origin regular
// expression from hostPattern (for example, `my-app-[a-z0-9-]+\.preview\.example\.com`).
// Leading `^` and trailing `$` anchors are optional. Patterns containing scheme
// separators, paths, userinfo, query/fragment delimiters, or whitespace are rejected.
func HTTPSPreviewOriginPattern(hostPattern string) (*regexp.Regexp, error) {
	trimmed := strings.TrimSpace(hostPattern)
	trimmed = strings.TrimPrefix(trimmed, "^")
	trimmed = strings.TrimSuffix(trimmed, "$")
	if trimmed == "" {
		return nil, errors.New("httputil: empty preview origin host pattern")
	}
	if strings.ContainsAny(trimmed, " \t\r\n/@?#") {
		return nil, errors.New("httputil: preview origin host pattern must contain only host matching syntax")
	}
	return regexp.Compile("^https://(?:" + trimmed + ")$")
}

// MatchCORSOrigin reports whether origin is permitted by cfg and whether it
// matched an uncredentialed "*" wildcard rule.
//
// Security guarantees:
//   - "null" origins are never allowed or reflected.
//   - "*" is never matched when cfg.AllowCredentials is true.
//   - "*.example.com" wildcard entries strictly require HTTPS origins with empty
//     userinfo, path, query, and fragment, valid port bounds, and strict RFC 1123
//     DNS label boundaries.
//   - AllowedOriginPatterns only evaluate syntactically valid HTTP(S) origins
//     without userinfo, path, query, fragment, or invalid port components.
func MatchCORSOrigin(origin string, cfg CORSConfig) (allowed, isWildcard bool) {
	if origin == "" || strings.EqualFold(strings.TrimSpace(origin), "null") {
		return false, false
	}
	for _, o := range cfg.AllowedOrigins {
		trimmed := strings.TrimSpace(o)
		if trimmed == "*" {
			if !cfg.AllowCredentials {
				return true, true
			}
			continue
		}
		if trimmed == origin {
			return true, false
		}
		if strings.HasPrefix(trimmed, "*.") && matchWildcardOrigin(origin, trimmed) {
			return true, false
		}
	}
	if len(cfg.AllowedOriginPatterns) > 0 && isValidOriginSyntax(origin) {
		for _, re := range cfg.AllowedOriginPatterns {
			if re != nil && re.MatchString(origin) {
				return true, false
			}
		}
	}
	return false, false
}

func isValidPort(port string) bool {
	if port == "" {
		return true
	}
	p, err := strconv.Atoi(port)
	return err == nil && p >= 1 && p <= 65535
}

func hasOriginExtras(u *url.URL) bool {
	return u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != ""
}

func parseStrictOrigin(origin string) (*url.URL, bool) {
	if strings.ContainsAny(origin, "?#\\ \t\r\n") {
		return nil, false
	}
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") {
		return nil, false
	}
	u, err := url.Parse(origin)
	if err != nil || hasOriginExtras(u) {
		return nil, false
	}
	if u.Host == "" || strings.HasSuffix(u.Host, ":") || u.Hostname() == "" || !isValidPort(u.Port()) {
		return nil, false
	}
	return u, true
}

func isValidOriginSyntax(origin string) bool {
	_, ok := parseStrictOrigin(origin)
	return ok
}

func isValidDNSLabel(label string) bool {
	if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func isValidDomainLabels(s string) bool {
	if s == "" {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !isValidDNSLabel(label) {
			return false
		}
	}
	return true
}

func hasOriginSpecificRule(cfg CORSConfig) bool {
	if len(cfg.AllowedOriginPatterns) > 0 || cfg.RejectDisallowedPreflight {
		return true
	}
	for _, o := range cfg.AllowedOrigins {
		trimmed := strings.TrimSpace(o)
		if trimmed != "" && trimmed != "*" {
			return true
		}
	}
	return false
}

func matchWildcardOrigin(origin, pattern string) bool {
	domain := strings.ToLower(strings.TrimPrefix(pattern, "*."))
	if !isValidDomainLabels(domain) {
		return false
	}
	u, ok := parseStrictOrigin(origin)
	if !ok || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	suffix := "." + domain
	if host == domain || !strings.HasSuffix(host, suffix) {
		return false
	}
	return isValidDomainLabels(strings.TrimSuffix(host, suffix))
}

// MergeVaryHeaders merges extra header tokens into h's Vary header without
// clobbering existing values or duplicating tokens (case-insensitive).
func MergeVaryHeaders(h http.Header, extra ...string) {
	var stack [8]string
	tokens := stack[:0]
	addToken := func(raw string) {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			return
		}
		for _, existing := range tokens {
			if strings.EqualFold(existing, tok) {
				return
			}
		}
		tokens = append(tokens, tok)
	}
	for _, existing := range h.Values("Vary") {
		for part := range strings.SplitSeq(existing, ",") {
			addToken(part)
		}
	}
	for _, tok := range extra {
		addToken(tok)
	}
	if len(tokens) == 1 {
		h.Set("Vary", tokens[0])
	} else if len(tokens) > 1 {
		h.Set("Vary", strings.Join(tokens, ", "))
	}
}

type precomputedCORS struct {
	cfg            CORSConfig
	methods        string
	headers        string
	exposed        string
	maxAge         string
	variesByOrigin bool
}

func (p *precomputedCORS) writeAllowedHeaders(w http.ResponseWriter, origin string, isStar, isPreflight bool) {
	if isStar {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	} else {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		if !isPreflight {
			MergeVaryHeaders(w.Header(), "Origin")
		}
		if p.cfg.AllowCredentials {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
	}
	if p.methods != "" {
		w.Header().Set("Access-Control-Allow-Methods", p.methods)
	}
	if p.headers != "" {
		w.Header().Set("Access-Control-Allow-Headers", p.headers)
	}
	if p.exposed != "" {
		w.Header().Set("Access-Control-Expose-Headers", p.exposed)
	}
	if isPreflight && p.maxAge != "" {
		w.Header().Set("Access-Control-Max-Age", p.maxAge)
	}
}

func hasNonEmptyHeaderValue(vals []string) bool {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// NewCORSApplier precomputes CORS header strings for cfg and returns a reusable
// request evaluator that sets CORS/Vary response headers and reports
// (preflightStatus, isPreflight). Only genuine Fetch CORS preflight requests
// (OPTIONS + Origin + Access-Control-Request-Method) return isPreflight=true.
func NewCORSApplier(cfg CORSConfig) func(http.ResponseWriter, *http.Request) (preflightStatus int, isPreflight bool) {
	clonedCfg := cfg
	clonedCfg.AllowedOrigins = slices.Clone(cfg.AllowedOrigins)
	clonedCfg.AllowedOriginPatterns = slices.Clone(cfg.AllowedOriginPatterns)
	spec := precomputedCORS{
		cfg:            clonedCfg,
		methods:        strings.Join(cfg.AllowedMethods, ", "),
		headers:        strings.Join(cfg.AllowedHeaders, ", "),
		exposed:        strings.Join(cfg.ExposeHeaders, ", "),
		variesByOrigin: hasOriginSpecificRule(clonedCfg),
	}
	if cfg.MaxAge > 0 {
		spec.maxAge = strconv.Itoa(cfg.MaxAge)
	}

	return func(w http.ResponseWriter, r *http.Request) (int, bool) {
		origins := r.Header.Values("Origin")
		var origin string
		var allowed, isStar bool
		if len(origins) == 1 {
			origin = origins[0]
			allowed, isStar = MatchCORSOrigin(origin, spec.cfg)
		}
		hasOrigin := hasNonEmptyHeaderValue(origins)
		isPreflight := r.Method == http.MethodOptions &&
			hasOrigin &&
			strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")) != ""

		if isPreflight {
			MergeVaryHeaders(w.Header(), "Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers")
		} else if spec.variesByOrigin {
			MergeVaryHeaders(w.Header(), "Origin")
		}

		if allowed {
			spec.writeAllowedHeaders(w, origin, isStar, isPreflight)
		}

		if !isPreflight {
			return 0, false
		}
		if spec.cfg.RejectDisallowedPreflight && !allowed {
			return http.StatusForbidden, true
		}
		return http.StatusNoContent, true
	}
}

// CORS creates universal standard net/http middleware that enforces CORS headers
// and handles genuine CORS preflight OPTIONS requests (OPTIONS + Origin +
// Access-Control-Request-Method). Non-CORS OPTIONS requests pass through to next.
func CORS(cfg CORSConfig) func(http.Handler) http.Handler {
	apply := NewCORSApplier(cfg)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status, handled := apply(w, r); handled {
				w.WriteHeader(status)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
