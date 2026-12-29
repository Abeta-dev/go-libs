// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/idempotency"
)

// fakeClock is a goroutine-safe settable clock.
type fakeClock struct{ ns atomic.Int64 }

func newFakeClock() *fakeClock {
	c := &fakeClock{}
	c.ns.Store(time.Unix(1_700_000_000, 0).UnixNano())
	return c
}

func (c *fakeClock) now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *fakeClock) advance(d time.Duration) { c.ns.Add(int64(d)) }

func TestMemoryIdempotencyStore_LockExpires(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s := NewMemoryIdempotencyStore(WithMemoryIdempotencyLockTTL(time.Second))
	s.now = clock.now
	ctx := context.Background()

	if exists, _, _ := s.Lock(ctx, "k"); exists {
		t.Fatal("first lock should claim the key")
	}
	clock.advance(time.Second)
	if exists, rec, _ := s.Lock(ctx, "k"); !exists || rec.Status != IdempotencyStatusInProgress {
		t.Fatal("second lock inside the TTL should see the in-progress record")
	}
	clock.advance(time.Nanosecond)
	if exists, _, _ := s.Lock(ctx, "k"); exists {
		t.Fatal("an expired lock should be reclaimable")
	}
}

func TestMemoryIdempotencyStore_ResponseExpires(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s := NewMemoryIdempotencyStore(WithMemoryIdempotencyResponseTTL(time.Minute))
	s.now = clock.now
	ctx := context.Background()

	_, _, _ = s.Lock(ctx, "k")
	if err := s.Save(ctx, "k", IdempotencyResponse{StatusCode: 201, Headers: map[string][]string{"X": {"1"}}, Body: []byte("ok")}); err != nil {
		t.Fatal(err)
	}
	clock.advance(time.Minute)
	exists, rec, _ := s.Lock(ctx, "k")
	if !exists || rec.Status != IdempotencyStatusCompleted || rec.Response.StatusCode != 201 || string(rec.Response.Body) != "ok" {
		t.Fatalf("response should replay inside the TTL, got %v %+v", exists, rec)
	}
	rec.Response.Body[0] = 'X' // the replayed copy must not alias the stored one
	if _, again, _ := s.Lock(ctx, "k"); string(again.Response.Body) != "ok" {
		t.Fatal("stored response was mutated through a replayed copy")
	}
	clock.advance(time.Nanosecond)
	if exists, _, _ := s.Lock(ctx, "k"); exists {
		t.Fatal("an expired response should not replay")
	}
	if got := s.memoryStore().Len(); got != 1 {
		t.Fatalf("expired entry should be reclaimed in place, got %d records", got)
	}
}

func TestMemoryIdempotencyStore_TTLOptions(t *testing.T) {
	t.Parallel()
	s := NewMemoryIdempotencyStore(
		WithMemoryIdempotencyLockTTL(-time.Second),
		WithMemoryIdempotencyResponseTTL(-time.Second),
		nil,
	)
	if s.lockTTL != idempotency.DefaultLockTTL || s.responseTTL != idempotency.DefaultResponseTTL {
		t.Fatalf("negative TTLs should be ignored, got lock=%v response=%v", s.lockTTL, s.responseTTL)
	}

	clock := newFakeClock()
	zero := NewMemoryIdempotencyStore(WithMemoryIdempotencyLockTTL(0), WithMemoryIdempotencyResponseTTL(0))
	zero.now = clock.now
	ctx := context.Background()
	_, _, _ = zero.Lock(ctx, "lock")
	_, _, _ = zero.Lock(ctx, "done")
	_ = zero.Save(ctx, "done", IdempotencyResponse{StatusCode: 200})
	clock.advance(1000 * time.Hour)
	if exists, _, _ := zero.Lock(ctx, "lock"); !exists {
		t.Fatal("zero lock TTL should keep the lock")
	}
	if exists, _, _ := zero.Lock(ctx, "done"); !exists {
		t.Fatal("zero response TTL should keep the response")
	}
}

