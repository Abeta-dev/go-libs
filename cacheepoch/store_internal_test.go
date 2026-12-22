// SPDX-License-Identifier: MIT

package cacheepoch

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestMemoryStoreEpochOverflowFailsClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := NewMemoryStore(WithStoreMaxUsers(1))
	store.global = math.MaxUint64
	if _, err := store.BumpGlobal(ctx); !errors.Is(err, ErrEpochOverflow) {
		t.Fatalf("BumpGlobal at MaxUint64 err = %v, want ErrEpochOverflow", err)
	}

	if _, err := store.BumpUser(ctx, "u1"); err != nil {
		t.Fatalf("seed BumpUser(u1) err = %v", err)
	}
	store.users["u1"].Value.(*memoryUserEntry).epoch = math.MaxUint64
	if _, err := store.BumpUser(ctx, "u1"); !errors.Is(err, ErrEpochOverflow) {
		t.Fatalf("BumpUser existing at MaxUint64 err = %v, want ErrEpochOverflow", err)
	}

	// Evicting an entry at MaxUint64 raises evictedFloor to MaxUint64 and fails closed.
	if _, err := store.BumpUser(ctx, "u2"); !errors.Is(err, ErrEpochOverflow) {
		t.Fatalf("BumpUser after evicting MaxUint64 err = %v, want ErrEpochOverflow", err)
	}
}
