// SPDX-License-Identifier: MIT

package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultHeaderName is the default HTTP header checked for idempotency keys.
	DefaultHeaderName = "Idempotency-Key"

	// FingerprintHeader is the internal header under which the request
	// fingerprint is stored alongside a cached response. It is never sent to
	// clients on replay.
	FingerprintHeader = "X-Idempotency-Request-Fingerprint"

	// DefaultMaxFingerprintBytes is the number of request body bytes hashed
	// into the request fingerprint.
	DefaultMaxFingerprintBytes int64 = 1 << 20

	defaultCleanupTimeout = 5 * time.Second
	maxStorageKeyLen      = 255
)

// ErrorHandler writes the error response for missing keys (400
// MISSING_IDEMPOTENCY_KEY), key reuse with a different request (422
// IDEMPOTENCY_KEY_MISMATCH), concurrent duplicates (409
// IDEMPOTENCY_IN_PROGRESS) and store failures (500 IDEMPOTENCY_STORE_ERROR).
type ErrorHandler func(w http.ResponseWriter, r *http.Request, status int, code, message string)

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
	// MaxFingerprintBytes bounds how many request body bytes are hashed into
	// the request fingerprint (default DefaultMaxFingerprintBytes).
	MaxFingerprintBytes int64
	// ErrorHandler overrides the JSON error bodies; nil uses the defaults.
	ErrorHandler ErrorHandler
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

// WithKeyScope sets the principal part of the storage key namespace, for
// example the authenticated user or tenant ID. Stored keys are always also
// scoped by HTTP method and route path. Without WithKeyScope, the principal
// part is a SHA-256 digest of the Authorization header (or, when absent, the
// Cookie header), so identical client keys from different callers never
// collide or replay each other's responses. Services that authenticate in a
// way the request headers do not show should set this explicitly.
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
// rather than caching a truncated body. Defaults to DefaultMaxResponseBytes;
// non-positive values are ignored.
func WithMaxResponseBytes(n int64) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if n > 0 {
			o.MaxResponseBytes = n
		}
	}
}

// WithMaxFingerprintBytes bounds how many request body bytes are read and
// hashed into the request fingerprint. Bytes beyond n are not compared.
// Non-positive values are ignored.
func WithMaxFingerprintBytes(n int64) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if n > 0 {
			o.MaxFingerprintBytes = n
		}
	}
}

// WithErrorHandler overrides the JSON error responses written by Middleware.
func WithErrorHandler(fn ErrorHandler) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if fn != nil {
			o.ErrorHandler = fn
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

// DefaultKeyScope returns the principal part used when no WithKeyScope is
// configured: a digest of the Authorization header, or of the Cookie header
// when no Authorization header is present, or "" for anonymous requests.
func DefaultKeyScope(r *http.Request) string {
	cred := r.Header.Get("Authorization")
	kind := "a:"
	if cred == "" {
		cred = r.Header.Get("Cookie")
		kind = "c:"
	}
	if cred == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(kind + cred))
	return hex.EncodeToString(sum[:])
}

func frame(b *strings.Builder, part string) {
	b.WriteString(strconv.Itoa(len(part)))
	b.WriteByte(':')
	b.WriteString(part)
	b.WriteByte('|')
}

