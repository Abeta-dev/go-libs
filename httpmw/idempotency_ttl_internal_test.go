// SPDX-License-Identifier: MIT

package httpmw

import (
	"context"
	"testing"
	"time"
)

func TestMemoryIdempotencyStore_LockExpires(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	s := NewMemoryIdempotencyStore(WithMemoryIdempotencyLockTTL(time.Second))
	s.now = func() time.Time { return now }
	ctx := context.Background()

	if exists, _, _ := s.Lock(ctx, "k"); exists {
		t.Fatal("first lock should claim the key")
	}
	if exists, rec, _ := s.Lock(ctx, "k"); !exists || rec.Status != IdempotencyStatusInProgress {
		t.Fatal("second lock inside the TTL should see the in-progress record")
	}
	now = now.Add(time.Second)
	if exists, _, _ := s.Lock(ctx, "k"); exists {
		t.Fatal("an expired lock should be reclaimable")
	}
}

func TestMemoryIdempotencyStore_ResponseExpires(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	s := NewMemoryIdempotencyStore(WithMemoryIdempotencyResponseTTL(time.Minute))
	s.now = func() time.Time { return now }
	ctx := context.Background()

	_, _, _ = s.Lock(ctx, "k")
	if err := s.Save(ctx, "k", IdempotencyResponse{StatusCode: 201}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(59 * time.Second)
	if exists, rec, _ := s.Lock(ctx, "k"); !exists || rec.Response.StatusCode != 201 {
		t.Fatal("response should replay inside the TTL")
	}
	now = now.Add(time.Second)
	if exists, _, _ := s.Lock(ctx, "k"); exists {
		t.Fatal("an expired response should not replay")
	}
	if len(s.expires) != 1 || len(s.records) != 1 {
		t.Fatalf("expired entry not cleaned up: records=%d expires=%d", len(s.records), len(s.expires))
	}
}

func TestMemoryIdempotencyStore_ZeroTTLKeepsEntriesAndNegativeIsIgnored(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	s := NewMemoryIdempotencyStore(
		WithMemoryIdempotencyLockTTL(0),
		WithMemoryIdempotencyResponseTTL(-time.Second),
		nil,
	)
	if s.responseTTL != 24*time.Hour {
		t.Fatalf("negative response TTL should be ignored, got %v", s.responseTTL)
	}
	s.now = func() time.Time { return now }
	ctx := context.Background()
	_, _, _ = s.Lock(ctx, "k")
	now = now.Add(1000 * time.Hour)
	if exists, _, _ := s.Lock(ctx, "k"); !exists {
		t.Fatal("zero lock TTL should keep the lock")
	}
}

func TestMemoryIdempotencyStore_DefaultTTLsAndZeroValue(t *testing.T) {
	s := NewMemoryIdempotencyStore()
	if s.lockTTL != 30*time.Second || s.responseTTL != 24*time.Hour {
		t.Fatalf("defaults: lock=%v response=%v", s.lockTTL, s.responseTTL)
	}
	var zero MemoryIdempotencyStore
	ctx := context.Background()
	if exists, _, err := zero.Lock(ctx, "k"); exists || err != nil {
		t.Fatalf("zero value lock: exists=%v err=%v", exists, err)
	}
	if exists, _, _ := zero.Lock(ctx, "k"); !exists {
		t.Fatal("zero value store should keep the lock")
	}
	if !zero.nowLocked().After(time.Unix(0, 0)) {
		t.Fatal("zero value store should use the wall clock")
	}
}
