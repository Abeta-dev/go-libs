// SPDX-License-Identifier: MIT

package cacheepoch_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/cacheepoch"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type hookStore struct {
	readFn       func(ctx context.Context, userID string) (uint64, uint64, error)
	bumpGlobalFn func(ctx context.Context) (uint64, error)
	bumpUserFn   func(ctx context.Context, userID string) (uint64, error)
}

func (h *hookStore) ReadEpochs(ctx context.Context, userID string) (uint64, uint64, error) {
	return h.readFn(ctx, userID)
}

func (h *hookStore) BumpGlobal(ctx context.Context) (uint64, error) {
	return h.bumpGlobalFn(ctx)
}

func (h *hookStore) BumpUser(ctx context.Context, userID string) (uint64, error) {
	return h.bumpUserFn(ctx, userID)
}

func TestNewServiceValidationAndNilSafety(t *testing.T) {
	t.Parallel()

	if _, err := cacheepoch.NewService(nil); !errors.Is(err, cacheepoch.ErrNilStore) {
		t.Fatalf("NewService(nil) err = %v, want ErrNilStore", err)
	}

	var nilSvc *cacheepoch.Service
	zeroSvc := &cacheepoch.Service{}
	ctx := context.Background()
	for _, svc := range []*cacheepoch.Service{nilSvc, zeroSvc} {
		if svc.Len() != 0 {
			t.Fatalf("uninitialized Len() = %d, want 0", svc.Len())
		}
		if _, err := svc.Epochs(ctx, "u1"); !errors.Is(err, cacheepoch.ErrNilStore) {
			t.Fatalf("uninitialized Epochs err = %v, want ErrNilStore", err)
		}
		if _, err := svc.BumpGlobal(ctx); !errors.Is(err, cacheepoch.ErrNilStore) {
			t.Fatalf("uninitialized BumpGlobal err = %v, want ErrNilStore", err)
		}
		if _, err := svc.BumpUser(ctx, "u1"); !errors.Is(err, cacheepoch.ErrNilStore) {
			t.Fatalf("uninitialized BumpUser err = %v, want ErrNilStore", err)
		}
	}

	// Negative/zero/nil options fall back to defaults without error.
	mem := cacheepoch.NewMemoryStore()
	svc, err := cacheepoch.NewService(
		mem,
		nil,
		cacheepoch.WithTTL(-time.Second),
		cacheepoch.WithMaxEntries(0),
		cacheepoch.WithMaxEntries(-10),
		cacheepoch.WithMaxInflight(0),
		cacheepoch.WithMaxInflight(-3),
		cacheepoch.WithClock(nil),
		cacheepoch.WithReadTimeout(0),
		cacheepoch.WithReadTimeout(-time.Millisecond),
		cacheepoch.WithOnError(nil),
	)
	if err != nil {
		t.Fatalf("NewService unexpected err = %v", err)
	}
	//nolint:staticcheck // SA1012: verifying nil-context normalization.
	ep, err := svc.Epochs(nil, "")
	if err != nil || ep != (cacheepoch.Epochs{}) {
		t.Fatalf("Epochs(nil, empty) = (%+v, %v), want ({0 0}, nil)", ep, err)
	}
}

