// SPDX-License-Identifier: MIT

// Package cache provides a thread-safe, singleflight-protected in-memory cache with TTL.
package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
	"golang.org/x/sync/singleflight"
)

// DefaultCapacity is the default maximum number of entries allowed in the
// cache. Pass WithCapacity(0) with EvictionSampledLRU for an unbounded cache.
// Capacity enforcement is opt-in via WithCapacity(n).
const DefaultCapacity = 10000

const (
	numStripes         = 16
	evictionSampleSize = 16
)

func fnv32(key string) uint32 {
	var hash uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		hash ^= uint32(key[i])
		hash *= 16777619
	}
	return hash
}

// Item represents a cached value with its expiration time and creation timestamp.
type Item[T any] struct {
	Value      T
	Expiration int64
	CreatedAt  int64
	freshUntil int64
	seq        uint64
}

// Metrics holds optional metrics instrumentation for cache observability.
type Metrics struct {
	Hits      metrics.Counter
	Misses    metrics.Counter
	Evictions metrics.Counter
}

// EvictionPolicy defines the replacement algorithm used when capacity is exceeded.
type EvictionPolicy int

const (
	// EvictionSampledLRU selects candidates from a random sample and evicts the least recently accessed (Redis-style).
	EvictionSampledLRU EvictionPolicy = iota
	// EvictionLRU evicts the strictly least recently used item (O(1) doubly-linked list).
	EvictionLRU
	// EvictionLFU evicts the strictly least frequently used item (O(1) frequency buckets).
	EvictionLFU
	// EvictionFIFO evicts the strictly first inserted item (O(1) insertion order).
	EvictionFIFO
)

// WithEvictionPolicy sets the eviction policy to use when capacity is exceeded.
// Defaults to EvictionSampledLRU.
func WithEvictionPolicy[T any](policy EvictionPolicy) Option[T] {
	return func(c *TypedCache[T]) {
		c.policy = policy
	}
}

// Option configures a TypedCache.
type Option[T any] func(*TypedCache[T])

// WithClock sets an abstract time source for the cache.
// If nil or not provided, clock.NewReal() is used.
func WithClock[T any](c clock.Clock) Option[T] {
	return func(tc *TypedCache[T]) {
		if c != nil {
			tc.clock = c
		}
	}
}

// WithMetrics attaches metrics collectors to the cache.
func WithMetrics[T any](m Metrics) Option[T] {
	return func(c *TypedCache[T]) {
		c.metrics = m
	}
}

// WithEvictionInterval starts a background goroutine that sweeps and evicts
// expired cache entries at the specified interval. Call Close() to stop the sweeper.
func WithEvictionInterval[T any](d time.Duration) Option[T] {
	return func(c *TypedCache[T]) {
		c.evictInterval = d
	}
}

// WithCapacity sets an upper bound on the number of entries stored in the cache.
// When capacity is exceeded, an existing entry (the oldest or an expired entry) is evicted.
// If maxEntries <= 0, capacity enforcement is disabled (unbounded).
func WithCapacity[T any](maxEntries int) Option[T] {
	return func(c *TypedCache[T]) {
		c.capacity = maxEntries
	}
}

// WithMaxSWRConcurrency bounds the maximum number of concurrent background
// stale-while-revalidate refresh goroutines across the cache. Defaults to 64
// when unset or <= 0.
func WithMaxSWRConcurrency[T any](maxConcurrent int) Option[T] {
	return func(c *TypedCache[T]) {
		if maxConcurrent > 0 {
			c.swrMaxConc = maxConcurrent
		}
	}
}

// WithSWRRefreshTimeout bounds the execution lifetime of each detached
// background stale-while-revalidate refresh goroutine. Defaults to 30s when
// unset or <= 0.
func WithSWRRefreshTimeout[T any](timeout time.Duration) Option[T] {
	return func(c *TypedCache[T]) {
		if timeout > 0 {
			c.swrRefreshTimeout = timeout
		}
	}
}

// Cache defines a generic type-safe cache interface with stampede protection.
type Cache[T any] interface {
	// Get retrieves an item from the cache. Returns false if not found or expired.
	Get(key string) (T, bool)
	// Set stores an item in the cache with an optional TTL.
	Set(key string, value T, ttl ...time.Duration)
	// GetOrFetch attempts to get an item from cache, or fetches it via fetchFn under singleflight stampede protection.
	GetOrFetch(ctx context.Context, key string, ttl time.Duration, fetchFn func(context.Context) (T, error)) (T, error)
	// Delete removes an item from the cache.
	Delete(key string)
	// Len returns the number of active items stored in the cache in O(1) time.
	Len() int
}

