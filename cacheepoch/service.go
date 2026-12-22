// SPDX-License-Identifier: MIT

package cacheepoch

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTTL is the default freshness lifetime for cached global and per-user epochs.
	DefaultTTL = 3 * time.Second
	// DefaultMaxEntries is the default maximum number of per-user epoch entries retained in LRU order.
	DefaultMaxEntries = 10000
	// DefaultReadTimeout is the default timeout applied to coalesced backing Store reads.
	DefaultReadTimeout = 500 * time.Millisecond
	// DefaultMaxInflight is the default maximum number of concurrent distinct in-flight Store reads.
	DefaultMaxInflight = 1024
)

// ErrTooManyInflight is returned when a cache miss arrives while maxInflight
// distinct backing Store reads are already active and no last-known fallback exists.
var ErrTooManyInflight = errors.New("cacheepoch: too many concurrent store reads")

type serviceConfig struct {
	ttl         time.Duration
	maxEntries  int
	maxInflight int
	nowFn       func() time.Time
	readTimeout time.Duration
	onError     func(error)
}

// Option configures a Service created by NewService.
type Option func(*serviceConfig)

// WithTTL sets the cache freshness duration. Zero forces a coalesced Store read
// on every call while still retaining last-known values as transient-error
// fallbacks. Negative durations are ignored.
func WithTTL(d time.Duration) Option {
	return func(c *serviceConfig) {
		if d >= 0 {
			c.ttl = d
		}
	}
}

// WithMaxEntries bounds the number of per-user epoch entries retained in LRU
// order. Non-positive values are ignored.
func WithMaxEntries(n int) Option {
	return func(c *serviceConfig) {
		if n > 0 {
			c.maxEntries = n
		}
	}
}

