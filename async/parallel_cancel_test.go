// SPDX-License-Identifier: MIT

package async_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/async"
)

func TestParallelLimit_WaitsForStartedTasksOnCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	var finished atomic.Int32
	started := make(chan struct{})
	slow := func(context.Context) error {
		close(started)
		time.Sleep(50 * time.Millisecond) // ignores ctx on purpose: a task that is slow to stop
		finished.Add(1)
		return nil
	}
	blocked := func(context.Context) error { return nil }

	go func() {
		<-started
		cancel()
	}()
	err := async.ParallelLimit(ctx, 1, slow, blocked, blocked)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if finished.Load() != 1 {
		t.Fatal("ParallelLimit returned before the started task finished")
	}
}

func TestParallel_FirstErrorCancelsSiblings(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	var sawCancel atomic.Bool
	started := make(chan struct{})
	sibling := func(ctx context.Context) error {
		close(started)
		select {
		case <-ctx.Done():
			sawCancel.Store(true)
			return ctx.Err()
		case <-time.After(2 * time.Second):
			return nil
		}
	}
	failing := func(context.Context) error {
		<-started
		return boom
	}

	start := time.Now()
	err := async.Parallel(context.Background(), sibling, failing)
	if !errors.Is(err, boom) {
		t.Fatalf("expected the task error, got %v", err)
	}
	if !sawCancel.Load() || time.Since(start) > time.Second {
		t.Fatalf("sibling was not cancelled promptly (cancelled=%v, took %v)", sawCancel.Load(), time.Since(start))
	}
}

func TestParallelLimit_StopsStartingTasksAfterError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	var ran atomic.Int32
	failing := func(context.Context) error { ran.Add(1); return boom }
	later := func(context.Context) error { ran.Add(1); return nil }

	err := async.ParallelLimit(context.Background(), 1, failing, later, later, later, later)
	if !errors.Is(err, boom) {
		t.Fatalf("expected the task error, got %v", err)
	}
	// With concurrency 1 at most one more task can be in flight when the error lands.
	if n := ran.Load(); n > 2 {
		t.Fatalf("expected dispatch to stop after the error, %d tasks ran", n)
	}
}

func TestParallel_PanicCancelsSiblings(t *testing.T) {
	t.Parallel()

	var sawCancel atomic.Bool
	started := make(chan struct{})
	err := async.Parallel(context.Background(),
		func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			sawCancel.Store(true)
			return nil
		},
		func(context.Context) error {
			// Panic only once the sibling is running; if the panic ran first the
			// sibling would (correctly) be skipped and never observe the cancel.
			<-started
			panic("kaboom")
		},
	)
	if err == nil || !sawCancel.Load() {
		t.Fatalf("expected panic error and cancelled sibling, got err=%v cancelled=%v", err, sawCancel.Load())
	}
}

func TestParallelLimit_PreCanceledContextStartsZeroTasks(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var ran atomic.Int32
	task := func(context.Context) error { ran.Add(1); return nil }

	err := async.ParallelLimit(ctx, 8, task, task, task, task)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if ran.Load() != 0 {
		t.Fatalf("expected 0 tasks to start on pre-canceled ctx, got %d", ran.Load())
	}
}
