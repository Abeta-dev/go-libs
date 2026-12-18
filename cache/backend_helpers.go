// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/abeta-dev/go-libs/clock"
	"github.com/abeta-dev/go-libs/metrics"
	"golang.org/x/sync/singleflight"
)

func getMapEntry[T, N any](
	mu *sync.Mutex,
	items map[string]*N,
	key string,
	clk clock.Clock,
	m Metrics,
	expOf func(*N) int64,
	valOf func(*N) T,
	removeNode func(*N),
	onHit func(*N),
	onEvict func(string),
) (T, bool) {
	mu.Lock()
	node, exists := items[key]
	if !exists {
		mu.Unlock()
		m.Misses.Inc()
		var zero T
		return zero, false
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
		var zero T
		return zero, false
	}

	if onHit != nil {
		onHit(node)
	}
	val := valOf(node)
	mu.Unlock()
	m.Hits.Inc()
	return val, true
}

func getOrFetchMapBackend[T any](
	ctx context.Context,
	sf *singleflight.Group,
	key string,
	ttl time.Duration,
	getFn func(string) (T, bool),
	setFn func(string, T, ...time.Duration),
	onStore func(),
	fetchFn func(context.Context) (T, error),
) (T, FetchStatus, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, "", err
	}
	if val, ok := getFn(key); ok {
		return val, FetchStatusHit, nil
	}
	return doSingleflight(ctx, sf, key, fetchFn, func(newValue T) {
		setFn(key, newValue, ttl)
		if onStore != nil {
			onStore()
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
