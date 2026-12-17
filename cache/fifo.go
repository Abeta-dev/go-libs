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
	return getMapEntry(
		&c.mu, c.items, key, c.clock, c.metrics,
		func(n *fifoNode[T]) int64 { return n.expiration },
		func(n *fifoNode[T]) T { return n.value },
		c.removeNode, nil, c.onEvict,
	)
}

// Set stores an item in the cache, evicting the oldest inserted item if capacity is reached.
func (c *fifoBackend[T]) Set(key string, value T, ttl ...time.Duration) {
	var evictedKey string
	c.mu.Lock()

	var exp int64
	if len(ttl) > 0 && ttl[0] > 0 {
		exp = c.clock.Now().Add(ttl[0]).UnixNano()
	}

	if node, exists := c.items[key]; exists {
		node.value = value
		node.expiration = exp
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
	v, _, err := c.GetOrFetchWithStatus(ctx, key, ttl, nil, fetchFn)
	return v, err
}

// GetOrFetchWithStatus retrieves an item or executes fetchFn under singleflight stampede protection,
// reporting whether the result was a HIT, MISS, or COALESCED fetch.
func (c *fifoBackend[T]) GetOrFetchWithStatus(ctx context.Context, key string, ttl time.Duration, onStore func(), fetchFn func(context.Context) (T, error)) (T, FetchStatus, error) {
	return getOrFetchMapBackend(ctx, &c.sf, key, ttl, c.Get, c.Set, onStore, fetchFn)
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
