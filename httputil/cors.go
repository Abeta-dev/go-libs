// SPDX-License-Identifier: MIT

package httputil

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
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

func addVaryOrigin(h http.Header) {
	for _, v := range h.Values("Vary") {
		for _, token := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "Origin") {
				return
			}
		}
	}
	h.Add("Vary", "Origin")
}

// CORS creates universal standard net/http middleware that enforces CORS headers and handles preflight OPTIONS requests.
func CORS(cfg CORSConfig) func(http.Handler) http.Handler {
	methods := strings.Join(cfg.AllowedMethods, ", ")
	headers := strings.Join(cfg.AllowedHeaders, ", ")
	exposed := strings.Join(cfg.ExposeHeaders, ", ")
	variesByOrigin := hasOriginSpecificRule(cfg)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			allowed, isStar := MatchCORSOrigin(origin, cfg)

			if variesByOrigin {
				addVaryOrigin(w.Header())
			}

			if allowed {
				if isStar {
					w.Header().Set("Access-Control-Allow-Origin", "*")
				} else {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					addVaryOrigin(w.Header())
					if cfg.AllowCredentials {
						w.Header().Set("Access-Control-Allow-Credentials", "true")
					}
				}
				if methods != "" {
					w.Header().Set("Access-Control-Allow-Methods", methods)
				}
				if headers != "" {
					w.Header().Set("Access-Control-Allow-Headers", headers)
				}
				if exposed != "" {
					w.Header().Set("Access-Control-Expose-Headers", exposed)
				}
			}

			if r.Method == http.MethodOptions {
				if cfg.RejectDisallowedPreflight && origin != "" && !allowed {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