func TestServiceCachingTTLAndAnonymousKeyIsolation(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	var reads atomic.Int64
	var globalVal, userVal atomic.Uint64
	globalVal.Store(1)
	userVal.Store(2)

	store := &hookStore{
		readFn: func(_ context.Context, userID string) (uint64, uint64, error) {
			reads.Add(1)
			if userID == "" {
				// Return non-zero user epoch intentionally to verify anonymous clamp to u=0.
				return globalVal.Load(), 999, nil
			}
			return globalVal.Load(), userVal.Load(), nil
		},
	}

	svc, err := cacheepoch.NewService(store,
		cacheepoch.WithTTL(3*time.Second),
		cacheepoch.WithClock(clk.Now),
	)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	ctx := context.Background()
	// Anonymous read clamps User to 0 and does not occupy per-user LRU.
	ep, err := svc.Epochs(ctx, "")
	if err != nil || ep != (cacheepoch.Epochs{Global: 1, User: 0}) {
		t.Fatalf("anonymous Epochs = (%+v, %v), want ({1 0}, nil)", ep, err)
	}
	if svc.Len() != 0 {
		t.Fatalf("anonymous read populated LRU: Len() = %d, want 0", svc.Len())
	}
	// Fresh anonymous hit avoids store.
	if ep, err := svc.Epochs(ctx, "  "); err != nil || ep != (cacheepoch.Epochs{Global: 1, User: 0}) {
		t.Fatalf("cached anonymous Epochs = (%+v, %v)", ep, err)
	}
	if reads.Load() != 1 {
		t.Fatalf("store reads = %d, want 1", reads.Load())
	}

	// Per-user miss populates LRU and serves hits within TTL.
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 1, User: 2}) {
		t.Fatalf("user Epochs = (%+v, %v), want ({1 2}, nil)", ep, err)
	}
	if svc.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", svc.Len())
	}
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 1, User: 2}) {
		t.Fatalf("cached user Epochs = (%+v, %v)", ep, err)
	}
	if reads.Load() != 2 {
		t.Fatalf("store reads = %d, want 2", reads.Load())
	}

	// Advance past TTL: fresh store values are fetched.
	globalVal.Store(3)
	userVal.Store(4)
	clk.Advance(3 * time.Second)
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 3, User: 4}) {
		t.Fatalf("post-TTL Epochs = (%+v, %v), want ({3 4}, nil)", ep, err)
	}
	if reads.Load() != 3 {
		t.Fatalf("store reads = %d, want 3", reads.Load())
	}

	// Clock stepping backward invalidates freshness rather than serving stale forever.
	globalVal.Store(5)
	userVal.Store(6)
	clk.Advance(-1 * time.Second)
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 5, User: 6}) {
		t.Fatalf("clock-rewind Epochs = (%+v, %v), want ({5 6}, nil)", ep, err)
	}

	// Global fresh while user entry is stale triggers a store refresh.
	clk.Advance(2 * time.Second)
	if _, err := svc.Epochs(ctx, ""); err != nil {
		t.Fatalf("anonymous refresh err = %v", err)
	}
	// Refresh globalAt via TTL expiry on global then BumpGlobal at t+2s, while u1 loadedAt is older.
	clk.Advance(2 * time.Second)
	globalVal.Store(7)
	userVal.Store(8)
	// BumpGlobal refreshes globalAt only; u1's loadedAt is now 4s old (> 3s TTL).
	store.bumpGlobalFn = func(context.Context) (uint64, error) { return 7, nil }
	if _, err := svc.BumpGlobal(ctx); err != nil {
		t.Fatalf("BumpGlobal err = %v", err)
	}
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 7, User: 8}) {
		t.Fatalf("stale-user-with-fresh-global Epochs = (%+v, %v), want ({7 8}, nil)", ep, err)
	}

	// Canceled context on cache miss fails fast without invoking store.
	readsBefore := reads.Load()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.Epochs(canceled, "u-new"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled miss err = %v, want context.Canceled", err)
	}
	if reads.Load() != readsBefore {
		t.Fatalf("canceled miss hit store: reads %d -> %d", readsBefore, reads.Load())
	}
}

func TestServiceZeroTTLAlwaysReads(t *testing.T) {
	t.Parallel()

	var reads atomic.Int64
	store := &hookStore{
		readFn: func(context.Context, string) (uint64, uint64, error) {
			n := uint64(reads.Add(1))
			return n, n * 10, nil
		},
	}
	svc, err := cacheepoch.NewService(store, cacheepoch.WithTTL(0))
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}
	ep1, err := svc.Epochs(context.Background(), "u1")
	if err != nil || ep1 != (cacheepoch.Epochs{Global: 1, User: 10}) {
		t.Fatalf("first Epochs = (%+v, %v)", ep1, err)
	}
	ep2, err := svc.Epochs(context.Background(), "u1")
	if err != nil || ep2 != (cacheepoch.Epochs{Global: 2, User: 20}) {
		t.Fatalf("second Epochs = (%+v, %v)", ep2, err)
	}
}

