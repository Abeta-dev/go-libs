// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime/metrics"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func TestInternalHardening_MetricsSampleAndMemoryIdempotencyBounds(t *testing.T) {
	t.Parallel()

	// Non-uint64 runtime metric sample returns 0 safely.
	samples := [1]metrics.Sample{{Name: "/nonexistent/metric"}}
	metrics.Read(samples[:])
	if got := sampleUint64(samples[0]); got != 0 {
		t.Fatalf("expected 0 for KindBad metric sample, got %d", got)
	}

	// Bounded MemoryIdempotencyStore evicts oldest entries when capacity is reached.
	store := &MemoryIdempotencyStore{
		records:    make(map[string]*IdempotencyRecord),
		maxEntries: 2,
	}
	_, _, _ = store.Lock(context.Background(), "k1")
	_, _, _ = store.Lock(context.Background(), "k2")
	_, _, _ = store.Lock(context.Background(), "k3") // evicts k1
	if len(store.records) != 2 {
		t.Fatalf("expected bounded len 2, got %d", len(store.records))
	}
	if _, ok := store.records["k1"]; ok {
		t.Fatal("expected oldest key k1 to be evicted")
	}

	// Direct Save on a completely zero-value MemoryIdempotencyStore lazy-initializes safely.
	zeroStore := &MemoryIdempotencyStore{}
	_ = zeroStore.Unlock(context.Background(), "missing")
	_ = zeroStore.Delete(context.Background(), "missing")
	if err := zeroStore.Save(context.Background(), "fresh", IdempotencyResponse{StatusCode: 200}); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if len(zeroStore.records) != 1 || zeroStore.order.Len() != 1 || len(zeroStore.elements) != 1 {
		t.Fatalf("expected len 1 across records/order/elements, got %d/%d/%d",
			len(zeroStore.records), zeroStore.order.Len(), len(zeroStore.elements))
	}

	// Active IN_PROGRESS lock is preferred to survive over COMPLETED entries at capacity.
	prefStore := &MemoryIdempotencyStore{maxEntries: 2}
	_, _, _ = prefStore.Lock(context.Background(), "active-lock")
	_, _, _ = prefStore.Lock(context.Background(), "completed-entry")
	_ = prefStore.Save(context.Background(), "completed-entry", IdempotencyResponse{StatusCode: 200})
	_, _, _ = prefStore.Lock(context.Background(), "new-entry") // must evict completed-entry, keeping active-lock
	if exists, rec, err := prefStore.Lock(context.Background(), "active-lock"); err != nil || !exists || rec.Status != IdempotencyStatusInProgress {
		t.Fatalf("active IN_PROGRESS lock was evicted ahead of completed entry: exists=%t rec=%+v err=%v", exists, rec, err)
	}
	if _, ok := prefStore.records["completed-entry"]; ok {
		t.Fatal("expected completed-entry to be evicted before active-lock")
	}

	// Ghost-key live-lock eviction regression PoC:
	// Lock+Unlock "victim", fill capacity, re-Lock "victim", insert next key -> "victim" MUST stay locked.
	ghostStore := &MemoryIdempotencyStore{maxEntries: 2}
	_, _, _ = ghostStore.Lock(context.Background(), "victim")
	_ = ghostStore.Unlock(context.Background(), "victim")
	_, _, _ = ghostStore.Lock(context.Background(), "k1")
	_ = ghostStore.Save(context.Background(), "k1", IdempotencyResponse{StatusCode: 200})
	_, _, _ = ghostStore.Lock(context.Background(), "victim") // active IN_PROGRESS lock
	_, _, _ = ghostStore.Lock(context.Background(), "k2")     // must evict "k1", NOT live "victim"

	exists, rec, err := ghostStore.Lock(context.Background(), "victim")
	if err != nil || !exists || rec == nil || rec.Status != IdempotencyStatusInProgress {
		t.Fatalf("live IN_PROGRESS lock for victim was evicted by ghost key: exists=%t rec=%+v err=%v", exists, rec, err)
	}
	if _, ok := ghostStore.records["k1"]; ok {
		t.Fatal("expected oldest key k1 to be evicted instead of victim")
	}
	_ = ghostStore.Delete(context.Background(), "victim")
	if ghostStore.order.Len() != len(ghostStore.records) || len(ghostStore.elements) != len(ghostStore.records) {
		t.Fatalf("order/elements drift after Delete: records=%d order=%d elements=%d",
			len(ghostStore.records), ghostStore.order.Len(), len(ghostStore.elements))
	}
}

func TestInternalHardening_RecordRouteDoubleCheckAt512thRoute(t *testing.T) {
	t.Parallel()

	// 1. Deterministic test of double-checked routeCounts.Load under routeMu at the 512th route boundary.
	entered := make(chan struct{})
	tracker := NewMetricsTracker(WithMetricsRouteResolver(func(r *http.Request) string {
		if r.URL.Path == "/route-512" {
			close(entered)
		}
		return r.URL.Path
	}))
	for i := range maxTrackedRoutes - 1 {
		tracker.recordRoute(httptest.NewRequest(http.MethodGet, "/r/"+strconv.Itoa(i), nil))
	}

	// Hold routeMu while a goroutine misses the lock-free Load and blocks on routeMu.Lock().
	tracker.routeMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		tracker.recordRoute(httptest.NewRequest(http.MethodGet, "/route-512", nil))
	}()
	<-entered
	// Register /route-512 as the 512th tracked route before releasing routeMu.
	c512 := &atomic.Uint64{}
	c512.Store(1)
	tracker.routeCounts.Store("/route-512", c512)
	tracker.routeKeysCount.Store(maxTrackedRoutes)
	tracker.routeMu.Unlock()
	<-done

	snap := tracker.Snapshot()
	if snap.RouteCounts["/route-512"] != 2 {
		t.Fatalf("expected /route-512 count 2, got %d (overflow=%d)", snap.RouteCounts["/route-512"], snap.RouteCounts[overflowRouteLabel])
	}
	if snap.RouteCounts[overflowRouteLabel] != 0 {
		t.Fatalf("512th route was miscounted into __overflow__: %d", snap.RouteCounts[overflowRouteLabel])
	}

	// 2. Concurrent burst on the 512th route must never spill into __overflow__.
	burstTracker := NewMetricsTracker(WithMetricsRouteResolver(func(r *http.Request) string {
		return r.URL.Path
	}))
	for i := range maxTrackedRoutes - 1 {
		burstTracker.recordRoute(httptest.NewRequest(http.MethodGet, "/b/"+strconv.Itoa(i), nil))
	}
	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			burstTracker.recordRoute(httptest.NewRequest(http.MethodGet, "/route-512", nil))
		}()
	}
	close(start)
	wg.Wait()

	burstSnap := burstTracker.Snapshot()
	if burstSnap.RouteCounts["/route-512"] != workers || burstSnap.RouteCounts[overflowRouteLabel] != 0 {
		t.Fatalf("concurrent 512th route race failed: route512=%d overflow=%d",
			burstSnap.RouteCounts["/route-512"], burstSnap.RouteCounts[overflowRouteLabel])
	}
}

func TestIdempotencyStoreAdapter_Delete(t *testing.T) {
	mem := NewMemoryIdempotencyStore()
	a := idempotencyStoreAdapter{mem}
	ctx := context.Background()
	if _, _, err := a.Lock(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if exists, _, _ := mem.Lock(ctx, "k"); exists {
		t.Fatal("expected key to be deleted")
	}
}
