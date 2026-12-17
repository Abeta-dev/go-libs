---
name: go-libs-resilience
description: Resilience, concurrency, caching (prefix/tag invalidation + FetchStatus), and lifecycle patterns using github.com/abeta-dev/go-libs@v0.12.0 (retry, circuitbreaker, ratelimit, workerpool, cache, async, shutdown, fsm, clock, metrics — 100.0% statement coverage). Use when hardening external calls, background workers, caches, or state machines.
---

# `go-libs-resilience` Subskill (`@v0.12.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/retry`
- `github.com/abeta-dev/go-libs/circuitbreaker`
- `github.com/abeta-dev/go-libs/ratelimit`
- `github.com/abeta-dev/go-libs/workerpool`
- `github.com/abeta-dev/go-libs/cache`
- `github.com/abeta-dev/go-libs/async`
- `github.com/abeta-dev/go-libs/shutdown`
- `github.com/abeta-dev/go-libs/fsm`
- `github.com/abeta-dev/go-libs/clock`
- `github.com/abeta-dev/go-libs/metrics`

## 1. Layered Outbound Call Hardening (`circuitbreaker` + `retry`)

Wrap outbound calls with `circuitbreaker.NewConsecutiveBreaker` (or `NewRatioBreaker`) and `retry.Do` / `retry.DoWithResult` with `retry.Config`:

```go
breaker := circuitbreaker.NewConsecutiveBreaker(5, 30*time.Second)

err := retry.Do(ctx, retry.Config{
	Attempts:    3,
	InitialWait: 100 * time.Millisecond,
	MaxWait:     2 * time.Second,
	Strategy:    retry.ExponentialJitter,
}, func(ctx context.Context) error {
	return breaker.Execute(ctx, func() error {
		return client.SendPayout(ctx, req)
	})
})
```

## 2. Stampede-Safe Caching with Tag/Prefix Invalidation & `FetchStatus` (`cache`)

Use `cache.NewTypedCache[T]` with `GetOrFetchWithStatus` / `GetOrFetchWithTags` to coalesce concurrent cache misses via singleflight, return `FetchStatus` (`HIT` / `MISS` / `COALESCED`) for `X-BFF-Cache` headers, and invalidate on write-through mutations via `DeletePrefix(prefix)`, `SetWithTags(...)`, and `InvalidateTag("screen:people")`:

```go
memCache := cache.NewTypedCache[TenantConfig](
	cache.WithCapacity[TenantConfig](5000),
	cache.WithEvictionPolicy[TenantConfig](cache.EvictionLRU),
)

cfg, status, err := memCache.GetOrFetchWithTags(
	ctx, "screen:people:"+tenantID, 5*time.Minute, []string{"screen:people"},
	func(ctx context.Context) (TenantConfig, error) {
		return repo.FetchTenantConfig(ctx, tenantID)
	},
)
w.Header().Set("X-BFF-Cache", status.String()) // "HIT", "MISS", or "COALESCED"
// On write-through mutation:
memCache.InvalidateTag("screen:people")
memCache.DeletePrefix("screen:people:")
```

## 3. Bounded Concurrency & State Machines (`workerpool`, `async`, `fsm`)

- Prohibit naked `go func()` in production paths. Use `workerpool.New(workers, queueSize)` with `Submit` / `SubmitContext` and `Stop()` for panic-isolated background execution.
- Use `async.Go`, `async.GoCtx`, `async.Parallel`, and `async.ParallelLimit` when fanning out bounded concurrent tasks inside a request.
- Use `fsm.NewMachine[S](fsm.Transition[S]{From: "PENDING", To: "CONFIRMED"})` and `m.CanTransition(from, to)` / `m.ValidateTransition(from, to)` for O(1) declarative state validation.

## 4. Deterministic Time & Graceful Shutdown (`clock` & `shutdown`)

- Inject `clock.Clock` (`clock.NewReal()` in production, `clock.NewFake(t0)` in unit tests) into caches, circuit breakers, and rate limiters for deterministic testing without `time.Sleep`.
- Trap `SIGINT`/`SIGTERM` with `shutdown.New(shutdown.WithTimeout(15 * time.Second))` and `Register` cleanup hooks (`srv.Shutdown`, `poolWorker.Stop`, `dbPool.Close`, `memCache.Stop`) followed by `mgr.Wait()`.
