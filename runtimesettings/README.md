# `runtimesettings` Package

The `runtimesettings` package provides a zero-dependency, TTL-cached runtime settings store with pluggable `Source` adapters, singleflight reload deduplication, fail-safe last-known-good fallback on reload errors, and typed clamped accessors (`Int`, `Float64`, `Duration`, `Bool`, `String`).

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Ports & Adapters (`Source`, `FuncSource`, `MapSource`, `NewMapSource`)**: Pluggable configuration source backed by any database, config service, or the built-in thread-safe `MapSource`.
- **Singleflight TTL Reload & Fail-Safe Fallback (`Store`, `New`, `WithTTL`, `WithClock`, `WithOnError`, `WithInitial`, `Refresh`, `Invalidate`, `Snapshot`, `ErrNilSource`)**: Deduplicates concurrent refreshes with context-cancelable waits and preserves the last-known-good snapshot whenever a backend reload fails.
- **Typed Clamped Accessors (`Int`, `Float64`, `Duration`, `Bool`, `String`)**: Safely parses trimmed strings, rejects `NaN`/`Inf` floats, and hard-clamps numeric and duration values within `[min, max]` bounds.

## Usage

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
