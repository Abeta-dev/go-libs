// SPDX-License-Identifier: MIT

package cache

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/clock"
)

func TestCache_InternalBranches(t *testing.T) {
	// 1. Zero-value ensureInit for EvictionLRU, EvictionLFU, EvictionFIFO + Close()
	for _, policy := range []EvictionPolicy{EvictionLRU, EvictionLFU, EvictionFIFO} {
		tc := &TypedCache[int]{policy: policy}
		tc.Set("a", 1)
		tc.Set("b", 2)
		tc.Set("c", 3)
		if tc.Len() != 3 {
			t.Fatalf("expected Len 3 for policy %v, got %d", policy, tc.Len())
		}
		tc.Delete("b") // deletes middle node (node.prev != nil && node.next != nil)
		tc.Delete("a")
		tc.Delete("c")
		tc.Close()
	}

	// 2. NewTypedCache with empty Metrics{} and nil clock option
	tcNil := NewTypedCache[int](
		WithEvictionPolicy[int](EvictionSampledLRU),
		WithMetrics[int](Metrics{}),
		func(c *TypedCache[int]) { c.clock = nil },
	)
	tcNil.Set("k", 1)
	tcNil.size.Store(-5)
	if tcNil.Len() != 0 {
		t.Fatalf("expected negative size to clamp to 0 in Len(), got %d", tcNil.Len())
	}

	// 3. findFallbackEvictionCandidate & findSampledEvictionCandidate branches
	now := time.Now().UnixNano()
	tcEvict := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](2))
	tcEvict.evictIfNeeded("noop") // capacity > 0, size == 0

	tcUnbounded := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](0))
	tcUnbounded.evictIfNeeded("noop") // capacity <= 0 early return

	// Empty data with artificially high size -> targetKey == nil break
	tcEvict.size.Store(5)
	tcEvict.evictIfNeeded("k")
	tcEvict.size.Store(0)

	// findFallbackEvictionCandidate:
	// - skips newKey
	// - handles non-Item[T] entry
	// - handles oldest CreatedAt Item[T]
	// - handles expired Item[T]
	tcEvict.data.Store("newKey", Item[int]{Value: 1, CreatedAt: now})
	tcEvict.data.Store("rawVal", "not-an-item")
	tcEvict.data.Store("older", Item[int]{Value: 2, CreatedAt: now - 1000})
	cand := tcEvict.findFallbackEvictionCandidate("newKey", now)
	if cand == nil {
		t.Fatal("expected non-nil fallback candidate")
	}

	tcEvict.data.Store("expired", Item[int]{Value: 3, Expiration: now - 10, CreatedAt: now})
	expCand := tcEvict.findFallbackEvictionCandidate("newKey", now)
	if expCand != "expired" {
		t.Fatalf("expected expired key candidate, got %v", expCand)
	}

	// findSampledEvictionCandidate:
	// - stride > 1 (size >= 32)
	// - fallback when offset skips only element
	tcStride := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](32))
	tcStride.size.Store(32)       // stride = 32 / 16 = 2
	tcStride.evictOffset.Store(0) // Add(1) % 2 == 1 -> offset = 1
	tcStride.data.Store("only-one", Item[int]{Value: 10, CreatedAt: now})
	if got := tcStride.findSampledEvictionCandidate("newKey", now); got != "only-one" {
		t.Fatalf("expected fallback to find only-one, got %v", got)
	}

	// findSampledEvictionCandidate with expired item and non-Item value
	tcSample := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](4))
	tcSample.size.Store(2)
	tcSample.data.Store("raw", "not-an-item")
	_ = tcSample.findSampledEvictionCandidate("newKey", now)

	tcSampleExp := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](4))
	tcSampleExp.size.Store(1)
	tcSampleExp.data.Store("expKey", Item[int]{Value: 1, Expiration: now - 5, CreatedAt: now})
	if got := tcSampleExp.findSampledEvictionCandidate("newKey", now); got != "expKey" {
		t.Fatalf("expected expKey from sampled candidate, got %v", got)
	}

	// 4. getOrFetchSampledLRU pre-cancelled ctx and post-swap over-capacity eviction
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tcEvict.GetOrFetch(ctxCancel, "k", time.Minute, func(ctx context.Context) (int, error) {
		return 1, nil
	}); err == nil {
		t.Fatal("expected error for cancelled context in getOrFetchSampledLRU")
	}

	tcCap1 := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](1))
	tcCap1.data.Store("existing2", Item[int]{Value: 1, Expiration: now - 100, CreatedAt: now - 200})
	tcCap1.data.Store("extra", Item[int]{Value: 99, CreatedAt: now - 100})
	tcCap1.size.Store(2) // existing2 exists (expired), so pre-swap evictIfNeeded is skipped and post-swap evictIfNeeded runs
	_, err := tcCap1.GetOrFetch(context.Background(), "existing2", time.Minute, func(ctx context.Context) (int, error) {
		return 2, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Deterministic Set post-swap over-capacity eviction branch (c.size.Load() > int64(c.capacity))
	tcCapSet := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU), WithCapacity[int](1))
	tcCapSet.data.Store("existingSet", Item[int]{Value: 1, CreatedAt: now - 200})
	tcCapSet.data.Store("extraSet", Item[int]{Value: 99, CreatedAt: now - 100})
	tcCapSet.size.Store(2)
	tcCapSet.Set("existingSet", 2)
	if tcCapSet.Len() != 1 {
		t.Fatalf("expected capacity 1 after Set post-swap eviction, got %d", tcCapSet.Len())
	}

	// 5. Direct backend constructors with <=0 capacity, nil clock, nil metrics, empty evictions, and GetOrFetch branches
	bFIFO := newFIFOBackend[int](0, Metrics{}, nil)
	bFIFO.evictOldest() // tail == nil
	bFIFO.Set("k1", 10, time.Minute)
	if v, err := bFIFO.GetOrFetch(context.Background(), "k1", time.Minute, func(ctx context.Context) (int, error) {
		return 99, nil
	}); err != nil || v != 10 {
		t.Fatalf("expected FIFO GetOrFetch cache hit 10, got %v, %v", v, err)
	}
	if _, err := bFIFO.GetOrFetch(ctxCancel, "k2", time.Minute, func(ctx context.Context) (int, error) {
		return 99, nil
	}); err == nil {
		t.Fatal("expected error on pre-cancelled ctx in FIFO GetOrFetch")
	}
	ctxFIFOCancel, cancelFIFO := context.WithCancel(context.Background())
	_, err = bFIFO.GetOrFetch(ctxFIFOCancel, "k-slow", time.Minute, func(ctx context.Context) (int, error) {
		cancelFIFO()
		time.Sleep(15 * time.Millisecond)
		return 1, nil
	})
	if err == nil {
		t.Fatal("expected context cancel error during FIFO GetOrFetch")
	}

	bLFU := newLFUBackend[int](0, Metrics{}, nil)
	bLFU.evictMinFreq() // empty bucket
	var emptyList lfuList[int]
	if emptyList.popTail() != nil {
		t.Fatal("expected nil from empty lfuList.popTail()")
	}
	bLFU.Set("k1", 10, time.Minute)
	if v, err := bLFU.GetOrFetch(context.Background(), "k1", time.Minute, func(ctx context.Context) (int, error) {
		return 99, nil
	}); err != nil || v != 10 {
		t.Fatalf("expected LFU GetOrFetch cache hit 10, got %v, %v", v, err)
	}
	if _, err := bLFU.GetOrFetch(ctxCancel, "k2", time.Minute, func(ctx context.Context) (int, error) {
		return 99, nil
	}); err == nil {
		t.Fatal("expected error on pre-cancelled ctx in LFU GetOrFetch")
	}
	ctxLFUCancel, cancelLFU := context.WithCancel(context.Background())
	_, err = bLFU.GetOrFetch(ctxLFUCancel, "k-slow", time.Minute, func(ctx context.Context) (int, error) {
		cancelLFU()
		time.Sleep(15 * time.Millisecond)
		return 1, nil
	})
	if err == nil {
		t.Fatal("expected context cancel error during LFU GetOrFetch")
	}

	bLRU := newLRUBackend[int](0, Metrics{}, nil)
	bLRU.evictOldest() // tail == nil
	bLRU.Set("k1", 10, time.Minute)
	if v, err := bLRU.GetOrFetch(context.Background(), "k1", time.Minute, func(ctx context.Context) (int, error) {
		return 99, nil
	}); err != nil || v != 10 {
		t.Fatalf("expected LRU GetOrFetch cache hit 10, got %v, %v", v, err)
	}
	if _, err := bLRU.GetOrFetch(ctxCancel, "k2", time.Minute, func(ctx context.Context) (int, error) {
		return 99, nil
	}); err == nil {
		t.Fatal("expected error on pre-cancelled ctx in LRU GetOrFetch")
	}
	ctxLRUCancel, cancelLRU := context.WithCancel(context.Background())
	_, err = bLRU.GetOrFetch(ctxLRUCancel, "k-slow", time.Minute, func(ctx context.Context) (int, error) {
		cancelLRU()
		time.Sleep(15 * time.Millisecond)
		return 1, nil
	})
	if err == nil {
		t.Fatal("expected context cancel error during LRU GetOrFetch")
	}
}

