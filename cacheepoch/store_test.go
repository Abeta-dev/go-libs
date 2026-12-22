// SPDX-License-Identifier: MIT

package cacheepoch_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/abeta-dev/go-libs/cacheepoch"
)

func TestMemoryStoreLifecycle(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := cacheepoch.NewMemoryStore()

	g, u, err := store.ReadEpochs(ctx, "user-1")
	if err != nil || g != 0 || u != 0 {
		t.Fatalf("initial ReadEpochs = (%d, %d, %v), want (0, 0, nil)", g, u, err)
	}

	nextG, err := store.BumpGlobal(ctx)
	if err != nil || nextG != 1 {
		t.Fatalf("BumpGlobal = (%d, %v), want (1, nil)", nextG, err)
	}

	nextU, err := store.BumpUser(ctx, "  user-1  ")
	if err != nil || nextU != 1 {
		t.Fatalf("BumpUser = (%d, %v), want (1, nil)", nextU, err)
	}
	nextU, err = store.BumpUser(ctx, "user-1")
	if err != nil || nextU != 2 {
		t.Fatalf("second BumpUser = (%d, %v), want (2, nil)", nextU, err)
	}

	g, u, err = store.ReadEpochs(ctx, "user-1")
	if err != nil || g != 1 || u != 2 {
		t.Fatalf("ReadEpochs(user-1) = (%d, %d, %v), want (1, 2, nil)", g, u, err)
	}

	// Anonymous read ignores per-user map and returns u=0.
	g, u, err = store.ReadEpochs(ctx, "   ")
	if err != nil || g != 1 || u != 0 {
		t.Fatalf("ReadEpochs(blank) = (%d, %d, %v), want (1, 0, nil)", g, u, err)
	}

	// Zero-value MemoryStore initializes its map lazily and accepts nil context.
	var zero cacheepoch.MemoryStore
	//nolint:staticcheck // SA1012: intentionally verifying nil-context normalization.
	if next, err := zero.BumpUser(nil, "u2"); err != nil || next != 1 {
		t.Fatalf("zero-value BumpUser(nil, u2) = (%d, %v), want (1, nil)", next, err)
	}
	//nolint:staticcheck // SA1012: intentionally verifying nil-context normalization.
	if g, u, err := zero.ReadEpochs(nil, "u2"); err != nil || g != 0 || u != 1 {
		t.Fatalf("zero-value ReadEpochs(nil, u2) = (%d, %d, %v), want (0, 1, nil)", g, u, err)
	}
}

func TestMemoryStoreErrors(t *testing.T) {
	t.Parallel()

	var nilStore *cacheepoch.MemoryStore
	ctx := context.Background()

	if _, _, err := nilStore.ReadEpochs(ctx, "u1"); !errors.Is(err, cacheepoch.ErrNilStore) {
		t.Fatalf("nil ReadEpochs err = %v, want ErrNilStore", err)
	}
	if _, err := nilStore.BumpGlobal(ctx); !errors.Is(err, cacheepoch.ErrNilStore) {
		t.Fatalf("nil BumpGlobal err = %v, want ErrNilStore", err)
	}
	if _, err := nilStore.BumpUser(ctx, "u1"); !errors.Is(err, cacheepoch.ErrNilStore) {
		t.Fatalf("nil BumpUser err = %v, want ErrNilStore", err)
	}

	store := cacheepoch.NewMemoryStore()
	if _, err := store.BumpUser(ctx, ""); !errors.Is(err, cacheepoch.ErrEmptyUserID) {
		t.Fatalf("empty userID BumpUser err = %v, want ErrEmptyUserID", err)
	}
	if _, err := store.BumpUser(ctx, " \t "); !errors.Is(err, cacheepoch.ErrEmptyUserID) {
		t.Fatalf("blank userID BumpUser err = %v, want ErrEmptyUserID", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.ReadEpochs(canceled, "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ReadEpochs err = %v, want context.Canceled", err)
	}
	if _, err := store.BumpGlobal(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled BumpGlobal err = %v, want context.Canceled", err)
	}
	if _, err := store.BumpUser(canceled, "u1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled BumpUser err = %v, want context.Canceled", err)
	}
}

func TestMemoryStoreConcurrentRace(t *testing.T) {
	t.Parallel()

	store := cacheepoch.NewMemoryStore()
	ctx := context.Background()
	const workers = 16
	const iters = 50

	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			uid := fmt.Sprintf("user-%d", id%4)
			for range iters {
				if _, err := store.BumpGlobal(ctx); err != nil {
					t.Errorf("BumpGlobal error: %v", err)
				}
				if _, err := store.BumpUser(ctx, uid); err != nil {
					t.Errorf("BumpUser error: %v", err)
				}
				if _, _, err := store.ReadEpochs(ctx, uid); err != nil {
					t.Errorf("ReadEpochs error: %v", err)
				}
			}
		}(w)
	}
	wg.Wait()

	g, u, err := store.ReadEpochs(ctx, "user-0")
	if err != nil {
		t.Fatalf("final ReadEpochs err = %v", err)
	}
	if g != workers*iters {
		t.Fatalf("final global = %d, want %d", g, workers*iters)
	}
	if u != (workers/4)*iters {
		t.Fatalf("final user-0 = %d, want %d", u, (workers/4)*iters)
	}
}