func TestServiceSingleflightStampedeCoalescing(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	var reads atomic.Int64

	store := &hookStore{
		readFn: func(_ context.Context, userID string) (uint64, uint64, error) {
			if reads.Add(1) == 1 {
				close(started)
			}
			<-release
			return 11, 22, nil
		},
	}

	svc, err := cacheepoch.NewService(store, cacheepoch.WithReadTimeout(2*time.Second))
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	const waiters = 32
	results := make([]cacheepoch.Epochs, waiters)
	errs := make([]error, waiters)

	var wg sync.WaitGroup
	// Launch leader first so all subsequent callers join the same in-flight call.
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0], errs[0] = svc.Epochs(context.Background(), "hot-user")
	}()
	<-started

	for i := 1; i < waiters; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.Epochs(context.Background(), "hot-user")
		}(i)
	}
	// Give followers a brief window to coalesce before releasing the single store call.
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if reads.Load() != 1 {
		t.Fatalf("singleflight store reads = %d, want 1", reads.Load())
	}
	for i := range waiters {
		if errs[i] != nil || results[i] != (cacheepoch.Epochs{Global: 11, User: 22}) {
			t.Fatalf("waiter %d got (%+v, %v), want ({11 22}, nil)", i, results[i], errs[i])
		}
	}
}

func TestServiceSingleflightCancellation(t *testing.T) {
	t.Parallel()

	t.Run("one_waiter_cancels_other_succeeds", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		release := make(chan struct{})
		store := &hookStore{
			readFn: func(ctx context.Context, _ string) (uint64, uint64, error) {
				close(started)
				select {
				case <-release:
					return 5, 6, nil
				case <-ctx.Done():
					return 0, 0, ctx.Err()
				}
			},
		}
		svc, err := cacheepoch.NewService(store, cacheepoch.WithReadTimeout(2*time.Second))
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		ctx1, cancel1 := context.WithCancel(context.Background())
		err1Ch := make(chan error, 1)
		go func() {
			_, err := svc.Epochs(ctx1, "u1")
			err1Ch <- err
		}()
		<-started

		res2Ch := make(chan cacheepoch.Epochs, 1)
		err2Ch := make(chan error, 1)
		go func() {
			ep, err := svc.Epochs(context.Background(), "u1")
			res2Ch <- ep
			err2Ch <- err
		}()
		time.Sleep(15 * time.Millisecond)
		cancel1()

		if err := <-err1Ch; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
		}
		close(release)
		if err := <-err2Ch; err != nil {
			t.Fatalf("surviving waiter err = %v", err)
		}
		if got := <-res2Ch; got != (cacheepoch.Epochs{Global: 5, User: 6}) {
			t.Fatalf("surviving waiter = %+v, want {5 6}", got)
		}
	})

	t.Run("all_waiters_cancel_aborts_backend_without_onError", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		readCanceled := make(chan struct{})
		var onErrCalled atomic.Int64

		store := &hookStore{
			readFn: func(ctx context.Context, _ string) (uint64, uint64, error) {
				close(started)
				<-ctx.Done()
				close(readCanceled)
				return 0, 0, ctx.Err()
			},
		}
		svc, err := cacheepoch.NewService(store,
			cacheepoch.WithReadTimeout(2*time.Second),
			cacheepoch.WithOnError(func(error) { onErrCalled.Add(1) }),
		)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := svc.Epochs(ctx, "u-cancel")
			errCh <- err
		}()
		<-started
		cancel()

		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter err = %v, want context.Canceled", err)
		}
		select {
		case <-readCanceled:
		case <-time.After(time.Second):
			t.Fatal("backend read was not canceled when all waiters left")
		}
		// Give executeRead a moment to finish cleanup.
		time.Sleep(10 * time.Millisecond)
		if onErrCalled.Load() != 0 {
			t.Fatalf("onError called %d times on waiter cancel, want 0", onErrCalled.Load())
		}
	})
}