// TypedCache provides type-safe in-memory caching with singleflight stampede protection.
type TypedCache[T any] struct {
	policy        EvictionPolicy
	data          sync.Map
	sf            singleflight.Group
	metrics       Metrics
	stopEvict     chan struct{}
	closeOnce     sync.Once
	capacity      int
	stripes       [numStripes]sync.Mutex
	size          atomic.Int64
	evictOffset   atomic.Uint64
	entrySeq      atomic.Uint64
	clock         clock.Clock
	evictInterval time.Duration

	lru      *lruBackend[T]
	lfu      *lfuBackend[T]
	fifo     *fifoBackend[T]
	initOnce sync.Once

	// invMu/invGen implement storeGuard: Set, Delete and invalidations bump
	// the generation of the key's stripe so in-flight fetches cannot store
	// values read before the change.
	invMu  [numStripes]sync.Mutex
	invGen [numStripes]uint64

	tagMu     sync.Mutex
	tagToKeys map[string]map[string]struct{}
	keyToTags map[string]map[string]struct{}

	swrMaxConc        int
	swrRefreshTimeout time.Duration
	swrActive         atomic.Int64
	swrMu             sync.Mutex
	swrInFlight       map[string]*swrFlight
	swrSem            chan struct{}
	swrCtx            context.Context
	swrCancel         context.CancelFunc
	swrClosed         bool
	swrWG             sync.WaitGroup
}

func (c *TypedCache[T]) ensureInit() {
	c.initOnce.Do(func() {
		if c.clock == nil {
			c.clock = clock.NewReal()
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
		capVal := c.capacity
		if capVal <= 0 {
			capVal = 128
		}
		switch c.policy {
		case EvictionLRU:
			if c.lru == nil {
				c.lru = newLRUBackend[T](capVal, c.metrics, c.clock)
			}
			c.lru.onEvict = c.removeKeyTags
		case EvictionLFU:
			if c.lfu == nil {
				c.lfu = newLFUBackend[T](capVal, c.metrics, c.clock)
			}
			c.lfu.onEvict = c.removeKeyTags
		case EvictionFIFO:
			if c.fifo == nil {
				c.fifo = newFIFOBackend[T](capVal, c.metrics, c.clock)
			}
			c.fifo.onEvict = c.removeKeyTags
		}
	})
}

func (c *TypedCache[T]) getStripe(key string) *sync.Mutex {
	return &c.stripes[fnv32(key)%numStripes]
}

// NewTypedCache creates a new type-safe in-memory cache for type T. By default
// it uses EvictionLRU bounded to DefaultCapacity entries; expired entries are
// removed lazily on access and by LRU eviction, or eagerly with
// WithEvictionInterval.
func NewTypedCache[T any](opts ...Option[T]) *TypedCache[T] {
	c := &TypedCache[T]{
		capacity: DefaultCapacity,
		policy:   EvictionLRU,
		clock:    clock.NewReal(),
		metrics: Metrics{
			Hits:      metrics.NoopCounter{},
			Misses:    metrics.NoopCounter{},
			Evictions: metrics.NoopCounter{},
		},
	}
	for _, opt := range opts {
		opt(c)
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

	capVal := c.capacity
	if capVal <= 0 {
		capVal = 128
	}

	if c.clock == nil {
		c.clock = clock.NewReal()
	}

	switch c.policy {
	case EvictionLRU:
		c.lru = newLRUBackend[T](capVal, c.metrics, c.clock)
		c.lru.onEvict = c.removeKeyTags
	case EvictionLFU:
		c.lfu = newLFUBackend[T](capVal, c.metrics, c.clock)
		c.lfu.onEvict = c.removeKeyTags
	case EvictionFIFO:
		c.fifo = newFIFOBackend[T](capVal, c.metrics, c.clock)
		c.fifo.onEvict = c.removeKeyTags
	}

	if c.evictInterval > 0 {
		c.stopEvict = make(chan struct{})
		go c.startEviction(c.evictInterval)
	}

	return c
}

func (c *TypedCache[T]) startEviction(interval time.Duration) {
	ticker := c.clock.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopEvict:
			return
		case <-ticker.C():
			c.sweepExpired(c.clock.Now().UnixNano())
		}
	}
}