// BuildStorageKey returns the store key for rawKey: a length-prefixed framing
// of the HTTP method, the route path, the principal scope (scopeFn, or
// DefaultKeyScope when nil) and the client key, hashed when it would exceed
// 255 bytes.
func BuildStorageKey(scopeFn KeyScopeFunc, r *http.Request, rawKey string) string {
	if scopeFn == nil {
		scopeFn = DefaultKeyScope
	}
	path := ""
	if r.URL != nil {
		path = r.URL.Path
	}
	var b strings.Builder
	b.WriteString("v2|")
	frame(&b, r.Method)
	frame(&b, path)
	frame(&b, scopeFn(r))
	b.WriteString(rawKey)
	framed := b.String()
	if len(framed) > maxStorageKeyLen {
		sum := sha256.Sum256([]byte(framed))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return framed
}

// requestFingerprint hashes the method, path, query and the first maxBytes of
// the body, and restores r.Body so the handler still reads the full body.
func requestFingerprint(r *http.Request, maxBytes int64) (string, error) {
	h := sha256.New()
	path, query := "", ""
	if r.URL != nil {
		path, query = r.URL.Path, r.URL.RawQuery
	}
	var b strings.Builder
	frame(&b, r.Method)
	frame(&b, path)
	frame(&b, query)
	_, _ = io.WriteString(h, b.String())
	if r.Body != nil && r.Body != http.NoBody {
		buf, err := io.ReadAll(io.LimitReader(r.Body, maxBytes))
		if err != nil {
			return "", err
		}
		_, _ = h.Write(buf)
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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

// Flush forwards to the underlying writer when it supports http.Flusher.
func (rw *responseRecorder) Flush() {
	if !rw.headerWritten {
		rw.headerWritten = true
		rw.statusCode = http.StatusOK
	}
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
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
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if cfg.MaxFingerprintBytes <= 0 {
		cfg.MaxFingerprintBytes = DefaultMaxFingerprintBytes
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = writeDefaultError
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
					cfg.ErrorHandler(w, r, http.StatusBadRequest, "MISSING_IDEMPOTENCY_KEY", "missing idempotency key")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			fingerprint, err := requestFingerprint(r, cfg.MaxFingerprintBytes)
			if err != nil {
				cfg.ErrorHandler(w, r, http.StatusBadRequest, "INVALID_REQUEST_BODY", "failed to read request body")
				return
			}
			key := BuildStorageKey(cfg.KeyScope, r, rawKey)
			ctx := r.Context()
			exists, record, err := store.Lock(ctx, key)
			if err != nil {
				cfg.ErrorHandler(w, r, http.StatusInternalServerError, "IDEMPOTENCY_STORE_ERROR", "idempotency store error")
				return
			}

			if handleExistingRecord(w, r, &cfg, exists, record, fingerprint) {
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
			finalizeResponse(ctx, store, &cfg, key, rec, fingerprint)
		})
	}
}

func writeDefaultError(w http.ResponseWriter, _ *http.Request, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + message + `","code":"` + code + `"}`))
}

func handleExistingRecord(w http.ResponseWriter, r *http.Request, cfg *MiddlewareOptions, exists bool, record *Record, fingerprint string) bool {
	if !exists {
		return false
	}
	storeErr := func() {
		cfg.ErrorHandler(w, r, http.StatusInternalServerError, "IDEMPOTENCY_STORE_ERROR", "idempotency store error")
	}
	if record == nil {
		storeErr()
		return true
	}
	switch record.Status {
	case StatusInProgress:
		cfg.ErrorHandler(w, r, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", "idempotent operation already in progress")
		return true
	case StatusCompleted:
		if record.Response == nil {
			storeErr()
			return true
		}
		if stored := storedFingerprint(record.Response.Headers); stored != "" && stored != fingerprint {
			cfg.ErrorHandler(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_MISMATCH",
				"idempotency key was already used for a different request")
			return true
		}
		serveCachedResponse(w, record)
		return true
	default:
		storeErr()
		return true
	}
}

func storedFingerprint(headers map[string][]string) string {
	for k, v := range headers {
		if strings.EqualFold(k, FingerprintHeader) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

func finalizeResponse(ctx context.Context, store Store, cfg *MiddlewareOptions, key string, rec *responseRecorder, fingerprint string) {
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
		headers[FingerprintHeader] = []string{fingerprint}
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
	switch canonical {
	case "X-Request-Id", "Set-Cookie", FingerprintHeader:
		// Never replay another response's session cookies or internal metadata.
		return true
	}
	if _, ok := hopByHopHeaders[canonical]; ok {
		return true
	}
	_, nominated := connTokens[canonical]
	return nominated
}
