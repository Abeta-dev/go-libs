// SPDX-License-Identifier: MIT

package idempotency

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestMemoryStore_LockAndSave(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	key := "test-key-1"

	// 1. Initial Lock
	exists, rec, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)
	assert.Nil(t, rec)

	// 2. Lock while in progress
	exists, rec, err = store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusInProgress, rec.Status)
	assert.Nil(t, rec.Response)

	// 3. Save
	res := Response{
		StatusCode: 201,
		Headers:    map[string][]string{"Content-Type": {"application/json"}},
		Body:       []byte(`{"status":"ok"}`),
	}
	err = store.Save(ctx, key, res)
	assert.NoError(t, err)

	// 4. Lock after completion
	exists, rec, err = store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusCompleted, rec.Status)
	assert.NotNil(t, rec.Response)
	assert.Equal(t, 201, rec.Response.StatusCode)
	assert.Equal(t, []byte(`{"status":"ok"}`), rec.Response.Body)
	assert.Equal(t, "application/json", rec.Response.Headers["Content-Type"][0])
}

func TestMemoryStore_SaveWithoutLock(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	key := "test-key-2"

	res := Response{
		StatusCode: 200,
	}
	err := store.Save(ctx, key, res)
	assert.NoError(t, err)

	exists, rec, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusCompleted, rec.Status)
	assert.Equal(t, 200, rec.Response.StatusCode)
}

func TestMemoryStore_Unlock(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	key := "test-key-unlock"

	// Lock key
	exists, _, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)

	// Unlock releases in-progress lock
	err = store.Unlock(ctx, key)
	assert.NoError(t, err)

	// Re-locking should now succeed as a new lock
	exists, _, err = store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)

	// Complete the operation
	err = store.Save(ctx, key, Response{StatusCode: 200})
	assert.NoError(t, err)

	// Unlocking completed operation should NOT delete completed record
	err = store.Unlock(ctx, key)
	assert.NoError(t, err)

	exists, rec, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusCompleted, rec.Status)
}

func TestMemoryStore_Delete(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	key := "test-key-delete"

	_ = store.Save(ctx, key, Response{StatusCode: 200})

	err := store.Delete(ctx, key)
	assert.NoError(t, err)

	exists, _, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)
}

func TestMemoryStore_LockTTL(t *testing.T) {
	ttl := 30 * time.Millisecond
	store := NewMemoryStore(WithLockTTL(ttl))
	ctx := context.Background()
	key := "test-key-ttl"

	exists, _, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)

	// While TTL active, it's still in progress
	exists, rec, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusInProgress, rec.Status)

	// Wait for TTL to expire
	time.Sleep(40 * time.Millisecond)

	// After TTL expires, Lock acquires the lock again
	exists, _, err = store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)
}

func TestMemoryStore_ContextCancellation(t *testing.T) {
	store := NewMemoryStore()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := store.Lock(ctx, "k")
	assert.ErrorIs(t, err, context.Canceled)

	err = store.Save(ctx, "k", Response{StatusCode: 200})
	assert.ErrorIs(t, err, context.Canceled)

	err = store.Unlock(ctx, "k")
	assert.ErrorIs(t, err, context.Canceled)

	err = store.Delete(ctx, "k")
	assert.ErrorIs(t, err, context.Canceled)
}

func TestMemoryStore_Adversarial_ConcurrentLockAndUnlock(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	key := "contended-key"

	var wg sync.WaitGroup
	workers := 100

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()

			for j := 0; j < 20; j++ {
				exists, _, err := store.Lock(ctx, key)
				if err != nil {
					return
				}
				if !exists {
					// Acquired lock: randomly save or unlock
					if workerID%2 == 0 {
						_ = store.Save(ctx, key, Response{
							StatusCode: 200,
							Body:       []byte("done"),
						})
					} else {
						_ = store.Unlock(ctx, key)
					}
				}
			}
		}(i)
	}

	wg.Wait()
}

