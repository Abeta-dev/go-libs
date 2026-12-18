# `tokenmgr` Package

The `tokenmgr` package provides a zero-dependency, generic per-key token refresh manager with singleflight anti-stampede deduplication, context-cancelable waits, proactive refresh lead windows, CAS invalidation safety, and bounded LRU eviction.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Generic Per-Key Anti-Stampede Singleflight (`Manager`, `New`, `Token`, `RefreshFunc`, `Get`)**: Coalesces concurrent refreshes for the same key while honoring each caller's `context.Context` independently; the underlying refresh context is canceled only when all active waiters cancel.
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
	tok, _ := mgr.Get(context.Background(), "tenant-1")
	fmt.Println(tok)
}
```
