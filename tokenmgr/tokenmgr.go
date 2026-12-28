// SPDX-License-Identifier: MIT

// Package tokenmgr provides a zero-dependency, generic per-key token refresh
// manager with singleflight anti-stampede deduplication, context-cancelable
// waits, proactive refresh lead windows, cold-boot cache seeding, atomic
// singleflight forced rotation, CAS invalidation safety, and bounded LRU
// eviction.
package tokenmgr

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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
	done           chan struct{}
	cancel         context.CancelFunc
	waiters        int
	invalidated    bool
	cached         bool
	tok            Token[T]
	err            error
	rotatedClaimed atomic.Bool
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

func (m *Manager[K, T]) isInitialized() bool {
	return m != nil && m.refresh != nil && m.nowFn != nil &&
		m.entries != nil && m.lru != nil && m.inflight != nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Get returns a cached fresh token for key or refreshes it using singleflight
// deduplication. Concurrent callers sharing an in-flight refresh honor their
// individual contexts without canceling other active waiters. When a proactive
// refresh inside the WithRefreshBefore window fails, Get returns the cached
// token as long as it has not expired and was not invalidated meanwhile, so a
// brief identity-provider outage does not fail requests early. Calling Get on a
// nil or uninitialized Manager returns ErrNilRefreshFunc.
func (m *Manager[K, T]) Get(ctx context.Context, key K) (T, error) {
	if !m.isInitialized() {
		var zero T
		return zero, ErrNilRefreshFunc
	}
	ctx = normalizeContext(ctx)
	now := m.nowFn()

	m.mu.Lock()
	var fallbackVersion uint64
	hasFallback := false
	if elem, ok := m.entries[key]; ok {
		entry := elem.Value.(*cacheEntry[K, T])
		if now.Before(entry.refreshAt) {
			m.lru.MoveToFront(elem)
			val := entry.token.Value
			m.mu.Unlock()
			return val, nil
		}
		if now.Before(entry.token.ExpiresAt) {
			fallbackVersion, hasFallback = entry.version, true
		}
	}

	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		var zero T
		return zero, err
	}

	call, callCtx := m.startOrJoinLocked(ctx, key)
	m.mu.Unlock()

	if callCtx != nil {
		go m.executeRefresh(callCtx, key, call)
	}
	tok, err := m.waitForCall(ctx, key, call)
	if err != nil && hasFallback && ctx.Err() == nil {
		if val, ok := m.cachedIfStillValid(key, fallbackVersion); ok {
			return val, nil
		}
	}
	return tok.Value, err
}

// cachedIfStillValid returns the cached token for key when it is the same entry
// (version) seen before the refresh and has not expired yet.
func (m *Manager[K, T]) cachedIfStillValid(key K, version uint64) (T, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if elem, ok := m.entries[key]; ok {
		entry := elem.Value.(*cacheEntry[K, T])
		if entry.version == version && m.nowFn().Before(entry.token.ExpiresAt) {
			m.lru.MoveToFront(elem)
			return entry.token.Value, true
		}
	}
	var zero T
	return zero, false
}

