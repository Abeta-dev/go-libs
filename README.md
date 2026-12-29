# go-libs · latest published v0.25.0

Production Go microservices frequently reimplement identical operational plumbing—circuit breakers, rate limiters, singleflight caching, worker pools, structured error hierarchies, and graceful shutdown—leading to inconsistent behavior and dependency sprawl across services. `go-libs` provides a unified suite of 70 packages and HTTP/Gin middleware with verified statement coverage under a single module BOM. Each package is independently importable with zero business domain logic, delivering hardened operational primitives without framework lock-in.

[![Go Reference](https://pkg.go.dev/badge/github.com/abeta-dev/go-libs.svg)](https://pkg.go.dev/github.com/abeta-dev/go-libs)
[![Docs Portal](https://img.shields.io/badge/docs-abeta--dev.github.io%2Fgo--libs-00ADD8?logo=read-the-docs&logoColor=white)](https://abeta-dev.github.io/go-libs/)
[![llms.txt](https://img.shields.io/badge/llms.txt-AI--Ready-7C3AED)](https://abeta-dev.github.io/go-libs/llms.txt)
[![Code Quality: golangci-lint](https://img.shields.io/badge/code%20quality-golangci--lint-brightgreen?logo=go)](https://golangci-lint.run/)
[![CI](https://github.com/abeta-dev/go-libs/actions/workflows/ci.yml/badge.svg)](https://github.com/abeta-dev/go-libs/actions/workflows/ci.yml)
[![Coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/abeta-dev/go-libs/main/.github/badges/coverage.json)](#-verified-statement-coverage-status)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/abeta-dev/go-libs/badge)](https://scorecard.dev/viewer/?uri=github.com/abeta-dev/go-libs)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Shared, zero-business-logic Go libraries and middleware for cloud-native microservices.

> 📖 **Engineering Documentation & Architecture Blueprint**  
> Complete subsystem guides, module selection flowcharts, architectural rationales, and execution topologies:  
> - 🏛️ **[System Architecture & Blueprint](docs/ARCHITECTURE.md)** (Topology, Layering Boundaries, Middleware Order)  
> - 📜 **[Changelog & Release Record](CHANGELOG.md)** (latest published v0.25.0 release ledger, API errata, and evolution)
> - 🏷️ **[Versioning & Stability Matrix](docs/VERSIONING.md)** (Semantic versioning contracts and package tiers)  
> - ⚡ **[Performance Benchmarks](BENCHMARKS.md)**  
> - 📝 **[Decisions & Architecture Records](docs/adr/0001-domain-decoupling-and-audit-sink.md)**  

Each package is independently importable, fully tested with verified statement coverage across critical paths, and has **no dependency on any external business domain layer**. All 70 root packages live under the root `go.mod` BOM to guarantee version lock-step across every service that imports them, while heavy optional SDK integrations (`telemetry/otlp` in `telemetry/otlp/go.mod`) live in opt-in standalone submodules so their dependency graphs never leak into root module consumers.

### Multi-Package Root "BOM" + Opt-In Standalone Submodules

This repository uses a **Single-Module Root BOM** (`go.mod` at the root of `go-libs`) covering all 70 core packages, paired with opt-in standalone submodules (currently [`telemetry/otlp`](telemetry/otlp/README.md) with its own `telemetry/otlp/go.mod` and synchronized `telemetry/otlp/v0.25.0` release tag) for heavy SDK integrations.

**Why is this the best "BOM" (Bill of Materials) way?**
By keeping all 70 core packages under `github.com/abeta-dev/go-libs@v0.25.0` while isolating heavy optional SDK exporters in standalone submodules (`github.com/abeta-dev/go-libs/telemetry/otlp@v0.25.0`), you guarantee version lock-step across interconnected middleware packages (`db`, `recovery`, `ratelimit`, `cache`, `workerpool`, `metrics`, `retry`, `telemetry`) without forcing OpenTelemetry SDK/exporter dependencies into root consumers.

### Minimal-Footprint Imports

Despite living in a single module, each package resolves independently in Go's dependency graph. Importing lightweight leaf packages (such as `shutdown`, `retry`, `sliceutil`, `env`, or `apperror`) pulls **zero heavy third-party frameworks** (`gin`, `pgx`, or `opentelemetry`) into your `go.sum` or compiled binary.

You can verify this claim in 30 seconds from a clean scratch directory:

```bash
# 1. Create an isolated scratch module
mkdir -p /tmp/verify-leaf && cd /tmp/verify-leaf
go mod init verify-leaf

# 2. Write a minimal app importing only shutdown
cat << 'EOF' > main.go
package main

import (
	"fmt"
	"time"
	"github.com/abeta-dev/go-libs/shutdown"
)

func main() {
	sm := shutdown.New(5 * time.Second)
	fmt.Println("Graceful shutdown manager ready:", sm != nil)
}
EOF

# 3. Resolve dependencies
go get github.com/abeta-dev/go-libs@v0.25.0
go mod tidy

# 4. Prove no heavy frameworks exist in go.sum (exits 0 with zero output if clean)
grep -E 'gin-gonic|jackc/pgx|opentelemetry' go.sum || echo "VERIFIED: Zero heavy dependencies in go.sum"
```

> 🛡️ **Continuous CI Regression Guard**: Every pull request runs [`scripts/check_leaf_imports.sh`](scripts/check_leaf_imports.sh) in an isolated sandbox across 64 minimal-footprint leaf packages (and verifies 57 Depth-0 pure internal leaves) to ensure no heavy framework can ever quietly leak into lightweight primitives.

---

## Installation

```bash
go get github.com/abeta-dev/go-libs@v0.25.0
```

Requirements:
- Go `1.26.0` or higher

---

## Quick Start: Headline Packages

### 1. `retry` — Context-Aware Backoff & Jitter
Declarative execution with exponential jitter backoff, deadline awareness, and non-retryable error short-circuiting:
```go
import (
	"context"
	"time"

	"github.com/abeta-dev/go-libs/retry"
)

cfg := retry.Config{
	Attempts:    3,
	InitialWait: 100 * time.Millisecond,
	MaxWait:     2 * time.Second,
	Strategy:    retry.ExponentialJitter,
}

err := retry.Do(ctx, cfg, func(ctx context.Context) error {
	return fetchRemoteData(ctx)
})
```

### 2. `circuitbreaker` — Fail-Fast 3-State Machine
Protects downstream dependencies using consecutive failures or failure ratio thresholds with immediate short-circuiting when open:
```go
import (
	"context"
	"time"

	"github.com/abeta-dev/go-libs/circuitbreaker"
)

// Trips open after 3 consecutive failures; re-tests after 500ms
cb := circuitbreaker.NewConsecutiveBreaker(3, 500*time.Millisecond)

err := cb.Execute(ctx, func() error {
	return queryExternalService(ctx)
})
```

### 3. `ratelimit` — Token Bucket & Sliding Window
In-memory multi-tenant rate limiting and standard HTTP middleware with RFC-compliant `RateLimit-*` headers:
```go
import (
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/ratelimit"
)

// Standalone in-memory rate limiter (100 req / minute)
limiter := ratelimit.NewTokenBucket(100, time.Minute)
if !limiter.Allow("tenant-client-ip") {
	// 429 Too Many Requests
}

// Or as standard HTTP middleware with RFC headers
handler := ratelimit.New(100, time.Minute)(nextHandler)
```

### 4. `cache` — Singleflight Stampede-Protected In-Memory Cache
Generic typed cache with singleflight request coalescing (`GetOrFetch`), TTL expiration, and pluggable eviction policies:
```go
import (
	"context"
	"time"

	"github.com/abeta-dev/go-libs/cache"
)

c := cache.NewTypedCache[UserProfile](
	cache.WithCapacity[UserProfile](10_000), // LRU eviction by default
)

// Singleflight prevents concurrent thundering herd queries for identical keys
profile, err := c.GetOrFetch(ctx, "user:123", 5*time.Minute, func(ctx context.Context) (UserProfile, error) {
	return loadUserFromDB(ctx, 123)
})
```

### 5. `workerpool` — Bounded Panic-Safe Concurrency
Fixed-size worker pools with task buffering, metric collection, and graceful drain-and-stop:
```go
import (
	"github.com/abeta-dev/go-libs/workerpool"
)

// 4 concurrent workers, queue buffer of 100 tasks
wp := workerpool.New(4, 100)
defer wp.Stop() // drains remaining queue before shutting down

_ = wp.Submit(func() {
	processJob(job)
})
```

### 6. `env` — Zero-Dependency Typed Environment Parsing
Safe environment parsing with sensible fallbacks and zero external reflection dependencies:
```go
import (
	"time"

	"github.com/abeta-dev/go-libs/env"
)

port := env.Int("PORT", 8080)
dbTimeout := env.Duration("DB_TIMEOUT", 5*time.Second)
isProduction := env.Bool("PRODUCTION", true)
appName := env.String("APP_NAME", "order-service")
```

### 7. `apperror` — Structured Domain Error Hierarchy
Canonical typed error codes mapping cleanly to HTTP status codes with `errors.Is` support:
```go
import (
	"github.com/abeta-dev/go-libs/apperror"
)

func FindUser(id string) (*User, error) {
	return nil, apperror.NotFound("user not found")
}

// Check error codes with standard errors.Is semantics
if apperror.Is(err, apperror.CodeNotFound) {
	status := err.(*apperror.Error).GetStatus() // 404
}
```

---

## Why go-libs vs. Alternatives?

Go developers frequently face a choice between assembling dozens of single-purpose third-party packages (each with differing API idioms, logging adapters, and maintenance cadences) or maintaining bespoke operational code in every repository. `go-libs` provides a deliberate middle ground: a unified BOM of standard operational primitives with zero business domain logic and zero framework lock-in.

| Capability | Common Alternative | Why Choose `go-libs`? | Trade-offs & When to Use Alternative |
|---|---|---|---|
| **Circuit Breaker** | `sony/gobreaker` | Native support for both consecutive-failure and failure-ratio algorithms, built-in metrics adapters, context-aware execution, and zero external dependencies. | `sony/gobreaker` is a mature industry standard; choose it if you need its specific cyclic generation model or custom count windows without adopting our metrics interface. |
| **Retry & Backoff** | `cenkalti/backoff` | Clean, declarative `retry.Do` and `retry.DoWithResult[T]` APIs with native exponential jitter, deadline cancellation, and automatic classified non-retryable error short-circuiting. | `cenkalti/backoff` offers dedicated ticker implementations and complex custom retry state machines; choose it if you need streaming retry tickers rather than function invocation. |
| **Rate Limiter** | `uber-go/ratelimit` | Multi-tenant keyed limiters (`TokenBucket`, `SlidingWindow`), CIDR proxy header resolution, and RFC-compliant `RateLimit-*` HTTP headers. | `uber-go/ratelimit` uses an atomic leaky bucket designed for ultra-high-throughput request pacing; choose it if you need microsecond-level smooth pacing for outbound traffic rather than inbound multi-tenant HTTP throttling. |
| **In-Memory Cache** | `dgraph-io/ristretto` / `allegro/bigcache` | Generic type safety (`[T]`), built-in singleflight request coalescing (`GetOrFetch` prevents thundering herds), pluggable eviction policies (SampledLRU, LRU, LFU, FIFO), and zero CGo/unsafe code. | `ristretto` and `bigcache` are optimized for high concurrency with millions of entries using off-heap buffers or complex TinyLFU pipelines; choose them if you are caching tens of gigabytes of data where GC pause reduction is paramount. |

---

## Reference Blueprint Microservice & Cloud-DevOps Suite

A complete, runnable reference implementation composing `ginmw`, `cache`, `workerpool`, `health`, `logger`, `metrics`, `circuitbreaker`, `retry`, and `shutdown` into a unified production service is available in [**`examples/microservice/`**](examples/microservice/):

```bash
# Run the reference microservice
go run ./examples/microservice

# Run its end-to-end integration tests
go test -v -race ./examples/microservice

# Build the distroless minimal Docker container (<18MB, non-root UID 65532)
docker build -t microservice:1.0.0 -f examples/microservice/Dockerfile .

# Deploy via production Kubernetes Helm Chart (with HPA, PDB, ServiceMonitor)
helm upgrade --install microservice ./deploy/helm/microservice
```

---

## Package Inventory

### 1. Framework-Agnostic Core Infrastructure & Resilience

| Package | Import suffix | Key exports & Description |
|---|---|---|
| `metrics` | `/metrics` | `Counter`, `Gauge`, `Histogram` interfaces and zero-allocation no-ops for pluggable Prometheus/OpenTelemetry instrumentation |
| `retry` | `/retry` | `Do`, `DoWithResult[T]`, `Config` with `Constant`, `Linear`, `Exponential`, `ExponentialJitter` backoff strategies |
| `circuitbreaker` | `/circuitbreaker` | `NewConsecutiveBreaker(maxFailures, timeout, opts...)`, `NewRatioBreaker(...)` — outbound 3-state machine |
| `clock` | `/clock` | `Clock`, `RealClock`, `FakeClock` — deterministic mockable time abstraction for sleep-free tests |
| `workerpool` | `/workerpool` | `New(workers, queueSize, opts...)`, `Submit(task) error`, `SubmitContext(ctx, task) error`, `WithMetrics`, `WithPanicHandler` |
| `cache` | `/cache` | `NewTypedCache[T](opts...)`, `GetOrFetchWithStatus`, `GetOrFetchSWR`, `FetchStatusStale`, `WithMaxSWRConcurrency`, `WithSWRRefreshTimeout`, `DeletePrefix`, `SetWithTags`, `InvalidateTag`, `FetchStatus` — generic singleflight stampede-protected cache with bounded stale-while-revalidate refresh and background TTL sweeping across all 4 policies (`SampledLRU`, `LRU`, `LFU`, `FIFO`) |
| `shutdown` | `/shutdown` | `New(timeout)`, `.Register(name, fn)`, `.RegisterPhase(phase, name, fn)`, `PhaseIngress`, `PhaseDefault`, `PhaseResources`, `.Execute(ctx)`, `.Wait()` — phased graceful teardown manager (ordered phases, concurrent hooks within a phase, hook-named errors) |
| `async` | `/async` | `Go`, `GoCtx`, `Parallel`, `ParallelLimit` — panic-safe goroutines and bounded concurrency orchestration |
| `batcher` | `/batcher` | `Batcher`, `New`, `FlushFunc`, `OverflowPolicy`, `DropOldest`, `DropNewest`, `Block`, `WithFlushSize`, `WithFlushInterval`, `WithMaxBuffer`, `WithOverflowPolicy`, `WithOnError`, `WithClock`, `Enqueue`, `Flush`, `Close` — generic bounded async event batcher with O(1) ring buffer and graceful drain |
| `budgetguard` | `/budgetguard` | `MicrosPerUnit`, `ErrBudgetExceeded`, `ErrInvalidAmount`, `Option`, `WithClock`, `Snapshot`, `Guard`, `New`, `USDToMicros`, `Allow`, `TrySpend`, `ReserveUSD`, `Refund` — zero-dependency concurrency-safe UTC daily spend circuit breaker in exact `int64` micro-units with automatic midnight rollover |
| `fsm` | `/fsm` | `NewMachine`, `ValidateTransition`, `CanTransition` — declarative in-memory finite state machine with O(1) transitions |
| `tokenmgr` | `/tokenmgr` | `Manager`, `New`, `Token`, `RefreshFunc`, `WithRefreshBefore`, `WithMaxKeys`, `WithClock`, `Get`, `Seed`, `ForceRefresh`, `Invalidate`, `InvalidateIf` — generic per-key anti-stampede CAS proactive token refresh manager with cold-boot seeding, atomic forced rotation & LRU bounds |

---

### 2. Functional Generics, Errors & Foundation

| Package | Import suffix | Key exports & Description |
|---|---|---|
| `sliceutil` | `/sliceutil` | `Reduce`, `GroupBy`, `Chunk`, `Unique`, `Flatten`, `First` — generic slice algorithms beyond standard `slices` |
| `maputil` | `/maputil` | `Merge`, `Filter` — generic type-safe map operations beyond standard `maps` |
| `apperror` | `/apperror` | `CodeNotFound`, `CodeUnauthorized`, `CodeConflict`, `New`, `Wrap`, `Is` — canonical structured domain errors |
| `buildinfo` | `/buildinfo` | `Info`, `Current`, `Merge`, `ShortCommit`, `AppVersion`, `HeaderValue`, `Map`, `AnyMap` — zero-dependency process build and VCS metadata extraction with HTTP-safe header formatting and `health` adapters |
| `configlayer` | `/configlayer` | `MergePolicy`, `PolicyPositiveCap`, `IntRule`, `Int64Rule`, `BoolRule`, `StringRule`, `Layer`, `Resolution`, `ResolveInt`, `ResolveInt64`, `ResolveBool`, `ResolveString` — generic typed layered configuration resolver with restrictive merge policies, monotonic positive caps, allowlists, and hard bounds clamping |
| `csvimport` | `/csvimport` | `NormalizeHeader`, `ColumnSpec`, `Options`, `Option`, `DefaultOptions`, `Row`, `Result`, `Parse`, `ParseWithOptions`, `WithLazyQuotes`, `WithTruncateOnRowLimit` — memory-bounded CSV ingestion with UTF-8 BOM handling, header normalization, alias mapping, bare-quote leniency, partial-row truncation, ragged-row safety, and 1-based line numbers |
| `env` | `/env` | `String`, `Int`, `Float64`, `Bool`, `Duration`, `Slice`, `MustString`, `MustInt`, `LoadDotEnv`, `LoadDotEnvOverload`, `ParseDotEnv` — zero-dependency typed OS environment parsers and `.env` loader |
| `featureflag` | `/featureflag` | `Source`, `Flag`, `Override`, `Decision`, `Store`, `MemoryStore`, `NewMemoryStore`, `Option`, `WithTTL`, `WithNow`, `Registry`, `NewRegistry`, `Bucket` — deterministic SHA-256 rollout feature-flag registry with TTL caching, write invalidation, and per-tenant overrides |
| `geoutil` | `/geoutil` | `EarthRadiusMeters`, `Point`, `HaversineMeters`, `BearingDegrees`, `CircularGeofence`, `GeofenceMatch`, `EvaluateCircular`, `PointInPolygon`, `EstimateETAMinutes` — WGS84 spherical distance, bearing, geofencing, and travel ETA estimation |
| `idgen` | `/idgen` | `New`, `MustNew`, `Validate`, `Split`, `Generator`, `NewGenerator`, `Alphabet`, `AlphabetBase62`, `AlphabetBase32`, `AlphabetBase64URL`, `AlphabetHex`, `WithEntropyBytes`, `WithSeparator`, `WithReader` — cryptographically random prefixed public ID generator |
| `impersonation` | `/impersonation` | `Mode`, `ModeReadOnly`, `ModeFull`, `Session`, `Policy` (`BlockedPathSuffixes`, `BlockedPathMatcher`, `BlockedMethodPathMatcher`, `AllowedReadOnlyPostPaths`), `Decision`, `WithSession`, `SessionFromContext`, `DefaultPolicy`, `EffectiveMode`, `NormalizePath`, `EvaluateRequest`, `ErrMutationBlocked`, `ErrPathBlocked`, `ErrSessionExpired`, `ErrInvalidMode`, `ErrPathTraversal` — zero-dependency RFC 8693 impersonation safety guard with fail-closed path traversal rejection, session expiry, sensitive prefix/suffix/method-path blocking, prefix-scoped read-only POST allowlisting, and read-only default evaluation |
| `logger` | `/logger` | `Default()`, `FromContext(ctx)`, `WithContext(ctx, l)`, `WithValueScrubber`, `NewTraceContextHandler` — context-aware structured `slog` with pluggable scrubbing and zero-OTel trace correlation |
| `markdownutil` | `/markdownutil` | `Link`, `LinkValidator`, `DefaultLinkValidator`, `SanitizeLinks`, `ExtractLinks` — single-pass `O(n)` safe Markdown inline link sanitizer and extractor |
| `phoneutil` | `/phoneutil` | `MinDigits`, `MaxDigits`, `MinCountryCodeDigits`, `MaxCountryCodeDigits`, `DefaultVisibleSuffix`, `ErrEmptyPhone`, `ErrInvalidPhone`, `ErrInvalidCountryCode`, `NormalizeE164`, `IsValidE164`, `StripPlus`, `Mask`, `MaskPreserveLast`, `SplitCountryCode` — zero-dependency ITU-T E.164 international phone normalization, strict validation, gateway `+` stripping, longest-prefix calling code splitting, and DPDP/GDPR-safe masking |
| `runtimesettings` | `/runtimesettings` | `Source`, `MapSource`, `FuncSource`, `WritableSource`, `WritableMapSource`, `NewWritableMapSource`, `Store`, `New`, `WithTTL`, `WithClock`, `WithOnError`, `Refresh`, `Int`, `Float64`, `Duration`, `Bool`, `String`, `Kind`, `Definition`, `Entry`, `Registry`, `NewRegistry`, `NewHTTPHandler`, `HTTPOption`, `WithActorFunc`, `WithMaxBodyBytes` — singleflight TTL-cached clamped runtime settings store with fail-safe last-known-good fallback, schema-typed writable `Registry` with secret redaction, and stdlib admin HTTP handler |
| `spacedrep` | `/spacedrep` | `Rating`, `State`, `CardState`, `Config`, `DefaultConfig`, `Retrievability`, `Next` — deterministic pure-math FSRS v4.5 spaced-repetition memory scheduling |
| `stringutil` | `/stringutil` | `OrDefault`, `FirstNonEmpty`, `NullIfBlank`, `MaskEmail`, `MaskPhone`, `TrimAndLower`, `Truncate`, `RandomStringFromReader`, `PrefixedID`, `PrefixedIDFromReader` — safe string operations and validated prefixed cryptographic identifiers |
| `piimask` | `/piimask` | `MaskPersonName`, `MaskIdentifier`, `HMACClientIP`, `HashClientIP` (deprecated), `ScrubOTPsAndSecrets`, `ScrubText`, `ScrubTextWithOptions`, `ScrubOption`, `ScrubCategory`, `WithPlaceholder`, `WithCategoryPlaceholder`, `WithRedactContactLinks`, `ScrubMap` — rune-safe PII masking, salted SHA-256 IP digests, OTP/secret scrubbing, configurable free-text & contact-link (`wa.link/`, `chat.whatsapp.com/`, `wa.me/`, `t.me/`) PII scrubbing with per-category placeholders, and recursive map redaction for DPDP/GDPR logs |
| `deltasync` | `/deltasync` | `Record`, `MergeStats`, `MergeResult`, `MergeLWW`, `PruneTombstones`, `MergeOption`, `WithMaxClockSkew`, `WithClock`, `WithStampOrigin`, `DefaultMaxClockSkew` — generic bidirectional LWW delta synchronization engine with tombstone-safe conflict resolution; far-future client timestamps are clamped to server time plus `DefaultMaxClockSkew`, and accepted records' `OriginDeviceID` is stamped from the caller's `deviceID` by default |
| `timeutil` | `/timeutil` | `NowIn(loc)`, `FormatIn`, `StartOfDay`, `EndOfDay`, `DateOnly`, `ParseISODate`, `AddBusinessDays`, `CalendarDaysBetween`, `FiscalYearRange` — parametric time helpers, strict ISO date parsing, DST-safe calendar day diffs, and fiscal year ranges |
| `cryptoutil` | `/cryptoutil` | `Keyring`, `NewKeyring`, `DeriveKeyHKDF`, `FieldCipher`, `NewFieldCipher`, `ConstantTimeEqual`, `SignHMACSHA256Hex`, `VerifyHMACSHA256Hex`, `SignHMACSHA256Base64`, `VerifyHMACSHA256Base64`, `SignedTokenCodec`, `NewSignedTokenCodec`, `GenerateTempPassword(n)`, `HashPassword(pwd)`, `ComparePassword(hash, pwd)` — fail-closed AES-256-GCM field AEAD + HKDF keyring, constant-time HMAC-SHA256 hex/Base64, compact signed JSON tokens, and bcrypt (cost 12) |
| `uuidutil` | `/uuidutil` | `New`, `NewString`, `NewV7`, `NewV7String`, `Parse`, `ParsePtr`, `MustParse`, `IsValid`, `IsNil` — centralized RFC 4122 / RFC 9562 UUID v4 & v7 operations |

---

### 3. Framework-Agnostic HTTP Middleware & Transport

Compatible with standard library `http.Handler`, Chi, Echo, or any Go HTTP framework.

| Package | Import suffix | Key exports & Description |
|---|---|---|
| `httpclient` | `/httpclient` | `DefaultTransport`, `NewInstrumented`, `New(opts...)`, `NewRoundTripper`, `WithRetry`, `WithIdempotentRetryOnly`, `AttemptInfo`, `WithOnAttempt`, `ErrBatchThrottled`, `BatchThrottleGuard`, `NewBatchThrottleGuard`, `WithBatchThrottleGuard`, `BatchThrottleGuardFromContext`, `WithCircuitBreaker`, `WithRateLimiter` — resilient composed HTTP transport client with lazy retry buffering, context-scoped batch throttle abort guard, and `429`/`Retry-After` handling |
| `ratelimit` | `/ratelimit` | `New(cap, window, opts...)`, `NewWithLimiterOptions`, `MaxKeysSetter`, `RealIPStrict`, `StrictRealIPOptions`, `RealIPWithOptions`, `WithTrustedPlatformHeader`, `WithServerlessPlatformHeader`, `WithStrictXFFSuffix`, `WithIgnoreXRealIP`, `WithIPv6PrefixMask`, `WithMaxKeys`, `WithKeyFunc`, `WithOnLimitHandler`, `WithLimitHeaders`, `AllowRemaining`, `WithMetrics`, `WithTrustedProxies` — bounded in-memory rate limiting keyed by canonical direct peer by default (IPv4-mapped IPv6 unmapped, forwarded headers honoured only for explicitly trusted proxies or explicit serverless platform headers; `RealIPStrict` fails closed ignoring `X-Real-IP`) with dynamic `Retry-After` and RFC/`X-RateLimit-*` headers |
| `securityheaders` | `/securityheaders` | `New(opts...)`, `WithDisableHSTS()`, `WithHSTSOnlyOverHTTPS(bool)`, `WithHSTSPreload()`, `WithFrameOptionsResolver(...)`, `WithDisableFrameOptions()`, `WithCOOP(...)`, `WithDisableXSSProtection()`, `WithCacheControl(...)`, `WithCSPResolver(...)` — OWASP defensive security headers (static/dynamic per-request CSP, HSTS, X-Frame, COOP, SDUI cache control) |
| `bodylimit` | `/bodylimit` | `New(maxBytes)`, `MB(n)`, `KB(n)`, `String(bytes)` — HTTP request body size limiter preventing payload inflation attacks |
| `cacheepoch` | `/cacheepoch` | `DefaultHeaderName`, `Epochs`, `FormatHeader`, `FormatGlobalHeader`, `ParseHeader`, `ErrInvalidHeader`, `Store`, `MemoryStore`, `NewMemoryStore`, `Service`, `NewService`, `WithTTL`, `WithMaxEntries`, `WithClock`, `WithReadTimeout`, `WithOnError`, `Middleware`, `MiddlewareOption`, `WithHeaderName`, `WithUserIDFunc`, `WithExposeHeader`, `WithGlobalOnly`, `WithOmitZeroUser` — zero-dependency global & per-user `X-Cache-Epoch: g:<n>:u:<n>` (and global-only `g:<n>`) HTTP cache-invalidation protocol, bounded LRU singleflight TTL cache, and fail-open `net/http` middleware |
| `compress` | `/compress` | `Middleware(cfg...)`, `New(opts...)`, `WithSkipFunc(...)`, `Negotiate(acceptEncoding)`, `PrecompressedFileServer`, `PrecompressedFS` — SSE/WebSocket-safe RFC 9110 Brotli (`br`) & Gzip (`gzip`) compression plus `.br`/`.gz` static/SPA file server with CSRF `<meta>` injection |
| `etag` | `/etag` | `Middleware(opts...)`, `Compute`, `Match`, `WriteVersionedJSON`, `WithAppVersion`, `WithIgnoreJSONKeys` — RFC 9110 `ETag` / `304 Not Modified` with volatile JSON key stripping and `X-Client-App-Version` auto-bust |
| `loopbackguard` | `/loopbackguard` | `ValidateLoopbackAddr`, `IsLoopbackRemoteAddr`, `New(opts...)`, `Guard.Middleware`, `GenerateCSRFToken`, `WithExemptPaths`, `WithStrictReferer`, `WithFallbackCSRFHeaders`, `WithCSRFCookie`, `WithAutoNativeBypass` — loopback DNS-rebinding `Host` allowlist, Same-Origin/Referer guard, normalized segment-boundary exempt paths, and constant-time CSRF protection |
| `reverseproxy` | `/reverseproxy` | `Route`, `Config` (`DefaultHeaders`, `OnErrorWithRequest`), `Proxy`, `New`, `Proxy.CircuitStates`, `Proxy.RouteCircuitState`, `ErrInvalidHeader` — minimal-footprint allowlisted HTTP reverse proxy with per-route circuit breakers, body limits, fail-closed header allowlisting/validation, request-aware error hooks, and SSE flushing |
| `sse` | `/sse` | `NewStream`, `Handler`, `RelayStream`, `WithRelayHeartbeat`, `Hub`, `NewHub`, `WithMaxPerKey`, `WithMaxSilentPerKey`, `WithEvictOldest`, `WithEvictEvent`, `WithSlowConsumerPolicy`, `SlowConsumerDrop`, `SlowConsumerClose`, `WithMonotonicEventIDs`, `WithEventIDPrefix`, `WithMaxForKey`, `WithSilentMaxForKey`, `WithClientID`, `Subscribe`, `Publish`, `PublishJSON`, `PublishToKeys`, `PublishAll`, `Event`, `WithHeartbeat`, `WithRetry` — first-class Server-Sent Events (`text/event-stream`) streaming, upstream relay & sharded pub/sub hub |
| `httpmw` | `/httpmw` | `Chain`, `Use`, `ErrorWriter`, `Timeout`, `WithTimeoutExemptPaths`, `Logger`, `WithSkipPaths`, `WithRouteResolver`, `WithMinStatus`, `WithSlowThreshold`, `Recovery`, `WithRecoveryErrorWriter`, `NewMetricsTracker`, `WithServiceName`, `WithRuntimeMetrics`, `WithSkipFunc`, `WithMetricsRouteResolver`, `MetricsSnapshot`, `REDMetrics`, `MetricsEndpoint`, `RequireTenant`, `WithMembershipChecker`, `WithMembershipResolver`, `WithBypassRoles`, `WithTenantErrorWriter`, `LoopbackOnly`, `EdgeCache`, `EdgeCacheWithConfig`, `EdgeCacheConfig`, `ShouldEdgeCacheResponse`, `ShouldEdgeCacheResponseWithConfig`, `Idempotency`, `NewMemoryIdempotencyStore`, `WithMemoryIdempotencyLockTTL`, `WithMemoryIdempotencyResponseTTL`, `RequirePermissionWithOptions`, `RequireFeature`, `FeatureGateConfig`, `ImpersonationGuard`, `ImpersonationGuardConfig`, `ETag`, `LoopbackGuard`, `SSE` — zero-Gin, zero-pgx, zero-OTel stdlib `net/http` middleware suite with full `ginmw` parity |
| `tenantguard` | `/tenantguard` | `RequireTenant`, `Config`, `Principal`, `MembershipChecker`, `MembershipResolver`, `MembershipResolverFunc`, `WithMembershipResolver`, `MembershipResolverFromContext`, `WithTenantID`, `TenantIDFromContext` — zero-dependency `net/http` cross-tenant IDOR guard |
| `urlguard` | `/urlguard` | `Validate`, `Clean`, `IsBlockedIP`, `SafeDialContext`, `SafeDialFunc`, `ResolveAndValidateIPs`, `SafeCheckRedirect`, `WithAllowSingleLabelHost`, `WithStripSensitiveHeadersOnRedirect`, `WithResolver`, `WithAllowHTTP`, `WithAllowPrivateIPs`, `WithMaxRedirects` (N hops allowed, hop N+1 blocked) — zero-dependency SSRF-safe outbound URL validator, single-label host defense, private/metadata IP classifier, cross-origin auth-stripping redirect guard, and DNS-rebinding-resistant dialer |
| `requestid` | `/requestid` | `Middleware`, `FromContext(ctx)`, `Header` constant — W3C correlation ID propagation |
| `recovery` | `/recovery` | `Middleware(opts...)`, `WithLogger`, `WithPanicHook`, `WithErrorWriter`, `WithDisableDefaultLog` — `http.ErrAbortHandler`-compliant, header-guarded JSON panic recovery with structured `slog` output and custom error/panic hooks |
| `httputil` | `/httputil` | `OK`, `Created`, `NoContent`, `Error`, `ErrorFromDomain`, `ValidationError`, `DecodeJSON`, `DecodeOptionalJSON`, `DecodeJSONOptions`, `DefaultMaxJSONBodyBytes`, `ErrEmptyBody`, `ErrBodyTooLarge`, `ErrUnknownField`, `ErrNullBody`, `ErrTrailingData`, `ErrInvalidJSON`, `CORS`, `CORSConfig` (`MaxAge`), `NewCORSApplier`, `MergeVaryHeaders`, `HTTPSPreviewOriginPattern`, `MatchCORSOrigin`, `ValidateSafeURL`, `IsSafeHTTPURL`, `IsSafeHTTPSURL`, `SanitizeFilename`, `FormatContentDisposition` — standardized JSON envelopes, bounded single-value JSON request decoders, strict real-preflight CORS with `Vary` merging, safe URLs, and RFC 6266 headers |
| `pagination` | `/pagination` | `Parse(r)`, `NewResponse`, `NewTypedResponse[T]`, `PaginateSlice[T]`, `TimeIDCursor`, `EncodeTimeIDCursor`, `DecodeTimeIDCursor`, `ErrInvalidCursor` — offset & composite `(time.Time, ID)` keyset cursor pagination, response formatting, and generic slice pagination |
| `health` | `/health` | `New(checks...)`, `BuildInfo`, `WithBuildInfo`, `WithMetadata`, `WithTimeout`, `WithRedactErrors`, `LivenessHandler`, `ReadinessHandler`, `.Handler` — parallel HTTP probe service with zero-body `HEAD`, error redaction, and lock-free `runtime/metrics` |
| `idempotency` | `/idempotency` | `NewMemoryStore()`, `WithClock`, `Middleware`, `WithKeyScope`, `WithMaxResponseBytes`, `Store` (PostgreSQL via `idempotency/pgstore`; root `PGStore` helpers removed in `v0.16.0`) — two-phase tenant-scoped request deduplication with bounded response capture |
| `idempotency/pgstore` | `/idempotency/pgstore` | `New(db, opts...)`, `Store`, `DBTX`, `Option`, `WithLockTTL`, `WithResponseTTL`, `WithTableName`, `WithNowFunc`, `SchemaDDL` — decoupled PostgreSQL `pgx/v5` adapter implementing `idempotency.Store` |
| `validation` | `/validation` | `FormatErrors(err)` — human-readable validator/v10 struct validation error formatting |

---

### 4. Data Access & Security Primitives
 
| Package | Import suffix | Key exports & Description |
|---|---|---|
| `admintoken` | `/admintoken` | `Codec`, `NewCodec`, `Claims`, `MaxAllowedClockSkew`, `WithPreviousSecrets`, `WithClock`, `WithMaxClockSkew`, `WithIssuer`, `WithAudience`, `WithPrefix`, `WithDomain`, `WithDefaultTTL`, `EncodeEnvHash`, `DecodeEnvHash`, `VerifyPassword`, `VerifyBcrypt`, `VerifyCredentialBcrypt`, `VerifySHA256Hex` — stateless HMAC-SHA256 admin/impersonation bearer token codec with key rotation, `nbf`/`exp`/`iat` bounds, issuer/audience binding, `b64:` env-safe hash decoding, and cost-matched constant-time credential verification |
| `db` | `/db` | `Connect(ctx, url, opts)`, `WithTx(ctx, pool, fn)`, `WithQuerier(ctx, q)`, `GetQuerier(ctx, pool)`, `DBTX` interface — pgx connection pool & transaction wrapper |
| `sqlite` | `/sqlite` | `Open(ctx, path, opts...)`, `Wrap`, `WithImmediateTx`, `Migrate`, `Backup`, `Checkpoint` — driver-agnostic embedded SQLite WAL helper (`busy_timeout` / `foreign_keys` applied on every pooled connection by `Open`, `BEGIN IMMEDIATE`, `user_version`, atomic `VACUUM INTO`) |
| `rbac` | `/rbac` | `NewEngine()`, `Engine.Match(pattern, action)` — role-based access control engine |
| `rbaccontext` | `/rbaccontext` | `WithPermissions(ctx, perms)`, `Can(ctx, perm)`, `CanAny(ctx, perms...)` — permission helpers |
| `telemetry` | `/telemetry` | `NewTracerProvider(opts...)`, `WithTracerProvider`, `TraceAndSpanID`, `InitProvider(tp)`, `StartSpan(ctx, tracer, span)` — OpenTelemetry distributed tracing (standalone OTLP/HTTP bootstrap submodule at [`telemetry/otlp`](telemetry/otlp/README.md) with traces, metrics, batched JSON `/v1/logs` `LogExporter` / `NewLogExporter`, and trace-correlated `SlogHandler` / `NewSlogHandler`) |
| `hmacauth` | `/hmacauth` | `SignHTTPRequest`, `SignCanonicalRequest`, `VerifyCanonicalRequest`, `CanonicalRequest`, `CanonicalHost`, `ErrInvalidSignedHeader`, `SignRequestWithQuery`, `VerifySignatureWithQuery`, `CanonicalQuery`, `SignRequest`, `VerifySignature`, `NonceStore`, `NewNonceStore`, `ReplayGuard`, `IsPrivateOrTailscaleIP`, `Config`, `NewMiddleware` — zero-dependency canonical HMAC-SHA256 request signing (host + injective count-prefixed headers + query; `NewMiddleware` accepts only this host-covering form unless `Config.AllowLegacySignatures` is set), anti-replay nonce store, and private/Tailscale network guard |
| `fieldcrypto` | `/fieldcrypto` | `Keyring`, `NewKeyring`, `WithLegacyKey`, `WithInfo`, `WithEncInfo`, `WithMACInfo`, `WithMACKey`, `WithBlindIndexDerivator`, `WithBlindIndexNormalizer`, `WithEncoding`, `WithEmptyPassthrough`, `WithBlindIndexEmptyPassthrough`, `WithVersionPrefix`, `Encrypt`, `Decrypt`, `EncryptWithAAD`, `DecryptWithAAD`, `BlindIndex`, `VerifyBlindIndex`, `IsEncrypted`, `Close`, `ErrKeyringClosed` — versioned AES-256-GCM field-level encryption with HKDF-SHA256 subkey separation, wire-compatibility options (including independent blind-index empty passthrough), constant-time blind indexing, legacy-key fallback, and fail-closed shutdown key zeroization |
| `fileguard` | `/fileguard` | `Verify`, `New`, `Verifier`, `Result`, `StripImageMetadata`, `WithMaxZipEntries`, `WithMaxUncompressedBytes`, `WithMaxZipEntryBytes`, `WithImagePolyglotScanBytes`, `WithTextMarkupPrefixBytes`, `WithMaxCompressionRatio`, `WithAllowedMIMEs`, `WithAllowExternalOOXMLHyperlinks`, `WithAllowLegacySingleByteCSV`, `WithAllowLegacyOLE2`, `WithAllowPDFActiveContent`, `ErrUnsafeContent`, `ErrZipBomb`, `ErrMacroDetected`, `ErrPathTraversal`, `ErrMIMEMismatch`, `ErrEmptyPayload`, `ErrMalformedImage` — zero-dependency deep upload content verifier and lossless JPEG/PNG EXIF & metadata stripper (magic bytes, opt-in header-only image polyglot & prefix-only text/CSV screening, opt-in legacy OLE2 & single-byte CSV, `text/csv` compatibility, opt-in strict HTTP(S) OOXML hyperlinks, active SVG/HTML/XML masquerade blocking, ZIP/OOXML per-entry & cumulative zip-bomb, ZipSlip & macro rejection, PDF active-content screening with fail-closed `/ObjStm` object-stream inflation, lossless JPEG/PNG metadata stripping) |
| `forwardauth` | `/forwardauth` | `Handler`, `NewHandler`, `Config`, `CookieConfig`, `DefaultCookieConfig`, `HeaderConfig`, `DefaultHeaderConfig`, `Session`, `RevocationChecker`, `SanitizeReturnURI`, `MaxAllowedClockSkew`, `SetCookie`, `ClearCookie`, `ServeHTTP` — zero-dependency `__Host-` HMAC-SHA256 SSO session cookie issuer/verifier and reverse-proxy `forward_auth` handler with fail-closed revocation, trusted-proxy & allowed-host validation, `nosniff`/`no-store`, spoofed header stripping, CR/LF/BiDi rejection, and open-redirect hardened login redirects |
| `oauthstate` | `/oauthstate` | `PKCEPair`, `GeneratePKCE`, `VerifyPKCE`, `GenerateState`, `Sealer`, `NewSealer`, `WithNowFunc`, `StateStore`, `HashState`, `MemoryStateStore`, `NewMemoryStateStore`, `WithStoreClock`, `WithMaxEntries`, `WithRejectWhenFull`, `SealedStore`, `NewSealedStore`, `RedactError`, `BuildSafeCallbackRedirect`, `ErrStateNotFound`, `ErrStoreFull`, `ErrInvalidCallbackURL`, `ClassifyOAuthError`, `IsPermanentOAuthError` — zero-dependency OAuth 2.0 CSRF state, RFC 7636 PKCE, AES-256-GCM AAD sealed tokens, single-use `StateStore`/`SealedStore`, secret-safe `RedactError`, same-origin SPA callback redirects, and permanent-vs-transient error classifier |
| `obsring` | `/obsring` | `Ring`, `NewRing`, `RouteStats`, `RuntimeStats`, `DiagnosticsSnapshot`, `Recorder`, `NewRecorder`, `WithMaxRoutes`, `WithRouteWindowSize`, `WithMaxEvents`, `WithClock`, `LogEntry`, `SpanEntry`, `Hub`, `NewHub`, `HubSnapshot`, `WithLogCapacity`, `WithSpanCapacity`, `WithRecorderOptions`, `WithHubClock` — zero-dependency bounded generic diagnostics ring buffer, cardinality-capped per-route RED latency percentile snapshotter (`HTTPMiddleware`, lock-free `runtime/metrics`), and defensive-cloning log/span diagnostics hub |
| `revocation` | `/revocation` | `Backend`, `SubjectRevocationStore`, `MemoryBackend`, `NewMemoryBackend`, `Checker`, `NewChecker`, `WithPositiveTTL`, `WithNegativeTTL`, `WithMaxEntries`, `WithFailOpen`, `IsTokenRevoked`, `IsSubjectRevokedBefore`, `RevokeToken`, `RevokeSubject` — zero-dependency fail-closed positive+negative LRU JTI and subject revocation checker |
| `jwks` | `/jwks` | `GetECPublicKey`, `GetRSAPublicKey`, `GetPublicKey`, `NewResolver`, `WithMaxStaleAge`, `WithAllowInsecureHTTP` — thread-safe cached ES256 / RS256 JWKS public key resolver (https-only, stale fallback capped at `DefaultMaxStaleAge`) |

> [!NOTE]
> **Domain & Application Accelerators**:
> High-level business and application-layer capabilities (Multi-channel Notifications, PDF Generation with GST Invoice Templates, Transactional Outbox Engine with PostgreSQL DDL, Partitioned Audit Logging, Brotli/Gzip Streaming CSV Data Export, Zero-Leak Object Storage with Presigned URLs, and Lease-Fenced Periodic Job Scheduling) are maintained in the companion accelerator repository: [**`github.com/abeta-dev/go-app-kit`**](https://github.com/abeta-dev/go-app-kit).

---

### 5. Gin-Specific Middleware Pipeline (`ginmw`)

All Gin-specific middleware wrappers live in `ginmw` for uniform imports.

| Package | Import suffix | Key exports & Description |
|---|---|---|
| `ginmw` | `/ginmw` | `AuthMiddleware`, `GenerateToken`, `GetClaims`, `Compress`, `EdgeCache`, `EdgeCacheWithConfig`, `RateLimit`, `GlobalRateLimitWithOptions`, `AuthRateLimitWithOptions`, `RateLimitWithLimiterOptions`, `Recovery`, `RequestID`, `SecurityHeaders`, `Idempotency`, `Logger`, `RequireTenant`, `RespondSuccess`, `RespondError`, `REDMetrics` — unified Gin web framework middleware suite |

| Function | Purpose |
|---|---|
| `ginmw.AuthMiddleware()` | Validates Bearer JWT; injects `*Claims` into context |
| `ginmw.GenerateToken(claims, timeInMins)` | Mints signed HS256 access token with custom TTL (`claims *Claims, timeInMins int64`) |
| `ginmw.GetClaims(c)` | Extracts `*Claims` from gin context |
| `ginmw.RBAC(provider)` | Loads live DB permissions per request into context |
| `ginmw.RequirePermission(perm)` | Aborts 403 if context lacks exact permission |
| `ginmw.RequireAnyPermission(perms...)` | Aborts 403 if context lacks all listed permissions |
| `ginmw.AdminOnly()` | Restricts route to platform-admin roles |
| `ginmw.CORS(allowedOrigins)` | Hardened CORS (`*` auto-disables credentials; strict HTTPS DNS label matching; `CORSWithConfig` for full `httputil.CORSConfig`, preview regexes, and `403` preflight rejection) |
| `ginmw.Timeout(d, opts...)` | Request context deadline middleware (`WithTimeoutExemptPaths` for SSE/WebSocket routes) |
| `ginmw.GlobalRateLimit()` | IP token-bucket: 200 req/min keyed by direct peer (behind proxies use `GlobalRateLimitWithOptions`) |
| `ginmw.AuthRateLimit()` | IP token-bucket: 10 req/min keyed by direct peer (behind proxies use `AuthRateLimitWithOptions`; custom limiters use `RateLimitWithLimiterOptions`) |
| `ginmw.LimitBodyDefault()` | 2 MB max body for all API routes |
| `ginmw.LimitBodyAuth()` | 4 KB max body for auth endpoints |
| `ginmw.Compress(cfg...)` | SSE-safe RFC 9110 Brotli (`br`) & Gzip (`gzip`) response compression and request decompression |
| `ginmw.PrecompressedFileServer(dir, opts...)` | Precompressed `.br` / `.gz` static & SPA file server with optional CSRF `<meta>` injection (`PrecompressedFS` for `fs.FS`) |
| `ginmw.ETag(opts...)` | Version-gated `ETag` / `304 Not Modified` middleware (`WriteVersionedJSON` for direct handlers) |
| `ginmw.EdgeCache(maxAgeSeconds)` | Shared edge/CDN caching (`s-maxage`, `stale-while-revalidate=2N`, `Vary` append; `EdgeCacheWithConfig` with `EdgeCacheConfig`) |
| `ginmw.SecurityHeaders(name)` | OWASP defensive headers (`SecurityHeadersWithOptions` supports `WithDisableHSTS` / `WithCacheControl`) |
| `ginmw.LoopbackGuard(g)` | Local-first DNS-rebinding, Same-Origin, and per-boot CSRF guard (`NewLoopbackGuard`) |
| `ginmw.SSE(fn, opts...)` | First-class Server-Sent Events (`text/event-stream`) Gin handler adapter |
| `ginmw.RequestID()` | Injects/propagates `X-Request-ID` |
| `ginmw.Logger(opts...)` | Structured access log with `WithLogger`, `WithMinStatus`, and `WithSlowThreshold` filtering |
| `ginmw.Telemetry(service)` | OpenTelemetry W3C trace context extraction and span lifecycle |
| `ginmw.Idempotency(store)` | Two-phase HTTP request deduplication and response caching |
| `ginmw.RequireTenant(opts...)` | Enforces tenant presence and cross-tenant membership (`WithMembershipChecker`, `WithMembershipResolver`, `WithPrincipalExtractor`, `WithBypassRoles`) |
| `ginmw.RequireFeature(flagKey, cfg)` | Fail-closed tenant-scoped feature-flag gate (`FeatureGateConfig`, `403 FEATURE_DISABLED`, optional bypass & fail-open) |
| `ginmw.ImpersonationGuard(cfg)` | Fail-closed RFC 8693 impersonation safety guard (`ImpersonationGuardConfig`, optional `OnDeniedWriter`, `X-Impersonation-Active` / `X-Impersonation-Mode`, `401 IMPERSONATION_EXPIRED` / `403 IMPERSONATION_BLOCKED`) |
| `ginmw.RespondSuccess(c, data)` | Unified JSend-compatible 200 JSON response envelope |
| `ginmw.RespondError(c, status, code, msg)` | Unified JSend-compatible structured error response envelope |
| `ginmw.REDMetrics(tracker...)` | Thread-safe lock-free Rate, Errors, Duration middleware + latency buckets (`NewMetricsTracker`, `WithServiceName`, `WithRuntimeMetrics`, `WithSkipFunc`, `WithMetricsRouteResolver`, `MetricsSnapshot`, `Snapshot`, `Quantile`) |
| `ginmw.MetricsEndpoint(tracker...)` | Prometheus text (with canonical SLI `http_requests_total{service,status}`, `http_request_duration_seconds_bucket`, and optional Go runtime gauges) and JSON `/metrics` exposition handler |

---

## 📊 Verified Statement Coverage Status

Coverage across all 70 packages in `go-libs` is measured using Go's official statement-level coverage tool (`go test -short -coverprofile=coverage.out ./...`):

> **Overall Repository Statement Coverage: 100.0%** (Zero data races across `-race`)
> **Core Middleware Gate (`ginmw`): 100.0%**
> **Quality Standard: Strict per-package floor >= 85.0% enforced by `./scripts/check_coverage.sh`**

| Package | Purpose | Statement Coverage |
|---|---|---|
| `admintoken` | Stateless HMAC-SHA256 admin/impersonation bearer codec, `b64:` env hash decoding & constant-time password verification | **100.0%** |
| `apperror` | Canonical structured application error codes and helpers | **100.0%** |
| `async` | Panic-safe goroutines and bounded concurrency orchestration | **100.0%** |
| `batcher` | Generic bounded asynchronous event batcher with O(1) ring buffer, overflow policies & graceful drain | **100.0%** |
| `bodylimit` | HTTP middleware to cap request body sizes | **100.0%** |
| `budgetguard` | Zero-dependency concurrency-safe UTC daily spend circuit breaker in exact `int64` micro-units | **100.0%** |
| `buildinfo` | Process build & VCS metadata extraction (`Current`, `Merge`, `HeaderValue`, `Map`, `AnyMap`) | **100.0%** |
| `cache` | Generic singleflight stampede-protected multi-policy cache with prefix/tag invalidation and `FetchStatus` | **100.0%** |
| `cacheepoch` | Global & per-user `X-Cache-Epoch: g:<n>:u:<n>` HTTP cache-invalidation protocol, bounded LRU singleflight service & fail-open middleware | **100.0%** |
| `circuitbreaker` | Outbound resilience 3-state machine (Consecutive & Failure Ratio algorithms) | **100.0%** |
| `clock` | Deterministic mockable time abstraction with RealClock and advanceable FakeClock | **100.0%** |
| `compress` | SSE-safe Brotli (`br`) & Gzip (`gzip`) HTTP compression and precompressed `.br`/`.gz` SPA file server | **100.0%** |
| `configlayer` | Generic typed layered configuration resolver with merge policies, allowlists & hard bounds clamping | **100.0%** |
| `cryptoutil` | Multi-KID AES-256-GCM AEAD, HMAC-SHA256 hex/Base64, signed JSON tokens, and bcrypt password hashing | **100.0%** |
| `csvimport` | Memory-bounded CSV ingestion with UTF-8 BOM, header normalization, alias mapping, lazy quotes & row truncation | **100.0%** |
| `db` | Database Pool & Querier | **100.0%** |
| `deltasync` | Generic bidirectional LWW delta-sync engine with tombstone-safe conflict resolution | **100.0%** |
| `env` | Zero-dependency typed environment variable parsers (`Float64`, `Slice`) and `.env` loader | **100.0%** |
| `etag` | RFC 9110 `ETag` / `304 Not Modified` and version-gated JSON middleware with client auto-bust | **100.0%** |
| `featureflag` | Zero-dependency deterministic feature-flag registry with TTL caching, per-tenant overrides & SHA-256 rollout bucketing | **100.0%** |
| `fieldcrypto` | Versioned AES-256-GCM field encryption with HKDF-SHA256 subkey derivation, blind indexing & legacy fallback | **100.0%** |
| `fileguard` | Deep upload content verifier & lossless JPEG/PNG EXIF metadata stripper with magic bytes, active-content blocking, zip-bomb/ZipSlip & macro defense | **100.0%** |
| `forwardauth` | Zero-dependency `__Host-` HMAC-SHA256 SSO cookie issuer/verifier & reverse-proxy `forward_auth` handler | **100.0%** |
| `fsm` | Declarative in-memory finite state machine with O(1) state transitions | **100.0%** |
| `geoutil` | WGS84 spherical Haversine distance, bearing, circular/polygonal geofencing & travel ETA estimation | **100.0%** |
| `ginmw` | Unified Gin HTTP middleware chain & helper | **100.0%** |
| `health` | Parallel dependency health check and Kubernetes probe handler | **100.0%** |
| `hmacauth` | Zero-dependency canonical HMAC-SHA256 host/header/query signing, anti-replay `NonceStore`, and private/Tailscale peer guard | **100.0%** |
| `httpclient` | Resilient composed HTTP client (RateLimit -> CircuitBreaker -> Retry -> Timeout -> Transport) | **100.0%** |
| `httpmw` | Zero-Gin, zero-pgx, zero-OTel stdlib `net/http` middleware suite | **100.0%** |
| `httputil` | Standardized JSON response and error handlers | **100.0%** |
| `idempotency` | Two-phase HTTP request deduplication with tenant scoping & bounded response capture | **100.0%** |
| `idempotency/pgstore` | Decoupled PostgreSQL `pgx/v5` adapter implementing `idempotency.Store` | **100.0%** |
| `idgen` | Cryptographically random prefixed public ID generator with Base62/Base32/Base64URL/Hex strategies | **100.0%** |
| `impersonation` | Zero-dependency RFC 8693 impersonation safety guard with fail-closed path normalization & read-only default enforcement | **100.0%** |
| `jwks` | Thread-safe cached ES256 / RS256 JWKS public key resolver | **100.0%** |
| `logger` | Request-context aware structured logging with `slog`, sampling, and sensitive data redaction | **100.0%** |
| `loopbackguard` | Local-first loopback address, DNS-rebinding `Host`, Same-Origin, and constant-time CSRF guard | **100.0%** |
| `maputil` | Generic type-safe map operations | **100.0%** |
| `markdownutil` | Single-pass `O(n)` safe Markdown inline link sanitizer and extractor | **100.0%** |
| `metrics` | Framework-agnostic Counter, Gauge, Histogram interfaces | *N/A (Pure Interfaces)* |
| `oauthstate` | OAuth 2.0 CSRF state, RFC 7636 PKCE, AES-256-GCM AAD sealed tokens, single-use `StateStore`/`SealedStore`, `RedactError`, safe callback redirect & permanent-error classifier | **100.0%** |
| `obsring` | Bounded generic diagnostics ring buffer, per-route RED latency percentile snapshotter & log/span hub | **100.0%** |
| `pagination` | Offset-based request query parser and generic slice pagination | **100.0%** |
| `phoneutil` | Zero-dependency ITU-T E.164 phone normalization, validation, splitting & DPDP/GDPR masking | **100.0%** |
| `piimask` | Rune-safe PII masking, salted client IP digests, OTP/secret, contact-link & configurable free-text scrubbing | **100.0%** |
| `ratelimit` | IP rate limiters (TokenBucket, SlidingWindow) with CIDR proxy parsing | **100.0%** |
| `rbac` | Role-Based Access Control logic engine | **100.0%** |
| `rbaccontext` | Context-based permission lookup helpers | **100.0%** |
| `recovery` | Panic-to-JSON-500 middleware with structured logging & custom panic hooks | **100.0%** |
| `requestid` | Correlation ID generator and context propagator | **100.0%** |
| `retry` | Context-aware backoff and retry execution algorithms | **100.0%** |
| `reverseproxy` | Minimal-footprint allowlisted HTTP reverse proxy with per-route circuit breakers (`RouteCircuitState`), `DefaultHeaders`/`OnErrorWithRequest`, and SSE flushing | **100.0%** |
| `revocation` | Fail-closed positive+negative LRU cached JTI and subject revocation checker | **100.0%** |
| `runtimesettings` | Singleflight TTL-cached runtime settings store with fail-safe fallback, clamped typed accessors, schema-typed writable `Registry` & admin HTTP handler | **100.0%** |
| `securityheaders` | OWASP secure header injector middleware (`WithDisableHSTS`, `WithCacheControl`, `WithCSPResolver`) | **100.0%** |
| `shutdown` | Graceful concurrent teardown manager | **100.0%** |
| `sliceutil` | Generic slice algorithms (Reduce, GroupBy, Chunk, Unique, Flatten, First) | **100.0%** |
| `spacedrep` | Pure mathematical FSRS v4.5 spaced-repetition memory scheduling algorithm | **100.0%** |
| `sqlite` | Driver-agnostic embedded SQLite WAL helper (`BEGIN IMMEDIATE`, `user_version`, `VACUUM INTO`) | **100.0%** |
| `sse` | First-class Server-Sent Events (`text/event-stream`) streaming, upstream relay & sharded pub/sub `Hub` | **100.0%** |
| `stringutil` | Sensitive info masking, text helpers & validated cryptographic prefixed IDs | **100.0%** |
| `telemetry` | OpenTelemetry distributed tracing wrapper | **100.0%** |
| `tenantguard` | Zero-dependency `net/http` cross-tenant IDOR membership guard | **100.0%** |
| `timeutil` | Parametric time arithmetic, RFC parsing, business days, and timezone utilities | **100.0%** |
| `tokenmgr` | Generic per-key anti-stampede CAS proactive token refresh manager with LRU bounds | **100.0%** |
| `urlguard` | SSRF-safe outbound URL validator, private/metadata IP classifier & DNS-rebinding-safe dialer | **100.0%** |
| `uuidutil` | Centralized RFC 4122 UUID operations and validation | **100.0%** |
| `validation` | Declarative validation error formatter | **100.0%** |
| `workerpool` | Bounded panic-safe concurrent worker pool with metrics & options | **100.0%** |
| **Total Statement Coverage** | **Cumulative across all packages** | **100.0%** |

> *Note: The standalone reference microservice (`examples/microservice`) achieves 87.4% integration statement coverage.*

---

## 🔭 Local Observability Sandbox (Prometheus + Grafana)

Boot the entire microservice along with a live Prometheus scraper and pre-provisioned Grafana Golden Signals dashboard in one command:

```bash
docker compose -f deploy/docker-compose.observability.yml up --build
```
- **Microservice API**: `http://localhost:8080` (`/metrics`, `/health`, `/api/v1/items`)
- **Prometheus Scraper**: `http://localhost:9090`
- **Grafana Dashboard**: `http://localhost:3000` (auto-authenticated, view pre-configured **Microservice Golden Signals & Resilience** dashboard)

![Grafana Microservice Golden Signals & Resilience Dashboard](docs/assets/grafana-dashboard-preview.png)

> **Looking for full enterprise cluster-wide observability?**  
> Check out our companion platform repository: [**cloud-native-observability**](https://github.com/abeta-dev/cloud-native-observability) featuring the complete LGTM stack (Loki, Grafana, Tempo, Prometheus) + OpenTelemetry with ArgoCD GitOps and Google SRE SLO alerting!

---

## 🤖 AI Agent Skills & Multi-Model Context Routing

`go-libs` includes vendor-neutral **Agent Skills (`SKILL.md`)** and a root **[`AGENTS.md`](AGENTS.md)** router for any LLM coding agent (Antigravity, Gemini CLI, Claude Code, OpenAI Codex, Cursor, Windsurf):

| Skill | Path | Covered Packages |
| :--- | :--- | :--- |
| **`go-libs` (Umbrella)** | [`skills/go-libs/SKILL.md`](skills/go-libs/SKILL.md) | Full 70-package catalog router, architectural invariants, and truth gates |
| **`go-libs-resilience`** | [`skills/go-libs-resilience/SKILL.md`](skills/go-libs-resilience/SKILL.md) | `retry`, `batcher`, `budgetguard`, `circuitbreaker`, `ratelimit`, `workerpool`, `cache`, `async`, `shutdown`, `fsm`, `clock`, `metrics`, `tokenmgr` |
| **`go-libs-http-gin`** | [`skills/go-libs-http-gin/SKILL.md`](skills/go-libs-http-gin/SKILL.md) | `ginmw`, `httpmw`, `cacheepoch`, `compress`, `etag`, `loopbackguard`, `reverseproxy`, `sse`, `httpclient`, `httputil`, `pagination`, `idempotency`, `idempotency/pgstore`, `health`, `requestid`, `recovery`, `securityheaders`, `bodylimit`, `tenantguard`, `urlguard`, `validation` |
| **`go-libs-data-security`** | [`skills/go-libs-data-security/SKILL.md`](skills/go-libs-data-security/SKILL.md) | `admintoken`, `db`, `sqlite`, `rbac`, `rbaccontext`, `hmacauth`, `jwks`, `cryptoutil`, `fieldcrypto`, `fileguard`, `forwardauth`, `oauthstate`, `obsring`, `revocation`, `telemetry`, `logger` |
| **`go-libs-foundation`** | [`skills/go-libs-foundation/SKILL.md`](skills/go-libs-foundation/SKILL.md) | `apperror`, `buildinfo`, `configlayer`, `csvimport`, `deltasync`, `env`, `featureflag`, `geoutil`, `idgen`, `impersonation`, `markdownutil`, `phoneutil`, `piimask`, `runtimesettings`, `sliceutil`, `spacedrep`, `maputil`, `stringutil`, `timeutil`, `uuidutil` |

Machine-readable LLM context is also published at **[`llms.txt`](llms.txt)** (and served live at [`https://abeta-dev.github.io/go-libs/llms.txt`](https://abeta-dev.github.io/go-libs/llms.txt)).

---

## 🌐 Abeta Go Ecosystem

`go-libs` serves as the foundational operational layer across the 4-repository **Abeta Go Ecosystem**:

| Repository | Architectural Role | Live Documentation Portal | API Reference (`pkg.go.dev`) |
| :--- | :--- | :--- | :--- |
| **[`github.com/abeta-dev/go-libs`](https://github.com/abeta-dev/go-libs)** (`v0.25.0`) | Foundational zero-business-logic Go primitives: HTTP/Gin & stdlib `httpmw` middleware (full parity: SLI `MetricsTracker`, `RequireTenant`, `LoopbackOnly`, `EdgeCache`, zero-`pgx` `Idempotency`, feature gates & RFC 8693 impersonation guard), strict real-preflight CORS/URL/RFC 6266 helpers & bounded JSON decoding, SSRF `urlguard`, SSE streaming/relay/`Hub`, ETag, `cacheepoch` HTTP cache-invalidation epochs, loopback CSRF guard, allowlisted `reverseproxy`, deep upload `fileguard`, OAuth2 `oauthstate`, fail-closed `revocation`, CAS `tokenmgr`, async `batcher`, UTC daily spend `budgetguard`, `obsring`, stateless `admintoken` & `forwardauth`, clamped `runtimesettings`, prefixed `idgen`, VCS `buildinfo`, AEAD/HKDF field crypto + signed tokens (`cryptoutil`, `fieldcrypto`), `hmacauth`, `deltasync`, `configlayer`, `featureflag`, `impersonation`, `markdownutil`, `phoneutil`, `geoutil`, `csvimport`, `spacedrep`, resilience, concurrency, PostgreSQL (`db`, `idempotency/pgstore`) & embedded SQLite WAL, RBAC, and OpenTelemetry | [`abeta-dev.github.io/go-libs`](https://abeta-dev.github.io/go-libs/) | [`pkg.go.dev/github.com/abeta-dev/go-libs`](https://pkg.go.dev/github.com/abeta-dev/go-libs) |
| **[`github.com/abeta-dev/go-fintech-india`](https://github.com/abeta-dev/go-fintech-india)** (`v0.17.0`) | Zero-dependency Indian FinTech & statutory compliance engine (`21` domain files: exact `int64` paise `Money` math, GST `CGST+SGST`/`IGST`, TDS + Section 206AA, EPF/EPS & ESIC payroll calculators + ECR/CSV, Form 24Q TDS, Tally Prime XML vouchers, `GSTIN`, `PAN`, `Aadhaar` Verhoeff D5, offline `IFSC`/`MICR`, `UPI`, PII scanner/redactor, webhooks, Indian `FY`/Advance Tax, MCA Schedule III aging) | [`abeta-dev.github.io/go-fintech-india`](https://abeta-dev.github.io/go-fintech-india/) | [`pkg.go.dev/github.com/abeta-dev/go-fintech-india`](https://pkg.go.dev/github.com/abeta-dev/go-fintech-india) |
| **[`github.com/abeta-dev/go-app-kit`](https://github.com/abeta-dev/go-app-kit)** (`v0.28.0`) | **9** enterprise application workflow engines (`outbox`, `pdf` with Chromium CDP + wkhtmltopdf, `notifications` with 24h cascade router, `audit`, `export`, atomic local & S3/GCS `storage`, flock & Postgres `scheduler`, `expirywatch`, and DPDP/GDPR `consent` ledger) | [`abeta-dev.github.io/go-app-kit`](https://abeta-dev.github.io/go-app-kit/) | [`pkg.go.dev/github.com/abeta-dev/go-app-kit`](https://pkg.go.dev/github.com/abeta-dev/go-app-kit) |
| **[`github.com/abeta-dev/cloud-native-observability`](https://github.com/abeta-dev/cloud-native-observability)** (`v0.5.1`) | Production LGTM observability stack (Loki, Grafana, Tempo, Prometheus, OTel), Frontend RUM error telemetry, Transactional Outbox/CDC observability, Terraform IaC, ArgoCD GitOps, and Google SRE SLO alerting | [`abeta-dev.github.io/cloud-native-observability`](https://abeta-dev.github.io/cloud-native-observability/) | [`github.com/abeta-dev/cloud-native-observability`](https://github.com/abeta-dev/cloud-native-observability) |

---

## Contributing & Development

```bash
# Run all core quality checks (linting, tests with -race, coverage gates)
make all

# Run linters across all packages
make lint

# Run all unit tests with data race detection (fast, scale tests excluded)
make test-race

# Run comprehensive statement coverage gates (global >=90%, pkg >=85%, ginmw 100%)
make coverage

# Run benchmarks and regression analysis against baseline
make bench

# Run fuzz testing suite (10s per target)
make fuzz

# Run dedicated scale and 1000-connection load tests
make test-scale

# Run 10-iteration stress testing under race detector
make stress
```

Please see [CONTRIBUTING.md](CONTRIBUTING.md) for contribution guidelines, [SECURITY.md](SECURITY.md) for security reporting, and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for our code of conduct.

### 📦 Repository Provenance & Release Record

`go-libs` is available from the Go module proxy at the latest verified published version, `v0.25.0`. The current `origin/main` checkout is a separate baseline history; see [Release Baseline](docs/RELEASE_BASELINE.md) before selecting a release or publishing a reconciliation. For the complete version-by-version delivery record and historical commit errata, see **[CHANGELOG.md](CHANGELOG.md)**. Full semantic versioning contracts and package stability tiers are detailed in **[docs/VERSIONING.md](docs/VERSIONING.md)**.

---

## License

MIT License. Copyright (c) 2026 Abeta.
