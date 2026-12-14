// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"net/http"
	"path"
	"strings"
	"time"
)

type timeoutConfig struct {
	exemptPaths []string
}

// TimeoutOption configures the Timeout middleware.
type TimeoutOption func(*timeoutConfig)

// WithTimeoutExemptPaths excludes matching request paths from receiving a context
// deadline (for example, long-lived SSE or WebSocket endpoints). An entry ending
// with "/" matches any path carrying that prefix; all other entries match exactly.
func WithTimeoutExemptPaths(paths ...string) TimeoutOption {
	return func(c *timeoutConfig) {
		for _, p := range paths {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				c.exemptPaths = append(c.exemptPaths, trimmed)
			}
		}
	}
}

func isTimeoutExempt(rawPath string, exemptPaths []string) bool {
	if len(exemptPaths) == 0 || rawPath == "" {
		return false
	}
	cleaned := path.Clean(rawPath)
	hasTrailingSlash := strings.HasSuffix(rawPath, "/") && cleaned != "/"
	for _, p := range exemptPaths {
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(cleaned, p) || (hasTrailingSlash && cleaned+"/" == p) {
				return true
			}
			continue
		}
		if cleaned == p {
			return true
		}
	}
	return false
}

// Timeout attaches a context deadline of duration d to each incoming request
// via context.WithTimeout unless d <= 0 or the canonicalized request path is
// exempt. The cancel function is always deferred on handler return to avoid
// timer leaks.
func Timeout(d time.Duration, opts ...TimeoutOption) Middleware {
	var cfg timeoutConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if d <= 0 {
		return func(next http.Handler) http.Handler {
			return next
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var reqPath string
			if r.URL != nil {
				reqPath = r.URL.Path
			}
			if isTimeoutExempt(reqPath, cfg.exemptPaths) {
				next.ServeHTTP(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
