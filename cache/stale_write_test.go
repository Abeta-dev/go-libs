// SPDX-License-Identifier: MIT

package cache_test

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/cache"
	"github.com/abeta-dev/go-libs/clock"
)

var allPolicies = []struct {
	name   string
	policy cache.EvictionPolicy
}{
	{"SampledLRU", cache.EvictionSampledLRU},
	{"LRU", cache.EvictionLRU},
	{"LFU", cache.EvictionLFU},
	{"FIFO", cache.EvictionFIFO},
}

// startSlowFetch begins a GetOrFetchWithTags whose fetch returns "old" only
// after release is closed, and waits until the fetch is running.
func startSlowFetch(t *testing.T, c *cache.TypedCache[string], key string, tags ...string) (release chan struct{}, done chan string) {
	t.Helper()
	if len(tags) == 0 {
		tags = []string{"tag"}
	}
	release, done, started := make(chan struct{}), make(chan string, 1), make(chan struct{})
	go func() {
		v, _, _ := c.GetOrFetchWithTags(context.Background(), key, time.Minute, tags, func(context.Context) (string, error) {
			close(started)
			<-release
			return "old", nil
		})
		done <- v
	}()
	<-started
	return release, done
}

// Regression: a fetch that started before a Set, SetWithTags, Delete,
// Set+Delete, DeletePrefix, or pure InvalidateTag (without prior cached key)
// must not overwrite or resurrect the newer state.
func TestTypedCache_InFlightFetchDoesNotOverwriteNewerState(t *testing.T) {
	mutations := map[string]func(c *cache.TypedCache[string]){
		"Set":           func(c *cache.TypedCache[string]) { c.Set("k", "new") },
		"SetWithTags":   func(c *cache.TypedCache[string]) { c.SetWithTags("k", "new", 0, "other") },
		"Delete":        func(c *cache.TypedCache[string]) { c.Delete("k") },
		"SetThenDelete": func(c *cache.TypedCache[string]) { c.Set("k", "tmp"); c.Delete("k") },
		"DeletePrefix":  func(c *cache.TypedCache[string]) { c.DeletePrefix("k") },
		"InvalidateTag": func(c *cache.TypedCache[string]) { c.InvalidateTag("tag") },
	}
	for _, p := range allPolicies {
		for name, mutate := range mutations {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](p.policy), cache.WithCapacity[string](16))
				defer c.Close()

				release, done := startSlowFetch(t, c, "k", "tag")
				mutate(c)
				want, wantOK := c.Get("k")
				close(release)
				if got := <-done; got != "old" {
					t.Fatalf("the fetching caller should still get its own result, got %q", got)
				}
				got, ok := c.Get("k")
				if ok != wantOK || got != want {
					t.Fatalf("stale fetch overwrote %s: got (%q,%v), want (%q,%v)", name, got, ok, want, wantOK)
				}
				// Stale fetch must also not leave orphan tags behind.
				if name == "InvalidateTag" || name == "Delete" || name == "SetThenDelete" || name == "DeletePrefix" {
					if removed := c.InvalidateTag("tag"); removed != 0 {
						t.Fatalf("stale fetch leaked tag index entry after %s: removed=%d", name, removed)
					}
				}
			})
		}
	}
}