func TestServiceTransientErrorFallbackPanicAndTimeout(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	storeErr := errors.New("backend temporarily unavailable")

	var mode atomic.Int32 // 0: ok, 1: err, 2: panic, 3: slow timeout
	var observed []error
	var obsMu sync.Mutex
	var panicHook atomic.Bool

	store := &hookStore{
		readFn: func(ctx context.Context, _ string) (uint64, uint64, error) {
			switch mode.Load() {
			case 1:
				return 0, 0, storeErr
			case 2:
				panic("boom")
			case 3:
				<-ctx.Done()
				return 0, 0, ctx.Err()
			default:
				return 3, 9, nil
			}
		},
	}

	svc, err := cacheepoch.NewService(store,
		cacheepoch.WithTTL(2*time.Second),
		cacheepoch.WithClock(clk.Now),
		cacheepoch.WithReadTimeout(30*time.Millisecond),
		cacheepoch.WithOnError(func(e error) {
			obsMu.Lock()
			observed = append(observed, e)
			obsMu.Unlock()
			if panicHook.Load() {
				panic("observer panic must be isolated")
			}
		}),
	)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	ctx := context.Background()

	// 1. Cold cache + store error returns raw error and calls onError.
	mode.Store(1)
	if _, err := svc.Epochs(ctx, "u1"); !errors.Is(err, storeErr) {
		t.Fatalf("cold error = %v, want %v", err, storeErr)
	}

	// 2. Warm cache for u1 and anonymous.
	mode.Store(0)
	ep, err := svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 3, User: 9}) {
		t.Fatalf("warm Epochs = (%+v, %v), want ({3 9}, nil)", ep, err)
	}

	// 3. Expire TTL and fail store -> falls back to last-known for u1 and anonymous.
	clk.Advance(5 * time.Second)
	mode.Store(1)
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 3, User: 9}) {
		t.Fatalf("warm u1 fallback = (%+v, %v), want ({3 9}, nil)", ep, err)
	}
	ep, err = svc.Epochs(ctx, "")
	if err != nil || ep != (cacheepoch.Epochs{Global: 3, User: 0}) {
		t.Fatalf("warm anonymous fallback = (%+v, %v), want ({3 0}, nil)", ep, err)
	}
	// Unknown user has no per-user fallback even when global is known.
	if _, err := svc.Epochs(ctx, "u-unknown"); !errors.Is(err, storeErr) {
		t.Fatalf("unknown user error = %v, want %v", err, storeErr)
	}

	// 4. Store read panic + panicking onError hook are both isolated and fall back.
	mode.Store(2)
	panicHook.Store(true)
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 3, User: 9}) {
		t.Fatalf("panic fallback = (%+v, %v), want ({3 9}, nil)", ep, err)
	}
	if _, err := svc.Epochs(ctx, "u-cold-panic"); err == nil || !strings.Contains(err.Error(), "panic: boom") {
		t.Fatalf("cold panic err = %v, want panic message", err)
	}

	// 5. ReadTimeout triggers DeadlineExceeded and falls back when warm.
	panicHook.Store(false)
	mode.Store(3)
	ep, err = svc.Epochs(ctx, "u1")
	if err != nil || ep != (cacheepoch.Epochs{Global: 3, User: 9}) {
		t.Fatalf("timeout fallback = (%+v, %v), want ({3 9}, nil)", ep, err)
	}
	if _, err := svc.Epochs(ctx, "u-cold-timeout"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cold timeout err = %v, want DeadlineExceeded", err)
	}

	obsMu.Lock()
	count := len(observed)
	obsMu.Unlock()
	if count < 7 {
		t.Fatalf("observed errors = %d, want >= 7", count)
	}
}

