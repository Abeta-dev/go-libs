# `batcher` Package

The `batcher` package provides a zero-dependency, generic bounded asynchronous event batcher with size- and interval-triggered flushing, configurable overflow strategies (`Block`, `DropNewest`, `DropOldest`), panic-isolated flush execution, and graceful shutdown draining.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **O(1) Bounded Ring Buffer & Overflow Strategies (`Batcher`, `New`, `OverflowPolicy`, `Block`, `DropNewest`, `DropOldest`, `WithMaxBuffer`, `WithOverflowPolicy`)**: Prevents unbounded memory growth under bursty producers and zeros popped slots to avoid retaining pointers for GC.
- **Size, Interval, Manual & Shutdown Flushing (`WithFlushSize`, `WithFlushInterval`, `WithFlushTimeout`, `Enqueue`, `Flush`, `Close`)**: Flushes full chunks immediately, drains partial batches on periodic intervals, supports synchronous `Flush(ctx)`, and cleanly drains all remaining items on idempotent `Close(ctx)` with zero goroutine leaks.
- **Observability & Panic Isolation (`Stats`, `Len`, `WithOnError`, `WithClock`, `WithTicker`, `ErrNilFlushFunc`, `ErrClosed`, `ErrBufferFull`)**: Tracks `Enqueued`, `Flushed`, `Dropped`, `FlushErrors`, and `LastFlush`, while isolating panics inside `FlushFunc`.

## Usage

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/batcher"
)

func main() {
	b, _ := batcher.New[string](
		func(ctx context.Context, items []string) error {
			fmt.Printf("flushed %d items\n", len(items))
			return nil
		},
		batcher.WithFlushSize(50),
		batcher.WithFlushInterval(2*time.Second),
		batcher.WithMaxBuffer(500),
		batcher.WithOverflowPolicy(batcher.DropOldest),
	)
	_ = b.Enqueue(context.Background(), "event-1")
	_ = b.Close(context.Background())
}
```
