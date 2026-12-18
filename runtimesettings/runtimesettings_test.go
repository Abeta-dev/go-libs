// SPDX-License-Identifier: MIT

package runtimesettings_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/runtimesettings"
)

func TestMapSourceAndTypedClampedAccessors(t *testing.T) {
	t.Parallel()

	if _, err := runtimesettings.New(nil); !errors.Is(err, runtimesettings.ErrNilSource) {
		t.Fatalf("New(nil) err = %v, want ErrNilSource", err)
	}

	ms := runtimesettings.NewMapSource(map[string]string{
		"max_batch":   "500",
		"low_int":     "-10",
		"bad_int":     "abc",
		"sample_rate": "0.75",
		"high_float":  "2.5",
		"nan_float":   "NaN",
		"inf_float":   "+Inf",
		"timeout":     "45s",
		"bad_dur":     "nope",
		"enabled":     "true",
		"bad_bool":    "maybe",
		"region":      "  ap-south-1  ",
		"blank":       "   ",
	})

	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ms.Load(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("MapSource.Load(canceled) = %v", err)
	}

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	store, err := runtimesettings.New(
		ms,
		nil,
		runtimesettings.WithTTL(30*time.Second),
		runtimesettings.WithClock(func() time.Time { return now }),
		runtimesettings.WithInitial(map[string]string{"seed": "ok"}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Int clamping (including reversed bounds, missing, and invalid).
	if got := store.Int("max_batch", 50, 1, 200); got != 200 {
		t.Fatalf("Int(clamped high) = %d, want 200", got)
	}
	if got := store.Int("low_int", 50, 10, 100); got != 10 {
		t.Fatalf("Int(clamped low) = %d, want 10", got)
	}
	if got := store.Int("bad_int", 75, 100, 10); got != 75 {
		t.Fatalf("Int(invalid reversed bounds) = %d, want 75", got)
	}
	if got := store.Int("missing", 5, 10, 100); got != 10 {
		t.Fatalf("Int(missing def clamped) = %d, want 10", got)
	}

	// Float64 clamping & NaN/Inf safety.
	if got := store.Float64("sample_rate", 0.5, 0.0, 1.0); got != 0.75 {
		t.Fatalf("Float64(valid) = %v, want 0.75", got)
	}
	if got := store.Float64("high_float", 0.5, 0.0, 1.0); got != 1.0 {
		t.Fatalf("Float64(clamped high) = %v, want 1.0", got)
	}
	if got := store.Float64("nan_float", 0.25, 0.0, 1.0); got != 0.25 {
		t.Fatalf("Float64(NaN) = %v, want 0.25", got)
	}
	if got := store.Float64("inf_float", 0.25, 0.0, 1.0); got != 0.25 {
		t.Fatalf("Float64(Inf) = %v, want 0.25", got)
	}
	if got := store.Float64("missing", 0.25, 0.0, 1.0); got != 0.25 {
		t.Fatalf("Float64(missing) = %v, want 0.25", got)
	}

	// Duration clamping.
	if got := store.Duration("timeout", 5*time.Second, time.Second, 30*time.Second); got != 30*time.Second {
		t.Fatalf("Duration(clamped) = %v, want 30s", got)
	}
	if got := store.Duration("bad_dur", 5*time.Second, time.Second, 30*time.Second); got != 5*time.Second {
		t.Fatalf("Duration(invalid) = %v, want 5s", got)
	}
	if got := store.Duration("missing", 5*time.Second, time.Second, 30*time.Second); got != 5*time.Second {
		t.Fatalf("Duration(missing) = %v, want 5s", got)
	}

	// Bool & String.
	if !store.Bool("enabled", false) {
		t.Fatal("Bool(enabled) = false")
	}
	if !store.Bool("bad_bool", true) {
		t.Fatal("Bool(bad_bool) should return def=true")
	}
	if store.Bool("missing", false) {
		t.Fatal("Bool(missing) should return def=false")
	}
	if got := store.String("region", "us-east-1"); got != "ap-south-1" {
		t.Fatalf("String(region) = %q", got)
	}
	if got := store.String("blank", "fallback"); got != "fallback" {
		t.Fatalf("String(blank) = %q", got)
	}

	// MapSource mutators + TTL refresh + Invalidate + Snapshot clone safety.
	ms.Set("region", "eu-west-1")
	ms.Delete("low_int")
	// Still cached before TTL.
	if got := store.String("region", ""); got != "ap-south-1" {
		t.Fatalf("expected cached region before TTL, got %q", got)
	}
	store.Invalidate()
	if got := store.String("region", ""); got != "eu-west-1" {
		t.Fatalf("expected refreshed region after Invalidate, got %q", got)
	}

	ms.Replace(map[string]string{"region": "us-west-2"})
	now = now.Add(30 * time.Second)
	snap := store.Snapshot()
	if snap["region"] != "us-west-2" {
		t.Fatalf("Snapshot after TTL = %+v", snap)
	}
	snap["region"] = "mutated"
	if store.String("region", "") != "us-west-2" {
		t.Fatal("mutating Snapshot affected Store internals")
	}
}

func TestStore_SingleflightFallbackAndCancellation(t *testing.T) {
	t.Parallel()

	var loadCalls atomic.Int32
	var shouldFail atomic.Bool
	var onErrCount atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	src := runtimesettings.FuncSource(func(ctx context.Context) (map[string]string, error) {
		n := loadCalls.Add(1)
		if shouldFail.Load() {
			return nil, errors.New("db offline")
		}
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return map[string]string{"workers": fmt.Sprintf("%d", n*10)}, nil
	})

	store, err := runtimesettings.New(
		src,
		runtimesettings.WithTTL(0),
		runtimesettings.WithOnError(func(error) { onErrCount.Add(1) }),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Already canceled context returns immediately.
	c0, cancel0 := context.WithCancel(context.Background())
	cancel0()
	if err := store.Refresh(c0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Refresh(canceled) = %v", err)
	}

	// Concurrent singleflight: waiter 1 cancels while waiter 2 completes.
	c1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	var wg sync.WaitGroup
	var err1, err2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		err1 = store.Refresh(c1)
	}()
	<-started
	go func() {
		defer wg.Done()
		err2 = store.Refresh(context.Background())
	}()
	time.Sleep(15 * time.Millisecond)
	cancel1()
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if !errors.Is(err1, context.Canceled) || err2 != nil {
		t.Fatalf("singleflight errs = (%v, %v)", err1, err2)
	}
	if loadCalls.Load() != 1 {
		t.Fatalf("expected 1 coalesced Load call, got %d", loadCalls.Load())
	}

	// Fail-safe last-known-good fallback when subsequent reload fails.
	shouldFail.Store(true)
	if got := store.Int("workers", 1, 1, 100); got != 10 {
		t.Fatalf("fallback Int = %d, want last-known-good 10", got)
	}
	if onErrCount.Load() == 0 {
		t.Fatal("expected onError callback on failed reload")
	}

	// Single waiter canceling cancels loadCtx.
	soloStarted := make(chan struct{})
	soloCanceled := make(chan struct{})
	store2, _ := runtimesettings.New(runtimesettings.FuncSource(func(ctx context.Context) (map[string]string, error) {
		close(soloStarted)
		<-ctx.Done()
		close(soloCanceled)
		return nil, ctx.Err()
	}))
	cSolo, cancelSolo := context.WithCancel(context.Background())
	go func() {
		<-soloStarted
		cancelSolo()
	}()
	if err := store2.Refresh(cSolo); !errors.Is(err, context.Canceled) {
		t.Fatalf("solo Refresh err = %v", err)
	}
	<-soloCanceled
}

func TestStore_InvalidateInflightPanicRecoveryBackoffAndDetachedCancel(t *testing.T) {
	t.Parallel()

	// 1. Invalidate() while a reload is in flight prevents stale snapshot overwrite.
	invStarted := make(chan struct{})
	invRelease := make(chan struct{})
	var invCalls atomic.Int32
	invStore, _ := runtimesettings.New(
		runtimesettings.FuncSource(func(_ context.Context) (map[string]string, error) {
			if invCalls.Add(1) == 1 {
				close(invStarted)
				<-invRelease
				return map[string]string{"ver": "stale"}, nil
			}
			return map[string]string{"ver": "fresh"}, nil
		}),
		runtimesettings.WithTTL(time.Hour),
		runtimesettings.WithLoadTimeout(5*time.Second),
		runtimesettings.WithLoadTimeout(0),
		runtimesettings.WithErrorBackoff(time.Second),
		runtimesettings.WithErrorBackoff(-time.Second),
	)
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		_ = invStore.Refresh(context.Background())
	}()
	<-invStarted
	invStore.Invalidate()
	close(invRelease)
	<-done1

	// Because Invalidate marked flight #1 stale, the next read must fetch "fresh".
	if got := invStore.String("ver", ""); got != "fresh" {
		t.Fatalf("post-invalidate String = %q, want fresh", got)
	}

	// 2. Panic in Source.Load is recovered cleanly and triggers onError.
	var panicOnce atomic.Bool
	var errObserved atomic.Int32
	panicStore, _ := runtimesettings.New(
		runtimesettings.FuncSource(func(_ context.Context) (map[string]string, error) {
			if panicOnce.CompareAndSwap(false, true) {
				panic("config store panic")
			}
			return map[string]string{"ok": "yes"}, nil
		}),
		runtimesettings.WithOnError(func(error) { errObserved.Add(1) }),
	)
	if err := panicStore.Refresh(context.Background()); err == nil {
		t.Fatal("expected error from panicking Source.Load")
	}
	if errObserved.Load() != 1 {
		t.Fatalf("onError count = %d, want 1", errObserved.Load())
	}
	if err := panicStore.Refresh(context.Background()); err != nil || panicStore.String("ok", "") != "yes" {
		t.Fatalf("post-panic recovery failed: err=%v val=%q", err, panicStore.String("ok", ""))
	}

	// 3. Failure backoff prevents synchronous reload storm while serving last-known-good snapshot.
	var mu sync.Mutex
	now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var failCalls atomic.Int32
	backoffStore, _ := runtimesettings.New(
		runtimesettings.FuncSource(func(_ context.Context) (map[string]string, error) {
			failCalls.Add(1)
			return nil, errors.New("backend down")
		}),
		runtimesettings.WithTTL(30*time.Second),
		runtimesettings.WithErrorBackoff(5*time.Second),
		runtimesettings.WithClock(clockFn),
		runtimesettings.WithInitial(map[string]string{"k": "seed"}),
	)
	if got := backoffStore.String("k", ""); got != "seed" {
		t.Fatalf("first fallback = %q, want seed", got)
	}
	if got := backoffStore.String("k", ""); got != "seed" {
		t.Fatalf("second fallback = %q, want seed", got)
	}
	if failCalls.Load() != 1 {
		t.Fatalf("expected error backoff to suppress repeat Load, got %d calls", failCalls.Load())
	}
	mu.Lock()
	now = now.Add(6 * time.Second)
	mu.Unlock()
	_ = backoffStore.String("k", "")
	if failCalls.Load() != 2 {
		t.Fatalf("expected reload after backoff window, got %d calls", failCalls.Load())
	}

	// 4. Detached canceled singleflight does NOT poison next live Refresh caller.
	dStarted := make(chan struct{})
	dRelease := make(chan struct{})
	var dCalls atomic.Int32
	detachStore, _ := runtimesettings.New(runtimesettings.FuncSource(func(ctx context.Context) (map[string]string, error) {
		if dCalls.Add(1) == 1 {
			close(dStarted)
			<-dRelease
			return nil, ctx.Err()
		}
		return map[string]string{"mode": "live"}, nil
	}))
	c1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		err1Ch <- detachStore.Refresh(c1)
	}()
	<-dStarted
	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Refresh err = %v", err)
	}
	err2 := detachStore.Refresh(context.Background())
	close(dRelease)
	if err2 != nil || detachStore.String("mode", "") != "live" {
		t.Fatalf("post-detach live Refresh err=%v mode=%q", err2, detachStore.String("mode", ""))
	}
}

