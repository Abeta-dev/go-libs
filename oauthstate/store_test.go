// SPDX-License-Identifier: MIT

package oauthstate_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/oauthstate"
)

type stubStateStore struct {
	saveFn    func(ctx context.Context, rawState string, payload []byte, ttl time.Duration) error
	consumeFn func(ctx context.Context, rawState string) ([]byte, error)
}

func (s stubStateStore) Save(ctx context.Context, rawState string, payload []byte, ttl time.Duration) error {
	return s.saveFn(ctx, rawState, payload, ttl)
}

func (s stubStateStore) Consume(ctx context.Context, rawState string) ([]byte, error) {
	return s.consumeFn(ctx, rawState)
}

func TestHashState(t *testing.T) {
	t.Parallel()

	h1 := oauthstate.HashState("opaque-state-token")
	h2 := oauthstate.HashState("  opaque-state-token \t ")
	h3 := oauthstate.HashState("different-state-token")

	if len(h1) != 64 {
		t.Fatalf("HashState length = %d, want 64", len(h1))
	}
	if h1 != h2 {
		t.Fatalf("HashState did not normalize surrounding whitespace: %q vs %q", h1, h2)
	}
	if h1 == h3 {
		t.Fatal("HashState collided for distinct inputs")
	}
	if strings.Contains(h1, "opaque") {
		t.Fatal("HashState leaked plaintext state token")
	}
}

func TestMemoryStateStore_LifecycleExpiryPruneAndCapacity(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	store := oauthstate.NewMemoryStateStore(
		nil,
		oauthstate.WithStoreClock(nil),
		oauthstate.WithStoreClock(func() time.Time { return now }),
		oauthstate.WithMaxEntries(0),
		oauthstate.WithMaxEntries(-1),
		oauthstate.WithMaxEntries(3),
		oauthstate.WithRejectWhenFull(),
	)

	// Defensive copy on Save and single-use Consume (also verifies nil ctx safety).
	var nilCtx context.Context
	orig := []byte("sealed-bytes-1")
	if err := store.Save(nilCtx, "state-1", orig, 5*time.Minute); err != nil {
		t.Fatalf("Save(state-1): %v", err)
	}
	orig[0] = 'X'

	if got := store.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1", got)
	}

	got, err := store.Consume(nilCtx, "  state-1 ")
	if err != nil {
		t.Fatalf("Consume(state-1): %v", err)
	}
	if string(got) != "sealed-bytes-1" {
		t.Fatalf("Consume returned %q, want sealed-bytes-1", got)
	}
	if store.Len() != 0 {
		t.Fatalf("Len() after consume = %d, want 0", store.Len())
	}
	// Replay must fail closed.
	if _, err := store.Consume(context.Background(), "state-1"); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("replay Consume err = %v, want ErrStateNotFound", err)
	}

	// Fill store to capacity (3) with staggered expiries.
	ctx := context.Background()
	if err := store.Save(ctx, "exp-short", []byte("a"), 1*time.Minute); err != nil {
		t.Fatalf("Save(exp-short): %v", err)
	}
	if err := store.Save(ctx, "live-long", []byte("b"), 10*time.Minute); err != nil {
		t.Fatalf("Save(live-long): %v", err)
	}
	if err := store.Save(ctx, "live-mid", []byte("c"), 5*time.Minute); err != nil {
		t.Fatalf("Save(live-mid): %v", err)
	}

	// Capacity cap rejects new entry when all 3 are unexpired.
	if err := store.Save(ctx, "overflow", []byte("d"), 5*time.Minute); !errors.Is(err, oauthstate.ErrStoreFull) {
		t.Fatalf("overflow Save err = %v, want ErrStoreFull", err)
	}

	// Overwriting an existing key succeeds even at capacity.
	if err := store.Save(ctx, "live-mid", []byte("c-updated"), 4*time.Minute); err != nil {
		t.Fatalf("overwrite Save(live-mid): %v", err)
	}

	// Advance clock past exp-short (1m) while live-mid (4m) and live-long (10m) remain live.
	now = now.Add(2 * time.Minute)
	if gotLen := store.Len(); gotLen != 2 {
		t.Fatalf("Len() with 1 expired = %d, want 2", gotLen)
	}

	// Next write prunes exp-short and recomputes earliestExp across remaining live entries.
	if err := store.Save(ctx, "fresh", []byte("e"), 6*time.Minute); err != nil {
		t.Fatalf("Save(fresh) after expiry prune: %v", err)
	}
	if gotLen := store.Len(); gotLen != 3 {
		t.Fatalf("Len() after prune+save = %d, want 3", gotLen)
	}

	// Verify updated payload survived.
	gotMid, err := store.Consume(ctx, "live-mid")
	if err != nil || string(gotMid) != "c-updated" {
		t.Fatalf("Consume(live-mid) = (%q, %v), want (c-updated, nil)", gotMid, err)
	}

	// Advance clock past all remaining entries; Consume rejects expired entry and removes it.
	now = now.Add(20 * time.Minute)
	if _, err := store.Consume(ctx, "fresh"); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("expired Consume err = %v, want ErrStateNotFound", err)
	}
}

