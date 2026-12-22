// SPDX-License-Identifier: MIT

package cacheepoch

import (
	"container/list"
	"context"
	"errors"
	"math"
	"strings"
	"sync"
)

// DefaultMaxStoreUsers is the default bounded user capacity for MemoryStore.
const DefaultMaxStoreUsers = 100_000

var (
	// ErrNilStore is returned when a Store or Service receiver is nil or uninitialized.
	ErrNilStore = errors.New("cacheepoch: store must not be nil")
	// ErrEmptyUserID is returned by BumpUser when userID is empty or whitespace-only.
	ErrEmptyUserID = errors.New("cacheepoch: user ID must not be empty")
	// ErrEpochOverflow is returned when a global or per-user epoch counter would overflow uint64.
	ErrEpochOverflow = errors.New("cacheepoch: epoch counter overflow")
)

type memoryStoreConfig struct {
	maxUsers int
}

// MemoryStoreOption configures a MemoryStore created by NewMemoryStore.
type MemoryStoreOption func(*memoryStoreConfig)

// WithStoreMaxUsers bounds the number of distinct per-user epoch entries
// retained in LRU order by MemoryStore. When capacity is exceeded, the least
// recently bumped user is evicted and an internal evictedFloor high-water mark
// is raised so subsequent reads or bumps never regress an evicted user's epoch.
// Non-positive values are ignored.
func WithStoreMaxUsers(n int) MemoryStoreOption {
	return func(c *memoryStoreConfig) {
		if n > 0 {
			c.maxUsers = n
		}
	}
}

type memoryUserEntry struct {
	userID string
	epoch  uint64
}

// Store is the persistence port for global and per-user cache-invalidation epochs.
type Store interface {
	// ReadEpochs returns the current global epoch and, when userID is non-empty,
	// the current per-user epoch. Epochs that have never been bumped return 0.
	ReadEpochs(ctx context.Context, userID string) (globalEpoch, userEpoch uint64, err error)
	// BumpGlobal atomically increments and returns the new global epoch.
	BumpGlobal(ctx context.Context) (uint64, error)
	// BumpUser atomically increments and returns the new epoch for userID.
	BumpUser(ctx context.Context, userID string) (uint64, error)
}

// MemoryStore is a concurrency-safe, capacity-bounded in-memory reference
// implementation of Store with O(1) LRU eviction and a monotonic evicted high-water floor.
type MemoryStore struct {
	mu           sync.RWMutex
	global       uint64
	maxUsers     int
	evictedFloor uint64
	users        map[string]*list.Element
	lru          *list.List
}

// NewMemoryStore creates an initialized bounded MemoryStore starting at epoch 0.
func NewMemoryStore(opts ...MemoryStoreOption) *MemoryStore {
	cfg := memoryStoreConfig{
		maxUsers: DefaultMaxStoreUsers,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &MemoryStore{
		maxUsers: cfg.maxUsers,
		users:    make(map[string]*list.Element),
		lru:      list.New(),
	}
}

// Len returns the number of per-user entries currently tracked in MemoryStore.
func (m *MemoryStore) Len() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	n := len(m.users)
	m.mu.RUnlock()
	return n
}

// ReadEpochs returns the current global epoch and per-user epoch (0 when userID
// is blank or has never been bumped and no eviction floor has been raised).
func (m *MemoryStore) ReadEpochs(ctx context.Context, userID string) (globalEpoch, userEpoch uint64, err error) {
	if m == nil {
		return 0, 0, ErrNilStore
	}
	if err := normalizeContext(ctx).Err(); err != nil {
		return 0, 0, err
	}
	userID = strings.TrimSpace(userID)

	m.mu.RLock()
	globalEpoch = m.global
	if userID != "" {
		if elem, ok := m.users[userID]; ok {
			userEpoch = elem.Value.(*memoryUserEntry).epoch
		} else {
			userEpoch = m.evictedFloor
		}
	}
	m.mu.RUnlock()
	return globalEpoch, userEpoch, nil
}

// BumpGlobal increments and returns the new global epoch.
// Returns ErrEpochOverflow if the counter has reached math.MaxUint64.
func (m *MemoryStore) BumpGlobal(ctx context.Context) (uint64, error) {
	if m == nil {
		return 0, ErrNilStore
	}
	if err := normalizeContext(ctx).Err(); err != nil {
		return 0, err
	}

	m.mu.Lock()
	if m.global == math.MaxUint64 {
		m.mu.Unlock()
		return 0, ErrEpochOverflow
	}
	m.global++
	next := m.global
	m.mu.Unlock()
	return next, nil
}

// BumpUser increments and returns the new epoch for userID while enforcing the
// configured maxUsers LRU capacity and monotonic eviction floor.
func (m *MemoryStore) BumpUser(ctx context.Context, userID string) (uint64, error) {
	if m == nil {
		return 0, ErrNilStore
	}
	if err := normalizeContext(ctx).Err(); err != nil {
		return 0, err
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, ErrEmptyUserID
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.users == nil {
		m.users = make(map[string]*list.Element)
		m.lru = list.New()
	}
	if m.maxUsers <= 0 {
		m.maxUsers = DefaultMaxStoreUsers
	}
	if elem, ok := m.users[userID]; ok {
		entry := elem.Value.(*memoryUserEntry)
		if entry.epoch == math.MaxUint64 {
			return 0, ErrEpochOverflow
		}
		entry.epoch++
		m.lru.MoveToFront(elem)
		return entry.epoch, nil
	}

	for m.lru.Len() >= m.maxUsers {
		oldest := m.lru.Back()
		evicted := oldest.Value.(*memoryUserEntry)
		m.lru.Remove(oldest)
		delete(m.users, evicted.userID)
		if evicted.epoch > m.evictedFloor {
			m.evictedFloor = evicted.epoch
		}
	}
	if m.evictedFloor == math.MaxUint64 {
		return 0, ErrEpochOverflow
	}
	next := m.evictedFloor + 1
	elem := m.lru.PushFront(&memoryUserEntry{
		userID: userID,
		epoch:  next,
	})
	m.users[userID] = elem
	return next, nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
