// SPDX-License-Identifier: MIT

// Package obsring provides zero-dependency, concurrency-safe in-process
// diagnostics primitives: a generic fixed-capacity ring buffer, an atomic
// per-route RED (Rate, Errors, Duration) latency percentile snapshotter with
// cardinality protection, and a structured log/span diagnostics hub.
package obsring

import "sync"

// DefaultRingCapacity is used by NewRing when the caller supplies a
// non-positive capacity.
const DefaultRingCapacity = 128

// Ring is a concurrency-safe, fixed-capacity generic circular buffer.
// When the buffer reaches capacity, Push overwrites the oldest stored item in
// O(1) time and increments the dropped counter.
type Ring[T any] struct {
	mu      sync.RWMutex
	items   []T
	head    int
	count   int
	dropped uint64
}

// NewRing allocates a bounded Ring holding at most capacity items.
// Non-positive capacities default to DefaultRingCapacity.
func NewRing[T any](capacity int) *Ring[T] {
	if capacity <= 0 {
		capacity = DefaultRingCapacity
	}
	return &Ring[T]{
		items: make([]T, capacity),
	}
}

// Push appends item to the ring in O(1) time. When the ring is already full,
// the oldest entry is overwritten and Dropped is incremented.
// Calling Push on a nil or zero-capacity Ring is a no-op.
func (r *Ring[T]) Push(item T) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	size := len(r.items)
	if size == 0 {
		return
	}
	if r.count < size {
		idx := (r.head + r.count) % size
		r.items[idx] = item
		r.count++
		return
	}
	r.items[r.head] = item
	r.head = (r.head + 1) % size
	r.dropped++
}

// Snapshot returns a copy of buffered items in chronological (oldest-to-newest)
// order. When limit > 0 and smaller than Len(), the most recent limit items
// are returned in chronological order. Non-positive limits return all items.
func (r *Ring[T]) Snapshot(limit int) []T {
	if r == nil {
		return []T{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	n := effectiveLimit(r.count, limit)
	if n == 0 {
		return []T{}
	}
	size := len(r.items)
	startOffset := r.count - n
	out := make([]T, n)
	for i := range n {
		out[i] = r.items[(r.head+startOffset+i)%size]
	}
	return out
}

// Recent returns a copy of buffered items in reverse-chronological
// (newest-first) order. When limit > 0 and smaller than Len(), the most recent
// limit items are returned newest-first. Non-positive limits return all items.
func (r *Ring[T]) Recent(limit int) []T {
	if r == nil {
		return []T{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	n := effectiveLimit(r.count, limit)
	if n == 0 {
		return []T{}
	}
	size := len(r.items)
	newestIdx := (r.head + r.count - 1) % size
	out := make([]T, n)
	for i := range n {
		out[i] = r.items[(newestIdx-i+size)%size]
	}
	return out
}

// Len reports the number of items currently stored in the ring.
func (r *Ring[T]) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.count
}

// Cap reports the fixed maximum capacity of the ring.
func (r *Ring[T]) Cap() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.items)
}

// Dropped reports the cumulative number of oldest entries overwritten because
// the ring reached capacity since initialization or the last Clear call.
func (r *Ring[T]) Dropped() uint64 {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.dropped
}

// Clear removes all stored items, zeros underlying slots so referenced objects
// can be garbage collected, and resets Len and Dropped to zero.
func (r *Ring[T]) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.items)
	r.head = 0
	r.count = 0
	r.dropped = 0
}

func effectiveLimit(count, limit int) int {
	if limit > 0 && limit < count {
		return limit
	}
	return count
}