func TestLFU_FreqBucketsNoMemoryLeak(t *testing.T) {
	b := newLFUBackend[int](2, Metrics{}, nil)
	b.Set("hot", 1)
	for range 200 {
		_, _ = b.Get("hot")
	}
	if got := len(b.freqBuckets); got != 1 {
		t.Fatalf("expected exactly 1 active freqBucket after 200 hits, leaked %d buckets", got)
	}
	b.Delete("hot")
	if got := len(b.freqBuckets); got != 0 {
		t.Fatalf("expected 0 freqBuckets after Delete, got %d", got)
	}
}

func TestSampledLRU_ConcurrentEvictionExpiryAndTagInvalidationNoDeadlock(t *testing.T) {
	fc := clock.NewFake()
	c := NewTypedCache[int](WithEvictionPolicy[int](EvictionSampledLRU),
		WithCapacity[int](4),
		WithClock[int](fc),
	)

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 60 {
				k := "k-" + strconv.Itoa(id) + "-" + strconv.Itoa(i%12)
				tag := "tag-" + strconv.Itoa(i%3)
				switch i % 4 {
				case 0:
					c.SetWithTags(k, i, 10*time.Millisecond, tag)
				case 1:
					_, _, _ = c.GetOrFetchWithTags(context.Background(), k, 10*time.Millisecond, []string{tag}, func(context.Context) (int, error) {
						return i, nil
					})
				case 2:
					fc.Add(5 * time.Millisecond)
					_, _ = c.Get(k)
				default:
					_ = c.InvalidateTag(tag)
				}
			}
		}(g)
	}
	wg.Wait()
	c.sweepExpired(fc.Now().UnixNano())
}

