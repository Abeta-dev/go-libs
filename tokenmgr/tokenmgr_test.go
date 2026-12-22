// SPDX-License-Identifier: MIT

package tokenmgr_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/tokenmgr"
)

func TestManager_CacheProactiveRefreshAndErrors(t *testing.T) {
	t.Parallel()

	if _, err := tokenmgr.New[string, string](nil); !errors.Is(err, tokenmgr.ErrNilRefreshFunc) {
		t.Fatalf("New(nil) err = %v, want ErrNilRefreshFunc", err)
	}

	var mu sync.Mutex
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int32
	mgr, err := tokenmgr.New[string, string](
		func(_ context.Context, key string) (tokenmgr.Token[string], error) {
			n := calls.Add(1)
			if key == "bad_exp" {
				return tokenmgr.Token[string]{Value: "x", ExpiresAt: clockFn()}, nil
			}
			if key == "fail" {
				return tokenmgr.Token[string]{}, errors.New("upstream down")
			}
			return tokenmgr.Token[string]{
				Value:     fmt.Sprintf("%s-v%d", key, n),
				ExpiresAt: clockFn().Add(10 * time.Minute),
			}, nil
		},
		nil,
		tokenmgr.WithRefreshBefore(2*time.Minute),
		tokenmgr.WithRefreshBefore(-time.Second),
		tokenmgr.WithMaxKeys(2),
		tokenmgr.WithMaxKeys(0),
		tokenmgr.WithClock(clockFn),
		tokenmgr.WithClock(nil),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()

	// Initial miss + cached hit.
	v1, err := mgr.Get(ctx, "acct1")
	if err != nil || v1 != "acct1-v1" {
		t.Fatalf("Get #1 = (%q, %v)", v1, err)
	}
	v2, err := mgr.Get(ctx, "acct1")
	if err != nil || v2 != "acct1-v1" || calls.Load() != 1 {
		t.Fatalf("Get #2 = (%q, %v, calls=%d)", v2, err, calls.Load())
	}

	// Advance into proactive refresh lead window (8m elapsed, 2m left == refreshBefore).
	advance(8 * time.Minute)
	v3, err := mgr.Get(ctx, "acct1")
	if err != nil || v3 != "acct1-v2" || calls.Load() != 2 {
		t.Fatalf("proactive Get = (%q, %v, calls=%d)", v3, err, calls.Load())
	}

	// Already canceled context returns ctx.Err() without invoking refresh.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := mgr.Get(canceled, "acct2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Get err = %v, want context.Canceled", err)
	}

	// Non-positive expiry rejected & refresh error propagated.
	if _, err := mgr.Get(ctx, "bad_exp"); !errors.Is(err, tokenmgr.ErrInvalidExpiry) {
		t.Fatalf("bad_exp err = %v, want ErrInvalidExpiry", err)
	}
	if _, err := mgr.Get(ctx, "fail"); err == nil {
		t.Fatal("expected refresh error for fail key")
	}

	// LRU eviction with maxKeys=2.
	_, _ = mgr.Get(ctx, "acct2")
	_, _ = mgr.Get(ctx, "acct1") // touch acct1 so acct2 is LRU
	_, _ = mgr.Get(ctx, "acct3") // evicts acct2
	if mgr.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", mgr.Len())
	}
}

