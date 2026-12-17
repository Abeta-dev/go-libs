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