// WithClock overrides the clock function used for TTL freshness checks.
// Nil functions are ignored.
func WithClock(now func() time.Time) Option {
	return func(c *serviceConfig) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithReadTimeout sets the context timeout applied to coalesced Store reads.
// Non-positive durations are ignored.
func WithReadTimeout(d time.Duration) Option {
	return func(c *serviceConfig) {
		if d > 0 {
			c.readTimeout = d
		}
	}
}

// WithOnError registers an observer callback invoked when a coalesced backing
// Store read fails or panics. Panics inside fn are isolated.
func WithOnError(fn func(error)) Option {
	return func(c *serviceConfig) {
		c.onError = fn
	}
}

// WithMaxInflight bounds the maximum number of concurrent distinct in-flight
// backing Store reads spawned by Service.Epochs. Existing in-flight keys still
// coalesce without consuming extra capacity. Non-positive values are ignored.
func WithMaxInflight(n int) Option {
	return func(c *serviceConfig) {
		if n > 0 {
			c.maxInflight = n
		}
	}
}

type userCacheEntry struct {
	userID    string
	userEpoch uint64
	loadedAt  time.Time
}

type inflightRead struct {
	done              chan struct{}
	cancel            context.CancelFunc
	waiters           int
	minUserEpoch      uint64
	userInvalidated   bool
	canceledByWaiters bool
	epochs            Epochs
	err               error
}

// Service wraps a Store with a bounded LRU TTL cache, singleflight stampede
// coalescing, immediate write-through updates on BumpGlobal/BumpUser, and
// last-known fallback on transient Store errors.
type Service struct {
	store       Store
	ttl         time.Duration
	maxEntries  int
	maxInflight int
	nowFn       func() time.Time
	readTimeout time.Duration
	onError     func(error)

	mu          sync.Mutex
	globalEpoch uint64
	globalAt    time.Time
	hasGlobal   bool
	users       map[string]*list.Element
	lru         *list.List
	inflight    map[string]*inflightRead
}

// NewService constructs a cached Service backed by store.
func NewService(store Store, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	cfg := serviceConfig{
		ttl:         DefaultTTL,
		maxEntries:  DefaultMaxEntries,
		maxInflight: DefaultMaxInflight,
		nowFn:       time.Now,
		readTimeout: DefaultReadTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Service{
		store:       store,
		ttl:         cfg.ttl,
		maxEntries:  cfg.maxEntries,
		maxInflight: cfg.maxInflight,
		nowFn:       cfg.nowFn,
		readTimeout: cfg.readTimeout,
		onError:     cfg.onError,
		users:       make(map[string]*list.Element),
		lru:         list.New(),
		inflight:    make(map[string]*inflightRead),
	}, nil
}

func (s *Service) isInitialized() bool {
	return s != nil && s.store != nil && s.nowFn != nil &&
		s.users != nil && s.lru != nil && s.inflight != nil
}

// Len returns the number of per-user entries currently retained in the bounded
// LRU cache.
func (s *Service) Len() int {
	if !s.isInitialized() {
		return 0
	}
	s.mu.Lock()
	n := s.lru.Len()
	s.mu.Unlock()
	return n
}

// Epochs returns the current global and per-user cache epochs for userID.
// When userID is blank, only the global epoch is queried and User is 0 without
// consuming a slot in the per-user LRU cache. Concurrent cache misses for the
// same userID coalesce onto a single Store read without holding the mutex
// across I/O. On transient Store errors, Epochs invokes any configured WithOnError
// hook and falls back to last-known epochs when available.
func (s *Service) Epochs(ctx context.Context, userID string) (Epochs, error) {
	if !s.isInitialized() {
		return Epochs{}, ErrNilStore
	}
	ctx = normalizeContext(ctx)
	userID = strings.TrimSpace(userID)
	now := s.nowFn()

	s.mu.Lock()
	if ep, ok := s.cachedFreshLocked(userID, now); ok {
		s.mu.Unlock()
		return ep, nil
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return Epochs{}, err
	}
	call, readCtx, ok := s.startOrJoinReadLocked(ctx, userID)
	s.mu.Unlock()

	if !ok {
		s.notifyError(ErrTooManyInflight)
		if fallback, hasFallback := s.lastKnown(userID); hasFallback {
			return fallback, nil
		}
		return Epochs{}, ErrTooManyInflight
	}

	if readCtx != nil {
		go s.executeRead(readCtx, userID, call)
	}
	return s.awaitRead(ctx, userID, call)
}

// BumpGlobal increments the global epoch in the backing Store and immediately
// updates the cached global epoch for all subsequent reads without ever regressing.
func (s *Service) BumpGlobal(ctx context.Context) (uint64, error) {
	if !s.isInitialized() {
		return 0, ErrNilStore
	}
	next, err := s.store.BumpGlobal(normalizeContext(ctx))
	if err != nil {
		return 0, err
	}

	now := s.nowFn()
	s.mu.Lock()
	if !s.hasGlobal || next >= s.globalEpoch {
		s.globalEpoch = next
		s.globalAt = now
		s.hasGlobal = true
	}
	s.mu.Unlock()
	return next, nil
}

// BumpUser increments the per-user epoch for userID in the backing Store and
// immediately updates the cached entry for userID while invalidating any
// in-flight read for that user.
func (s *Service) BumpUser(ctx context.Context, userID string) (uint64, error) {
	if !s.isInitialized() {
		return 0, ErrNilStore
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, ErrEmptyUserID
	}
	next, err := s.store.BumpUser(normalizeContext(ctx), userID)
	if err != nil {
		return 0, err
	}

	now := s.nowFn()
	s.mu.Lock()
	if call, ok := s.inflight[userID]; ok {
		call.userInvalidated = true
		if next > call.minUserEpoch {
			call.minUserEpoch = next
		}
		delete(s.inflight, userID)
	}
	s.putUserLocked(userID, next, now)
	s.mu.Unlock()
	return next, nil
}

func (s *Service) isFresh(loadedAt, now time.Time) bool {
	if s.ttl <= 0 {
		return false
	}
	elapsed := now.Sub(loadedAt)
	return elapsed >= 0 && elapsed < s.ttl
}

func (s *Service) cachedFreshLocked(userID string, now time.Time) (Epochs, bool) {
	if !s.hasGlobal || !s.isFresh(s.globalAt, now) {
		return Epochs{}, false
	}
	if userID == "" {
		return Epochs{Global: s.globalEpoch}, true
	}
	elem, ok := s.users[userID]
	if !ok {
		return Epochs{}, false
	}
	entry := elem.Value.(*userCacheEntry)
	if !s.isFresh(entry.loadedAt, now) {
		return Epochs{}, false
	}
	s.lru.MoveToFront(elem)
	return Epochs{Global: s.globalEpoch, User: entry.userEpoch}, true
}

func (s *Service) lastKnown(userID string) (Epochs, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.hasGlobal {
		return Epochs{}, false
	}
	if userID == "" {
		return Epochs{Global: s.globalEpoch}, true
	}
	elem, ok := s.users[userID]
	if !ok {
		return Epochs{}, false
	}
	entry := elem.Value.(*userCacheEntry)
	return Epochs{Global: s.globalEpoch, User: entry.userEpoch}, true
}

func (s *Service) startOrJoinReadLocked(ctx context.Context, userID string) (*inflightRead, context.Context, bool) {
	if call, ok := s.inflight[userID]; ok {
		call.waiters++
		return call, nil, true
	}
	if len(s.inflight) >= s.maxInflight {
		return nil, nil, false
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.readTimeout)
	call := &inflightRead{
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
	}
	s.inflight[userID] = call
	return call, readCtx, true
}

func (s *Service) executeRead(readCtx context.Context, userID string, call *inflightRead) {
	defer call.cancel()

	g, u, err := s.invokeRead(readCtx, userID)
	now := s.nowFn()

	s.mu.Lock()
	canceled := call.canceledByWaiters
	call.err = err
	if err == nil && !canceled {
		call.epochs = s.commitReadLocked(userID, g, u, now, call)
	}
	if s.inflight[userID] == call {
		delete(s.inflight, userID)
	}
	close(call.done)
	s.mu.Unlock()

	if err != nil && !canceled {
		s.notifyError(err)
	}
}

func (s *Service) commitReadLocked(userID string, g, u uint64, now time.Time, call *inflightRead) Epochs {
	if !s.hasGlobal || g >= s.globalEpoch {
		s.globalEpoch = g
		s.globalAt = now
		s.hasGlobal = true
	} else {
		g = s.globalEpoch
	}

	if userID == "" {
		return Epochs{Global: g}
	}

	if !call.userInvalidated {
		u = s.putUserLocked(userID, u, now)
		return Epochs{Global: g, User: u}
	}
	best := max(u, call.minUserEpoch)
	if elem, ok := s.users[userID]; ok {
		best = max(best, elem.Value.(*userCacheEntry).userEpoch)
	}
	return Epochs{Global: g, User: best}
}

func (s *Service) awaitRead(ctx context.Context, userID string, call *inflightRead) (Epochs, error) {
	select {
	case <-call.done:
		if call.err == nil {
			return call.epochs, nil
		}
		if fallback, ok := s.lastKnown(userID); ok {
			return fallback, nil
		}
		return Epochs{}, call.err
	case <-ctx.Done():
		s.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			call.canceledByWaiters = true
			call.cancel()
			if s.inflight[userID] == call {
				delete(s.inflight, userID)
			}
		}
		s.mu.Unlock()
		return Epochs{}, ctx.Err()
	}
}

func (s *Service) invokeRead(ctx context.Context, userID string) (globalEpoch, userEpoch uint64, err error) {
	defer func() {
		if r := recover(); r != nil {
			globalEpoch = 0
			userEpoch = 0
			err = fmt.Errorf("cacheepoch: store read panic: %v", r)
		}
	}()
	return s.store.ReadEpochs(ctx, userID)
}

func (s *Service) notifyError(err error) {
	if s.onError == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	s.onError(err)
}

func (s *Service) putUserLocked(userID string, userEpoch uint64, now time.Time) uint64 {
	if elem, ok := s.users[userID]; ok {
		entry := elem.Value.(*userCacheEntry)
		if userEpoch >= entry.userEpoch {
			entry.userEpoch = userEpoch
			entry.loadedAt = now
		}
		s.lru.MoveToFront(elem)
		return entry.userEpoch
	}
	elem := s.lru.PushFront(&userCacheEntry{
		userID:    userID,
		userEpoch: userEpoch,
		loadedAt:  now,
	})
	s.users[userID] = elem
	for s.lru.Len() > s.maxEntries {
		oldest := s.lru.Back()
		s.lru.Remove(oldest)
		delete(s.users, oldest.Value.(*userCacheEntry).userID)
	}
	return userEpoch
}