func TestManager_SingleflightCancelAndCASInvalidation(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	var refreshCalls atomic.Int32
	var refreshCtxCanceled atomic.Bool

	mgr, err := tokenmgr.New[string, string](func(ctx context.Context, key string) (tokenmgr.Token[string], error) {
		n := refreshCalls.Add(1)
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				refreshCtxCanceled.Store(true)
				return tokenmgr.Token[string]{}, ctx.Err()
			}
		}
		return tokenmgr.Token[string]{
			Value:     fmt.Sprintf("%s-%d", key, n),
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1. Multi-waiter singleflight: one waiter cancels while others stay alive & succeed.
	c1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()

	var wg sync.WaitGroup
	var err1, err2 error
	var val2 string
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err1 = mgr.Get(c1, "shared")
	}()
	<-started
	go func() {
		defer wg.Done()
		val2, err2 = mgr.Get(context.Background(), "shared")
	}()
	// Give second waiter time to attach, then cancel first waiter.
	time.Sleep(15 * time.Millisecond)
	cancel1()
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if !errors.Is(err1, context.Canceled) {
		t.Fatalf("waiter 1 err = %v, want context.Canceled", err1)
	}
	if err2 != nil || val2 != "shared-1" {
		t.Fatalf("waiter 2 = (%q, %v), want (shared-1, nil)", val2, err2)
	}
	if refreshCalls.Load() != 1 || refreshCtxCanceled.Load() {
		t.Fatalf("expected 1 uncanceled refresh, got calls=%d canceled=%v", refreshCalls.Load(), refreshCtxCanceled.Load())
	}

	// 2. Single-waiter cancel cancels underlying refreshCtx.
	singleStarted := make(chan struct{})
	singleCanceled := make(chan struct{})
	mgr2, _ := tokenmgr.New[string, string](func(ctx context.Context, _ string) (tokenmgr.Token[string], error) {
		close(singleStarted)
		<-ctx.Done()
		close(singleCanceled)
		return tokenmgr.Token[string]{}, ctx.Err()
	})
	c2, cancel2 := context.WithCancel(context.Background())
	go func() {
		<-singleStarted
		cancel2()
	}()
	if _, err := mgr2.Get(c2, "solo"); !errors.Is(err, context.Canceled) {
		t.Fatalf("solo cancel err = %v, want context.Canceled", err)
	}
	<-singleCanceled

	// 3. CAS invalidation during in-flight refresh prevents stale cache write.
	casStarted := make(chan struct{})
	casRelease := make(chan struct{})
	var casCount atomic.Int32
	mgr3, _ := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		n := casCount.Add(1)
		if n == 1 {
			close(casStarted)
			<-casRelease
			return tokenmgr.Token[string]{Value: "stale-1", ExpiresAt: time.Now().Add(time.Hour)}, nil
		}
		return tokenmgr.Token[string]{Value: "fresh-2", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})

	done1 := make(chan struct{})
	go func() {
		_, _ = mgr3.Get(context.Background(), "k")
		close(done1)
	}()
	<-casStarted
	mgr3.Invalidate("k")
	close(casRelease)
	<-done1

	// Stale refresh must NOT have populated cache; next Get fetches fresh-2.
	if mgr3.Len() != 0 {
		t.Fatalf("stale refresh poisoned cache: Len=%d", mgr3.Len())
	}
	got, err := mgr3.Get(context.Background(), "k")
	if err != nil || got != "fresh-2" {
		t.Fatalf("post-invalidate Get = (%q, %v), want fresh-2", got, err)
	}

	// InvalidateIf + Clear (including while in-flight).
	if mgr3.InvalidateIf("missing", nil) {
		t.Fatal("InvalidateIf(missing) returned true")
	}
	if mgr3.InvalidateIf("k", func(v string) bool { return v == "other" }) {
		t.Fatal("InvalidateIf(false pred) returned true")
	}
	if !mgr3.InvalidateIf("k", func(v string) bool { return v == "fresh-2" }) {
		t.Fatal("InvalidateIf(true pred) returned false")
	}

	clrStarted := make(chan struct{})
	clrRelease := make(chan struct{})
	mgr4, _ := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		close(clrStarted)
		<-clrRelease
		return tokenmgr.Token[string]{Value: "stale", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	clrDone := make(chan struct{})
	go func() {
		_, _ = mgr4.Get(context.Background(), "x")
		close(clrDone)
	}()
	<-clrStarted
	mgr4.Clear()
	close(clrRelease)
	<-clrDone
	if mgr4.Len() != 0 {
		t.Fatalf("Clear() failed to prevent stale populate: Len=%d", mgr4.Len())
	}
}

