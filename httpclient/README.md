# `httpclient` — Resilient Outbound HTTP Client & RoundTripper

Package `httpclient` wraps `net/http` with composable rate limiting, circuit breaking (`circuitbreaker.Breaker`), exponential-backoff retries (`retry.Config`) with lazy body buffering (skipping the 10 MiB buffer when `Attempts <= 1` or for non-idempotent requests; retries are limited by default to idempotent methods and requests carrying an `Idempotency-Key` / `X-Idempotency-Key` header, opt out with `WithIdempotentRetryOnly(false)`), RFC 9110 `429 Too Many Requests` + `Retry-After` backoff clamping, context-scoped lock-free `BatchThrottleGuard` fast-fail abort coordination (`NewBatchThrottleGuard`, `WithBatchThrottleGuard`, `BatchThrottleGuardFromContext`, `ErrBatchThrottled`), per-attempt observer hooks (`AttemptInfo`, `WithOnAttempt`), deterministic clock injection (`clock.Clock`), and RED metrics (`metrics.Counter` / `metrics.Histogram`).

## Usage

```go
package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/httpclient"
	"github.com/abeta-dev/go-libs/retry"
)

func main() {
	cb := circuitbreaker.NewConsecutiveBreaker(5, 30*time.Second)
	client := httpclient.New(
		httpclient.WithCircuitBreaker(cb),
		httpclient.WithRetry(retry.Config{
			Attempts:    3,
			InitialWait: 100 * time.Millisecond,
			MaxWait:     2 * time.Second,
			Strategy:    retry.ExponentialJitter,
		}),
	)

	// Coordinate sibling requests in a batch so one HTTP 429 aborts remaining calls before dialing.
	guard := httpclient.NewBatchThrottleGuard()
	batchCtx := httpclient.WithBatchThrottleGuard(context.Background(), guard)
	req, _ := http.NewRequestWithContext(batchCtx, http.MethodGet, "https://api.example.com/resource", nil)
	if resp, err := client.Do(req); errors.Is(err, httpclient.ErrBatchThrottled) {
		_ = guard.Reason()
	} else if err == nil {
		_ = resp.Body.Close()
	}
}
```
