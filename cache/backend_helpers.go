// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
	"golang.org/x/sync/singleflight"
)

type singleflightPanic struct {
	value any
}

type singleflightHit[T any] struct {
	value T
}

func addDeadlineUnixNano(nowNano int64, d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	dn := int64(d)
	if nowNano > math.MaxInt64-dn {
		return math.MaxInt64
	}
	return nowNano + dn
}

func doSingleflight[T any](
	ctx context.Context,
	sf *singleflight.Group,
	guard flightGuard[T],
	epochBefore uint64,
	key string,
	tags []string,
	fetchFn func(context.Context) (T, error),
	storeFn func(T, []string),
) (T, FetchStatus, error) {
	var clonedTags []string
	if len(tags) > 0 {
		clonedTags = slices.Clone(tags)
	}
	var executed atomic.Bool
	ch := sf.DoChan(key, func() (val any, err error) {
		executed.Store(true)
		var flight *inFlightFetch
		committed := false
		defer func() {
			if r := recover(); r != nil {
				val = singleflightPanic{value: r}
				err = nil
			}
			if guard != nil && flight != nil && !committed {
				guard.abortFetch(key, flight)
			}
		}()
		if guard != nil {
			var hitVal T
			var hit bool
			flight, hitVal, hit = guard.beginFetch(key, epochBefore, clonedTags)
			if hit {
				return singleflightHit[T]{value: hitVal}, nil
			}
		}
		bgCtx := context.WithoutCancel(ctx)
		newValue, fetchErr := fetchFn(bgCtx)
		if fetchErr != nil {
			var zero T
			return zero, fetchErr
		}
		if guard != nil {
			committed = true
			guard.commitFetch(key, flight, func() { storeFn(newValue, clonedTags) })
		} else {
			storeFn(newValue, clonedTags)
		}
		return newValue, nil
	})

	select {
	case <-ctx.Done():
		var zero T
		return zero, "", ctx.Err()
	case res := <-ch:
		return resolveSingleflightResult[T](res, executed.Load())
	}
}

func resolveSingleflightResult[T any](res singleflight.Result, executed bool) (T, FetchStatus, error) {
	if sp, ok := res.Val.(singleflightPanic); ok {
		panic(sp.value)
	}
	if hit, ok := res.Val.(singleflightHit[T]); ok {
		return hit.value, FetchStatusHit, nil
	}
	if res.Err != nil {
		var zero T
		return zero, "", res.Err
	}
	// A nil result for an interface T (for example MemoryCache) must not
	// panic on the type assertion.
	v, _ := res.Val.(T)
	if executed {
		return v, FetchStatusMiss, nil
	}
	return v, FetchStatusCoalesced, nil
}

type entryMeta[T any] struct {
	value      T
	freshUntil int64
	seq        uint64
}

func getMapEntryMeta[T, N any](
	mu *sync.Mutex,
	items map[string]*N,
	key string,
	clk clock.Clock,
	m Metrics,
	expOf func(*N) int64,
	valOf func(*N) T,
	metaOf func(*N) (int64, uint64),
	removeNode func(*N),
	onHit func(*N),
	onEvict func(string),
) (entryMeta[T], bool) {
	mu.Lock()
	node, exists := items[key]
	if !exists {
		mu.Unlock()
		m.Misses.Inc()
		return entryMeta[T]{}, false
	}

	if exp := expOf(node); exp > 0 && exp <= clk.Now().UnixNano() {
		removeNode(node)
		delete(items, key)
		mu.Unlock()
		m.Evictions.Inc()
		m.Misses.Inc()
		if onEvict != nil {
			onEvict(key)
		}
		return entryMeta[T]{}, false
	}

	if onHit != nil {
		onHit(node)
	}
	val := valOf(node)
	freshUntil, seq := metaOf(node)
	mu.Unlock()
	m.Hits.Inc()
	return entryMeta[T]{value: val, freshUntil: freshUntil, seq: seq}, true
}

func hasMapEntrySeq[N any](mu *sync.Mutex, items map[string]*N, key string, seq uint64, seqOf func(*N) uint64) bool {
	mu.Lock()
	node, exists := items[key]
	ok := exists && seqOf(node) == seq
	mu.Unlock()
	return ok
}

func getOrFetchMapBackend[T any](
	ctx context.Context,
	sf *singleflight.Group,
	guard flightGuard[T],
	key string,
	ttl time.Duration,
	tags []string,
	getFn func(string) (T, bool),
	setFn func(string, T, ...time.Duration),
	onStore func([]string),
	fetchFn func(context.Context) (T, error),
) (T, FetchStatus, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, "", err
	}
	var epochBefore uint64
	if guard != nil {
		epochBefore = guard.stripeEpoch(key)
	}
	if val, ok := getFn(key); ok {
		return val, FetchStatusHit, nil
	}
	return doSingleflight(ctx, sf, guard, epochBefore, key, tags, fetchFn, func(newValue T, storedTags []string) {
		setFn(key, newValue, ttl)
		if onStore != nil {
			onStore(storedTags)
		}
	})
}

func deleteMapPrefix[N any](
	mu *sync.Mutex,
	items map[string]*N,
	prefix string,
	removeNode func(*N),
) []string {
	mu.Lock()
	defer mu.Unlock()
	var deleted []string
	for k, node := range items {
		if strings.HasPrefix(k, prefix) {
			removeNode(node)
			delete(items, k)
			deleted = append(deleted, k)
		}
	}
	return deleted
}

func sweepMapExpired[N any](
	mu *sync.Mutex,
	items map[string]*N,
	expirationOf func(*N) int64,
	removeNode func(*N),
	afterSweep func(),
	evictions metrics.Counter,
	onEvict func(string),
	now int64,
) {
	mu.Lock()
	var evicted []string
	for k, node := range items {
		if exp := expirationOf(node); exp > 0 && exp <= now {
			removeNode(node)
			delete(items, k)
			evictions.Inc()
			evicted = append(evicted, k)
		}
	}
	if afterSweep != nil {
		afterSweep()
	}
	mu.Unlock()
	if onEvict != nil {
		for _, k := range evicted {
			onEvict(k)
		}
	}
}
