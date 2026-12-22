// SPDX-License-Identifier: MIT

package cache_test

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/cache"
	"github.com/abeta-dev/go-libs/clock"
)

type swrCtxKey struct{}

func TestTypedCache_GetOrFetchSWR_LifecycleAllPolicies(t *testing.T) {
	policies := []struct {
		name   string
		policy cache.EvictionPolicy
	}{
		{"SampledLRU", cache.EvictionSampledLRU},
		{"LRU", cache.EvictionLRU},
		{"LFU", cache.EvictionLFU},
		{"FIFO", cache.EvictionFIFO},
	}

	if cache.FetchStatusStale.String() != "STALE" {
		t.Fatalf("unexpected FetchStatusStale string: %q", cache.FetchStatusStale.String())
	}

	for _, tc := range policies {
		t.Run(tc.name, func(t *testing.T) {
			fc := clock.NewFake()
			c := cache.NewTypedCache[string](
				cache.WithCapacity[string](16),
				cache.WithEvictionPolicy[string](tc.policy),
				cache.WithClock[string](fc),
			)
			defer c.Close()

			const (
				key      = "profile:42"
				freshTTL = 10 * time.Second
				staleTTL = 20 * time.Second
			)

			// 1. Cold miss -> blocks on singleflight and caches with freshTTL+staleTTL
			val, st, err := c.GetOrFetchSWR(context.Background(), key, freshTTL, staleTTL, func(context.Context) (string, error) {
				return "v1", nil
			})
			if err != nil || val != "v1" || st != cache.FetchStatusMiss {
				t.Fatalf("cold miss got (%q, %q, %v), want (v1, MISS, nil)", val, st, err)
			}

			// 2. Within freshTTL -> FetchStatusHit without calling fetchFn
			fc.Add(5 * time.Second)
			val, st, err = c.GetOrFetchSWR(context.Background(), key, freshTTL, staleTTL, func(context.Context) (string, error) {
				t.Fatal("fetchFn must not run during fresh window")
				return "", nil
			})
			if err != nil || val != "v1" || st != cache.FetchStatusHit {
				t.Fatalf("fresh hit got (%q, %q, %v), want (v1, HIT, nil)", val, st, err)
			}

			// 3. Past freshTTL but within staleTTL -> returns stale immediately & spawns 1 background refresh
			fc.Add(6 * time.Second) // t = +11s (past 10s fresh, within 30s total)
			started := make(chan struct{})
			release := make(chan struct{})
			done := make(chan struct{})
			var bgCalls atomic.Int32
			var observedCtxVal atomic.Value

			callerCtx, cancelCaller := context.WithCancel(context.WithValue(context.Background(), swrCtxKey{}, "trace-123"))
			val, st, err = c.GetOrFetchSWR(callerCtx, key, freshTTL, staleTTL, func(bgCtx context.Context) (string, error) {
				bgCalls.Add(1)
				observedCtxVal.Store(bgCtx.Value(swrCtxKey{}))
				close(started)
				<-release
				defer close(done)
				return "v2", nil
			})
			// Cancel caller context immediately after stale return; background refresh must continue.
			cancelCaller()
			if err != nil || val != "v1" || st != cache.FetchStatusStale {
				t.Fatalf("stale hit got (%q, %q, %v), want (v1, STALE, nil)", val, st, err)
			}

			<-started

			// Concurrent callers during in-flight background refresh must receive stale without spawning extra goroutines.
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					v, s, e := c.GetOrFetchSWR(context.Background(), key, freshTTL, staleTTL, func(context.Context) (string, error) {
						bgCalls.Add(1)
						return "duplicate", nil
					})
					if e != nil || v != "v1" || s != cache.FetchStatusStale {
						t.Errorf("concurrent stale got (%q, %q, %v)", v, s, e)
					}
				}()
			}
			wg.Wait()
			if bgCalls.Load() != 1 {
				t.Fatalf("expected exactly 1 background refresh, got %d", bgCalls.Load())
			}

			close(release)
			<-done
			// Wait for storeSWRValue after fetchFn returns by polling briefly on fresh status.
			deadline := time.Now().Add(2 * time.Second)
			for {
				v, s, e := c.GetOrFetchSWR(context.Background(), key, freshTTL, staleTTL, func(context.Context) (string, error) {
					return "unexpected", nil
				})
				if e == nil && v == "v2" && s == cache.FetchStatusHit {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("cache did not update to fresh v2: last=(%q, %q, %v)", v, s, e)
				}
				time.Sleep(time.Millisecond)
			}
			if got := observedCtxVal.Load(); got != "trace-123" {
				t.Fatalf("background refresh lost caller context value: got %v", got)
			}

			// 4. Fully expired past freshTTL+staleTTL -> blocks on singleflight fetchFn
			fc.Add(freshTTL + staleTTL + time.Second)
			val, st, err = c.GetOrFetchSWR(context.Background(), key, freshTTL, staleTTL, func(context.Context) (string, error) {
				return "v3", nil
			})
			if err != nil || val != "v3" || st != cache.FetchStatusMiss {
				t.Fatalf("expired miss got (%q, %q, %v), want (v3, MISS, nil)", val, st, err)
			}
		})
	}
}

