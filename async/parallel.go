// SPDX-License-Identifier: MIT

package async

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
)

// Task represents a unit of work that can be executed concurrently in a goroutine.
type Task func(ctx context.Context) error

// group tracks the first failure of a fan-out and cancels its shared context so
// sibling tasks stop early (errgroup semantics).
type group struct {
	cancel   context.CancelFunc
	once     sync.Once
	firstErr error
}

func (g *group) fail(err error) {
	g.once.Do(func() {
		g.firstErr = err
		g.cancel()
	})
}

func (g *group) run(ctx context.Context, t Task, panicMsg string) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error(panicMsg,
				"panic", r,
				"stack", string(debug.Stack()),
			)
			g.fail(fmt.Errorf("task panicked: %v", r))
		}
	}()

	if err := ctx.Err(); err != nil {
		g.fail(err)
		return
	}
	if err := t(ctx); err != nil {
		g.fail(err)
	}
}

// Parallel executes all provided tasks concurrently in separate goroutines.
// It waits for all tasks to complete and returns the first error encountered (if any).
// The first error or recovered panic cancels the context passed to the remaining
// tasks so they can stop early; it is the error returned. If ctx is cancelled or
// times out, running tasks observe the cancellation.
func Parallel(ctx context.Context, tasks ...Task) error {
	if len(tasks) == 0 {
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := &group{cancel: cancel}

	var wg sync.WaitGroup
	for _, task := range tasks {
		if task == nil {
			continue
		}
		wg.Add(1)
		go func(t Task) {
			defer wg.Done()
			g.run(ctx, t, "parallel task panic recovered")
		}(task)
	}

	wg.Wait()
	return g.firstErr
}

// ParallelLimit executes tasks concurrently with a maximum worker concurrency limit.
// This prevents resource or database connection pool exhaustion while executing batch tasks in parallel.
// The first error or recovered panic cancels the context passed to running tasks and
// stops further tasks from starting. ParallelLimit always waits for every started task
// to return before it returns, including when ctx is cancelled.
func ParallelLimit(ctx context.Context, concurrency int, tasks ...Task) error {
	if len(tasks) == 0 {
		return nil
	}
	if concurrency <= 0 {
		concurrency = 10
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := &group{cancel: cancel}

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

dispatch:
	for _, task := range tasks {
		if task == nil {
			continue
		}

		if err := ctx.Err(); err != nil {
			g.fail(err)
			break dispatch
		}

		select {
		case <-ctx.Done():
			g.fail(ctx.Err())
			break dispatch
		case sem <- struct{}{}:
		}

		wg.Add(1)
		go func(t Task) {
			defer wg.Done()
			defer func() { <-sem }()
			g.run(ctx, t, "parallel limit task panic recovered")
		}(task)
	}

	wg.Wait()
	return g.firstErr
}
