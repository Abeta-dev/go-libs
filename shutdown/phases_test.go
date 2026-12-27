// SPDX-License-Identifier: MIT

package shutdown_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/shutdown"
)

func TestManager_PhasesRunInOrder(t *testing.T) {
	t.Parallel()

	mgr := shutdown.New(time.Second)
	var mu sync.Mutex
	var order []string
	record := func(name string, delay time.Duration) func(context.Context) error {
		return func(context.Context) error {
			time.Sleep(delay)
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			return nil
		}
	}

	// Registered in the "wrong" order on purpose; phases must reorder them.
	mgr.RegisterPhase(shutdown.PhaseResources, "db", record("db", 0))
	mgr.Register("workers", record("workers", 20*time.Millisecond))
	mgr.RegisterPhase(shutdown.PhaseIngress, "http", record("http", 40*time.Millisecond))
	mgr.RegisterPhase(shutdown.PhaseResources, "cache", record("cache", 0))

	if err := mgr.Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(order) != 4 || order[0] != "http" || order[1] != "workers" {
		t.Fatalf("order = %v, want http, workers, then db/cache", order)
	}
	if rest := strings.Join(order[2:], ","); rest != "db,cache" && rest != "cache,db" {
		t.Fatalf("resources phase = %v", order[2:])
	}
}

func TestManager_SamePhaseRunsConcurrently(t *testing.T) {
	t.Parallel()

	mgr := shutdown.New(time.Second)
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	for _, name := range []string{"a", "b"} {
		mgr.Register(name, func(context.Context) error {
			started <- struct{}{}
			<-release
			return nil
		})
	}
	go func() {
		<-started
		<-started
		close(release) // only reached if both hooks run at the same time
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := mgr.Execute(ctx); err != nil {
		t.Fatalf("hooks in one phase should run concurrently: %v", err)
	}
}

func TestManager_ErrorsNameTheHook(t *testing.T) {
	t.Parallel()

	mgr := shutdown.New(time.Second)
	sentinel := errors.New("flush failed")
	mgr.Register("batcher", func(context.Context) error { return sentinel })

	err := mgr.Execute(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}
	if !strings.Contains(err.Error(), `shutdown hook "batcher"`) {
		t.Fatalf("err = %q, want hook name", err)
	}
}

func TestManager_DeadlineSkipsLaterPhases(t *testing.T) {
	t.Parallel()

	mgr := shutdown.New(time.Second)
	var dbRan bool
	mgr.RegisterPhase(shutdown.PhaseIngress, "http", func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	mgr.RegisterPhase(shutdown.PhaseResources, "db", func(context.Context) error {
		dbRan = true
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := mgr.Execute(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), `skipped hooks ["db"]`) {
		t.Fatalf("err = %q, want skipped hook named", err)
	}
	if dbRan {
		t.Fatal("later phase ran after the deadline")
	}
}

func TestManager_DeadlineInLastPhaseNamesNoSkips(t *testing.T) {
	t.Parallel()

	mgr := shutdown.New(time.Second)
	mgr.Register("slow", func(ctx context.Context) error {
		<-ctx.Done()
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := mgr.Execute(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "skipped") {
		t.Fatalf("err = %v", err)
	}
}

func TestManager_ExtremePhaseValuesDoNotOverflow(t *testing.T) {
	t.Parallel()

	mgr := shutdown.New(time.Second)
	var order []string
	mgr.RegisterPhase(math.MaxInt, "last", func(context.Context) error {
		order = append(order, "last")
		return nil
	})
	mgr.RegisterPhase(math.MinInt, "first", func(context.Context) error {
		order = append(order, "first")
		return nil
	})
	if err := mgr.Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "first,last" {
		t.Fatalf("order = %v, want [first last]", order)
	}
}