func TestManager_PanicRecoveryZeroValOnInvalidExpiryShortTTLAndDetachedCancel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Panic in refresh is recovered cleanly and does not wedge subsequent calls.
	var panicOnce atomic.Bool
	mgrPanic, _ := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		if panicOnce.CompareAndSwap(false, true) {
			panic("idp boom")
		}
		return tokenmgr.Token[string]{Value: "recovered", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	if val, err := mgrPanic.Get(ctx, "p"); err == nil || val != "" {
		t.Fatalf("panic Get = (%q, %v), want empty val + error", val, err)
	}
	if val, err := mgrPanic.Get(ctx, "p"); err != nil || val != "recovered" {
		t.Fatalf("post-panic Get = (%q, %v), want recovered", val, err)
	}

	// 2. ErrInvalidExpiry must return zero value (never leak expired credential).
	mgrExp, _ := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		return tokenmgr.Token[string]{Value: "expired-secret", ExpiresAt: time.Now().Add(-time.Second)}, nil
	})
	if val, err := mgrExp.Get(ctx, "k"); !errors.Is(err, tokenmgr.ErrInvalidExpiry) || val != "" {
		t.Fatalf("expired Get = (%q, %v), want (\"\", ErrInvalidExpiry)", val, err)
	}

	// 3. Short-lived token with TTL <= refreshBefore caches cleanly instead of infinite refresh loop.
	var mu sync.Mutex
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var shortCalls atomic.Int32
	mgrShort, _ := tokenmgr.New[string, string](
		func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
			n := shortCalls.Add(1)
			return tokenmgr.Token[string]{
				Value:     fmt.Sprintf("short-%d", n),
				ExpiresAt: clockFn().Add(2 * time.Minute),
			}, nil
		},
		tokenmgr.WithRefreshBefore(5*time.Minute), // > 2m TTL
		tokenmgr.WithClock(clockFn),
	)
	v1, err := mgrShort.Get(ctx, "k")
	if err != nil || v1 != "short-1" {
		t.Fatalf("short #1 = (%q, %v)", v1, err)
	}
	v2, err := mgrShort.Get(ctx, "k")
	if err != nil || v2 != "short-1" || shortCalls.Load() != 1 {
		t.Fatalf("short #2 should hit cache: (%q, %v, calls=%d)", v2, err, shortCalls.Load())
	}
	mu.Lock()
	now = now.Add(time.Minute) // half of 2m TTL -> triggers proactive refresh
	mu.Unlock()
	v3, err := mgrShort.Get(ctx, "k")
	if err != nil || v3 != "short-2" || shortCalls.Load() != 2 {
		t.Fatalf("short #3 after half-life = (%q, %v, calls=%d)", v3, err, shortCalls.Load())
	}

	// 4. Detached canceled singleflight does NOT poison next live caller.
	firstEntered := make(chan struct{})
	firstUnblock := make(chan struct{})
	var callNum atomic.Int32
	mgrDetach, _ := tokenmgr.New[string, string](func(c context.Context, _ string) (tokenmgr.Token[string], error) {
		n := callNum.Add(1)
		if n == 1 {
			close(firstEntered)
			<-firstUnblock // ignores ctx cancel briefly so flight is still running when caller 2 arrives
			return tokenmgr.Token[string]{}, c.Err()
		}
		return tokenmgr.Token[string]{Value: "live-ok", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	c1, cancel1 := context.WithCancel(ctx)
	done1 := make(chan error, 1)
	go func() {
		_, err := mgrDetach.Get(c1, "k")
		done1 <- err
	}()
	<-firstEntered
	cancel1()
	if err := <-done1; !errors.Is(err, context.Canceled) {
		t.Fatalf("caller 1 err = %v, want context.Canceled", err)
	}
	// While call #1 is still blocked on firstUnblock, live caller #2 must start fresh and succeed.
	got, err := mgrDetach.Get(ctx, "k")
	close(firstUnblock)
	if err != nil || got != "live-ok" {
		t.Fatalf("live caller #2 = (%q, %v), want (live-ok, nil)", got, err)
	}
}

func TestManager_InvalidateIfReentrantAndCASConcurrentRefresh(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var seq atomic.Int32
	mgr, err := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		n := seq.Add(1)
		return tokenmgr.Token[string]{
			Value:     fmt.Sprintf("%s-v%d", key, n),
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1. pred == nil on an existing key removes it immediately.
	if _, err := mgr.Get(ctx, "nil-pred"); err != nil {
		t.Fatalf("Get(nil-pred): %v", err)
	}
	if !mgr.InvalidateIf("nil-pred", nil) || mgr.Len() != 0 {
		t.Fatalf("InvalidateIf(existing, nil) failed: Len=%d", mgr.Len())
	}

	// 2. Re-entrant predicate calling mgr.Len() and mgr.Get() must NOT deadlock.
	v1, err := mgr.Get(ctx, "reentrant")
	if err != nil {
		t.Fatalf("Get(reentrant): %v", err)
	}
	reentrantDone := make(chan bool, 1)
	go func() {
		reentrantDone <- mgr.InvalidateIf("reentrant", func(val string) bool {
			if mgr.Len() < 1 {
				return false
			}
			_, _ = mgr.Get(ctx, "other-key")
			return val == v1
		})
	}()
	select {
	case removed := <-reentrantDone:
		if !removed {
			t.Fatal("re-entrant InvalidateIf returned false, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("InvalidateIf deadlocked when predicate called back into Manager")
	}

	// 3. Concurrent replacement during predicate evaluation must fail CAS and preserve the newer token.
	var mu sync.Mutex
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var casSeq atomic.Int32
	casMgr, err := tokenmgr.New[string, string](
		func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
			n := casSeq.Add(1)
			return tokenmgr.Token[string]{
				Value:     fmt.Sprintf("tok-%d", n),
				ExpiresAt: clockFn().Add(time.Minute),
			}, nil
		},
		tokenmgr.WithClock(clockFn),
	)
	if err != nil {
		t.Fatalf("New(casMgr): %v", err)
	}
	if v, err := casMgr.Get(ctx, "k"); err != nil || v != "tok-1" {
		t.Fatalf("initial Get = (%q, %v)", v, err)
	}

	predEntered := make(chan struct{})
	predRelease := make(chan struct{})
	casResult := make(chan bool, 1)
	go func() {
		casResult <- casMgr.InvalidateIf("k", func(val string) bool {
			close(predEntered)
			<-predRelease
			return val == "tok-1"
		})
	}()
	<-predEntered

	// Advance clock past expiry and refresh "k" in-place to "tok-2" while pred is running.
	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	if v, err := casMgr.Get(ctx, "k"); err != nil || v != "tok-2" {
		t.Fatalf("refresh Get = (%q, %v)", v, err)
	}

	close(predRelease)
	if removed := <-casResult; removed {
		t.Fatal("InvalidateIf CAS must return false when entry was updated concurrently")
	}
	// Fresh "tok-2" must still be cached!
	if v, err := casMgr.Get(ctx, "k"); err != nil || v != "tok-2" || casSeq.Load() != 2 {
		t.Fatalf("newer token was clobbered: (%q, %v, calls=%d)", v, err, casSeq.Load())
	}
}

func TestManager_SeedColdBootValidationFreshnessAndLRU(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int32
	mgr, err := tokenmgr.New[string, string](
		func(_ context.Context, key string) (tokenmgr.Token[string], error) {
			n := calls.Add(1)
			return tokenmgr.Token[string]{
				Value:     fmt.Sprintf("%s-refreshed-%d", key, n),
				ExpiresAt: clockFn().Add(30 * time.Minute),
			}, nil
		},
		tokenmgr.WithRefreshBefore(2*time.Minute),
		tokenmgr.WithMaxKeys(2),
		tokenmgr.WithClock(clockFn),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()

	// Reject zero, expired, equal-to-now, and within-refreshBefore tokens.
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "zero"}) {
		t.Fatal("Seed accepted zero ExpiresAt")
	}
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "past", ExpiresAt: clockFn().Add(-time.Minute)}) {
		t.Fatal("Seed accepted already-expired token")
	}
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "exact-now", ExpiresAt: clockFn()}) {
		t.Fatal("Seed accepted token expiring at now")
	}
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "lead-boundary", ExpiresAt: clockFn().Add(2 * time.Minute)}) {
		t.Fatal("Seed accepted token at refreshBefore boundary")
	}
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "inside-lead", ExpiresAt: clockFn().Add(time.Minute)}) {
		t.Fatal("Seed accepted token inside refreshBefore lead window")
	}
	if mgr.Len() != 0 {
		t.Fatalf("Len() after rejected seeds = %d, want 0", mgr.Len())
	}

	// Cold-boot seed populates cache without invoking RefreshFunc.
	if !mgr.Seed("acct1", tokenmgr.Token[string]{Value: "db-tok-1", ExpiresAt: clockFn().Add(10 * time.Minute)}) {
		t.Fatal("Seed rejected valid cold-boot token")
	}
	got, err := mgr.Get(ctx, "acct1")
	if err != nil || got != "db-tok-1" || calls.Load() != 0 {
		t.Fatalf("cold-boot Get = (%q, %v, calls=%d), want (db-tok-1, nil, 0)", got, err, calls.Load())
	}

	// Reject equal or older expiry when cache already holds a fresher token.
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "older", ExpiresAt: clockFn().Add(5 * time.Minute)}) {
		t.Fatal("Seed overwrote fresher token with older expiry")
	}
	if mgr.Seed("acct1", tokenmgr.Token[string]{Value: "same-exp", ExpiresAt: clockFn().Add(10 * time.Minute)}) {
		t.Fatal("Seed overwrote token with equal expiry")
	}
	got, err = mgr.Get(ctx, "acct1")
	if err != nil || got != "db-tok-1" {
		t.Fatalf("cached token changed unexpectedly: (%q, %v)", got, err)
	}

	// Accept strictly newer expiry for the same key.
	if !mgr.Seed("acct1", tokenmgr.Token[string]{Value: "db-tok-2", ExpiresAt: clockFn().Add(20 * time.Minute)}) {
		t.Fatal("Seed rejected token with strictly later expiry")
	}
	got, err = mgr.Get(ctx, "acct1")
	if err != nil || got != "db-tok-2" || calls.Load() != 0 {
		t.Fatalf("upgraded Seed Get = (%q, %v, calls=%d), want (db-tok-2, nil, 0)", got, err, calls.Load())
	}

	// Respect WithMaxKeys(2) LRU eviction on Seed.
	if !mgr.Seed("acct2", tokenmgr.Token[string]{Value: "db-acct2", ExpiresAt: clockFn().Add(15 * time.Minute)}) {
		t.Fatal("Seed(acct2) returned false")
	}
	// Touch acct1 so acct2 becomes LRU, then seed acct3 to evict acct2.
	if _, err := mgr.Get(ctx, "acct1"); err != nil {
		t.Fatalf("Get(acct1): %v", err)
	}
	if !mgr.Seed("acct3", tokenmgr.Token[string]{Value: "db-acct3", ExpiresAt: clockFn().Add(15 * time.Minute)}) {
		t.Fatal("Seed(acct3) returned false")
	}
	if mgr.Len() != 2 {
		t.Fatalf("Len() after LRU eviction = %d, want 2", mgr.Len())
	}
	// acct2 was evicted, so Get(acct2) must invoke RefreshFunc.
	got, err = mgr.Get(ctx, "acct2")
	if err != nil || got != "acct2-refreshed-1" || calls.Load() != 1 {
		t.Fatalf("Get(evicted acct2) = (%q, %v, calls=%d), want (acct2-refreshed-1, nil, 1)", got, err, calls.Load())
	}

	// Proactive refresh still triggers after seeded token enters lead window.
	advance(18 * time.Minute)
	got, err = mgr.Get(ctx, "acct1")
	if err != nil || got != "acct1-refreshed-2" || calls.Load() != 2 {
		t.Fatalf("post-lead Get(acct1) = (%q, %v, calls=%d), want (acct1-refreshed-2, nil, 2)", got, err, calls.Load())
	}

	// Seed refuses to overwrite while a refresh for key is in flight.
	inFlightStarted := make(chan struct{})
	inFlightRelease := make(chan struct{})
	inFlightMgr, err := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		close(inFlightStarted)
		<-inFlightRelease
		return tokenmgr.Token[string]{Value: "live-refresh", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	if err != nil {
		t.Fatalf("New(inFlightMgr): %v", err)
	}
	done := make(chan string, 1)
	go func() {
		v, _ := inFlightMgr.Get(ctx, "busy")
		done <- v
	}()
	<-inFlightStarted
	if inFlightMgr.Seed("busy", tokenmgr.Token[string]{Value: "stale-db", ExpiresAt: time.Now().Add(2 * time.Hour)}) {
		t.Fatal("Seed accepted token while refresh was in flight")
	}
	close(inFlightRelease)
	if v := <-done; v != "live-refresh" {
		t.Fatalf("in-flight refresh result = %q, want live-refresh", v)
	}
}