// After Delete, DeletePrefix, or InvalidateTag, new callers must not join the
// stale in-flight fetch; they must run a fresh fetch and cache its result.
func TestTypedCache_InvalidationDetachesInFlightFetch(t *testing.T) {
	invalidations := map[string]func(c *cache.TypedCache[string]){
		"Delete":        func(c *cache.TypedCache[string]) { c.Delete("pfx:k") },
		"DeletePrefix":  func(c *cache.TypedCache[string]) { c.DeletePrefix("pfx:") },
		"InvalidateTag": func(c *cache.TypedCache[string]) { c.InvalidateTag("screen:people") },
	}
	for _, p := range allPolicies {
		for name, invalidate := range invalidations {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](p.policy), cache.WithCapacity[string](16))
				defer c.Close()

				release, done := startSlowFetch(t, c, "pfx:k", "screen:people")
				invalidate(c)
				type result struct {
					v      string
					status cache.FetchStatus
					err    error
				}
				resCh := make(chan result, 1)
				go func() {
					v, status, err := c.GetOrFetchWithTags(context.Background(), "pfx:k", time.Minute, []string{"screen:people"}, func(context.Context) (string, error) {
						return "fresh", nil
					})
					resCh <- result{v, status, err}
				}()
				var res result
				select {
				case res = <-resCh:
				case <-time.After(5 * time.Second):
					close(release)
					t.Fatalf("%s did not detach the stale in-flight fetch", name)
				}
				close(release)
				<-done
				if res.err != nil || res.v != "fresh" || res.status != cache.FetchStatusMiss {
					t.Fatalf("expected a fresh fetch after %s, got %q %s %v", name, res.v, res.status, res.err)
				}
				if got, ok := c.Get("pfx:k"); !ok || got != "fresh" {
					t.Fatalf("expected fresh value cached after %s, got (%q, %v)", name, got, ok)
				}
			})
		}
	}
}

// Writes, deletes, prefix invalidations, and tag invalidations for unrelated
// keys must NOT drop an in-flight fetch for a different key (zero stripe false
// collisions).
func TestTypedCache_UnrelatedWritesDoNotDropInFlightFetch(t *testing.T) {
	for _, p := range allPolicies {
		t.Run(p.name, func(t *testing.T) {
			c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](p.policy), cache.WithCapacity[string](512))
			defer c.Close()

			release, done := startSlowFetch(t, c, "target:1", "target-tag")

			// Touch 128 unrelated keys so every hash stripe is hit multiple times.
			for i := range 128 {
				k := "other:" + strconv.Itoa(i)
				c.SetWithTags(k, "x", time.Minute, "other-tag")
				c.Delete(k)
			}
			c.DeletePrefix("other:")
			c.InvalidateTag("other-tag")
			if c.InvalidateTags() != 0 {
				t.Fatal("empty InvalidateTags() must return 0")
			}

			close(release)
			if got := <-done; got != "old" {
				t.Fatalf("unexpected fetch result: %q", got)
			}
			if got, ok := c.Get("target:1"); !ok || got != "old" {
				t.Fatalf("unrelated mutations dropped in-flight fetch result: got (%q, %v)", got, ok)
			}
		})
	}
}

// InvalidateTag must also invalidate an untagged in-flight re-fetch of a key
// that still has tags in the index (e.g., expired SampledLRU entry) and cancel
// active SWR state safely when swrActive > 0.
func TestTypedCache_InvalidateTagWithExpiredTaggedKeyAndActiveSWR(t *testing.T) {
	fc := clock.NewFake()
	c := cache.NewTypedCache[string](
		cache.WithEvictionPolicy[string](cache.EvictionSampledLRU),
		cache.WithCapacity[string](16),
		cache.WithClock[string](fc),
	)
	defer c.Close()

	// Seed an SWR key and keep an active background SWR refresh running so swrActive > 0.
	_, _, _ = c.GetOrFetchSWR(context.Background(), "swr-other", time.Second, 10*time.Second, func(context.Context) (string, error) {
		return "swr-v1", nil
	})
	c.SetWithTags("exp-tagged", "v1", time.Second, "group-a")
	fc.Add(2 * time.Second)

	swrStarted, swrRelease := make(chan struct{}), make(chan struct{})
	_, st, _ := c.GetOrFetchSWR(context.Background(), "swr-other", time.Second, 10*time.Second, func(context.Context) (string, error) {
		close(swrStarted)
		<-swrRelease
		return "swr-v2", nil
	})
	if st != cache.FetchStatusStale {
		t.Fatalf("expected STALE, got %s", st)
	}
	<-swrStarted

	// Untagged GetOrFetch on expired tagged key (still present in tag index on SampledLRU).
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = c.GetOrFetch(context.Background(), "exp-tagged", time.Minute, func(context.Context) (string, error) {
			close(started)
			<-release
			return "stale-refetch", nil
		})
		close(done)
	}()
	<-started

	if removed := c.InvalidateTag("group-a"); removed != 1 {
		t.Fatalf("expected 1 removed for expired tagged entry, got %d", removed)
	}
	close(release)
	<-done
	if v, ok := c.Get("exp-tagged"); ok {
		t.Fatalf("stale untagged refetch resurrected invalidated tagged key: %q", v)
	}

	close(swrRelease)
}

