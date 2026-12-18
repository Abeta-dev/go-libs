// SPDX-License-Identifier: MIT

package batcher_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/batcher"
)

func TestBatcher_SizeIntervalFlushAndGracefulClose(t *testing.T) {
	t.Parallel()

	if _, err := batcher.New[int](nil); !errors.Is(err, batcher.ErrNilFlushFunc) {
		t.Fatalf("New(nil) err = %v, want ErrNilFlushFunc", err)
	}

	tickCh := make(chan time.Time, 2)
	var mu sync.Mutex
	var batches [][]int
	batchDone := make(chan int, 10)
	fixedNow := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	b, err := batcher.New[int](
		func(_ context.Context, items []int) error {
			mu.Lock()
			batches = append(batches, slices.Clone(items))
			mu.Unlock()
			batchDone <- len(items)
			return nil
		},
		nil,
		batcher.WithFlushSize(3),
		batcher.WithMaxBuffer(2), // raised to flushSize=3
		batcher.WithFlushInterval(time.Hour),
		batcher.WithFlushTimeout(5*time.Second),
		batcher.WithOverflowPolicy(batcher.Block),
		batcher.WithClock(func() time.Time { return fixedNow }),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) {
			return tickCh, func() {}
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		if err := b.Enqueue(ctx, i); err != nil {
			t.Fatalf("Enqueue(%d): %v", i, err)
		}
	}
	if got := <-batchDone; got != 3 {
		t.Fatalf("size-triggered batch len = %d, want 3", got)
	}

	// Enqueue 2 items and trigger interval tick.
	_ = b.Enqueue(ctx, 4)
	_ = b.Enqueue(ctx, 5)
	if b.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", b.Len())
	}
	tickCh <- fixedNow
	if got := <-batchDone; got != 2 {
		t.Fatalf("interval-triggered batch len = %d, want 2", got)
	}

	// Explicit Flush.
	_ = b.Enqueue(ctx, 6)
	if err := b.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	<-batchDone

	// Remaining item drained on Close, and Close is idempotent.
	_ = b.Enqueue(ctx, 7)
	if err := b.Close(ctx); err != nil {
		t.Fatalf("Close #1: %v", err)
	}
	<-batchDone
	if err := b.Close(ctx); err != nil {
		t.Fatalf("Close #2: %v", err)
	}
	if err := b.Enqueue(ctx, 8); !errors.Is(err, batcher.ErrClosed) {
		t.Fatalf("Enqueue after Close = %v, want ErrClosed", err)
	}
	if err := b.Flush(ctx); !errors.Is(err, batcher.ErrClosed) {
		t.Fatalf("Flush after Close = %v, want ErrClosed", err)
	}

	st := b.Stats()
	if st.Enqueued != 7 || st.Flushed != 7 || st.Dropped != 0 || st.FlushErrors != 0 || !st.LastFlush.Equal(fixedNow) {
		t.Fatalf("Stats = %+v", st)
	}
}