func TestServiceBumpGlobalAndBumpUserImmediateAndMonotonic(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	var globalSeq atomic.Uint64
	var userSeq atomic.Uint64
	var failBump atomic.Bool
	bumpErr := errors.New("write failed")

	store := &hookStore{
		readFn: func(context.Context, string) (uint64, uint64, error) {
			return globalSeq.Load(), userSeq.Load(), nil
		},
		bumpGlobalFn: func(context.Context) (uint64, error) {
			if failBump.Load() {
				return 0, bumpErr
			}
			return globalSeq.Load(), nil
		},
		bumpUserFn: func(context.Context, string) (uint64, error) {
			if failBump.Load() {
				return 0, bumpErr
			}
			return userSeq.Load(), nil
		},
	}

	svc, err := cacheepoch.NewService(store,
		cacheepoch.WithTTL(10*time.Second),
		cacheepoch.WithClock(clk.Now),
	)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}
	ctx := context.Background()

	// Seed cache with initial epochs (0, 0).
	if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep != (cacheepoch.Epochs{}) {
		t.Fatalf("initial Epochs = (%+v, %v)", ep, err)
	}

	// BumpGlobal immediately updates cached global without store read.
	globalSeq.Store(5)
	if got, err := svc.BumpGlobal(ctx); err != nil || got != 5 {
		t.Fatalf("BumpGlobal = (%d, %v), want (5, nil)", got, err)
	}
	if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep != (cacheepoch.Epochs{Global: 5, User: 0}) {
		t.Fatalf("Epochs after BumpGlobal = (%+v, %v), want ({5 0}, nil)", ep, err)
	}

	// Out-of-order smaller BumpGlobal response does not regress cached global.
	globalSeq.Store(4)
	if got, err := svc.BumpGlobal(ctx); err != nil || got != 4 {
		t.Fatalf("out-of-order BumpGlobal = (%d, %v), want (4, nil)", got, err)
	}
	if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep.Global != 5 {
		t.Fatalf("cached global regressed to %+v, want Global=5", ep)
	}

	// BumpUser updates cached user immediately and rejects empty userID.
	if _, err := svc.BumpUser(ctx, "   "); !errors.Is(err, cacheepoch.ErrEmptyUserID) {
		t.Fatalf("BumpUser(blank) err = %v, want ErrEmptyUserID", err)
	}
	userSeq.Store(3)
	if got, err := svc.BumpUser(ctx, "u1"); err != nil || got != 3 {
		t.Fatalf("BumpUser = (%d, %v), want (3, nil)", got, err)
	}
	if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep != (cacheepoch.Epochs{Global: 5, User: 3}) {
		t.Fatalf("Epochs after BumpUser = (%+v, %v), want ({5 3}, nil)", ep, err)
	}

	// Out-of-order smaller BumpUser response does not regress cached user.
	userSeq.Store(2)
	if got, err := svc.BumpUser(ctx, "u1"); err != nil || got != 2 {
		t.Fatalf("out-of-order BumpUser = (%d, %v), want (2, nil)", got, err)
	}
	if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep.User != 3 {
		t.Fatalf("cached user regressed to %+v, want User=3", ep)
	}

	// Write errors propagate raw.
	failBump.Store(true)
	if _, err := svc.BumpGlobal(ctx); !errors.Is(err, bumpErr) {
		t.Fatalf("BumpGlobal err = %v, want %v", err, bumpErr)
	}
	if _, err := svc.BumpUser(ctx, "u1"); !errors.Is(err, bumpErr) {
		t.Fatalf("BumpUser err = %v, want %v", err, bumpErr)
	}
}

