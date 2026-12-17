// SPDX-License-Identifier: MIT

// Package revocation provides a zero-dependency, fail-closed positive and
// negative cached revocation checker for JWT JTIs and subject/user revocations,
// backed by a pluggable Backend adapter and bounded LRU cache.
package revocation

import (
	"container/list"
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// Kind identifies the category of a revocation key.
type Kind string

const (
	// KindToken identifies an individual token identifier (e.g., JWT jti).
	KindToken Kind = "token"
	// KindSubject identifies a subject or user identifier whose tokens prior to a timestamp are revoked.
	KindSubject Kind = "subject"

	// DefaultPositiveTTL is the default cache TTL for confirmed revocations.
	DefaultPositiveTTL = 5 * time.Minute
	// DefaultNegativeTTL is the default cache TTL for confirmed non-revoked lookups.
	DefaultNegativeTTL = 30 * time.Second
	// DefaultMaxEntries is the default LRU capacity for cached revocation decisions.
	DefaultMaxEntries = 10_000
)

var (
	// ErrNilBackend is returned by NewChecker when backend is nil.
	ErrNilBackend = errors.New("revocation: backend must not be nil")
	// ErrEmptyKey is returned when a revocation token or subject key is blank.
	ErrEmptyKey = errors.New("revocation: key must not be empty")
	// ErrInvalidKind is returned when an unsupported Kind is passed to a backend.
	ErrInvalidKind = errors.New("revocation: invalid revocation kind")
)

// Backend defines the Ports & Adapters persistence contract for revocations.
type Backend interface {
	IsRevoked(ctx context.Context, kind Kind, key string) (bool, error)
	Revoke(ctx context.Context, kind Kind, key string, expiresAt time.Time) error
}

// SubjectRevocationStore is an optional Backend extension that records and
// returns the exact timestamp at which a subject's tokens were revoked.
type SubjectRevocationStore interface {
	SubjectRevokedAt(ctx context.Context, subjectID string) (revokedAt time.Time, revoked bool, err error)
	RevokeSubjectAt(ctx context.Context, subjectID string, revokedAt, expiresAt time.Time) error
}

// MemoryOption configures a MemoryBackend.
type MemoryOption func(*MemoryBackend)

// WithMemoryClock overrides the clock used by MemoryBackend for TTL expiration.
func WithMemoryClock(now func() time.Time) MemoryOption {
	return func(m *MemoryBackend) {
		if now != nil {
			m.nowFn = now
		}
	}
}

type memoryEntry struct {
	revokedAt time.Time
	expiresAt time.Time
}

type cacheKey struct {
	kind Kind
	key  string
}

// MemoryBackend is a thread-safe in-memory reference implementation of Backend
// and SubjectRevocationStore.
type MemoryBackend struct {
	nowFn func() time.Time
	mu    sync.RWMutex
	items map[cacheKey]memoryEntry
}

// NewMemoryBackend creates a thread-safe in-memory revocation backend.
func NewMemoryBackend(opts ...MemoryOption) *MemoryBackend {
	m := &MemoryBackend{
		nowFn: time.Now,
		items: make(map[cacheKey]memoryEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// IsRevoked reports whether (kind, key) is actively revoked and unexpired.
func (m *MemoryBackend) IsRevoked(ctx context.Context, kind Kind, key string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !isValidKind(kind) {
		return false, ErrInvalidKind
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false, ErrEmptyKey
	}
	_, revoked := m.lookupActive(cacheKey{kind: kind, key: trimmed})
	return revoked, nil
}

// Revoke records a revocation for (kind, key) until expiresAt (zero means no expiry).
func (m *MemoryBackend) Revoke(ctx context.Context, kind Kind, key string, expiresAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !isValidKind(kind) {
		return ErrInvalidKind
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ErrEmptyKey
	}
	m.mu.Lock()
	m.items[cacheKey{kind: kind, key: trimmed}] = memoryEntry{
		revokedAt: m.nowFn().UTC(),
		expiresAt: expiresAt,
	}
	m.mu.Unlock()
	return nil
}

// SubjectRevokedAt returns the revocation cutoff timestamp for subjectID if active.
func (m *MemoryBackend) SubjectRevokedAt(ctx context.Context, subjectID string) (time.Time, bool, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, false, err
	}
	trimmed := strings.TrimSpace(subjectID)
	if trimmed == "" {
		return time.Time{}, false, ErrEmptyKey
	}
	entry, ok := m.lookupActive(cacheKey{kind: KindSubject, key: trimmed})
	if !ok {
		return time.Time{}, false, nil
	}
	return entry.revokedAt, true, nil
}

// RevokeSubjectAt records a subject revocation effective at revokedAt until expiresAt.
func (m *MemoryBackend) RevokeSubjectAt(ctx context.Context, subjectID string, revokedAt, expiresAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(subjectID)
	if trimmed == "" {
		return ErrEmptyKey
	}
	if revokedAt.IsZero() {
		revokedAt = m.nowFn().UTC()
	}
	m.mu.Lock()
	m.items[cacheKey{kind: KindSubject, key: trimmed}] = memoryEntry{
		revokedAt: revokedAt,
		expiresAt: expiresAt,
	}
	m.mu.Unlock()
	return nil
}

func (m *MemoryBackend) lookupActive(k cacheKey) (memoryEntry, bool) {
	now := m.nowFn()
	m.mu.RLock()
	entry, ok := m.items[k]
	m.mu.RUnlock()
	if !ok {
		return memoryEntry{}, false
	}
	if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
		m.mu.Lock()
		if cur, exists := m.items[k]; exists && !cur.expiresAt.IsZero() && !now.Before(cur.expiresAt) {
			delete(m.items, k)
		}
		m.mu.Unlock()
		return memoryEntry{}, false
	}
	return entry, true
}

func isValidKind(kind Kind) bool {
	return kind == KindToken || kind == KindSubject
}

type checkerConfig struct {
	positiveTTL      time.Duration
	negativeTTL      time.Duration
	tokenNegativeTTL time.Duration
	tokenNegSet      bool
	maxEntries       int
	failOpen         bool
	nowFn            func() time.Time
	onBackendError   func(error)
}

// Option configures a Checker created by NewChecker.
type Option func(*checkerConfig)

// WithPositiveTTL sets the cache lifetime for confirmed revocations.
// Negative values are ignored; zero disables positive caching.
func WithPositiveTTL(d time.Duration) Option {
	return func(c *checkerConfig) {
		if d >= 0 {
			c.positiveTTL = d
		}
	}
}

// WithNegativeTTL sets the cache lifetime for confirmed non-revoked lookups.
// Negative values are ignored; zero disables negative caching.
func WithNegativeTTL(d time.Duration) Option {
	return func(c *checkerConfig) {
		if d >= 0 {
			c.negativeTTL = d
		}
	}
}

// WithTokenNegativeTTL overrides the negative cache TTL specifically for JTI
// token lookups (e.g., 0 for immediate uncached JTI checks while retaining
// negative caching for subject lookups). Negative values are ignored.
func WithTokenNegativeTTL(d time.Duration) Option {
	return func(c *checkerConfig) {
		if d >= 0 {
			c.tokenNegativeTTL = d
			c.tokenNegSet = true
		}
	}
}

// WithMaxEntries sets the bounded LRU capacity of the checker's in-memory cache.
// Non-positive values are ignored.
func WithMaxEntries(n int) Option {
	return func(c *checkerConfig) {
		if n > 0 {
			c.maxEntries = n
		}
	}
}

// WithFailOpen controls behavior when the backend returns an error.
// Defaults to false (fail-closed: backend errors treat the token/subject as revoked).
func WithFailOpen(failOpen bool) Option {
	return func(c *checkerConfig) {
		c.failOpen = failOpen
	}
}

// WithClock overrides the clock used for cache TTL expiration and revocation timestamps.
func WithClock(now func() time.Time) Option {
	return func(c *checkerConfig) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithOnBackendError registers an observer callback invoked whenever the backend
// returns an error during revocation lookups.
func WithOnBackendError(fn func(error)) Option {
	return func(c *checkerConfig) {
		c.onBackendError = fn
	}
}

type cachedDecision struct {
	ck        cacheKey
	revoked   bool
	revokedAt time.Time
	expiresAt time.Time
}

// Checker evaluates token (JTI) and subject revocations against a Backend with
// bounded positive/negative LRU caching and fail-closed error semantics.
type Checker struct {
	backend          Backend
	subjectStore     SubjectRevocationStore
	positiveTTL      time.Duration
	negativeTTL      time.Duration
	tokenNegativeTTL time.Duration
	maxEntries       int
	failOpen         bool
	nowFn            func() time.Time
	onBackendError   func(error)

	mu      sync.Mutex
	entries map[cacheKey]*list.Element
	lru     *list.List
}

// NewChecker constructs a revocation Checker backed by backend.
func NewChecker(backend Backend, opts ...Option) (*Checker, error) {
	if backend == nil {
		return nil, ErrNilBackend
	}
	cfg := checkerConfig{
		positiveTTL: DefaultPositiveTTL,
		negativeTTL: DefaultNegativeTTL,
		maxEntries:  DefaultMaxEntries,
		nowFn:       time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	tokNegTTL := cfg.negativeTTL
	if cfg.tokenNegSet {
		tokNegTTL = cfg.tokenNegativeTTL
	}
	subjectStore, _ := backend.(SubjectRevocationStore)
	return &Checker{
		backend:          backend,
		subjectStore:     subjectStore,
		positiveTTL:      cfg.positiveTTL,
		negativeTTL:      cfg.negativeTTL,
		tokenNegativeTTL: tokNegTTL,
		maxEntries:       cfg.maxEntries,
		failOpen:         cfg.failOpen,
		nowFn:            cfg.nowFn,
		onBackendError:   cfg.onBackendError,
		entries:          make(map[cacheKey]*list.Element),
		lru:              list.New(),
	}, nil
}

// IsTokenRevoked checks whether a specific token identifier (JTI) is revoked.
// Fails closed on blank keys or backend errors unless WithFailOpen(true) is set.
func (c *Checker) IsTokenRevoked(ctx context.Context, jti string) (bool, error) {
	key := strings.TrimSpace(jti)
	if key == "" {
		return true, ErrEmptyKey
	}
	ck := cacheKey{kind: KindToken, key: key}
	if cached, ok := c.getCache(ck); ok {
		return cached.revoked, nil
	}

	revoked, err := c.backend.IsRevoked(ctx, KindToken, key)
	if err != nil {
		return c.handleBackendError(err)
	}
	if revoked {
		c.setCache(ck, true, time.Time{}, c.positiveTTL)
	} else {
		c.setCache(ck, false, time.Time{}, c.tokenNegativeTTL)
	}
	return revoked, nil
}

// IsSubjectRevokedBefore reports whether subjectID has an active revocation
// covering a token issued at issuedAt. When the backend implements
// SubjectRevocationStore, tokens issued strictly after the revocation timestamp
// are allowed; otherwise any active subject revocation rejects all tokens.
func (c *Checker) IsSubjectRevokedBefore(ctx context.Context, subjectID string, issuedAt time.Time) (bool, error) {
	key := strings.TrimSpace(subjectID)
	if key == "" {
		return true, ErrEmptyKey
	}
	ck := cacheKey{kind: KindSubject, key: key}
	if cached, ok := c.getCache(ck); ok {
		return evaluateSubjectDecision(cached.revoked, cached.revokedAt, issuedAt), nil
	}

	if c.subjectStore != nil {
		revokedAt, revoked, err := c.subjectStore.SubjectRevokedAt(ctx, key)
		if err != nil {
			return c.handleBackendError(err)
		}
		if revoked {
			c.setCache(ck, true, revokedAt, c.positiveTTL)
		} else {
			c.setCache(ck, false, time.Time{}, c.negativeTTL)
		}
		return evaluateSubjectDecision(revoked, revokedAt, issuedAt), nil
	}

	revoked, err := c.backend.IsRevoked(ctx, KindSubject, key)
	if err != nil {
		return c.handleBackendError(err)
	}
	if revoked {
		c.setCache(ck, true, time.Time{}, c.positiveTTL)
	} else {
		c.setCache(ck, false, time.Time{}, c.negativeTTL)
	}
	return revoked, nil
}

// RevokeToken persists a JTI revocation in the backend and immediately caches
// the positive decision locally.
func (c *Checker) RevokeToken(ctx context.Context, jti string, expiresAt time.Time) error {
	key := strings.TrimSpace(jti)
	if key == "" {
		return ErrEmptyKey
	}
	if err := c.backend.Revoke(ctx, KindToken, key, expiresAt); err != nil {
		return err
	}
	ttl := c.effectivePositiveTTL(expiresAt)
	c.setCache(cacheKey{kind: KindToken, key: key}, true, time.Time{}, ttl)
	return nil
}

// RevokeSubject persists a subject-level revocation effective immediately and
// updates the local positive cache immediately.
func (c *Checker) RevokeSubject(ctx context.Context, subjectID string, expiresAt time.Time) error {
	key := strings.TrimSpace(subjectID)
	if key == "" {
		return ErrEmptyKey
	}
	revokedAt := c.nowFn().UTC()
	if c.subjectStore != nil {
		if err := c.subjectStore.RevokeSubjectAt(ctx, key, revokedAt, expiresAt); err != nil {
			return err
		}
	} else {
		if err := c.backend.Revoke(ctx, KindSubject, key, expiresAt); err != nil {
			return err
		}
		revokedAt = time.Time{}
	}
	ttl := c.effectivePositiveTTL(expiresAt)
	c.setCache(cacheKey{kind: KindSubject, key: key}, true, revokedAt, ttl)
	return nil
}

// Invalidate removes a single cached entry from the local LRU cache.
func (c *Checker) Invalidate(kind Kind, key string) {
	ck := cacheKey{kind: kind, key: strings.TrimSpace(key)}
	c.mu.Lock()
	if elem, ok := c.entries[ck]; ok {
		c.lru.Remove(elem)
		delete(c.entries, ck)
	}
	c.mu.Unlock()
}

// Clear evicts all entries from the local LRU cache.
func (c *Checker) Clear() {
	c.mu.Lock()
	clear(c.entries)
	c.lru.Init()
	c.mu.Unlock()
}

// CacheLen returns the current number of cached revocation entries.
func (c *Checker) CacheLen() int {
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	return n
}

func evaluateSubjectDecision(revoked bool, revokedAt, issuedAt time.Time) bool {
	if !revoked {
		return false
	}
	if revokedAt.IsZero() || issuedAt.IsZero() {
		return true
	}
	return !issuedAt.After(revokedAt)
}

func (c *Checker) handleBackendError(err error) (bool, error) {
	if c.onBackendError != nil {
		c.onBackendError(err)
	}
	if c.failOpen {
		return false, nil
	}
	return true, err
}

func (c *Checker) effectivePositiveTTL(expiresAt time.Time) time.Duration {
	if c.positiveTTL <= 0 {
		return 0
	}
	if expiresAt.IsZero() {
		return c.positiveTTL
	}
	rem := expiresAt.Sub(c.nowFn())
	if rem <= 0 {
		return 0
	}
	return min(c.positiveTTL, rem)
}

func (c *Checker) getCache(ck cacheKey) (cachedDecision, bool) {
	now := c.nowFn()
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.entries[ck]
	if !ok {
		return cachedDecision{}, false
	}
	dec := elem.Value.(*cachedDecision)
	if !now.Before(dec.expiresAt) {
		c.lru.Remove(elem)
		delete(c.entries, ck)
		return cachedDecision{}, false
	}
	c.lru.MoveToFront(elem)
	return *dec, true
}

func (c *Checker) setCache(ck cacheKey, revoked bool, revokedAt time.Time, ttl time.Duration) {
	if ttl <= 0 {
		c.Invalidate(ck.kind, ck.key)
		return
	}
	expiresAt := c.nowFn().Add(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.entries[ck]; ok {
		dec := elem.Value.(*cachedDecision)
		dec.revoked = revoked
		dec.revokedAt = revokedAt
		dec.expiresAt = expiresAt
		c.lru.MoveToFront(elem)
		return
	}
	elem := c.lru.PushFront(&cachedDecision{
		ck:        ck,
		revoked:   revoked,
		revokedAt: revokedAt,
		expiresAt: expiresAt,
	})
	c.entries[ck] = elem
	for len(c.entries) > c.maxEntries {
		oldest := c.lru.Back()
		evicted := oldest.Value.(*cachedDecision)
		c.lru.Remove(oldest)
		delete(c.entries, evicted.ck)
	}
}
