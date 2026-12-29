---
name: go-libs-resilience
description: Resilience, concurrency, bounded async batching (batcher), UTC daily spend circuit breaker (budgetguard), per-key CAS proactive token refresh (tokenmgr), caching (stale-while-revalidate GetOrFetchSWR, background TTL sweeping across all 4 policies, prefix/tag invalidation + FetchStatus), bounded rate limiting (WithMaxKeys, AllowRemaining, RealIPStrict, StrictRealIPOptions, RealIPWithOptions), and lifecycle patterns using github.com/abeta-dev/go-libs@v0.26.0 (retry, batcher, budgetguard, circuitbreaker, ratelimit, workerpool, cache, async, shutdown, fsm, clock, metrics, tokenmgr — 100.0% statement coverage). Use when hardening external calls, background workers, event batchers, daily spend caps, token refresh managers, caches, rate limiters, or state machines.
---

# `go-libs-resilience` Subskill (`@v0.26.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/retry`
- `github.com/abeta-dev/go-libs/batcher`
- `github.com/abeta-dev/go-libs/budgetguard`
- `github.com/abeta-dev/go-libs/circuitbreaker`
- `github.com/abeta-dev/go-libs/ratelimit`
- `github.com/abeta-dev/go-libs/workerpool`
- `github.com/abeta-dev/go-libs/cache`
- `github.com/abeta-dev/go-libs/async`
- `github.com/abeta-dev/go-libs/shutdown`
- `github.com/abeta-dev/go-libs/fsm`
- `github.com/abeta-dev/go-libs/clock`
- `github.com/abeta-dev/go-libs/metrics`
- `github.com/abeta-dev/go-libs/tokenmgr`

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

Use `cache.NewTypedCache[T]` with `GetOrFetchWithStatus` / `GetOrFetchWithTags` / `GetOrFetchSWR` (`WithMaxSWRConcurrency`, `WithSWRRefreshTimeout`) to coalesce concurrent cache misses via singleflight, serve stale-while-revalidate hits (`FetchStatusStale`) while running at most one bounded, timeout-capped, panic-isolated background refresh goroutine drained by `Close()`, return `FetchStatus` (`HIT` / `MISS` / `COALESCED` / `STALE`) for `X-BFF-Cache` headers, sweep expired entries proactively in the background across ALL eviction policies (`SampledLRU`, `LRU`, `LFU`, `FIFO`) via `WithEvictionInterval`, and invalidate on write-through mutations via `DeletePrefix(prefix)`, `SetWithTags(...)`, and `InvalidateTag("screen:people")`:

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
- Trap `SIGINT`/`SIGTERM` with `shutdown.New(15 * time.Second)` and register cleanup hooks in phases: `RegisterPhase(shutdown.PhaseIngress, "http", srv.Shutdown)`, `Register("workers", ...)` for `poolWorker.Stop`, and `RegisterPhase(shutdown.PhaseResources, ...)` for `dbPool.Close` / `memCache.Close`, followed by `mgr.Wait()`. Hook errors come back wrapped with the hook name.

## 5. Bounded Multi-Consumer Rate Limiting (`ratelimit`)

- The default key is the canonical direct peer (`r.RemoteAddr`, with IPv4-mapped IPv6 unmapped to IPv4 and IPv6 canonicalized): `X-Forwarded-For` / `X-Real-IP` are ignored unless `WithTrustedProxies` names the proxy range (Gin: `ginmw.GlobalRateLimitWithOptions` / `ginmw.AuthRateLimitWithOptions` / `ginmw.RateLimitWithLimiterOptions` delegating directly to `ratelimit.NewWithLimiterOptions`; the old `c.ClientIP()` key is `ginmw.LegacyClientIPKeyFunc`, deprecated).
- Extract client IPs safely behind reverse proxies with `ratelimit.RealIPStrict(r, trusted...)` or `ratelimit.RealIPWithOptions(r, append(ratelimit.StrictRealIPOptions(trusted...), ratelimit.WithIPv6PrefixMask(64))...)` (stops fail-closed at malformed XFF hops, always ignores `X-Real-IP`, and mitigates IPv6 `/64` host-bit rotation; prefer over backward-compatible `RealIP`), combine with `ratelimit.WithTrustedPlatformHeader("CF-Connecting-IP")` behind edge proxies with static CIDRs, or use `ratelimit.WithServerlessPlatformHeader("X-Vercel-Forwarded-For")` on serverless platforms without static proxy CIDRs (both fail closed to `RemoteAddr` on blank/invalid header names or missing/malformed/duplicate headers).
- Bound memory under distributed IP floods with `ratelimit.WithMaxKeys(100_000)` on `New`, `NewTokenBucket`, `NewSlidingWindow`, and `NewWithLimiterOptions` (which applies `WithMaxKeys` via `MaxKeysSetter.SetMaxKeys` on pre-constructed limiters), evaluate atomically without TOCTOU races via `AllowRemaining(key)`, and customize keys, 429 envelopes, headers, and observer hooks via `NewWithLimiterOptions` (`WithKeyFunc`, `WithOnLimitHandler`, `WithLimitHeaders`, `WithMetrics(Metrics{OnAllow, OnLimit})`).

## 6. Bounded Async Event Batching, Daily Spend Caps & Anti-Stampede Token Refresh (`batcher`, `budgetguard`, `tokenmgr`)

- Buffer high-frequency events or writes using `batcher.New[T](flushFn, batcher.WithFlushSize(100), batcher.WithFlushInterval(time.Second), batcher.WithMaxBuffer(1000), batcher.WithOverflowPolicy(batcher.DropOldest), batcher.WithOnError(errFn))` and register `b.Close(ctx)` with `shutdown.Manager` for guaranteed zero-leak drain.
- Cap daily UTC paid external API or LLM spend with exact `int64` micro-unit accounting using `budgetguard.New(dailyLimitMicros, budgetguard.WithClock(fn))` (`Allow`, `TrySpend`, `ReserveUSD`, `Refund`, `Snapshot`, `USDToMicros`) with automatic UTC midnight rollover and zero floating-point drift.
- Deduplicate OAuth/service-token refreshes per key via `tokenmgr.New[K, T](refreshFn, tokenmgr.WithRefreshBefore(2*time.Minute), tokenmgr.WithMaxKeys(4096), tokenmgr.WithClock(fn))` with cold-boot `Seed(key, tok)`, unexpired cached-token fallback in `Get` when a proactive refresh fails during an IdP outage, atomic singleflight `ForceRefresh(ctx, key, isStale)` (single-winner `rotated` indicator for single-writer persistence), context-cancelable singleflight waits, and CAS `Invalidate` / `InvalidateIf` protection against stale cache writes.
