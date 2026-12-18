# `buildinfo` Package

The `buildinfo` package provides zero-dependency process build metadata extraction from `runtime/debug.ReadBuildInfo` (including VCS revision, commit timestamp, and dirty-tree flags), deterministic override merging for linker-injected values, and flat map adapters for health endpoints and metrics.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Automatic Binary & VCS Introspection (`Info`, `Current`)**: Extracts `GoVersion`, `ModulePath`, `Version` (ignoring `"(devel)"`), `Commit` (`vcs.revision`), `BuildTime` (`vcs.time`), and `Dirty` (`vcs.modified`).
- **Linker-Flag Override Merging (`Merge`)**: Cleanly overlays non-empty `-ldflags` metadata and `Extra` labels onto `Current()` without mutating input maps.
- **Health & Observability Adapters (`ShortCommit`, `AppVersion`, `Map`, `AnyMap`)**: Produces compact `X-App-Version` strings, `map[string]string` label maps, and `map[string]any` payloads ready for `health.WithMetadata` and `health.WithBuildInfo`.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/buildinfo"
)

func main() {
	info := buildinfo.Merge(buildinfo.Current(), buildinfo.Info{
		Version: "v1.2.3",
		Extra:   map[string]string{"env": "production"},
	})
	fmt.Println(info.AppVersion(), info.Map())
}
```
