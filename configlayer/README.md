# `configlayer` Package

The `configlayer` package provides a zero-dependency generic layered configuration resolver supporting deterministic merge policies (`PolicyLastWins`, `PolicyMostRestrictiveMin`, `PolicyMostRestrictiveMax`, `PolicyMostRestrictiveAND`, `PolicyMostRestrictiveOR`, `PolicyPositiveCap`), hard numeric bounds clamping, and string allowlists.

## Features

- **Typed Generic Layers & Provenance (`Layer`, `Resolution`)**: Tracks the resolved value, the `WinningLayer` name (`DefaultLayerName` when no layer overrides), and whether hard clamping or allowlist enforcement occurred (`Clamped`).
- **Integer & 64-Bit Integer Policies with Hard Clamping (`IntRule`, `ResolveInt`, `Int64Rule`, `ResolveInt64`)**: Merges `int` and `int64` layers under last-wins, most-restrictive min/max, or monotonic positive-cap (`PolicyPositiveCap`) policies and enforces `[Min, Max]` hard bounds.
- **Monotonic Positive Caps (`PolicyPositiveCap`)**: Treats `0` (or non-positive values) as unlimited / no cap while any positive value `> 0` establishes a strict upper cap that downstream layers can only tighten (never relax back to `0` or a larger cap), clamping negative resolved values to `0`.
- **Boolean Restrictive Logic (`BoolRule`, `ResolveBool`)**: Supports `PolicyLastWins`, `PolicyMostRestrictiveAND` (any `false` disables), and `PolicyMostRestrictiveOR` (any `true` enforces).
- **String Allowlist & Ranked Policies (`StringRule`, `ResolveString`)**: Rejects values outside `Allowed` (marking `Clamped = true`) and ranks ordered policies by `Allowed` index.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/configlayer"
)

func main() {
	orgTTL := 900
	userTTL := 3600
	res := configlayer.ResolveInt(
		configlayer.IntRule{
			Key:     "session_ttl_seconds",
			Default: 1800,
			Min:     60,
			Max:     86400,
			Policy:  configlayer.PolicyMostRestrictiveMin,
		},
		configlayer.Layer[int]{Name: "org", Value: &orgTTL},
		configlayer.Layer[int]{Name: "user", Value: &userTTL},
	)
	fmt.Printf("%d (%s)\n", res.Value, res.WinningLayer) // 900 (org)

	globalCap := int64(0) // unlimited
	orgCap := int64(500_000)
	teamCap := int64(250_000)
	userRelax := int64(0) // ignored: cannot relax active positive cap
	capRes := configlayer.ResolveInt64(
		configlayer.Int64Rule{
			Key:     "max_budget_minor",
			Default: 0,
			Policy:  configlayer.PolicyPositiveCap,
		},
		configlayer.Layer[int64]{Name: "global", Value: &globalCap},
		configlayer.Layer[int64]{Name: "org", Value: &orgCap},
		configlayer.Layer[int64]{Name: "team", Value: &teamCap},
		configlayer.Layer[int64]{Name: "user", Value: &userRelax},
	)
	fmt.Printf("%d (%s)\n", capRes.Value, capRes.WinningLayer) // 250000 (team)
}
```