func (c *TypedCache[T]) sweepExpired(now int64) {
	switch c.policy {
	case EvictionLRU:
		c.lru.sweepExpired(now)
	case EvictionLFU:
		c.lfu.sweepExpired(now)
	case EvictionFIFO:
		c.fifo.sweepExpired(now)
	default:
		c.sweepSampledExpired(now)
	}
}

func (c *TypedCache[T]) sweepSampledExpired(now int64) {
	c.data.Range(func(k, v any) bool {
		if item, ok := v.(Item[T]); ok && item.Expiration > 0 && item.Expiration <= now {
			keyStr, ok := k.(string)
			if ok {
				stripe := c.getStripe(keyStr)
				stripe.Lock()
				evicted := false
				if v2, ok2 := c.data.Load(k); ok2 {
					if item2, ok3 := v2.(Item[T]); ok3 && item2.Expiration > 0 && item2.Expiration <= now {
						if _, loaded := c.data.LoadAndDelete(k); loaded {
							c.size.Add(-1)
							c.metrics.Evictions.Inc()
							evicted = true
						}
					}
				}
				stripe.Unlock()
				if evicted {
					c.removeKeyTags(keyStr)
				}
			}
		}
		return true
	})
}

func (c *TypedCache[T]) findFallbackEvictionCandidate(newKey string, now int64) any {
	var (
		oldestKey  any
		oldestTime int64 = 1<<63 - 1
		expiredKey any
		sampled    int
	)
	c.data.Range(func(k, v any) bool {
		if k == newKey {
			return true
		}
		sampled++
		if item, ok := v.(Item[T]); ok {
			if item.Expiration > 0 && item.Expiration <= now {
				expiredKey = k
				return false
			}
			if item.CreatedAt < oldestTime {
				oldestTime = item.CreatedAt
				oldestKey = k
			}
		} else {
			oldestKey = k
		}
		return sampled < evictionSampleSize
	})

	if expiredKey != nil {
		return expiredKey
	}
	return oldestKey
}

func (c *TypedCache[T]) findSampledEvictionCandidate(newKey string, now int64) any {
	var (
		oldestKey  any
		oldestTime int64 = 1<<63 - 1
		expiredKey any
		sampled    int
	)

	sz := c.size.Load()
	stride := 1
	if s := sz / int64(evictionSampleSize); s > 1 {
		//nolint:gosec // G115: bounded by cache capacity
		stride = int(s)
	}
	//nolint:gosec // G115: modulo arithmetic guarantees bounded result
	offset := int(c.evictOffset.Add(1) % uint64(stride))

	var idx int
	c.data.Range(func(k, v any) bool {
		if k == newKey {
			return true
		}
		if idx >= offset && (idx-offset)%stride == 0 {
			sampled++
			if item, ok := v.(Item[T]); ok {
				if item.Expiration > 0 && item.Expiration <= now {
					expiredKey = k
					return false
				}
				if item.CreatedAt < oldestTime {
					oldestTime = item.CreatedAt
					oldestKey = k
				}
			} else {
				oldestKey = k
			}
			if sampled >= evictionSampleSize {
				return false
			}
		}
		idx++
		return true
	})

	if expiredKey != nil {
		return expiredKey
	}
	if oldestKey != nil {
		return oldestKey
	}

	return c.findFallbackEvictionCandidate(newKey, now)
}

func (c *TypedCache[T]) evictIfNeeded(newKey string) []string {
	if c.capacity <= 0 {
		return nil
	}

	var evicted []string
	for c.size.Load() >= int64(c.capacity) {
		now := c.clock.Now().UnixNano()
		targetKey := c.findSampledEvictionCandidate(newKey, now)
		if targetKey == nil {
			break
		}

		if _, loaded := c.data.LoadAndDelete(targetKey); loaded {
			c.size.Add(-1)
			c.metrics.Evictions.Inc()
			if kStr, ok := targetKey.(string); ok {
				evicted = append(evicted, kStr)
			}
		}
	}
	return evicted
}

// Close stops any background eviction and stale-while-revalidate refresh
// goroutines and waits for them to exit cleanly.
func (c *TypedCache[T]) Close() {
	c.closeOnce.Do(func() {
		if c.stopEvict != nil {
			close(c.stopEvict)
		}
		c.closeSWR()
	})
}

