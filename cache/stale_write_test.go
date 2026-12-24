// SPDX-License-Identifier: MIT

package cache_test

import (
	"context"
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

// startSlowFetch begins a GetOrFetch whose fetch returns "old" only after
// release is closed, and waits until the fetch is running.
func startSlowFetch(t *testing.T, c *cache.TypedCache[string], key string) (release chan struct{}, done chan string) {
	t.Helper()
	release, done, started := make(chan struct{}), make(chan string, 1), make(chan struct{})
	go func() {
		v, _, _ := c.GetOrFetchWithTags(context.Background(), key, time.Minute, []string{"tag"}, func(context.Context) (string, error) {
			close(started)
			<-release
			return "old", nil
		})
		done <- v
	}()
	<-started
	return release, done
}

// Regression for review finding 3: a fetch that started before a Set, Delete,
// DeletePrefix or InvalidateTag must not overwrite the newer state.
func TestTypedCache_InFlightFetchDoesNotOverwriteNewerState(t *testing.T) {
	mutations := map[string]func(c *cache.TypedCache[string]){
		"Set":           func(c *cache.TypedCache[string]) { c.Set("k", "new") },
		"SetWithTags":   func(c *cache.TypedCache[string]) { c.SetWithTags("k", "new", 0) },
		"Delete":        func(c *cache.TypedCache[string]) { c.Delete("k") },
		"DeletePrefix":  func(c *cache.TypedCache[string]) { c.DeletePrefix("k") },
		"InvalidateTag": func(c *cache.TypedCache[string]) { c.Set("k", "x"); c.InvalidateTag("tag") },
	}
	for _, p := range allPolicies {
		for name, mutate := range mutations {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](p.policy), cache.WithCapacity[string](16))
				defer c.Close()

				release, done := startSlowFetch(t, c, "k")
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
			})
		}
	}
}

// After an invalidation, new callers must not join the stale in-flight fetch.
func TestTypedCache_InvalidationDetachesInFlightFetch(t *testing.T) {
	for _, p := range allPolicies {
		t.Run(p.name, func(t *testing.T) {
			c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](p.policy), cache.WithCapacity[string](16))
			defer c.Close()

			release, done := startSlowFetch(t, c, "k")
			c.Delete("k")
			type result struct {
				v      string
				status cache.FetchStatus
				err    error
			}
			resCh := make(chan result, 1)
			go func() {
				v, status, err := c.GetOrFetchWithStatus(context.Background(), "k", time.Minute, func(context.Context) (string, error) {
					return "fresh", nil
				})
				resCh <- result{v, status, err}
			}()
			var res result
			select {
			case res = <-resCh:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("new caller joined the stale in-flight fetch")
			}
			close(release)
			<-done
			if res.err != nil || res.v != "fresh" || res.status != cache.FetchStatusMiss {
				t.Fatalf("expected a fresh fetch, got %q %s %v", res.v, res.status, res.err)
			}
			if got, _ := c.Get("k"); got != "fresh" {
				t.Fatalf("expected fresh value cached, got %q", got)
			}
		})
	}
}

// Regression for review finding 5: MemoryCache (TypedCache[any]) must not panic
// when fetchFn returns a nil value.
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
		})
	}
}

// Regression for review finding 4: a panic in a background SWR refresh that a
// blocking GetOrFetch caller has coalesced onto must not crash the process;
// the coalesced caller gets an error instead.
func TestTypedCache_SWRRefreshPanicWithCoalescedCaller(t *testing.T) {
	for _, p := range allPolicies {
		t.Run(p.name, func(t *testing.T) {
			fc := clock.NewFake()
			c := cache.NewTypedCache[string](cache.WithEvictionPolicy[string](p.policy), cache.WithClock[string](fc), cache.WithCapacity[string](16))
			defer c.Close()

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
				panic("refresh boom")
			})
			if status != cache.FetchStatusStale {
				t.Fatalf("expected stale, got %s", status)
			}
			<-started
			fc.Add(time.Second) // entry fully expired; GetOrFetch now misses

			errCh := make(chan error, 1)
			go func() {
				_, err := c.GetOrFetch(ctx, "k", time.Minute, func(context.Context) (string, error) {
					return "unused", nil
				})
				errCh <- err
			}()
			time.Sleep(20 * time.Millisecond) // let GetOrFetch join the in-flight refresh
			close(release)

			select {
			case <-errCh:
				// Either it coalesced onto the panicking refresh (error) or it
				// ran its own fetch after the refresh ended (nil); neither crashes.
			case <-time.After(5 * time.Second):
				t.Fatal("GetOrFetch did not return")
			}
		})
	}
}