func TestServiceConcurrentBumpDuringInflightRead(t *testing.T) {
	t.Parallel()

	t.Run("bump_global_and_user_beat_stale_inflight_read", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		release := make(chan struct{})
		store := &hookStore{
			readFn: func(context.Context, string) (uint64, uint64, error) {
				close(started)
				<-release
				return 1, 1, nil // stale pre-bump snapshot
			},
			bumpGlobalFn: func(context.Context) (uint64, error) { return 2, nil },
			bumpUserFn:   func(context.Context, string) (uint64, error) { return 4, nil },
		}
		svc, err := cacheepoch.NewService(store, cacheepoch.WithTTL(10*time.Second))
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		resCh := make(chan cacheepoch.Epochs, 1)
		errCh := make(chan error, 1)
		go func() {
			ep, err := svc.Epochs(context.Background(), "u1")
			resCh <- ep
			errCh <- err
		}()
		<-started

		if _, err := svc.BumpGlobal(context.Background()); err != nil {
			t.Fatalf("BumpGlobal err = %v", err)
		}
		if _, err := svc.BumpUser(context.Background(), "u1"); err != nil {
			t.Fatalf("BumpUser err = %v", err)
		}
		close(release)

		if err := <-errCh; err != nil {
			t.Fatalf("Epochs err = %v", err)
		}
		if got := <-resCh; got != (cacheepoch.Epochs{Global: 2, User: 4}) {
			t.Fatalf("inflight Epochs = %+v, want {2 4}", got)
		}
		// Cache must retain the bumped values, never overwritten by stale (1, 1).
		if got, err := svc.Epochs(context.Background(), "u1"); err != nil || got != (cacheepoch.Epochs{Global: 2, User: 4}) {
			t.Fatalf("cached Epochs = (%+v, %v), want ({2 4}, nil)", got, err)
		}
	})

	t.Run("newer_remote_global_and_evicted_invalidated_user", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		release := make(chan struct{})
		store := &hookStore{
			readFn: func(context.Context, string) (uint64, uint64, error) {
				close(started)
				<-release
				return 9, 3, nil // remote global=9 is newer than local bump=2
			},
			bumpGlobalFn: func(context.Context) (uint64, error) { return 2, nil },
			bumpUserFn:   func(_ context.Context, _ string) (uint64, error) { return 5, nil },
		}
		svc, err := cacheepoch.NewService(store,
			cacheepoch.WithTTL(10*time.Second),
			cacheepoch.WithMaxEntries(1),
		)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		resCh := make(chan cacheepoch.Epochs, 1)
		errCh := make(chan error, 1)
		go func() {
			ep, err := svc.Epochs(context.Background(), "u1")
			resCh <- ep
			errCh <- err
		}()
		<-started

		if _, err := svc.BumpGlobal(context.Background()); err != nil {
			t.Fatalf("BumpGlobal err = %v", err)
		}
		// Bump u1 (invalidating flight), then bump u2 to evict u1 from size-1 LRU.
		if _, err := svc.BumpUser(context.Background(), "u1"); err != nil {
			t.Fatalf("BumpUser(u1) err = %v", err)
		}
		if _, err := svc.BumpUser(context.Background(), "u2"); err != nil {
			t.Fatalf("BumpUser(u2) err = %v", err)
		}
		close(release)

		if err := <-errCh; err != nil {
			t.Fatalf("Epochs err = %v", err)
		}
		if got := <-resCh; got != (cacheepoch.Epochs{Global: 9, User: 5}) {
			t.Fatalf("inflight Epochs = %+v, want {9 5}", got)
		}
	})

	t.Run("lagging_replica_reads_never_regress_global_or_user_epochs", func(t *testing.T) {
		t.Parallel()

		clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		var gVal, uVal atomic.Uint64
		gVal.Store(10)
		uVal.Store(7)

		store := &hookStore{
			readFn: func(context.Context, string) (uint64, uint64, error) {
				return gVal.Load(), uVal.Load(), nil
			},
		}
		svc, err := cacheepoch.NewService(store,
			cacheepoch.WithTTL(2*time.Second),
			cacheepoch.WithClock(clk.Now),
		)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}
		ctx := context.Background()
		if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep != (cacheepoch.Epochs{Global: 10, User: 7}) {
			t.Fatalf("warm Epochs = (%+v, %v), want ({10 7}, nil)", ep, err)
		}

		// Expire TTL and simulate a lagging read replica returning smaller (8, 5).
		clk.Advance(5 * time.Second)
		gVal.Store(8)
		uVal.Store(5)
		if ep, err := svc.Epochs(ctx, "u1"); err != nil || ep != (cacheepoch.Epochs{Global: 10, User: 7}) {
			t.Fatalf("lagging replica regressed Epochs = (%+v, %v), want ({10 7}, nil)", ep, err)
		}
	})

	t.Run("max_inflight_cap_falls_back_or_fails_fast", func(t *testing.T) {
		t.Parallel()

		clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		started := make(chan struct{})
		release := make(chan struct{})
		var allowBlock atomic.Bool
		var observedErr atomic.Int64

		store := &hookStore{
			readFn: func(_ context.Context, userID string) (uint64, uint64, error) {
				if allowBlock.Load() && userID == "blocker" {
					close(started)
					<-release
				}
				return 4, 8, nil
			},
		}
		svc, err := cacheepoch.NewService(store,
			cacheepoch.WithTTL(time.Second),
			cacheepoch.WithClock(clk.Now),
			cacheepoch.WithMaxInflight(1),
			cacheepoch.WithReadTimeout(2*time.Second),
			cacheepoch.WithOnError(func(err error) {
				if errors.Is(err, cacheepoch.ErrTooManyInflight) {
					observedErr.Add(1)
				}
			}),
		)
		if err != nil {
			t.Fatalf("NewService err = %v", err)
		}

		// Warm u-warm so fallback path is exercised under saturation.
		if _, err := svc.Epochs(context.Background(), "u-warm"); err != nil {
			t.Fatalf("warm Epochs err = %v", err)
		}
		clk.Advance(5 * time.Second)
		allowBlock.Store(true)

		doneCh := make(chan error, 1)
		go func() {
			_, err := svc.Epochs(context.Background(), "blocker")
			doneCh <- err
		}()
		<-started

		// Cold key fails fast with ErrTooManyInflight.
		if _, err := svc.Epochs(context.Background(), "u-cold"); !errors.Is(err, cacheepoch.ErrTooManyInflight) {
			t.Fatalf("saturated cold Epochs err = %v, want ErrTooManyInflight", err)
		}
		// Warm key degrades gracefully to last-known epochs.
		if ep, err := svc.Epochs(context.Background(), "u-warm"); err != nil || ep != (cacheepoch.Epochs{Global: 4, User: 8}) {
			t.Fatalf("saturated warm fallback = (%+v, %v), want ({4 8}, nil)", ep, err)
		}

		close(release)
		if err := <-doneCh; err != nil {
			t.Fatalf("blocker Epochs err = %v", err)
		}
		if observedErr.Load() < 2 {
			t.Fatalf("observed ErrTooManyInflight = %d, want >= 2", observedErr.Load())
		}
	})
}

