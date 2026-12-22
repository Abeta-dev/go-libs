# `budgetguard` Package

The `budgetguard` package provides a zero-dependency, concurrency-safe UTC daily spend circuit breaker denominated in exact `int64` micro-units (`1_000_000` micro-units = `1.00` currency unit), eliminating floating-point drift on paid external API or LLM spend caps.

## When to Use
- **Daily Paid API / LLM Spend Caps**: Hard-capping per-day upstream paid requests across concurrent workers with atomic reservation and automatic UTC midnight rollover.
- **Exact Integer Accounting**: Avoiding IEEE 754 floating-point accumulation drift while still offering a validated `ReserveUSD` convenience helper.
- **Refund-Safe Reservations**: Returning reserved budget cleanly via `Refund` when a downstream request fails before incurring vendor charges.

## Key Exports

- `MicrosPerUnit`: `1_000_000` micro-units per whole currency unit.
- `ErrBudgetExceeded`, `ErrInvalidAmount`: Sentinel errors for budget exhaustion and invalid (`< 0`, `NaN`, `±Inf`, or overflowing) amounts.
- `Guard`, `New`, `Option`, `WithClock`: Construct a `Guard` via `New(dailyLimitMicros int64, opts ...Option)` with optional `WithClock(func() time.Time)` for deterministic UTC testing.
- `(*Guard).Allow(costMicros int64) bool` and `(*Guard).TrySpend(costMicros int64) (remaining int64, err error)`: Atomically check and reserve budget with overflow-safe arithmetic and monotonic UTC midnight rollover (immune to backward NTP clock skew).
- `(*Guard).ReserveUSD(amountUSD float64) error` and `USDToMicros(amountUSD float64) (int64, error)`: Validated USD-to-microdollar helpers rejecting `NaN`, `±Inf`, negative, and overflowing values; `ReserveUSD` charges at least `1` micro-unit fail-closed for strictly positive sub-microdollar amounts.
- `(*Guard).Refund(costMicros int64)`: Clamped refund returning budget without dropping below zero.
- `Snapshot` & `(*Guard).Snapshot() Snapshot`: Returns `DayUTC`, `SpentMicros`, `LimitMicros`, `RemainingMicros`, and `Exhausted`.

## Quickstart

```go
package main

import (
	"errors"
	"fmt"

	"github.com/abeta-dev/go-libs/budgetguard"
)

func main() {
	// Hard $25.00 daily UTC cap (25,000,000 microdollars)
	guard := budgetguard.New(25 * budgetguard.MicrosPerUnit)

	if err := guard.ReserveUSD(0.15); errors.Is(err, budgetguard.ErrBudgetExceeded) {
		fmt.Println("daily budget exhausted")
		return
	}
	if !guard.Allow(50_000) { // $0.05
		fmt.Println("daily budget exhausted")
		return
	}

	snap := guard.Snapshot()
	fmt.Printf("UTC %s: spent=%d remaining=%d exhausted=%v\n",
		snap.DayUTC, snap.SpentMicros, snap.RemainingMicros, snap.Exhausted)
}
```
