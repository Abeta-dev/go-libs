# `configlayer` Package

The `configlayer` package provides a zero-dependency generic layered configuration resolver supporting deterministic merge policies (`PolicyLastWins`, `PolicyMostRestrictiveMin`, `PolicyMostRestrictiveMax`, `PolicyMostRestrictiveAND`, `PolicyMostRestrictiveOR`), hard numeric bounds clamping, and string allowlists.

## Features

- **Typed Generic Layers & Provenance (`Layer`, `Resolution`)**: Tracks the resolved value, the `WinningLayer` name (`DefaultLayerName` when no layer overrides), and whether hard clamping or allowlist enforcement occurred (`Clamped`).
- **Integer Policy & Hard Clamping (`IntRule`, `ResolveInt`)**: Merges integer layers under last-wins or most-restrictive min/max policies and enforces `[Min, Max]` hard bounds.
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
}
```
