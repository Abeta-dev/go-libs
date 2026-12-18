# `revocation` Package

The `revocation` package provides a zero-dependency, fail-closed positive and negative cached revocation checker for individual token identifiers (JTIs) and subject/user-level revocations, backed by a pluggable `Backend` adapter and bounded LRU cache.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Ports & Adapters Storage (`Backend`, `SubjectRevocationStore`, `MemoryBackend`, `NewMemoryBackend`, `WithMemoryClock`)**: Decouples revocation persistence (Redis, PostgreSQL, MongoDB, DynamoDB) from in-process caching, with an out-of-the-box thread-safe `MemoryBackend`.
- **Fail-Closed By Default (`Checker`, `NewChecker`, `WithFailOpen`, `WithOnBackendError`)**: Blank keys and backend lookup errors fail closed (`revoked = true`) unless `WithFailOpen(true)` is explicitly configured.
- **Positive & Negative Bounded LRU Caching (`WithPositiveTTL`, `WithNegativeTTL`, `WithTokenNegativeTTL`, `WithMaxEntries`, `WithClock`)**: Supports independent positive/negative TTLs, immediate uncached JTI checks (`WithTokenNegativeTTL(0)`), and O(1) LRU eviction.
- **Immediate Local Propagation (`IsTokenRevoked`, `IsSubjectRevokedBefore`, `RevokeToken`, `RevokeSubject`, `Invalidate`, `Clear`, `CacheLen`, `Kind`, `KindToken`, `KindSubject`)**: Local revocations update the positive cache immediately and support subject timestamp cutoffs so newly issued tokens after revocation remain valid.

## Usage

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/revocation"
)

func main() {
	backend := revocation.NewMemoryBackend()
	checker, _ := revocation.NewChecker(
		backend,
		revocation.WithPositiveTTL(5*time.Minute),
		revocation.WithNegativeTTL(30*time.Second),
		revocation.WithTokenNegativeTTL(0),
	)

	ctx := context.Background()
	_ = checker.RevokeToken(ctx, "jti_123", time.Now().Add(time.Hour))
	revoked, _ := checker.IsTokenRevoked(ctx, "jti_123")
	fmt.Println(revoked)
}
```
