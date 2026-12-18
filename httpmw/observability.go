// SPDX-License-Identifier: MIT

package httpmw

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/abeta-dev/go-libs/logger"
	"github.com/abeta-dev/go-libs/ratelimit"
	"github.com/abeta-dev/go-libs/requestid"
)

// statusResponseWriter captures status code and bytes written while preserving
// http.Flusher and Unwrap() for SSE and http.ResponseController compatibility.
type statusResponseWriter struct {
	http.ResponseWriter
	statusCode    int
	bytesWritten  int64
	headerWritten bool
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if w.headerWritten {
		return
	}
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.statusCode = code
	w.headerWritten = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytesWritten += int64(n)
	return n, err
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		w.headerWritten = true
		f.Flush()
	}
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// ── Recovery (pure stdlib, zero OTel) ─────────────────────────────────────────

// RecoveryErrorWriter writes a custom HTTP error response after a panic is
// recovered and before any response headers have been committed.
type RecoveryErrorWriter func(w http.ResponseWriter, r *http.Request, recovered any)

type recoveryConfig struct {
	logger      *slog.Logger
	errorWriter RecoveryErrorWriter
}

// RecoveryOption configures the stdlib Recovery middleware.
type RecoveryOption func(*recoveryConfig)

// WithRecoveryLogger overrides the structured logger used for recovered panics.
func WithRecoveryLogger(l *slog.Logger) RecoveryOption {
	return func(c *recoveryConfig) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithRecoveryErrorWriter overrides the default HTTP 500 JSON error envelope
// when a panic is recovered before any response headers have been written.
func WithRecoveryErrorWriter(fn func(w http.ResponseWriter, r *http.Request, recovered any)) RecoveryOption {
	return func(c *recoveryConfig) {
		if fn != nil {
			c.errorWriter = fn
		}
	}
}

// Recovery traps panics in downstream net/http handlers, logs structured stack
// traces via slog, and returns a safe HTTP 500 JSON response (or invokes
// WithRecoveryErrorWriter) if headers have not already been committed, without
// pulling OpenTelemetry or Gin dependencies. Per the net/http.Server contract,
// http.ErrAbortHandler is re-panicked immediately.
func Recovery(opts ...RecoveryOption) Middleware {
	cfg := recoveryConfig{
		logger: slog.New(slog.NewJSONHandler(os.Stderr, nil)),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sw := &statusResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			defer func() {
				if rec := recover(); rec != nil {
					if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
						panic(rec)
					}
					route := r.Pattern
					if route == "" {
						route = r.URL.Path
					}
					cfg.logger.Error("PANIC RECOVERED",
						slog.Any("error", rec),
						slog.String("request_id", requestid.FromContext(r.Context())),
						slog.String("route", route),
						slog.String("path", r.URL.Path),
						slog.String("stack", string(debug.Stack())),
					)
					if sw.headerWritten {
						return
					}
					if cfg.errorWriter != nil {
						invokeRecoveryErrorWriter(cfg.errorWriter, w, r, rec)
						return
					}
					writeJSONStatus(w, http.StatusInternalServerError,
						`{"error":"Internal Server Error","code":"INTERNAL_ERROR"}`)
				}
			}()
			next.ServeHTTP(sw, r)
		})
	}
}

func invokeRecoveryErrorWriter(writer RecoveryErrorWriter, w http.ResponseWriter, r *http.Request, rec any) {
	defer func() {
		_ = recover()
	}()
	writer(w, r, rec)
}

// ── Logger ────────────────────────────────────────────────────────────────────

type loggerConfig struct {
	logger         *slog.Logger
	trustedProxies []*net.IPNet
	skipPaths      []string
	routeResolver  func(*http.Request) string
	minStatus      int
	slowThreshold  time.Duration
}

// LoggerOption configures the stdlib Logger middleware.
type LoggerOption func(*loggerConfig)

// WithLogger sets a custom structured slog.Logger for HTTP access logging.
func WithLogger(l *slog.Logger) LoggerOption {
	return func(c *loggerConfig) {
		c.logger = l
	}
}

