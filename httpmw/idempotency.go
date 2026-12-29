// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/idempotency"
)

// DefaultIdempotencyHeader is the default HTTP header inspected by Idempotency.
const DefaultIdempotencyHeader = "Idempotency-Key"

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
// for local development, single-instance BFFs, and tests. It adapts
// idempotency.MemoryStore to the IdempotencyStore port.
//
// In-progress locks expire after idempotency.DefaultLockTTL (30s), so a
// crashed handler cannot block a key forever, and completed responses after
// idempotency.DefaultResponseTTL (24h). At most
// idempotency.DefaultMemoryMaxEntries records are kept: at capacity, expired
// records go first, then the oldest completed response; live in-progress locks
// are never evicted, and Lock returns idempotency.ErrStoreFull when they alone
// fill the store. A zero-value MemoryIdempotencyStore is ready to use with
// these defaults.
type MemoryIdempotencyStore struct {
	once        sync.Once
	store       *idempotency.MemoryStore
	configured  bool
	maxEntries  int
	lockTTL     time.Duration
	responseTTL time.Duration
	now         func() time.Time
}

// MemoryIdempotencyOption configures a MemoryIdempotencyStore.
type MemoryIdempotencyOption func(*MemoryIdempotencyStore)

// WithMemoryIdempotencyLockTTL sets how long an in-progress lock is honoured.
// Zero keeps locks until they are saved, unlocked or deleted (they are never
// evicted, so stale locks can fill the store); negative values are ignored.
func WithMemoryIdempotencyLockTTL(ttl time.Duration) MemoryIdempotencyOption {
	return func(s *MemoryIdempotencyStore) {
		if ttl >= 0 {
			s.lockTTL = ttl
		}
	}
}

// WithMemoryIdempotencyResponseTTL sets how long a completed response is
// replayed. Zero keeps responses until evicted; negative values are ignored.
func WithMemoryIdempotencyResponseTTL(ttl time.Duration) MemoryIdempotencyOption {
	return func(s *MemoryIdempotencyStore) {
		if ttl >= 0 {
			s.responseTTL = ttl
		}
	}
}

// NewMemoryIdempotencyStore creates an empty bounded thread-safe
// MemoryIdempotencyStore with default lock and response TTLs.
func NewMemoryIdempotencyStore(opts ...MemoryIdempotencyOption) *MemoryIdempotencyStore {
	s := &MemoryIdempotencyStore{
		configured:  true,
		lockTTL:     idempotency.DefaultLockTTL,
		responseTTL: idempotency.DefaultResponseTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// memoryStore builds the underlying idempotency.MemoryStore on first use.
func (s *MemoryIdempotencyStore) memoryStore() *idempotency.MemoryStore {
	s.once.Do(func() {
		if !s.configured {
			s.lockTTL, s.responseTTL = idempotency.DefaultLockTTL, idempotency.DefaultResponseTTL
		}
		maxEntries := s.maxEntries
		if maxEntries <= 0 {
			maxEntries = idempotency.DefaultMemoryMaxEntries
		}
		s.store = idempotency.NewMemoryStore(
			idempotency.WithLockTTL(s.lockTTL),
			idempotency.WithResponseTTL(s.responseTTL),
			idempotency.WithMaxEntries(maxEntries),
			idempotency.WithClock(s.now),
		)
	})
	return s.store
}

var errEmptyIdempotencyKey = errors.New("httpmw: idempotency key cannot be empty")

// Lock atomically claims key with IdempotencyStatusInProgress or returns an existing record.
func (s *MemoryIdempotencyStore) Lock(ctx context.Context, key string) (bool, *IdempotencyRecord, error) {
	if key == "" {
		return false, nil, errEmptyIdempotencyKey
	}
	exists, rec, err := s.memoryStore().Lock(ctx, key)
	if err != nil || rec == nil {
		return exists, nil, err
	}
	out := &IdempotencyRecord{Status: IdempotencyStatus(rec.Status)}
	if rec.Response != nil {
		resp := IdempotencyResponse(*rec.Response)
		out.Response = &resp
	}
	return exists, out, nil
}

// Save stores the completed response for key.
func (s *MemoryIdempotencyStore) Save(ctx context.Context, key string, response IdempotencyResponse) error {
	if key == "" {
		return errEmptyIdempotencyKey
	}
	return s.memoryStore().Save(ctx, key, idempotency.Response(response))
}

// Unlock releases an in-progress lock without affecting completed records.
func (s *MemoryIdempotencyStore) Unlock(ctx context.Context, key string) error {
	if key == "" {
		return errEmptyIdempotencyKey
	}
	return s.memoryStore().Unlock(ctx, key)
}

// Delete removes key regardless of status.
func (s *MemoryIdempotencyStore) Delete(ctx context.Context, key string) error {
	if key == "" {
		return errEmptyIdempotencyKey
	}
	return s.memoryStore().Delete(ctx, key)
}

type idempotencyConfig struct {
	headerName          string
	enforceHeader       bool
	ignoredMethods      map[string]struct{}
	statusCodeMatcher   func(int) bool
	keyScope            func(*http.Request) string
	maxResponseBytes    int64
	maxFingerprintBytes int64
	errorWriter         ErrorWriter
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

// WithIdempotencyMaxFingerprintBytes bounds the maximum request body size
// buffered and hashed into the request fingerprint. Requests exceeding n bytes
// fail closed with HTTP 413 IDEMPOTENCY_BODY_TOO_LARGE. Non-positive values are
// ignored.
func WithIdempotencyMaxFingerprintBytes(n int64) IdempotencyOption {
	return func(c *idempotencyConfig) {
		if n > 0 {
			c.maxFingerprintBytes = n
		}
	}
}

// WithIdempotencyErrorWriter overrides the JSON error envelope written on missing
// or invalid header (400), concurrent conflict (409), oversized body (413),
// key mismatch (422), or store failure (500).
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
// Authorization/Cookie/X-API-Key header by default), a key reused for a
// different request is rejected with 422 IDEMPOTENCY_KEY_MISMATCH, bodies
// above MaxFingerprintBytes fail closed with 413 IDEMPOTENCY_BODY_TOO_LARGE,
// and Set-Cookie/sensitive auth headers are never stored or replayed.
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
		idempotency.WithMaxFingerprintBytes(cfg.maxFingerprintBytes),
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