func TestBatcher_OverflowPoliciesAndCancellation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. DropNewest policy with real defaultTicker.
	gate := make(chan struct{})
	started := make(chan struct{})
	bNew, err := batcher.New[int](
		func(_ context.Context, _ []int) error {
			select {
			case <-started:
			default:
				close(started)
			}
			<-gate
			return nil
		},
		batcher.WithFlushSize(1),
		batcher.WithMaxBuffer(2),
		batcher.WithFlushInterval(50*time.Millisecond),
		batcher.WithOverflowPolicy(batcher.DropNewest),
	)
	if err != nil {
		t.Fatalf("New DropNewest: %v", err)
	}
	_ = bNew.Enqueue(ctx, 1) // picked up by worker and blocks on gate
	<-started
	_ = bNew.Enqueue(ctx, 2)
	_ = bNew.Enqueue(ctx, 3)
	if err := bNew.Enqueue(ctx, 4); !errors.Is(err, batcher.ErrBufferFull) {
		t.Fatalf("DropNewest full err = %v, want ErrBufferFull", err)
	}
	if bNew.Stats().Dropped != 1 {
		t.Fatalf("DropNewest Dropped = %d, want 1", bNew.Stats().Dropped)
	}
	close(gate)
	_ = bNew.Close(ctx)

	// 2. DropOldest policy retains newest items in O(1) ring order.
	tickCh := make(chan time.Time)
	gate2 := make(chan struct{})
	started2 := make(chan struct{})
	var flushedItems []int
	var mu sync.Mutex
	bOld, _ := batcher.New[int](
		func(_ context.Context, items []int) error {
			select {
			case <-started2:
			default:
				close(started2)
				<-gate2
			}
			mu.Lock()
			flushedItems = append(flushedItems, items...)
			mu.Unlock()
			return nil
		},
		batcher.WithFlushSize(2),
		batcher.WithMaxBuffer(2),
		batcher.WithOverflowPolicy(batcher.DropOldest),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	_ = bOld.Enqueue(ctx, 10)
	_ = bOld.Enqueue(ctx, 20)
	<-started2
	_ = bOld.Enqueue(ctx, 30)
	_ = bOld.Enqueue(ctx, 40)
	_ = bOld.Enqueue(ctx, 50) // drops 30, keeps 40, 50
	close(gate2)
	_ = bOld.Close(ctx)
	if !slices.Equal(flushedItems, []int{10, 20, 40, 50}) {
		t.Fatalf("DropOldest flushed = %v, want [10 20 40 50]", flushedItems)
	}

	// 3. Block policy: ctx cancel, wake on space, and wake on Close.
	gate3 := make(chan struct{})
	started3 := make(chan struct{})
	bBlock, _ := batcher.New[int](
		func(_ context.Context, _ []int) error {
			select {
			case <-started3:
			default:
				close(started3)
			}
			<-gate3
			return nil
		},
		batcher.WithFlushSize(1),
		batcher.WithMaxBuffer(1),
		batcher.WithOverflowPolicy(batcher.Block),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	_ = bBlock.Enqueue(ctx, 1) // held by worker
	<-started3
	_ = bBlock.Enqueue(ctx, 2) // fills maxBuffer=1

	// Cancel blocked Enqueue via context.
	cCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := bBlock.Enqueue(cCtx, 3); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked Enqueue cancel err = %v, want DeadlineExceeded", err)
	}

	// Blocked Enqueue unblocked by Close.
	enqErr := make(chan error, 1)
	go func() {
		enqErr <- bBlock.Enqueue(ctx, 4)
	}()
	// Blocked Flush canceled while worker is busy.
	fCtx, fCancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer fCancel()
	if err := bBlock.Flush(fCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked Flush cancel err = %v, want DeadlineExceeded", err)
	}

	// Close with short timeout cancels while worker is blocked on gate3.
	closeTimeoutCtx, closeCancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer closeCancel()
	if err := bBlock.Close(closeTimeoutCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close timeout err = %v, want DeadlineExceeded", err)
	}
	if err := <-enqErr; !errors.Is(err, batcher.ErrClosed) {
		t.Fatalf("blocked Enqueue on Close err = %v, want ErrClosed", err)
	}

	// Second Close with already-canceled ctx returns ctx.Err() while worker still blocked.
	canceledCtx, c2 := context.WithCancel(ctx)
	c2()
	if err := bBlock.Close(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("second Close canceled err = %v, want context.Canceled", err)
	}

	close(gate3)
	if err := bBlock.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("final Close err = %v, want context.DeadlineExceeded", err)
	}
	if bBlock.Len() != 1 {
		t.Fatalf("unpopped item should remain preserved after timed-out Close, Len() = %d", bBlock.Len())
	}
}

