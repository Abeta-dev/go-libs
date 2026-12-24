// SPDX-License-Identifier: MIT

package httpmw

import (
	"container/list"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/abeta-dev/go-libs/idempotency"
)

// DefaultIdempotencyHeader is the default HTTP header inspected by Idempotency.
const (
	DefaultIdempotencyHeader        = "Idempotency-Key"
	defaultMemoryIdempotencyMaxKeys = 10000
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
//
// It delegates to idempotency.Middleware, so stored keys are scoped by HTTP
// method, route path and caller (WithIdempotencyKeyScope, or a digest of the
// Authorization/Cookie header by default), a key reused for a different
// request is rejected with 422 IDEMPOTENCY_KEY_MISMATCH, and Set-Cookie is
// never replayed.
func Idempotency(store IdempotencyStore, opts ...IdempotencyOption) Middleware {
	if store == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	cfg := defaultIdempotencyConfig(opts...)
	ignored := make([]string, 0, len(cfg.ignoredMethods))
	for m := range cfg.ignoredMethods {
		ignored = append(ignored, m)
	}
	coreOpts := []idempotency.MiddlewareOption{
		idempotency.WithHeaderName(cfg.headerName),
		idempotency.WithEnforceHeader(cfg.enforceHeader),
		idempotency.WithIgnoredMethods(ignored...),
		idempotency.WithStatusCodeMatcher(cfg.statusCodeMatcher),
		idempotency.WithKeyScope(cfg.keyScope),
		idempotency.WithMaxResponseBytes(cfg.maxResponseBytes),
		idempotency.WithErrorHandler(func(w http.ResponseWriter, r *http.Request, status int, code, message string) {
			writeMiddlewareError(w, r, cfg.errorWriter, status, code, message)
		}),
	}
	return idempotency.Middleware(idempotencyStoreAdapter{store}, coreOpts...)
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

// idempotencyStoreAdapter exposes an IdempotencyStore as an idempotency.Store.
type idempotencyStoreAdapter struct {
	s IdempotencyStore
}

func (a idempotencyStoreAdapter) Lock(ctx context.Context, key string) (bool, *idempotency.Record, error) {
	exists, rec, err := a.s.Lock(ctx, key)
	if err != nil || rec == nil {
		return exists, nil, err
	}
	out := &idempotency.Record{Status: idempotency.Status(rec.Status)}
	if rec.Response != nil {
		out.Response = &idempotency.Response{
			StatusCode: rec.Response.StatusCode,
			Headers:    rec.Response.Headers,
			Body:       rec.Response.Body,
		}
	}
	return exists, out, nil
}

func (a idempotencyStoreAdapter) Save(ctx context.Context, key string, response idempotency.Response) error {
	return a.s.Save(ctx, key, IdempotencyResponse{
		StatusCode: response.StatusCode,
		Headers:    response.Headers,
		Body:       response.Body,
	})
}

func (a idempotencyStoreAdapter) Unlock(ctx context.Context, key string) error {
	return a.s.Unlock(ctx, key)
}

func (a idempotencyStoreAdapter) Delete(ctx context.Context, key string) error {
	return a.s.Delete(ctx, key)
}
