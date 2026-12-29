// SPDX-License-Identifier: MIT

package idempotency

import (
	"container/list"
	"context"
	"sync"
	"time"
)

type memoryRecord struct {
	key       string
	Status    Status
	Response  *Response
	UpdatedAt time.Time
	elem      *list.Element
}

// MemoryStore is a thread-safe, in-memory implementation of Store.
// It is primarily intended for testing and single-instance deployments.
// For production deployments with multiple instances, use a distributed store.
type MemoryStore struct {
	mu              sync.Mutex
	data            map[string]*memoryRecord
	inProgressOrder *list.List
	completedOrder  *list.List
	lockTTL         time.Duration
	responseTTL     time.Duration
	maxEntries      int
	now             func() time.Time
}

// Option configures MemoryStore.
type Option func(*MemoryStore)

// WithLockTTL sets the maximum duration an in-progress lock is considered valid.
// If an operation has been in progress longer than ttl, it is treated as expired and can be re-locked.
func WithLockTTL(ttl time.Duration) Option {
	return func(s *MemoryStore) {
		s.lockTTL = ttl
	}
}

// WithResponseTTL sets the retention duration for completed cached responses.
// Expired responses are automatically evicted and eligible for re-execution.
func WithResponseTTL(ttl time.Duration) Option {
	return func(s *MemoryStore) {
		s.responseTTL = ttl
	}
}

// WithMaxEntries sets the upper bound on the number of records retained in memory.
// When capacity is reached, expired records and oldest completed records are
// evicted in O(1) without ever evicting active unexpired in-progress locks.
func WithMaxEntries(maxEntries int) Option {
	return func(s *MemoryStore) {
		s.maxEntries = maxEntries
	}
}

// WithClock sets the clock used to judge lock and response expiry, for tests
// and simulations. A nil clock keeps time.Now.
func WithClock(now func() time.Time) Option {
	return func(s *MemoryStore) {
		if now != nil {
			s.now = now
		}
	}
}

// NewMemoryStore creates a new MemoryStore.
//
// By default in-progress locks expire after DefaultLockTTL, completed
// responses after DefaultResponseTTL, and at most DefaultMemoryMaxEntries
// records are kept. Pass WithLockTTL, WithResponseTTL or WithMaxEntries with 0
// to remove a bound.
func NewMemoryStore(opts ...Option) *MemoryStore {
	s := &MemoryStore{
		data:            make(map[string]*memoryRecord),
		inProgressOrder: list.New(),
		completedOrder:  list.New(),
		lockTTL:         DefaultLockTTL,
		responseTTL:     DefaultResponseTTL,
		maxEntries:      DefaultMemoryMaxEntries,
		now:             time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Lock implements Store.Lock.
func (s *MemoryStore) Lock(ctx context.Context, key string) (bool, *Record, error) {
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if rec, exists := s.data[key]; exists {
		// If lock has timed out while still in progress, allow re-acquiring
		if s.lockTTL > 0 && rec.Status == StatusInProgress && now.Sub(rec.UpdatedAt) > s.lockTTL {
			rec.UpdatedAt = now
			s.inProgressOrder.MoveToBack(rec.elem)
			return false, nil, nil
		}

		// If response retention TTL has expired on completed record, reclaim as in-progress
		if s.responseTTL > 0 && rec.Status == StatusCompleted && now.Sub(rec.UpdatedAt) > s.responseTTL {
			s.completedOrder.Remove(rec.elem)
			rec.Status = StatusInProgress
			rec.Response = nil
			rec.UpdatedAt = now
			rec.elem = s.inProgressOrder.PushBack(rec)
			return false, nil, nil
		}

		// Return a copy to prevent race conditions on mutation
		recCopy := &Record{
			Status: rec.Status,
		}
		if rec.Response != nil {
			recCopy.Response = deepCopyResponse(rec.Response)
		}
		return true, recCopy, nil
	}

	if !s.ensureCapacityLocked(now) {
		return false, nil, ErrStoreFull
	}

	// Create new record in progress
	rec := &memoryRecord{
		key:       key,
		Status:    StatusInProgress,
		UpdatedAt: now,
	}
	rec.elem = s.inProgressOrder.PushBack(rec)
	s.data[key] = rec

	return false, nil, nil
}

// Save implements Store.Save.
func (s *MemoryStore) Save(ctx context.Context, key string, response Response) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	rec, exists := s.data[key]
	if !exists {
		if !s.ensureCapacityLocked(now) {
			return ErrStoreFull
		}
		rec = &memoryRecord{
			key:       key,
			Status:    StatusCompleted,
			UpdatedAt: now,
			Response:  deepCopyResponse(&response),
		}
		rec.elem = s.completedOrder.PushBack(rec)
		s.data[key] = rec
		return nil
	}

	if rec.Status == StatusInProgress {
		s.inProgressOrder.Remove(rec.elem)
		rec.Status = StatusCompleted
		rec.elem = s.completedOrder.PushBack(rec)
	} else {
		s.completedOrder.MoveToBack(rec.elem)
	}
	rec.UpdatedAt = now
	rec.Response = deepCopyResponse(&response)
	return nil
}

// Unlock implements Store.Unlock.
func (s *MemoryStore) Unlock(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if rec, exists := s.data[key]; exists && rec.Status == StatusInProgress {
		s.deleteRecordLocked(rec)
	}
	return nil
}

// Delete implements Store.Delete.
func (s *MemoryStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if rec, exists := s.data[key]; exists {
		s.deleteRecordLocked(rec)
	}
	return nil
}

// Len returns the current number of stored records.
func (s *MemoryStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data)
}

