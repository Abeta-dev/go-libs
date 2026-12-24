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

type lfuNode[T any] struct {
	key        string
	value      T
	freq       int
	expiration int64
	freshUntil int64
	seq        uint64
	prev       *lfuNode[T]
	next       *lfuNode[T]
}

type lfuList[T any] struct {
	head *lfuNode[T]
	tail *lfuNode[T]
	len  int
}

func (l *lfuList[T]) pushFront(node *lfuNode[T]) {
	node.prev = nil
	node.next = l.head
	if l.head != nil {
		l.head.prev = node
	}
	l.head = node
	if l.tail == nil {
		l.tail = node
	}
	l.len++
}

func (l *lfuList[T]) remove(node *lfuNode[T]) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		l.head = node.next
	}

	if node.next != nil {
		node.next.prev = node.prev
	} else {
		l.tail = node.prev
	}

	node.prev = nil
	node.next = nil
	l.len--
}

func (l *lfuList[T]) popTail() *lfuNode[T] {
	if l.tail == nil {
		return nil
	}
	t := l.tail
	l.remove(t)
	return t
}

// lfuBackend provides an in-memory, thread-safe cache with Least-Frequently-Used eviction.
// Access frequencies are tracked in O(1) time complexity with recency tie-breaking.
type lfuBackend[T any] struct {
	mu          sync.Mutex
	capacity    int
	minFreq     int
	items       map[string]*lfuNode[T]
	freqBuckets map[int]*lfuList[T]
	metrics     Metrics
	sf          singleflight.Group
	clock       clock.Clock
	onEvict     func(key string)
}

