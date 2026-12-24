// SPDX-License-Identifier: MIT

package cache

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

type inFlightFetch struct {
	tags []string
}

type flightStripe struct {
	mu      sync.Mutex
	gen     atomic.Uint64
	flights map[string][]*inFlightFetch
}

// flightGuard coordinates active singleflight fetches against concurrent Set,
// Delete, DeletePrefix, and InvalidateTag(s) mutations so in-flight fetches
// neither overwrite newer state nor keep accepting coalesced callers after
// invalidation, without false collisions from unrelated keys.
type flightGuard[T any] interface {
	stripeEpoch(key string) uint64
	beginFetch(key string, epochBefore uint64, tags []string) (*inFlightFetch, T, bool)
	commitFetch(key string, f *inFlightFetch, store func())
	abortFetch(key string, f *inFlightFetch)
}

func (c *TypedCache[T]) flightStripeFor(key string) *flightStripe {
	return &c.flightStripes[fnv32(key)%numStripes]
}

func (c *TypedCache[T]) stripeEpoch(key string) uint64 {
	return c.flightStripeFor(key).gen.Load()
}

func addFlightLocked(s *flightStripe, key string, f *inFlightFetch) {
	if s.flights == nil {
		s.flights = make(map[string][]*inFlightFetch)
	}
	s.flights[key] = append(s.flights[key], f)
}

// beginFetch registers an in-flight fetch for key under its stripe lock.
// If the stripe generation changed since epochBefore and key now has a valid
// cached value, it returns that value with hit=true without registering a
// flight so a pre-DoChan Set cannot be overwritten.
func (c *TypedCache[T]) beginFetch(key string, epochBefore uint64, tags []string) (*inFlightFetch, T, bool) {
	s := c.flightStripeFor(key)
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.gen.Load() != epochBefore {
		if val, ok := c.peekValid(key); ok {
			if len(s.flights[key]) == 0 {
				c.singleflightGroup().Forget(key)
			}
			return nil, val, true
		}
	}

	f := &inFlightFetch{tags: tags}
	addFlightLocked(s, key, f)
	var zero T
	return f, zero, false
}

func (c *TypedCache[T]) commitFetch(key string, f *inFlightFetch, store func()) {
	s := c.flightStripeFor(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if removeFlightLocked(s, key, f) {
		store()
		c.singleflightGroup().Forget(key)
	}
}

func (c *TypedCache[T]) abortFetch(key string, f *inFlightFetch) {
	s := c.flightStripeFor(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if removeFlightLocked(s, key, f) {
		c.singleflightGroup().Forget(key)
	}
}

func (c *TypedCache[T]) unregisterFlight(key string, f *inFlightFetch) {
	s := c.flightStripeFor(key)
	s.mu.Lock()
	removeFlightLocked(s, key, f)
	s.mu.Unlock()
}

// removeFlightLocked removes f from s.flights[key] if still registered and
// reports whether f was present (i.e. not invalidated).
func removeFlightLocked(s *flightStripe, key string, f *inFlightFetch) bool {
	list := s.flights[key]
	idx := slices.Index(list, f)
	if idx < 0 {
		return false
	}
	last := len(list) - 1
	list[idx] = list[last]
	list[last] = nil
	if last == 0 {
		delete(s.flights, key)
	} else {
		s.flights[key] = list[:last]
	}
	return true
}

// lockInvalidateKey acquires key's stripe lock, bumps its generation, and
// detaches any in-flight singleflight or SWR refresh for key. The caller must
// unlock the returned stripe mutex when the mutation finishes.
func (c *TypedCache[T]) lockInvalidateKey(key string) *flightStripe {
	c.ensureInit()
	s := c.flightStripeFor(key)
	s.mu.Lock()
	s.gen.Add(1)
	if len(s.flights[key]) > 0 {
		delete(s.flights, key)
		c.singleflightGroup().Forget(key)
	}
	if c.swrActive.Load() > 0 {
		c.swrMu.Lock()
		c.cancelSWRFlightLocked(key)
		c.swrMu.Unlock()
	}
	return s
}

func (c *TypedCache[T]) lockAllFlightStripes() {
	for i := range c.flightStripes {
		c.flightStripes[i].mu.Lock()
		c.flightStripes[i].gen.Add(1)
	}
}

func (c *TypedCache[T]) unlockAllFlightStripes() {
	for i := range c.flightStripes {
		c.flightStripes[i].mu.Unlock()
	}
}

func (c *TypedCache[T]) invalidatePrefixFlightsLocked(prefix string) {
	sf := c.singleflightGroup()
	for i := range c.flightStripes {
		s := &c.flightStripes[i]
		for k := range s.flights {
			if strings.HasPrefix(k, prefix) {
				delete(s.flights, k)
				sf.Forget(k)
			}
		}
	}
}

func (c *TypedCache[T]) invalidateTaggedFlightsLocked(tags []string) {
	sf := c.singleflightGroup()
	for i := range c.flightStripes {
		s := &c.flightStripes[i]
		for k, list := range s.flights {
			if slices.ContainsFunc(list, func(f *inFlightFetch) bool {
				return hasMatchingTag(f.tags, tags)
			}) {
				delete(s.flights, k)
				sf.Forget(k)
			}
		}
	}
}

func hasMatchingTag(flightTags, targetTags []string) bool {
	for _, ft := range flightTags {
		if ft != "" && slices.Contains(targetTags, ft) {
			return true
		}
	}
	return false
}

func (c *TypedCache[T]) peekValid(key string) (T, bool) {
	now := c.clock.Now().UnixNano()
	switch c.policy {
	case EvictionLRU:
		return peekMapEntry(&c.lru.mu, c.lru.items, key, now, func(n *lruNode[T]) int64 { return n.expiration }, func(n *lruNode[T]) T { return n.value })
	case EvictionLFU:
		return peekMapEntry(&c.lfu.mu, c.lfu.items, key, now, func(n *lfuNode[T]) int64 { return n.expiration }, func(n *lfuNode[T]) T { return n.value })
	case EvictionFIFO:
		return peekMapEntry(&c.fifo.mu, c.fifo.items, key, now, func(n *fifoNode[T]) int64 { return n.expiration }, func(n *fifoNode[T]) T { return n.value })
	default:
		if val, ok := c.data.Load(key); ok {
			item := val.(Item[T])
			if item.Expiration == 0 || item.Expiration > now {
				return item.Value, true
			}
		}
		var zero T
		return zero, false
	}
}

func peekMapEntry[T, N any](
	mu *sync.Mutex,
	items map[string]*N,
	key string,
	now int64,
	expOf func(*N) int64,
	valOf func(*N) T,
) (T, bool) {
	mu.Lock()
	node, exists := items[key]
	if exists {
		if exp := expOf(node); exp == 0 || exp > now {
			val := valOf(node)
			mu.Unlock()
			return val, true
		}
	}
	mu.Unlock()
	var zero T
	return zero, false
}
