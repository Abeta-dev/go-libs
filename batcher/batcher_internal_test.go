// SPDX-License-Identifier: MIT

package batcher

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestDrainBackgroundSnapshot_YieldsToManualFlush(t *testing.T) {
	t.Parallel()

	type ctxKey struct{}
	batch1Entered := make(chan struct{})
	batch1Release := make(chan struct{})
	var bgBatches atomic.Int32
	var manualBatches atomic.Int32

	b := &Batcher[int]{
		flush: func(ctx context.Context, _ []int) error {
			if ctx.Value(ctxKey{}) == "manual" {
				manualBatches.Add(1)
				return nil
			}
			if bgBatches.Add(1) == 1 {
				close(batch1Entered)
				<-batch1Release
			}
			return nil
		},
		flushSize:     2,
		maxBuffer:     10,
		flushTimeout:  5 * time.Second,
		nowFn:         time.Now,
		buf:           make([]int, 10),
		closing:       make(chan struct{}),
		done:          make(chan struct{}),
		sizeSig:       make(chan struct{}, 1),
		manualFlushCh: make(chan flushRequest),
		closeCh:       make(chan flushRequest, 1),
	}

	// Pre-fill 6 items (3 batches of size 2) in the ring buffer.
	b.mu.Lock()
	for i := 1; i <= 6; i++ {
		b.pushLocked(i)
	}
	b.mu.Unlock()

	bgDone := make(chan error, 1)
	go func() {
		bgDone <- b.drainBackgroundSnapshot()
	}()

	<-batch1Entered

	// While background snapshot is flushing batch 1, issue an explicit Flush.
	manualCtx := context.WithValue(context.Background(), ctxKey{}, "manual")
	manualDone := make(chan error, 1)
	go func() {
		manualDone <- b.Flush(manualCtx)
	}()

	// Wait briefly until Flush is waiting on manualFlushCh, then release batch 1.
	time.Sleep(15 * time.Millisecond)
	close(batch1Release)

	if err := <-manualDone; err != nil {
		t.Fatalf("manual Flush err = %v", err)
	}
	if err := <-bgDone; err != nil {
		t.Fatalf("drainBackgroundSnapshot err = %v", err)
	}
	if bgBatches.Load() != 1 {
		t.Fatalf("background batches = %d, want 1 (should have yielded to manualFlushCh)", bgBatches.Load())
	}
	if manualBatches.Load() != 2 {
		t.Fatalf("manual batches = %d, want 2 (remaining 4 items)", manualBatches.Load())
	}
}