func TestManager_ForceRefreshStampedeSingleWinner(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	started := make(chan struct{})
	release := make(chan struct{})
	var refreshCalls atomic.Int32

	mgr, err := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		n := refreshCalls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		return tokenmgr.Token[string]{
			Value:     fmt.Sprintf("%s-rotated-%d", key, n),
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Pre-populate stale token (simulating a cold-boot seeded token that later receives 401).
	if !mgr.Seed("acct", tokenmgr.Token[string]{Value: "stale-1", ExpiresAt: time.Now().Add(time.Hour)}) {
		t.Fatal("Seed returned false")
	}

	const workers = 20
	type outcome struct {
		tok     tokenmgr.Token[string]
		rotated bool
		err     error
	}
	outcomes := make([]outcome, workers)
	enteredPred := make(chan struct{}, workers)
	releasePred := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			tok, rotated, err := mgr.ForceRefresh(ctx, "acct", func(v string) bool {
				enteredPred <- struct{}{}
				<-releasePred
				return v == "stale-1"
			})
			outcomes[idx] = outcome{tok: tok, rotated: rotated, err: err}
		}(i)
	}

	// Deterministic barrier: wait until all 20 callers have observed "stale-1" before releasing CAS contention.
	for range workers {
		<-enteredPred
	}
	close(releasePred)
	<-started
	close(release)
	wg.Wait()

	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("RefreshFunc called %d times under %d-way stampede, want exactly 1", got, workers)
	}

	rotatedCount := 0
	for i, res := range outcomes {
		if res.err != nil {
			t.Fatalf("worker %d err = %v, want nil", i, res.err)
		}
		if res.tok.Value != "acct-rotated-1" || res.tok.ExpiresAt.IsZero() {
			t.Fatalf("worker %d tok = %+v, want acct-rotated-1 with non-zero ExpiresAt", i, res.tok)
		}
		if res.rotated {
			rotatedCount++
		}
	}
	if rotatedCount != 1 {
		t.Fatalf("rotated==true count = %d, want exactly 1", rotatedCount)
	}

	// Late caller with the same stale token sees already-rotated cache without refreshing.
	lateTok, lateRotated, err := mgr.ForceRefresh(ctx, "acct", func(v string) bool {
		return v == "stale-1"
	})
	if err != nil || lateRotated || lateTok.Value != "acct-rotated-1" || refreshCalls.Load() != 1 {
		t.Fatalf("late ForceRefresh = (%+v, rotated=%v, err=%v, calls=%d)", lateTok, lateRotated, err, refreshCalls.Load())
	}
}

