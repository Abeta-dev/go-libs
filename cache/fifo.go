// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
	"golang.org/x/sync/singleflight"
)

type fifoNode[T any] struct {
	key        string
	value      T
	expiration int64
	freshUntil int64
	seq        uint64
	prev       *fifoNode[T]
	next       *fifoNode[T]
}

// fifoBackend provides an in-memory, thread-safe cache with First-In-First-Out eviction.
// Items are evicted strictly in the order they were inserted, with O(1) performance.
type fifoBackend[T any] struct {
	mu       sync.Mutex
	capacity int
	items    map[string]*fifoNode[T]
	head     *fifoNode[T] // newest inserted
	tail     *fifoNode[T] // oldest inserted
	metrics  Metrics
	sf       singleflight.Group
	clock    clock.Clock
	onEvict  func(key string)
}

func newFIFOBackend[T any](capacity int, m Metrics, clk clock.Clock) *fifoBackend[T] {
	if capacity <= 0 {
		capacity = 128
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	c := &fifoBackend[T]{
		capacity: capacity,
		items:    make(map[string]*fifoNode[T], capacity),
		metrics:  m,
		clock:    clk,
	}
	if c.metrics.Hits == nil {
		c.metrics.Hits = metrics.NoopCounter{}
	}
	if c.metrics.Misses == nil {
		c.metrics.Misses = metrics.NoopCounter{}
	}
	if c.metrics.Evictions == nil {
		c.metrics.Evictions = metrics.NoopCounter{}
	}
	return c
}

// Get retrieves an item from the cache. Its position in the eviction queue is unchanged.
func (c *fifoBackend[T]) Get(key string) (T, bool) {
	meta, ok := c.getMeta(key)
	return meta.value, ok
}

func (c *fifoBackend[T]) getMeta(key string) (entryMeta[T], bool) {
	return getMapEntryMeta(
		&c.mu, c.items, key, c.clock, c.metrics,
		func(n *fifoNode[T]) int64 { return n.expiration },
		func(n *fifoNode[T]) T { return n.value },
		func(n *fifoNode[T]) (int64, uint64) { return n.freshUntil, n.seq },
		c.removeNode, nil, c.onEvict,
	)
}

func (c *fifoBackend[T]) hasSeq(key string, seq uint64) bool {
	return hasMapEntrySeq(&c.mu, c.items, key, seq, func(n *fifoNode[T]) uint64 { return n.seq })
}

// Set stores an item in the cache, evicting the oldest inserted item if capacity is reached.
func (c *fifoBackend[T]) Set(key string, value T, ttl ...time.Duration) {
	var d time.Duration
	if len(ttl) > 0 {
		d = ttl[0]
	}
	c.setEntry(key, value, d, 0, 0)
}

func (c *fifoBackend[T]) setEntry(key string, value T, ttl time.Duration, freshUntil int64, seq uint64) {
	var evictedKey string
	c.mu.Lock()

	exp := addDeadlineUnixNano(c.clock.Now().UnixNano(), ttl)

	if node, exists := c.items[key]; exists {
		node.value = value
		node.expiration = exp
		node.freshUntil = freshUntil
		node.seq = seq
		c.mu.Unlock()
		return
	}

	if len(c.items) >= c.capacity {
		evictedKey = c.evictOldest()
	}

	newNode := &fifoNode[T]{
		key:        key,
		value:      value,
		expiration: exp,
		freshUntil: freshUntil,
		seq:        seq,
	}
	c.addToFront(newNode)
	c.items[key] = newNode
	c.mu.Unlock()

	if evictedKey != "" && c.onEvict != nil {
		c.onEvict(evictedKey)
	}
}

// GetOrFetch retrieves an item or executes fetchFn under singleflight stampede protection.
func (c *fifoBackend[T]) GetOrFetch(ctx context.Context, key string, ttl time.Duration, fetchFn func(context.Context) (T, error)) (T, error) {
	v, _, err := c.GetOrFetchWithStatus(ctx, key, ttl, nil, nil, nil, fetchFn)
	return v, err
}

// GetOrFetchWithStatus retrieves an item or executes fetchFn under singleflight stampede protection,
// reporting whether the result was a HIT, MISS, or COALESCED fetch.
func (c *fifoBackend[T]) GetOrFetchWithStatus(ctx context.Context, key string, ttl time.Duration, guard flightGuard[T], tags []string, onStore func([]string), fetchFn func(context.Context) (T, error)) (T, FetchStatus, error) {
	return getOrFetchMapBackend(ctx, &c.sf, guard, key, ttl, tags, c.Get, c.Set, onStore, fetchFn)
}

// Delete removes an item from the cache and reports whether it existed.
func (c *fifoBackend[T]) Delete(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if node, exists := c.items[key]; exists {
		c.removeNode(node)
		delete(c.items, key)
		return true
	}
	return false
}

// DeletePrefix removes all items whose keys start with prefix and returns the deleted keys.
func (c *fifoBackend[T]) DeletePrefix(prefix string) []string {
	return deleteMapPrefix(&c.mu, c.items, prefix, c.removeNode)
}

// Len returns the count of items in the cache.
func (c *fifoBackend[T]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *fifoBackend[T]) sweepExpired(now int64) {
	sweepMapExpired(&c.mu, c.items, func(n *fifoNode[T]) int64 { return n.expiration }, c.removeNode, nil, c.metrics.Evictions, c.onEvict, now)
}

func (c *fifoBackend[T]) addToFront(node *fifoNode[T]) {
	node.prev = nil
	node.next = c.head
	if c.head != nil {
		c.head.prev = node
	}
	c.head = node
	if c.tail == nil {
		c.tail = node
	}
}

func (c *fifoBackend[T]) removeNode(node *fifoNode[T]) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		c.head = node.next
	}

	if node.next != nil {
		node.next.prev = node.prev
	} else {
		c.tail = node.prev
	}

	node.prev = nil
	node.next = nil
}

func (c *fifoBackend[T]) evictOldest() string {
	if c.tail == nil {
		return ""
	}
	oldest := c.tail
	c.removeNode(oldest)
	delete(c.items, oldest.key)
	c.metrics.Evictions.Inc()
	return oldest.key
}