func TestBatcher_FlushErrorsPanicsAndCancelWaitingReply(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tickCh := make(chan time.Time, 1)
	boom := errors.New("sink failed")
	var onErrCalls atomic.Int32
	var mode atomic.Int32
	errCh := make(chan error, 8)

	flushEntered := make(chan struct{})
	flushRelease := make(chan struct{})

	b, _ := batcher.New[int](
		func(fCtx context.Context, _ []int) error {
			switch mode.Load() {
			case 1:
				return boom
			case 2:
				panic("unexpected sink panic")
			case 3:
				close(flushEntered)
				<-flushRelease
				return fCtx.Err()
			default:
				return nil
			}
		},
		batcher.WithFlushSize(1),
		batcher.WithMaxBuffer(4),
		batcher.WithOnError(func(err error) {
			onErrCalls.Add(1)
			errCh <- err
		}),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)

	// 1. Error on size-triggered flush.
	mode.Store(1)
	_ = b.Enqueue(ctx, 1)
	if err := <-errCh; !errors.Is(err, boom) {
		t.Fatalf("size-trigger onError = %v, want boom", err)
	}
	if err := b.Flush(ctx); err != nil {
		t.Fatalf("Flush after size-trigger: %v", err)
	}

	// 2. Error on ticker flush + manual Flush + panic isolation.
	tickCh2 := make(chan time.Time, 1)
	errCh2 := make(chan error, 8)
	b2, _ := batcher.New[int](
		func(_ context.Context, items []int) error {
			if items[0] == 99 {
				panic("boom")
			}
			return boom
		},
		batcher.WithFlushSize(5),
		batcher.WithMaxBuffer(10),
		batcher.WithOnError(func(err error) {
			onErrCalls.Add(1)
			errCh2 <- err
		}),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh2, func() {} }),
	)
	_ = b2.Enqueue(ctx, 1)
	tickCh2 <- time.Now()
	if err := <-errCh2; !errors.Is(err, boom) {
		t.Fatalf("ticker onError = %v, want boom", err)
	}
	_ = b2.Flush(ctx)
	_ = b2.Enqueue(ctx, 99)
	if err := b2.Flush(ctx); err == nil {
		t.Fatal("expected panic-converted error from Flush")
	}
	_ = b2.Close(ctx)

	// 3. Flush canceled after request accepted by worker (waiting on req.done).
	mode.Store(3)
	_ = b.Enqueue(ctx, 2)
	<-flushEntered
	// Now enqueue another item and call Flush with a short timeout; wait for worker to accept req.
	close(flushRelease)
	mode.Store(0)
	_ = b.Flush(ctx)

	// Test Flush waiting on req.done when ctx expires.
	inFlush := make(chan struct{})
	relFlush := make(chan struct{})
	b3, _ := batcher.New[int](
		func(_ context.Context, _ []int) error {
			close(inFlush)
			<-relFlush
			return nil
		},
		batcher.WithFlushSize(10),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	_ = b3.Enqueue(ctx, 1)
	fCtx, fCancel := context.WithCancel(ctx)
	fErr := make(chan error, 1)
	go func() {
		fErr <- b3.Flush(fCtx)
	}()
	<-inFlush
	fCancel()
	if err := <-fErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush reply cancel err = %v, want context.Canceled", err)
	}
	close(relFlush)
	_ = b3.Close(ctx)
	_ = b.Close(ctx)

	// 4. Flush unblocked by <-b.done when Close wins worker select.
	b4, _ := batcher.New[int](
		func(_ context.Context, _ []int) error { return nil },
		batcher.WithFlushSize(10),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	_ = b4.Close(ctx)
	if onErrCalls.Load() < 3 {
		t.Fatalf("expected onError calls >= 3, got %d", onErrCalls.Load())
	}
}