func TestTypedCache_GetOrFetchSWR_EdgeTTLsAndErrors(t *testing.T) {
	fc := clock.NewFake()
	c := cache.NewTypedCache[string](cache.WithClock[string](fc))
	defer c.Close()

	// Pre-canceled context returns error immediately.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, st, err := c.GetOrFetchSWR(canceledCtx, "k", time.Second, time.Second, func(context.Context) (string, error) {
		t.Fatal("fetchFn must not run on canceled ctx")
		return "", nil
	}); !errors.Is(err, context.Canceled) || st != "" {
		t.Fatalf("expected context.Canceled, got (%q, %v)", st, err)
	}

	// Both TTLs <= 0 -> never expires, always fresh HIT.
	v, st, err := c.GetOrFetchSWR(context.Background(), "eternal", 0, 0, func(context.Context) (string, error) {
		return "forever", nil
	})
	if err != nil || v != "forever" || st != cache.FetchStatusMiss {
		t.Fatalf("eternal miss got (%q, %q, %v)", v, st, err)
	}
	fc.Add(24 * time.Hour)
	v, st, err = c.GetOrFetchSWR(context.Background(), "eternal", 0, 0, func(context.Context) (string, error) {
		t.Fatal("eternal key must stay fresh")
		return "", nil
	})
	if err != nil || v != "forever" || st != cache.FetchStatusHit {
		t.Fatalf("eternal hit got (%q, %q, %v)", v, st, err)
	}

	// freshTTL > 0 && staleTTL <= 0 -> no stale window, standard TTL expiry.
	v, st, err = c.GetOrFetchSWR(context.Background(), "no-stale", 5*time.Second, 0, func(context.Context) (string, error) {
		return "fresh-only", nil
	})
	if err != nil || v != "fresh-only" || st != cache.FetchStatusMiss {
		t.Fatalf("no-stale miss got (%q, %q, %v)", v, st, err)
	}
	fc.Add(6 * time.Second)
	v, st, err = c.GetOrFetchSWR(context.Background(), "no-stale", 5*time.Second, 0, func(context.Context) (string, error) {
		return "refetched", nil
	})
	if err != nil || v != "refetched" || st != cache.FetchStatusMiss {
		t.Fatalf("no-stale expired got (%q, %q, %v)", v, st, err)
	}

	// freshTTL <= 0 && staleTTL > 0 -> immediately stale on next read within staleTTL.
	_, _, err = c.GetOrFetchSWR(context.Background(), "instant-stale", 0, 10*time.Second, func(context.Context) (string, error) {
		return "s1", nil
	})
	if err != nil {
		t.Fatalf("instant-stale initial err: %v", err)
	}
	refreshed := make(chan struct{})
	v, st, err = c.GetOrFetchSWR(context.Background(), "instant-stale", 0, 10*time.Second, func(context.Context) (string, error) {
		defer close(refreshed)
		return "s2", nil
	})
	if err != nil || v != "s1" || st != cache.FetchStatusStale {
		t.Fatalf("instant-stale got (%q, %q, %v)", v, st, err)
	}
	<-refreshed

	// Overflow guard when freshTTL + staleTTL exceeds math.MaxInt64.
	v, st, err = c.GetOrFetchSWR(context.Background(), "overflow", math.MaxInt64, time.Hour, func(context.Context) (string, error) {
		return "clamped", nil
	})
	if err != nil || v != "clamped" || st != cache.FetchStatusMiss {
		t.Fatalf("overflow clamp got (%q, %q, %v)", v, st, err)
	}

	// Background refresh error preserves existing stale entry and clears in-flight state.
	_, _, _ = c.GetOrFetchSWR(context.Background(), "err-bg", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		return "good-stale", nil
	})
	fc.Add(6 * time.Second)
	errDone := make(chan struct{})
	v, st, err = c.GetOrFetchSWR(context.Background(), "err-bg", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		defer close(errDone)
		return "", errors.New("upstream unavailable")
	})
	if err != nil || v != "good-stale" || st != cache.FetchStatusStale {
		t.Fatalf("stale on bg err got (%q, %q, %v)", v, st, err)
	}
	<-errDone

	// Explicit Set clears prior SWR fresh deadline so value is treated as fresh.
	c.Set("err-bg", "manual-fresh", time.Minute)
	v, st, err = c.GetOrFetchSWR(context.Background(), "err-bg", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		t.Fatal("manual Set must clear stale SWR metadata")
		return "", nil
	})
	if err != nil || v != "manual-fresh" || st != cache.FetchStatusHit {
		t.Fatalf("post-Set got (%q, %q, %v)", v, st, err)
	}
}

