// SPDX-License-Identifier: MIT

// Package shutdown provides graceful shutdown management for microservices and background workers.
package shutdown

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"
)

// Shutdown phases. Hooks run phase by phase in ascending order; hooks that share
// a phase run concurrently. Any int is a valid phase, so services can slot hooks
// between these.
const (
	// PhaseIngress is for hooks that stop new work arriving: flipping readiness
	// probes, http.Server.Shutdown, queue consumers.
	PhaseIngress = -100
	// PhaseDefault is the phase used by Register: worker pools, batchers and
	// other in-flight work that still needs shared resources to drain.
	PhaseDefault = 0
	// PhaseResources is for hooks that close shared resources once nothing uses
	// them any more: database pools, caches, telemetry exporters.
	PhaseResources = 100
)

// Hook represents a registered callback to execute during shutdown.
type Hook struct {
	Name  string
	Exec  func(ctx context.Context) error
	Phase int
}

// Manager orchestrates graceful shutdown in ordered phases.
type Manager struct {
	hooks   []Hook
	mu      sync.Mutex
	timeout time.Duration
}

// New creates a graceful shutdown manager bounded by a global timeout.
func New(timeout time.Duration) *Manager {
	return &Manager{timeout: timeout}
}

// Register adds a teardown hook in PhaseDefault.
func (m *Manager) Register(name string, exec func(ctx context.Context) error) {
	m.RegisterPhase(PhaseDefault, name, exec)
}

// RegisterPhase adds a teardown hook that runs in the given phase. Lower phases
// finish before higher phases start, so register the HTTP server in PhaseIngress
// and database pools in PhaseResources to keep the server draining requests
// while the pools are still open.
func (m *Manager) RegisterPhase(phase int, name string, exec func(ctx context.Context) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hooks = append(m.hooks, Hook{Name: name, Exec: exec, Phase: phase})
}

// Execute runs the registered hooks phase by phase (ascending), with the hooks of
// one phase running concurrently, all bounded by ctx. Hook errors are wrapped with
// the hook's name and joined. If ctx ends during a phase, Execute returns without
// waiting for that phase's remaining hooks and skips the later phases, naming the
// skipped hooks in the returned error.
func (m *Manager) Execute(ctx context.Context) error {
	m.mu.Lock()
	hooks := slices.Clone(m.hooks) // thread-safe snapshot
	m.mu.Unlock()

	if len(hooks) == 0 {
		return ctx.Err()
	}
	slices.SortStableFunc(hooks, func(a, b Hook) int { return cmp.Compare(a.Phase, b.Phase) })

	var finalErr error
	for start := 0; start < len(hooks); {
		end := start + 1
		for end < len(hooks) && hooks[end].Phase == hooks[start].Phase {
			end++
		}
		interrupted, err := runPhase(ctx, hooks[start:end])
		finalErr = errors.Join(finalErr, err)
		if interrupted {
			if skipped := hookNames(hooks[end:]); len(skipped) > 0 {
				finalErr = errors.Join(finalErr, fmt.Errorf("shutdown: skipped hooks %q after the deadline", skipped))
			}
			return finalErr
		}
		start = end
	}
	return finalErr
}

func hookNames(hooks []Hook) []string {
	names := make([]string, 0, len(hooks))
	for _, h := range hooks {
		names = append(names, h.Name)
	}
	return names
}

// runPhase runs hooks concurrently and reports whether ctx ended before they all returned.
func runPhase(ctx context.Context, hooks []Hook) (interrupted bool, err error) {
	var wg sync.WaitGroup
	errs := make(chan error, len(hooks))

	for _, h := range hooks {
		wg.Add(1)
		hook := h
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errs <- fmt.Errorf("shutdown hook %q panicked: %v", hook.Name, r)
				}
			}()
			if err := hook.Exec(ctx); err != nil {
				errs <- fmt.Errorf("shutdown hook %q: %w", hook.Name, err)
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		close(errs)
		var finalErr error
		for err := range errs {
			finalErr = errors.Join(finalErr, err)
		}
		return false, finalErr
	case <-ctx.Done():
		finalErr := ctx.Err()
		for {
			select {
			case err := <-errs:
				finalErr = errors.Join(finalErr, err)
			default:
				return true, finalErr
			}
		}
	}
}

// Wait traps OS interrupt signals or SIGTERM, then calls Execute bounded by the manager's timeout.
func (m *Manager) Wait() error {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(quit)
	<-quit

	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()

	return m.Execute(ctx)
}