// MemoryCache provides in-memory caching for any values with singleflight stampede protection.
type MemoryCache = TypedCache[any]

// NewMemoryCache creates a new stampede-protected in-memory cache for any value.
func NewMemoryCache(opts ...Option[any]) *MemoryCache {
	return NewTypedCache[any](opts...)
}

func (c *TypedCache[T]) putSampledItem(key string, item Item[T]) {
	if c.capacity > 0 {
		var evicted []string
		stripe := c.getStripe(key)
		stripe.Lock()
		if _, exists := c.data.Load(key); !exists {
			evicted = append(evicted, c.evictIfNeeded(key)...)
		}
		if _, loaded := c.data.Swap(key, item); !loaded {
			c.size.Add(1)
		}
		if c.size.Load() > int64(c.capacity) {
			evicted = append(evicted, c.evictIfNeeded(key)...)
		}
		stripe.Unlock()
		for _, k := range evicted {
			c.removeKeyTags(k)
		}
		return
	}
	if _, loaded := c.data.Swap(key, item); !loaded {
		c.size.Add(1)
	}
}

func (c *TypedCache[T]) storeSampledItem(key string, newValue T, ttl time.Duration, tags []string) {
	nowNano := c.clock.Now().UnixNano()
	item := Item[T]{
		Value:      newValue,
		Expiration: addDeadlineUnixNano(nowNano, ttl),
		CreatedAt:  nowNano,
		seq:        c.entrySeq.Add(1),
	}
	c.putSampledItem(key, item)
	c.replaceKeyTags(key, tags)
}

func (c *TypedCache[T]) getOrFetchSampledLRU(ctx context.Context, key string, ttl time.Duration, tags []string, fetchFn func(context.Context) (T, error)) (T, FetchStatus, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, "", err
	}

	// Fast path: check cache
	if val, ok := c.data.Load(key); ok {
		item := val.(Item[T])
		if item.Expiration == 0 || item.Expiration > c.clock.Now().UnixNano() {
			c.metrics.Hits.Inc()
			return item.Value, FetchStatusHit, nil
		}
	}

	c.metrics.Misses.Inc()

	// Cache miss or expired: use singleflight to fetch
	return doSingleflight(ctx, &c.sf, c, key, fetchFn, func(newValue T) {
		c.storeSampledItem(key, newValue, ttl, tags)
	})
}

// GetOrFetch attempts to get a value from cache. If it misses or is expired,
// it uses singleflight to ensure fetchFn is only executed once for concurrent requests.
func (c *TypedCache[T]) GetOrFetch(ctx context.Context, key string, ttl time.Duration, fetchFn func(context.Context) (T, error)) (T, error) {
	v, _, err := c.GetOrFetchWithStatus(ctx, key, ttl, fetchFn)
	return v, err
}

// Get retrieves an item from the cache. Returns false if missing or expired.
func (c *TypedCache[T]) Get(key string) (T, bool) {
	meta, ok := c.getEntryMeta(key)
	return meta.value, ok
}

func (c *TypedCache[T]) getEntryMeta(key string) (entryMeta[T], bool) {
	c.ensureInit()
	switch c.policy {
	case EvictionLRU:
		return c.lru.getMeta(key)
	case EvictionLFU:
		return c.lfu.getMeta(key)
	case EvictionFIFO:
		return c.fifo.getMeta(key)
	}

	if val, ok := c.data.Load(key); ok {
		item := val.(Item[T])
		if item.Expiration == 0 || item.Expiration > c.clock.Now().UnixNano() {
			c.metrics.Hits.Inc()
			return entryMeta[T]{value: item.Value, freshUntil: item.freshUntil, seq: item.seq}, true
		}
		// Expired entry cleanup under stripe lock
		stripe := c.getStripe(key)
		stripe.Lock()
		evicted := false
		if val2, ok2 := c.data.Load(key); ok2 {
			item2 := val2.(Item[T])
			if item2.Expiration > 0 && item2.Expiration <= c.clock.Now().UnixNano() {
				if _, loaded := c.data.LoadAndDelete(key); loaded {
					c.size.Add(-1)
					c.metrics.Evictions.Inc()
					evicted = true
				}
			}
		}
		stripe.Unlock()
		if evicted {
			c.removeKeyTags(key)
		}
	}
	c.metrics.Misses.Inc()
	return entryMeta[T]{}, false
}