// EvictExpired removes all expired in-progress locks and expired completed responses.
// Returns the count of evicted records.
func (s *MemoryStore) EvictExpired() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.evictExpired(s.now())
}

func (s *MemoryStore) deleteRecordLocked(rec *memoryRecord) {
	if rec.Status == StatusInProgress {
		s.inProgressOrder.Remove(rec.elem)
	} else {
		s.completedOrder.Remove(rec.elem)
	}
	delete(s.data, rec.key)
}

func (s *MemoryStore) ensureCapacityLocked(now time.Time) bool {
	if s.maxEntries <= 0 || len(s.data) < s.maxEntries {
		return true
	}
	s.evictExpired(now)
	if len(s.data) < s.maxEntries {
		return true
	}
	if front := s.completedOrder.Front(); front != nil {
		s.deleteRecordLocked(front.Value.(*memoryRecord))
		return true
	}
	return false
}

func (s *MemoryStore) evictExpired(now time.Time) int {
	evicted := 0
	if s.lockTTL > 0 {
		for front := s.inProgressOrder.Front(); front != nil; {
			rec := front.Value.(*memoryRecord)
			if now.Sub(rec.UpdatedAt) <= s.lockTTL {
				break
			}
			next := front.Next()
			s.deleteRecordLocked(rec)
			evicted++
			front = next
		}
	}
	if s.responseTTL > 0 {
		for front := s.completedOrder.Front(); front != nil; {
			rec := front.Value.(*memoryRecord)
			if now.Sub(rec.UpdatedAt) <= s.responseTTL {
				break
			}
			next := front.Next()
			s.deleteRecordLocked(rec)
			evicted++
			front = next
		}
	}
	return evicted
}

func deepCopyResponse(res *Response) *Response {
	if res == nil {
		return nil
	}
	copyRes := &Response{
		StatusCode: res.StatusCode,
		Body:       append([]byte(nil), res.Body...),
	}
	if res.Headers != nil {
		copyRes.Headers = make(map[string][]string, len(res.Headers))
		for k, v := range res.Headers {
			copyRes.Headers[k] = append([]string(nil), v...)
		}
	}
	return copyRes
}
