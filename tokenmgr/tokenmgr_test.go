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
