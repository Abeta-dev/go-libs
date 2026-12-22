# `runtimesettings` Package

The `runtimesettings` package provides a zero-dependency, TTL-cached runtime settings store with pluggable `Source` adapters, singleflight reload deduplication, fail-safe last-known-good fallback on reload errors, typed clamped accessors (`Int`, `Float64`, `Duration`, `Bool`, `String`), a schema-validated writable `Registry`, and an optional stdlib `net/http` admin handler (`NewHTTPHandler`).

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Ports & Adapters (`Source`, `FuncSource`, `MapSource`, `NewMapSource`, `WritableSource`, `WritableMapSource`, `NewWritableMapSource`)**: Pluggable read and read/write configuration sources backed by any database, config service, or built-in thread-safe in-memory map implementations.
- **Singleflight TTL Reload & Fail-Safe Fallback (`Store`, `New`, `WithTTL`, `WithLoadTimeout`, `WithErrorBackoff`, `WithClock`, `WithOnError`, `WithInitial`, `Refresh`, `Invalidate`, `Snapshot`, `ErrNilSource`)**: Deduplicates concurrent refreshes with context-cancelable waits and preserves the last-known-good snapshot whenever a backend reload fails.
- **Typed Clamped Accessors (`Int`, `Float64`, `Duration`, `Bool`, `String`)**: Safely parses trimmed strings, rejects `NaN`/`Inf` floats, and hard-clamps numeric and duration values within `[min, max]` bounds.
- **Schema-Validated Writable Registry (`Registry`, `NewRegistry`, `Definition`, `Entry`, `Kind`, `KindInt`, `KindFloat`, `KindBool`, `KindString`, `KindDuration`, `KindEnum`, `RedactedValue`, `Validate`, `Set`, `Reset`, `Get`, `List`, `ErrNilStore`, `ErrUnknownKey`, `ErrInvalidDefinition`, `ErrInvalidValue`, `ErrReadOnlySource`)**: Enforces unique non-empty URL-safe keys (rejecting `.`/`..`, whitespace, control chars, and `/\?#%`), kind validation, exact `int64`/nanosecond-duration and finite `float64` `[Min, Max]` bounds, UTF-8 non-NUL strings, enum allowlists, immediate `Store` invalidation and refresh on writes/resets, deterministic key-sorted listing, secret masking (`"***"` plus redacted enum options in views and errors), nil-receiver/nil-context fail-closed safety, and fail-closed read-only mode when `writer` is `nil`.
- **Optional Admin HTTP Handler (`NewHTTPHandler`, `HTTPOption`, `WithActorFunc`, `WithMaxBodyBytes`, `DefaultMaxHTTPBodyBytes`)**: Exposes `GET /` (`{"settings": [...]}`), `GET /{key}`, bounded `PUT`/`PATCH /{key}` (`{"value": "..."}`, 64 KiB default cap, `application/json` `Content-Type` enforcement returning `415`, `DisallowUnknownFields`, trailing-token rejection), and `DELETE /{key}` with `RawPath` encoded-traversal rejection, upfront read-only `405` + `Allow: GET`, sanitized committed-write refresh-failure `500` responses, `no-store`, and `nosniff` headers. Intentionally leaves authentication and RBAC to caller-supplied middleware.

## Usage

### Read-Only Clamped Store

```go
package main

import (
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/runtimesettings"
)

func main() {
	src := runtimesettings.NewMapSource(map[string]string{
		"max_batch": "500",
		"timeout":   "15s",
	})
	store, _ := runtimesettings.New(src, runtimesettings.WithTTL(30*time.Second))
	fmt.Println(store.Int("max_batch", 50, 1, 200))
	fmt.Println(store.Duration("timeout", 5*time.Second, time.Second, 30*time.Second))
}
```

### Schema-Typed Writable Registry & Admin HTTP Handler

```go
package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/runtimesettings"
)

func main() {
	src := runtimesettings.NewWritableMapSource(nil)
	store, _ := runtimesettings.New(src, runtimesettings.WithTTL(time.Minute))

	minWorkers, maxWorkers := 1.0, 128.0
	minTimeout, maxTimeout := float64(100*time.Millisecond), float64(time.Minute)

	reg, _ := runtimesettings.NewRegistry(store, src, []runtimesettings.Definition{
		{
			Key:     "worker.concurrency",
			Group:   "worker",
			Kind:    runtimesettings.KindInt,
			Default: "16",
			Min:     &minWorkers,
			Max:     &maxWorkers,
		},
		{
			Key:     "http.timeout",
			Group:   "http",
			Kind:    runtimesettings.KindDuration,
			Default: "5s",
			Min:     &minTimeout,
			Max:     &maxTimeout,
		},
		{
			Key:     "stream.transport",
			Group:   "stream",
			Kind:    runtimesettings.KindEnum,
			Default: "sse",
			Options: []string{"sse", "poll"},
		},
		{
			Key:     "webhook.secret",
			Group:   "security",
			Kind:    runtimesettings.KindString,
			Default: "",
			Secret:  true,
		},
	})

	entry, _ := reg.Set(context.Background(), "worker.concurrency", "32", "admin-1")
	fmt.Println(entry.Key, entry.Value, store.Int("worker.concurrency", 16, 1, 128))

	// Wrap with your service's authentication & RBAC middleware before exposing.
	adminHandler := runtimesettings.NewHTTPHandler(
		reg,
		runtimesettings.WithActorFunc(func(r *http.Request) string {
			return r.Header.Get("X-Admin-ID")
		}),
	)
	_ = adminHandler
}
```
