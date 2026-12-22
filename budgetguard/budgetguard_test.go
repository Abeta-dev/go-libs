// SPDX-License-Identifier: MIT

package budgetguard_test

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/budgetguard"
)

func TestUSDToMicros(t *testing.T) {
	t.Parallel()

	valid := []struct {
		name string
		usd  float64
		want int64
	}{
		{"zero", 0, 0},
		{"negative_zero", math.Copysign(0, -1), 0},
		{"one_microdollar", 0.000001, 1},
		{"rounding_down", 0.0000004, 0},
		{"rounding_up", 0.0000005, 1},
		{"cents", 12.34, 12_340_000},
		{"exact_micros", 99.123456, 99_123_456},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := budgetguard.USDToMicros(tc.usd)
			if err != nil {
				t.Fatalf("USDToMicros(%v) unexpected error: %v", tc.usd, err)
			}
			if got != tc.want {
				t.Fatalf("USDToMicros(%v) = %d, want %d", tc.usd, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		usd  float64
	}{
		{"negative", -0.01},
		{"nan", math.NaN()},
		{"pos_inf", math.Inf(1)},
		{"neg_inf", math.Inf(-1)},
		{"int64_overflow", float64(math.MaxInt64) / 1e6},
		{"huge", 1e20},
		{"max_float64", math.MaxFloat64},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := budgetguard.USDToMicros(tc.usd); !errors.Is(err, budgetguard.ErrInvalidAmount) {
				t.Fatalf("USDToMicros(%v) err = %v, want ErrInvalidAmount", tc.usd, err)
			}
		})
	}
}

func TestGuard_TrySpendAllowReserveRefundAndRollover(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 23, 59, 50, 0, time.UTC)
	var mu sync.Mutex
	clk := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	g := budgetguard.New(10*budgetguard.MicrosPerUnit, nil, budgetguard.WithClock(nil), budgetguard.WithClock(clk))

	snap := g.Snapshot()
	if snap.DayUTC != "2026-12-22" || snap.SpentMicros != 0 || snap.LimitMicros != 10_000_000 || snap.RemainingMicros != 10_000_000 || snap.Exhausted {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	// Negative spend rejected.
	if rem, err := g.TrySpend(-1); !errors.Is(err, budgetguard.ErrInvalidAmount) || rem != 0 {
		t.Fatalf("negative spend got (%d, %v), want (0, ErrInvalidAmount)", rem, err)
	}
	if g.Allow(-5) {
		t.Fatal("Allow(-5) must be false")
	}

	// Exact integer micro-unit accounting without float drift.
	rem, err := g.TrySpend(3_000_000)
	if err != nil || rem != 7_000_000 {
		t.Fatalf("TrySpend(3M) got (%d, %v), want (7M, nil)", rem, err)
	}
	if !g.Allow(2_500_000) {
		t.Fatal("Allow(2.5M) must succeed")
	}

	// ReserveUSD convenience helper.
	if err := g.ReserveUSD(4.50); err != nil {
		t.Fatalf("ReserveUSD(4.50) unexpected err: %v", err)
	}
	if err := g.ReserveUSD(math.NaN()); !errors.Is(err, budgetguard.ErrInvalidAmount) {
		t.Fatalf("ReserveUSD(NaN) err = %v, want ErrInvalidAmount", err)
	}

	// Exhausted at exactly 10.00 USD: zero-cost allowed, positive cost rejected, overflow rejected.
	snap = g.Snapshot()
	if !snap.Exhausted || snap.RemainingMicros != 0 || snap.SpentMicros != 10_000_000 {
		t.Fatalf("expected exhausted snapshot, got %+v", snap)
	}
	if rem, err := g.TrySpend(0); err != nil || rem != 0 {
		t.Fatalf("zero-cost spend while exhausted got (%d, %v), want (0, nil)", rem, err)
	}
	if rem, err := g.TrySpend(1); !errors.Is(err, budgetguard.ErrBudgetExceeded) || rem != 0 {
		t.Fatalf("over-budget spend got (%d, %v), want (0, ErrBudgetExceeded)", rem, err)
	}
	if rem, err := g.TrySpend(math.MaxInt64); !errors.Is(err, budgetguard.ErrBudgetExceeded) || rem != 0 {
		t.Fatalf("MaxInt64 spend got (%d, %v), want (0, ErrBudgetExceeded)", rem, err)
	}
	if err := g.ReserveUSD(0.01); !errors.Is(err, budgetguard.ErrBudgetExceeded) {
		t.Fatalf("ReserveUSD(0.01) while exhausted err = %v, want ErrBudgetExceeded", err)
	}

	// Refund restores partial budget and clamps over-refunds to 0.
	g.Refund(0)
	g.Refund(-100)
	g.Refund(2_000_000)
	snap = g.Snapshot()
	if snap.SpentMicros != 8_000_000 || snap.RemainingMicros != 2_000_000 || snap.Exhausted {
		t.Fatalf("post-refund snapshot unexpected: %+v", snap)
	}
	g.Refund(math.MaxInt64)
	snap = g.Snapshot()
	if snap.SpentMicros != 0 || snap.RemainingMicros != 10_000_000 {
		t.Fatalf("post-clamp refund snapshot unexpected: %+v", snap)
	}

	// Spend again, then advance across UTC midnight using a non-UTC location to confirm UTC conversion.
	if !g.Allow(9_000_000) {
		t.Fatal("Allow(9M) failed")
	}
	ist := time.FixedZone("IST", 5*3600+30*60)
	mu.Lock()
	now = time.Date(2026, 12, 23, 5, 29, 59, 0, ist) // 2026-12-22 23:59:59 UTC (same UTC day!)
	mu.Unlock()
	if snap := g.Snapshot(); snap.DayUTC != "2026-12-22" || snap.SpentMicros != 9_000_000 {
		t.Fatalf("same UTC day in IST must not roll over: %+v", snap)
	}

	mu.Lock()
	now = time.Date(2026, 12, 23, 5, 30, 0, 0, ist) // 2026-12-23 00:00:00 UTC (new UTC day!)
	mu.Unlock()
	snap = g.Snapshot()
	if snap.DayUTC != "2026-12-23" || snap.SpentMicros != 0 || snap.RemainingMicros != 10_000_000 || snap.Exhausted {
		t.Fatalf("UTC midnight rollover failed: %+v", snap)
	}

	// Spend on new day, then simulate backward NTP clock skew across midnight: MUST NOT reset spend!
	if !g.Allow(4_000_000) {
		t.Fatal("Allow(4M) on new day failed")
	}
	mu.Lock()
	now = time.Date(2026, 12, 22, 23, 59, 55, 0, time.UTC)
	mu.Unlock()
	if snap := g.Snapshot(); snap.DayUTC != "2026-12-23" || snap.SpentMicros != 4_000_000 {
		t.Fatalf("backward clock skew must not reset daily spend: %+v", snap)
	}

	// Sub-microdollar positive ReserveUSD charges 1 micro fail-closed (no zero-cost bypass).
	if err := g.ReserveUSD(0.0000004); err != nil {
		t.Fatalf("ReserveUSD(0.0000004) err = %v", err)
	}
	if snap := g.Snapshot(); snap.SpentMicros != 4_000_001 {
		t.Fatalf("sub-microdollar ReserveUSD must charge 1 micro fail-closed, got spent=%d", snap.SpentMicros)
	}

	// Pre-epoch negative timestamp day rollover & math.MaxInt64 limit accumulation overflow safety.
	preEpoch := time.Date(1969, 12, 31, 23, 59, 0, 0, time.UTC)
	maxGuard := budgetguard.New(math.MaxInt64, budgetguard.WithClock(func() time.Time { return preEpoch }))
	if snap := maxGuard.Snapshot(); snap.DayUTC != "1969-12-31" || snap.RemainingMicros != math.MaxInt64 {
		t.Fatalf("pre-epoch MaxInt64 snapshot unexpected: %+v", snap)
	}
	if rem, err := maxGuard.TrySpend(math.MaxInt64 - 1); err != nil || rem != 1 {
		t.Fatalf("MaxInt64-1 spend got (%d, %v), want (1, nil)", rem, err)
	}
	if rem, err := maxGuard.TrySpend(2); !errors.Is(err, budgetguard.ErrBudgetExceeded) || rem != 1 {
		t.Fatalf("overflow attempt got (%d, %v), want (1, ErrBudgetExceeded)", rem, err)
	}
}