func TestFlightGuard_PreDoChanSetAndMultiFlightRemoval(t *testing.T) {
	policies := []EvictionPolicy{EvictionSampledLRU, EvictionLRU, EvictionLFU, EvictionFIFO}
	for _, policy := range policies {
		fc := clock.NewFake()
		c := NewTypedCache[string](
			WithEvictionPolicy[string](policy),
			WithCapacity[string](8),
			WithClock[string](fc),
		)

		// 1. Pre-DoChan Set: epochBefore captured before Set("k", "v2") -> doSingleflight
		// returns cached "v2" as FetchStatusHit without running fetchFn or overwriting "v2".
		epochBefore := c.stripeEpoch("k")
		c.Set("k", "v2", time.Minute)
		fetchCalled := false
		val, st, err := doSingleflight(
			context.Background(),
			c.singleflightGroup(),
			c,
			epochBefore,
			"k",
			nil,
			func(context.Context) (string, error) {
				fetchCalled = true
				return "stale", nil
			},
			func(v string, _ []string) {
				c.setValueWithMeta("k", v, time.Minute, 0)
			},
		)
		if err != nil || val != "v2" || st != FetchStatusHit || fetchCalled {
			t.Fatalf("policy %v: expected pre-DoChan peek hit (v2, HIT, nil, called=false), got (%q, %q, %v, called=%v)", policy, val, st, err, fetchCalled)
		}

		// 2. Pre-DoChan Set + Delete (or expired entry): epoch changed, peekValid returns false,
		// fetchFn runs cleanly after the mutation.
		epochBefore2 := c.stripeEpoch("k2")
		c.Set("k2", "short", time.Second)
		fc.Add(2 * time.Second) // expired -> peekValid misses
		f, _, hit := c.beginFetch("k2", epochBefore2, nil)
		if hit || f == nil {
			t.Fatalf("policy %v: expected miss on expired entry in beginFetch", policy)
		}
		// Second simultaneous flight on same key exercises removeFlightLocked len > 1 branch.
		f2, _, hit2 := c.beginFetch("k2", c.stripeEpoch("k2"), nil)
		if hit2 || f2 == nil {
			t.Fatalf("policy %v: expected second flight registered", policy)
		}
		c.abortFetch("k2", f)
		c.abortFetch("k2", f2)
		c.Close()
	}
}
