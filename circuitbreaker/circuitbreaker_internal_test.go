// SPDX-License-Identifier: MIT

package circuitbreaker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/clock"
)

type atomicTestCounter struct {
	mu sync.Mutex
	n  float64
}

func (c *atomicTestCounter) Inc() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *atomicTestCounter) Add(d float64) {
	c.mu.Lock()
	c.n += d
	c.mu.Unlock()
}

func (c *atomicTestCounter) Load() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func TestCircuitBreaker_InternalBranches(t *testing.T) {
	// 1. ConsecutiveBreaker: transition to same state, and req() cancels ctx and returns nil.
	// Regression for review finding 14: a completed call is a success, not a failure.
	cb := NewConsecutiveBreaker(1, time.Minute, WithOnStateChange(func(from, to State) {}))
	if cb.transition(StateClosed) != nil {
		t.Fatal("expected nil notify when transitioning ConsecutiveBreaker to current state")
	}
	ctx, cancel := context.WithCancel(context.Background())
	err := cb.Execute(ctx, func() error {
		cancel()
		return nil
	})
	if err != nil || cb.State() != StateClosed {
		t.Fatalf("a call that succeeded must report success even if ctx expired meanwhile: err=%v state=%v", err, cb.State())
	}

	// 2. ConsecutiveBreaker: panic while StateClosed trips breaker and invokes onStateChange
	notified := false
	cbPanic := NewConsecutiveBreaker(1, time.Minute, WithOnStateChange(func(from, to State) {
		notified = true
	}))
	func() {
		defer func() { _ = recover() }()
		_ = cbPanic.Execute(context.Background(), func() error {
			panic("closed panic")
		})
	}()
	if !notified || cbPanic.State() != StateOpen {
		t.Fatal("expected panic in StateClosed to trip ConsecutiveBreaker and notify")
	}

	// 3. ConsecutiveBreaker: decrementHalfOpen below 0 and unknown state in canExecute
	cbPanic.halfOpenInFlight = 0
	cbPanic.decrementHalfOpen()
	if cbPanic.halfOpenInFlight != 0 {
		t.Fatalf("expected halfOpenInFlight clamped to 0, got %d", cbPanic.halfOpenInFlight)
	}
	cbPanic.state = State(99)
	allowed, isProbe := cbPanic.canExecute()
	if allowed || isProbe {
		t.Fatal("expected unknown state to reject execution")
	}

	// 4. RatioBreaker: transition to same state, req() cancels ctx returning nil, panic in StateClosed
	rbNotified := false
	rb := NewRatioBreaker(0.5, 1, time.Minute, time.Minute, WithOnStateChange(func(from, to State) {
		rbNotified = true
	}))
	if rb.transition(StateClosed) != nil {
		t.Fatal("expected nil notify when transitioning to current state")
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	err2 := rb.Execute(ctx2, func() error {
		cancel2()
		return nil
	})
	if err2 != nil || rb.State() != StateClosed {
		t.Fatalf("a call that succeeded must report success even if ctx2 expired meanwhile: err=%v state=%v", err2, rb.State())
	}

	func() {
		defer func() { _ = recover() }()
		_ = rb.Execute(context.Background(), func() error {
			panic("ratio closed panic")
		})
	}()
	if !rbNotified || rb.State() != StateOpen {
		t.Fatal("expected panic in StateClosed to trip RatioBreaker and notify")
	}

	// 5. RatioBreaker: decrementHalfOpen below 0 and unknown state in canExecute
	rb.halfOpenInFlight = 0
	rb.decrementHalfOpen()
	if rb.halfOpenInFlight != 0 {
		t.Fatalf("expected halfOpenInFlight clamped to 0, got %d", rb.halfOpenInFlight)
	}
	rb.state = State(99)
	rAllowed, rProbe := rb.canExecute()
	if rAllowed || rProbe {
		t.Fatal("expected unknown state to reject execution")
	}
}

func TestConsecutiveBreaker_DeadlineExpiredSuccessAndConcurrentProbes(t *testing.T) {
	fc := clock.NewFake()
	failMetric := &atomicTestCounter{}
	var transitions []State
	var cb *ConsecutiveBreaker
	cb = NewConsecutiveBreaker(1, 10*time.Second,
		WithClock(fc),
		WithHalfOpenProbes(2),
		WithMetrics(Metrics{Failures: failMetric}),
		WithOnStateChange(func(_, to State) {
			// Callback must run outside the breaker lock.
			_ = cb.State()
			_ = cb.Failures()
			transitions = append(transitions, to)
		}),
	)

	// 1. StateClosed: context deadline expires mid-call, but req() completes with nil.
	// Previously this overwrote err with context.DeadlineExceeded, incremented failures,
	// and tripped a maxFailures=1 breaker open.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	err := cb.Execute(ctx, func() error {
		<-ctx.Done()
		return nil
	})
	if err != nil || cb.State() != StateClosed || cb.Failures() != 0 || failMetric.Load() != 0 {
		t.Fatalf("completed call after deadline must report success: err=%v state=%v failures=%d metric=%v",
			err, cb.State(), cb.Failures(), failMetric.Load())
	}

	// 2. Trip open and enter half-open; probe succeeds even though ctx deadline expires mid-probe.
	_ = cb.Execute(context.Background(), func() error { return errors.New("downstream 503") })
	if cb.State() != StateOpen {
		t.Fatalf("expected StateOpen after failure, got %v", cb.State())
	}
	fc.Add(11 * time.Second)
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer probeCancel()
	if err := cb.Execute(probeCtx, func() error {
		<-probeCtx.Done()
		return nil
	}); err != nil || cb.State() != StateClosed || cb.Failures() != 0 {
		t.Fatalf("completed half-open probe after deadline must close circuit: err=%v state=%v failures=%d",
			err, cb.State(), cb.Failures())
	}

	// 3. Panic while ctx is already expired mid-call still counts as failure and re-panics.
	panicCtx, panicCancel := context.WithCancel(context.Background())
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_ = cb.Execute(panicCtx, func() error {
			panicCancel()
			panic("boom after cancel")
		})
	}()
	if !panicked || cb.State() != StateOpen {
		t.Fatalf("panic after ctx cancel must re-panic and trip breaker: panicked=%v state=%v", panicked, cb.State())
	}

	// 4. Concurrent half-open probes: if probe 1 fails (HalfOpen->Open), stale probe 2
	// succeeding must NOT illegally transition Open->Closed bypassing resetTimeout.
	fc.Add(11 * time.Second)
	p1Started := make(chan struct{})
	p2Started := make(chan struct{})
	p2Release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = cb.Execute(context.Background(), func() error {
			close(p1Started)
			<-p2Started
			return errors.New("probe 1 failed")
		})
	}()
	<-p1Started
	go func() {
		defer wg.Done()
		_ = cb.Execute(context.Background(), func() error {
			close(p2Started)
			<-p2Release
			return nil
		})
	}()
	<-p2Started
	// Wait until probe 1 has re-opened the breaker before releasing probe 2.
	for cb.State() != StateOpen {
		time.Sleep(time.Millisecond)
	}
	close(p2Release)
	wg.Wait()
	if cb.State() != StateOpen {
		t.Fatalf("stale half-open probe success must not reopen closed state over StateOpen: got %v", cb.State())
	}

	// 5. Concurrent half-open probes: if probe 1 succeeds (HalfOpen->Closed), stale probe 2
	// panicking must NOT trip the freshly closed breaker while still re-panicking and releasing slot.
	fc.Add(11 * time.Second)
	p3Started := make(chan struct{})
	p4Started := make(chan struct{})
	p4Release := make(chan struct{})
	p4Panicked := false
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = cb.Execute(context.Background(), func() error {
			close(p3Started)
			<-p4Started
			return nil
		})
	}()
	<-p3Started
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				p4Panicked = true
			}
		}()
		_ = cb.Execute(context.Background(), func() error {
			close(p4Started)
			<-p4Release
			panic("stale probe panic")
		})
	}()
	<-p4Started
	for cb.State() != StateClosed {
		time.Sleep(time.Millisecond)
	}
	close(p4Release)
	wg.Wait()
	if !p4Panicked || cb.State() != StateClosed || cb.halfOpenInFlight != 0 {
		t.Fatalf("stale probe panic mismatch: panicked=%v state=%v inFlight=%d",
			p4Panicked, cb.State(), cb.halfOpenInFlight)
	}
	if len(transitions) == 0 {
		t.Fatal("expected state change callback transitions")
	}
}

