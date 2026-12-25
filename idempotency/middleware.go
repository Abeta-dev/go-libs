// SPDX-License-Identifier: MIT

package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"math"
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

	// DefaultMaxFingerprintBytes is the maximum number of request body bytes
	// buffered and hashed into the request fingerprint. Requests whose body
	// exceeds this limit are rejected with HTTP 413 IDEMPOTENCY_BODY_TOO_LARGE
	// rather than silently truncated.
	DefaultMaxFingerprintBytes int64 = 1 << 20

	defaultCleanupTimeout = 5 * time.Second
	maxStorageKeyLen      = 255
)

var (
	errBodyTooLarge = errors.New("idempotency: request body exceeds fingerprint limit")
	framePipeSep    = [...]byte{'|'}
)

// ErrorHandler writes the error response for missing/invalid keys (400
// MISSING_IDEMPOTENCY_KEY / INVALID_IDEMPOTENCY_KEY / INVALID_REQUEST_BODY),
// oversized bodies (413 IDEMPOTENCY_BODY_TOO_LARGE), key reuse with a different
// request (422 IDEMPOTENCY_KEY_MISMATCH), concurrent duplicates (409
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
	// MaxFingerprintBytes bounds how many request body bytes are buffered and
	// hashed into the request fingerprint (default DefaultMaxFingerprintBytes).
	// Bodies exceeding this limit fail closed with 413 IDEMPOTENCY_BODY_TOO_LARGE.
	MaxFingerprintBytes int64
	// ErrorHandler overrides the JSON error bodies; nil uses the defaults.
	ErrorHandler ErrorHandler
}

// MiddlewareOption sets configuration parameters for idempotency middleware.
type MiddlewareOption func(*MiddlewareOptions)