// Regression: MemoryCache (TypedCache[any]) must not panic when fetchFn returns
// a nil value across GetOrFetch, GetOrFetchWithStatus (including coalesced),
// and GetOrFetchSWR.
func TestMemoryCache_NilFetchResult(t *testing.T) {
	for _, p := range allPolicies {
		t.Run(p.name, func(t *testing.T) {
			c := cache.NewMemoryCache(cache.WithEvictionPolicy[any](p.policy))
			defer c.Close()

			v, err := c.GetOrFetch(context.Background(), "k", time.Minute, func(context.Context) (any, error) {
				return nil, nil
			})
			if err != nil || v != nil {
				t.Fatalf("expected nil value, got %v %v", v, err)
			}

			// Coalesced nil result on GetOrFetchWithStatus.
			started, release := make(chan struct{}), make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				val, _, fErr := c.GetOrFetchWithStatus(context.Background(), "k-coal", time.Minute, func(context.Context) (any, error) {
					close(started)
					<-release
					return nil, nil
				})
				if fErr != nil || val != nil {
					t.Errorf("leader expected (nil, nil), got (%v, %v)", val, fErr)
				}
			}()
			<-started
			go func() {
				defer wg.Done()
				val, st, fErr := c.GetOrFetchWithStatus(context.Background(), "k-coal", time.Minute, func(context.Context) (any, error) {
					return "unused", nil
				})
				if fErr != nil || val != nil || st != cache.FetchStatusCoalesced {
					t.Errorf("follower expected (nil, COALESCED, nil), got (%v, %s, %v)", val, st, fErr)
				}
			}()
			time.Sleep(10 * time.Millisecond)
			close(release)
			wg.Wait()

			// SWR nil result.
			sv, sst, serr := c.GetOrFetchSWR(context.Background(), "k-swr", time.Minute, time.Minute, func(context.Context) (any, error) {
				return nil, nil
			})
			if serr != nil || sv != nil || sst != cache.FetchStatusMiss {
				t.Fatalf("SWR expected (nil, MISS, nil), got (%v, %s, %v)", sv, sst, serr)
			}
		})
	}
}

