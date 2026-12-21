// SPDX-License-Identifier: MIT

// Package tokenmgr provides a zero-dependency, generic per-key token refresh
// manager with singleflight anti-stampede deduplication, context-cancelable
// waits, proactive refresh lead windows, CAS invalidation safety, and bounded
// LRU eviction.
package tokenmgr

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// DefaultMaxKeys is the default maximum number of cached keys retained in LRU order.
const DefaultMaxKeys = 4096

var (
	// ErrNilRefreshFunc is returned by New when refresh is nil.
	ErrNilRefreshFunc = errors.New("tokenmgr: refresh function must not be nil")
	// ErrInvalidExpiry is returned when RefreshFunc yields a zero or already-expired token.
	ErrInvalidExpiry = errors.New("tokenmgr: refreshed token has non-positive expiry")
)

// Token pairs a refreshed credential value with its absolute expiration time.
type Token[T any] struct {
	Value     T
	ExpiresAt time.Time
}

// RefreshFunc fetches a fresh token for key.
type RefreshFunc[K comparable, T any] func(ctx context.Context, key K) (Token[T], error)

type config struct {
	refreshBefore time.Duration
	maxKeys       int
	nowFn         func() time.Time
}

// Option configures a Manager created by New.
type Option func(*config)

// WithRefreshBefore configures a proactive lead window before Token.ExpiresAt
// at which Get triggers a refresh. Negative durations are ignored.
func WithRefreshBefore(d time.Duration) Option {
	return func(c *config) {
		if d >= 0 {
			c.refreshBefore = d
		}
	}
}

// WithMaxKeys bounds the number of cached keys retained in LRU order.
// Non-positive values are ignored.
func WithMaxKeys(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.maxKeys = n
		}
	}
}

// WithClock overrides the clock function used for expiry calculations.
// Nil functions are ignored.
func WithClock(now func() time.Time) Option {
	return func(c *config) {
		if now != nil {
			c.nowFn = now
		}
	}
}

type cacheEntry[K comparable, T any] struct {
	key       K
	token     Token[T]
	refreshAt time.Time
	version   uint64
}

type inflightCall[T any] struct {
	done        chan struct{}
	cancel      context.CancelFunc
	waiters     int
	invalidated bool
	val         T
	err         error
}

// Manager caches tokens per key with anti-stampede singleflight refresh,
// proactive expiry lead windows, CAS invalidation protection, and LRU bounds.
type Manager[K comparable, T any] struct {
	refresh       RefreshFunc[K, T]
	refreshBefore time.Duration
	maxKeys       int
	nowFn         func() time.Time

	mu          sync.Mutex
	nextVersion uint64
	entries     map[K]*list.Element
	lru         *list.List
	inflight    map[K]*inflightCall[T]
}

// New constructs a Manager using refresh and optional configuration options.
func New[K comparable, T any](refresh RefreshFunc[K, T], opts ...Option) (*Manager[K, T], error) {
	if refresh == nil {
		return nil, ErrNilRefreshFunc
	}
	cfg := config{
		maxKeys: DefaultMaxKeys,
		nowFn:   time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Manager[K, T]{
		refresh:       refresh,
		refreshBefore: cfg.refreshBefore,
		maxKeys:       cfg.maxKeys,
		nowFn:         cfg.nowFn,
		entries:       make(map[K]*list.Element),
		lru:           list.New(),
		inflight:      make(map[K]*inflightCall[T]),
	}, nil
}

// Get returns a cached fresh token for key or refreshes it using singleflight
// deduplication. Concurrent callers sharing an in-flight refresh honor their
// individual contexts without canceling other active waiters.
func (m *Manager[K, T]) Get(ctx context.Context, key K) (T, error) {
	now := m.nowFn()

	m.mu.Lock()
	if elem, ok := m.entries[key]; ok {
		entry := elem.Value.(*cacheEntry[K, T])
		if now.Before(entry.refreshAt) {
			m.lru.MoveToFront(elem)
			val := entry.token.Value
			m.mu.Unlock()
			return val, nil
		}
	}

	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		var zero T
		return zero, err
	}

	call, existing := m.inflight[key]
	if existing {
		call.waiters++
		m.mu.Unlock()
		return m.waitForCall(ctx, key, call)
	}

	// #nosec G118 -- cancel is stored on call and always invoked in executeRefresh defer or when last waiter cancels.
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	call = &inflightCall[T]{
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
	}
	m.inflight[key] = call
	m.mu.Unlock()

	go m.executeRefresh(callCtx, key, call)
	return m.waitForCall(ctx, key, call)
}

