# `featureflag` Package

The `featureflag` package provides a zero-dependency, deterministic feature flag registry using Ports & Adapters storage (`Store` + thread-safe `MemoryStore`), TTL-cached reads with instant write-through invalidation, per-tenant overrides, and SHA-256 percentage rollout bucketing.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Deterministic SHA-256 Rollout Bucketing (`Bucket`)**: Computes `int(binary.BigEndian.Uint32(sha256(tenantID + ":" + flagKey)[:4]) % 100)` (`0..99`) consistently across replicas.
- **Clear 5-Step Precedence (`Evaluate`, `ResolveAll`, `IsEnabled`)**:
  1. Explicit tenant override (`SourceTenantOverride`)
  2. Global disabled flag (`SourceGlobalDisabled`)
  3. Zero rollout (`SourceRolloutZero`)
  4. Full 100% rollout (`SourceGlobalEnabled`)
  5. Deterministic bucket check `Bucket(tenantID, key) < RolloutPct` (`SourceRolloutBucket`)
- **Ports & Adapters Storage (`Store`, `MemoryStore`, `NewMemoryStore`)**: Pluggable `Store` interface with a thread-safe in-memory reference `MemoryStore` constructed via `NewMemoryStore`.
- **TTL Caching & Instant Write Invalidation (`Registry`, `NewRegistry`, `WithTTL`, `WithNow`, `Invalidate`, `InvalidateTenant`)**: Lock-free store I/O with generation counters to prevent stale-read cache poisoning and fail-safe `IsEnabled` fallback to `Flag.DefaultOn`.

## Usage

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/featureflag"
)

func main() {
	ctx := context.Background()
	store := featureflag.NewMemoryStore(
		featureflag.Flag{
			Key:        "beta_search",
			Category:   "search",
			Enabled:    true,
			RolloutPct: 25,
		},
	)

	reg := featureflag.NewRegistry(store, featureflag.WithTTL(15*time.Second))
	dec, _ := reg.Evaluate(ctx, "tenant-1", "beta_search")
	fmt.Printf("%s enabled=%t source=%s bucket=%d\n", dec.FlagKey, dec.Enabled, dec.Source, dec.Bucket)
}
```
