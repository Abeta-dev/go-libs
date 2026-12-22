// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"math"
	"time"

	"golang.org/x/sync/singleflight"
)

// GetOrFetchSWR implements stale-while-revalidate caching with singleflight
// stampede protection across all configured eviction policies.
//
// Entries are stored for freshTTL + staleTTL while recording their fresh
// deadline:
//   - Within freshTTL: returns (value, FetchStatusHit, nil) immediately.
//   - Past freshTTL and within staleTTL: returns the stale (value, FetchStatusStale, nil)
//     immediately and ensures at most one background singleflight refresh goroutine
//     is active for key. Call Close() to cancel and drain any in-flight refreshes.
//   - Missing or expired past freshTTL + staleTTL: blocks on singleflight fetchFn
//     and returns FetchStatusMiss or FetchStatusCoalesced.
func (c *TypedCache[T]) GetOrFetchSWR(
	ctx context.Context,
	key string,
	freshTTL, staleTTL time.Duration,
	fetchFn func(context.Context) (T, error),
) (T, FetchStatus, error) {
	c.ensureInit()
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, "", err
	}

	if val, ok := c.Get(key); ok {
		if freshUntil, hasFresh := c.getSWRFresh(key); hasFresh && c.clock.Now().UnixNano() >= freshUntil {
			c.spawnSWRRefresh(ctx, key, freshTTL, staleTTL, fetchFn)
			return val, FetchStatusStale, nil
		}
		return val, FetchStatusHit, nil
	}

	return doSingleflight(ctx, c.singleflightGroup(), key, fetchFn, func(newValue T) {
		c.storeSWRValue(key, newValue, freshTTL, staleTTL)
	})
}

func (c *TypedCache[T]) singleflightGroup() *singleflight.Group {
	switch c.policy {
	case EvictionLRU:
		return &c.lru.sf
	case EvictionLFU:
		return &c.lfu.sf
	case EvictionFIFO:
		return &c.fifo.sf
	default:
		return &c.sf
	}
}

func computeSWRDeadlines(now time.Time, freshTTL, staleTTL time.Duration) (totalTTL time.Duration, freshUntil int64) {
	if freshTTL <= 0 && staleTTL <= 0 {
		return 0, 0
	}
	if freshTTL > 0 && staleTTL <= 0 {
		return freshTTL, 0
	}
	if freshTTL <= 0 {
		return staleTTL, now.UnixNano()
	}
	if freshTTL > math.MaxInt64-staleTTL {
		totalTTL = math.MaxInt64
	} else {
		totalTTL = freshTTL + staleTTL
	}
	return totalTTL, now.Add(freshTTL).UnixNano()
}

func (c *TypedCache[T]) storeSWRValue(key string, newValue T, freshTTL, staleTTL time.Duration) {
	totalTTL, freshUntil := computeSWRDeadlines(c.clock.Now(), freshTTL, staleTTL)
	c.setSWRFresh(key, freshUntil)
	if totalTTL > 0 {
		c.setValue(key, newValue, totalTTL)
	} else {
		c.setValue(key, newValue)
	}
}

func (c *TypedCache[T]) getSWRFresh(key string) (int64, bool) {
	c.swrMu.Lock()
	freshUntil, ok := c.swrFresh[key]
	c.swrMu.Unlock()
	return freshUntil, ok
}

func (c *TypedCache[T]) setSWRFresh(key string, freshUntil int64) {
	c.swrMu.Lock()
	if freshUntil == 0 {
		delete(c.swrFresh, key)
	} else {
		if c.swrFresh == nil {
			c.swrFresh = make(map[string]int64)
		}
		c.swrFresh[key] = freshUntil
	}
	c.swrMu.Unlock()
}

func (c *TypedCache[T]) clearSWRFresh(key string) {
	c.swrMu.Lock()
	delete(c.swrFresh, key)
	if _, running := c.swrInFlight[key]; running {
		c.swrInFlight[key]++
	}
	c.swrMu.Unlock()
}

func (c *TypedCache[T]) isSWRFlightCurrent(key string, gen uint64) bool {
	c.swrMu.Lock()
	ok := !c.swrClosed && c.swrInFlight[key] == gen
	c.swrMu.Unlock()
	return ok
}

func (c *TypedCache[T]) finishSWRFlight(key string) {
	c.swrMu.Lock()
	delete(c.swrInFlight, key)
	c.swrMu.Unlock()
}

func (c *TypedCache[T]) spawnSWRRefresh(
	ctx context.Context,
	key string,
	freshTTL, staleTTL time.Duration,
	fetchFn func(context.Context) (T, error),
) {
	c.swrMu.Lock()
	if c.swrClosed {
		c.swrMu.Unlock()
		return
	}
	if c.swrInFlight == nil {
		c.swrInFlight = make(map[string]uint64)
	}
	if _, running := c.swrInFlight[key]; running {
		c.swrMu.Unlock()
		return
	}
	if c.swrCtx == nil {
		//nolint:gosec // G118: c.swrCancel is retained on TypedCache and invoked by Close()
		c.swrCtx, c.swrCancel = context.WithCancel(context.Background())
	}
	const initialGen uint64 = 1
	c.swrInFlight[key] = initialGen
	swrCtx := c.swrCtx
	c.swrWG.Add(1)
	c.swrMu.Unlock()

	go c.runSWRRefresh(ctx, swrCtx, key, initialGen, freshTTL, staleTTL, fetchFn)
}

func (c *TypedCache[T]) runSWRRefresh(
	callerCtx, swrCtx context.Context,
	key string,
	gen uint64,
	freshTTL, staleTTL time.Duration,
	fetchFn func(context.Context) (T, error),
) {
	defer c.swrWG.Done()
	defer c.finishSWRFlight(key)
	defer func() {
		_ = recover()
	}()

	refreshCtx, cancelRefresh := context.WithCancel(context.WithoutCancel(callerCtx))
	stopWatch := context.AfterFunc(swrCtx, cancelRefresh)
	defer func() {
		stopWatch()
		cancelRefresh()
	}()

	_, _, _ = c.singleflightGroup().Do(key, func() (any, error) {
		newValue, err := fetchFn(refreshCtx)
		if err != nil {
			return nil, err
		}
		if refreshCtx.Err() != nil {
			return nil, refreshCtx.Err()
		}
		if c.isSWRFlightCurrent(key, gen) {
			c.storeSWRValue(key, newValue, freshTTL, staleTTL)
		}
		return newValue, nil
	})
}

func (c *TypedCache[T]) closeSWR() {
	c.swrMu.Lock()
	c.swrClosed = true
	cancel := c.swrCancel
	c.swrMu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.swrWG.Wait()
}
