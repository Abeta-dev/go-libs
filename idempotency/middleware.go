// SPDX-License-Identifier: MIT

package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultHeaderName is the default HTTP header checked for idempotency keys.
	DefaultHeaderName = "Idempotency-Key"

	defaultCleanupTimeout = 5 * time.Second
	maxStorageKeyLen      = 255
)

// KeyScopeFunc derives an isolation namespace from an HTTP request (for example,
// tenant ID, authenticated actor, HTTP method, and route) so identical client
// Idempotency-Key headers never collide or replay across security boundaries.
type KeyScopeFunc func(*http.Request) string

// MiddlewareOptions configures standard net/http idempotency middleware.
type MiddlewareOptions struct {
	HeaderName        string
	EnforceHeader     bool
	IgnoredMethods    map[string]struct{}
	StatusCodeMatcher func(code int) bool
	KeyScope          KeyScopeFunc
	MaxResponseBytes  int64
}

// MiddlewareOption sets configuration parameters for idempotency middleware.
type MiddlewareOption func(*MiddlewareOptions)

// WithHeaderName overrides the header checked for idempotency keys.
func WithHeaderName(header string) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if header != "" {
			o.HeaderName = header
		}
	}
}

// WithEnforceHeader mandates the presence of the idempotency key for unsafe HTTP methods.
// When enabled, requests without the header return 400 Bad Request.
func WithEnforceHeader(enforce bool) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		o.EnforceHeader = enforce
	}
}

// WithIgnoredMethods specifies methods that bypass idempotency checking (e.g. GET, HEAD, OPTIONS).
func WithIgnoredMethods(methods ...string) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		o.IgnoredMethods = make(map[string]struct{}, len(methods))
		for _, m := range methods {
			o.IgnoredMethods[strings.ToUpper(m)] = struct{}{}
		}
	}
}

// WithStatusCodeMatcher sets a predicate determining whether a response should be cached.
func WithStatusCodeMatcher(matcher func(code int) bool) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if matcher != nil {
			o.StatusCodeMatcher = matcher
		}
	}
}

// WithKeyScope namespaces stored idempotency keys using a collision-free
// length-prefixed framing of fn(r) and the client key, preventing cross-tenant
// or cross-endpoint replay attacks.
func WithKeyScope(fn func(*http.Request) string) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if fn != nil {
			o.KeyScope = fn
		}
	}
}

// WithMaxResponseBytes bounds the maximum number of response body bytes buffered
// for idempotency replay. Responses exceeding n bytes still stream cleanly to the
// client, drop the in-memory capture buffer, and release the idempotency lock
// rather than caching a truncated body. Non-positive values are ignored.
func WithMaxResponseBytes(n int64) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if n > 0 {
			o.MaxResponseBytes = n
		}
	}
}

var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

func buildStorageKey(scopeFn KeyScopeFunc, r *http.Request, rawKey string) string {
	if scopeFn == nil {
		if len(rawKey) > maxStorageKeyLen {
			sum := sha256.Sum256([]byte("u:" + rawKey))
			return "sha256:" + hex.EncodeToString(sum[:])
		}
		return rawKey
	}
	scope := scopeFn(r)
	framed := "s:" + strconv.Itoa(len(scope)) + ":" + scope + ":" + rawKey
	if len(framed) > maxStorageKeyLen {
		sum := sha256.Sum256([]byte(framed))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return framed
}

type responseRecorder struct {
	http.ResponseWriter
	statusCode    int
	headerWritten bool
	body          bytes.Buffer
	maxBytes      int64
	overflowed    bool
}

func (rw *responseRecorder) WriteHeader(code int) {
	if rw.headerWritten {
		return
	}
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		rw.ResponseWriter.WriteHeader(code)
		return
	}
	rw.headerWritten = true
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseRecorder) Write(b []byte) (int, error) {
	if !rw.headerWritten {
		rw.headerWritten = true
		rw.statusCode = http.StatusOK
	}
	if !rw.overflowed {
		if rw.maxBytes > 0 && int64(rw.body.Len())+int64(len(b)) > rw.maxBytes {
			rw.overflowed = true
			rw.body.Reset()
		} else {
			_, _ = rw.body.Write(b)
		}
	}
	return rw.ResponseWriter.Write(b)
}

