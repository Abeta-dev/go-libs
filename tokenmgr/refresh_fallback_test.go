// SPDX-License-Identifier: MIT

package tokenmgr_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/tokenmgr"
)

type fakeNow struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeNow) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeNow) Set(t time.Time) {
	f.mu.Lock()
	f.t = t
	f.mu.Unlock()
}

func TestGet_FailedProactiveRefreshServesCachedToken(t *testing.T) {
	t.Parallel()

	base := time.Unix(1_700_000_000, 0)
	clk := &fakeNow{t: base}
	errIdP := errors.New("idp unavailable")
	var fail atomic.Bool
	var calls atomic.Int32

	m, err := tokenmgr.New(func(_ context.Context, _ string) (tokenmgr.Token[string], error) {
		n := calls.Add(1)
		if fail.Load() {
			return tokenmgr.Token[string]{}, errIdP
		}
		return tokenmgr.Token[string]{Value: fmt.Sprintf("tok-%d", n), ExpiresAt: clk.Now().Add(10 * time.Minute)}, nil
	}, tokenmgr.WithRefreshBefore(5*time.Minute), tokenmgr.WithClock(clk.Now))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	first, err := m.Get(ctx, "svc")
	if err != nil || first != "tok-1" {
		t.Fatalf("first Get = %q, %v", first, err)
	}

	// Inside the refresh window (6m of 10m), IdP is down: the still-valid token is served.
	fail.Store(true)
	clk.Set(base.Add(6 * time.Minute))
	got, err := m.Get(ctx, "svc")
	if err != nil || got != "tok-1" {
		t.Fatalf("Get in refresh window with failing refresh = %q, %v; want cached tok-1", got, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("refresh should still be attempted, calls = %d", calls.Load())
	}

	// Once the token has really expired, the refresh error is returned.
	clk.Set(base.Add(11 * time.Minute))
	if _, err := m.Get(ctx, "svc"); !errors.Is(err, errIdP) {
		t.Fatalf("Get after expiry err = %v, want %v", err, errIdP)
	}
}

func TestGet_FallbackNotUsedAfterInvalidate(t *testing.T) {
	t.Parallel()

	base := time.Unix(1_700_000_000, 0)
	clk := &fakeNow{t: base}
	errIdP := errors.New("idp unavailable")
	var fail atomic.Bool
	var m *tokenmgr.Manager[string, string]

	m, err := tokenmgr.New(func(_ context.Context, key string) (tokenmgr.Token[string], error) {
		if fail.Load() {
			m.Invalidate(key) // token revoked while the refresh was running
			return tokenmgr.Token[string]{}, errIdP
		}
		return tokenmgr.Token[string]{Value: "tok", ExpiresAt: clk.Now().Add(10 * time.Minute)}, nil
	}, tokenmgr.WithRefreshBefore(5*time.Minute), tokenmgr.WithClock(clk.Now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(context.Background(), "svc"); err != nil {
		t.Fatal(err)
	}

	fail.Store(true)
	clk.Set(base.Add(6 * time.Minute))
	if _, err := m.Get(context.Background(), "svc"); !errors.Is(err, errIdP) {
		t.Fatalf("invalidated token must not be served, err = %v", err)
	}
}

func TestGet_FallbackNotUsedWhenCallerCanceled(t *testing.T) {
	t.Parallel()

	base := time.Unix(1_700_000_000, 0)
	clk := &fakeNow{t: base}
	block := make(chan struct{})
	var slow atomic.Bool

	m, err := tokenmgr.New(func(ctx context.Context, _ string) (tokenmgr.Token[string], error) {
		if slow.Load() {
			select {
			case <-block:
			case <-ctx.Done():
				return tokenmgr.Token[string]{}, ctx.Err()
			}
		}
		return tokenmgr.Token[string]{Value: "tok", ExpiresAt: clk.Now().Add(10 * time.Minute)}, nil
	}, tokenmgr.WithRefreshBefore(5*time.Minute), tokenmgr.WithClock(clk.Now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(context.Background(), "svc"); err != nil {
		t.Fatal(err)
	}

	slow.Store(true)
	clk.Set(base.Add(6 * time.Minute))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := m.Get(ctx, "svc"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled caller err = %v, want DeadlineExceeded", err)
	}
	close(block)
}
