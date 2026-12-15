# `spacedrep` Package

The `spacedrep` package provides a zero-dependency, domain-agnostic implementation of the **FSRS v4.5** (Free Spaced Repetition Scheduler) memory scheduling algorithm for deterministic recall interval computation.

## Features

- **Power-Law Forgetting Curve (`Retrievability`)**: Evaluates `R(t, S) = (1 + (19/81) * elapsedDays / stability)^(-0.5)` clamped to `[0, 1]`, satisfying `R(S, S) = 0.90`.
- **Deterministic State Transitions (`Next`, `CardState`, `Rating`, `State`)**: Advances item difficulty (`[1, 10]`), memory stability, review counts, lapses, lifecycle state (`StateNew`, `StateLearning`, `StateReview`, `StateRelearning`), and next due timestamp without reading system clocks or randomness.
- **Configurable Retention & Interval Caps (`Config`, `DefaultConfig`)**: Defaults to `RequestRetention = 0.90` and `MaximumIntervalDays = 36500` with safe fallback clamping for zero or out-of-range inputs.

## Usage

```go
package main

import (
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/spacedrep"
)

func main() {
	now := time.Date(2026, time.December, 15, 9, 0, 0, 0, time.UTC)
	cfg := spacedrep.DefaultConfig()

	card, err := spacedrep.Next(spacedrep.CardState{}, spacedrep.RatingGood, now, cfg)
	if err != nil {
		panic(err)
	}

	next, _ := spacedrep.Next(card, spacedrep.RatingGood, card.DueAt, cfg)
	fmt.Printf("state=%s reps=%d next_due=%s\n", next.State, next.Reps, next.DueAt.Format(time.DateOnly))
}
```