func TestRatioBreaker_DeadlineExpiredSuccessAndConcurrentProbes(t *testing.T) {
	fc := clock.NewFake()
	failMetric := &atomicTestCounter{}
	var rb *RatioBreaker
	rb = NewRatioBreaker(0.5, 1, time.Minute, 10*time.Second,
		WithClock(fc),
		WithHalfOpenProbes(2),
		WithMetrics(Metrics{Failures: failMetric}),
		WithOnStateChange(func(_, _ State) {
			_ = rb.State()
			_ = rb.Failures()
		}),
	)

	// 1. StateClosed: context deadline expires mid-call, but req() returns nil.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if err := rb.Execute(ctx, func() error {
		<-ctx.Done()
		return nil
	}); err != nil || rb.State() != StateClosed || rb.Failures() != 0 || failMetric.Load() != 0 {
		t.Fatalf("completed ratio call after deadline must report success: err=%v state=%v failures=%d metric=%v",
			err, rb.State(), rb.Failures(), failMetric.Load())
	}

	// 2. Trip open and recover via half-open probe whose ctx expires before req() returns nil.
	_ = rb.Execute(context.Background(), func() error { return errors.New("downstream 503") })
	if rb.State() != StateOpen {
		t.Fatalf("expected StateOpen after ratio trip, got %v", rb.State())
	}
	fc.Add(11 * time.Second)
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer probeCancel()
	if err := rb.Execute(probeCtx, func() error {
		<-probeCtx.Done()
		return nil
	}); err != nil || rb.State() != StateClosed || rb.Failures() != 0 {
		t.Fatalf("completed ratio half-open probe after deadline must close circuit: err=%v state=%v failures=%d",
			err, rb.State(), rb.Failures())
	}

	// 3. Concurrent half-open probes: probe 1 fails (HalfOpen->Open); stale probe 2 success
	// must NOT close the circuit prematurely.
	_ = rb.Execute(context.Background(), func() error { return errors.New("trip again") })
	fc.Add(11 * time.Second)
	p1Started := make(chan struct{})
	p2Started := make(chan struct{})
	p2Release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = rb.Execute(context.Background(), func() error {
			close(p1Started)
			<-p2Started
			return errors.New("probe 1 fail")
		})
	}()
	<-p1Started
	go func() {
		defer wg.Done()
		_ = rb.Execute(context.Background(), func() error {
			close(p2Started)
			<-p2Release
			return nil
		})
	}()
	<-p2Started
	for rb.State() != StateOpen {
		time.Sleep(time.Millisecond)
	}
	close(p2Release)
	wg.Wait()
	if rb.State() != StateOpen {
		t.Fatalf("stale ratio half-open probe success must not override StateOpen: got %v", rb.State())
	}

	// 4. Concurrent half-open probes: probe 1 succeeds (HalfOpen->Closed); stale probe 2 panic
	// must NOT trip the freshly closed breaker while still re-panicking and releasing slot.
	fc.Add(11 * time.Second)
	p3Started := make(chan struct{})
	p4Started := make(chan struct{})
	p4Release := make(chan struct{})
	p4Panicked := false
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = rb.Execute(context.Background(), func() error {
			close(p3Started)
			<-p4Started
			return nil
		})
	}()
	<-p3Started
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				p4Panicked = true
			}
		}()
		_ = rb.Execute(context.Background(), func() error {
			close(p4Started)
			<-p4Release
			panic("stale ratio probe panic")
		})
	}()
	<-p4Started
	for rb.State() != StateClosed {
		time.Sleep(time.Millisecond)
	}
	close(p4Release)
	wg.Wait()
	if !p4Panicked || rb.State() != StateClosed || rb.halfOpenInFlight != 0 {
		t.Fatalf("stale ratio probe panic mismatch: panicked=%v state=%v inFlight=%d",
			p4Panicked, rb.State(), rb.halfOpenInFlight)
	}
}