// Regression: panics (including panic(nil) -> *runtime.PanicNilError) inside a
// background SWR refresh must not crash the process even when a GetOrFetch
// caller coalesces onto the flight; coalesced callers receive an error, and
// flight tracking, semaphore slots, and WaitGroup cleanup always run so neither
// the key nor Close() wedges.
func TestTypedCache_SWRRefreshPanicWithCoalescedCaller(t *testing.T) {
	panicCases := []struct {
		name     string
		panicVal any
	}{
		{"string_panic", "refresh boom"},
		{"nil_panic", nil},
	}

	for _, p := range allPolicies {
		for _, pc := range panicCases {
			t.Run(p.name+"/"+pc.name, func(t *testing.T) {
				fc := clock.NewFake()
				c := cache.NewTypedCache[string](
					cache.WithEvictionPolicy[string](p.policy),
					cache.WithClock[string](fc),
					cache.WithCapacity[string](16),
					cache.WithMaxSWRConcurrency[string](1),
				)

				ctx := context.Background()
				if _, _, err := c.GetOrFetchSWR(ctx, "k", time.Second, time.Second, func(context.Context) (string, error) {
					return "v1", nil
				}); err != nil {
					t.Fatal(err)
				}
				fc.Add(1500 * time.Millisecond) // stale window

				started, release := make(chan struct{}), make(chan struct{})
				_, status, _ := c.GetOrFetchSWR(ctx, "k", time.Second, time.Second, func(context.Context) (string, error) {
					close(started)
					<-release
					panic(pc.panicVal)
				})
				if status != cache.FetchStatusStale {
					t.Fatalf("expected stale, got %s", status)
				}
				<-started
				fc.Add(time.Second) // entry fully expired; GetOrFetch now misses and coalesces

				var unusedCalled atomic.Bool
				errCh := make(chan error, 1)
				go func() {
					_, err := c.GetOrFetch(ctx, "k", time.Minute, func(context.Context) (string, error) {
						unusedCalled.Store(true)
						return "unused", nil
					})
					errCh <- err
				}()
				time.Sleep(25 * time.Millisecond) // let GetOrFetch join the in-flight refresh
				close(release)

				select {
				case err := <-errCh:
					if !unusedCalled.Load() && err == nil {
						t.Fatal("coalesced GetOrFetch must receive non-nil error from panicking SWR refresh")
					}
				case <-time.After(5 * time.Second):
					t.Fatal("GetOrFetch did not return")
				}

				// Verify key is not wedged AND concurrency semaphore slot (1) was released:
				// re-seed k, enter stale window, and confirm a fresh background SWR refresh completes.
				if _, _, err := c.GetOrFetchSWR(ctx, "k", time.Second, 5*time.Second, func(context.Context) (string, error) {
					return "v2", nil
				}); err != nil {
					t.Fatal(err)
				}
				fc.Add(1500 * time.Millisecond)
				// The panicking refresh hands its error to the coalesced caller before
				// its deferred cleanup frees the in-flight marker and semaphore slot, so
				// a stale read right now may legitimately skip the refresh. Keep asking
				// until one starts; only a slot that is never released fails the test.
				recoveredDone := make(chan struct{})
				var recoveredOnce sync.Once
				deadline := time.Now().Add(5 * time.Second)
				retryTimer := time.NewTimer(20 * time.Millisecond)
				defer retryTimer.Stop()
				for {
					_, st2, err2 := c.GetOrFetchSWR(ctx, "k", time.Second, 5*time.Second, func(context.Context) (string, error) {
						recoveredOnce.Do(func() { close(recoveredDone) })
						return "v3", nil
					})
					if err2 != nil {
						t.Fatalf("unexpected error after panic recovery: %v", err2)
					}
					if st2 == cache.FetchStatusHit {
						select {
						case <-recoveredDone:
							break
						default:
							t.Fatalf("expected STALE after panic recovery, got (%s, %v)", st2, err2)
						}
						break
					}
					if st2 != cache.FetchStatusStale {
						t.Fatalf("expected STALE after panic recovery, got (%s, %v)", st2, err2)
					}
					if !retryTimer.Stop() {
						select {
						case <-retryTimer.C:
						default:
						}
					}
					retryTimer.Reset(20 * time.Millisecond)
					select {
					case <-recoveredDone:
					case <-retryTimer.C:
						if time.Now().After(deadline) {
							t.Fatal("SWR key or concurrency semaphore wedged after background refresh panic")
						}
						continue
					}
					break
				}

				// Close must complete promptly (WaitGroup balanced).
				closeDone := make(chan struct{})
				go func() {
					c.Close()
					close(closeDone)
				}()
				select {
				case <-closeDone:
				case <-time.After(5 * time.Second):
					t.Fatal("Close() deadlocked after background SWR refresh panic")
				}
			})
		}
	}
}

