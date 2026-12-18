// SPDX-License-Identifier: MIT

package httpmw

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultIdempotencyHeader is the default HTTP header inspected by Idempotency.
const (
	DefaultIdempotencyHeader         = "Idempotency-Key"
	defaultIdempotencyCleanupTimeout = 5 * time.Second
	maxIdempotencyStorageKeyLen      = 255
	defaultMemoryIdempotencyMaxKeys  = 10000
)

// IdempotencyStatus represents the lifecycle state of a stored idempotency record.
type IdempotencyStatus string

// Idempotency lifecycle states.
const (
	IdempotencyStatusInProgress IdempotencyStatus = "IN_PROGRESS"
	IdempotencyStatusCompleted  IdempotencyStatus = "COMPLETED"
)

// IdempotencyResponse captures an HTTP response stored for safe idempotent replay.
type IdempotencyResponse struct {
	StatusCode int
	Headers    map[string][]string
	Body       []byte
}

// IdempotencyRecord represents a stored idempotency lock or completed response.
type IdempotencyRecord struct {
	Status   IdempotencyStatus
	Response *IdempotencyResponse
}

// IdempotencyStore is the zero-dependency storage port used by httpmw.Idempotency.
// Keeping this port pure stdlib preserves httpmw's zero-pgx, zero-Gin, zero-OTel footprint.
type IdempotencyStore interface {
	Lock(ctx context.Context, key string) (exists bool, record *IdempotencyRecord, err error)
	Save(ctx context.Context, key string, response IdempotencyResponse) error
	Unlock(ctx context.Context, key string) error
	Delete(ctx context.Context, key string) error
}

// MemoryIdempotencyStore is a bounded, thread-safe in-memory IdempotencyStore
// for local development, single-instance BFFs, and tests.
type MemoryIdempotencyStore struct {
	mu         sync.Mutex
	records    map[string]*IdempotencyRecord
	order      *list.List
	elements   map[string]*list.Element
	maxEntries int
}

// NewMemoryIdempotencyStore creates an empty bounded thread-safe MemoryIdempotencyStore.
func NewMemoryIdempotencyStore() *MemoryIdempotencyStore {
	return &MemoryIdempotencyStore{
		records:    make(map[string]*IdempotencyRecord),
		order:      list.New(),
		elements:   make(map[string]*list.Element),
		maxEntries: defaultMemoryIdempotencyMaxKeys,
	}
}

func (s *MemoryIdempotencyStore) initLocked() {
	if s.records == nil {
		s.records = make(map[string]*IdempotencyRecord)
	}
	if s.order == nil {
		s.order = list.New()
	}
	if s.elements == nil {
		s.elements = make(map[string]*list.Element)
	}
}

func (s *MemoryIdempotencyStore) removeLocked(key string) {
	delete(s.records, key)
	if elem, ok := s.elements[key]; ok {
		s.order.Remove(elem)
		delete(s.elements, key)
	}
}

func (s *MemoryIdempotencyStore) evictOldestLocked() {
	limit := s.maxEntries
	if limit <= 0 {
		limit = defaultMemoryIdempotencyMaxKeys
	}
	for len(s.records) >= limit && s.order.Len() > 0 {
		oldest := s.order.Front().Value.(string)
		s.removeLocked(oldest)
	}
}