func TestMemoryStore_ResponseTTL(t *testing.T) {
	ttl := 30 * time.Millisecond
	store := NewMemoryStore(WithResponseTTL(ttl))
	ctx := context.Background()
	key := "test-key-resp-ttl"

	// 1. Initial lock and save
	exists, _, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)

	err = store.Save(ctx, key, Response{
		StatusCode: 200,
		Body:       []byte("cached-data"),
	})
	assert.NoError(t, err)
	assert.Equal(t, 1, store.Len())

	// 2. Immediate read: within TTL, response is returned
	exists, rec, err := store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusCompleted, rec.Status)
	assert.Equal(t, []byte("cached-data"), rec.Response.Body)

	// 3. Sleep past TTL
	time.Sleep(45 * time.Millisecond)

	// 4. Lock after TTL: expired response is evicted, lock re-acquired
	exists, rec, err = store.Lock(ctx, key)
	assert.NoError(t, err)
	assert.False(t, exists)
	assert.Nil(t, rec)
}

func TestMemoryStore_EvictExpired(t *testing.T) {
	store := NewMemoryStore(
		WithLockTTL(20*time.Millisecond),
		WithResponseTTL(20*time.Millisecond),
	)
	ctx := context.Background()

	// Add in-progress lock
	_, _, err := store.Lock(ctx, "lock-key")
	assert.NoError(t, err)

	// Add completed response
	_, _, err = store.Lock(ctx, "resp-key")
	assert.NoError(t, err)
	err = store.Save(ctx, "resp-key", Response{StatusCode: 200})
	assert.NoError(t, err)

	assert.Equal(t, 2, store.Len())

	// Before expiry, evict should remove 0
	evicted := store.EvictExpired()
	assert.Equal(t, 0, evicted)
	assert.Equal(t, 2, store.Len())

	// Wait past expiry
	time.Sleep(30 * time.Millisecond)

	evicted = store.EvictExpired()
	assert.Equal(t, 2, evicted)
	assert.Equal(t, 0, store.Len())
}

func TestMemoryStore_MaxEntries(t *testing.T) {
	store := NewMemoryStore(WithMaxEntries(2))
	ctx := context.Background()

	_, _, err := store.Lock(ctx, "k1")
	assert.NoError(t, err)
	_ = store.Save(ctx, "k1", Response{StatusCode: 200})

	time.Sleep(5 * time.Millisecond)
	_, _, err = store.Lock(ctx, "k2")
	assert.NoError(t, err)
	_ = store.Save(ctx, "k2", Response{StatusCode: 200})

	assert.Equal(t, 2, store.Len())

	time.Sleep(5 * time.Millisecond)
	// Inserting 3rd key should evict oldest (k1)
	_, _, err = store.Lock(ctx, "k3")
	assert.NoError(t, err)
	assert.LessOrEqual(t, store.Len(), 2)

	// k1 was oldest and should have been evicted
	exists, _, err := store.Lock(ctx, "k1")
	assert.NoError(t, err)
	assert.False(t, exists, "k1 should have been evicted due to max entries capacity")
}

func TestMemoryStore_SaveAtCapacityAndNilCopy(t *testing.T) {
	store := NewMemoryStore(WithMaxEntries(1))
	ctx := context.Background()

	err := store.Save(ctx, "k1", Response{StatusCode: 200})
	assert.NoError(t, err)

	err = store.Save(ctx, "k2", Response{StatusCode: 201})
	assert.NoError(t, err)

	assert.Nil(t, deepCopyResponse(nil))
}

// Regression for review finding 18: MemoryStore is bounded by default.
func TestNewMemoryStore_SafeDefaults(t *testing.T) {
	s := NewMemoryStore(nil)
	if s.lockTTL != DefaultLockTTL || s.responseTTL != DefaultResponseTTL || s.maxEntries != DefaultMemoryMaxEntries {
		t.Fatalf("unexpected defaults: lock=%v resp=%v max=%d", s.lockTTL, s.responseTTL, s.maxEntries)
	}
	u := NewMemoryStore(WithLockTTL(0), WithResponseTTL(0), WithMaxEntries(0))
	if u.lockTTL != 0 || u.responseTTL != 0 || u.maxEntries != 0 {
		t.Fatal("explicit zero options must remove the bounds")
	}
}