// Deterministic verification across all four policies that an in-flight
// background SWR refresh cannot overwrite a newer Set, SetWithTags, Delete, or
// DeletePrefix mutation.
func TestTypedCache_SWRRefreshDoesNotOverwriteMutation_AllPolicies(t *testing.T) {
	mutations := map[string]func(c *cache.TypedCache[string]){
		"Set":          func(c *cache.TypedCache[string]) { c.Set("pfx:k", "newer", time.Minute) },
		"SetWithTags":  func(c *cache.TypedCache[string]) { c.SetWithTags("pfx:k", "newer", time.Minute, "tag") },
		"Delete":       func(c *cache.TypedCache[string]) { c.Delete("pfx:k") },
		"DeletePrefix": func(c *cache.TypedCache[string]) { c.DeletePrefix("pfx:") },
	}
	for _, p := range allPolicies {
		for name, mutate := range mutations {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				fc := clock.NewFake()
				c := cache.NewTypedCache[string](
					cache.WithEvictionPolicy[string](p.policy),
					cache.WithClock[string](fc),
					cache.WithCapacity[string](16),
				)
				_, _, err := c.GetOrFetchSWR(context.Background(), "pfx:k", time.Second, 20*time.Second, func(context.Context) (string, error) {
					return "v1", nil
				})
				if err != nil {
					t.Fatal(err)
				}
				fc.Add(2 * time.Second)

				started, release := make(chan struct{}), make(chan struct{})
				_, st, err := c.GetOrFetchSWR(context.Background(), "pfx:k", time.Second, 20*time.Second, func(context.Context) (string, error) {
					close(started)
					<-release
					return "stale-bg", nil
				})
				if err != nil || st != cache.FetchStatusStale {
					t.Fatalf("expected STALE, got (%s, %v)", st, err)
				}
				<-started

				mutate(c)
				want, wantOK := c.Get("pfx:k")
				close(release)
				c.Close()

				got, ok := c.Get("pfx:k")
				if ok != wantOK || got != want {
					t.Fatalf("%s/%s: SWR refresh overwrote newer state: got (%q, %v), want (%q, %v)", p.name, name, got, ok, want, wantOK)
				}
			})
		}
	}
}

// Stress test verifying SWR spawn/refresh cannot overwrite concurrent Set/Delete
// even across the swrActive 0 -> 1 transition and tag updates stay race-free.
func TestTypedCache_ConcurrentSWRAndMutations_NoStaleOverwriteOrRace(t *testing.T) {
	for _, p := range allPolicies {
		t.Run(p.name, func(t *testing.T) {
			fc := clock.NewFake()
			c := cache.NewTypedCache[string](
				cache.WithEvictionPolicy[string](p.policy),
				cache.WithClock[string](fc),
				cache.WithCapacity[string](64),
			)
			defer c.Close()

			for i := range 40 {
				k := "race:" + strconv.Itoa(i)
				_, _, _ = c.GetOrFetchSWR(context.Background(), k, time.Second, 10*time.Second, func(context.Context) (string, error) {
					return "seed", nil
				})
			}
			fc.Add(2 * time.Second) // all keys now stale

			var wg sync.WaitGroup
			for i := range 40 {
				k := "race:" + strconv.Itoa(i)
				wg.Add(2)
				go func() {
					defer wg.Done()
					_, _, _ = c.GetOrFetchSWR(context.Background(), k, time.Second, 10*time.Second, func(context.Context) (string, error) {
						return "bg-stale", nil
					})
				}()
				go func(idx int) {
					defer wg.Done()
					if idx%2 == 0 {
						c.SetWithTags(k, "authoritative", time.Minute, "tag-race")
					} else {
						c.Delete(k)
					}
				}(i)
			}
			wg.Wait()
			c.Close()

			// Concurrent SetWithTags / Set / Delete / InvalidateTag on fresh cache.
			c2 := cache.NewTypedCache[int](cache.WithEvictionPolicy[int](p.policy), cache.WithCapacity[int](32))
			defer c2.Close()
			for g := range 8 {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					for i := range 100 {
						key := "t:" + strconv.Itoa(i%10)
						tags := []string{"tag-" + strconv.Itoa(id%3)}
						switch i % 4 {
						case 0:
							c2.SetWithTags(key, i, time.Minute, tags...)
						case 1:
							c2.Set(key, i)
						case 2:
							c2.Delete(key)
						default:
							c2.InvalidateTag(tags[0])
						}
					}
				}(g)
			}
			wg.Wait()
		})
	}
}
