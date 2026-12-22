// SPDX-License-Identifier: MIT

package budgetguard_test

import (
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/budgetguard"
)

func ExampleGuard() {
	fixed := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	guard := budgetguard.New(
		5*budgetguard.MicrosPerUnit,
		budgetguard.WithClock(func() time.Time { return fixed }),
	)

	_ = guard.ReserveUSD(1.50)
	rem, _ := guard.TrySpend(500_000)
	snap := guard.Snapshot()

	fmt.Printf("day=%s spent=%d remaining=%d exhausted=%v\n", snap.DayUTC, snap.SpentMicros, rem, snap.Exhausted)
	// Output:
	// day=2026-12-22 spent=2000000 remaining=3000000 exhausted=false
}
