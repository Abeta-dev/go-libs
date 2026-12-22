// SPDX-License-Identifier: MIT

package cacheepoch

import (
	"context"
	"errors"
	"strings"
	"sync"
)

var (
	// ErrNilStore is returned when a Store or Service receiver is nil or uninitialized.
	ErrNilStore = errors.New("cacheepoch: store must not be nil")
	// ErrEmptyUserID is returned by BumpUser when userID is empty or whitespace-only.
	ErrEmptyUserID = errors.New("cacheepoch: user ID must not be empty")
)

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

// MemoryStore is a concurrency-safe in-memory reference implementation of Store.
type MemoryStore struct {
	mu     sync.RWMutex
	global uint64
	users  map[string]uint64
}

// NewMemoryStore creates an initialized MemoryStore starting at epoch 0.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		users: make(map[string]uint64),
	}
}

// ReadEpochs returns the current global epoch and per-user epoch (0 when userID
// is blank or has never been bumped).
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
		userEpoch = m.users[userID]
	}
	m.mu.RUnlock()
	return globalEpoch, userEpoch, nil
}

// BumpGlobal increments and returns the new global epoch.
func (m *MemoryStore) BumpGlobal(ctx context.Context) (uint64, error) {
	if m == nil {
		return 0, ErrNilStore
	}
	if err := normalizeContext(ctx).Err(); err != nil {
		return 0, err
	}

	m.mu.Lock()
	m.global++
	next := m.global
	m.mu.Unlock()
	return next, nil
}

// BumpUser increments and returns the new epoch for userID.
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
	if m.users == nil {
		m.users = make(map[string]uint64)
	}
	m.users[userID]++
	next := m.users[userID]
	m.mu.Unlock()
	return next, nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