// Set stores an item in the cache with an optional TTL. If no TTL is passed, it does not expire.
func (c *TypedCache[T]) Set(key string, value T, ttl ...time.Duration) {
	var d time.Duration
	if len(ttl) > 0 {
		d = ttl[0]
	}
	c.setAndCancelSWR(key, value, d)
	c.removeKeyTags(key)
}

func (c *TypedCache[T]) setValueWithMeta(key string, value T, ttl time.Duration, freshUntil int64) {
	c.ensureInit()
	seq := c.entrySeq.Add(1)
	switch c.policy {
	case EvictionLRU:
		c.lru.setEntry(key, value, ttl, freshUntil, seq)
		return
	case EvictionLFU:
		c.lfu.setEntry(key, value, ttl, freshUntil, seq)
		return
	case EvictionFIFO:
		c.fifo.setEntry(key, value, ttl, freshUntil, seq)
		return
	}

	nowNano := c.clock.Now().UnixNano()
	item := Item[T]{
		Value:      value,
		Expiration: addDeadlineUnixNano(nowNano, ttl),
		CreatedAt:  nowNano,
		freshUntil: freshUntil,
		seq:        seq,
	}
	c.putSampledItem(key, item)
}

// Len returns the count of items currently in the cache in O(1) time.
func (c *TypedCache[T]) Len() int {
	c.ensureInit()
	switch c.policy {
	case EvictionLRU:
		return c.lru.Len()
	case EvictionLFU:
		return c.lfu.Len()
	case EvictionFIFO:
		return c.fifo.Len()
	}

	n := c.size.Load()
	if n < 0 {
		return 0
	}
	return int(n)
}

// Delete removes an item from the cache.
func (c *TypedCache[T]) Delete(key string) {
	_ = c.deleteKey(key)
}

func (c *TypedCache[T]) deleteKey(key string) bool {
	c.ensureInit()
	var deleted bool
	if c.swrActive.Load() > 0 {
		c.swrMu.Lock()
		c.cancelSWRFlightLocked(key)
		c.invalidateKey(key, func() { deleted = c.deleteKeyBackend(key) })
		c.swrMu.Unlock()
	} else {
		c.invalidateKey(key, func() { deleted = c.deleteKeyBackend(key) })
	}
	c.removeKeyTags(key)
	return deleted
}

func (c *TypedCache[T]) deleteKeyBackend(key string) bool {
	switch c.policy {
	case EvictionLRU:
		return c.lru.Delete(key)
	case EvictionLFU:
		return c.lfu.Delete(key)
	case EvictionFIFO:
		return c.fifo.Delete(key)
	default:
		if c.capacity > 0 {
			stripe := c.getStripe(key)
			stripe.Lock()
			_, loaded := c.data.LoadAndDelete(key)
			if loaded {
				c.size.Add(-1)
			}
			stripe.Unlock()
			return loaded
		}
		if _, loaded := c.data.LoadAndDelete(key); loaded {
			c.size.Add(-1)
			return true
		}
		return false
	}
}

func (c *TypedCache[T]) fetchGeneration(key string) uint64 {
	i := fnv32(key) % numStripes
	c.invMu[i].Lock()
	gen := c.invGen[i]
	c.invMu[i].Unlock()
	return gen
}

func (c *TypedCache[T]) storeIfCurrent(key string, gen uint64, store func()) {
	i := fnv32(key) % numStripes
	c.invMu[i].Lock()
	defer c.invMu[i].Unlock()
	if c.invGen[i] == gen {
		store()
	}
}

// invalidateKey runs mutate while bumping key's generation and detaching any
// in-flight fetch for key, so that fetch can neither store its result nor be
// joined by later callers.
func (c *TypedCache[T]) invalidateKey(key string, mutate func()) {
	c.ensureInit()
	i := fnv32(key) % numStripes
	c.invMu[i].Lock()
	defer c.invMu[i].Unlock()
	c.invGen[i]++
	c.singleflightGroup().Forget(key)
	mutate()
}

// invalidateAll runs mutate while bumping every stripe's generation.
func (c *TypedCache[T]) invalidateAll(mutate func()) {
	for i := range c.invMu {
		c.invMu[i].Lock()
		c.invGen[i]++
	}
	defer func() {
		for i := range c.invMu {
			c.invMu[i].Unlock()
		}
	}()
	mutate()
}