func TestMemoryIdempotencyStore_ZeroValueUsesDefaults(t *testing.T) {
	t.Parallel()
	var zero MemoryIdempotencyStore
	clock := newFakeClock()
	zero.now = clock.now
	ctx := context.Background()
	if exists, _, err := zero.Lock(ctx, "k"); exists || err != nil {
		t.Fatalf("zero value lock: exists=%v err=%v", exists, err)
	}
	if zero.lockTTL != idempotency.DefaultLockTTL || zero.responseTTL != idempotency.DefaultResponseTTL {
		t.Fatalf("zero value TTLs: lock=%v response=%v", zero.lockTTL, zero.responseTTL)
	}
	clock.advance(idempotency.DefaultLockTTL + time.Nanosecond)
	if exists, _, _ := zero.Lock(ctx, "k"); exists {
		t.Fatal("zero value store should expire a stale lock")
	}
}

// TestMemoryIdempotencyStore_EvictsExpiredLocksBeforeLiveResponses is the
// review's P1: at capacity, an expired lock goes before a live 24h response.
func TestMemoryIdempotencyStore_EvictsExpiredLocksBeforeLiveResponses(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s := NewMemoryIdempotencyStore()
	s.maxEntries = 2
	s.now = clock.now
	ctx := context.Background()

	_, _, _ = s.Lock(ctx, "crashed")
	_, _, _ = s.Lock(ctx, "paid")
	_ = s.Save(ctx, "paid", IdempotencyResponse{StatusCode: 201})
	clock.advance(idempotency.DefaultLockTTL + time.Second)
	if _, _, err := s.Lock(ctx, "next"); err != nil {
		t.Fatal(err)
	}
	if exists, rec, _ := s.Lock(ctx, "paid"); !exists || rec.Status != IdempotencyStatusCompleted {
		t.Fatal("the live completed response was evicted while an expired lock was kept")
	}
}

// TestMemoryIdempotencyStore_SaveRefreshesEvictionOrder checks that saving an
// existing key makes it the newest completed record.
func TestMemoryIdempotencyStore_SaveRefreshesEvictionOrder(t *testing.T) {
	t.Parallel()
	s := NewMemoryIdempotencyStore()
	s.maxEntries = 2
	ctx := context.Background()

	_ = s.Save(ctx, "a", IdempotencyResponse{StatusCode: 200})
	_ = s.Save(ctx, "b", IdempotencyResponse{StatusCode: 200})
	_ = s.Save(ctx, "a", IdempotencyResponse{StatusCode: 202})
	_, _, _ = s.Lock(ctx, "c") // evicts the oldest completed record: b
	if exists, rec, _ := s.Lock(ctx, "a"); !exists || rec.Response.StatusCode != 202 {
		t.Fatal("re-saved key a should have been kept")
	}
	if exists, rec, _ := s.Lock(ctx, "b"); exists && rec.Status == IdempotencyStatusCompleted {
		t.Fatal("b should have been evicted as the oldest completed record")
	}
}

func TestMemoryIdempotencyStore_RejectsEmptyKeysAndCancelledContexts(t *testing.T) {
	t.Parallel()
	s := NewMemoryIdempotencyStore()
	ctx := context.Background()
	if _, _, err := s.Lock(ctx, ""); err == nil {
		t.Error("Lock accepted an empty key")
	}
	if err := s.Save(ctx, "", IdempotencyResponse{}); err == nil {
		t.Error("Save accepted an empty key")
	}
	if err := s.Unlock(ctx, ""); err == nil {
		t.Error("Unlock accepted an empty key")
	}
	if err := s.Delete(ctx, ""); err == nil {
		t.Error("Delete accepted an empty key")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.Lock(cancelled, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("Lock with a cancelled context: %v", err)
	}
}

// TestMemoryIdempotencyStore_ConcurrentLockTTL runs under -race: exactly one
// caller wins each key per lock window, and again once the lock expires.
func TestMemoryIdempotencyStore_ConcurrentLockTTL(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s := NewMemoryIdempotencyStore(WithMemoryIdempotencyLockTTL(time.Second))
	s.now = clock.now
	ctx := context.Background()

	race := func() int64 {
		var winners atomic.Int64
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				if exists, _, err := s.Lock(ctx, "k"); err == nil && !exists {
					winners.Add(1)
				}
				_, _, _ = s.Lock(ctx, "other")
			})
		}
		wg.Wait()
		return winners.Load()
	}
	if got := race(); got != 1 {
		t.Fatalf("%d callers won the first lock window, want 1", got)
	}
	clock.advance(2 * time.Second)
	if got := race(); got != 1 {
		t.Fatalf("%d callers won after expiry, want 1", got)
	}
}