func TestManager_ForceRefreshEdgeCasesCASAndCancellation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	var mu sync.Mutex
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int32
	mgr, err := tokenmgr.New[string, string](
		func(_ context.Context, key string) (tokenmgr.Token[string], error) {
			n := calls.Add(1)
			return tokenmgr.Token[string]{
				Value:     fmt.Sprintf("%s-v%d", key, n),
				ExpiresAt: clockFn().Add(10 * time.Minute),
			}, nil
		},
		tokenmgr.WithRefreshBefore(2*time.Minute),
		tokenmgr.WithClock(clockFn),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1. Pre-canceled context returns ctx.Err() without invoking isStale or RefreshFunc.
	canceled, cancelNow := context.WithCancel(ctx)
	cancelNow()
	predCalled := false
	tok, rotated, err := mgr.ForceRefresh(canceled, "missing", func(string) bool {
		predCalled = true
		return true
	})
	if !errors.Is(err, context.Canceled) || rotated || tok.Value != "" || predCalled || calls.Load() != 0 {
		t.Fatalf("pre-canceled ForceRefresh = (%+v, %v, %v, pred=%v, calls=%d)", tok, rotated, err, predCalled, calls.Load())
	}

	// 2. Absent key refreshes immediately without invoking isStale.
	tok, rotated, err = mgr.ForceRefresh(ctx, "cold", func(string) bool {
		predCalled = true
		return false
	})
	if err != nil || !rotated || tok.Value != "cold-v1" || predCalled || calls.Load() != 1 {
		t.Fatalf("cold ForceRefresh = (%+v, rotated=%v, err=%v, pred=%v, calls=%d)", tok, rotated, err, predCalled, calls.Load())
	}

	// 3. Unconditional isStale==nil forces a refresh even when cached token is fresh.
	tok, rotated, err = mgr.ForceRefresh(ctx, "cold", nil)
	if err != nil || !rotated || tok.Value != "cold-v2" || calls.Load() != 2 {
		t.Fatalf("unconditional ForceRefresh = (%+v, rotated=%v, err=%v, calls=%d)", tok, rotated, err, calls.Load())
	}

	// 4. Context canceled during isStale must NOT invalidate the cached token.
	cMid, cancelMid := context.WithCancel(ctx)
	tok, rotated, err = mgr.ForceRefresh(cMid, "cold", func(v string) bool {
		cancelMid()
		return v == "cold-v2"
	})
	if !errors.Is(err, context.Canceled) || rotated || tok.Value != "" {
		t.Fatalf("mid-predicate cancel ForceRefresh = (%+v, %v, %v)", tok, rotated, err)
	}
	if v, err := mgr.Get(ctx, "cold"); err != nil || v != "cold-v2" || calls.Load() != 2 {
		t.Fatalf("mid-predicate cancel corrupted cache: (%q, %v, calls=%d)", v, err, calls.Load())
	}

	// 5. Re-entrant isStale calling mgr.Len() and mgr.Get() must NOT deadlock.
	reentrantDone := make(chan error, 1)
	go func() {
		_, _, err := mgr.ForceRefresh(ctx, "cold", func(v string) bool {
			if mgr.Len() < 1 {
				return false
			}
			_, _ = mgr.Get(ctx, "other")
			return v == "cold-v2"
		})
		reentrantDone <- err
	}()
	select {
	case err := <-reentrantDone:
		if err != nil {
			t.Fatalf("re-entrant ForceRefresh err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ForceRefresh deadlocked on re-entrant predicate")
	}

	// 6. Concurrent replacement while isStale is blocked fails CAS, retries, and returns the newer token without extra refresh.
	// Current cached value for "cold" is "cold-v4" ("other" took v3, re-entrant ForceRefresh took v4).
	curVal, err := mgr.Get(ctx, "cold")
	if err != nil {
		t.Fatalf("Get(cold): %v", err)
	}
	predEntered := make(chan struct{})
	predRelease := make(chan struct{})
	var casTok tokenmgr.Token[string]
	var casRotated bool
	var casErr error
	casDone := make(chan struct{})
	go func() {
		defer close(casDone)
		casTok, casRotated, casErr = mgr.ForceRefresh(ctx, "cold", func(v string) bool {
			if v == curVal {
				close(predEntered)
				<-predRelease
				return true
			}
			return false
		})
	}()
	<-predEntered
	// Rotate "cold" via another caller while first caller is inside isStale.
	newerTok, newerRotated, err := mgr.ForceRefresh(ctx, "cold", func(v string) bool { return v == curVal })
	if err != nil || !newerRotated {
		t.Fatalf("concurrent ForceRefresh = (%+v, %v, %v)", newerTok, newerRotated, err)
	}
	callsAfterRotate := calls.Load()
	close(predRelease)
	<-casDone
	if casErr != nil || casRotated || casTok.Value != newerTok.Value || calls.Load() != callsAfterRotate {
		t.Fatalf("CAS retry ForceRefresh = (%+v, rotated=%v, err=%v, calls=%d vs %d)", casTok, casRotated, casErr, calls.Load(), callsAfterRotate)
	}

	// 7. Entry deleted concurrently while isStale runs still triggers a clean refresh.
	delEntered := make(chan struct{})
	delRelease := make(chan struct{})
	delDone := make(chan struct{})
	var delTok tokenmgr.Token[string]
	var delRotated bool
	var delErr error
	go func() {
		defer close(delDone)
		delTok, delRotated, delErr = mgr.ForceRefresh(ctx, "cold", func(v string) bool {
			close(delEntered)
			<-delRelease
			return v == newerTok.Value
		})
	}()
	<-delEntered
	mgr.Invalidate("cold")
	close(delRelease)
	<-delDone
	if delErr != nil || !delRotated || delTok.Value == "" || delTok.Value == newerTok.Value {
		t.Fatalf("post-delete ForceRefresh = (%+v, rotated=%v, err=%v)", delTok, delRotated, delErr)
	}

	// 8. Cached token past proactive refresh window refreshes even when isStale returns false.
	advance(8 * time.Minute)
	expTok, expRotated, err := mgr.ForceRefresh(ctx, "cold", func(string) bool { return false })
	if err != nil || !expRotated || expTok.Value == delTok.Value {
		t.Fatalf("expired-window ForceRefresh = (%+v, rotated=%v, err=%v)", expTok, expRotated, err)
	}

	// 9. Starter cancels context while coalesced waiter survives -> surviving waiter claims rotated=true.
	handoffStarted := make(chan struct{})
	handoffRelease := make(chan struct{})
	var handoffCalls atomic.Int32
	handoffMgr, err := tokenmgr.New[string, string](func(c context.Context, _ string) (tokenmgr.Token[string], error) {
		handoffCalls.Add(1)
		close(handoffStarted)
		select {
		case <-handoffRelease:
			return tokenmgr.Token[string]{Value: "handoff-tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
		case <-c.Done():
			return tokenmgr.Token[string]{}, c.Err()
		}
	})
	if err != nil {
		t.Fatalf("New(handoffMgr): %v", err)
	}
	cStarter, cancelStarter := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var errStarter, errWaiter error
	var rotStarter, rotWaiter bool
	var tokWaiter tokenmgr.Token[string]
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, rotStarter, errStarter = handoffMgr.ForceRefresh(cStarter, "k", nil)
	}()
	<-handoffStarted
	go func() {
		defer wg.Done()
		tokWaiter, rotWaiter, errWaiter = handoffMgr.ForceRefresh(ctx, "k", nil)
	}()
	time.Sleep(15 * time.Millisecond)
	cancelStarter()
	time.Sleep(15 * time.Millisecond)
	close(handoffRelease)
	wg.Wait()

	if !errors.Is(errStarter, context.Canceled) || rotStarter {
		t.Fatalf("starter = (rotated=%v, err=%v), want (false, context.Canceled)", rotStarter, errStarter)
	}
	if errWaiter != nil || !rotWaiter || tokWaiter.Value != "handoff-tok" || handoffCalls.Load() != 1 {
		t.Fatalf("surviving waiter = (%+v, rotated=%v, err=%v, calls=%d)", tokWaiter, rotWaiter, errWaiter, handoffCalls.Load())
	}

	// 10. Refresh error, invalid expiry, and panic all return zero token with rotated=false.
	errMgr, err := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		switch key {
		case "err":
			return tokenmgr.Token[string]{}, errors.New("idp failure")
		case "expired":
			return tokenmgr.Token[string]{Value: "leaked", ExpiresAt: time.Now().Add(-time.Second)}, nil
		default:
			panic("refresh crash")
		}
	})
	if err != nil {
		t.Fatalf("New(errMgr): %v", err)
	}
	if got, rot, err := errMgr.ForceRefresh(ctx, "err", nil); err == nil || rot || got.Value != "" {
		t.Fatalf("err ForceRefresh = (%+v, %v, %v)", got, rot, err)
	}
	if got, rot, err := errMgr.ForceRefresh(ctx, "expired", nil); !errors.Is(err, tokenmgr.ErrInvalidExpiry) || rot || got.Value != "" {
		t.Fatalf("expired ForceRefresh = (%+v, %v, %v)", got, rot, err)
	}
	if got, rot, err := errMgr.ForceRefresh(ctx, "panic", nil); err == nil || rot || got.Value != "" {
		t.Fatalf("panic ForceRefresh = (%+v, %v, %v)", got, rot, err)
	}

	// 11. ForceRefresh coalesces onto an in-flight Get refresh with exactly one rotated=true winner.
	coalesceStarted := make(chan struct{})
	coalesceRelease := make(chan struct{})
	var coalesceCalls atomic.Int32
	coalesceMgr, err := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		coalesceCalls.Add(1)
		close(coalesceStarted)
		<-coalesceRelease
		return tokenmgr.Token[string]{Value: "shared-tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	if err != nil {
		t.Fatalf("New(coalesceMgr): %v", err)
	}
	var cwg sync.WaitGroup
	var getVal string
	var getErr error
	var fr1, fr2 tokenmgr.Token[string]
	var rot1, rot2 bool
	var ferr1, ferr2 error
	cwg.Add(3)
	go func() {
		defer cwg.Done()
		getVal, getErr = coalesceMgr.Get(ctx, "k")
	}()
	<-coalesceStarted
	go func() {
		defer cwg.Done()
		fr1, rot1, ferr1 = coalesceMgr.ForceRefresh(ctx, "k", nil)
	}()
	go func() {
		defer cwg.Done()
		fr2, rot2, ferr2 = coalesceMgr.ForceRefresh(ctx, "k", nil)
	}()
	time.Sleep(15 * time.Millisecond)
	close(coalesceRelease)
	cwg.Wait()
	if coalesceCalls.Load() != 1 || getErr != nil || getVal != "shared-tok" {
		t.Fatalf("coalesce Get = (%q, %v, calls=%d)", getVal, getErr, coalesceCalls.Load())
	}
	if ferr1 != nil || ferr2 != nil || fr1.Value != "shared-tok" || fr2.Value != "shared-tok" || rot1 == rot2 {
		t.Fatalf("coalesce ForceRefresh = ((%q,%v,%v), (%q,%v,%v)), want exactly one rotated=true", fr1.Value, rot1, ferr1, fr2.Value, rot2, ferr2)
	}
}

