// SPDX-License-Identifier: MIT

package cacheepoch

import (
	"context"
	"net/http"
	"strings"
)

const headerExposeHeaders = "Access-Control-Expose-Headers"

type middlewareConfig struct {
	headerName   string
	userIDFn     func(*http.Request) string
	exposeHeader bool
	globalOnly   bool
	omitZeroUser bool
}

// MiddlewareOption configures the HTTP middleware returned by Middleware.
type MiddlewareOption func(*middlewareConfig)

// WithHeaderName overrides the response header name used to emit encoded epochs
// (default DefaultHeaderName, "X-Cache-Epoch"). Blank, control/non-ASCII-tainted,
// or invalid RFC 9110 header token names are ignored fail-closed.
func WithHeaderName(name string) MiddlewareOption {
	return func(c *middlewareConfig) {
		if hasControlOrNonASCII(name) {
			return
		}
		trimmed := strings.Trim(name, " ")
		if isValidHeaderName(trimmed) {
			c.headerName = http.CanonicalHeaderKey(trimmed)
		}
	}
}

// WithUserIDFunc configures a request extractor that returns the authenticated
// user ID for per-user epoch stamping. Returning an empty string stamps the
// global epoch with u:0 by default, or global-only "g:<global>" when
// WithOmitZeroUser(true) is enabled. Ignored when WithGlobalOnly(true) is set.
func WithUserIDFunc(fn func(*http.Request) string) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.userIDFn = fn
	}
}

// WithExposeHeader controls whether the middleware appends the configured epoch
// header name to Access-Control-Expose-Headers non-destructively so cross-origin
// browser clients can read it.
func WithExposeHeader(expose bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.exposeHeader = expose
	}
}

// WithGlobalOnly configures the middleware to query only the global epoch
// (skipping any WithUserIDFunc lookup) and emit global-only "g:<global>"
// headers without a ":u:0" suffix. Already-stamped headers from an inner
// authenticated middleware remain untouched (zero duplicate headers). Defaults
// to false for full backward compatibility.
func WithGlobalOnly(enabled bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.globalOnly = enabled
	}
}

// WithOmitZeroUser configures the middleware to emit global-only "g:<global>"
// headers (omitting ":u:0") whenever no per-user epoch is resolved (anonymous,
// public, or 401 routes where userID is empty, or authenticated users whose
// per-user epoch is 0), while emitting "g:<global>:u:<user>" when User > 0.
// Already-stamped headers from an inner middleware remain untouched. Defaults
// to false for full backward compatibility.
func WithOmitZeroUser(omit bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.omitZeroUser = omit
	}
}

// Middleware returns a stdlib net/http middleware that stamps the encoded
// cache-invalidation epoch header ("g:<global>:u:<user>", or global-only
// "g:<global>" when WithGlobalOnly or WithOmitZeroUser is enabled) onto HTTP
// responses immediately before response headers are committed (WriteHeader,
// Write, Flush, or handler completion for implicit 200 responses).
//
// Stamping lazily on header commit lets handlers that call BumpGlobal or
// BumpUser emit the updated epoch on the very same response, preserves an
// already-stamped header from an inner authenticated middleware when nested
// inside a global outer middleware, ignores 1xx informational status codes
// without premature stamping, delegates Flush cleanly through
// http.NewResponseController (supporting Go 1.20+ Unwrap-only wrappers and SSE
// streams), and fails open on nil services or transient Store errors so
// cache-epoch outages never break API responses.
//
// For per-user epochs, mount Middleware after authentication middleware so
// WithUserIDFunc can read the authenticated identity from r.Context(), or pair
// an outer global Middleware (e.g. WithGlobalOnly(true)) with an inner
// authenticated Middleware.
func Middleware(svc *Service, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := middlewareConfig{
		headerName: DefaultHeaderName,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		if next == nil {
			return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		}
		if !svc.isInitialized() {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ew := &epochResponseWriter{
				w:            w,
				req:          r,
				svc:          svc,
				headerName:   cfg.headerName,
				userIDFn:     cfg.userIDFn,
				exposeHeader: cfg.exposeHeader,
				globalOnly:   cfg.globalOnly,
				omitZeroUser: cfg.omitZeroUser,
			}
			next.ServeHTTP(ew, r)
			if !ew.headerWritten {
				ew.stamp()
			}
		})
	}
}

type epochResponseWriter struct {
	w             http.ResponseWriter
	req           *http.Request
	svc           *Service
	headerName    string
	userIDFn      func(*http.Request) string
	exposeHeader  bool
	globalOnly    bool
	omitZeroUser  bool
	headerWritten bool
}

func (w *epochResponseWriter) Header() http.Header {
	return w.w.Header()
}

func (w *epochResponseWriter) WriteHeader(code int) {
	if w.headerWritten {
		return
	}
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		w.w.WriteHeader(code)
		return
	}
	w.headerWritten = true
	w.stamp()
	w.w.WriteHeader(code)
}

func (w *epochResponseWriter) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	return w.w.Write(p)
}

func (w *epochResponseWriter) Flush() {
	_ = w.FlushError()
}

func (w *epochResponseWriter) FlushError() error {
	if !supportsFlush(w.w) {
		return http.ErrNotSupported
	}
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.w).Flush()
}

func (w *epochResponseWriter) Unwrap() http.ResponseWriter {
	return w.w
}

func supportsFlush(w http.ResponseWriter) bool {
	for w != nil {
		switch u := w.(type) {
		case interface{ FlushError() error }:
			return true
		case http.Flusher:
			return true
		case interface{ Unwrap() http.ResponseWriter }:
			w = u.Unwrap()
		default:
			return false
		}
	}
	return false
}

func (w *epochResponseWriter) stamp() {
	h := w.w.Header()
	if h.Get(w.headerName) != "" {
		if w.exposeHeader {
			mergeExposeHeader(h, w.headerName)
		}
		return
	}
	var ctx context.Context
	var userID string
	if w.req != nil {
		ctx = w.req.Context()
		if !w.globalOnly && w.userIDFn != nil {
			userID = w.userIDFn(w.req)
		}
	}
	ep, err := w.svc.Epochs(ctx, userID)
	if err != nil {
		return
	}
	h.Set(w.headerName, formatEpochHeader(ep, w.globalOnly, w.omitZeroUser))
	if w.exposeHeader {
		mergeExposeHeader(h, w.headerName)
	}
}

func formatEpochHeader(ep Epochs, globalOnly, omitZeroUser bool) string {
	if globalOnly || (omitZeroUser && ep.User == 0) {
		return FormatGlobalHeader(ep.Global)
	}
	return FormatHeader(ep)
}

func hasControlOrNonASCII(s string) bool {
	for i := range len(s) {
		if s[i] < ' ' || s[i] >= 0x7f {
			return true
		}
	}
	return false
}

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if c == ' ' || strings.IndexByte("()<>@,;:\\\"/[]?={}", c) >= 0 {
			return false
		}
	}
	return true
}

func mergeExposeHeader(h http.Header, headerName string) {
	existing := h.Values(headerExposeHeaders)
	if len(existing) == 0 {
		h.Set(headerExposeHeaders, headerName)
		return
	}
	var sb strings.Builder
	for _, raw := range existing {
		for part := range strings.SplitSeq(raw, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			if strings.EqualFold(trimmed, headerName) {
				return
			}
			if sb.Len() > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(trimmed)
		}
	}
	if sb.Len() > 0 {
		sb.WriteString(", ")
	}
	sb.WriteString(headerName)
	h.Set(headerExposeHeaders, sb.String())
}