func TestMemoryStateStore_ErrorsAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilStore *oauthstate.MemoryStateStore
	zeroStore := &oauthstate.MemoryStateStore{}
	for _, st := range []*oauthstate.MemoryStateStore{nilStore, zeroStore} {
		if err := st.Save(context.Background(), "s", []byte("v"), time.Minute); !errors.Is(err, oauthstate.ErrNilStore) {
			t.Fatalf("uninitialized Save err = %v, want ErrNilStore", err)
		}
		if _, err := st.Consume(context.Background(), "s"); !errors.Is(err, oauthstate.ErrNilStore) {
			t.Fatalf("uninitialized Consume err = %v, want ErrNilStore", err)
		}
		if got := st.Len(); got != 0 {
			t.Fatalf("uninitialized Len() = %d, want 0", got)
		}
	}

	store := oauthstate.NewMemoryStateStore()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	if err := store.Save(canceled, "s", []byte("v"), time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Save err = %v, want context.Canceled", err)
	}
	if _, err := store.Consume(canceled, "s"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Consume err = %v, want context.Canceled", err)
	}
	if err := store.Save(context.Background(), "   ", []byte("v"), time.Minute); !errors.Is(err, oauthstate.ErrEmptyState) {
		t.Fatalf("blank Save err = %v, want ErrEmptyState", err)
	}
	if err := store.Save(context.Background(), "s", []byte("v"), 0); !errors.Is(err, oauthstate.ErrInvalidTTL) {
		t.Fatalf("zero TTL Save err = %v, want ErrInvalidTTL", err)
	}
	if _, err := store.Consume(context.Background(), "  "); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("blank Consume err = %v, want ErrStateNotFound", err)
	}
}