func TestMemoryStore_NeverEvictsActiveInProgressLocks(t *testing.T) {
	ctx := context.Background()

	// Active in-progress lock k1 is older than completed k2; inserting k3 must
	// evict completed k2 and preserve active lock k1.
	store := NewMemoryStore(WithMaxEntries(2))
	exists, _, err := store.Lock(ctx, "k1")
	assert.NoError(t, err)
	assert.False(t, exists)

	time.Sleep(2 * time.Millisecond)
	_, _, err = store.Lock(ctx, "k2")
	assert.NoError(t, err)
	assert.NoError(t, store.Save(ctx, "k2", Response{StatusCode: 201}))
	// Overwriting an existing completed entry moves it to the back cleanly.
	assert.NoError(t, store.Save(ctx, "k2", Response{StatusCode: 202}))

	time.Sleep(2 * time.Millisecond)
	exists, _, err = store.Lock(ctx, "k3")
	assert.NoError(t, err)
	assert.False(t, exists)
	assert.Equal(t, 2, store.Len())

	// k1 must still be locked IN_PROGRESS!
	exists, rec, err := store.Lock(ctx, "k1")
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, StatusInProgress, rec.Status)

	// Both slots are now active IN_PROGRESS locks (k1 and k3); Lock and Save on a
	// new key must fail closed with ErrStoreFull rather than evicting active locks.
	_, _, err = store.Lock(ctx, "k4")
	assert.ErrorIs(t, err, ErrStoreFull)
	err = store.Save(ctx, "k4", Response{StatusCode: 200})
	assert.ErrorIs(t, err, ErrStoreFull)

	// Deleting an in-progress key frees its slot cleanly.
	assert.NoError(t, store.Delete(ctx, "k1"))
	assert.NoError(t, store.Delete(ctx, "nonexistent"))
	assert.Equal(t, 1, store.Len())
	exists, _, err = store.Lock(ctx, "k4")
	assert.NoError(t, err)
	assert.False(t, exists)
}

func TestMemoryStore_EvictExpiredStopsAtUnexpiredEntries(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore(
		WithLockTTL(25*time.Millisecond),
		WithResponseTTL(25*time.Millisecond),
		WithMaxEntries(2),
	)

	_, _, err := store.Lock(ctx, "old-lock")
	assert.NoError(t, err)
	_, _, err = store.Lock(ctx, "old-done")
	assert.NoError(t, err)
	assert.NoError(t, store.Save(ctx, "old-done", Response{StatusCode: 200}))

	time.Sleep(35 * time.Millisecond)

	// Inserting at capacity evicts expired entries first and succeeds.
	exists, _, err := store.Lock(ctx, "fresh-lock")
	assert.NoError(t, err)
	assert.False(t, exists)
	assert.Equal(t, 1, store.Len())

	// Save at capacity with expired completed entry evicts expired first.
	store2 := NewMemoryStore(WithResponseTTL(20*time.Millisecond), WithMaxEntries(1))
	assert.NoError(t, store2.Save(ctx, "exp1", Response{StatusCode: 200}))
	time.Sleep(30 * time.Millisecond)
	assert.NoError(t, store2.Save(ctx, "exp2", Response{StatusCode: 201}))
	assert.Equal(t, 1, store2.Len())
}

func TestMemoryStore_WithClock(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	store := NewMemoryStore(
		WithLockTTL(time.Second),
		WithClock(nil), // ignored
		WithClock(func() time.Time { return now }),
	)
	ctx := context.Background()
	if exists, _, _ := store.Lock(ctx, "k"); exists {
		t.Fatal("first lock should claim the key")
	}
	if exists, _, _ := store.Lock(ctx, "k"); !exists {
		t.Fatal("lock should hold at the same instant")
	}
	now = now.Add(2 * time.Second)
	if exists, _, _ := store.Lock(ctx, "k"); exists {
		t.Fatal("lock should expire once the injected clock passes the TTL")
	}
	if n := store.EvictExpired(); n != 0 {
		t.Fatalf("EvictExpired removed %d live records", n)
	}
}