// Lock atomically claims key with IdempotencyStatusInProgress or returns an existing record.
func (s *MemoryIdempotencyStore) Lock(_ context.Context, key string) (bool, *IdempotencyRecord, error) {
	if key == "" {
		return false, nil, errors.New("httpmw: idempotency key cannot be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	if existing, ok := s.records[key]; ok {
		return true, cloneIdempotencyRecord(existing), nil
	}
	s.evictOldestLocked()
	s.records[key] = &IdempotencyRecord{Status: IdempotencyStatusInProgress}
	s.elements[key] = s.order.PushBack(key)
	return false, nil, nil
}

// Save stores the completed response for key.
func (s *MemoryIdempotencyStore) Save(_ context.Context, key string, response IdempotencyResponse) error {
	if key == "" {
		return errors.New("httpmw: idempotency key cannot be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	if _, exists := s.records[key]; !exists {
		s.evictOldestLocked()
		s.elements[key] = s.order.PushBack(key)
	}
	s.records[key] = &IdempotencyRecord{
		Status:   IdempotencyStatusCompleted,
		Response: cloneIdempotencyResponse(&response),
	}
	return nil
}

// Unlock releases an in-progress lock without affecting completed records.
func (s *MemoryIdempotencyStore) Unlock(_ context.Context, key string) error {
	if key == "" {
		return errors.New("httpmw: idempotency key cannot be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.records[key]; ok && existing.Status == IdempotencyStatusInProgress {
		s.removeLocked(key)
	}
	return nil
}

// Delete removes key regardless of status.
func (s *MemoryIdempotencyStore) Delete(_ context.Context, key string) error {
	if key == "" {
		return errors.New("httpmw: idempotency key cannot be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(key)
	return nil
}

func cloneIdempotencyRecord(r *IdempotencyRecord) *IdempotencyRecord {
	cp := &IdempotencyRecord{Status: r.Status}
	if r.Response != nil {
		cp.Response = cloneIdempotencyResponse(r.Response)
	}
	return cp
}

func cloneIdempotencyResponse(r *IdempotencyResponse) *IdempotencyResponse {
	hdrs := make(map[string][]string, len(r.Headers))
	for k, vals := range r.Headers {
		hdrs[k] = slices.Clone(vals)
	}
	return &IdempotencyResponse{
		StatusCode: r.StatusCode,
		Headers:    hdrs,
		Body:       slices.Clone(r.Body),
	}
}

type idempotencyConfig struct {
	headerName        string
	enforceHeader     bool
	ignoredMethods    map[string]struct{}
	statusCodeMatcher func(int) bool
	keyScope          func(*http.Request) string
	maxResponseBytes  int64
	errorWriter       ErrorWriter
}

// IdempotencyOption configures the stdlib Idempotency middleware.
type IdempotencyOption func(*idempotencyConfig)

// WithIdempotencyHeaderName overrides the header inspected for idempotency keys.
func WithIdempotencyHeaderName(header string) IdempotencyOption {
	return func(c *idempotencyConfig) {
		if trimmed := strings.TrimSpace(header); trimmed != "" {
			c.headerName = trimmed
		}
	}
}

// WithIdempotencyEnforceHeader mandates an idempotency key on non-ignored methods,
// rejecting missing keys with HTTP 400 MISSING_IDEMPOTENCY_KEY.
func WithIdempotencyEnforceHeader(enforce bool) IdempotencyOption {
	return func(c *idempotencyConfig) {
		c.enforceHeader = enforce
	}
}

// WithIdempotencyIgnoredMethods overrides HTTP methods that bypass idempotency checks.
func WithIdempotencyIgnoredMethods(methods ...string) IdempotencyOption {
	return func(c *idempotencyConfig) {
		m := make(map[string]struct{}, len(methods))
		for _, method := range methods {
			if norm := strings.ToUpper(strings.TrimSpace(method)); norm != "" {
				m[norm] = struct{}{}
			}
		}
		c.ignoredMethods = m
	}
}

// WithIdempotencyStatusCodeMatcher overrides which status codes are saved for replay.
func WithIdempotencyStatusCodeMatcher(matcher func(int) bool) IdempotencyOption {
	return func(c *idempotencyConfig) {
		if matcher != nil {
			c.statusCodeMatcher = matcher
		}
	}
}

// WithIdempotencyKeyScope namespaces stored keys with collision-free length-prefixed
// framing derived from fn(r) to prevent cross-tenant or cross-route replay.
func WithIdempotencyKeyScope(fn func(*http.Request) string) IdempotencyOption {
	return func(c *idempotencyConfig) {
		if fn != nil {
			c.keyScope = fn
		}
	}
}

// WithIdempotencyMaxResponseBytes bounds response body buffering for replay.
// Oversized responses stream cleanly to the client and release the lock.
func WithIdempotencyMaxResponseBytes(n int64) IdempotencyOption {
	return func(c *idempotencyConfig) {
		if n > 0 {
			c.maxResponseBytes = n
		}
	}
}

// WithIdempotencyErrorWriter overrides the JSON error envelope written on missing
// header (400), concurrent conflict (409), or store failure (500).
func WithIdempotencyErrorWriter(fn ErrorWriter) IdempotencyOption {
	return func(c *idempotencyConfig) {
		if fn != nil {
			c.errorWriter = fn
		}
	}
}

// Idempotency returns a zero-pgx stdlib net/http middleware providing two-phase
// atomic idempotency locking, scoped keys, bounded response capture, and replay.
// If store is nil, requests pass through untouched.
func Idempotency(store IdempotencyStore, opts ...IdempotencyOption) Middleware {
	if store == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	cfg := defaultIdempotencyConfig(opts...)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ignored := cfg.ignoredMethods[r.Method]; ignored {
				next.ServeHTTP(w, r)
				return
			}
			rawKey := strings.TrimSpace(r.Header.Get(cfg.headerName))
			if rawKey == "" {
				if cfg.enforceHeader {
					writeMiddlewareError(w, r, cfg.errorWriter, http.StatusBadRequest, "MISSING_IDEMPOTENCY_KEY", "missing idempotency key")
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			serveIdempotentRequest(w, r, next, store, &cfg, scopedIdempotencyKey(cfg.keyScope, r, rawKey))
		})
	}
}

func defaultIdempotencyConfig(opts ...IdempotencyOption) idempotencyConfig {
	cfg := idempotencyConfig{
		headerName: DefaultIdempotencyHeader,
		ignoredMethods: map[string]struct{}{
			http.MethodGet:     {},
			http.MethodHead:    {},
			http.MethodOptions: {},
		},
		statusCodeMatcher: func(code int) bool {
			return code >= 200 && code < 500
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func scopedIdempotencyKey(scopeFn func(*http.Request) string, r *http.Request, rawKey string) string {
	if scopeFn == nil {
		if len(rawKey) > maxIdempotencyStorageKeyLen {
			sum := sha256.Sum256([]byte("u:" + rawKey))
			return "sha256:" + hex.EncodeToString(sum[:])
		}
		return rawKey
	}
	scope := scopeFn(r)
	framed := "s:" + strconv.Itoa(len(scope)) + ":" + scope + ":" + rawKey
	if len(framed) > maxIdempotencyStorageKeyLen {
		sum := sha256.Sum256([]byte(framed))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return framed
}

func idempotencyCleanupCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), defaultIdempotencyCleanupTimeout)
}

func serveIdempotentRequest(w http.ResponseWriter, r *http.Request, next http.Handler, store IdempotencyStore, cfg *idempotencyConfig, key string) {
	ctx := r.Context()
	exists, record, err := store.Lock(ctx, key)
	if err != nil {
		writeMiddlewareError(w, r, cfg.errorWriter, http.StatusInternalServerError, "IDEMPOTENCY_STORE_ERROR", "idempotency store error")
		return
	}
	if exists {
		if record != nil && record.Status == IdempotencyStatusInProgress {
			writeMiddlewareError(w, r, cfg.errorWriter, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", "idempotent operation already in progress")
			return
		}
		if record != nil && record.Status == IdempotencyStatusCompleted && record.Response != nil {
			replayIdempotencyRecord(w, record.Response)
			return
		}
		writeMiddlewareError(w, r, cfg.errorWriter, http.StatusInternalServerError, "IDEMPOTENCY_STORE_ERROR", "corrupted idempotency record")
		return
	}

	capWriter := &idempotencyCaptureWriter{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
		maxBytes:       cfg.maxResponseBytes,
	}
	completed := false
	defer func() {
		if !completed {
			cleanupCtx, cancel := idempotencyCleanupCtx(ctx)
			defer cancel()
			_ = store.Unlock(cleanupCtx, key)
		}
	}()

	next.ServeHTTP(capWriter, r)
	completed = true
	finalizeIdempotencyResponse(ctx, store, cfg, key, capWriter)
}

func finalizeIdempotencyResponse(ctx context.Context, store IdempotencyStore, cfg *idempotencyConfig, key string, capWriter *idempotencyCaptureWriter) {
	cleanupCtx, cancel := idempotencyCleanupCtx(ctx)
	defer cancel()

	if !capWriter.overflowed && cfg.statusCodeMatcher(capWriter.statusCode) {
		hdrs := make(map[string][]string, len(capWriter.Header()))
		maps.Copy(hdrs, capWriter.Header().Clone())
		if err := store.Save(cleanupCtx, key, IdempotencyResponse{
			StatusCode: capWriter.statusCode,
			Headers:    hdrs,
			Body:       capWriter.body.Bytes(),
		}); err != nil {
			_ = store.Unlock(cleanupCtx, key)
		}
		return
	}
	_ = store.Unlock(cleanupCtx, key)
}

func isHopByHopHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailers", "Transfer-Encoding", "Upgrade":
		return true
	default:
		return false
	}
}

func replayIdempotencyRecord(w http.ResponseWriter, res *IdempotencyResponse) {
	dst := w.Header()
	for k, vals := range res.Headers {
		if strings.EqualFold(k, "X-Request-Id") && dst.Get("X-Request-Id") != "" {
			continue
		}
		if isHopByHopHeader(k) {
			continue
		}
		dst[http.CanonicalHeaderKey(k)] = slices.Clone(vals)
	}
	dst.Set("X-Cache-Lookup", "HIT - Idempotency")
	w.WriteHeader(res.StatusCode)
	// #nosec G705 -- Replaying stored idempotent response payload.
	_, _ = w.Write(res.Body)
}

type idempotencyCaptureWriter struct {
	http.ResponseWriter
	statusCode    int
	headerWritten bool
	body          bytes.Buffer
	maxBytes      int64
	overflowed    bool
}

func (w *idempotencyCaptureWriter) WriteHeader(code int) {
	if w.headerWritten {
		return
	}
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.headerWritten = true
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *idempotencyCaptureWriter) Write(p []byte) (int, error) {
	if !w.headerWritten {
		w.headerWritten = true
		w.statusCode = http.StatusOK
	}
	if !w.overflowed {
		if w.maxBytes > 0 && int64(w.body.Len())+int64(len(p)) > w.maxBytes {
			w.overflowed = true
			w.body.Reset()
		} else {
			_, _ = w.body.Write(p)
		}
	}
	return w.ResponseWriter.Write(p)
}

func (w *idempotencyCaptureWriter) Flush() {
	w.headerWritten = true
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *idempotencyCaptureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
