# `cacheepoch` Package

The `cacheepoch` package implements a zero-dependency global and per-user HTTP cache-invalidation epoch protocol (`X-Cache-Epoch: g:<global>:u:<user>`), a pluggable `Store` port with an in-memory reference `MemoryStore`, a bounded singleflight TTL-cached `Service`, and fail-open `net/http` `Middleware`.

## Features

- **Depth-0 Pure Standard-Library Leaf**: Zero external and internal `go-libs` imports.
- **Canonical Wire Protocol (`DefaultHeaderName`, `Epochs`, `FormatHeader`, `ParseHeader`, `ErrInvalidHeader`)**: Stack-allocated zero-`fmt` header formatting (`"g:<global>:u:<user>"`) and O(1) length-bounded canonical parsing that rejects whitespace, signs, leading zeros, trailing garbage, and `uint64` overflow.
- **Ports & Adapters (`Store`, `MemoryStore`, `NewMemoryStore`, `MemoryStoreOption`, `WithStoreMaxUsers`, `DefaultMaxStoreUsers`, `ErrNilStore`, `ErrEmptyUserID`, `ErrEpochOverflow`)**: Structural interface matching persistent backing stores (SQL, MongoDB, Redis) with a concurrency-safe (`sync.RWMutex`) in-memory reference store.
- **Bounded Singleflight TTL Cache (`Service`, `NewService`, `Option`, `DefaultTTL`, `DefaultMaxEntries`, `DefaultReadTimeout`, `DefaultMaxInflight`, `ErrTooManyInflight`, `WithTTL`, `WithMaxEntries`, `WithMaxInflight`, `WithClock`, `WithReadTimeout`, `WithOnError`)**: Collapses concurrent cache misses for the same user without holding mutexes across I/O, caps per-user entries in O(1) LRU order (anonymous requests never consume per-user LRU capacity), updates cached global/user generations immediately on `BumpGlobal` / `BumpUser` with monotonic & in-flight generation guards, isolates store/observer panics, and falls back to last-known epochs on transient store errors.
- **Fail-Open HTTP Middleware (`Middleware`, `MiddlewareOption`, `WithHeaderName`, `WithUserIDFunc`, `WithExposeHeader`)**: Stamps `X-Cache-Epoch` immediately before headers commit (`WriteHeader`, `Write`, `Flush`, or implicit `200`), so handler-initiated bumps appear on the same response, nested authenticated middleware overrides outer global middleware cleanly, `Access-Control-Expose-Headers` merges non-destructively, `http.ResponseController` (`Unwrap`) works seamlessly, and transient store outages fail open without breaking API responses.

## Usage

```go
package main

import (
	"context"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/cacheepoch"
)

func main() {
	store := cacheepoch.NewMemoryStore()
	svc, _ := cacheepoch.NewService(
		store,
		cacheepoch.WithTTL(3*time.Second),
		cacheepoch.WithMaxEntries(10000),
		cacheepoch.WithReadTimeout(500*time.Millisecond),
	)

	_, _ = svc.BumpGlobal(context.Background())

	mw := cacheepoch.Middleware(
		svc,
		cacheepoch.WithUserIDFunc(func(r *http.Request) string {
			return r.Header.Get("X-Authenticated-User")
		}),
		cacheepoch.WithExposeHeader(true),
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/items", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	_ = http.ListenAndServe(":8080", mw(mux))
}
```