func TestManager_ForceRefreshInvalidationNilSafetyEvictionAndStress(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Mid-flight Invalidate and Clear must suppress rotated=true so invalidated tokens are never persisted.
	for _, mode := range []string{"invalidate", "clear"} {
		started := make(chan struct{})
		release := make(chan struct{})
		invMgr, err := tokenmgr.New[string, string](func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
			close(started)
			<-release
			return tokenmgr.Token[string]{Value: "discarded-" + mode, ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		if err != nil {
			t.Fatalf("New(%s): %v", mode, err)
		}
		done := make(chan struct{})
		var gotTok tokenmgr.Token[string]
		var gotRotated bool
		var gotErr error
		go func() {
			defer close(done)
			gotTok, gotRotated, gotErr = invMgr.ForceRefresh(ctx, "acct", nil)
		}()
		<-started
		if mode == "invalidate" {
			invMgr.Invalidate("acct")
		} else {
			invMgr.Clear()
		}
		close(release)
		<-done
		if gotErr != nil || gotRotated || gotTok.Value != "discarded-"+mode || invMgr.Len() != 0 {
			t.Fatalf("%s mid-flight ForceRefresh = (%+v, rotated=%v, err=%v, len=%d), want rotated=false and len=0", mode, gotTok, gotRotated, gotErr, invMgr.Len())
		}
	}

	// 2. Nil and zero-value (uninitialized) Managers fail closed without panicking, and nil ctx normalizes safely.
	var nilMgr *tokenmgr.Manager[string, string]
	var zeroMgr tokenmgr.Manager[string, string]
	for name, m := range map[string]*tokenmgr.Manager[string, string]{"nil": nilMgr, "zero": &zeroMgr} {
		if _, err := m.Get(ctx, "k"); !errors.Is(err, tokenmgr.ErrNilRefreshFunc) {
			t.Fatalf("%s Get err = %v, want ErrNilRefreshFunc", name, err)
		}
		if m.Seed("k", tokenmgr.Token[string]{Value: "v", ExpiresAt: time.Now().Add(time.Hour)}) {
			t.Fatalf("%s Seed returned true", name)
		}
		if tok, rot, err := m.ForceRefresh(ctx, "k", nil); !errors.Is(err, tokenmgr.ErrNilRefreshFunc) || rot || tok.Value != "" {
			t.Fatalf("%s ForceRefresh = (%+v, %v, %v)", name, tok, rot, err)
		}
		m.Invalidate("k")
		if m.InvalidateIf("k", nil) {
			t.Fatalf("%s InvalidateIf returned true", name)
		}
		if m.Len() != 0 {
			t.Fatalf("%s Len = %d, want 0", name, m.Len())
		}
		m.Clear()
	}

	var nilCtx context.Context
	ctxMgr, err := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		return tokenmgr.Token[string]{Value: "ok-" + key, ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	if err != nil {
		t.Fatalf("New(ctxMgr): %v", err)
	}
	if v, err := ctxMgr.Get(nilCtx, "g"); err != nil || v != "ok-g" {
		t.Fatalf("Get(nil ctx) = (%q, %v)", v, err)
	}
	if tok, rot, err := ctxMgr.ForceRefresh(nilCtx, "f", nil); err != nil || !rot || tok.Value != "ok-f" {
		t.Fatalf("ForceRefresh(nil ctx) = (%+v, %v, %v)", tok, rot, err)
	}

	// 3. Failed ForceRefresh on an expired/proactive-window entry evicts the stale entry cleanly (Len == 0).
	var mu sync.Mutex
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var failRefresh atomic.Bool
	evictMgr, err := tokenmgr.New[string, string](
		func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
			if failRefresh.Load() {
				return tokenmgr.Token[string]{}, errors.New("idp 503")
			}
			return tokenmgr.Token[string]{Value: "initial", ExpiresAt: clockFn().Add(10 * time.Minute)}, nil
		},
		tokenmgr.WithRefreshBefore(2*time.Minute),
		tokenmgr.WithClock(clockFn),
	)
	if err != nil {
		t.Fatalf("New(evictMgr): %v", err)
	}
	if _, err := evictMgr.Get(ctx, "k"); err != nil {
		t.Fatalf("initial Get: %v", err)
	}
	mu.Lock()
	now = now.Add(8 * time.Minute) // enter proactive window
	mu.Unlock()
	failRefresh.Store(true)
	if _, rot, err := evictMgr.ForceRefresh(ctx, "k", func(string) bool { return false }); err == nil || rot {
		t.Fatalf("expected error on ForceRefresh of proactive-window entry, got (rot=%v, err=%v)", rot, err)
	}
	if evictMgr.Len() != 0 {
		t.Fatalf("stale entry lingered after failed ForceRefresh: Len=%d, want 0", evictMgr.Len())
	}

	// 4. High-contention -race stress interleaving Seed, Get, ForceRefresh, Invalidate, and Clear.
	var seq atomic.Int64
	stressMgr, err := tokenmgr.New[string, string](
		func(_ context.Context, key string) (tokenmgr.Token[string], error) {
			n := seq.Add(1)
			return tokenmgr.Token[string]{
				Value:     fmt.Sprintf("%s-%d", key, n),
				ExpiresAt: time.Now().Add(time.Hour),
			}, nil
		},
		tokenmgr.WithMaxKeys(4),
	)
	if err != nil {
		t.Fatalf("New(stressMgr): %v", err)
	}
	var swg sync.WaitGroup
	keys := []string{"k1", "k2", "k3", "k4", "k5"}
	for worker := range 8 {
		swg.Go(func() {
			for i := range 30 {
				k := keys[(worker+i)%len(keys)]
				switch (worker + i) % 5 {
				case 0:
					stressMgr.Seed(k, tokenmgr.Token[string]{Value: "seeded", ExpiresAt: time.Now().Add(2 * time.Hour)})
				case 1:
					_, _ = stressMgr.Get(ctx, k)
				case 2:
					_, _, _ = stressMgr.ForceRefresh(ctx, k, func(v string) bool { return v == "seeded" })
				case 3:
					stressMgr.Invalidate(k)
				default:
					stressMgr.Clear()
				}
			}
		})
	}
	swg.Wait()
	if stressMgr.Len() > 4 {
		t.Fatalf("LRU bound violated under stress: Len=%d > 4", stressMgr.Len())
	}
}

func ExampleManager() {
	mgr, _ := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		return tokenmgr.Token[string]{
			Value:     "tok_" + key,
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	}, tokenmgr.WithRefreshBefore(5*time.Minute))

	tok, _ := mgr.Get(context.Background(), "providerA")
	fmt.Println(tok)
	// Output:
	// tok_providerA
}

func ExampleManager_Seed() {
	mgr, _ := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		return tokenmgr.Token[string]{
			Value:     "refreshed_" + key,
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	})

	accepted := mgr.Seed("providerA", tokenmgr.Token[string]{
		Value:     "persisted_tok",
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	tok, _ := mgr.Get(context.Background(), "providerA")
	fmt.Println(accepted, tok)
	// Output:
	// true persisted_tok
}

func ExampleManager_ForceRefresh() {
	mgr, _ := tokenmgr.New[string, string](func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		return tokenmgr.Token[string]{
			Value:     "fresh_" + key,
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	})

	mgr.Seed("providerA", tokenmgr.Token[string]{
		Value:     "stale_tok",
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	tok, rotated, _ := mgr.ForceRefresh(context.Background(), "providerA", func(v string) bool {
		return v == "stale_tok"
	})
	fmt.Println(tok.Value, rotated)
	// Output:
	// fresh_providerA true
}
