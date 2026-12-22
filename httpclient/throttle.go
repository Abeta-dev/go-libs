// SPDX-License-Identifier: MIT

package httpclient

import (
	"context"
	"fmt"
	"sync/atomic"
)

type batchThrottleGuardKey struct{}

type throttleState struct {
	reason string
}

// BatchThrottleGuard is a context-scoped, lock-free atomic abort guard shared
// across sibling HTTP requests in a batch. Once tripped (explicitly via Trip or
// automatically on HTTP 429 Too Many Requests), subsequent requests carrying
// the guard fail fast with ErrBatchThrottled before dialing.
type BatchThrottleGuard struct {
	state atomic.Pointer[throttleState]
}

// NewBatchThrottleGuard constructs a new untripped BatchThrottleGuard.
func NewBatchThrottleGuard() *BatchThrottleGuard {
	return &BatchThrottleGuard{}
}

// WithBatchThrottleGuard attaches g to ctx so sibling requests share throttle
// abort coordination. If ctx is nil, context.Background() is used. If g is nil,
// ctx is returned unchanged.
func WithBatchThrottleGuard(ctx context.Context, g *BatchThrottleGuard) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if g == nil {
		return ctx
	}
	return context.WithValue(ctx, batchThrottleGuardKey{}, g)
}

// BatchThrottleGuardFromContext extracts the BatchThrottleGuard attached to ctx,
// returning nil if ctx is nil or carries no guard.
func BatchThrottleGuardFromContext(ctx context.Context) *BatchThrottleGuard {
	if ctx == nil {
		return nil
	}
	g, _ := ctx.Value(batchThrottleGuardKey{}).(*BatchThrottleGuard)
	return g
}

// Trip marks the guard as tripped with an optional diagnostic reason using
// single-pointer atomic CAS transitions so tripped state and reason are always
// observed atomically. If a non-empty reason was already recorded, it is
// preserved until Reset.
func (g *BatchThrottleGuard) Trip(reason string) {
	if g == nil {
		return
	}
	next := &throttleState{reason: reason}
	for {
		cur := g.state.Load()
		if cur != nil && (cur.reason != "" || reason == "") {
			return
		}
		if g.state.CompareAndSwap(cur, next) {
			return
		}
	}
}

// Tripped reports whether the guard has been tripped. A nil guard is never tripped.
func (g *BatchThrottleGuard) Tripped() bool {
	return g != nil && g.state.Load() != nil
}

// Reason returns the trip reason when the guard is tripped, or "" otherwise.
func (g *BatchThrottleGuard) Reason() string {
	if g == nil {
		return ""
	}
	if st := g.state.Load(); st != nil {
		return st.reason
	}
	return ""
}

// Reset atomically clears the tripped state and stored reason so the guard can be reused.
func (g *BatchThrottleGuard) Reset() {
	if g == nil {
		return
	}
	g.state.Store(nil)
}

func checkBatchThrottle(ctx context.Context) error {
	g := BatchThrottleGuardFromContext(ctx)
	if g == nil {
		return nil
	}
	st := g.state.Load()
	if st == nil {
		return nil
	}
	if st.reason != "" {
		return fmt.Errorf("%w: %s", ErrBatchThrottled, st.reason)
	}
	return ErrBatchThrottled
}
