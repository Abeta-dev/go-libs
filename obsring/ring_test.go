// SPDX-License-Identifier: MIT

package obsring

import (
	"slices"
	"sync"
	"testing"
)

func TestRingDefaultCapacityAndBounds(t *testing.T) {
	t.Parallel()

	for _, invalidCap := range []int{0, -1, -100} {
		r := NewRing[int](invalidCap)
		if r.Cap() != DefaultRingCapacity {
			t.Fatalf("NewRing(%d).Cap() = %d, want %d", invalidCap, r.Cap(), DefaultRingCapacity)
		}
		if r.Len() != 0 || r.Dropped() != 0 {
			t.Fatalf("expected empty ring, got len=%d dropped=%d", r.Len(), r.Dropped())
		}
		if snap := r.Snapshot(0); snap == nil || len(snap) != 0 {
			t.Fatalf("expected non-nil empty Snapshot, got %#v", snap)
		}
		if recent := r.Recent(0); recent == nil || len(recent) != 0 {
			t.Fatalf("expected non-nil empty Recent, got %#v", recent)
		}
	}
}

func TestRingPushSnapshotRecentAndWrap(t *testing.T) {
	t.Parallel()

	r := NewRing[int](4)
	r.Push(10)
	r.Push(20)
	r.Push(30)

	if r.Len() != 3 || r.Cap() != 4 || r.Dropped() != 0 {
		t.Fatalf("got len=%d cap=%d dropped=%d, want 3/4/0", r.Len(), r.Cap(), r.Dropped())
	}
	if got := r.Snapshot(0); !slices.Equal(got, []int{10, 20, 30}) {
		t.Fatalf("Snapshot(0) = %v, want [10 20 30]", got)
	}
	if got := r.Recent(0); !slices.Equal(got, []int{30, 20, 10}) {
		t.Fatalf("Recent(0) = %v, want [30 20 10]", got)
	}

	// Fill and wrap past capacity.
	r.Push(40)
	r.Push(50)
	r.Push(60)

	if r.Len() != 4 || r.Dropped() != 2 {
		t.Fatalf("after wrap: len=%d dropped=%d, want 4/2", r.Len(), r.Dropped())
	}
	if got := r.Snapshot(0); !slices.Equal(got, []int{30, 40, 50, 60}) {
		t.Fatalf("Snapshot(0) after wrap = %v, want [30 40 50 60]", got)
	}
	if got := r.Snapshot(2); !slices.Equal(got, []int{50, 60}) {
		t.Fatalf("Snapshot(2) after wrap = %v, want [50 60]", got)
	}
	if got := r.Snapshot(99); !slices.Equal(got, []int{30, 40, 50, 60}) {
		t.Fatalf("Snapshot(99) after wrap = %v, want [30 40 50 60]", got)
	}
	if got := r.Recent(0); !slices.Equal(got, []int{60, 50, 40, 30}) {
		t.Fatalf("Recent(0) after wrap = %v, want [60 50 40 30]", got)
	}
	if got := r.Recent(2); !slices.Equal(got, []int{60, 50}) {
		t.Fatalf("Recent(2) after wrap = %v, want [60 50]", got)
	}
	if got := r.Recent(-5); !slices.Equal(got, []int{60, 50, 40, 30}) {
		t.Fatalf("Recent(-5) after wrap = %v, want [60 50 40 30]", got)
	}

	// Verify caller mutation does not affect ring storage.
	snap := r.Snapshot(0)
	snap[0] = 999
	if got := r.Snapshot(0); got[0] != 30 {
		t.Fatalf("ring storage mutated via snapshot slice: got %v", got)
	}
}

func TestRingClearZerosSlotsForGC(t *testing.T) {
	t.Parallel()

	type payload struct{ ID string }
	r := NewRing[*payload](3)
	r.Push(&payload{ID: "a"})
	r.Push(&payload{ID: "b"})
	r.Push(&payload{ID: "c"})
	r.Push(&payload{ID: "d"})

	if r.Dropped() != 1 {
		t.Fatalf("Dropped() = %d, want 1", r.Dropped())
	}

	r.Clear()
	if r.Len() != 0 || r.Dropped() != 0 || r.Cap() != 3 {
		t.Fatalf("after Clear: len=%d dropped=%d cap=%d, want 0/0/3", r.Len(), r.Dropped(), r.Cap())
	}
	for i, item := range r.items {
		if item != nil {
			t.Fatalf("slot %d not zeroed on Clear: %v", i, item)
		}
	}

	r.Push(&payload{ID: "fresh"})
	if got := r.Recent(0); len(got) != 1 || got[0].ID != "fresh" {
		t.Fatalf("push after Clear failed: %#v", got)
	}
}

func TestRingNilAndZeroValueSafety(t *testing.T) {
	t.Parallel()

	var nilRing *Ring[string]
	nilRing.Push("ignored")
	nilRing.Clear()
	if nilRing.Len() != 0 || nilRing.Cap() != 0 || nilRing.Dropped() != 0 {
		t.Fatalf("nil ring returned non-zero metadata")
	}
	if len(nilRing.Snapshot(5)) != 0 || len(nilRing.Recent(5)) != 0 {
		t.Fatalf("nil ring returned non-empty slice")
	}

	var zeroRing Ring[string]
	zeroRing.Push("ignored")
	if zeroRing.Len() != 0 || zeroRing.Cap() != 0 || zeroRing.Dropped() != 0 {
		t.Fatalf("zero-value ring unexpectedly mutated")
	}
	if len(zeroRing.Snapshot(5)) != 0 || len(zeroRing.Recent(5)) != 0 {
		t.Fatalf("zero-value ring returned non-empty slice")
	}
}

func TestRingConcurrentStress(t *testing.T) {
	t.Parallel()

	r := NewRing[int](32)
	const writers = 8
	const readers = 4
	const iterations = 400

	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iterations {
				r.Push(id*iterations + i)
				if i%120 == 0 && id == 0 {
					r.Clear()
				}
			}
		}(w)
	}
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range iterations {
				_ = r.Snapshot(16)
				_ = r.Recent(16)
				_ = r.Len()
				_ = r.Cap()
				_ = r.Dropped()
			}
		}()
	}
	wg.Wait()

	if r.Len() > r.Cap() {
		t.Fatalf("Len (%d) exceeded Cap (%d)", r.Len(), r.Cap())
	}
}

func BenchmarkRingPush(b *testing.B) {
	r := NewRing[float64](256)
	b.ReportAllocs()
	for b.Loop() {
		r.Push(12.5)
	}
}
