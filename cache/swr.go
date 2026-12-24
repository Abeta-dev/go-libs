// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

var errSWRRefreshPanic = errors.New("cache: stale-while-revalidate refresh panicked")

const (
	defaultMaxSWRConcurrency = 64
	defaultSWRRefreshTimeout = 30 * time.Second
)

type swrFlight struct {
	canceled bool
	cancel   context.CancelFunc
}

// GetOrFetchSWR implements stale-while-revalidate caching with singleflight
// stampede protection across all configured eviction policies.
//
// Entries are stored for freshTTL + staleTTL while recording their fresh
// deadline atomically on the entry:
//   - Within freshTTL: returns (value, FetchStatusHit, nil) immediately.
//   - Past freshTTL and within staleTTL: returns the stale (value, FetchStatusStale, nil)
//     immediately and ensures at most one bounded, panic-isolated background
//     singleflight refresh goroutine is active for key (capped by WithMaxSWRConcurrency
//     and bounded by WithSWRRefreshTimeout). Call Close() to cancel and drain any
//     in-flight refreshes.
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

	if meta, ok := c.getEntryMeta(key); ok {
		if meta.freshUntil > 0 && c.clock.Now().UnixNano() >= meta.freshUntil {
			c.spawnSWRRefresh(ctx, key, meta.seq, freshTTL, staleTTL, fetchFn)
			return meta.value, FetchStatusStale, nil
		}
		return meta.value, FetchStatusHit, nil
	}

	return doSingleflight(ctx, c.singleflightGroup(), c, key, fetchFn, func(newValue T) {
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

func (c *TypedCache[T]) hasEntrySeq(key string, seq uint64) bool {
	switch c.policy {
	case EvictionLRU:
		return c.lru.hasSeq(key, seq)
	case EvictionLFU:
		return c.lfu.hasSeq(key, seq)
	case EvictionFIFO:
		return c.fifo.hasSeq(key, seq)
	default:
		v, ok := c.data.Load(key)
		return ok && v.(Item[T]).seq == seq
	}
}

func computeSWRDeadlines(nowNano int64, freshTTL, staleTTL time.Duration) (totalTTL time.Duration, freshUntil int64) {
	if freshTTL <= 0 && staleTTL <= 0 {
		return 0, 0
	}
	if freshTTL > 0 && staleTTL <= 0 {
		return freshTTL, 0
	}
	if freshTTL <= 0 {
		return staleTTL, nowNano
	}
	if freshTTL > math.MaxInt64-staleTTL {
		totalTTL = math.MaxInt64
	} else {
		totalTTL = freshTTL + staleTTL
	}
	return totalTTL, addDeadlineUnixNano(nowNano, freshTTL)
}

func (c *TypedCache[T]) storeSWRValue(key string, newValue T, freshTTL, staleTTL time.Duration) {
	totalTTL, freshUntil := computeSWRDeadlines(c.clock.Now().UnixNano(), freshTTL, staleTTL)
	c.setValueWithMeta(key, newValue, totalTTL, freshUntil)
}

func (c *TypedCache[T]) setAndCancelSWR(key string, value T, ttl time.Duration) {
	set := func() { c.setValueWithMeta(key, value, ttl, 0) }
	if c.swrActive.Load() > 0 {
		c.swrMu.Lock()
		c.cancelSWRFlightLocked(key)
		c.invalidateKey(key, set)
		c.swrMu.Unlock()
		return
	}
	c.invalidateKey(key, set)
}

func (c *TypedCache[T]) cancelSWRFlightLocked(key string) {
	if flight, running := c.swrInFlight[key]; running {
		flight.canceled = true
		flight.cancel()
		delete(c.swrInFlight, key)
		c.singleflightGroup().Forget(key)
	}
}

func (c *TypedCache[T]) cancelSWRPrefixLocked(prefix string) {
	for k, flight := range c.swrInFlight {
		if strings.HasPrefix(k, prefix) {
			flight.canceled = true
			flight.cancel()
			delete(c.swrInFlight, k)
			c.singleflightGroup().Forget(k)
		}
	}
}

func (c *TypedCache[T]) effectiveSWRMaxConc() int {
	if c.swrMaxConc > 0 {
		return c.swrMaxConc
	}
	return defaultMaxSWRConcurrency
}

func (c *TypedCache[T]) effectiveSWRRefreshTimeout() time.Duration {
	if c.swrRefreshTimeout > 0 {
		return c.swrRefreshTimeout
	}
	return defaultSWRRefreshTimeout
}

func (c *TypedCache[T]) initSWRStateLocked() {
	if c.swrInFlight == nil {
		c.swrInFlight = make(map[string]*swrFlight)
	}
	if c.swrSem == nil {
		c.swrSem = make(chan struct{}, c.effectiveSWRMaxConc())
	}
	if c.swrCtx == nil {
		//nolint:gosec // G118: c.swrCancel is retained on TypedCache and invoked by Close()
		c.swrCtx, c.swrCancel = context.WithCancel(context.Background())
	}
}

func (c *TypedCache[T]) spawnSWRRefresh(
	ctx context.Context,
	key string,
	seq uint64,
	freshTTL, staleTTL time.Duration,
	fetchFn func(context.Context) (T, error),
) {
	if fetchFn == nil {
		return
	}
	c.swrMu.Lock()
	if c.swrClosed {
		c.swrMu.Unlock()
		return
	}
	if _, running := c.swrInFlight[key]; running {
		c.swrMu.Unlock()
		return
	}
	if !c.hasEntrySeq(key, seq) {
		c.swrMu.Unlock()
		return
	}
	c.initSWRStateLocked()
	select {
	case c.swrSem <- struct{}{}:
	default:
		c.swrMu.Unlock()
		return
	}
	baseCtx := context.WithoutCancel(ctx)
	//nolint:gosec // G118: cancelRefresh is invoked by runSWRRefresh defer and on invalidation/Close()
	refreshCtx, cancelRefresh := context.WithTimeout(baseCtx, c.effectiveSWRRefreshTimeout())
	stopWatch := context.AfterFunc(c.swrCtx, cancelRefresh)
	flight := &swrFlight{cancel: cancelRefresh}
	c.swrInFlight[key] = flight
	c.swrActive.Add(1)
	c.swrWG.Add(1)
	c.swrMu.Unlock()

	go c.runSWRRefresh(refreshCtx, cancelRefresh, stopWatch, key, flight, freshTTL, staleTTL, fetchFn)
}

func (c *TypedCache[T]) runSWRRefresh(
	refreshCtx context.Context,
	cancelRefresh context.CancelFunc,
	stopWatch func() bool,
	key string,
	flight *swrFlight,
	freshTTL, staleTTL time.Duration,
	fetchFn func(context.Context) (T, error),
) {
	defer func() {
		c.swrMu.Lock()
		if c.swrInFlight[key] == flight {
			delete(c.swrInFlight, key)
		}
		c.swrMu.Unlock()
		c.swrActive.Add(-1)
		<-c.swrSem
		c.swrWG.Done()
	}()
	defer func() {
		stopWatch()
		cancelRefresh()
	}()
	defer func() {
		_ = recover()
	}()

	_, _, _ = c.singleflightGroup().Do(key, func() (val any, err error) {
		// Recover inside the flight: a GetOrFetch caller coalesced onto this
		// refresh via DoChan would otherwise make singleflight re-panic in a
		// new goroutine and crash the process.
		defer func() {
			if r := recover(); r != nil {
				val, err = nil, errSWRRefreshPanic
			}
		}()
		newValue, err := fetchFn(refreshCtx)
		if err != nil {
			return nil, err
		}
		c.storeSWRIfCurrent(refreshCtx, key, flight, newValue, freshTTL, staleTTL)
		return newValue, nil
	})
}

func (c *TypedCache[T]) storeSWRIfCurrent(refreshCtx context.Context, key string, flight *swrFlight, newValue T, freshTTL, staleTTL time.Duration) {
	c.swrMu.Lock()
	defer c.swrMu.Unlock()
	if c.swrClosed || flight.canceled || refreshCtx.Err() != nil {
		return
	}
	c.storeSWRValue(key, newValue, freshTTL, staleTTL)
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