func (m *Manager[K, T]) executeRefresh(callCtx context.Context, key K, call *inflightCall[T]) {
	defer call.cancel()

	tok, err := m.invokeRefresh(callCtx, key)
	now := m.nowFn()
	if err == nil && (tok.ExpiresAt.IsZero() || !tok.ExpiresAt.After(now)) {
		err = ErrInvalidExpiry
	}

	m.mu.Lock()
	if err == nil {
		call.val = tok.Value
	}
	call.err = err
	if err == nil && !call.invalidated && m.inflight[key] == call {
		m.putLocked(key, tok, now)
	}
	if m.inflight[key] == call {
		delete(m.inflight, key)
	}
	close(call.done)
	m.mu.Unlock()
}

func (m *Manager[K, T]) invokeRefresh(ctx context.Context, key K) (tok Token[T], err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero Token[T]
			tok = zero
			err = fmt.Errorf("tokenmgr: refresh panic: %v", r)
		}
	}()
	return m.refresh(ctx, key)
}

func (m *Manager[K, T]) waitForCall(ctx context.Context, key K, call *inflightCall[T]) (T, error) {
	select {
	case <-call.done:
		return call.val, call.err
	case <-ctx.Done():
		m.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			call.invalidated = true
			call.cancel()
			if m.inflight[key] == call {
				delete(m.inflight, key)
			}
		}
		m.mu.Unlock()
		var zero T
		return zero, ctx.Err()
	}
}

func (m *Manager[K, T]) computeRefreshAt(now, expiresAt time.Time) time.Time {
	lead := m.refreshBefore
	lifetime := expiresAt.Sub(now)
	if lead >= lifetime {
		lead = lifetime / 2
	}
	return expiresAt.Add(-lead)
}

func (m *Manager[K, T]) putLocked(key K, tok Token[T], now time.Time) {
	refreshAt := m.computeRefreshAt(now, tok.ExpiresAt)
	m.nextVersion++
	ver := m.nextVersion
	if elem, ok := m.entries[key]; ok {
		entry := elem.Value.(*cacheEntry[K, T])
		entry.token = tok
		entry.refreshAt = refreshAt
		entry.version = ver
		m.lru.MoveToFront(elem)
		return
	}
	elem := m.lru.PushFront(&cacheEntry[K, T]{key: key, token: tok, refreshAt: refreshAt, version: ver})
	m.entries[key] = elem
	for len(m.entries) > m.maxKeys {
		oldest := m.lru.Back()
		evicted := oldest.Value.(*cacheEntry[K, T])
		m.lru.Remove(oldest)
		delete(m.entries, evicted.key)
	}
}

// Invalidate removes any cached token for key and marks any in-flight refresh
// as stale so it cannot overwrite the cache upon completion.
func (m *Manager[K, T]) Invalidate(key K) {
	m.mu.Lock()
	m.invalidateLocked(key)
	m.mu.Unlock()
}

// InvalidateIf removes the cached token for key only when a cached value exists
// and pred is nil or returns true for that value. Pred is invoked outside the
// internal mutex (preventing re-entrant deadlocks) and deletion is guarded by
// a version CAS so a concurrent refresh is never clobbered. When invalidated,
// any in-flight refresh for key is also marked stale. Returns true if an entry
// was removed.
func (m *Manager[K, T]) InvalidateIf(key K, pred func(T) bool) bool {
	m.mu.Lock()
	elem, ok := m.entries[key]
	if !ok {
		m.mu.Unlock()
		return false
	}
	if pred == nil {
		m.invalidateLocked(key)
		m.mu.Unlock()
		return true
	}
	entry := elem.Value.(*cacheEntry[K, T])
	val := entry.token.Value
	ver := entry.version
	m.mu.Unlock()

	if !pred(val) {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	curElem, ok := m.entries[key]
	if !ok || curElem != elem || curElem.Value.(*cacheEntry[K, T]).version != ver {
		return false
	}
	m.invalidateLocked(key)
	return true
}

func (m *Manager[K, T]) invalidateLocked(key K) {
	if elem, ok := m.entries[key]; ok {
		m.lru.Remove(elem)
		delete(m.entries, key)
	}
	if call, ok := m.inflight[key]; ok {
		call.invalidated = true
		delete(m.inflight, key)
	}
}

// Len returns the number of currently cached keys.
func (m *Manager[K, T]) Len() int {
	m.mu.Lock()
	n := len(m.entries)
	m.mu.Unlock()
	return n
}

// Clear removes all cached tokens and invalidates all in-flight refreshes.
func (m *Manager[K, T]) Clear() {
	m.mu.Lock()
	for _, call := range m.inflight {
		call.invalidated = true
	}
	clear(m.inflight)
	clear(m.entries)
	m.lru.Init()
	m.mu.Unlock()
}
