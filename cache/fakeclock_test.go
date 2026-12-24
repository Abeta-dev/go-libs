// SPDX-License-Identifier: MIT
package cache_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/cache"
	"github.com/abeta-dev/go-libs/clock"
)

type atomicCounter struct {
	n atomic.Int64
}

func (c *atomicCounter) Inc()          { c.n.Add(1) }
func (c *atomicCounter) Add(v float64) { c.n.Add(int64(v)) }

func TestTypedCache_WithFakeClock_TTLExpiration_AllPolicies(t *testing.T) {
	policies := []struct {
		name   string
		policy cache.EvictionPolicy
	}{
		{"SampledLRU", cache.EvictionSampledLRU},
		{"LRU", cache.EvictionLRU},
		{"LFU", cache.EvictionLFU},
		{"FIFO", cache.EvictionFIFO},
	}

	for _, tc := range policies {
		t.Run(tc.name, func(t *testing.T) {
			fc := clock.NewFake()
			c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](cache.EvictionSampledLRU),
				cache.WithCapacity[string](10),
				cache.WithEvictionPolicy[string](tc.policy),
				cache.WithClock[string](fc),
			)
			defer c.Close()

			c.Set("k1", "v1", 10*time.Second)

			// Immediate get should succeed
			val, ok := c.Get("k1")
			if !ok || val != "v1" {
				t.Fatalf("expected k1 to be present, got %v (ok=%v)", val, ok)
			}

			// Advance by 9 seconds -> still present
			fc.Add(9 * time.Second)
			val, ok = c.Get("k1")
			if !ok || val != "v1" {
				t.Fatalf("expected k1 to still be present at 9s, got %v (ok=%v)", val, ok)
			}

			// Advance by 2 seconds (11s total > 10s TTL) -> expired
			fc.Add(2 * time.Second)
			_, ok = c.Get("k1")
			if ok {
				t.Fatal("expected k1 to be expired after 11s")
			}
		})
	}
}

func TestTypedCache_WithFakeClock_GetOrFetch_TTLExpiration(t *testing.T) {
	fc := clock.NewFake()
	c := cache.NewTypedCache[int](cache.WithEvictionPolicy[int](cache.EvictionSampledLRU),
		cache.WithCapacity[int](10),
		cache.WithClock[int](fc),
	)
	defer c.Close()

	fetches := 0
	fetchFn := func(ctx context.Context) (int, error) {
		fetches++
		return 42, nil
	}

	// First fetch
	val, err := c.GetOrFetch(context.Background(), "num", 5*time.Second, fetchFn)
	if err != nil || val != 42 || fetches != 1 {
		t.Fatalf("first fetch failed: val=%v, err=%v, fetches=%d", val, err, fetches)
	}

	// Advance 4s -> cached
	fc.Add(4 * time.Second)
	val, err = c.GetOrFetch(context.Background(), "num", 5*time.Second, fetchFn)
	if err != nil || val != 42 || fetches != 1 {
		t.Fatalf("second fetch should have hit cache: val=%v, err=%v, fetches=%d", val, err, fetches)
	}

	// Advance 2s (6s total > 5s TTL) -> expired, re-fetches
	fc.Add(2 * time.Second)
	val, err = c.GetOrFetch(context.Background(), "num", 5*time.Second, fetchFn)
	if err != nil || val != 42 || fetches != 2 {
		t.Fatalf("third fetch should have re-fetched: val=%v, err=%v, fetches=%d", val, err, fetches)
	}
}

