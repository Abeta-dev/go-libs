// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"net/http"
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

func isTimeoutExempt(path string, exemptPaths []string) bool {
	for _, p := range exemptPaths {
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(path, p) {
				return true
			}
			continue
		}
		if path == p {
			return true
		}
	}
	return false
}

// Timeout attaches a context deadline of duration d to each incoming request
// via context.WithTimeout unless d <= 0 or the request path is exempt.
// The cancel function is always deferred on handler return to avoid timer leaks.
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
			if isTimeoutExempt(r.URL.Path, cfg.exemptPaths) {
				next.ServeHTTP(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