func TestServiceBoundedLRUEviction(t *testing.T) {
	t.Parallel()

	var readCounts sync.Map
	store := &hookStore{
		readFn: func(_ context.Context, userID string) (uint64, uint64, error) {
			v, _ := readCounts.LoadOrStore(userID, &atomic.Int64{})
			v.(*atomic.Int64).Add(1)
			return 1, 1, nil
		},
	}

	svc, err := cacheepoch.NewService(store,
		cacheepoch.WithTTL(time.Minute),
		cacheepoch.WithMaxEntries(3),
	)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}
	ctx := context.Background()

	// Populate u1, u2, u3 (LRU order: u3, u2, u1).
	for _, u := range []string{"u1", "u2", "u3"} {
		if _, err := svc.Epochs(ctx, u); err != nil {
			t.Fatalf("Epochs(%s) err = %v", u, err)
		}
	}
	// Promote u1 to MRU (LRU order: u1, u3, u2).
	if _, err := svc.Epochs(ctx, "u1"); err != nil {
		t.Fatalf("Epochs(u1) hit err = %v", err)
	}
	// Insert u4 -> evicts u2 (LRU order: u4, u1, u3).
	if _, err := svc.Epochs(ctx, "u4"); err != nil {
		t.Fatalf("Epochs(u4) err = %v", err)
	}
	if svc.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", svc.Len())
	}

	// u1 and u3 are still cached; u2 must miss and trigger a second read.
	if _, err := svc.Epochs(ctx, "u1"); err != nil {
		t.Fatalf("Epochs(u1) err = %v", err)
	}
	if _, err := svc.Epochs(ctx, "u3"); err != nil {
		t.Fatalf("Epochs(u3) err = %v", err)
	}
	if _, err := svc.Epochs(ctx, "u2"); err != nil {
		t.Fatalf("Epochs(u2) reload err = %v", err)
	}

	countFor := func(uid string) int64 {
		v, _ := readCounts.Load(uid)
		return v.(*atomic.Int64).Load()
	}
	if countFor("u1") != 1 || countFor("u3") != 1 {
		t.Fatalf("expected u1/u3 cache hits (reads: u1=%d, u3=%d)", countFor("u1"), countFor("u3"))
	}
	if countFor("u2") != 2 {
		t.Fatalf("expected u2 eviction + reload, got reads=%d, want 2", countFor("u2"))
	}
}

func TestServiceHighConcurrencyRace(t *testing.T) {
	t.Parallel()

	mem := cacheepoch.NewMemoryStore()
	svc, err := cacheepoch.NewService(mem,
		cacheepoch.WithTTL(2*time.Millisecond),
		cacheepoch.WithMaxEntries(8),
		cacheepoch.WithReadTimeout(time.Second),
	)
	if err != nil {
		t.Fatalf("NewService err = %v", err)
	}

	ctx := context.Background()
	const workers = 16
	const iters = 40
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iters {
				uid := fmt.Sprintf("user-%d", (id+i)%16)
				switch (id + i) % 4 {
				case 0:
					if _, err := svc.BumpGlobal(ctx); err != nil {
						t.Errorf("BumpGlobal err: %v", err)
					}
				case 1:
					if _, err := svc.BumpUser(ctx, uid); err != nil {
						t.Errorf("BumpUser err: %v", err)
					}
				case 2:
					if _, err := svc.Epochs(ctx, ""); err != nil {
						t.Errorf("Epochs(anon) err: %v", err)
					}
				default:
					if _, err := svc.Epochs(ctx, uid); err != nil {
						t.Errorf("Epochs(%s) err: %v", uid, err)
					}
				}
				if n := svc.Len(); n > 8 {
					t.Errorf("LRU exceeded maxEntries: %d > 8", n)
				}
			}
		}(w)
	}
	wg.Wait()
}
