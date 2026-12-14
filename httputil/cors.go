// SPDX-License-Identifier: MIT

package httputil

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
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
//   - "*" is never matched when cfg.AllowCredentials is true.
//   - "*.example.com" wildcard entries strictly require HTTPS origins with empty
//     userinfo, path, query, and fragment, and enforce exact DNS label boundaries.
//   - AllowedOriginPatterns only evaluate syntactically valid HTTP(S) origins
//     without userinfo, path, query, or fragment components.
func MatchCORSOrigin(origin string, cfg CORSConfig) (allowed, isWildcard bool) {
	if origin == "" {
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

func parseStrictOrigin(origin string) (*url.URL, bool) {
	u, err := url.Parse(origin)
	if err != nil {
		return nil, false
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, false
	}
	if u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, false
	}
	if u.Host == "" || strings.HasSuffix(u.Host, ":") || u.Hostname() == "" {
		return nil, false
	}
	return u, true
}

func isValidOriginSyntax(origin string) bool {
	_, ok := parseStrictOrigin(origin)
	return ok
}

func isValidDomainLabels(s string) bool {
	return s != "" && !strings.HasPrefix(s, ".") && !strings.HasSuffix(s, ".") && !strings.Contains(s, "..")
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

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			allowed, isStar := MatchCORSOrigin(origin, cfg)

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
