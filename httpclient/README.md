# `httpclient` — Resilient Outbound HTTP Client & RoundTripper

Package `httpclient` wraps `net/http` with composable rate limiting, circuit breaking (`circuitbreaker.Breaker`), exponential-backoff retries (`retry.Config`) with lazy body buffering (skipping the 10 MiB buffer when `Attempts <= 1` or non-idempotent under `WithIdempotentRetryOnly(true)`), RFC 9110 `429 Too Many Requests` + `Retry-After` backoff clamping, per-attempt observer hooks (`AttemptInfo`, `WithOnAttempt`), deterministic clock injection (`clock.Clock`), and RED metrics (`metrics.Counter` / `metrics.Histogram`).

## Usage

```go
package main

import (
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
	_ = client
}
```
