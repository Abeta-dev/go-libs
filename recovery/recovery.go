// SPDX-License-Identifier: MIT

// Package recovery provides panic-trapping middleware with structured stack trace logging.
package recovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ErrorWriter writes a custom HTTP error response after a panic is recovered
// and before any response headers have been committed.
type ErrorWriter func(w http.ResponseWriter, r *http.Request, recovered any)

// Option defines a functional configuration modifier for the recovery telemetry.
type Option func(*config)

type config struct {
	logger            *slog.Logger
	panicHook         func(r *http.Request, recovered any, stack []byte)
	errorWriter       ErrorWriter
	disableDefaultLog bool
}

// WithLogger overrides the default stderr structured logger natively.
func WithLogger(l *slog.Logger) Option {
	return func(c *config) {
		c.logger = l
	}
}

// WithPanicHook registers a custom callback invoked on panic recovery with the
// HTTP request, recovered value, and captured stack trace. This enables callers
// to emit logs or metrics via any framework without forcing slog lock-in.
func WithPanicHook(fn func(r *http.Request, recovered any, stack []byte)) Option {
	return func(c *config) {
		c.panicHook = fn
	}
}

// WithErrorWriter registers a custom response writer strategy invoked when a
// panic is recovered before any response headers or body have been written.
func WithErrorWriter(fn func(w http.ResponseWriter, r *http.Request, recovered any)) Option {
	return func(c *config) {
		if fn != nil {
			c.errorWriter = fn
		}
	}
}

// WithDisableDefaultLog suppresses the built-in slog error log on panic recovery,
// intended for callers that handle panic logging through WithPanicHook.
func WithDisableDefaultLog() Option {
	return func(c *config) {
		c.disableDefaultLog = true
	}
}

type responseTracker struct {
	http.ResponseWriter
	headerWritten bool
}

func (w *responseTracker) WriteHeader(code int) {
	if w.headerWritten {
		return
	}
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.headerWritten = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseTracker) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.headerWritten = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *responseTracker) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		w.headerWritten = true
		f.Flush()
	}
}

func (w *responseTracker) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Middleware returns a standard net/http middleware that recovers from panics and
// writes a generic 500 JSON API contract (or invokes WithErrorWriter) if headers
// have not already been committed. Per the net/http.Server contract, http.ErrAbortHandler
// is re-panicked immediately without logging or writing a response.
// It structurally logs the stack trace and marks active OpenTelemetry spans with codes.Error and exception events.
func Middleware(opts ...Option) func(http.Handler) http.Handler {
	cfg := &config{
		logger: slog.New(slog.NewJSONHandler(os.Stderr, nil)),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tw := &responseTracker{ResponseWriter: w}
			defer func() {
				if rec := recover(); rec != nil {
					if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
						panic(rec)
					}
					recordPanic(cfg, r, rec)
					if tw.headerWritten {
						return
					}
					if cfg.errorWriter != nil {
						invokeErrorWriter(cfg.errorWriter, w, r, rec)
						return
					}

					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"error":   "Internal Server Error",
						"message": "The server encountered an unexpected condition that prevented it from fulfilling the request.",
					})
				}
			}()

			next.ServeHTTP(tw, r)
		})
	}
}

func recordPanic(cfg *config, r *http.Request, rec any) {
	route := r.Pattern
	if route == "" {
		route = r.URL.Path
	}
	if route == "" {
		route = "unmatched"
	}

	var recErr error
	if e, ok := rec.(error); ok {
		recErr = e
	} else {
		recErr = fmt.Errorf("panic: %v", rec)
	}

	span := trace.SpanFromContext(r.Context())
	if span != nil {
		span.SetStatus(codes.Error, fmt.Sprintf("panic: %v", rec))
		span.RecordError(recErr, trace.WithStackTrace(true))
		span.SetAttributes(
			attribute.String("http.route", route),
			attribute.Int("http.status_code", http.StatusInternalServerError),
		)
	}

	stack := debug.Stack()
	if !cfg.disableDefaultLog && cfg.logger != nil {
		cfg.logger.Error("PANIC RECOVERED",
			slog.Any("error", rec),
			slog.String("stack", string(stack)),
			slog.String("route", route),
			slog.String("path", r.URL.Path),
		)
	}
	if cfg.panicHook != nil {
		invokePanicHook(cfg.panicHook, r, rec, stack)
	}
}

func invokePanicHook(hook func(r *http.Request, recovered any, stack []byte), r *http.Request, rec any, stack []byte) {
	defer func() {
		_ = recover()
	}()
	hook(r, rec, stack)
}

func invokeErrorWriter(writer ErrorWriter, w http.ResponseWriter, r *http.Request, rec any) {
	defer func() {
		_ = recover()
	}()
	writer(w, r, rec)
}