func (rw *responseRecorder) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// Middleware creates universal net/http middleware using any idempotency Store backend.
func Middleware(store Store, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := MiddlewareOptions{
		HeaderName: DefaultHeaderName,
		IgnoredMethods: map[string]struct{}{
			http.MethodGet:     {},
			http.MethodHead:    {},
			http.MethodOptions: {},
		},
		StatusCodeMatcher: func(code int) bool {
			// Cache 2xx, 3xx, and 4xx responses; 5xx errors unlock to allow retries
			return code >= 200 && code < 500
		},
	}

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ignored := cfg.IgnoredMethods[r.Method]; ignored {
				next.ServeHTTP(w, r)
				return
			}

			rawKey := strings.TrimSpace(r.Header.Get(cfg.HeaderName))
			if rawKey == "" {
				if cfg.EnforceHeader {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"missing idempotency key","code":"MISSING_IDEMPOTENCY_KEY"}`))
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			key := buildStorageKey(cfg.KeyScope, r, rawKey)
			ctx := r.Context()
			exists, record, err := store.Lock(ctx, key)
			if err != nil {
				writeStoreError(w)
				return
			}

			if handleExistingRecord(w, exists, record) {
				return
			}

			rec := &responseRecorder{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
				maxBytes:       cfg.MaxResponseBytes,
			}

			defer func() {
				if p := recover(); p != nil {
					cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
					defer cancel()
					_ = store.Unlock(cleanupCtx, key)
					panic(p)
				}
			}()

			next.ServeHTTP(rec, r)
			finalizeResponse(ctx, store, &cfg, key, rec)
		})
	}
}

func writeStoreError(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write([]byte(`{"error":"idempotency store error","code":"IDEMPOTENCY_STORE_ERROR"}`))
}

func handleExistingRecord(w http.ResponseWriter, exists bool, record *Record) bool {
	if !exists {
		return false
	}
	if record == nil {
		writeStoreError(w)
		return true
	}
	switch record.Status {
	case StatusInProgress:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"idempotent operation already in progress","code":"IDEMPOTENCY_IN_PROGRESS"}`))
		return true
	case StatusCompleted:
		if record.Response == nil {
			writeStoreError(w)
			return true
		}
		serveCachedResponse(w, record)
		return true
	default:
		writeStoreError(w)
		return true
	}
}

func finalizeResponse(ctx context.Context, store Store, cfg *MiddlewareOptions, key string, rec *responseRecorder) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
	defer cancel()

	if !rec.overflowed && cfg.StatusCodeMatcher(rec.statusCode) {
		src := rec.Header()
		connTokens := connectionHeaderTokens(src)
		headers := make(map[string][]string, len(src))
		for k, v := range src {
			canonical := http.CanonicalHeaderKey(k)
			if isSkippedReplayHeader(canonical, connTokens) {
				continue
			}
			headers[canonical] = append([]string(nil), v...)
		}
		resp := Response{
			StatusCode: rec.statusCode,
			Headers:    headers,
			Body:       rec.body.Bytes(),
		}
		if err := store.Save(cleanupCtx, key, resp); err != nil {
			_ = store.Unlock(cleanupCtx, key)
		}
		return
	}
	// Server error or oversized response: release lock so client can retry
	_ = store.Unlock(cleanupCtx, key)
}

func serveCachedResponse(w http.ResponseWriter, record *Record) {
	dst := w.Header()
	connTokens := connectionHeaderTokens(record.Response.Headers)
	for hKey, hVals := range record.Response.Headers {
		canonical := http.CanonicalHeaderKey(hKey)
		if isSkippedReplayHeader(canonical, connTokens) {
			continue
		}
		dst[canonical] = append([]string(nil), hVals...)
	}
	dst.Set("X-Cache-Lookup", "HIT - Idempotency")
	w.WriteHeader(record.Response.StatusCode)
	// #nosec G705 -- Writing cached HTTP response body for idempotent request replay.
	_, _ = w.Write(record.Response.Body)
}

func connectionHeaderTokens(headers map[string][]string) map[string]struct{} {
	var tokens map[string]struct{}
	for k, vals := range headers {
		if !strings.EqualFold(k, "Connection") {
			continue
		}
		for _, v := range vals {
			for _, part := range strings.Split(v, ",") {
				if name := strings.TrimSpace(part); name != "" {
					if tokens == nil {
						tokens = make(map[string]struct{})
					}
					tokens[http.CanonicalHeaderKey(name)] = struct{}{}
				}
			}
		}
	}
	return tokens
}

func isSkippedReplayHeader(canonical string, connTokens map[string]struct{}) bool {
	if canonical == "X-Request-Id" {
		return true
	}
	if _, ok := hopByHopHeaders[canonical]; ok {
		return true
	}
	_, nominated := connTokens[canonical]
	return nominated
}