func TestStore_Round2PanicSafeOnErrorAndTimeoutBackoff(t *testing.T) {
	t.Parallel()

	// 1. Panicking onError hook in background runReload goroutine must NEVER crash process.
	var failFirst atomic.Bool
	failFirst.Store(true)
	errHookDone := make(chan struct{})
	panicHookStore, err := runtimesettings.New(
		runtimesettings.FuncSource(func(_ context.Context) (map[string]string, error) {
			if failFirst.Swap(false) {
				return nil, errors.New("transient failure")
			}
			return map[string]string{"status": "recovered"}, nil
		}),
		runtimesettings.WithOnError(func(error) {
			defer close(errHookDone)
			panic("onError observer exploded")
		}),
		runtimesettings.WithInitial(map[string]string{"status": "seed"}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := panicHookStore.Refresh(context.Background()); err == nil {
		t.Fatal("expected initial Refresh failure")
	}
	<-errHookDone
	if err := panicHookStore.Refresh(context.Background()); err != nil || panicHookStore.String("status", "") != "recovered" {
		t.Fatalf("post-panic onError Refresh = (%v, %q), want recovered", err, panicHookStore.String("status", ""))
	}

	// 2. WithLoadTimeout expiration MUST engage WithErrorBackoff instead of hammering hung backend,
	//    while explicit Invalidate() immediately clears backoff.
	var mu sync.Mutex
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var calls atomic.Int32
	var hang atomic.Bool
	hang.Store(true)
	timeoutStore, err := runtimesettings.New(
		runtimesettings.FuncSource(func(ctx context.Context) (map[string]string, error) {
			calls.Add(1)
			if hang.Load() {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return map[string]string{"mode": "fresh"}, nil
		}),
		runtimesettings.WithTTL(30*time.Second),
		runtimesettings.WithLoadTimeout(20*time.Millisecond),
		runtimesettings.WithErrorBackoff(5*time.Second),
		runtimesettings.WithClock(clockFn),
		runtimesettings.WithInitial(map[string]string{"mode": "fallback"}),
	)
	if err != nil {
		t.Fatalf("New timeoutStore: %v", err)
	}

	// Three consecutive reads against a hung backend must hit Source.Load ONLY ONCE due to backoff.
	for i := range 3 {
		if got := timeoutStore.String("mode", ""); got != "fallback" {
			t.Fatalf("read[%d] = %q, want fallback", i, got)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("load calls after timeout backoff = %d, want 1", got)
	}

	// Explicit Invalidate() clears backoff immediately and allows fresh load.
	hang.Store(false)
	timeoutStore.Invalidate()
	if got := timeoutStore.String("mode", ""); got != "fresh" {
		t.Fatalf("post-Invalidate String = %q, want fresh", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("load calls after Invalidate = %d, want 2", got)
	}
}

func ExampleStore() {
	src := runtimesettings.NewMapSource(map[string]string{
		"max_concurrency": "250",
	})
	store, _ := runtimesettings.New(src)
	fmt.Println(store.Int("max_concurrency", 10, 1, 64))
	// Output:
	// 64
}