func TestMemoryStateStore_ConcurrentConsumeSingleWinner(t *testing.T) {
	t.Parallel()

	store := oauthstate.NewMemoryStateStore()
	const rawState = "concurrent-race-state"
	if err := store.Save(context.Background(), rawState, []byte("secret-payload"), 5*time.Minute); err != nil {
		t.Fatalf("Save: %v", err)
	}

	const workers = 64
	start := make(chan struct{})
	var wins atomic.Int32
	var notFound atomic.Int32
	var unexpected atomic.Int32

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			<-start
			payload, err := store.Consume(context.Background(), rawState)
			switch {
			case err == nil && string(payload) == "secret-payload":
				wins.Add(1)
			case errors.Is(err, oauthstate.ErrStateNotFound):
				notFound.Add(1)
			default:
				unexpected.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if wins.Load() != 1 || notFound.Load() != workers-1 || unexpected.Load() != 0 {
		t.Fatalf("concurrent Consume: wins=%d notFound=%d unexpected=%d, want 1/%d/0",
			wins.Load(), notFound.Load(), unexpected.Load(), workers-1)
	}
}

func TestSealedStore_IssueConsumeAADExpiryAndConcurrency(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	sealer, err := oauthstate.NewSealer(testKey(), oauthstate.WithNowFunc(clockFn))
	if err != nil {
		t.Fatalf("NewSealer: %v", err)
	}
	mem := oauthstate.NewMemoryStateStore(oauthstate.WithStoreClock(clockFn))
	ss, err := oauthstate.NewSealedStore(
		sealer,
		mem,
		nil,
		oauthstate.WithStateBytes(24),
		oauthstate.WithStateRandReader(nil),
	)
	if err != nil {
		t.Fatalf("NewSealedStore: %v", err)
	}

	type oauthPayload struct {
		Verifier string `json:"verifier"`
		UserID   string `json:"user_id"`
	}
	in := oauthPayload{Verifier: "pkce-verifier-value", UserID: "usr_42"}
	aad := []byte("provider:github:usr_42")

	rawState, err := ss.Issue(context.Background(), in, aad, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if len(rawState) < 32 {
		t.Fatalf("rawState too short: %q", rawState)
	}

	var out oauthPayload
	if err := ss.Consume(context.Background(), rawState, aad, &out); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if out != in {
		t.Fatalf("Consume decoded %+v, want %+v", out, in)
	}

	// Replay must fail closed with ErrStateNotFound.
	if err := ss.Consume(context.Background(), rawState, aad, &out); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("replay Consume err = %v, want ErrStateNotFound", err)
	}

	// Wrong AAD fails closed with ErrInvalidToken and burns the single-use record.
	st2, err := ss.Issue(context.Background(), in, aad, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue(st2): %v", err)
	}
	if err := ss.Consume(context.Background(), st2, []byte("provider:github:other"), &out); !errors.Is(err, oauthstate.ErrInvalidToken) {
		t.Fatalf("wrong AAD Consume err = %v, want ErrInvalidToken", err)
	}
	if err := ss.Consume(context.Background(), st2, aad, &out); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("post-wrong-AAD Consume err = %v, want ErrStateNotFound", err)
	}

	// Store TTL lag: even if backing store still returns ciphertext after TTL, Sealer rejects with ErrExpiredToken.
	lagStore := oauthstate.NewMemoryStateStore(oauthstate.WithStoreClock(func() time.Time {
		return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	}))
	lagSealed, err := oauthstate.NewSealedStore(sealer, lagStore)
	if err != nil {
		t.Fatalf("NewSealedStore(lag): %v", err)
	}
	st3, err := lagSealed.Issue(context.Background(), in, aad, 2*time.Minute)
	if err != nil {
		t.Fatalf("Issue(st3): %v", err)
	}
	mu.Lock()
	now = now.Add(3 * time.Minute)
	mu.Unlock()
	if err := lagSealed.Consume(context.Background(), st3, aad, &out); !errors.Is(err, oauthstate.ErrExpiredToken) {
		t.Fatalf("expired sealer Consume err = %v, want ErrExpiredToken", err)
	}

	// Concurrent Consume race on SealedStore: strictly 1 winner.
	stRace, err := ss.Issue(context.Background(), in, aad, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue(stRace): %v", err)
	}
	const workers = 32
	start := make(chan struct{})
	var wins, misses atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			<-start
			var dst oauthPayload
			err := ss.Consume(context.Background(), stRace, aad, &dst)
			if err == nil && dst == in {
				wins.Add(1)
			} else if errors.Is(err, oauthstate.ErrStateNotFound) {
				misses.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || misses.Load() != workers-1 {
		t.Fatalf("SealedStore concurrent Consume: wins=%d misses=%d, want 1/%d", wins.Load(), misses.Load(), workers-1)
	}
}

func TestSealedStore_ErrorsAndNilSafety(t *testing.T) {
	t.Parallel()

	sealer, err := oauthstate.NewSealer(testKey())
	if err != nil {
		t.Fatalf("NewSealer: %v", err)
	}
	mem := oauthstate.NewMemoryStateStore(oauthstate.WithMaxEntries(1), oauthstate.WithRejectWhenFull())

	if _, err := oauthstate.NewSealedStore(nil, mem); !errors.Is(err, oauthstate.ErrNilSealer) {
		t.Fatalf("NewSealedStore(nil sealer) err = %v, want ErrNilSealer", err)
	}
	if _, err := oauthstate.NewSealedStore(sealer, nil); !errors.Is(err, oauthstate.ErrNilStore) {
		t.Fatalf("NewSealedStore(nil store) err = %v, want ErrNilStore", err)
	}
	if _, err := oauthstate.NewSealedStore(sealer, mem, oauthstate.WithStateBytes(4)); !errors.Is(err, oauthstate.ErrInvalidStateSize) {
		t.Fatalf("small stateBytes err = %v, want ErrInvalidStateSize", err)
	}
	if _, err := oauthstate.NewSealedStore(sealer, mem, oauthstate.WithStateBytes(oauthstate.MaxStateBytes+1)); !errors.Is(err, oauthstate.ErrInvalidStateSize) {
		t.Fatalf("large stateBytes err = %v, want ErrInvalidStateSize", err)
	}

	var nilSS *oauthstate.SealedStore
	if _, err := nilSS.Issue(context.Background(), "x", nil, time.Minute); !errors.Is(err, oauthstate.ErrNilStore) {
		t.Fatalf("nil Issue err = %v, want ErrNilStore", err)
	}
	if err := nilSS.Consume(context.Background(), "s", nil, nil); !errors.Is(err, oauthstate.ErrNilStore) {
		t.Fatalf("nil Consume err = %v, want ErrNilStore", err)
	}

	// Zero-value SealedStore with non-nil store but nil sealer (via helper check on nil sealer).
	ssNilSealer := oauthstate.NewSealedStoreWithNilSealerForTest(mem)
	if _, err := ssNilSealer.Issue(context.Background(), "x", nil, time.Minute); !errors.Is(err, oauthstate.ErrNilSealer) {
		t.Fatalf("nil-sealer Issue err = %v, want ErrNilSealer", err)
	}
	if err := ssNilSealer.Consume(context.Background(), "s", nil, nil); !errors.Is(err, oauthstate.ErrNilSealer) {
		t.Fatalf("nil-sealer Consume err = %v, want ErrNilSealer", err)
	}

	ss, err := oauthstate.NewSealedStore(sealer, mem)
	if err != nil {
		t.Fatalf("NewSealedStore: %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ss.Issue(canceled, "x", nil, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Issue err = %v, want context.Canceled", err)
	}
	if err := ss.Consume(canceled, "s", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Consume err = %v, want context.Canceled", err)
	}
	if _, err := ss.Issue(context.Background(), "x", nil, 0); !errors.Is(err, oauthstate.ErrInvalidTTL) {
		t.Fatalf("zero TTL Issue err = %v, want ErrInvalidTTL", err)
	}
	if _, err := ss.Issue(context.Background(), make(chan int), nil, time.Minute); err == nil {
		t.Fatal("expected marshal error on chan payload")
	}
	if err := ss.Consume(context.Background(), "  ", nil, nil); !errors.Is(err, oauthstate.ErrStateNotFound) {
		t.Fatalf("blank Consume err = %v, want ErrStateNotFound", err)
	}

	// Failing state entropy reader.
	ssBadRand, err := oauthstate.NewSealedStore(sealer, mem, oauthstate.WithStateRandReader(errReader{}))
	if err != nil {
		t.Fatalf("NewSealedStore(bad rand): %v", err)
	}
	if _, err := ssBadRand.Issue(context.Background(), "ok", nil, time.Minute); err == nil {
		t.Fatal("expected error from failing state rand reader")
	}

	// Backing store capacity full on Issue.
	if _, err := ss.Issue(context.Background(), "first", nil, time.Minute); err != nil {
		t.Fatalf("first Issue: %v", err)
	}
	if _, err := ss.Issue(context.Background(), "second", nil, time.Minute); !errors.Is(err, oauthstate.ErrStoreFull) {
		t.Fatalf("second Issue err = %v, want ErrStoreFull", err)
	}

	// Backing store returning empty payload fails closed with ErrInvalidToken.
	emptyStore := stubStateStore{
		saveFn: func(context.Context, string, []byte, time.Duration) error { return nil },
		consumeFn: func(context.Context, string) ([]byte, error) {
			return []byte{}, nil
		},
	}
	ssEmpty, err := oauthstate.NewSealedStore(sealer, emptyStore)
	if err != nil {
		t.Fatalf("NewSealedStore(emptyStore): %v", err)
	}
	if err := ssEmpty.Consume(context.Background(), "tok", nil, nil); !errors.Is(err, oauthstate.ErrInvalidToken) {
		t.Fatalf("empty payload Consume err = %v, want ErrInvalidToken", err)
	}

	// Backing store I/O error propagates cleanly.
	ioErr := errors.New("backend unavailable")
	errStore := stubStateStore{
		saveFn:    func(context.Context, string, []byte, time.Duration) error { return ioErr },
		consumeFn: func(context.Context, string) ([]byte, error) { return nil, ioErr },
	}
	ssErr, err := oauthstate.NewSealedStore(sealer, errStore)
	if err != nil {
		t.Fatalf("NewSealedStore(errStore): %v", err)
	}
	if err := ssErr.Consume(context.Background(), "tok", nil, nil); !errors.Is(err, ioErr) {
		t.Fatalf("ioErr Consume = %v, want %v", err, ioErr)
	}

	// Verify stored payload in MemoryStateStore is encrypted (not plaintext),
	// and that ciphertext is bound to HashState(rawState) + domain separation
	// (preventing key-swap attacks and standalone Sealer token transplantation).
	inspectStore := oauthstate.NewMemoryStateStore()
	ssInspect, err := oauthstate.NewSealedStore(sealer, inspectStore)
	if err != nil {
		t.Fatalf("NewSealedStore(inspect): %v", err)
	}
	rawStateA, err := ssInspect.Issue(context.Background(), map[string]string{"verifier": "sensitive-pkce-secret"}, []byte("aad"), time.Minute)
	if err != nil {
		t.Fatalf("Issue(inspect A): %v", err)
	}
	rawStateB, err := ssInspect.Issue(context.Background(), map[string]string{"verifier": "attacker-pkce-secret"}, []byte("aad"), time.Minute)
	if err != nil {
		t.Fatalf("Issue(inspect B): %v", err)
	}
	storedBytesA, err := inspectStore.Consume(context.Background(), rawStateA)
	if err != nil {
		t.Fatalf("inspectStore.Consume(A): %v", err)
	}
	if bytes.Contains(storedBytesA, []byte("sensitive-pkce-secret")) {
		t.Fatal("stored payload leaked plaintext verifier")
	}
	storedBytesB, err := inspectStore.Consume(context.Background(), rawStateB)
	if err != nil {
		t.Fatalf("inspectStore.Consume(B): %v", err)
	}
	// Simulate compromised store swapping B's ciphertext under A's key with identical caller AAD.
	if err := inspectStore.Save(context.Background(), rawStateA, storedBytesB, time.Minute); err != nil {
		t.Fatalf("inspectStore.Save(swapped): %v", err)
	}
	var swappedOut map[string]string
	if err := ssInspect.Consume(context.Background(), rawStateA, []byte("aad"), &swappedOut); !errors.Is(err, oauthstate.ErrInvalidToken) {
		t.Fatalf("key-swapped Consume err = %v, want ErrInvalidToken", err)
	}
	// Simulate transplanting a standalone Sealer.Seal token into StateStore.
	standaloneTok, err := sealer.Seal(map[string]string{"verifier": "standalone"}, []byte("aad"))
	if err != nil {
		t.Fatalf("sealer.Seal: %v", err)
	}
	if err := inspectStore.Save(context.Background(), rawStateB, []byte(standaloneTok), time.Minute); err != nil {
		t.Fatalf("inspectStore.Save(standalone): %v", err)
	}
	if err := ssInspect.Consume(context.Background(), rawStateB, []byte("aad"), &swappedOut); !errors.Is(err, oauthstate.ErrInvalidToken) {
		t.Fatalf("transplanted standalone token Consume err = %v, want ErrInvalidToken", err)
	}
	// Verify SealedStore.Consume trims surrounding whitespace before delegating to custom StateStore.
	var seenKey string
	trimStore := stubStateStore{
		saveFn: func(context.Context, string, []byte, time.Duration) error { return nil },
		consumeFn: func(_ context.Context, rawState string) ([]byte, error) {
			seenKey = rawState
			return nil, oauthstate.ErrStateNotFound
		},
	}
	ssTrim, err := oauthstate.NewSealedStore(sealer, trimStore)
	if err != nil {
		t.Fatalf("NewSealedStore(trim): %v", err)
	}
	_ = ssTrim.Consume(context.Background(), "  padded-state\t ", []byte("aad"), nil)
	if seenKey != "padded-state" {
		t.Fatalf("custom store received %q, want trimmed %q", seenKey, "padded-state")
	}
}

func ExampleSealedStore() {
	key := make([]byte, oauthstate.KeySize)
	sealer, _ := oauthstate.NewSealer(key)
	store := oauthstate.NewMemoryStateStore()
	sealedStore, _ := oauthstate.NewSealedStore(sealer, store)

	ctx := context.Background()
	aad := []byte("provider:oidc:user-1")
	rawState, _ := sealedStore.Issue(ctx, map[string]string{"nonce": "n1"}, aad, 5*time.Minute)

	var out map[string]string
	_ = sealedStore.Consume(ctx, rawState, aad, &out)
	replayErr := sealedStore.Consume(ctx, rawState, aad, &out)
	fmt.Println(out["nonce"], errors.Is(replayErr, oauthstate.ErrStateNotFound))
	// Output:
	// n1 true
}