func TestTypedCache_GetOrFetchSWR_CloseCancelsAndWaits(t *testing.T) {
	fc := clock.NewFake()
	c := cache.NewTypedCache[string](cache.WithClock[string](fc))

	_, _, err := c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		return "v1", nil
	})
	if err != nil {
		t.Fatalf("seed err: %v", err)
	}
	fc.Add(6 * time.Second)

	started := make(chan struct{})
	var exited atomic.Bool
	v, st, err := c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(bgCtx context.Context) (string, error) {
		close(started)
		<-bgCtx.Done()
		exited.Store(true)
		return "should-not-store", nil
	})
	if err != nil || v != "v1" || st != cache.FetchStatusStale {
		t.Fatalf("stale got (%q, %q, %v)", v, st, err)
	}
	<-started

	// Close must cancel bgCtx and block until background refresh exits.
	c.Close()
	if !exited.Load() {
		t.Fatal("Close() returned before background SWR refresh exited")
	}

	// Stale read after Close() must still serve cached value without spawning goroutines.
	var spawnedAfterClose atomic.Bool
	v, st, err = c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		spawnedAfterClose.Store(true)
		return "v2", nil
	})
	if err != nil || v != "v1" || st != cache.FetchStatusStale {
		t.Fatalf("post-close stale got (%q, %q, %v)", v, st, err)
	}
	if spawnedAfterClose.Load() {
		t.Fatal("must not spawn background refresh after Close()")
	}
}

func TestTypedCache_GetOrFetchSWR_DeleteDuringRefreshDoesNotResurrect(t *testing.T) {
	fc := clock.NewFake()
	c := cache.NewTypedCache[string](cache.WithClock[string](fc))

	_, _, _ = c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		return "v1", nil
	})
	fc.Add(6 * time.Second)

	started := make(chan struct{})
	release := make(chan struct{})
	_, st, err := c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		close(started)
		<-release
		return "zombie", nil
	})
	if err != nil || st != cache.FetchStatusStale {
		t.Fatalf("expected STALE, got (%q, %v)", st, err)
	}
	<-started

	// Invalidate key while background refresh is in flight.
	c.Delete("k")
	close(release)
	c.Close()

	if val, ok := c.Get("k"); ok {
		t.Fatalf("deleted key was resurrected with %q", val)
	}
}

func TestTypedCache_GetOrFetchSWR_BackgroundPanicIsolated(t *testing.T) {
	fc := clock.NewFake()
	c := cache.NewTypedCache[string](cache.WithClock[string](fc))

	_, _, _ = c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		return "v1", nil
	})
	fc.Add(6 * time.Second)

	panicked := make(chan struct{})
	v, st, err := c.GetOrFetchSWR(context.Background(), "k", 5*time.Second, 20*time.Second, func(context.Context) (string, error) {
		close(panicked)
		panic("boom")
	})
	if err != nil || v != "v1" || st != cache.FetchStatusStale {
		t.Fatalf("stale got (%q, %q, %v)", v, st, err)
	}
	<-panicked
	// Close waits for goroutine exit and confirms panic was recovered cleanly.
	c.Close()
}

func TestTypedCache_GetOrFetchSWR_ZeroValue(t *testing.T) {
	var c cache.TypedCache[string]
	defer c.Close()

	v, st, err := c.GetOrFetchSWR(context.Background(), "k", time.Minute, time.Minute, func(context.Context) (string, error) {
		return "ok", nil
	})
	if err != nil || v != "ok" || st != cache.FetchStatusMiss {
		t.Fatalf("zero-value SWR got (%q, %q, %v)", v, st, err)
	}
}

func TestTypedCache_GetOrFetchSWR_ConcurrentMissCoalescing(t *testing.T) {
	c := cache.NewTypedCache[string]()
	defer c.Close()

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	var misses atomic.Int32
	var coalesced atomic.Int32
	var wg sync.WaitGroup

	recordStatus := func(st cache.FetchStatus) {
		switch st {
		case cache.FetchStatusMiss:
			misses.Add(1)
		case cache.FetchStatusCoalesced:
			coalesced.Add(1)
		}
	}

	// Leader
	wg.Add(1)
	go func() {
		defer wg.Done()
		v, st, err := c.GetOrFetchSWR(context.Background(), "hot", time.Minute, time.Minute, func(context.Context) (string, error) {
			calls.Add(1)
			close(entered)
			<-release
			return "shared-value", nil
		})
		if err != nil || v != "shared-value" {
			t.Errorf("leader got (%q, %v)", v, err)
			return
		}
		recordStatus(st)
	}()

	<-entered
	for range 7 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, st, err := c.GetOrFetchSWR(context.Background(), "hot", time.Minute, time.Minute, func(context.Context) (string, error) {
				calls.Add(1)
				return "unexpected", nil
			})
			if err != nil || v != "shared-value" {
				t.Errorf("follower got (%q, %v)", v, err)
				return
			}
			recordStatus(st)
		}()
	}

	// Give followers a moment to join singleflight before releasing leader.
	time.Sleep(10 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls.Load() != 1 || misses.Load() != 1 || coalesced.Load() != 7 {
		t.Fatalf("expected calls=1 misses=1 coalesced=7, got calls=%d misses=%d coalesced=%d",
			calls.Load(), misses.Load(), coalesced.Load())
	}
}
