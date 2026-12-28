# async

Package `async` provides panic-safe concurrency primitives, asynchronous goroutine runners, and bounded parallel task executors with context cancellation.

## Features

- **`Go` and `GoCtx`**: Fire-and-forget goroutines with automatic panic recovery and structured stack trace logging.
- **`Parallel`**: Unbounded fan-out concurrency with context cancellation, first-error capture, and panic isolation. The first error or panic cancels the context passed to the other tasks (errgroup semantics).
- **`ParallelLimit`**: Bounded semaphore concurrency control to safeguard database connection pools and external API rate limits during bulk execution. The first error stops further tasks from starting, and it always waits for started tasks to return, even when the context is cancelled.

## Usage

```go
import "github.com/abeta-dev/go-libs/async"

// Fan-out concurrent queries
err := async.Parallel(ctx,
    func(c context.Context) error {
        return fetchUsers(c)
    },
    func(c context.Context) error {
        return fetchSettings(c)
    },
)

// Bounded worker batch execution
err := async.ParallelLimit(ctx, 5, tasks...)
```
