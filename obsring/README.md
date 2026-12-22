# `obsring` Package

The `obsring` package provides zero-dependency, concurrency-safe in-process diagnostics primitives for Go services: a generic fixed-capacity ring buffer (`Ring[T]`), an atomic per-route RED (Rate, Errors, Duration) latency percentile snapshotter with cardinality protection (`Recorder`), and a combined structured log/span/RED diagnostics hub (`Hub`).

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Generic Bounded Ring Buffer (`Ring`, `NewRing`, `Push`, `Snapshot`, `Recent`, `Len`, `Cap`, `Dropped`, `Clear`)**: Thread-safe (`sync.RWMutex`) O(1) fixed-capacity circular buffer supporting chronological (`Snapshot`) and newest-first (`Recent`) reads, drop accounting, and zeroing on `Clear` to avoid GC retention.
- **Cardinality-Bounded RED Recorder (`Recorder`, `NewRecorder`, `Option`, `WithMaxRoutes`, `WithRouteWindowSize`, `WithMaxEvents`, `WithClock`, `RecordRequest`, `IncrementEvent`, `AddEvent`, `HTTPMiddleware`, `Snapshot`, `Reset`)**: Lock-free atomic total/4xx/5xx/in-flight counters, per-route bounded latency rings computing exact windowed `P50Ms`/`P95Ms`/`P99Ms`/`MaxMs` (`RouteStats`), automatic `"_other"` (`OverflowRoute` / `OverflowEvent`) rollup to stop high-cardinality DoS attacks, and lock-free `runtime/metrics` telemetry (`RuntimeStats` inside `DiagnosticsSnapshot`).
- **Structured Log & Span Diagnostics Hub (`Hub`, `NewHub`, `HubOption`, `WithLogCapacity`, `WithSpanCapacity`, `WithRecorderOptions`, `WithHubClock`, `WithValueRedactor`, `LogEntry`, `SpanEntry`, `HubSnapshot`)**: Combines bounded `Logs`, `Spans`, and `RED` with fail-closed default credential/secret redaction, optional custom value redaction (`WithValueRedactor`), and defensive `Attrs` map cloning on both writes and reads so callers can never mutate buffered ring state.

## Usage

```go
package main

import (
	"fmt"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/obsring"
)

func main() {
	hub := obsring.NewHub(
		obsring.WithLogCapacity(200),
		obsring.WithSpanCapacity(200),
		obsring.WithRecorderOptions(
			obsring.WithMaxRoutes(64),
			obsring.WithRouteWindowSize(256),
			obsring.WithMaxEvents(64),
		),
	)

	hub.RED.RecordRequest("GET /api/orders", http.StatusOK, 12*time.Millisecond)
	hub.RED.IncrementEvent("auth.login.ok")
	hub.RecordLog(obsring.LogEntry{
		Level:   "info",
		Message: "order fetched",
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		Attrs:   map[string]string{"route": "GET /api/orders"},
	})
	hub.RecordSpan(obsring.SpanEntry{
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:     "00f067aa0ba902b7",
		Name:       "GET /api/orders",
		Status:     "OK",
		DurationMs: 12.0,
	})

	snap := hub.Snapshot(10, 10)
	fmt.Printf("requests=%d routes=%d logs=%d spans=%d\n",
		snap.Diagnostics.TotalRequests,
		len(snap.Diagnostics.Routes),
		len(snap.RecentLogs),
		len(snap.RecentSpans),
	)
}
```