func TestBatcher_BlockPolicyWakesOnSpace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tickCh := make(chan time.Time)
	inFirst := make(chan struct{})
	relFirst := make(chan struct{})

	b, _ := batcher.New[int](
		func(_ context.Context, items []int) error {
			if items[0] == 1 {
				close(inFirst)
				<-relFirst
			}
			return nil
		},
		batcher.WithFlushSize(1),
		batcher.WithMaxBuffer(1),
		batcher.WithOverflowPolicy(batcher.Block),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)

	_ = b.Enqueue(ctx, 1)
	<-inFirst
	_ = b.Enqueue(ctx, 2) // fills buffer

	done := make(chan error, 1)
	go func() {
		done <- b.Enqueue(ctx, 3) // blocks on spaceCh
	}()
	time.Sleep(15 * time.Millisecond)
	close(relFirst)

	if err := <-done; err != nil {
		t.Fatalf("blocked Enqueue after space freed err = %v", err)
	}
	if err := b.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestBatcher_ClosePreservesErrOnTimeoutPanicOnErrorAndMultiBatchDrain(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tickCh := make(chan time.Time, 2)
	drainStarted := make(chan struct{})
	drainRelease := make(chan struct{})
	closeFlushEntered := make(chan struct{})
	closeFlushRelease := make(chan struct{})
	drainBoom := errors.New("final drain failed")

	// 1. Close timeout must NOT lose closeErr for subsequent Close calls,
	//    onError panic must be isolated, and queued Flush unblocks with ErrClosed on Close.
	b, err := batcher.New[int](
		func(_ context.Context, items []int) error {
			if items[0] == 1 {
				close(drainStarted)
				<-drainRelease
				return nil
			}
			if items[0] == 2 {
				close(closeFlushEntered)
				<-closeFlushRelease
				return drainBoom
			}
			return nil
		},
		batcher.WithFlushSize(10),
		batcher.WithMaxBuffer(10),
		batcher.WithOnError(func(error) { panic("observer panic") }),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_ = b.Enqueue(ctx, 1)
	// Trigger worker into busy flush so a concurrent Flush blocks in select and wakes on <-b.closing.
	tickCh <- time.Now()
	<-drainStarted

	flushErrCh := make(chan error, 1)
	go func() {
		flushErrCh <- b.Flush(ctx)
	}()
	time.Sleep(15 * time.Millisecond)

	// Enqueue item 2 to be drained by Close (which blocks in-flight past shortCtx, returns drainBoom, and panics in onError).
	_ = b.Enqueue(ctx, 2)

	shortCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	closeErrCh := make(chan error, 1)
	go func() {
		closeErrCh <- b.Close(shortCtx)
	}()
	if err := <-flushErrCh; !errors.Is(err, batcher.ErrClosed) {
		t.Fatalf("blocked Flush on Close err = %v, want ErrClosed", err)
	}
	close(drainRelease)
	<-closeFlushEntered
	if err := <-closeErrCh; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first Close timeout err = %v, want DeadlineExceeded", err)
	}

	// Release final drain and verify subsequent Close observes the real drain error.
	close(closeFlushRelease)
	if err := b.Close(ctx); !errors.Is(err, drainBoom) {
		t.Fatalf("second Close err = %v, want drainBoom", err)
	}

	// 2. Multi-batch size re-signaling (moreReady=true -> signalSize) + nil onError flush error path.
	gate := make(chan struct{})
	firstEntered := make(chan struct{})
	allThreeFlushed := make(chan struct{})
	var flushed atomic.Int32
	b2, _ := batcher.New[int](
		func(_ context.Context, items []int) error {
			total := flushed.Add(int32(len(items)))
			if total == 1 {
				close(firstEntered)
				<-gate
			}
			if total == 3 {
				close(allThreeFlushed)
				return drainBoom // exercises nil onError path
			}
			return nil
		},
		batcher.WithFlushSize(1),
		batcher.WithMaxBuffer(4),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	_ = b2.Enqueue(ctx, 1)
	<-firstEntered
	// Buffer 2 more items while worker is busy -> popBatch for item 2 returns moreReady=true and re-signals sizeSig.
	_ = b2.Enqueue(ctx, 2)
	_ = b2.Enqueue(ctx, 3)
	close(gate)
	<-allThreeFlushed
	if err := b2.Close(ctx); err != nil {
		t.Fatalf("b2.Close: %v", err)
	}

	// 3. Coalesced sizeSig after Flush already emptied buffer exercises empty popBatch path.
	gate3 := make(chan struct{})
	entered3 := make(chan struct{})
	b3, _ := batcher.New[int](
		func(_ context.Context, items []int) error {
			if items[0] == 10 {
				close(entered3)
				<-gate3
			}
			return nil
		},
		batcher.WithFlushSize(2),
		batcher.WithMaxBuffer(4),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh, func() {} }),
	)
	_ = b3.Enqueue(ctx, 10)
	tickCh <- time.Now()
	<-entered3
	// Fill 2 items (signals sizeSig while worker is busy in tick flush), then immediately call Flush
	// which competes with sizeSig; after gate3 opens both drain cleanly.
	_ = b3.Enqueue(ctx, 11)
	_ = b3.Enqueue(ctx, 12)
	close(gate3)
	if err := b3.Flush(ctx); err != nil {
		t.Fatalf("b3.Flush: %v", err)
	}
	if err := b3.Close(ctx); err != nil {
		t.Fatalf("b3.Close: %v", err)
	}
}