// WithTrustedProxies configures trusted proxy CIDRs for RealIP extraction in access logs.
func WithTrustedProxies(cidrs ...string) LoggerOption {
	nets := ratelimit.ParseTrustedProxies(cidrs...)
	return func(c *loggerConfig) {
		c.trustedProxies = append(c.trustedProxies, nets...)
	}
}

// WithSkipPaths excludes matching request paths from access log emission (for
// example, "/healthz", "/readyz", or prefix "/internal/"). An entry ending with
// "/" matches any path carrying that prefix; all other entries match exactly.
func WithSkipPaths(paths ...string) LoggerOption {
	return func(c *loggerConfig) {
		for _, p := range paths {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				c.skipPaths = append(c.skipPaths, trimmed)
			}
		}
	}
}

// WithRouteResolver resolves a low-cardinality route pattern for the logged
// "path" attribute (preventing sensitive path tokens from leaking into access
// logs). When fn returns an empty string, r.URL.Path is used as fallback.
func WithRouteResolver(fn func(*http.Request) string) LoggerOption {
	return func(c *loggerConfig) {
		c.routeResolver = fn
	}
}

// WithMinStatus restricts access log emission to requests whose HTTP response
// status is greater than or equal to minStatus (unless WithSlowThreshold also
// triggers). Values <= 0 disable status filtering.
func WithMinStatus(minStatus int) LoggerOption {
	return func(c *loggerConfig) {
		c.minStatus = minStatus
	}
}

// WithSlowThreshold emits access logs for requests whose latency is greater than
// or equal to d. When combined with WithMinStatus, a request is logged if either
// status >= minStatus or latency >= d. Values <= 0 disable latency filtering.
func WithSlowThreshold(d time.Duration) LoggerOption {
	return func(c *loggerConfig) {
		c.slowThreshold = d
	}
}

// ShouldLogRequest evaluates minStatus and slowThreshold filtering rules shared
// by httpmw.Logger and ginmw.Logger.
func ShouldLogRequest(minStatus int, slowThreshold time.Duration, status int, latency time.Duration) bool {
	if minStatus <= 0 && slowThreshold <= 0 {
		return true
	}
	if minStatus > 0 && status >= minStatus {
		return true
	}
	return slowThreshold > 0 && latency >= slowThreshold
}

// Logger enriches r.Context() with a request-scoped slog.Logger carrying
// request_id and emits structured access logs upon request completion unless
// suppressed by WithSkipPaths, WithMinStatus, or WithSlowThreshold.
func Logger(opts ...LoggerOption) Middleware {
	var cfg loggerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			baseLogger := cfg.logger
			if baseLogger == nil {
				baseLogger = logger.FromContext(r.Context())
			}

			reqID := requestid.FromContext(r.Context())
			if reqID != "" {
				r = r.WithContext(logger.WithContext(r.Context(), baseLogger.With(slog.String("request_id", reqID))))
			}

			sw := &statusResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(sw, r)

			rawPath := requestURLPath(r)
			if matchPathPatterns(rawPath, cfg.skipPaths) {
				return
			}
			latency := time.Since(start)
			if !ShouldLogRequest(cfg.minStatus, cfg.slowThreshold, sw.statusCode, latency) {
				return
			}

			logPath := rawPath
			if cfg.routeResolver != nil {
				if resolved := strings.TrimSpace(cfg.routeResolver(r)); resolved != "" {
					logPath = resolved
				}
			}

			baseLogger.Info("HTTP request handled",
				slog.String("request_id", reqID),
				slog.String("method", r.Method),
				slog.String("path", logPath),
				slog.Int("status", sw.statusCode),
				slog.Int64("bytes", sw.bytesWritten),
				slog.Duration("latency", latency),
				slog.String("client_ip", ratelimit.RealIP(r, cfg.trustedProxies...)),
			)
		})
	}
}

func requestURLPath(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	return r.URL.Path
}