func TestTypedCache_BackgroundEvictionSweeper_AllPolicies(t *testing.T) {
	policies := []struct {
		name   string
		policy cache.EvictionPolicy
	}{
		{"SampledLRU", cache.EvictionSampledLRU},
		{"LRU", cache.EvictionLRU},
		{"LFU", cache.EvictionLFU},
		{"FIFO", cache.EvictionFIFO},
	}

	for _, tc := range policies {
		t.Run(tc.name, func(t *testing.T) {
			fc := clock.NewFake()
			evictions := &atomicCounter{}
			c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](cache.EvictionSampledLRU),
				cache.WithCapacity[string](10),
				cache.WithEvictionPolicy[string](tc.policy),
				cache.WithClock[string](fc),
				cache.WithMetrics[string](cache.Metrics{Evictions: evictions}),
				cache.WithEvictionInterval[string](time.Second),
			)
			defer c.Close()

			// Wait until background ticker goroutine is registered on FakeClock.
			fc.BlockUntil(1)

			c.SetWithTags("exp-1", "v1", 2*time.Second, "tag-exp")
			c.SetWithTags("exp-2", "v2", 2*time.Second, "tag-exp")
			c.Set("keep", "forever")
			// Bump "keep" frequency in LFU so minFreq reconciliation scans higher buckets.
			_, _ = c.Get("keep")
			_, _ = c.Get("keep")

			// Advance past TTL and trigger sweeper tick without calling Get on expired keys.
			fc.Add(3 * time.Second)

			deadline := time.Now().Add(2 * time.Second)
			for c.Len() != 1 && time.Now().Before(deadline) {
				time.Sleep(2 * time.Millisecond)
			}
			if c.Len() != 1 {
				t.Fatalf("%s: expected background sweeper to evict 2 expired keys leaving Len()==1, got %d", tc.name, c.Len())
			}
			if evictions.n.Load() < 2 {
				t.Fatalf("%s: expected >=2 eviction metrics, got %d", tc.name, evictions.n.Load())
			}
			if v, ok := c.Get("keep"); !ok || v != "forever" {
				t.Fatalf("%s: expected non-expiring key to remain, got %q (ok=%v)", tc.name, v, ok)
			}

			// Also sweep remaining entries down to empty (covers LFU empty minFreq reset).
			c.Delete("keep")
			c.Set("exp-last", "v3", time.Second)
			fc.Add(2 * time.Second)
			deadline = time.Now().Add(2 * time.Second)
			for c.Len() != 0 && time.Now().Before(deadline) {
				time.Sleep(2 * time.Millisecond)
			}
			if c.Len() != 0 {
				t.Fatalf("%s: expected empty cache after final sweep, got %d", tc.name, c.Len())
			}

			// Trigger a no-op sweep where nothing expires (covers non-empty minFreq fast return).
			c.Set("stay", "alive", time.Hour)
			fc.Add(time.Second)
			time.Sleep(5 * time.Millisecond)
			if c.Len() != 1 {
				t.Fatalf("%s: expected stay entry untouched, got Len=%d", tc.name, c.Len())
			}
		})
	}
}

func TestLFU_StaleMinFreqAfterExpiryStillEnforcesCapacity(t *testing.T) {
	t.Parallel()

	fc := clock.NewFake()
	c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](cache.EvictionSampledLRU),
		cache.WithCapacity[string](2),
		cache.WithEvictionPolicy[string](cache.EvictionLFU),
		cache.WithClock[string](fc),
	)
	defer c.Close()

	c.Set("short", "v1", time.Second)
	c.Set("hot", "v2")
	for range 5 {
		_, _ = c.Get("hot")
	}

	// Expire "short" via Get -> removes freq=1 bucket while "hot" is at freq=6.
	fc.Add(2 * time.Second)
	if _, ok := c.Get("short"); ok {
		t.Fatal("expected short to be expired")
	}

	c.Set("warm", "v3")
	for range 3 {
		_, _ = c.Get("warm")
	}
	// Now capacity is full ({hot:6, warm:4}). Adding "new" must evict "warm" and preserve capacity 2.
	c.Set("new", "v4")
	if c.Len() != 2 {
		t.Fatalf("expected Len()==2 after LFU eviction, got %d", c.Len())
	}
	if _, ok := c.Get("warm"); ok {
		t.Fatal("expected warm (freq=4) to be evicted in favor of hot (freq=6)")
	}
	if v, ok := c.Get("hot"); !ok || v != "v2" {
		t.Fatalf("expected hot to remain, got %q (ok=%v)", v, ok)
	}
}