// Seed pre-populates the in-memory cache for key with an already-persisted
// token without invoking RefreshFunc. It returns false without modifying the
// cache when m is nil or uninitialized, tok has a zero expiry, is already
// expired or within the proactive refreshBefore lead window, when a refresh for
// key is currently in flight, or when the cache already holds a token for key
// with an equal or later ExpiresAt. When accepted, Seed enforces WithMaxKeys
// LRU eviction identically to post-refresh caching and returns true.
func (m *Manager[K, T]) Seed(key K, tok Token[T]) bool {
	if !m.isInitialized() {
		return false
	}
	now := m.nowFn()
	if tok.ExpiresAt.IsZero() || tok.ExpiresAt.Sub(now) <= m.refreshBefore {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, inFlight := m.inflight[key]; inFlight {
		return false
	}
	if elem, ok := m.entries[key]; ok {
		entry := elem.Value.(*cacheEntry[K, T])
		if !tok.ExpiresAt.After(entry.token.ExpiresAt) {
			return false
		}
	}
	m.putLocked(key, tok, now)
	return true
}

// ForceRefresh atomically replaces a stale cached token for key via
// singleflight refresh. When a fresh cached token exists and isStale is
// non-nil, isStale is invoked outside the internal mutex (preventing
// re-entrant deadlocks):
//   - If isStale returns false, another caller has already rotated the token
//     and ForceRefresh returns (cachedToken, false, nil) without calling
//     RefreshFunc.
//   - If isStale returns true (or isStale is nil), the cached entry is
//     removed under a version CAS and concurrent callers coalesce onto a single
//     RefreshFunc execution.
//
// When key is absent or its cached token has entered the proactive refresh
// window, any stale cached entry is evicted and ForceRefresh coalesces onto any
// in-flight refresh or starts a new one without invoking isStale. Across all
// concurrent ForceRefresh callers coalesced onto the same successful refresh
// that commits to the cache, rotated is true for exactly one caller (enabling
// single-writer persistence) and false for all others. On error, context
// cancellation, or concurrent Invalidate/Clear that prevents caching the
// refresh result, rotated is always false. Calling ForceRefresh on a nil or
// uninitialized Manager returns ErrNilRefreshFunc.
func (m *Manager[K, T]) ForceRefresh(ctx context.Context, key K, isStale func(T) bool) (Token[T], bool, error) {
	if !m.isInitialized() {
		var zero Token[T]
		return zero, false, ErrNilRefreshFunc
	}
	ctx = normalizeContext(ctx)
	for {
		call, callCtx, fresh, retry, err := m.acquireForceRefresh(ctx, key, isStale)
		if err != nil {
			var zero Token[T]
			return zero, false, err
		}
		if retry {
			continue
		}
		if call == nil {
			return fresh, false, nil
		}
		if callCtx != nil {
			go m.executeRefresh(callCtx, key, call)
		}
		return m.waitForForceRefresh(ctx, key, call)
	}
}

func (m *Manager[K, T]) acquireForceRefresh(
	ctx context.Context,
	key K,
	isStale func(T) bool,
) (call *inflightCall[T], callCtx context.Context, fresh Token[T], retry bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fresh, false, err
	}
	now := m.nowFn()

	m.mu.Lock()
	if elem, ok := m.entries[key]; ok {
		entry := elem.Value.(*cacheEntry[K, T])
		if now.Before(entry.refreshAt) && isStale != nil {
			m.lru.MoveToFront(elem)
			tok := entry.token
			ver := entry.version
			m.mu.Unlock()

			if !isStale(tok.Value) {
				return nil, nil, tok, false, nil
			}
			call, callCtx, retry, err = m.casInvalidateAndRefresh(ctx, key, elem, ver)
			return call, callCtx, fresh, retry, err
		}
		m.lru.Remove(elem)
		delete(m.entries, key)
	}

	call, callCtx = m.startOrJoinLocked(ctx, key)
	m.mu.Unlock()
	return call, callCtx, fresh, false, nil
}

func (m *Manager[K, T]) casInvalidateAndRefresh(
	ctx context.Context,
	key K,
	elem *list.Element,
	ver uint64,
) (*inflightCall[T], context.Context, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if curElem, ok := m.entries[key]; ok {
		if curElem != elem || curElem.Value.(*cacheEntry[K, T]).version != ver {
			return nil, nil, true, nil
		}
		m.lru.Remove(curElem)
		delete(m.entries, key)
	}
	call, callCtx := m.startOrJoinLocked(ctx, key)
	return call, callCtx, false, nil
}

func (m *Manager[K, T]) startOrJoinLocked(ctx context.Context, key K) (*inflightCall[T], context.Context) {
	if call, existing := m.inflight[key]; existing {
		call.waiters++
		return call, nil
	}
	// #nosec G118 -- cancel is stored on call and always invoked in executeRefresh defer or when last waiter cancels.
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	call := &inflightCall[T]{
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
	}
	m.inflight[key] = call
	return call, callCtx
}

func (m *Manager[K, T]) waitForForceRefresh(ctx context.Context, key K, call *inflightCall[T]) (Token[T], bool, error) {
	tok, err := m.waitForCall(ctx, key, call)
	if err != nil {
		var zero Token[T]
		return zero, false, err
	}
	return tok, call.cached && call.rotatedClaimed.CompareAndSwap(false, true), nil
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
		call.tok = tok
	}
	call.err = err
	if err == nil && !call.invalidated && m.inflight[key] == call {
		m.putLocked(key, tok, now)
		call.cached = true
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

func (m *Manager[K, T]) waitForCall(ctx context.Context, key K, call *inflightCall[T]) (Token[T], error) {
	select {
	case <-call.done:
		return call.tok, call.err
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
		var zero Token[T]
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
	if !m.isInitialized() {
		return
	}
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
	if !m.isInitialized() {
		return false
	}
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
	if !m.isInitialized() {
		return 0
	}
	m.mu.Lock()
	n := len(m.entries)
	m.mu.Unlock()
	return n
}

// Clear removes all cached tokens and invalidates all in-flight refreshes.
func (m *Manager[K, T]) Clear() {
	if !m.isInitialized() {
		return
	}
	m.mu.Lock()
	for _, call := range m.inflight {
		call.invalidated = true
	}
	clear(m.inflight)
	clear(m.entries)
	m.lru.Init()
	m.mu.Unlock()
}
