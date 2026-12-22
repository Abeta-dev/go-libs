# `tokenmgr` Package

The `tokenmgr` package provides a zero-dependency, generic per-key token refresh manager with singleflight anti-stampede deduplication, context-cancelable waits, proactive refresh lead windows, cold-boot cache seeding, atomic singleflight forced rotation, CAS invalidation safety, and bounded LRU eviction.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Generic Per-Key Anti-Stampede Singleflight (`Manager`, `New`, `Token`, `RefreshFunc`, `Get`)**: Coalesces concurrent refreshes for the same key while honoring each caller's `context.Context` independently; the underlying refresh context is canceled only when all active waiters cancel.
- **Cold-Boot Cache Seeding (`Seed`)**: Pre-populates the in-memory cache with an already-persisted token without calling `RefreshFunc`, respecting `WithMaxKeys` LRU eviction and `WithRefreshBefore` lead windows while ignoring expired, older/equal-expiry, or currently refreshing keys.
- **Atomic Singleflight Forced Rotation (`ForceRefresh`)**: Evaluates an optional `isStale` predicate outside the internal mutex, invalidates stale/proactive-window cached entries under a version CAS, and coalesces concurrent callers into a single `RefreshFunc` call — returning `(tok, rotated, err)` where `rotated` is `true` for **exactly one** surviving coalesced caller only when the refreshed token actually commits to the cache (never on error, cancellation, or mid-flight `Invalidate`/`Clear`) so only a single goroutine persists the rotated credential; nil/uninitialized managers fail closed without panicking.
- **Proactive Refresh Lead Window (`WithRefreshBefore`, `WithClock`)**: Triggers refreshes before `Token.ExpiresAt` to eliminate mid-flight expiry errors, with clock injection for deterministic testing.
- **CAS Invalidation Safety (`Invalidate`, `InvalidateIf`, `Clear`, `Len`)**: Marks in-flight refreshes stale when a key is invalidated so outdated credentials never overwrite fresh state.
- **Bounded Memory (`WithMaxKeys`, `DefaultMaxKeys`, `ErrNilRefreshFunc`, `ErrInvalidExpiry`)**: Enforces O(1) LRU eviction when the cached key count exceeds capacity.

## Usage

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/tokenmgr"
)

func main() {
	mgr, _ := tokenmgr.New[string, string](
		func(ctx context.Context, tenantID string) (tokenmgr.Token[string], error) {
			return tokenmgr.Token[string]{
				Value:     "access_token_for_" + tenantID,
				ExpiresAt: time.Now().Add(time.Hour),
			}, nil
		},
		tokenmgr.WithRefreshBefore(5*time.Minute),
		tokenmgr.WithMaxKeys(1024),
	)

	// Optional cold-boot seed from persistent storage without calling RefreshFunc:
	mgr.Seed("tenant-1", tokenmgr.Token[string]{
		Value:     "persisted_access_token",
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})

	tok, _ := mgr.Get(context.Background(), "tenant-1")

	// On upstream 401, atomically rotate stale credentials once across concurrent callers:
	fresh, rotated, _ := mgr.ForceRefresh(context.Background(), "tenant-1", func(cached string) bool {
		return cached == tok
	})
	if rotated {
		// Persist fresh.Value and fresh.ExpiresAt exactly once.
		fmt.Println("rotated:", fresh.Value)
	}
}
```
