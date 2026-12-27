// SPDX-License-Identifier: MIT

package oauthstate_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/oauthstate"
)

func TestMemoryStateStore_FullStoreEvictsOldestByDefault(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := oauthstate.NewMemoryStateStore(oauthstate.WithMaxEntries(3))

	for _, st := range []string{"a", "b", "c"} {
		if err := store.Save(ctx, st, []byte(st), 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	// Re-saving "a" refreshes its position, so "b" is now the oldest.
	if err := store.Save(ctx, "a", []byte("a2"), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, "d", []byte("d"), 10*time.Minute); err != nil {
		t.Fatalf("full store must evict, not refuse: %v", err)
	}
	if _, err := store.Consume(ctx, "b"); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("oldest state should have been evicted, err = %v", err)
	}
	for st, want := range map[string]string{"a": "a2", "c": "c", "d": "d"} {
		got, err := store.Consume(ctx, st)
		if err != nil || string(got) != want {
			t.Fatalf("Consume(%q) = %q, %v; want %q", st, got, err, want)
		}
	}
	if store.Len() != 0 {
		t.Fatalf("Len = %d, want 0", store.Len())
	}
}

func TestMemoryStateStore_FloodDoesNotBlockNewLogins(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := oauthstate.NewMemoryStateStore(oauthstate.WithMaxEntries(100))
	for i := range 1000 { // attacker fills the store many times over
		if err := store.Save(ctx, fmt.Sprintf("junk-%d", i), nil, time.Hour); err != nil {
			t.Fatalf("flood Save %d: %v", i, err)
		}
	}
	if err := store.Save(ctx, "real-user", []byte("p"), 10*time.Minute); err != nil {
		t.Fatalf("real login blocked: %v", err)
	}
	if got, err := store.Consume(ctx, "real-user"); err != nil || string(got) != "p" {
		t.Fatalf("Consume(real-user) = %q, %v", got, err)
	}
	if store.Len() != 99 {
		t.Fatalf("Len = %d, want 99", store.Len())
	}
}

func TestMemoryStateStore_ExpiryPruneKeepsOrderConsistent(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	store := oauthstate.NewMemoryStateStore(
		oauthstate.WithMaxEntries(2),
		oauthstate.WithStoreClock(func() time.Time { return now }),
	)
	ctx := context.Background()
	_ = store.Save(ctx, "short", nil, time.Minute)
	_ = store.Save(ctx, "long", nil, time.Hour)

	now = now.Add(2 * time.Minute) // "short" expires and is pruned on the next Save
	if err := store.Save(ctx, "new", nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, "newer", nil, time.Hour); err != nil { // evicts "long", the oldest live entry
		t.Fatal(err)
	}
	if _, err := store.Consume(ctx, "long"); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("expected long evicted, err = %v", err)
	}
	for _, st := range []string{"new", "newer"} {
		if _, err := store.Consume(ctx, st); err != nil {
			t.Fatalf("Consume(%q): %v", st, err)
		}
	}
}