func newLFUBackend[T any](capacity int, m Metrics, clk clock.Clock) *lfuBackend[T] {
	if capacity <= 0 {
		capacity = 128
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	c := &lfuBackend[T]{
		capacity:    capacity,
		minFreq:     0,
		items:       make(map[string]*lfuNode[T], capacity),
		freqBuckets: make(map[int]*lfuList[T]),
		metrics:     m,
		clock:       clk,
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

// Get retrieves an item, increments its access frequency, and returns true if found.
func (c *lfuBackend[T]) Get(key string) (T, bool) {
	meta, ok := c.getMeta(key)
	return meta.value, ok
}

func (c *lfuBackend[T]) getMeta(key string) (entryMeta[T], bool) {
	return getMapEntryMeta(
		&c.mu, c.items, key, c.clock, c.metrics,
		func(n *lfuNode[T]) int64 { return n.expiration },
		func(n *lfuNode[T]) T { return n.value },
		func(n *lfuNode[T]) (int64, uint64) { return n.freshUntil, n.seq },
		c.removeNode, c.incrementFreq, c.onEvict,
	)
}

func (c *lfuBackend[T]) hasSeq(key string, seq uint64) bool {
	return hasMapEntrySeq(&c.mu, c.items, key, seq, func(n *lfuNode[T]) uint64 { return n.seq })
}

// Set inserts or updates an item in the cache, evicting the least frequently used item if capacity is reached.
func (c *lfuBackend[T]) Set(key string, value T, ttl ...time.Duration) {
	var d time.Duration
	if len(ttl) > 0 {
		d = ttl[0]
	}
	c.setEntry(key, value, d, 0, 0)
}

func (c *lfuBackend[T]) setEntry(key string, value T, ttl time.Duration, freshUntil int64, seq uint64) {
	var evictedKey string
	c.mu.Lock()

	exp := addDeadlineUnixNano(c.clock.Now().UnixNano(), ttl)

	if node, exists := c.items[key]; exists {
		node.value = value
		node.expiration = exp
		node.freshUntil = freshUntil
		node.seq = seq
		c.incrementFreq(node)
		c.mu.Unlock()
		return
	}

	if len(c.items) >= c.capacity {
		evictedKey = c.evictMinFreq()
	}

	newNode := &lfuNode[T]{
		key:        key,
		value:      value,
		freq:       1,
		expiration: exp,
		freshUntil: freshUntil,
		seq:        seq,
	}
	c.items[key] = newNode
	c.getBucket(1).pushFront(newNode)
	c.minFreq = 1
	c.mu.Unlock()

	if evictedKey != "" && c.onEvict != nil {
		c.onEvict(evictedKey)
	}
}

// GetOrFetch retrieves an item or executes fetchFn under singleflight stampede protection.
func (c *lfuBackend[T]) GetOrFetch(ctx context.Context, key string, ttl time.Duration, fetchFn func(context.Context) (T, error)) (T, error) {
	v, _, err := c.GetOrFetchWithStatus(ctx, key, ttl, nil, nil, nil, fetchFn)
	return v, err
}

// GetOrFetchWithStatus retrieves an item or executes fetchFn under singleflight stampede protection,
// reporting whether the result was a HIT, MISS, or COALESCED fetch.
func (c *lfuBackend[T]) GetOrFetchWithStatus(ctx context.Context, key string, ttl time.Duration, guard flightGuard[T], tags []string, onStore func([]string), fetchFn func(context.Context) (T, error)) (T, FetchStatus, error) {
	return getOrFetchMapBackend(ctx, &c.sf, guard, key, ttl, tags, c.Get, c.Set, onStore, fetchFn)
}

// Delete removes an item from the cache and reports whether it existed.
func (c *lfuBackend[T]) Delete(key string) bool {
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
func (c *lfuBackend[T]) DeletePrefix(prefix string) []string {
	return deleteMapPrefix(&c.mu, c.items, prefix, c.removeNode)
}

// Len returns the number of items stored in the cache.
func (c *lfuBackend[T]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *lfuBackend[T]) sweepExpired(now int64) {
	sweepMapExpired(&c.mu, c.items, func(n *lfuNode[T]) int64 { return n.expiration }, c.removeNode, c.reconcileMinFreqLocked, c.metrics.Evictions, c.onEvict, now)
}

func (c *lfuBackend[T]) reconcileMinFreqLocked() {
	if len(c.items) == 0 {
		c.minFreq = 0
		return
	}
	if bucket := c.freqBuckets[c.minFreq]; bucket != nil && bucket.len > 0 {
		return
	}
	minF := 0
	for freq, bucket := range c.freqBuckets {
		if bucket.len > 0 && (minF == 0 || freq < minF) {
			minF = freq
		}
	}
	c.minFreq = minF
}

func (c *lfuBackend[T]) getBucket(freq int) *lfuList[T] {
	bucket, ok := c.freqBuckets[freq]
	if !ok {
		bucket = &lfuList[T]{}
		c.freqBuckets[freq] = bucket
	}
	return bucket
}

func (c *lfuBackend[T]) incrementFreq(node *lfuNode[T]) {
	oldBucket := c.freqBuckets[node.freq]
	if oldBucket != nil {
		oldBucket.remove(node)
		if oldBucket.len == 0 {
			delete(c.freqBuckets, node.freq)
			if node.freq == c.minFreq {
				c.minFreq++
			}
		}
	}
	node.freq++
	c.getBucket(node.freq).pushFront(node)
}

func (c *lfuBackend[T]) removeNode(node *lfuNode[T]) {
	bucket := c.freqBuckets[node.freq]
	if bucket != nil {
		bucket.remove(node)
		if bucket.len == 0 {
			delete(c.freqBuckets, node.freq)
		}
	}
}

func (c *lfuBackend[T]) evictMinFreq() string {
	c.reconcileMinFreqLocked()
	bucket := c.freqBuckets[c.minFreq]
	if bucket == nil || bucket.len == 0 {
		return ""
	}
	victim := bucket.popTail()
	if bucket.len == 0 {
		delete(c.freqBuckets, c.minFreq)
	}
	delete(c.items, victim.key)
	c.metrics.Evictions.Inc()
	return victim.key
}
