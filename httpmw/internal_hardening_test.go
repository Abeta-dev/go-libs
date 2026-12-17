// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"runtime/metrics"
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

	// Direct Save on a brand-new key also respects capacity and default limit fallback.
	zeroStore := &MemoryIdempotencyStore{
		records: make(map[string]*IdempotencyRecord),
	}
	if err := zeroStore.Save(context.Background(), "fresh", IdempotencyResponse{StatusCode: 200}); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if len(zeroStore.records) != 1 {
		t.Fatalf("expected len 1, got %d", len(zeroStore.records))
	}
}