func TestGuard_NegativeLimitZeroValueAndNilSafety(t *testing.T) {
	t.Parallel()

	// Negative limit clamps to 0.
	zeroCap := budgetguard.New(-500)
	if zeroCap.Allow(1) {
		t.Fatal("negative limit guard must reject positive cost")
	}
	if !zeroCap.Allow(0) {
		t.Fatal("zero-limit guard must allow zero-cost operation")
	}

	// Zero-value Guard works safely with real UTC clock and 0 limit.
	var zeroGuard budgetguard.Guard
	if snap := zeroGuard.Snapshot(); snap.LimitMicros != 0 || !snap.Exhausted || snap.DayUTC == "" {
		t.Fatalf("zero-value Guard snapshot unexpected: %+v", snap)
	}
	if zeroGuard.Allow(1) {
		t.Fatal("zero-value Guard must reject positive spend")
	}

	// Nil *Guard fails closed on every method without panicking.
	var nilGuard *budgetguard.Guard
	if rem, err := nilGuard.TrySpend(100); !errors.Is(err, budgetguard.ErrBudgetExceeded) || rem != 0 {
		t.Fatalf("nil TrySpend got (%d, %v), want (0, ErrBudgetExceeded)", rem, err)
	}
	if nilGuard.Allow(0) {
		t.Fatal("nil Allow(0) must be false")
	}
	if err := nilGuard.ReserveUSD(0); !errors.Is(err, budgetguard.ErrBudgetExceeded) {
		t.Fatalf("nil ReserveUSD got %v, want ErrBudgetExceeded", err)
	}
	nilGuard.Refund(100)
	if snap := nilGuard.Snapshot(); !snap.Exhausted || snap.LimitMicros != 0 || snap.DayUTC == "" {
		t.Fatalf("nil Snapshot unexpected: %+v", snap)
	}
}

func TestGuard_ConcurrentExactConservation(t *testing.T) {
	t.Parallel()

	const (
		limitMicros = 500
		unitCost    = 10
		goroutines  = 64
		attempts    = 50
	)
	fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	g := budgetguard.New(limitMicros, budgetguard.WithClock(func() time.Time { return fixed }))

	var succeeded atomic.Int64
	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range attempts {
				if g.Allow(unitCost) {
					succeeded.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	wantSuccess := int64(limitMicros / unitCost)
	if got := succeeded.Load(); got != wantSuccess {
		t.Fatalf("concurrent allowed count = %d, want exact %d", got, wantSuccess)
	}
	snap := g.Snapshot()
	if snap.SpentMicros != limitMicros || snap.RemainingMicros != 0 || !snap.Exhausted {
		t.Fatalf("final concurrent snapshot = %+v", snap)
	}
}