// WithHeaderName overrides the header checked for idempotency keys.
func WithHeaderName(header string) MiddlewareOption {
	return func(o *MiddlewareOptions) {
		if trimmed := strings.TrimSpace(header); trimmed != "" {
			o.HeaderName = trimmed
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
			if norm := strings.ToUpper(strings.TrimSpace(m)); norm != "" {
				o.IgnoredMethods[norm] = struct{}{}
			}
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
// part is a collision-free SHA-256 digest of all non-blank Authorization header
// values (or Cookie, or X-API-Key when absent), so identical client keys from
// different callers never collide or replay each other's responses. Services
// that authenticate in a way the request headers do not show should set this
// explicitly.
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

// WithMaxFingerprintBytes bounds the maximum request body size buffered and
// hashed into the request fingerprint. Requests whose body exceeds n bytes
// fail closed with HTTP 413 IDEMPOTENCY_BODY_TOO_LARGE so truncated prefixes
// can never bypass key-reuse detection. Non-positive values are ignored.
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
// configured: a collision-free SHA-256 digest of all non-blank Authorization
// header values, or of all non-blank Cookie header values when Authorization
// is absent, or of all non-blank X-API-Key header values when both are absent,
// or "" for anonymous requests.
func DefaultKeyScope(r *http.Request) string {
	if r == nil {
		return ""
	}
	if digest, ok := hashHeaderCredential(r.Header, "Authorization", "a"); ok {
		return digest
	}
	if digest, ok := hashHeaderCredential(r.Header, "Cookie", "c"); ok {
		return digest
	}
	if digest, ok := hashHeaderCredential(r.Header, "X-API-Key", "k"); ok {
		return digest
	}
	return ""
}

func hashHeaderCredential(hdr http.Header, name, domain string) (string, bool) {
	vals := hdr.Values(name)
	var h hash.Hash
	for _, v := range vals {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if h == nil {
			h = sha256.New()
			hashFramed(h, domain)
		}
		hashFramed(h, trimmed)
	}
	if h == nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func frame(b *strings.Builder, part string) {
	b.WriteString(strconv.Itoa(len(part)))
	b.WriteByte(':')
	b.WriteString(part)
	b.WriteByte('|')
}

func hashFramed(h hash.Hash, part string) {
	var lenBuf [24]byte
	buf := strconv.AppendInt(lenBuf[:0], int64(len(part)), 10)
	buf = append(buf, ':')
	_, _ = h.Write(buf)
	_, _ = io.WriteString(h, part)
	_, _ = h.Write(framePipeSep[:])
}

// BuildStorageKey returns the store key for rawKey: a length-prefixed framing
// of the HTTP method, the escaped route path, the principal scope (scopeFn, or
// DefaultKeyScope when nil) and the client key, hashed when it would exceed
// 255 bytes.
func BuildStorageKey(scopeFn KeyScopeFunc, r *http.Request, rawKey string) string {
	if scopeFn == nil {
		scopeFn = DefaultKeyScope
	}
	method, path, scope := "", "", ""
	if r != nil {
		method = r.Method
		if r.URL != nil {
			path = r.URL.EscapedPath()
		}
		scope = scopeFn(r)
	}
	var b strings.Builder
	b.Grow(3 + len(method) + len(path) + len(scope) + len(rawKey) + 24)
	b.WriteString("v2|")
	frame(&b, method)
	frame(&b, path)
	frame(&b, scope)
	b.WriteString(rawKey)
	framed := b.String()
	if len(framed) > maxStorageKeyLen {
		sum := sha256.Sum256([]byte(framed))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return framed
}

type restoredBody struct {
	io.Reader
	io.Closer
}

// requestFingerprint hashes the method, escaped path, query and full request
// body up to maxBytes, failing closed with errBodyTooLarge when the body
// exceeds maxBytes (or an upstream http.MaxBytesReader limit), and restores
// r.Body cleanly for downstream handlers without double-closing the original
// io.ReadCloser.
func requestFingerprint(r *http.Request, maxBytes int64) (string, error) {
	h := sha256.New()
	path, query := "", ""
	if r.URL != nil {
		path, query = r.URL.EscapedPath(), r.URL.RawQuery
	}
	hashFramed(h, r.Method)
	hashFramed(h, path)
	hashFramed(h, query)
	if r.Body != nil && r.Body != http.NoBody {
		limit := maxBytes
		if limit < math.MaxInt64 {
			limit++
		}
		origBody := r.Body
		buf, err := io.ReadAll(io.LimitReader(origBody, limit))
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				return "", errBodyTooLarge
			}
			return "", err
		}
		if int64(len(buf)) > maxBytes {
			return "", errBodyTooLarge
		}
		_, _ = h.Write(buf)
		r.Body = &restoredBody{Reader: bytes.NewReader(buf), Closer: origBody}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type responseRecorder struct {
	http.ResponseWriter
	statusCode       int
	headerWritten    bool
	committedHeaders map[string][]string
	body             bytes.Buffer
	maxBytes         int64
	overflowed       bool
	cacheStatus      func(int) bool
}

func (rw *responseRecorder) snapshotHeaders(code int) {
	if rw.cacheStatus(code) {
		rw.committedHeaders = captureReplayHeaders(rw.Header())
	}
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
	rw.snapshotHeaders(code)
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseRecorder) Write(b []byte) (int, error) {
	if !rw.headerWritten {
		rw.headerWritten = true
		rw.statusCode = http.StatusOK
		rw.snapshotHeaders(http.StatusOK)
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

// Flush forwards to the underlying writer via http.ResponseController so
// Go 1.20+ Unwrap()-only outer wrappers flush cleanly.
func (rw *responseRecorder) Flush() {
	if !rw.headerWritten {
		if err := http.NewResponseController(rw.ResponseWriter).Flush(); err == nil {
			rw.headerWritten = true
			rw.statusCode = http.StatusOK
			rw.snapshotHeaders(http.StatusOK)
		}
		return
	}
	_ = http.NewResponseController(rw.ResponseWriter).Flush()
}

func (rw *responseRecorder) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func resolveMiddlewareOptions(opts ...MiddlewareOption) MiddlewareOptions {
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
	return cfg
}

func extractIdempotencyKey(hdr http.Header, name string) (key string, conflict bool) {
	for _, v := range hdr.Values(name) {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if key == "" {
			key = trimmed
			continue
		}
		if trimmed != key {
			return "", true
		}
	}
	return key, false
}

// Middleware creates universal net/http middleware using any idempotency Store backend.
func Middleware(store Store, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := resolveMiddlewareOptions(opts...)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ignored := cfg.IgnoredMethods[r.Method]; ignored {
				next.ServeHTTP(w, r)
				return
			}

			rawKey, conflict := extractIdempotencyKey(r.Header, cfg.HeaderName)
			if conflict {
				cfg.ErrorHandler(w, r, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "conflicting idempotency key headers")
				return
			}
			if rawKey == "" {
				if cfg.EnforceHeader {
					cfg.ErrorHandler(w, r, http.StatusBadRequest, "MISSING_IDEMPOTENCY_KEY", "missing idempotency key")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if store == nil {
				cfg.ErrorHandler(w, r, http.StatusInternalServerError, "IDEMPOTENCY_STORE_ERROR", "idempotency store error")
				return
			}

			executeIdempotent(w, r, next, store, &cfg, rawKey)
		})
	}
}

func executeIdempotent(w http.ResponseWriter, r *http.Request, next http.Handler, store Store, cfg *MiddlewareOptions, rawKey string) {
	fingerprint, err := requestFingerprint(r, cfg.MaxFingerprintBytes)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			cfg.ErrorHandler(w, r, http.StatusRequestEntityTooLarge, "IDEMPOTENCY_BODY_TOO_LARGE",
				"request body exceeds idempotency fingerprint limit")
			return
		}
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

	if handleExistingRecord(w, r, cfg, exists, record, fingerprint) {
		return
	}

	rec := &responseRecorder{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
		maxBytes:       cfg.MaxResponseBytes,
		cacheStatus:    cfg.StatusCodeMatcher,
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
	finalizeResponse(ctx, store, cfg, key, rec, fingerprint)
}

func writeDefaultError(w http.ResponseWriter, _ *http.Request, status int, code, message string) {
	body, _ := json.Marshal(struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}{
		Error: message,
		Code:  code,
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body)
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
		if stored := storedFingerprint(record.Response.Headers); stored != "" && subtle.ConstantTimeCompare([]byte(stored), []byte(fingerprint)) != 1 {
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

func captureReplayHeaders(src http.Header) map[string][]string {
	connTokens := connectionHeaderTokens(src)
	headers := make(map[string][]string, len(src))
	for k, v := range src {
		canonical := http.CanonicalHeaderKey(k)
		if isSkippedReplayHeader(canonical, connTokens) {
			continue
		}
		headers[canonical] = append(headers[canonical], v...)
	}
	return headers
}

func finalizeResponse(ctx context.Context, store Store, cfg *MiddlewareOptions, key string, rec *responseRecorder, fingerprint string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
	defer cancel()

	if !rec.overflowed && cfg.StatusCodeMatcher(rec.statusCode) {
		headers := rec.committedHeaders
		if headers == nil {
			headers = captureReplayHeaders(rec.Header())
		}
		headers[FingerprintHeader] = []string{fingerprint}
		resp := Response{
			StatusCode: rec.statusCode,
			Headers:    headers,
			Body:       bytes.Clone(rec.body.Bytes()),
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
	seen := make(map[string]struct{}, len(record.Response.Headers))
	for hKey, hVals := range record.Response.Headers {
		canonical := http.CanonicalHeaderKey(hKey)
		if isSkippedReplayHeader(canonical, connTokens) {
			continue
		}
		if _, ok := seen[canonical]; !ok {
			seen[canonical] = struct{}{}
			dst[canonical] = append([]string(nil), hVals...)
		} else {
			dst[canonical] = append(dst[canonical], hVals...)
		}
	}
	dst.Set("X-Cache-Lookup", "HIT - Idempotency")
	w.WriteHeader(record.Response.StatusCode)
	if len(record.Response.Body) > 0 {
		// #nosec G705 -- Writing cached HTTP response body for idempotent request replay.
		_, _ = w.Write(record.Response.Body)
	}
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
	case "X-Request-Id", "Set-Cookie", "Set-Cookie2", "Authorization", "Www-Authenticate", FingerprintHeader:
		// Never store or replay session cookies, credentials, auth challenges, or internal metadata.
		return true
	}
	if _, ok := hopByHopHeaders[canonical]; ok {
		return true
	}
	_, nominated := connTokens[canonical]
	return nominated
}