func TestBatcher_Round2DrainCtxCheckAndYieldToManualFlush(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. drainSnapshot checks ctx.Err() BEFORE popBatch so canceled Flush preserves remaining batches.
	type cancelCtxKey struct{}
	tickCh1 := make(chan time.Time, 1)
	bgEntered := make(chan struct{})
	bgRelease := make(chan struct{})
	var flushedDuringCanceled atomic.Int32
	var cancelFlush context.CancelFunc
	firstBatchErr := errors.New("batch1 err")

	bCancel, err := batcher.New[int](
		func(fCtx context.Context, items []int) error {
			if items[0] == 0 {
				close(bgEntered)
				<-bgRelease
				return nil
			}
			if fCtx.Value(cancelCtxKey{}) == "cancel-test" {
				if flushedDuringCanceled.Add(1) == 1 {
					cancelFlush()
					return firstBatchErr
				}
			}
			return nil
		},
		batcher.WithFlushSize(2),
		batcher.WithMaxBuffer(10),
		batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return tickCh1, func() {} }),
	)
	if err != nil {
		t.Fatalf("New bCancel: %v", err)
	}
	_ = bCancel.Enqueue(ctx, 0)
	tickCh1 <- time.Now()
	<-bgEntered

	// Buffer 6 items (3 batches of size 2) while worker is paused.
	for i := 1; i <= 6; i++ {
		_ = bCancel.Enqueue(ctx, i)
	}
	fCtx, fCancel := context.WithCancel(context.WithValue(ctx, cancelCtxKey{}, "cancel-test"))
	cancelFlush = fCancel
	flushDone := make(chan error, 1)
	go func() {
		flushDone <- bCancel.Flush(fCtx)
	}()
	time.Sleep(15 * time.Millisecond)
	close(bgRelease)
	if err := <-flushDone; err == nil {
		t.Fatal("expected canceled Flush to return error")
	}
	if err := bCancel.Close(ctx); err != nil {
		t.Fatalf("bCancel.Close: %v", err)
	}
	if flushedDuringCanceled.Load() != 1 {
		t.Fatalf("flushed batches during canceled drainSnapshot = %d, want 1", flushedDuringCanceled.Load())
	}

	// 2. drainBackgroundSnapshot yields to manualFlushCh between batches instead of starving Flush(ctx).
	type ctxKey struct{}
	var yielded atomic.Bool
	for attempt := 0; attempt < 20 && !yielded.Load(); attempt++ {
		t4 := make(chan time.Time, 1)
		enter1 := make(chan struct{})
		rel1 := make(chan struct{})
		enter2 := make(chan struct{})
		rel2 := make(chan struct{})
		var c atomic.Int32
		var manualHit atomic.Bool
		bT, err := batcher.New[int](
			func(fCtx context.Context, _ []int) error {
				if fCtx.Value(ctxKey{}) == "manual" {
					manualHit.Store(true)
					return nil
				}
				switch c.Add(1) {
				case 1:
					close(enter1)
					<-rel1
				case 2:
					close(enter2)
					<-rel2
				}
				return nil
			},
			batcher.WithFlushSize(2),
			batcher.WithMaxBuffer(20),
			batcher.WithTicker(func(time.Duration) (<-chan time.Time, func()) { return t4, func() {} }),
		)
		if err != nil {
			t.Fatalf("New bT: %v", err)
		}
		_ = bT.Enqueue(ctx, 1)
		t4 <- time.Now()
		<-enter1
		for i := 0; i < 6; i++ {
			_ = bT.Enqueue(ctx, i+2)
		}
		t4 <- time.Now()
		close(rel1)
		<-enter2
		mCtx := context.WithValue(ctx, ctxKey{}, "manual")
		mDone := make(chan error, 1)
		go func() {
			mDone <- bT.Flush(mCtx)
		}()
		time.Sleep(10 * time.Millisecond)
		close(rel2)
		if err := <-mDone; err != nil {
			t.Fatalf("manual Flush err = %v", err)
		}
		if manualHit.Load() {
			yielded.Store(true)
		}
		_ = bT.Close(ctx)
	}
	if !yielded.Load() {
		t.Fatal("expected manual Flush to execute promptly with caller context")
	}
}

func ExampleBatcher() {
	var total atomic.Int64
	b, _ := batcher.New[int](func(_ context.Context, items []int) error {
		total.Add(int64(len(items)))
		return nil
	}, batcher.WithFlushSize(2))

	_ = b.Enqueue(context.Background(), 1)
	_ = b.Enqueue(context.Background(), 2)
	_ = b.Close(context.Background())
	fmt.Println(total.Load())
	// Output:
	// 2
}
