# CodeGraph & Exported Symbol Index — `go-libs` (v0.19.0)

> **Step 5 of the Mandatory Grounding Order** (`AGENTS.md` -> `docs/ARCHITECTURE.md` -> `docs/FLOWS.md` -> `skills/*/SKILL.md` -> **`docs/CODEGRAPH.md`** -> targeted source reads only for verification).

This deterministic AST index maps every production package, internal/external dependency edge, and exported symbol with exact `file:line` coordinates for `github.com/abeta-dev/go-libs` (`v0.19.0`, Go `1.26.0`). Use it to jump directly to verified targets instead of scanning entire source trees.

## 1. Graph Summary

| Metric | Measured Value |
| :--- | :--- |
| **Module** | `github.com/abeta-dev/go-libs` (`v0.19.0`) |
| **Indexed Go Packages** | `65` (`52` Depth-0 internal leaf packages) |
| **Exported AST Symbols** | `1694` (types, interfaces, structs, functions, methods, consts, vars) |
| **Distinct External Packages Imported** | `17` |
| **Local Semantic Graph (Optional)** | `graphify-out/GRAPH_REPORT.md` & `graphify-out/graph.json` (gitignored local cache) |

## 2. Package Dependency Graph (DAG)

| Package | DAG Depth | Fan-In | Internal Imports (`github.com/abeta-dev/go-libs/*`) | External Imports | Exported Symbols |
| :--- | :---: | :---: | :--- | :--- | :---: |
| `apperror` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 28 |
| `async` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 5 |
| `batcher` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 29 |
| `bodylimit` | 0 | 1 | _none (pure leaf)_ | _stdlib only_ | 4 |
| `buildinfo` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 8 |
| `cache` | 1 | 0 | `clock`, `metrics` | `golang.org/x/sync/singleflight` | 58 |
| `cacheepoch` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 47 |
| `circuitbreaker` | 1 | 2 | `clock`, `metrics` | _stdlib only_ | 23 |
| `clock` | 0 | 5 | _none (pure leaf)_ | _stdlib only_ | 37 |
| `compress` | 0 | 2 | _none (pure leaf)_ | `github.com/andybalholm/brotli` | 25 |
| `configlayer` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 19 |
| `cryptoutil` | 1 | 0 | `stringutil` | `golang.org/x/crypto/bcrypt` | 51 |
| `csvimport` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 25 |
| `db` | 2 | 0 | `ratelimit` | `github.com/jackc/pgx/v5`, `github.com/jackc/pgx/v5/pgconn`, `github.com/jackc/pgx/v5/pgxpool` | 24 |
| `deltasync` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 5 |
| `env` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 14 |
| `etag` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 24 |
| `featureflag` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 38 |
| `fieldcrypto` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 30 |
| `fileguard` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 30 |
| `fsm` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 6 |
| `geoutil` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 14 |
| `ginmw` | 3 | 0 | `compress`, `etag`, `httpmw`, `httputil`, `idempotency`, `impersonation`, `logger`, `loopbackguard`, `ratelimit`, `rbaccontext`, `requestid`, `securityheaders`, `sse`, `tenantguard` | `github.com/gin-gonic/gin`, `github.com/golang-jwt/jwt/v5`, `github.com/google/uuid`, `go.opentelemetry.io/otel`, `go.opentelemetry.io/otel/attribute`, `go.opentelemetry.io/otel/codes`, `go.opentelemetry.io/otel/propagation`, `go.opentelemetry.io/otel/trace` | 111 |
| `health` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 18 |
| `hmacauth` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 16 |
| `httpclient` | 2 | 0 | `circuitbreaker`, `clock`, `metrics`, `retry` | `go.opentelemetry.io/otel/propagation`, `go.opentelemetry.io/otel/trace` | 26 |
| `httpmw` | 2 | 1 | `bodylimit`, `compress`, `etag`, `httputil`, `impersonation`, `logger`, `loopbackguard`, `ratelimit`, `rbaccontext`, `requestid`, `securityheaders`, `sse`, `tenantguard` | _stdlib only_ | 127 |
| `httputil` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 37 |
| `idempotency` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 36 |
| `idempotency/pgstore` | 1 | 0 | `idempotency` | `github.com/jackc/pgx/v5`, `github.com/jackc/pgx/v5/pgconn` | 16 |
| `idgen` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 29 |
| `impersonation` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 24 |
| `jwks` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 7 |
| `logger` | 1 | 2 | `clock` | _stdlib only_ | 45 |
| `loopbackguard` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 27 |
| `maputil` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 2 |
| `markdownutil` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 5 |
| `metrics` | 0 | 5 | _none (pure leaf)_ | _stdlib only_ | 11 |
| `oauthstate` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 61 |
| `pagination` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 21 |
| `piimask` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 23 |
| `ratelimit` | 1 | 3 | `clock`, `metrics` | _stdlib only_ | 63 |
| `rbac` | 0 | 1 | _none (pure leaf)_ | _stdlib only_ | 6 |
| `rbaccontext` | 1 | 2 | `rbac` | _stdlib only_ | 5 |
| `recovery` | 0 | 0 | _none (pure leaf)_ | `go.opentelemetry.io/otel/attribute`, `go.opentelemetry.io/otel/codes`, `go.opentelemetry.io/otel/trace` | 11 |
| `requestid` | 0 | 2 | _none (pure leaf)_ | `github.com/google/uuid` | 3 |
| `retry` | 0 | 1 | _none (pure leaf)_ | _stdlib only_ | 9 |
| `reverseproxy` | 2 | 0 | `circuitbreaker` | _stdlib only_ | 13 |
| `revocation` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 39 |
| `runtimesettings` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 66 |
| `securityheaders` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 17 |
| `shutdown` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 6 |
| `sliceutil` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 6 |
| `spacedrep` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 17 |
| `sqlite` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 46 |
| `sse` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 63 |
| `stringutil` | 0 | 1 | _none (pure leaf)_ | _stdlib only_ | 17 |
| `telemetry` | 0 | 0 | _none (pure leaf)_ | `go.opentelemetry.io/otel`, `go.opentelemetry.io/otel/attribute`, `go.opentelemetry.io/otel/codes`, `go.opentelemetry.io/otel/propagation`, `go.opentelemetry.io/otel/semconv/v1.24.0`, `go.opentelemetry.io/otel/trace`, `go.opentelemetry.io/otel/trace/noop` | 20 |
| `tenantguard` | 0 | 2 | _none (pure leaf)_ | _stdlib only_ | 12 |
| `timeutil` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 14 |
| `tokenmgr` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 18 |
| `urlguard` | 0 | 0 | _none (pure leaf)_ | _stdlib only_ | 29 |
| `uuidutil` | 0 | 0 | _none (pure leaf)_ | `github.com/google/uuid` | 11 |
| `validation` | 0 | 0 | _none (pure leaf)_ | `github.com/go-playground/validator/v10` | 2 |
| `workerpool` | 1 | 0 | `metrics` | _stdlib only_ | 15 |

### High Fan-In Internal Hub Packages

- **`clock`** — imported by `5` internal packages
- **`metrics`** — imported by `5` internal packages
- **`ratelimit`** — imported by `3` internal packages
- **`circuitbreaker`** — imported by `2` internal packages
- **`compress`** — imported by `2` internal packages
- **`etag`** — imported by `2` internal packages
- **`httputil`** — imported by `2` internal packages
- **`idempotency`** — imported by `2` internal packages
- **`impersonation`** — imported by `2` internal packages
- **`logger`** — imported by `2` internal packages
- **`loopbackguard`** — imported by `2` internal packages
- **`rbaccontext`** — imported by `2` internal packages
- **`requestid`** — imported by `2` internal packages
- **`securityheaders`** — imported by `2` internal packages
- **`sse`** — imported by `2` internal packages
- **`tenantguard`** — imported by `2` internal packages
- **`bodylimit`** — imported by `1` internal packages
- **`httpmw`** — imported by `1` internal packages
- **`rbac`** — imported by `1` internal packages
- **`retry`** — imported by `1` internal packages
- **`stringutil`** — imported by `1` internal packages

## 3. Exported Symbol Coordinates (`file:line`)

Use these exact `file:line` coordinates in **Step 6** to verify signatures and edge cases without broad directory scans.

### `apperror` (28 symbols)

- **Types / Interfaces / Structs**: `Code` (`apperror/apperror.go:24`), `Error` (`apperror/apperror.go:49`)
- **Functions / Methods**: `*Error.Error` (`apperror/apperror.go:61`), `*Error.Unwrap` (`apperror/apperror.go:69`), `*Error.GetCode` (`apperror/apperror.go:72`), `*Error.GetMessage` (`apperror/apperror.go:75`), `*Error.GetStatus` (`apperror/apperror.go:79`), `New` (`apperror/apperror.go:103`), `NewWithDetails` (`apperror/apperror.go:108`), `Wrap` (`apperror/apperror.go:113`), `BadRequest` (`apperror/apperror.go:120`), `Unauthorized` (`apperror/apperror.go:123`), `Forbidden` (`apperror/apperror.go:126`), `NotFound` (`apperror/apperror.go:129`), `Conflict` (`apperror/apperror.go:132`), `Unprocessable` (`apperror/apperror.go:135`), `Internal` (`apperror/apperror.go:138`), `Unavailable` (`apperror/apperror.go:141`), `Is` (`apperror/apperror.go:147`), `CodeOf` (`apperror/apperror.go:157`)
- **Constants / Vars**: `CodeBadRequest` (`apperror/apperror.go:30`), `CodeUnauthorized` (`apperror/apperror.go:32`), `CodeForbidden` (`apperror/apperror.go:34`), `CodeNotFound` (`apperror/apperror.go:36`), `CodeConflict` (`apperror/apperror.go:38`), `CodeUnprocessable` (`apperror/apperror.go:40`), `CodeInternal` (`apperror/apperror.go:42`), `CodeUnavailable` (`apperror/apperror.go:44`)

### `async` (5 symbols)

- **Types / Interfaces / Structs**: `Task` (`async/parallel.go:14`)
- **Functions / Methods**: `Go` (`async/async.go:13`), `GoCtx` (`async/async.go:29`), `Parallel` (`async/parallel.go:20`), `ParallelLimit` (`async/parallel.go:70`)

### `batcher` (29 symbols)

- **Types / Interfaces / Structs**: `OverflowPolicy` (`batcher/batcher.go:39`), `FlushFunc` (`batcher/batcher.go:51`), `Stats` (`batcher/batcher.go:54`), `Option` (`batcher/batcher.go:76`), `Batcher` (`batcher/batcher.go:163`)
- **Functions / Methods**: `WithFlushSize` (`batcher/batcher.go:80`), `WithFlushInterval` (`batcher/batcher.go:89`), `WithMaxBuffer` (`batcher/batcher.go:99`), `WithOverflowPolicy` (`batcher/batcher.go:108`), `WithFlushTimeout` (`batcher/batcher.go:118`), `WithOnError` (`batcher/batcher.go:127`), `WithClock` (`batcher/batcher.go:134`), `WithTicker` (`batcher/batcher.go:143`), `New` (`batcher/batcher.go:197`), `*Batcher.Enqueue` (`batcher/batcher.go:241`), `*Batcher.Flush` (`batcher/batcher.go:290`), `*Batcher.Close` (`batcher/batcher.go:312`), `*Batcher.Len` (`batcher/batcher.go:338`), `*Batcher.Stats` (`batcher/batcher.go:346`)
- **Constants / Vars**: `DefaultFlushSize` (`batcher/batcher.go:20`), `DefaultFlushInterval` (`batcher/batcher.go:22`), `DefaultMaxBuffer` (`batcher/batcher.go:24`), `DefaultFlushTimeout` (`batcher/batcher.go:26`), `ErrNilFlushFunc` (`batcher/batcher.go:31`), `ErrClosed` (`batcher/batcher.go:33`), `ErrBufferFull` (`batcher/batcher.go:35`), `Block` (`batcher/batcher.go:43`), `DropNewest` (`batcher/batcher.go:45`), `DropOldest` (`batcher/batcher.go:47`)

### `bodylimit` (4 symbols)

- **Functions / Methods**: `New` (`bodylimit/bodylimit.go:20`), `MB` (`bodylimit/bodylimit.go:32`), `KB` (`bodylimit/bodylimit.go:37`), `String` (`bodylimit/bodylimit.go:43`)

### `buildinfo` (8 symbols)

- **Types / Interfaces / Structs**: `Info` (`buildinfo/buildinfo.go:26`)
- **Functions / Methods**: `Current` (`buildinfo/buildinfo.go:40`), `Merge` (`buildinfo/buildinfo.go:73`), `Info.ShortCommit` (`buildinfo/buildinfo.go:104`), `Info.AppVersion` (`buildinfo/buildinfo.go:115`), `Info.HeaderValue` (`buildinfo/buildinfo.go:141`), `Info.Map` (`buildinfo/buildinfo.go:173`), `Info.AnyMap` (`buildinfo/buildinfo.go:205`)

### `cache` (58 symbols)

- **Types / Interfaces / Structs**: `Item` (`cache/cache.go:36`), `Metrics` (`cache/cache.go:43`), `EvictionPolicy` (`cache/cache.go:50`), `Option` (`cache/cache.go:72`), `Cache` (`cache/cache.go:109`), `TypedCache` (`cache/cache.go:123`), `MemoryCache` (`cache/cache.go:417`), `FetchStatus` (`cache/tags.go:12`), `InvalidatingCache` (`cache/tags.go:30`)
- **Functions / Methods**: `WithEvictionPolicy` (`cache/cache.go:65`), `WithClock` (`cache/cache.go:76`), `WithMetrics` (`cache/cache.go:85`), `WithEvictionInterval` (`cache/cache.go:93`), `WithCapacity` (`cache/cache.go:102`), `NewTypedCache` (`cache/cache.go:190`), `*TypedCache.Close` (`cache/cache.go:408`), `NewMemoryCache` (`cache/cache.go:420`), `*TypedCache.GetOrFetch` (`cache/cache.go:538`), `*TypedCache.Get` (`cache/cache.go:544`), `*TypedCache.Set` (`cache/cache.go:586`), `*TypedCache.Len` (`cache/cache.go:619`), `*TypedCache.Delete` (`cache/cache.go:638`), `*fifoBackend.Get` (`cache/fifo.go:63`), `*fifoBackend.Set` (`cache/fifo.go:73`), `*fifoBackend.GetOrFetch` (`cache/fifo.go:108`), `*fifoBackend.GetOrFetchWithStatus` (`cache/fifo.go:115`), `*fifoBackend.Delete` (`cache/fifo.go:120`), `*fifoBackend.DeletePrefix` (`cache/fifo.go:133`), `*fifoBackend.Len` (`cache/fifo.go:138`), `*lfuBackend.Get` (`cache/lfu.go:112`), `*lfuBackend.Set` (`cache/lfu.go:122`), `*lfuBackend.GetOrFetch` (`cache/lfu.go:160`), `*lfuBackend.GetOrFetchWithStatus` (`cache/lfu.go:167`), `*lfuBackend.Delete` (`cache/lfu.go:172`), `*lfuBackend.DeletePrefix` (`cache/lfu.go:185`), `*lfuBackend.Len` (`cache/lfu.go:190`), `*lruBackend.Get` (`cache/lru.go:62`), `*lruBackend.Set` (`cache/lru.go:72`), `*lruBackend.GetOrFetch` (`cache/lru.go:108`), `*lruBackend.GetOrFetchWithStatus` (`cache/lru.go:115`), `*lruBackend.Delete` (`cache/lru.go:120`), `*lruBackend.DeletePrefix` (`cache/lru.go:133`), `*lruBackend.Len` (`cache/lru.go:138`), `FetchStatus.String` (`cache/tags.go:25`), `*TypedCache.GetOrFetchWithStatus` (`cache/tags.go:54`), `*TypedCache.GetOrFetchWithTags` (`cache/tags.go:60`), `*TypedCache.SetWithTags` (`cache/tags.go:79`), `*TypedCache.DeletePrefix` (`cache/tags.go:90`), `*TypedCache.InvalidateTag` (`cache/tags.go:135`), `*TypedCache.InvalidateTags` (`cache/tags.go:141`)
- **Constants / Vars**: `DefaultCapacity` (`cache/cache.go:19`), `EvictionSampledLRU` (`cache/cache.go:54`), `EvictionLRU` (`cache/cache.go:56`), `EvictionLFU` (`cache/cache.go:58`), `EvictionFIFO` (`cache/cache.go:60`), `FetchStatusHit` (`cache/tags.go:16`), `FetchStatusMiss` (`cache/tags.go:18`), `FetchStatusCoalesced` (`cache/tags.go:21`)

### `cacheepoch` (47 symbols)

- **Types / Interfaces / Structs**: `Epochs` (`cacheepoch/epoch.go:33`), `MiddlewareOption` (`cacheepoch/middleware.go:20`), `Option` (`cacheepoch/service.go:40`), `Service` (`cacheepoch/service.go:122`), `MemoryStoreOption` (`cacheepoch/store.go:31`), `Store` (`cacheepoch/store.go:52`), `MemoryStore` (`cacheepoch/store.go:64`)
- **Functions / Methods**: `Epochs.String` (`cacheepoch/epoch.go:39`), `FormatHeader` (`cacheepoch/epoch.go:45`), `ParseHeader` (`cacheepoch/epoch.go:58`), `WithHeaderName` (`cacheepoch/middleware.go:25`), `WithUserIDFunc` (`cacheepoch/middleware.go:40`), `WithExposeHeader` (`cacheepoch/middleware.go:49`), `Middleware` (`cacheepoch/middleware.go:69`), `*epochResponseWriter.Header` (`cacheepoch/middleware.go:113`), `*epochResponseWriter.WriteHeader` (`cacheepoch/middleware.go:117`), `*epochResponseWriter.Write` (`cacheepoch/middleware.go:130`), `*epochResponseWriter.Flush` (`cacheepoch/middleware.go:137`), `*epochResponseWriter.Unwrap` (`cacheepoch/middleware.go:146`), `WithTTL` (`cacheepoch/service.go:45`), `WithMaxEntries` (`cacheepoch/service.go:55`), `WithClock` (`cacheepoch/service.go:65`), `WithReadTimeout` (`cacheepoch/service.go:75`), `WithOnError` (`cacheepoch/service.go:85`), `WithMaxInflight` (`cacheepoch/service.go:94`), `NewService` (`cacheepoch/service.go:141`), `*Service.Len` (`cacheepoch/service.go:178`), `*Service.Epochs` (`cacheepoch/service.go:194`), `*Service.BumpGlobal` (`cacheepoch/service.go:230`), `*Service.BumpUser` (`cacheepoch/service.go:253`), `WithStoreMaxUsers` (`cacheepoch/store.go:38`), `NewMemoryStore` (`cacheepoch/store.go:74`), `*MemoryStore.Len` (`cacheepoch/store.go:91`), `*MemoryStore.ReadEpochs` (`cacheepoch/store.go:103`), `*MemoryStore.BumpGlobal` (`cacheepoch/store.go:127`), `*MemoryStore.BumpUser` (`cacheepoch/store.go:148`)
- **Constants / Vars**: `DefaultHeaderName` (`cacheepoch/epoch.go:18`), `ErrInvalidHeader` (`cacheepoch/epoch.go:30`), `DefaultTTL` (`cacheepoch/service.go:17`), `DefaultMaxEntries` (`cacheepoch/service.go:19`), `DefaultReadTimeout` (`cacheepoch/service.go:21`), `DefaultMaxInflight` (`cacheepoch/service.go:23`), `ErrTooManyInflight` (`cacheepoch/service.go:28`), `DefaultMaxStoreUsers` (`cacheepoch/store.go:15`), `ErrNilStore` (`cacheepoch/store.go:19`), `ErrEmptyUserID` (`cacheepoch/store.go:21`), `ErrEpochOverflow` (`cacheepoch/store.go:23`)

### `circuitbreaker` (23 symbols)

- **Types / Interfaces / Structs**: `Breaker` (`circuitbreaker/circuitbreaker.go:18`), `State` (`circuitbreaker/circuitbreaker.go:24`), `Metrics` (`circuitbreaker/circuitbreaker.go:48`), `Option` (`circuitbreaker/circuitbreaker.go:62`), `ConsecutiveBreaker` (`circuitbreaker/consecutive.go:17`), `RatioBreaker` (`circuitbreaker/ratio.go:23`)
- **Functions / Methods**: `State.String` (`circuitbreaker/circuitbreaker.go:34`), `WithClock` (`circuitbreaker/circuitbreaker.go:66`), `WithOnStateChange` (`circuitbreaker/circuitbreaker.go:75`), `WithMetrics` (`circuitbreaker/circuitbreaker.go:82`), `WithHalfOpenProbes` (`circuitbreaker/circuitbreaker.go:89`), `NewConsecutiveBreaker` (`circuitbreaker/consecutive.go:33`), `*ConsecutiveBreaker.Execute` (`circuitbreaker/consecutive.go:116`), `*ConsecutiveBreaker.State` (`circuitbreaker/consecutive.go:264`), `*ConsecutiveBreaker.Failures` (`circuitbreaker/consecutive.go:281`), `NewRatioBreaker` (`circuitbreaker/ratio.go:45`), `*RatioBreaker.Execute` (`circuitbreaker/ratio.go:152`), `*RatioBreaker.State` (`circuitbreaker/ratio.go:324`), `*RatioBreaker.Failures` (`circuitbreaker/ratio.go:341`)
- **Constants / Vars**: `ErrCircuitOpen` (`circuitbreaker/circuitbreaker.go:15`), `StateClosed` (`circuitbreaker/circuitbreaker.go:28`), `StateOpen` (`circuitbreaker/circuitbreaker.go:29`), `StateHalfOpen` (`circuitbreaker/circuitbreaker.go:30`)

### `clock` (37 symbols)

- **Types / Interfaces / Structs**: `Clock` (`clock/clock.go:9`), `Timer` (`clock/clock.go:33`), `Ticker` (`clock/clock.go:49`), `FakeClock` (`clock/fake.go:12`), `RealClock` (`clock/real.go:8`)
- **Functions / Methods**: `NewFake` (`clock/fake.go:22`), `NewFakeAt` (`clock/fake.go:27`), `*FakeClock.Now` (`clock/fake.go:36`), `*FakeClock.Since` (`clock/fake.go:43`), `*FakeClock.Until` (`clock/fake.go:50`), `*FakeClock.Set` (`clock/fake.go:57`), `*FakeClock.Add` (`clock/fake.go:64`), `*FakeClock.Sleep` (`clock/fake.go:134`), `*FakeClock.After` (`clock/fake.go:151`), `*FakeClock.NewTimer` (`clock/fake.go:156`), `*FakeClock.NewTicker` (`clock/fake.go:178`), `*FakeClock.BlockUntil` (`clock/fake.go:197`), `*fakeTimer.C` (`clock/fake.go:232`), `*fakeTimer.Reset` (`clock/fake.go:236`), `*fakeTimer.Stop` (`clock/fake.go:267`), `*fakeTicker.C` (`clock/fake.go:287`), `*fakeTicker.Reset` (`clock/fake.go:291`), `*fakeTicker.Stop` (`clock/fake.go:312`), `NewReal` (`clock/real.go:11`), `*RealClock.Now` (`clock/real.go:16`), `*RealClock.Since` (`clock/real.go:21`), `*RealClock.Until` (`clock/real.go:26`), `*RealClock.Sleep` (`clock/real.go:31`), `*RealClock.After` (`clock/real.go:36`), `*RealClock.NewTimer` (`clock/real.go:41`), `*RealClock.NewTicker` (`clock/real.go:46`), `*realTimer.C` (`clock/real.go:54`), `*realTimer.Reset` (`clock/real.go:58`), `*realTimer.Stop` (`clock/real.go:62`), `*realTicker.C` (`clock/real.go:70`), `*realTicker.Reset` (`clock/real.go:74`), `*realTicker.Stop` (`clock/real.go:78`)

### `compress` (25 symbols)

- **Types / Interfaces / Structs**: `Config` (`compress/compress.go:36`), `Option` (`compress/compress.go:71`), `FileServerOption` (`compress/fileserver.go:37`)
- **Functions / Methods**: `WithSkipFunc` (`compress/compress.go:74`), `New` (`compress/compress.go:82`), `DefaultConfig` (`compress/compress.go:95`), `Negotiate` (`compress/compress.go:141`), `Middleware` (`compress/compress.go:214`), `*compressResponseWriter.WriteHeader` (`compress/compress.go:390`), `*compressResponseWriter.Write` (`compress/compress.go:404`), `*compressResponseWriter.Flush` (`compress/compress.go:422`), `*compressResponseWriter.Unwrap` (`compress/compress.go:434`), `WithSPAFallback` (`compress/fileserver.go:42`), `WithFallbackExcludePrefixes` (`compress/fileserver.go:50`), `WithCSRFMetaToken` (`compress/fileserver.go:63`), `WithCSRFMetaTokenProvider` (`compress/fileserver.go:71`), `WithCSRFMetaName` (`compress/fileserver.go:79`), `WithImmutableCacheControl` (`compress/fileserver.go:89`), `WithHTMLCacheControl` (`compress/fileserver.go:97`), `WithPathPrefix` (`compress/fileserver.go:106`), `PrecompressedFileServer` (`compress/fileserver.go:116`), `PrecompressedFS` (`compress/fileserver.go:122`)
- **Constants / Vars**: `EncodingBrotli` (`compress/compress.go:25`), `EncodingGzip` (`compress/compress.go:26`), `EncodingIdentity` (`compress/compress.go:27`)

### `configlayer` (19 symbols)

- **Types / Interfaces / Structs**: `MergePolicy` (`configlayer/configlayer.go:12`), `IntRule` (`configlayer/configlayer.go:60`), `Int64Rule` (`configlayer/configlayer.go:70`), `BoolRule` (`configlayer/configlayer.go:80`), `StringRule` (`configlayer/configlayer.go:91`), `Layer` (`configlayer/configlayer.go:99`), `Resolution` (`configlayer/configlayer.go:106`)
- **Functions / Methods**: `MergePolicy.String` (`configlayer/configlayer.go:39`), `ResolveInt` (`configlayer/configlayer.go:119`), `ResolveInt64` (`configlayer/configlayer.go:126`), `ResolveBool` (`configlayer/configlayer.go:168`), `ResolveString` (`configlayer/configlayer.go:198`)
- **Constants / Vars**: `DefaultLayerName` (`configlayer/configlayer.go:9`), `PolicyLastWins` (`configlayer/configlayer.go:16`), `PolicyMostRestrictiveMin` (`configlayer/configlayer.go:18`), `PolicyMostRestrictiveMax` (`configlayer/configlayer.go:20`), `PolicyMostRestrictiveAND` (`configlayer/configlayer.go:22`), `PolicyMostRestrictiveOR` (`configlayer/configlayer.go:24`), `PolicyPositiveCap` (`configlayer/configlayer.go:35`)

### `cryptoutil` (51 symbols)

- **Types / Interfaces / Structs**: `Keyring` (`cryptoutil/aead.go:56`), `FieldCipher` (`cryptoutil/aead.go:168`), `SignedTokenOption` (`cryptoutil/signed_token.go:40`), `SignedTokenCodec` (`cryptoutil/signed_token.go:81`)
- **Functions / Methods**: `NewKeyring` (`cryptoutil/aead.go:83`), `*Keyring.PrimaryKID` (`cryptoutil/aead.go:118`), `*Keyring.Key` (`cryptoutil/aead.go:126`), `*Keyring.HasKey` (`cryptoutil/aead.go:140`), `DeriveKeyHKDF` (`cryptoutil/aead.go:151`), `NewFieldCipher` (`cryptoutil/aead.go:176`), `*FieldCipher.Seal` (`cryptoutil/aead.go:223`), `*FieldCipher.Open` (`cryptoutil/aead.go:251`), `*FieldCipher.NeedsRotation` (`cryptoutil/aead.go:290`), `GenerateTempPassword` (`cryptoutil/cryptoutil.go:49`), `HashPassword` (`cryptoutil/cryptoutil.go:60`), `ComparePassword` (`cryptoutil/cryptoutil.go:71`), `IsCorrectPassword` (`cryptoutil/cryptoutil.go:83`), `ConstantTimeEqual` (`cryptoutil/hmac.go:16`), `SignHMACSHA256Hex` (`cryptoutil/hmac.go:30`), `VerifyHMACSHA256Hex` (`cryptoutil/hmac.go:38`), `SignHMACSHA256Base64` (`cryptoutil/hmac.go:56`), `VerifyHMACSHA256Base64` (`cryptoutil/hmac.go:64`), `WithClock` (`cryptoutil/signed_token.go:43`), `WithTokenPrefix` (`cryptoutil/signed_token.go:52`), `WithTokenClockSkew` (`cryptoutil/signed_token.go:59`), `NewSignedTokenCodec` (`cryptoutil/signed_token.go:93`), `*SignedTokenCodec.Close` (`cryptoutil/signed_token.go:121`), `*SignedTokenCodec.Sign` (`cryptoutil/signed_token.go:133`), `*SignedTokenCodec.Verify` (`cryptoutil/signed_token.go:170`)
- **Constants / Vars**: `AES256KeySize` (`cryptoutil/aead.go:19`), `ErrEmptyKeyring` (`cryptoutil/aead.go:27`), `ErrInvalidKeyID` (`cryptoutil/aead.go:29`), `ErrPrimaryKeyNotFound` (`cryptoutil/aead.go:31`), `ErrInvalidKeyLength` (`cryptoutil/aead.go:33`), `ErrEmptyIKM` (`cryptoutil/aead.go:35`), `ErrNilKeyring` (`cryptoutil/aead.go:37`), `ErrMalformedCiphertext` (`cryptoutil/aead.go:39`), `ErrUnknownKeyID` (`cryptoutil/aead.go:41`), `ErrDecryptFailed` (`cryptoutil/aead.go:43`), `DefaultPasswordLength` (`cryptoutil/cryptoutil.go:22`), `BcryptCost` (`cryptoutil/cryptoutil.go:26`), `ErrPasswordTooShort` (`cryptoutil/cryptoutil.go:39`), `ErrInvalidHash` (`cryptoutil/cryptoutil.go:41`), `MinSigningSecretLength` (`cryptoutil/signed_token.go:20`), `ErrEmptySigningSecret` (`cryptoutil/signed_token.go:24`), `ErrWeakSigningSecret` (`cryptoutil/signed_token.go:26`), `ErrSignedTokenCodecClosed` (`cryptoutil/signed_token.go:28`), `ErrInvalidSignedToken` (`cryptoutil/signed_token.go:30`), `ErrExpiredSignedToken` (`cryptoutil/signed_token.go:32`), `ErrInvalidTokenTTL` (`cryptoutil/signed_token.go:34`), `ErrInvalidTokenPrefix` (`cryptoutil/signed_token.go:36`)

### `csvimport` (25 symbols)

- **Types / Interfaces / Structs**: `ColumnSpec` (`csvimport/csvimport.go:45`), `Options` (`csvimport/csvimport.go:53`), `Option` (`csvimport/csvimport.go:64`), `Row` (`csvimport/csvimport.go:142`), `Result` (`csvimport/csvimport.go:150`)
- **Functions / Methods**: `WithMaxBytes` (`csvimport/csvimport.go:67`), `WithMaxRows` (`csvimport/csvimport.go:76`), `WithMaxColumns` (`csvimport/csvimport.go:85`), `WithSkipBlankRows` (`csvimport/csvimport.go:94`), `WithComma` (`csvimport/csvimport.go:101`), `WithLazyQuotes` (`csvimport/csvimport.go:111`), `WithTruncateOnRowLimit` (`csvimport/csvimport.go:120`), `DefaultOptions` (`csvimport/csvimport.go:129`), `NormalizeHeader` (`csvimport/csvimport.go:162`), `ParseWithOptions` (`csvimport/csvimport.go:194`), `Parse` (`csvimport/csvimport.go:209`), `*boundedReader.Read` (`csvimport/csvimport.go:276`)
- **Constants / Vars**: `DefaultMaxBytes` (`csvimport/csvimport.go:21`), `DefaultMaxRows` (`csvimport/csvimport.go:23`), `DefaultMaxColumns` (`csvimport/csvimport.go:25`), `ErrEmptyInput` (`csvimport/csvimport.go:32`), `ErrSizeLimitExceeded` (`csvimport/csvimport.go:34`), `ErrRowLimitExceeded` (`csvimport/csvimport.go:36`), `ErrColumnLimitExceeded` (`csvimport/csvimport.go:38`), `ErrMissingRequiredColumn` (`csvimport/csvimport.go:40`)

### `db` (24 symbols)

- **Types / Interfaces / Structs**: `DBTX` (`db/context.go:18`), `CopyDBTX` (`db/context.go:25`), `TxBeginner` (`db/context.go:31`), `Option` (`db/db.go:14`), `PGRateLimiter` (`db/ratelimit.go:34`), `PGRateLimiterOption` (`db/ratelimit.go:47`)
- **Functions / Methods**: `WithQuerier` (`db/context.go:41`), `GetQuerier` (`db/context.go:47`), `WithTx` (`db/context.go:61`), `WithMaxConns` (`db/db.go:17`), `WithMinConns` (`db/db.go:24`), `Connect` (`db/db.go:38`), `WithPGRateLimiterTableName` (`db/ratelimit.go:50`), `WithPGRateLimiterTimeout` (`db/ratelimit.go:57`), `NewPGRateLimiter` (`db/ratelimit.go:66`), `*PGRateLimiter.Allow` (`db/ratelimit.go:98`), `*PGRateLimiter.AllowWithContext` (`db/ratelimit.go:103`), `*PGRateLimiter.AllowN` (`db/ratelimit.go:108`), `*PGRateLimiter.AllowNWithContext` (`db/ratelimit.go:113`), `*PGRateLimiter.Remaining` (`db/ratelimit.go:163`), `*PGRateLimiter.Reset` (`db/ratelimit.go:199`)
- **Constants / Vars**: `ConnKey` (`db/context.go:38`), `DefaultRateLimitTableName` (`db/ratelimit.go:18`), `RateLimitSchemaDDL` (`db/ratelimit.go:21`)

### `deltasync` (5 symbols)

- **Types / Interfaces / Structs**: `Record` (`deltasync/deltasync.go:13`), `MergeStats` (`deltasync/deltasync.go:23`), `MergeResult` (`deltasync/deltasync.go:32`)
- **Functions / Methods**: `MergeLWW` (`deltasync/deltasync.go:57`), `PruneTombstones` (`deltasync/deltasync.go:155`)

### `env` (14 symbols)

- **Functions / Methods**: `LoadDotEnv` (`env/dotenv.go:30`), `LoadDotEnvOverload` (`env/dotenv.go:36`), `*boundedDotEnvReader.Read` (`env/dotenv.go:70`), `ParseDotEnv` (`env/dotenv.go:90`), `String` (`env/env.go:19`), `Int` (`env/env.go:28`), `Bool` (`env/env.go:42`), `Duration` (`env/env.go:56`), `Float64` (`env/env.go:70`), `Slice` (`env/env.go:85`), `MustString` (`env/env.go:108`), `MustInt` (`env/env.go:117`)
- **Constants / Vars**: `ErrInvalidDotEnvLine` (`env/dotenv.go:20`), `ErrDotEnvTooLarge` (`env/dotenv.go:22`)

### `etag` (24 symbols)

- **Types / Interfaces / Structs**: `Option` (`etag/etag.go:42`)
- **Functions / Methods**: `WithAppVersion` (`etag/etag.go:46`), `WithPageVersion` (`etag/etag.go:54`), `WithIgnoreJSONKeys` (`etag/etag.go:63`), `WithCacheControl` (`etag/etag.go:78`), `WithWeak` (`etag/etag.go:86`), `WithClientVersionHeader` (`etag/etag.go:94`), `WithMaxBufferBytes` (`etag/etag.go:105`), `WithMethods` (`etag/etag.go:115`), `Compute` (`etag/etag.go:148`), `Match` (`etag/etag.go:222`), `WriteVersionedJSON` (`etag/etag.go:283`), `Middleware` (`etag/etag.go:337`), `*etagResponseWriter.WriteHeader` (`etag/etag.go:371`), `*etagResponseWriter.Write` (`etag/etag.go:383`), `*etagResponseWriter.Flush` (`etag/etag.go:397`), `*etagResponseWriter.Unwrap` (`etag/etag.go:406`)
- **Constants / Vars**: `HeaderETag` (`etag/etag.go:17`), `HeaderIfNoneMatch` (`etag/etag.go:18`), `HeaderAppVersion` (`etag/etag.go:19`), `HeaderPageVersion` (`etag/etag.go:20`), `HeaderClientAppVersion` (`etag/etag.go:21`), `DefaultCacheControl` (`etag/etag.go:24`), `DefaultMaxBufferBytes` (`etag/etag.go:26`)

### `featureflag` (38 symbols)

- **Types / Interfaces / Structs**: `Source` (`featureflag/featureflag.go:25`), `Flag` (`featureflag/featureflag.go:54`), `Override` (`featureflag/featureflag.go:65`), `Decision` (`featureflag/featureflag.go:74`), `Store` (`featureflag/featureflag.go:83`), `MemoryStore` (`featureflag/featureflag.go:151`), `Option` (`featureflag/featureflag.go:288`), `Registry` (`featureflag/featureflag.go:317`)
- **Functions / Methods**: `Bucket` (`featureflag/featureflag.go:94`), `NewMemoryStore` (`featureflag/featureflag.go:159`), `*MemoryStore.LoadFlags` (`featureflag/featureflag.go:176`), `*MemoryStore.LoadOverrides` (`featureflag/featureflag.go:191`), `*MemoryStore.UpsertFlag` (`featureflag/featureflag.go:213`), `*MemoryStore.SetOverride` (`featureflag/featureflag.go:235`), `*MemoryStore.DeleteOverride` (`featureflag/featureflag.go:264`), `WithTTL` (`featureflag/featureflag.go:292`), `WithNow` (`featureflag/featureflag.go:302`), `NewRegistry` (`featureflag/featureflag.go:333`), `*Registry.Evaluate` (`featureflag/featureflag.go:360`), `*Registry.IsEnabled` (`featureflag/featureflag.go:390`), `*Registry.ResolveAll` (`featureflag/featureflag.go:406`), `*Registry.ListFlags` (`featureflag/featureflag.go:427`), `*Registry.UpsertFlag` (`featureflag/featureflag.go:442`), `*Registry.SetTenantOverride` (`featureflag/featureflag.go:466`), `*Registry.DeleteTenantOverride` (`featureflag/featureflag.go:489`), `*Registry.Invalidate` (`featureflag/featureflag.go:506`), `*Registry.InvalidateTenant` (`featureflag/featureflag.go:516`)
- **Constants / Vars**: `DefaultTTL` (`featureflag/featureflag.go:19`), `SourceTenantOverride` (`featureflag/featureflag.go:29`), `SourceGlobalDisabled` (`featureflag/featureflag.go:31`), `SourceGlobalEnabled` (`featureflag/featureflag.go:33`), `SourceRolloutZero` (`featureflag/featureflag.go:35`), `SourceRolloutBucket` (`featureflag/featureflag.go:37`), `SourceDefault` (`featureflag/featureflag.go:39`), `ErrFlagNotFound` (`featureflag/featureflag.go:44`), `ErrInvalidFlagKey` (`featureflag/featureflag.go:46`), `ErrInvalidRolloutPct` (`featureflag/featureflag.go:48`), `ErrEmptyTenantID` (`featureflag/featureflag.go:50`)

### `fieldcrypto` (30 symbols)

- **Types / Interfaces / Structs**: `Option` (`fieldcrypto/fieldcrypto.go:78`), `Keyring` (`fieldcrypto/fieldcrypto.go:213`)
- **Functions / Methods**: `WithLegacyKey` (`fieldcrypto/fieldcrypto.go:83`), `WithInfo` (`fieldcrypto/fieldcrypto.go:97`), `WithEncInfo` (`fieldcrypto/fieldcrypto.go:108`), `WithMACInfo` (`fieldcrypto/fieldcrypto.go:119`), `WithMACKey` (`fieldcrypto/fieldcrypto.go:130`), `WithBlindIndexDerivator` (`fieldcrypto/fieldcrypto.go:143`), `WithBlindIndexNormalizer` (`fieldcrypto/fieldcrypto.go:157`), `WithEncoding` (`fieldcrypto/fieldcrypto.go:167`), `WithEmptyPassthrough` (`fieldcrypto/fieldcrypto.go:180`), `WithBlindIndexEmptyPassthrough` (`fieldcrypto/fieldcrypto.go:193`), `WithVersionPrefix` (`fieldcrypto/fieldcrypto.go:204`), `NewKeyring` (`fieldcrypto/fieldcrypto.go:230`), `*Keyring.Close` (`fieldcrypto/fieldcrypto.go:386`), `*Keyring.Encrypt` (`fieldcrypto/fieldcrypto.go:401`), `*Keyring.EncryptWithAAD` (`fieldcrypto/fieldcrypto.go:408`), `*Keyring.Decrypt` (`fieldcrypto/fieldcrypto.go:433`), `*Keyring.DecryptWithAAD` (`fieldcrypto/fieldcrypto.go:440`), `*Keyring.BlindIndex` (`fieldcrypto/fieldcrypto.go:471`), `*Keyring.VerifyBlindIndex` (`fieldcrypto/fieldcrypto.go:495`), `*Keyring.IsEncrypted` (`fieldcrypto/fieldcrypto.go:509`)
- **Constants / Vars**: `DefaultVersionPrefix` (`fieldcrypto/fieldcrypto.go:23`), `DefaultInfo` (`fieldcrypto/fieldcrypto.go:25`), `MinKeyLength` (`fieldcrypto/fieldcrypto.go:27`), `ErrInvalidKey` (`fieldcrypto/fieldcrypto.go:34`), `ErrInvalidPrefix` (`fieldcrypto/fieldcrypto.go:36`), `ErrInvalidCiphertext` (`fieldcrypto/fieldcrypto.go:38`), `ErrDecryptionFailed` (`fieldcrypto/fieldcrypto.go:40`), `ErrKeyringClosed` (`fieldcrypto/fieldcrypto.go:42`)

### `fileguard` (30 symbols)

- **Types / Interfaces / Structs**: `Result` (`fileguard/fileguard.go:99`), `Option` (`fileguard/fileguard.go:132`), `Verifier` (`fileguard/fileguard.go:245`)
- **Functions / Methods**: `WithMaxPayloadBytes` (`fileguard/fileguard.go:136`), `WithMaxZipEntries` (`fileguard/fileguard.go:146`), `WithMaxUncompressedBytes` (`fileguard/fileguard.go:156`), `WithMaxCompressionRatio` (`fileguard/fileguard.go:166`), `WithAllowedMIMEs` (`fileguard/fileguard.go:177`), `WithRequireDeclaredMatch` (`fileguard/fileguard.go:192`), `WithAllowMacros` (`fileguard/fileguard.go:200`), `WithAllowExternalOOXMLHyperlinks` (`fileguard/fileguard.go:216`), `WithAllowLegacySingleByteCSV` (`fileguard/fileguard.go:226`), `WithAllowLegacyOLE2` (`fileguard/fileguard.go:238`), `New` (`fileguard/fileguard.go:250`), `Verify` (`fileguard/fileguard.go:262`), `*Verifier.Verify` (`fileguard/fileguard.go:268`), `StripImageMetadata` (`fileguard/metadata.go:116`)
- **Constants / Vars**: `DefaultMaxPayloadBytes` (`fileguard/fileguard.go:22`), `DefaultMaxZipEntries` (`fileguard/fileguard.go:24`), `DefaultMaxUncompressedBytes` (`fileguard/fileguard.go:26`), `DefaultMaxCompressionRatio` (`fileguard/fileguard.go:28`), `ErrEmptyPayload` (`fileguard/fileguard.go:50`), `ErrPayloadTooLarge` (`fileguard/fileguard.go:52`), `ErrUnsafeContent` (`fileguard/fileguard.go:54`), `ErrZipBomb` (`fileguard/fileguard.go:56`), `ErrMacroDetected` (`fileguard/fileguard.go:58`), `ErrPathTraversal` (`fileguard/fileguard.go:60`), `ErrMIMEMismatch` (`fileguard/fileguard.go:62`), `ErrUnsupportedType` (`fileguard/fileguard.go:64`), `ErrMalformedImage` (`fileguard/metadata.go:18`)

### `fsm` (6 symbols)

- **Types / Interfaces / Structs**: `Transition` (`fsm/fsm.go:10`), `Config` (`fsm/fsm.go:17`), `Machine` (`fsm/fsm.go:23`)
- **Functions / Methods**: `NewMachine` (`fsm/fsm.go:33`), `*Machine.CanTransition` (`fsm/fsm.go:51`), `*Machine.ValidateTransition` (`fsm/fsm.go:57`)

### `geoutil` (14 symbols)

- **Types / Interfaces / Structs**: `Point` (`geoutil/geoutil.go:34`), `CircularGeofence` (`geoutil/geoutil.go:115`), `GeofenceMatch` (`geoutil/geoutil.go:136`)
- **Functions / Methods**: `Point.Validate` (`geoutil/geoutil.go:40`), `HaversineMeters` (`geoutil/geoutil.go:55`), `BearingDegrees` (`geoutil/geoutil.go:85`), `CircularGeofence.Contains` (`geoutil/geoutil.go:123`), `EvaluateCircular` (`geoutil/geoutil.go:144`), `PointInPolygon` (`geoutil/geoutil.go:166`), `EstimateETAMinutes` (`geoutil/geoutil.go:202`)
- **Constants / Vars**: `EarthRadiusMeters` (`geoutil/geoutil.go:15`), `ErrInvalidCoordinate` (`geoutil/geoutil.go:26`), `ErrInvalidRadius` (`geoutil/geoutil.go:28`), `ErrInvalidPolygon` (`geoutil/geoutil.go:30`)

### `ginmw` (111 symbols)

- **Types / Interfaces / Structs**: `EdgeCacheConfig` (`ginmw/edgecache.go:15`), `ErrorHandlerOption` (`ginmw/error_handler.go:16`), `FeatureGateConfig` (`ginmw/featureflag.go:15`), `ImpersonationGuardConfig` (`ginmw/impersonation.go:15`), `Claims` (`ginmw/jwt.go:18`), `AuthOption` (`ginmw/jwt.go:96`), `LoggerOption` (`ginmw/logger.go:16`), `PermissionProvider` (`ginmw/rbac.go:19`), `RecoveryOption` (`ginmw/recovery.go:20`), `MetricsOption` (`ginmw/red_metrics.go:14`), `MetricsSnapshot` (`ginmw/red_metrics.go:19`), `MetricsTracker` (`ginmw/red_metrics.go:23`), `Envelope` (`ginmw/response.go:12`), `Response` (`ginmw/response.go:19`), `APIError` (`ginmw/response.go:22`), `TenantOption` (`ginmw/tenant.go:34`), `TimeoutOption` (`ginmw/timeout.go:19`)
- **Functions / Methods**: `LimitBodyDefault` (`ginmw/bodylimit.go:18`), `LimitBodyAuth` (`ginmw/bodylimit.go:28`), `*ginCompressWriter.Write` (`ginmw/compress.go:18`), `*ginCompressWriter.WriteString` (`ginmw/compress.go:22`), `*ginCompressWriter.WriteHeader` (`ginmw/compress.go:26`), `*ginCompressWriter.Flush` (`ginmw/compress.go:31`), `*ginCompressWriter.Unwrap` (`ginmw/compress.go:37`), `Compress` (`ginmw/compress.go:43`), `PrecompressedFileServer` (`ginmw/compress.go:69`), `PrecompressedFS` (`ginmw/compress.go:75`), `CORS` (`ginmw/cors.go:29`), `CORSWithConfig` (`ginmw/cors.go:43`), `EdgeCache` (`ginmw/edgecache.go:27`), `EdgeCacheWithConfig` (`ginmw/edgecache.go:46`), `*ginEdgeCacheWriter.WriteHeaderNow` (`ginmw/edgecache.go:91`), `*ginEdgeCacheWriter.Write` (`ginmw/edgecache.go:96`), `*ginEdgeCacheWriter.WriteString` (`ginmw/edgecache.go:101`), `*ginEdgeCacheWriter.Flush` (`ginmw/edgecache.go:106`), `WithErrorHandlerLogger` (`ginmw/error_handler.go:23`), `ErrorHandler` (`ginmw/error_handler.go:33`), `*ginETagWriter.Write` (`ginmw/etag.go:17`), `*ginETagWriter.WriteString` (`ginmw/etag.go:21`), `*ginETagWriter.WriteHeader` (`ginmw/etag.go:25`), `*ginETagWriter.Flush` (`ginmw/etag.go:30`), `*ginETagWriter.Unwrap` (`ginmw/etag.go:36`), `ETag` (`ginmw/etag.go:43`), `WriteVersionedJSON` (`ginmw/etag.go:64`), `RequireFeature` (`ginmw/featureflag.go:37`), `*responseBuffer.Write` (`ginmw/idempotency.go:23`), `*responseBuffer.WriteString` (`ginmw/idempotency.go:29`), `Idempotency` (`ginmw/idempotency.go:36`), `ImpersonationGuard` (`ginmw/impersonation.go:48`), `*Claims.PrimaryRole` (`ginmw/jwt.go:30`), `*Claims.HasRole` (`ginmw/jwt.go:38`), `SetJWTSecret` (`ginmw/jwt.go:65`), `GenerateToken` (`ginmw/jwt.go:78`), `WithAllowQueryToken` (`ginmw/jwt.go:100`), `AuthMiddleware` (`ginmw/jwt.go:108`), `GetClaims` (`ginmw/jwt.go:143`), `WithLogger` (`ginmw/logger.go:25`), `WithMinStatus` (`ginmw/logger.go:34`), `WithSlowThreshold` (`ginmw/logger.go:43`), `Logger` (`ginmw/logger.go:51`), `LoopbackGuard` (`ginmw/loopbackguard.go:14`), `NewLoopbackGuard` (`ginmw/loopbackguard.go:37`), `GlobalRateLimit` (`ginmw/ratelimit.go:17`), `AuthRateLimit` (`ginmw/ratelimit.go:22`), `RateLimitWithLimiter` (`ginmw/ratelimit.go:49`), `GlobalRateLimitWithOptions` (`ginmw/ratelimit.go:67`), `AuthRateLimitWithOptions` (`ginmw/ratelimit.go:74`), `RateLimitWithLimiterOptions` (`ginmw/ratelimit.go:89`), `LegacyClientIPKeyFunc` (`ginmw/ratelimit.go:98`), `RBAC` (`ginmw/rbac.go:26`), `RequirePermission` (`ginmw/rbac.go:56`), `RequireAnyPermission` (`ginmw/rbac.go:67`), `RequireRole` (`ginmw/rbac.go:79`), `AdminOnly` (`ginmw/rbac.go:99`), `WithRecoveryLogger` (`ginmw/recovery.go:29`), `WithRecoveryErrorWriter` (`ginmw/recovery.go:39`), `Recovery` (`ginmw/recovery.go:52`), `NewMetricsTracker` (`ginmw/red_metrics.go:29`), `WithServiceName` (`ginmw/red_metrics.go:35`), `WithRuntimeMetrics` (`ginmw/red_metrics.go:41`), `WithSkipFunc` (`ginmw/red_metrics.go:47`), `WithMetricsRouteResolver` (`ginmw/red_metrics.go:53`), `REDMetrics` (`ginmw/red_metrics.go:58`), `MetricsEndpoint` (`ginmw/red_metrics.go:90`), `RequestID` (`ginmw/requestid.go:15`), `GetRequestID` (`ginmw/requestid.go:33`), `RespondSuccess` (`ginmw/response.go:29`), `RespondCreated` (`ginmw/response.go:37`), `RespondError` (`ginmw/response.go:45`), `RespondErrorWithDetail` (`ginmw/response.go:56`), `SecurityHeaders` (`ginmw/security.go:14`), `SecurityHeadersWithOptions` (`ginmw/security.go:25`), `SSE` (`ginmw/sse.go:14`), `RouteLabel` (`ginmw/telemetry.go:20`), `Telemetry` (`ginmw/telemetry.go:34`), `WithTenantContextKey` (`ginmw/tenant.go:38`), `WithTenantHeader` (`ginmw/tenant.go:48`), `WithTenantQuery` (`ginmw/tenant.go:58`), `WithBypassRoles` (`ginmw/tenant.go:68`), `WithMembershipChecker` (`ginmw/tenant.go:80`), `WithMembershipResolver` (`ginmw/tenant.go:89`), `WithPrincipalExtractor` (`ginmw/tenant.go:98`), `RequireTenant` (`ginmw/tenant.go:108`), `ExtractTenantID` (`ginmw/tenant.go:213`), `WithTimeoutExemptPaths` (`ginmw/timeout.go:24`), `Timeout` (`ginmw/timeout.go:58`)
- **Constants / Vars**: `DefaultMetrics` (`ginmw/red_metrics.go:26`), `RequestIDHeader` (`ginmw/requestid.go:38`), `DefaultTenantContextKey` (`ginmw/tenant.go:17`), `DefaultTenantHeader` (`ginmw/tenant.go:18`), `DefaultTenantQuery` (`ginmw/tenant.go:19`)

### `health` (18 symbols)

- **Types / Interfaces / Structs**: `BuildInfo` (`health/health.go:43`), `Response` (`health/health.go:50`), `CheckResult` (`health/health.go:61`), `RuntimeInfo` (`health/health.go:67`), `Checker` (`health/health.go:80`), `Service` (`health/health.go:85`), `Option` (`health/health.go:96`)
- **Functions / Methods**: `WithStartTime` (`health/health.go:99`), `WithChecker` (`health/health.go:105`), `WithRuntimeInfo` (`health/health.go:110`), `WithBuildInfo` (`health/health.go:116`), `WithMetadata` (`health/health.go:127`), `WithTimeout` (`health/health.go:137`), `WithRedactErrors` (`health/health.go:148`), `New` (`health/health.go:153`), `*Service.Handler` (`health/health.go:170`), `LivenessHandler` (`health/health.go:285`), `ReadinessHandler` (`health/health.go:298`)

### `hmacauth` (16 symbols)

- **Types / Interfaces / Structs**: `NonceStore` (`hmacauth/hmacauth.go:92`), `Config` (`hmacauth/hmacauth.go:175`)
- **Functions / Methods**: `SignRequest` (`hmacauth/hmacauth.go:50`), `VerifySignature` (`hmacauth/hmacauth.go:70`), `NewNonceStore` (`hmacauth/hmacauth.go:102`), `*NonceStore.CheckAndRemember` (`hmacauth/hmacauth.go:120`), `IsPrivateOrTailscaleIP` (`hmacauth/hmacauth.go:163`), `NewMiddleware` (`hmacauth/hmacauth.go:203`)
- **Constants / Vars**: `DefaultTimestampHeader` (`hmacauth/hmacauth.go:26`), `DefaultNonceHeader` (`hmacauth/hmacauth.go:28`), `DefaultSignatureHeader` (`hmacauth/hmacauth.go:30`), `DefaultMaxClockSkew` (`hmacauth/hmacauth.go:32`), `DefaultMaxBodyBytes` (`hmacauth/hmacauth.go:34`), `DefaultNonceTTL` (`hmacauth/hmacauth.go:36`), `DefaultNonceMaxEntries` (`hmacauth/hmacauth.go:38`), `ErrMissingSecret` (`hmacauth/hmacauth.go:42`)

### `httpclient` (26 symbols)

- **Types / Interfaces / Structs**: `RateLimiter` (`httpclient/options.go:17`), `Metrics` (`httpclient/options.go:22`), `AttemptInfo` (`httpclient/options.go:30`), `Option` (`httpclient/options.go:56`)
- **Functions / Methods**: `DefaultTransport` (`httpclient/client.go:19`), `New` (`httpclient/client.go:43`), `NewInstrumented` (`httpclient/client.go:53`), `NewRoundTripper` (`httpclient/client.go:67`), `WithTransport` (`httpclient/options.go:59`), `WithCircuitBreaker` (`httpclient/options.go:68`), `WithRetry` (`httpclient/options.go:75`), `WithIdempotentRetryOnly` (`httpclient/options.go:85`), `WithOnAttempt` (`httpclient/options.go:94`), `WithRateLimiter` (`httpclient/options.go:101`), `WithRateLimiterKey` (`httpclient/options.go:111`), `WithRateLimiterFunc` (`httpclient/options.go:119`), `WithPerAttemptTimeout` (`httpclient/options.go:126`), `WithTotalTimeout` (`httpclient/options.go:133`), `WithMetrics` (`httpclient/options.go:140`), `WithTelemetry` (`httpclient/options.go:147`), `WithClock` (`httpclient/options.go:154`), `*cancelOnCloseReadCloser.Close` (`httpclient/roundtripper.go:41`), `*resilientTransport.RoundTrip` (`httpclient/roundtripper.go:65`)
- **Constants / Vars**: `ErrRateLimited` (`httpclient/errors.go:9`), `ErrAttemptTimeout` (`httpclient/errors.go:12`), `DefaultMaxRetryBodySize` (`httpclient/roundtripper.go:26`)

### `httpmw` (127 symbols)

- **Types / Interfaces / Structs**: `EdgeCacheConfig` (`httpmw/edgecache.go:17`), `FeatureGateConfig` (`httpmw/featureflag.go:15`), `Middleware` (`httpmw/httpmw.go:26`), `ErrorWriter` (`httpmw/httpmw.go:31`), `LoopbackOnlyOption` (`httpmw/httpmw.go:119`), `PermissionOption` (`httpmw/httpmw.go:243`), `IdempotencyStatus` (`httpmw/idempotency.go:30`), `IdempotencyResponse` (`httpmw/idempotency.go:39`), `IdempotencyRecord` (`httpmw/idempotency.go:46`), `IdempotencyStore` (`httpmw/idempotency.go:53`), `MemoryIdempotencyStore` (`httpmw/idempotency.go:62`), `IdempotencyOption` (`httpmw/idempotency.go:202`), `ImpersonationGuardConfig` (`httpmw/impersonation.go:15`), `MetricsOption` (`httpmw/metrics.go:34`), `MetricsSnapshot` (`httpmw/metrics.go:74`), `MetricsTracker` (`httpmw/metrics.go:90`), `RecoveryErrorWriter` (`httpmw/observability.go:66`), `RecoveryOption` (`httpmw/observability.go:74`), `LoggerOption` (`httpmw/observability.go:164`), `TenantOption` (`httpmw/tenant.go:33`), `TimeoutOption` (`httpmw/timeout.go:18`)
- **Functions / Methods**: `ShouldEdgeCacheResponse` (`httpmw/edgecache.go:88`), `ShouldEdgeCacheResponseWithConfig` (`httpmw/edgecache.go:96`), `NewEdgeCacheHeaderApplier` (`httpmw/edgecache.go:119`), `EdgeCache` (`httpmw/edgecache.go:163`), `EdgeCacheWithConfig` (`httpmw/edgecache.go:175`), `*edgeCacheResponseWriter.Header` (`httpmw/edgecache.go:209`), `*edgeCacheResponseWriter.WriteHeader` (`httpmw/edgecache.go:221`), `*edgeCacheResponseWriter.Write` (`httpmw/edgecache.go:233`), `*edgeCacheResponseWriter.Flush` (`httpmw/edgecache.go:240`), `*edgeCacheResponseWriter.Unwrap` (`httpmw/edgecache.go:249`), `RequireFeature` (`httpmw/featureflag.go:51`), `Chain` (`httpmw/httpmw.go:36`), `Use` (`httpmw/httpmw.go:48`), `RequestID` (`httpmw/httpmw.go:55`), `LimitBody` (`httpmw/httpmw.go:60`), `LimitBodyDefault` (`httpmw/httpmw.go:65`), `LimitBodyAuth` (`httpmw/httpmw.go:70`), `Compress` (`httpmw/httpmw.go:76`), `PrecompressedFileServer` (`httpmw/httpmw.go:82`), `PrecompressedFS` (`httpmw/httpmw.go:88`), `ETag` (`httpmw/httpmw.go:94`), `SecurityHeaders` (`httpmw/httpmw.go:99`), `LoopbackGuard` (`httpmw/httpmw.go:105`), `WithLoopbackOnlyStatus` (`httpmw/httpmw.go:123`), `WithLoopbackOnlyAllowForwarded` (`httpmw/httpmw.go:135`), `WithLoopbackOnlyErrorWriter` (`httpmw/httpmw.go:142`), `LoopbackOnly` (`httpmw/httpmw.go:154`), `CORS` (`httpmw/httpmw.go:202`), `CORSWithConfig` (`httpmw/httpmw.go:214`), `RateLimit` (`httpmw/httpmw.go:219`), `GlobalRateLimit` (`httpmw/httpmw.go:224`), `AuthRateLimit` (`httpmw/httpmw.go:229`), `SSE` (`httpmw/httpmw.go:234`), `WithPermissionErrorWriter` (`httpmw/httpmw.go:247`), `RequirePermission` (`httpmw/httpmw.go:256`), `RequirePermissionWithOptions` (`httpmw/httpmw.go:262`), `RequireAnyPermission` (`httpmw/httpmw.go:277`), `RequireAnyPermissionWithOptions` (`httpmw/httpmw.go:283`), `NewMemoryIdempotencyStore` (`httpmw/idempotency.go:71`), `*MemoryIdempotencyStore.Lock` (`httpmw/idempotency.go:112`), `*MemoryIdempotencyStore.Save` (`httpmw/idempotency.go:129`), `*MemoryIdempotencyStore.Unlock` (`httpmw/idempotency.go:148`), `*MemoryIdempotencyStore.Delete` (`httpmw/idempotency.go:161`), `WithIdempotencyHeaderName` (`httpmw/idempotency.go:205`), `WithIdempotencyEnforceHeader` (`httpmw/idempotency.go:215`), `WithIdempotencyIgnoredMethods` (`httpmw/idempotency.go:222`), `WithIdempotencyStatusCodeMatcher` (`httpmw/idempotency.go:235`), `WithIdempotencyKeyScope` (`httpmw/idempotency.go:245`), `WithIdempotencyMaxResponseBytes` (`httpmw/idempotency.go:255`), `WithIdempotencyErrorWriter` (`httpmw/idempotency.go:265`), `Idempotency` (`httpmw/idempotency.go:276`), `*idempotencyCaptureWriter.WriteHeader` (`httpmw/idempotency.go:436`), `*idempotencyCaptureWriter.Write` (`httpmw/idempotency.go:449`), `*idempotencyCaptureWriter.Flush` (`httpmw/idempotency.go:465`), `*idempotencyCaptureWriter.Unwrap` (`httpmw/idempotency.go:472`), `ImpersonationGuard` (`httpmw/impersonation.go:57`), `WithServiceName` (`httpmw/metrics.go:38`), `WithRuntimeMetrics` (`httpmw/metrics.go:48`), `WithSkipFunc` (`httpmw/metrics.go:56`), `WithMetricsRouteResolver` (`httpmw/metrics.go:65`), `NewMetricsTracker` (`httpmw/metrics.go:115`), `*MetricsTracker.ShouldSkip` (`httpmw/metrics.go:134`), `*MetricsTracker.Quantile` (`httpmw/metrics.go:194`), `*MetricsTracker.Snapshot` (`httpmw/metrics.go:202`), `*MetricsTracker.RecordObservation` (`httpmw/metrics.go:240`), `*MetricsTracker.FinishRequest` (`httpmw/metrics.go:296`), `REDMetrics` (`httpmw/metrics.go:314`), `MetricsEndpoint` (`httpmw/metrics.go:346`), `*MetricsTracker.WriteMetricsResponse` (`httpmw/metrics.go:354`), `*statusResponseWriter.WriteHeader` (`httpmw/observability.go:29`), `*statusResponseWriter.Write` (`httpmw/observability.go:42`), `*statusResponseWriter.Flush` (`httpmw/observability.go:51`), `*statusResponseWriter.Unwrap` (`httpmw/observability.go:58`), `WithRecoveryLogger` (`httpmw/observability.go:77`), `WithRecoveryErrorWriter` (`httpmw/observability.go:87`), `Recovery` (`httpmw/observability.go:100`), `WithLogger` (`httpmw/observability.go:167`), `WithTrustedProxies` (`httpmw/observability.go:174`), `WithSkipPaths` (`httpmw/observability.go:184`), `WithRouteResolver` (`httpmw/observability.go:197`), `WithMinStatus` (`httpmw/observability.go:206`), `WithSlowThreshold` (`httpmw/observability.go:215`), `ShouldLogRequest` (`httpmw/observability.go:223`), `Logger` (`httpmw/observability.go:236`), `WithTenantHeader` (`httpmw/tenant.go:36`), `WithTenantQuery` (`httpmw/tenant.go:45`), `WithBypassRoles` (`httpmw/tenant.go:55`), `WithMembershipChecker` (`httpmw/tenant.go:67`), `WithMembershipResolver` (`httpmw/tenant.go:76`), `WithPrincipalExtractor` (`httpmw/tenant.go:84`), `WithTenantErrorWriter` (`httpmw/tenant.go:93`), `WithTenantContext` (`httpmw/tenant.go:103`), `TenantIDFromContext` (`httpmw/tenant.go:108`), `CheckDuplicateTenantSources` (`httpmw/tenant.go:115`), `IsValidTenantID` (`httpmw/tenant.go:139`), `HasBypassRole` (`httpmw/tenant.go:152`), `VerifyTenantMembership` (`httpmw/tenant.go:166`), `RequireTenant` (`httpmw/tenant.go:207`), `WithTimeoutExemptPaths` (`httpmw/timeout.go:23`), `Timeout` (`httpmw/timeout.go:57`)
- **Constants / Vars**: `DefaultIdempotencyHeader` (`httpmw/idempotency.go:23`), `IdempotencyStatusInProgress` (`httpmw/idempotency.go:34`), `IdempotencyStatusCompleted` (`httpmw/idempotency.go:35`), `DefaultMetrics` (`httpmw/metrics.go:112`), `DefaultTenantHeader` (`httpmw/tenant.go:17`), `DefaultTenantQuery` (`httpmw/tenant.go:18`)

### `httputil` (37 symbols)

- **Types / Interfaces / Structs**: `CORSConfig` (`httputil/cors.go:16`), `DecodeJSONOptions` (`httputil/decode.go:46`), `APIError` (`httputil/response.go:15`), `ErrResponse` (`httputil/response.go:23`), `URLOptions` (`httputil/url.go:31`)
- **Functions / Methods**: `DefaultCORSConfig` (`httputil/cors.go:28`), `HTTPSPreviewOriginPattern` (`httputil/cors.go:42`), `MatchCORSOrigin` (`httputil/cors.go:66`), `MergeVaryHeaders` (`httputil/cors.go:186`), `NewCORSApplier` (`httputil/cors.go:264`), `CORS` (`httputil/cors.go:315`), `DecodeJSON` (`httputil/decode.go:76`), `DecodeOptionalJSON` (`httputil/decode.go:105`), `SanitizeFilename` (`httputil/filename.go:20`), `FormatContentDisposition` (`httputil/filename.go:78`), `WriteJSON` (`httputil/response.go:30`), `OK` (`httputil/response.go:40`), `Created` (`httputil/response.go:45`), `NoContent` (`httputil/response.go:50`), `Error` (`httputil/response.go:55`), `ErrorFromDomain` (`httputil/response.go:71`), `ValidationError` (`httputil/response.go:91`), `ValidateSafeURL` (`httputil/url.go:49`), `IsSafeHTTPURL` (`httputil/url.go:111`), `IsSafeHTTPSURL` (`httputil/url.go:118`)
- **Constants / Vars**: `DefaultMaxJSONBodyBytes` (`httputil/decode.go:18`), `ErrEmptyBody` (`httputil/decode.go:24`), `ErrBodyTooLarge` (`httputil/decode.go:27`), `ErrUnknownField` (`httputil/decode.go:30`), `ErrNullBody` (`httputil/decode.go:33`), `ErrTrailingData` (`httputil/decode.go:36`), `ErrInvalidJSON` (`httputil/decode.go:39`), `DefaultMaxURLLength` (`httputil/url.go:15`), `ErrInvalidURL` (`httputil/url.go:21`), `ErrURLTooLong` (`httputil/url.go:23`), `ErrDisallowedURLScheme` (`httputil/url.go:25`), `ErrURLUserInfoDisallowed` (`httputil/url.go:27`)

### `idempotency` (36 symbols)

- **Types / Interfaces / Structs**: `MemoryStore` (`idempotency/memory.go:20`), `Option` (`idempotency/memory.go:29`), `KeyScopeFunc` (`idempotency/middleware.go:27`), `MiddlewareOptions` (`idempotency/middleware.go:30`), `MiddlewareOption` (`idempotency/middleware.go:40`), `Response` (`idempotency/store.go:15`), `Status` (`idempotency/store.go:22`), `Record` (`idempotency/store.go:31`), `Store` (`idempotency/store.go:37`)
- **Functions / Methods**: `WithLockTTL` (`idempotency/memory.go:33`), `WithResponseTTL` (`idempotency/memory.go:41`), `WithMaxEntries` (`idempotency/memory.go:49`), `NewMemoryStore` (`idempotency/memory.go:56`), `*MemoryStore.Lock` (`idempotency/memory.go:67`), `*MemoryStore.Save` (`idempotency/memory.go:121`), `*MemoryStore.Unlock` (`idempotency/memory.go:149`), `*MemoryStore.Delete` (`idempotency/memory.go:166`), `*MemoryStore.Len` (`idempotency/memory.go:179`), `*MemoryStore.EvictExpired` (`idempotency/memory.go:187`), `WithHeaderName` (`idempotency/middleware.go:43`), `WithEnforceHeader` (`idempotency/middleware.go:53`), `WithIgnoredMethods` (`idempotency/middleware.go:60`), `WithStatusCodeMatcher` (`idempotency/middleware.go:70`), `WithKeyScope` (`idempotency/middleware.go:81`), `WithMaxResponseBytes` (`idempotency/middleware.go:93`), `*responseRecorder.WriteHeader` (`idempotency/middleware.go:138`), `*responseRecorder.Write` (`idempotency/middleware.go:151`), `*responseRecorder.Unwrap` (`idempotency/middleware.go:167`), `Middleware` (`idempotency/middleware.go:172`)
- **Constants / Vars**: `DefaultTableName` (`idempotency/defaults.go:10`), `DefaultLockTTL` (`idempotency/defaults.go:12`), `DefaultResponseTTL` (`idempotency/defaults.go:14`), `DefaultHeaderName` (`idempotency/middleware.go:18`), `ErrAlreadyInProgress` (`idempotency/store.go:12`), `StatusInProgress` (`idempotency/store.go:26`), `StatusCompleted` (`idempotency/store.go:27`)

### `idempotency/pgstore` (16 symbols)

- **Types / Interfaces / Structs**: `DBTX` (`idempotency/pgstore/pgstore.go:48`), `Store` (`idempotency/pgstore/pgstore.go:97`), `Option` (`idempotency/pgstore/pgstore.go:110`)
- **Functions / Methods**: `WithLockTTL` (`idempotency/pgstore/pgstore.go:114`), `WithResponseTTL` (`idempotency/pgstore/pgstore.go:124`), `WithTableName` (`idempotency/pgstore/pgstore.go:134`), `WithNowFunc` (`idempotency/pgstore/pgstore.go:142`), `New` (`idempotency/pgstore/pgstore.go:151`), `*Store.Lock` (`idempotency/pgstore/pgstore.go:182`), `*Store.Save` (`idempotency/pgstore/pgstore.go:289`), `*Store.Unlock` (`idempotency/pgstore/pgstore.go:306`), `*Store.Delete` (`idempotency/pgstore/pgstore.go:317`)
- **Constants / Vars**: `DefaultTableName` (`idempotency/pgstore/pgstore.go:20`), `DefaultLockTTL` (`idempotency/pgstore/pgstore.go:22`), `DefaultResponseTTL` (`idempotency/pgstore/pgstore.go:24`), `SchemaDDL` (`idempotency/pgstore/pgstore.go:30`)

### `idgen` (29 symbols)

- **Types / Interfaces / Structs**: `Alphabet` (`idgen/idgen.go:54`), `Option` (`idgen/idgen.go:75`), `Generator` (`idgen/idgen.go:110`)
- **Functions / Methods**: `WithEntropyBytes` (`idgen/idgen.go:79`), `WithAlphabet` (`idgen/idgen.go:86`), `WithSeparator` (`idgen/idgen.go:94`), `WithReader` (`idgen/idgen.go:101`), `NewGenerator` (`idgen/idgen.go:119`), `*Generator.New` (`idgen/idgen.go:151`), `*Generator.MustNew` (`idgen/idgen.go:168`), `*Generator.Split` (`idgen/idgen.go:177`), `*Generator.Validate` (`idgen/idgen.go:186`), `New` (`idgen/idgen.go:198`), `MustNew` (`idgen/idgen.go:207`), `Split` (`idgen/idgen.go:216`), `Validate` (`idgen/idgen.go:222`)
- **Constants / Vars**: `DefaultEntropyBytes` (`idgen/idgen.go:23`), `MinEntropyBytes` (`idgen/idgen.go:25`), `MaxEntropyBytes` (`idgen/idgen.go:27`), `DefaultSeparator` (`idgen/idgen.go:29`), `ErrInvalidPrefix` (`idgen/idgen.go:40`), `ErrInvalidEntropy` (`idgen/idgen.go:42`), `ErrInvalidSeparator` (`idgen/idgen.go:44`), `ErrInvalidAlphabet` (`idgen/idgen.go:46`), `ErrNilGenerator` (`idgen/idgen.go:48`), `AlphabetBase62` (`idgen/idgen.go:58`), `AlphabetBase32` (`idgen/idgen.go:60`), `AlphabetBase64URL` (`idgen/idgen.go:62`), `AlphabetHex` (`idgen/idgen.go:64`)

### `impersonation` (24 symbols)

- **Types / Interfaces / Structs**: `Mode` (`impersonation/impersonation.go:17`), `Session` (`impersonation/impersonation.go:57`), `Policy` (`impersonation/impersonation.go:70`), `Decision` (`impersonation/impersonation.go:81`)
- **Functions / Methods**: `WithSession` (`impersonation/impersonation.go:89`), `SessionFromContext` (`impersonation/impersonation.go:97`), `DefaultPolicy` (`impersonation/impersonation.go:108`), `ResolvePolicy` (`impersonation/impersonation.go:124`), `ModeHeader` (`impersonation/impersonation.go:147`), `RequestRawPath` (`impersonation/impersonation.go:157`), `EffectiveMode` (`impersonation/impersonation.go:170`), `NormalizePath` (`impersonation/impersonation.go:188`), `EvaluateRequest` (`impersonation/impersonation.go:220`)
- **Constants / Vars**: `ModeReadOnly` (`impersonation/impersonation.go:21`), `ModeFull` (`impersonation/impersonation.go:24`), `HeaderActive` (`impersonation/impersonation.go:27`), `HeaderMode` (`impersonation/impersonation.go:29`), `ErrorCodeBlocked` (`impersonation/impersonation.go:31`), `ErrorCodeExpired` (`impersonation/impersonation.go:33`), `ErrMutationBlocked` (`impersonation/impersonation.go:39`), `ErrPathBlocked` (`impersonation/impersonation.go:42`), `ErrSessionExpired` (`impersonation/impersonation.go:45`), `ErrInvalidMode` (`impersonation/impersonation.go:48`), `ErrPathTraversal` (`impersonation/impersonation.go:51`)

### `jwks` (7 symbols)

- **Types / Interfaces / Structs**: `Key` (`jwks/jwks.go:22`), `Set` (`jwks/jwks.go:33`), `Resolver` (`jwks/jwks.go:63`)
- **Functions / Methods**: `NewResolver` (`jwks/jwks.go:84`), `*Resolver.GetECPublicKey` (`jwks/jwks.go:101`), `GetECPublicKey` (`jwks/jwks.go:287`)
- **Constants / Vars**: `DefaultResolver` (`jwks/jwks.go:74`)

### `logger` (45 symbols)

- **Types / Interfaces / Structs**: `MiddlewareOptions` (`logger/middleware.go:16`), `MiddlewareOption` (`logger/middleware.go:23`), `RedactOption` (`logger/redactor.go:16`), `RedactingHandler` (`logger/redactor.go:83`), `Sampler` (`logger/sampler.go:15`), `SamplingOption` (`logger/sampler.go:20`), `SamplingHandler` (`logger/sampler.go:111`)
- **Functions / Methods**: `Default` (`logger/logger.go:24`), `WithContext` (`logger/logger.go:47`), `FromContext` (`logger/logger.go:56`), `WithField` (`logger/logger.go:66`), `WithFields` (`logger/logger.go:72`), `WithLogger` (`logger/middleware.go:26`), `WithRequestIDHeader` (`logger/middleware.go:35`), `WithExtraAttributes` (`logger/middleware.go:44`), `*statusRecorder.WriteHeader` (`logger/middleware.go:56`), `*statusRecorder.Write` (`logger/middleware.go:61`), `Middleware` (`logger/middleware.go:106`), `WithRedactedKeys` (`logger/redactor.go:26`), `WithRedactedPattern` (`logger/redactor.go:37`), `WithValueScrubber` (`logger/redactor.go:49`), `WithMask` (`logger/redactor.go:58`), `NewRedactingHandler` (`logger/redactor.go:92`), `*RedactingHandler.Enabled` (`logger/redactor.go:112`), `*RedactingHandler.Handle` (`logger/redactor.go:129`), `*RedactingHandler.WithAttrs` (`logger/redactor.go:141`), `*RedactingHandler.WithGroup` (`logger/redactor.go:156`), `WithSamplingClock` (`logger/sampler.go:30`), `WithBypassLevel` (`logger/sampler.go:38`), `WithSamplingKeyFunc` (`logger/sampler.go:45`), `WithSampler` (`logger/sampler.go:52`), `*tokenBucketSampler.Allow` (`logger/sampler.go:87`), `NewSamplingHandler` (`logger/sampler.go:121`), `*SamplingHandler.Enabled` (`logger/sampler.go:145`), `*SamplingHandler.Handle` (`logger/sampler.go:151`), `*SamplingHandler.WithAttrs` (`logger/sampler.go:162`), `*SamplingHandler.WithGroup` (`logger/sampler.go:172`), `NewTraceContextHandler` (`logger/trace_context.go:20`), `*traceContextHandler.Enabled` (`logger/trace_context.go:30`), `*traceContextHandler.Handle` (`logger/trace_context.go:34`), `*traceContextHandler.WithAttrs` (`logger/trace_context.go:51`), `*traceContextHandler.WithGroup` (`logger/trace_context.go:58`)
- **Constants / Vars**: `DefaultRequestIDHeader` (`logger/middleware.go:13`), `DefaultMask` (`logger/redactor.go:13`), `DefaultRedactedKeys` (`logger/redactor.go:67`)

### `loopbackguard` (27 symbols)

- **Types / Interfaces / Structs**: `Option` (`loopbackguard/loopbackguard.go:111`), `Guard` (`loopbackguard/loopbackguard.go:260`)
- **Functions / Methods**: `ValidateLoopbackAddr` (`loopbackguard/loopbackguard.go:40`), `GenerateCSRFToken` (`loopbackguard/loopbackguard.go:81`), `WithAllowedHosts` (`loopbackguard/loopbackguard.go:115`), `WithAllowedOrigins` (`loopbackguard/loopbackguard.go:127`), `WithCSRFToken` (`loopbackguard/loopbackguard.go:139`), `WithCSRFHeader` (`loopbackguard/loopbackguard.go:147`), `WithFallbackCSRFHeaders` (`loopbackguard/loopbackguard.go:157`), `WithCSRFCookie` (`loopbackguard/loopbackguard.go:169`), `WithStrictReferer` (`loopbackguard/loopbackguard.go:178`), `WithAutoNativeBypass` (`loopbackguard/loopbackguard.go:189`), `WithDisableCSRF` (`loopbackguard/loopbackguard.go:197`), `WithSafeMethods` (`loopbackguard/loopbackguard.go:205`), `WithExemptPaths` (`loopbackguard/loopbackguard.go:223`), `WithStrictSecFetchSite` (`loopbackguard/loopbackguard.go:235`), `WithRequireLoopbackPeer` (`loopbackguard/loopbackguard.go:242`), `WithRandReader` (`loopbackguard/loopbackguard.go:250`), `New` (`loopbackguard/loopbackguard.go:267`), `*Guard.Token` (`loopbackguard/loopbackguard.go:305`), `*Guard.VerifyToken` (`loopbackguard/loopbackguard.go:311`), `*Guard.Middleware` (`loopbackguard/loopbackguard.go:319`), `IsLoopbackRemoteAddr` (`loopbackguard/loopbackguard.go:355`)
- **Constants / Vars**: `DefaultCSRFHeader` (`loopbackguard/loopbackguard.go:23`), `DefaultCSRFTokenBytes` (`loopbackguard/loopbackguard.go:25`), `ErrInvalidAddress` (`loopbackguard/loopbackguard.go:30`), `ErrNonLoopbackAddress` (`loopbackguard/loopbackguard.go:32`)

### `maputil` (2 symbols)

- **Functions / Methods**: `Merge` (`maputil/maputil.go:9`), `Filter` (`maputil/maputil.go:21`)

### `markdownutil` (5 symbols)

- **Types / Interfaces / Structs**: `Link` (`markdownutil/markdownutil.go:11`), `LinkValidator` (`markdownutil/markdownutil.go:18`)
- **Functions / Methods**: `DefaultLinkValidator` (`markdownutil/markdownutil.go:23`), `SanitizeLinks` (`markdownutil/markdownutil.go:47`), `ExtractLinks` (`markdownutil/markdownutil.go:54`)

### `metrics` (11 symbols)

- **Types / Interfaces / Structs**: `Counter` (`metrics/metrics.go:20`), `Gauge` (`metrics/metrics.go:28`), `Histogram` (`metrics/metrics.go:36`), `NoopCounter` (`metrics/metrics.go:45`), `NoopGauge` (`metrics/metrics.go:54`), `NoopHistogram` (`metrics/metrics.go:63`)
- **Functions / Methods**: `NoopCounter.Inc` (`metrics/metrics.go:48`), `NoopCounter.Add` (`metrics/metrics.go:51`), `NoopGauge.Set` (`metrics/metrics.go:57`), `NoopGauge.Add` (`metrics/metrics.go:60`), `NoopHistogram.Observe` (`metrics/metrics.go:66`)

### `oauthstate` (61 symbols)

- **Types / Interfaces / Structs**: `PKCEPair` (`oauthstate/oauthstate.go:66`), `Option` (`oauthstate/oauthstate.go:155`), `Sealer` (`oauthstate/oauthstate.go:213`), `ErrorClass` (`oauthstate/oauthstate.go:358`), `StateStore` (`oauthstate/store.go:40`), `StoreOption` (`oauthstate/store.go:72`), `MemoryStateStore` (`oauthstate/store.go:101`), `SealedStoreOption` (`oauthstate/store.go:259`), `SealedStore` (`oauthstate/store.go:282`)
- **Functions / Methods**: `RedactError` (`oauthstate/callback.go:59`), `BuildSafeCallbackRedirect` (`oauthstate/callback.go:84`), `GeneratePKCE` (`oauthstate/oauthstate.go:73`), `GeneratePKCEFromReader` (`oauthstate/oauthstate.go:79`), `ComputePKCEChallenge` (`oauthstate/oauthstate.go:97`), `VerifyPKCE` (`oauthstate/oauthstate.go:104`), `GenerateState` (`oauthstate/oauthstate.go:130`), `GenerateStateFromReader` (`oauthstate/oauthstate.go:136`), `WithTTL` (`oauthstate/oauthstate.go:165`), `WithNowFunc` (`oauthstate/oauthstate.go:172`), `WithRandReader` (`oauthstate/oauthstate.go:181`), `WithMaxClockSkew` (`oauthstate/oauthstate.go:191`), `NewSealer` (`oauthstate/oauthstate.go:222`), `*Sealer.Seal` (`oauthstate/oauthstate.go:262`), `*Sealer.SealWithTTL` (`oauthstate/oauthstate.go:270`), `*Sealer.Open` (`oauthstate/oauthstate.go:304`), `ClassifyOAuthError` (`oauthstate/oauthstate.go:395`), `IsPermanentOAuthError` (`oauthstate/oauthstate.go:416`), `HashState` (`oauthstate/store.go:48`), `WithStoreClock` (`oauthstate/store.go:76`), `WithMaxEntries` (`oauthstate/store.go:86`), `NewMemoryStateStore` (`oauthstate/store.go:113`), `*MemoryStateStore.Save` (`oauthstate/store.go:143`), `*MemoryStateStore.Consume` (`oauthstate/store.go:188`), `*MemoryStateStore.Len` (`oauthstate/store.go:221`), `WithStateBytes` (`oauthstate/store.go:263`), `WithStateRandReader` (`oauthstate/store.go:271`), `NewSealedStore` (`oauthstate/store.go:290`), `*SealedStore.Issue` (`oauthstate/store.go:319`), `*SealedStore.Consume` (`oauthstate/store.go:357`)
- **Constants / Vars**: `ErrInvalidCallbackURL` (`oauthstate/callback.go:17`), `KeySize` (`oauthstate/oauthstate.go:28`), `PKCEMethodS256` (`oauthstate/oauthstate.go:30`), `DefaultPKCEVerifierBytes` (`oauthstate/oauthstate.go:32`), `DefaultStateBytes` (`oauthstate/oauthstate.go:34`), `MinStateBytes` (`oauthstate/oauthstate.go:36`), `MaxStateBytes` (`oauthstate/oauthstate.go:38`), `DefaultTTL` (`oauthstate/oauthstate.go:40`), `ErrInvalidKey` (`oauthstate/oauthstate.go:48`), `ErrInvalidToken` (`oauthstate/oauthstate.go:50`), `ErrExpiredToken` (`oauthstate/oauthstate.go:52`), `ErrInvalidTTL` (`oauthstate/oauthstate.go:54`), `ErrInvalidStateSize` (`oauthstate/oauthstate.go:56`), `ErrorClassPermanent` (`oauthstate/oauthstate.go:362`), `ErrorClassTransient` (`oauthstate/oauthstate.go:364`), `ErrorClassUnknown` (`oauthstate/oauthstate.go:366`), `DefaultMaxStoreEntries` (`oauthstate/store.go:19`), `ErrStateNotFound` (`oauthstate/store.go:25`), `ErrStoreFull` (`oauthstate/store.go:27`), `ErrEmptyState` (`oauthstate/store.go:29`), `ErrNilSealer` (`oauthstate/store.go:31`), `ErrNilStore` (`oauthstate/store.go:33`)

### `pagination` (21 symbols)

- **Types / Interfaces / Structs**: `CursorParams` (`pagination/cursor.go:11`), `CursorResponse` (`pagination/cursor.go:26`), `TypedCursorResponse` (`pagination/cursor.go:44`), `Params` (`pagination/pagination.go:20`), `Response` (`pagination/pagination.go:52`), `TypedResponse` (`pagination/pagination.go:72`), `PageMeta` (`pagination/slice.go:6`)
- **Functions / Methods**: `ParseCursor` (`pagination/cursor.go:18`), `NewCursorResponse` (`pagination/cursor.go:34`), `NewTypedCursorResponse` (`pagination/cursor.go:52`), `EncodeCursor` (`pagination/cursor.go:62`), `DecodeCursor` (`pagination/cursor.go:67`), `Parse` (`pagination/pagination.go:27`), `Params.Offset` (`pagination/pagination.go:35`), `TotalPages` (`pagination/pagination.go:40`), `NewResponse` (`pagination/pagination.go:61`), `NewTypedResponse` (`pagination/pagination.go:81`), `PaginateSlice` (`pagination/slice.go:17`)
- **Constants / Vars**: `DefaultPage` (`pagination/pagination.go:14`), `DefaultLimit` (`pagination/pagination.go:15`), `MaxLimit` (`pagination/pagination.go:16`)

### `piimask` (23 symbols)

- **Types / Interfaces / Structs**: `ScrubCategory` (`piimask/scrub_text.go:26`), `ScrubOption` (`piimask/scrub_text.go:118`)
- **Functions / Methods**: `MaskPersonName` (`piimask/piimask.go:55`), `MaskIdentifier` (`piimask/piimask.go:79`), `HashClientIP` (`piimask/piimask.go:93`), `ScrubOTPsAndSecrets` (`piimask/piimask.go:110`), `ScrubMap` (`piimask/piimask.go:207`), `WithRedactEmails` (`piimask/scrub_text.go:121`), `WithRedactPhones` (`piimask/scrub_text.go:129`), `WithRedactNumericIDs` (`piimask/scrub_text.go:137`), `WithRedactTaxIDs` (`piimask/scrub_text.go:145`), `WithRedactSecrets` (`piimask/scrub_text.go:153`), `WithRedactContactLinks` (`piimask/scrub_text.go:163`), `WithPlaceholder` (`piimask/scrub_text.go:173`), `WithCategoryPlaceholder` (`piimask/scrub_text.go:185`), `ScrubTextWithOptions` (`piimask/scrub_text.go:203`), `ScrubText` (`piimask/scrub_text.go:214`)
- **Constants / Vars**: `CategoryContactLink` (`piimask/scrub_text.go:32`), `CategoryEmail` (`piimask/scrub_text.go:34`), `CategoryNumericID` (`piimask/scrub_text.go:36`), `CategoryOTPOrSecret` (`piimask/scrub_text.go:38`), `CategoryPhone` (`piimask/scrub_text.go:40`), `CategoryTaxID` (`piimask/scrub_text.go:42`)

### `ratelimit` (63 symbols)

- **Types / Interfaces / Structs**: `Limiter` (`ratelimit/limiter.go:15`), `ResultLimiter` (`ratelimit/limiter.go:28`), `LimitReporter` (`ratelimit/limiter.go:35`), `MaxKeysSetter` (`ratelimit/limiter.go:43`), `KeyFunc` (`ratelimit/limiter.go:48`), `OnLimitHandler` (`ratelimit/limiter.go:51`), `Metrics` (`ratelimit/ratelimit.go:33`), `Option` (`ratelimit/ratelimit.go:53`), `Middleware` (`ratelimit/ratelimit.go:134`), `TrustedProxies` (`ratelimit/realip.go:24`), `RealIPOption` (`ratelimit/realip.go:39`), `SlidingWindowLimiter` (`ratelimit/sliding_window.go:27`), `TokenBucketLimiter` (`ratelimit/token_bucket.go:27`)
- **Functions / Methods**: `DefaultKeyFunc` (`ratelimit/limiter.go:54`), `NewWithLimiter` (`ratelimit/limiter.go:59`), `NewWithLimiterOptions` (`ratelimit/limiter.go:77`), `WithClock` (`ratelimit/ratelimit.go:57`), `WithMetrics` (`ratelimit/ratelimit.go:66`), `WithTrustedProxies` (`ratelimit/ratelimit.go:73`), `WithTrustedIPNets` (`ratelimit/ratelimit.go:81`), `WithDefaultTrustedProxies` (`ratelimit/ratelimit.go:88`), `WithKeyFunc` (`ratelimit/ratelimit.go:94`), `WithOnLimitHandler` (`ratelimit/ratelimit.go:104`), `WithLimitHeaders` (`ratelimit/ratelimit.go:114`), `WithMaxKeys` (`ratelimit/ratelimit.go:123`), `New` (`ratelimit/ratelimit.go:141`), `NewGlobal` (`ratelimit/ratelimit.go:160`), `NewAuth` (`ratelimit/ratelimit.go:166`), `TrustedProxies.IPNets` (`ratelimit/realip.go:27`), `TrustedProxies.RealIP` (`ratelimit/realip.go:32`), `WithTrustedPlatformHeader` (`ratelimit/realip.go:74`), `WithServerlessPlatformHeader` (`ratelimit/realip.go:98`), `WithIgnoreXRealIP` (`ratelimit/realip.go:122`), `WithStrictXFFSuffix` (`ratelimit/realip.go:131`), `WithIPv6PrefixMask` (`ratelimit/realip.go:144`), `RealIPWithOptions` (`ratelimit/realip.go:157`), `StrictRealIPOptions` (`ratelimit/realip.go:171`), `RealIP` (`ratelimit/realip.go:197`), `RealIPStrict` (`ratelimit/realip.go:209`), `RealIPWithProxies` (`ratelimit/realip.go:395`), `IsTrusted` (`ratelimit/realip.go:400`), `ExtractIP` (`ratelimit/realip.go:428`), `ParseCIDRorIP` (`ratelimit/realip.go:448`), `ParseTrustedProxies` (`ratelimit/realip.go:470`), `KeyFuncWithTrustedProxies` (`ratelimit/realip.go:488`), `KeyFuncWithRealIPOptions` (`ratelimit/realip.go:499`), `NewSlidingWindow` (`ratelimit/sliding_window.go:53`), `*SlidingWindowLimiter.Limit` (`ratelimit/sliding_window.go:238`), `*SlidingWindowLimiter.SetMaxKeys` (`ratelimit/sliding_window.go:249`), `*SlidingWindowLimiter.Allow` (`ratelimit/sliding_window.go:262`), `*SlidingWindowLimiter.AllowN` (`ratelimit/sliding_window.go:267`), `*SlidingWindowLimiter.AllowRemaining` (`ratelimit/sliding_window.go:278`), `*SlidingWindowLimiter.Remaining` (`ratelimit/sliding_window.go:300`), `*SlidingWindowLimiter.Reset` (`ratelimit/sliding_window.go:313`), `NewTokenBucket` (`ratelimit/token_bucket.go:52`), `*TokenBucketLimiter.Limit` (`ratelimit/token_bucket.go:205`), `*TokenBucketLimiter.SetMaxKeys` (`ratelimit/token_bucket.go:216`), `*TokenBucketLimiter.Allow` (`ratelimit/token_bucket.go:229`), `*TokenBucketLimiter.AllowN` (`ratelimit/token_bucket.go:234`), `*TokenBucketLimiter.AllowRemaining` (`ratelimit/token_bucket.go:245`), `*TokenBucketLimiter.Remaining` (`ratelimit/token_bucket.go:289`), `*TokenBucketLimiter.Reset` (`ratelimit/token_bucket.go:302`)
- **Constants / Vars**: `DefaultTrustedCIDRs` (`ratelimit/realip.go:14`)

### `rbac` (6 symbols)

- **Types / Interfaces / Structs**: `Engine` (`rbac/engine.go:12`)
- **Functions / Methods**: `NewEngine` (`rbac/engine.go:15`), `*Engine.Match` (`rbac/engine.go:25`), `*Engine.HasPermission` (`rbac/engine.go:74`), `*Engine.HasAnyPermission` (`rbac/engine.go:84`), `*Engine.HasAllPermissions` (`rbac/engine.go:94`)

### `rbaccontext` (5 symbols)

- **Functions / Methods**: `WithPermissions` (`rbaccontext/rbaccontext.go:24`), `Permissions` (`rbaccontext/rbaccontext.go:35`), `Can` (`rbaccontext/rbaccontext.go:49`), `CanAny` (`rbaccontext/rbaccontext.go:63`), `CanAll` (`rbaccontext/rbaccontext.go:72`)

### `recovery` (11 symbols)

- **Types / Interfaces / Structs**: `ErrorWriter` (`recovery/recovery.go:22`), `Option` (`recovery/recovery.go:25`)
- **Functions / Methods**: `WithLogger` (`recovery/recovery.go:35`), `WithPanicHook` (`recovery/recovery.go:44`), `WithErrorWriter` (`recovery/recovery.go:52`), `WithDisableDefaultLog` (`recovery/recovery.go:62`), `*responseTracker.WriteHeader` (`recovery/recovery.go:73`), `*responseTracker.Write` (`recovery/recovery.go:85`), `*responseTracker.Flush` (`recovery/recovery.go:92`), `*responseTracker.Unwrap` (`recovery/recovery.go:99`), `Middleware` (`recovery/recovery.go:108`)

### `requestid` (3 symbols)

- **Functions / Methods**: `Middleware` (`requestid/requestid.go:50`), `FromContext` (`requestid/requestid.go:68`)
- **Constants / Vars**: `Header` (`requestid/requestid.go:27`)

### `retry` (9 symbols)

- **Types / Interfaces / Structs**: `Strategy` (`retry/retry.go:33`), `Config` (`retry/retry.go:48`)
- **Functions / Methods**: `Do` (`retry/retry.go:70`), `DoWithResult` (`retry/retry.go:79`)
- **Constants / Vars**: `Constant` (`retry/retry.go:37`), `Linear` (`retry/retry.go:39`), `Exponential` (`retry/retry.go:41`), `ExponentialJitter` (`retry/retry.go:44`), `ErrMaxAttemptsReached` (`retry/retry.go:64`)

### `reverseproxy` (13 symbols)

- **Types / Interfaces / Structs**: `Route` (`reverseproxy/reverseproxy.go:44`), `Config` (`reverseproxy/reverseproxy.go:52`), `Proxy` (`reverseproxy/reverseproxy.go:78`)
- **Functions / Methods**: `New` (`reverseproxy/reverseproxy.go:88`), `*Proxy.ServeHTTP` (`reverseproxy/reverseproxy.go:225`), `*Proxy.CircuitStates` (`reverseproxy/reverseproxy.go:258`)
- **Constants / Vars**: `DefaultTimeout` (`reverseproxy/reverseproxy.go:22`), `DefaultMaxBodyBytes` (`reverseproxy/reverseproxy.go:24`), `DefaultBreakerMaxFailures` (`reverseproxy/reverseproxy.go:26`), `DefaultBreakerResetTimeout` (`reverseproxy/reverseproxy.go:28`), `ErrInvalidBaseURL` (`reverseproxy/reverseproxy.go:33`), `ErrNoRoutes` (`reverseproxy/reverseproxy.go:35`), `ErrInvalidRoute` (`reverseproxy/reverseproxy.go:37`)

### `revocation` (39 symbols)

- **Types / Interfaces / Structs**: `Kind` (`revocation/revocation.go:18`), `Backend` (`revocation/revocation.go:46`), `SubjectRevocationStore` (`revocation/revocation.go:53`), `MemoryOption` (`revocation/revocation.go:59`), `MemoryBackend` (`revocation/revocation.go:94`), `Option` (`revocation/revocation.go:301`), `Checker` (`revocation/revocation.go:380`)
- **Functions / Methods**: `WithMemoryClock` (`revocation/revocation.go:62`), `WithMemoryPruneThreshold` (`revocation/revocation.go:73`), `NewMemoryBackend` (`revocation/revocation.go:103`), `*MemoryBackend.IsRevoked` (`revocation/revocation.go:119`), `*MemoryBackend.Revoke` (`revocation/revocation.go:138`), `*MemoryBackend.SubjectRevokedAt` (`revocation/revocation.go:158`), `*MemoryBackend.RevokeSubjectAt` (`revocation/revocation.go:176`), `*MemoryBackend.PruneExpired` (`revocation/revocation.go:231`), `*MemoryBackend.Len` (`revocation/revocation.go:240`), `WithPositiveTTL` (`revocation/revocation.go:305`), `WithNegativeTTL` (`revocation/revocation.go:315`), `WithTokenNegativeTTL` (`revocation/revocation.go:326`), `WithMaxEntries` (`revocation/revocation.go:337`), `WithFailOpen` (`revocation/revocation.go:347`), `WithClock` (`revocation/revocation.go:354`), `WithOnBackendError` (`revocation/revocation.go:364`), `NewChecker` (`revocation/revocation.go:398`), `*Checker.IsTokenRevoked` (`revocation/revocation.go:435`), `*Checker.IsSubjectRevokedBefore` (`revocation/revocation.go:463`), `*Checker.RevokeToken` (`revocation/revocation.go:507`), `*Checker.RevokeSubject` (`revocation/revocation.go:522`), `*Checker.Invalidate` (`revocation/revocation.go:544`), `*Checker.Clear` (`revocation/revocation.go:553`), `*Checker.CacheLen` (`revocation/revocation.go:562`)
- **Constants / Vars**: `KindToken` (`revocation/revocation.go:22`), `KindSubject` (`revocation/revocation.go:24`), `DefaultPositiveTTL` (`revocation/revocation.go:27`), `DefaultNegativeTTL` (`revocation/revocation.go:29`), `DefaultMaxEntries` (`revocation/revocation.go:31`), `ErrNilBackend` (`revocation/revocation.go:38`), `ErrEmptyKey` (`revocation/revocation.go:40`), `ErrInvalidKind` (`revocation/revocation.go:42`)

### `runtimesettings` (66 symbols)

- **Types / Interfaces / Structs**: `HTTPOption` (`runtimesettings/http.go:25`), `Kind` (`runtimesettings/registry.go:22`), `Definition` (`runtimesettings/registry.go:74`), `Entry` (`runtimesettings/registry.go:90`), `WritableSource` (`runtimesettings/registry.go:98`), `WritableMapSource` (`runtimesettings/registry.go:106`), `Registry` (`runtimesettings/registry.go:191`), `Source` (`runtimesettings/runtimesettings.go:35`), `FuncSource` (`runtimesettings/runtimesettings.go:40`), `MapSource` (`runtimesettings/runtimesettings.go:48`), `Option` (`runtimesettings/runtimesettings.go:105`), `Store` (`runtimesettings/runtimesettings.go:178`)
- **Functions / Methods**: `WithActorFunc` (`runtimesettings/http.go:29`), `WithMaxBodyBytes` (`runtimesettings/http.go:37`), `NewHTTPHandler` (`runtimesettings/http.go:78`), `*httpHandler.ServeHTTP` (`runtimesettings/http.go:94`), `Kind.Valid` (`runtimesettings/registry.go:46`), `NewWritableMapSource` (`runtimesettings/registry.go:115`), `*WritableMapSource.Load` (`runtimesettings/registry.go:125`), `*WritableMapSource.Set` (`runtimesettings/registry.go:141`), `*WritableMapSource.Delete` (`runtimesettings/registry.go:163`), `*WritableMapSource.UpdatedBy` (`runtimesettings/registry.go:179`), `NewRegistry` (`runtimesettings/registry.go:201`), `*Registry.Validate` (`runtimesettings/registry.go:239`), `*Registry.Set` (`runtimesettings/registry.go:254`), `*Registry.Reset` (`runtimesettings/registry.go:273`), `*Registry.Get` (`runtimesettings/registry.go:309`), `*Registry.List` (`runtimesettings/registry.go:326`), `FuncSource.Load` (`runtimesettings/runtimesettings.go:43`), `NewMapSource` (`runtimesettings/runtimesettings.go:54`), `*MapSource.Load` (`runtimesettings/runtimesettings.go:61`), `*MapSource.Set` (`runtimesettings/runtimesettings.go:72`), `*MapSource.Delete` (`runtimesettings/runtimesettings.go:79`), `*MapSource.Replace` (`runtimesettings/runtimesettings.go:86`), `WithTTL` (`runtimesettings/runtimesettings.go:109`), `WithLoadTimeout` (`runtimesettings/runtimesettings.go:119`), `WithErrorBackoff` (`runtimesettings/runtimesettings.go:130`), `WithClock` (`runtimesettings/runtimesettings.go:140`), `WithOnError` (`runtimesettings/runtimesettings.go:150`), `WithInitial` (`runtimesettings/runtimesettings.go:158`), `New` (`runtimesettings/runtimesettings.go:198`), `*Store.Refresh` (`runtimesettings/runtimesettings.go:231`), `*Store.Invalidate` (`runtimesettings/runtimesettings.go:337`), `*Store.Snapshot` (`runtimesettings/runtimesettings.go:350`), `*Store.Int` (`runtimesettings/runtimesettings.go:360`), `*Store.Float64` (`runtimesettings/runtimesettings.go:374`), `*Store.Duration` (`runtimesettings/runtimesettings.go:388`), `*Store.Bool` (`runtimesettings/runtimesettings.go:401`), `*Store.String` (`runtimesettings/runtimesettings.go:414`)
- **Constants / Vars**: `DefaultMaxHTTPBodyBytes` (`runtimesettings/http.go:17`), `KindInt` (`runtimesettings/registry.go:26`), `KindFloat` (`runtimesettings/registry.go:28`), `KindBool` (`runtimesettings/registry.go:30`), `KindString` (`runtimesettings/registry.go:32`), `KindDuration` (`runtimesettings/registry.go:34`), `KindEnum` (`runtimesettings/registry.go:36`), `RedactedValue` (`runtimesettings/registry.go:39`), `ErrNilStore` (`runtimesettings/registry.go:57`), `ErrUnknownKey` (`runtimesettings/registry.go:59`), `ErrInvalidDefinition` (`runtimesettings/registry.go:61`), `ErrInvalidValue` (`runtimesettings/registry.go:63`), `ErrReadOnlySource` (`runtimesettings/registry.go:65`), `DefaultTTL` (`runtimesettings/runtimesettings.go:24`), `DefaultLoadTimeout` (`runtimesettings/runtimesettings.go:26`), `DefaultErrorBackoff` (`runtimesettings/runtimesettings.go:28`), `ErrNilSource` (`runtimesettings/runtimesettings.go:32`)

### `securityheaders` (17 symbols)

- **Types / Interfaces / Structs**: `Config` (`securityheaders/securityheaders.go:40`), `Option` (`securityheaders/securityheaders.go:78`)
- **Functions / Methods**: `WithServerName` (`securityheaders/securityheaders.go:81`), `WithHSTSMaxAge` (`securityheaders/securityheaders.go:88`), `WithDisableHSTS` (`securityheaders/securityheaders.go:96`), `WithHSTSOnlyOverHTTPS` (`securityheaders/securityheaders.go:104`), `WithDisableFrameOptions` (`securityheaders/securityheaders.go:111`), `WithFrameOptionsResolver` (`securityheaders/securityheaders.go:120`), `WithDisableXSSProtection` (`securityheaders/securityheaders.go:127`), `WithCOOP` (`securityheaders/securityheaders.go:135`), `WithCSP` (`securityheaders/securityheaders.go:142`), `WithCSPResolver` (`securityheaders/securityheaders.go:151`), `WithPermissionsPolicy` (`securityheaders/securityheaders.go:158`), `WithCacheControl` (`securityheaders/securityheaders.go:167`), `New` (`securityheaders/securityheaders.go:189`)
- **Constants / Vars**: `DefaultConfig` (`securityheaders/securityheaders.go:175`), `Default` (`securityheaders/securityheaders.go:185`)

### `shutdown` (6 symbols)

- **Types / Interfaces / Structs**: `Hook` (`shutdown/shutdown.go:18`), `Manager` (`shutdown/shutdown.go:24`)
- **Functions / Methods**: `New` (`shutdown/shutdown.go:31`), `*Manager.Register` (`shutdown/shutdown.go:36`), `*Manager.Execute` (`shutdown/shutdown.go:43`), `*Manager.Wait` (`shutdown/shutdown.go:105`)

### `sliceutil` (6 symbols)

- **Functions / Methods**: `Reduce` (`sliceutil/sliceutil.go:9`), `GroupBy` (`sliceutil/sliceutil.go:18`), `Chunk` (`sliceutil/sliceutil.go:29`), `Unique` (`sliceutil/sliceutil.go:50`), `Flatten` (`sliceutil/sliceutil.go:63`), `First` (`sliceutil/sliceutil.go:77`)

### `spacedrep` (17 symbols)

- **Types / Interfaces / Structs**: `Rating` (`spacedrep/spacedrep.go:47`), `State` (`spacedrep/spacedrep.go:66`), `CardState` (`spacedrep/spacedrep.go:80`), `Config` (`spacedrep/spacedrep.go:91`)
- **Functions / Methods**: `Rating.Valid` (`spacedrep/spacedrep.go:61`), `DefaultConfig` (`spacedrep/spacedrep.go:98`), `Retrievability` (`spacedrep/spacedrep.go:109`), `Next` (`spacedrep/spacedrep.go:123`)
- **Constants / Vars**: `ErrInvalidRating` (`spacedrep/spacedrep.go:44`), `RatingAgain` (`spacedrep/spacedrep.go:51`), `RatingHard` (`spacedrep/spacedrep.go:53`), `RatingGood` (`spacedrep/spacedrep.go:55`), `RatingEasy` (`spacedrep/spacedrep.go:57`), `StateNew` (`spacedrep/spacedrep.go:70`), `StateLearning` (`spacedrep/spacedrep.go:72`), `StateReview` (`spacedrep/spacedrep.go:74`), `StateRelearning` (`spacedrep/spacedrep.go:76`)

### `sqlite` (46 symbols)

- **Types / Interfaces / Structs**: `SynchronousMode` (`sqlite/sqlite.go:21`), `CheckpointMode` (`sqlite/sqlite.go:33`), `Querier` (`sqlite/sqlite.go:67`), `Config` (`sqlite/sqlite.go:90`), `Option` (`sqlite/sqlite.go:104`), `DB` (`sqlite/sqlite.go:187`), `Migration` (`sqlite/sqlite.go:449`), `MigrationResult` (`sqlite/sqlite.go:457`), `CheckpointStats` (`sqlite/sqlite.go:572`)
- **Functions / Methods**: `WithQuerier` (`sqlite/sqlite.go:77`), `GetQuerier` (`sqlite/sqlite.go:82`), `WithDriver` (`sqlite/sqlite.go:108`), `WithBusyTimeout` (`sqlite/sqlite.go:115`), `WithJournalMode` (`sqlite/sqlite.go:124`), `WithSynchronous` (`sqlite/sqlite.go:131`), `WithForeignKeys` (`sqlite/sqlite.go:138`), `WithTempStoreMemory` (`sqlite/sqlite.go:145`), `WithCacheSizeKB` (`sqlite/sqlite.go:152`), `WithMaxOpenConns` (`sqlite/sqlite.go:162`), `WithReadOnly` (`sqlite/sqlite.go:171`), `WithEnsureDir` (`sqlite/sqlite.go:179`), `Open` (`sqlite/sqlite.go:239`), `Wrap` (`sqlite/sqlite.go:283`), `*DB.SQL` (`sqlite/sqlite.go:345`), `*DB.Close` (`sqlite/sqlite.go:348`), `*DB.Ping` (`sqlite/sqlite.go:351`), `*DB.ExecContext` (`sqlite/sqlite.go:354`), `*DB.QueryContext` (`sqlite/sqlite.go:359`), `*DB.QueryRowContext` (`sqlite/sqlite.go:364`), `*DB.WithImmediateTx` (`sqlite/sqlite.go:372`), `*DB.WithTx` (`sqlite/sqlite.go:410`), `*DB.UserVersion` (`sqlite/sqlite.go:439`), `*DB.Migrate` (`sqlite/sqlite.go:466`), `*DB.Backup` (`sqlite/sqlite.go:540`), `*DB.Checkpoint` (`sqlite/sqlite.go:579`)
- **Constants / Vars**: `SyncOff` (`sqlite/sqlite.go:25`), `SyncNormal` (`sqlite/sqlite.go:27`), `SyncFull` (`sqlite/sqlite.go:29`), `CheckpointPassive` (`sqlite/sqlite.go:37`), `CheckpointFull` (`sqlite/sqlite.go:39`), `CheckpointRestart` (`sqlite/sqlite.go:41`), `CheckpointTruncate` (`sqlite/sqlite.go:43`), `DefaultBusyTimeout` (`sqlite/sqlite.go:48`), `DefaultJournalMode` (`sqlite/sqlite.go:50`), `ErrNoSQLiteDriver` (`sqlite/sqlite.go:55`), `ErrInvalidConfig` (`sqlite/sqlite.go:57`)

### `sse` (63 symbols)

- **Types / Interfaces / Structs**: `SlowConsumerPolicy` (`sse/hub.go:36`), `HubOption` (`sse/hub.go:60`), `SubscribeOption` (`sse/hub.go:193`), `Subscription` (`sse/hub.go:238`), `Hub` (`sse/hub.go:293`), `RelayOption` (`sse/relay.go:24`), `Event` (`sse/sse.go:28`), `Option` (`sse/sse.go:47`), `Stream` (`sse/sse.go:96`)
- **Functions / Methods**: `WithShardCount` (`sse/hub.go:64`), `WithMaxPerKey` (`sse/hub.go:76`), `WithMaxSilentPerKey` (`sse/hub.go:90`), `WithBufferSize` (`sse/hub.go:100`), `WithEvictOldest` (`sse/hub.go:112`), `WithEvictEvent` (`sse/hub.go:122`), `WithSlowConsumerPolicy` (`sse/hub.go:132`), `WithMonotonicEventIDs` (`sse/hub.go:143`), `WithEventIDPrefix` (`sse/hub.go:155`), `WithSilent` (`sse/hub.go:197`), `WithMaxForKey` (`sse/hub.go:205`), `WithSilentMaxForKey` (`sse/hub.go:218`), `WithClientID` (`sse/hub.go:229`), `*Subscription.ID` (`sse/hub.go:250`), `*Subscription.Key` (`sse/hub.go:255`), `*Subscription.Events` (`sse/hub.go:261`), `*Subscription.Done` (`sse/hub.go:266`), `*Subscription.Silent` (`sse/hub.go:271`), `NewHub` (`sse/hub.go:311`), `*Hub.Subscribe` (`sse/hub.go:357`), `*Hub.Unsubscribe` (`sse/hub.go:511`), `*Hub.Publish` (`sse/hub.go:533`), `*Hub.PublishToKeys` (`sse/hub.go:557`), `*Hub.PublishAll` (`sse/hub.go:619`), `*Hub.PublishJSON` (`sse/hub.go:669`), `*Hub.ActiveCount` (`sse/hub.go:678`), `*Hub.TotalStreams` (`sse/hub.go:694`), `*Hub.CloseKey` (`sse/hub.go:708`), `*Hub.CloseAll` (`sse/hub.go:720`), `WithRelayHeartbeat` (`sse/relay.go:28`), `RelayStream` (`sse/relay.go:45`), `WithHeartbeat` (`sse/sse.go:51`), `WithHeartbeatComment` (`sse/sse.go:61`), `WithRetry` (`sse/sse.go:70`), `WithHeaders` (`sse/sse.go:79`), `NewStream` (`sse/sse.go:112`), `*Stream.LastEventID` (`sse/sse.go:197`), `*Stream.Context` (`sse/sse.go:203`), `*Stream.Send` (`sse/sse.go:208`), `*Stream.SendData` (`sse/sse.go:240`), `*Stream.SendJSON` (`sse/sse.go:245`), `*Stream.SendComment` (`sse/sse.go:254`), `*Stream.Close` (`sse/sse.go:286`), `Handler` (`sse/sse.go:310`)
- **Constants / Vars**: `DefaultHubShards` (`sse/hub.go:20`), `DefaultHubBufferSize` (`sse/hub.go:22`), `ErrTooManyStreams` (`sse/hub.go:29`), `ErrHubClosed` (`sse/hub.go:31`), `SlowConsumerDrop` (`sse/hub.go:40`), `SlowConsumerClose` (`sse/hub.go:43`), `ErrNilSource` (`sse/relay.go:15`), `ContentTypeEventStream` (`sse/sse.go:18`), `ErrStreamingUnsupported` (`sse/sse.go:22`), `ErrStreamClosed` (`sse/sse.go:24`)

### `stringutil` (17 symbols)

- **Functions / Methods**: `OrDefault` (`stringutil/stringutil.go:21`), `Truncate` (`stringutil/stringutil.go:30`), `MaskEmail` (`stringutil/stringutil.go:50`), `MaskPhone` (`stringutil/stringutil.go:102`), `TrimAndLower` (`stringutil/stringutil.go:144`), `IsBlank` (`stringutil/stringutil.go:149`), `FirstNonEmpty` (`stringutil/stringutil.go:155`), `NullIfBlank` (`stringutil/stringutil.go:166`), `ContainsAny` (`stringutil/stringutil.go:175`), `RandomStringFromReader` (`stringutil/stringutil.go:187`), `RandomStringFromCharset` (`stringutil/stringutil.go:203`), `RandomSecureString` (`stringutil/stringutil.go:209`), `RandomAlphanumeric` (`stringutil/stringutil.go:225`), `PrefixedIDFromReader` (`stringutil/stringutil.go:233`), `PrefixedID` (`stringutil/stringutil.go:252`)
- **Constants / Vars**: `ErrInvalidPrefix` (`stringutil/stringutil.go:218`), `ErrInvalidLength` (`stringutil/stringutil.go:220`)

### `telemetry` (20 symbols)

- **Types / Interfaces / Structs**: `MiddlewareOptions` (`telemetry/middleware.go:17`), `MiddlewareOption` (`telemetry/middleware.go:22`), `Config` (`telemetry/telemetry.go:35`), `Option` (`telemetry/telemetry.go:45`), `TracerProvider` (`telemetry/telemetry.go:86`)
- **Functions / Methods**: `WithPropagator` (`telemetry/middleware.go:25`), `*statusRecorder.WriteHeader` (`telemetry/middleware.go:38`), `Middleware` (`telemetry/middleware.go:46`), `InitProvider` (`telemetry/telemetry.go:26`), `WithServiceName` (`telemetry/telemetry.go:48`), `WithServiceVersion` (`telemetry/telemetry.go:55`), `WithEnvironment` (`telemetry/telemetry.go:62`), `WithSampleRate` (`telemetry/telemetry.go:69`), `WithTracerProvider` (`telemetry/telemetry.go:78`), `*TracerProvider.Config` (`telemetry/telemetry.go:92`), `*TracerProvider.Tracer` (`telemetry/telemetry.go:100`), `*TracerProvider.Shutdown` (`telemetry/telemetry.go:109`), `NewTracerProvider` (`telemetry/telemetry.go:121`), `StartSpan` (`telemetry/telemetry.go:148`), `TraceAndSpanID` (`telemetry/telemetry.go:156`)

### `tenantguard` (12 symbols)

- **Types / Interfaces / Structs**: `Principal` (`tenantguard/tenantguard.go:25`), `MembershipChecker` (`tenantguard/tenantguard.go:33`), `MembershipResolver` (`tenantguard/tenantguard.go:37`), `MembershipResolverFunc` (`tenantguard/tenantguard.go:42`), `Config` (`tenantguard/tenantguard.go:54`)
- **Functions / Methods**: `MembershipResolverFunc.HasMembership` (`tenantguard/tenantguard.go:46`), `WithTenantID` (`tenantguard/tenantguard.go:81`), `TenantIDFromContext` (`tenantguard/tenantguard.go:90`), `WithMembershipResolver` (`tenantguard/tenantguard.go:99`), `MembershipResolverFromContext` (`tenantguard/tenantguard.go:108`), `RequireTenant` (`tenantguard/tenantguard.go:135`)
- **Constants / Vars**: `DefaultHeaderName` (`tenantguard/tenantguard.go:17`)

### `timeutil` (14 symbols)

- **Functions / Methods**: `ParseTime` (`timeutil/timeutil.go:38`), `NowIn` (`timeutil/timeutil.go:54`), `FormatIn` (`timeutil/timeutil.go:63`), `StartOfDay` (`timeutil/timeutil.go:74`), `EndOfDay` (`timeutil/timeutil.go:83`), `DateOnly` (`timeutil/timeutil.go:93`), `ParseISODate` (`timeutil/timeutil.go:102`), `AddBusinessDays` (`timeutil/timeutil.go:187`), `BusinessDays` (`timeutil/timeutil.go:207`), `BusinessDaysBetween` (`timeutil/timeutil.go:214`), `CalendarDaysBetween` (`timeutil/timeutil.go:250`), `FiscalYearRange` (`timeutil/timeutil.go:264`)
- **Constants / Vars**: `ErrInvalidTimeFormat` (`timeutil/timeutil.go:12`), `CommonLayouts` (`timeutil/timeutil.go:15`)

### `tokenmgr` (18 symbols)

- **Types / Interfaces / Structs**: `Token` (`tokenmgr/tokenmgr.go:31`), `RefreshFunc` (`tokenmgr/tokenmgr.go:37`), `Option` (`tokenmgr/tokenmgr.go:46`), `Manager` (`tokenmgr/tokenmgr.go:98`)
- **Functions / Methods**: `WithRefreshBefore` (`tokenmgr/tokenmgr.go:50`), `WithMaxKeys` (`tokenmgr/tokenmgr.go:60`), `WithClock` (`tokenmgr/tokenmgr.go:70`), `New` (`tokenmgr/tokenmgr.go:112`), `*Manager.Get` (`tokenmgr/tokenmgr.go:152`), `*Manager.Seed` (`tokenmgr/tokenmgr.go:194`), `*Manager.ForceRefresh` (`tokenmgr/tokenmgr.go:239`), `*Manager.Invalidate` (`tokenmgr/tokenmgr.go:435`), `*Manager.InvalidateIf` (`tokenmgr/tokenmgr.go:450`), `*Manager.Len` (`tokenmgr/tokenmgr.go:496`), `*Manager.Clear` (`tokenmgr/tokenmgr.go:507`)
- **Constants / Vars**: `DefaultMaxKeys` (`tokenmgr/tokenmgr.go:21`), `ErrNilRefreshFunc` (`tokenmgr/tokenmgr.go:25`), `ErrInvalidExpiry` (`tokenmgr/tokenmgr.go:27`)

### `urlguard` (29 symbols)

- **Types / Interfaces / Structs**: `Resolver` (`urlguard/urlguard.go:93`), `DialFunc` (`urlguard/urlguard.go:98`), `Option` (`urlguard/urlguard.go:113`)
- **Functions / Methods**: `WithAllowHTTP` (`urlguard/urlguard.go:116`), `WithAllowPrivateIPs` (`urlguard/urlguard.go:124`), `WithAllowSingleLabelHost` (`urlguard/urlguard.go:135`), `WithStripSensitiveHeadersOnRedirect` (`urlguard/urlguard.go:145`), `WithMaxLength` (`urlguard/urlguard.go:152`), `WithMaxRedirects` (`urlguard/urlguard.go:166`), `WithAllowedSchemes` (`urlguard/urlguard.go:176`), `WithResolver` (`urlguard/urlguard.go:193`), `IsBlockedIP` (`urlguard/urlguard.go:231`), `Validate` (`urlguard/urlguard.go:255`), `Clean` (`urlguard/urlguard.go:304`), `SafeCheckRedirect` (`urlguard/urlguard.go:323`), `SafeDialContext` (`urlguard/urlguard.go:385`), `SafeDialFunc` (`urlguard/urlguard.go:396`), `ResolveAndValidateIPs` (`urlguard/urlguard.go:445`)
- **Constants / Vars**: `DefaultMaxLength` (`urlguard/urlguard.go:21`), `DefaultMaxRedirects` (`urlguard/urlguard.go:23`), `ErrEmptyURL` (`urlguard/urlguard.go:28`), `ErrURLTooLong` (`urlguard/urlguard.go:30`), `ErrInvalidURL` (`urlguard/urlguard.go:32`), `ErrSchemeNotAllowed` (`urlguard/urlguard.go:34`), `ErrUserInfoNotAllowed` (`urlguard/urlguard.go:36`), `ErrHostNotAllowed` (`urlguard/urlguard.go:38`), `ErrBlockedIP` (`urlguard/urlguard.go:40`), `ErrResolutionFailed` (`urlguard/urlguard.go:42`), `ErrTooManyRedirects` (`urlguard/urlguard.go:44`)

### `uuidutil` (11 symbols)

- **Types / Interfaces / Structs**: `UUID` (`uuidutil/uuidutil.go:12`)
- **Functions / Methods**: `New` (`uuidutil/uuidutil.go:18`), `NewString` (`uuidutil/uuidutil.go:23`), `NewV7` (`uuidutil/uuidutil.go:28`), `NewV7String` (`uuidutil/uuidutil.go:37`), `Parse` (`uuidutil/uuidutil.go:42`), `ParsePtr` (`uuidutil/uuidutil.go:47`), `MustParse` (`uuidutil/uuidutil.go:59`), `IsValid` (`uuidutil/uuidutil.go:64`), `IsNil` (`uuidutil/uuidutil.go:70`)
- **Constants / Vars**: `Nil` (`uuidutil/uuidutil.go:15`)

### `validation` (2 symbols)

- **Types / Interfaces / Structs**: `FieldError` (`validation/validation.go:15`)
- **Functions / Methods**: `FormatErrors` (`validation/validation.go:22`)

### `workerpool` (15 symbols)

- **Types / Interfaces / Structs**: `Metrics` (`workerpool/workerpool.go:23`), `Option` (`workerpool/workerpool.go:32`), `Pool` (`workerpool/workerpool.go:56`)
- **Functions / Methods**: `WithLogger` (`workerpool/workerpool.go:35`), `WithPanicHandler` (`workerpool/workerpool.go:42`), `WithMetrics` (`workerpool/workerpool.go:49`), `New` (`workerpool/workerpool.go:72`), `*Pool.Submit` (`workerpool/workerpool.go:163`), `*Pool.SubmitContext` (`workerpool/workerpool.go:197`), `*Pool.Stop` (`workerpool/workerpool.go:240`), `*Pool.StopWait` (`workerpool/workerpool.go:251`), `*Pool.Drain` (`workerpool/workerpool.go:258`), `*Pool.IsClosed` (`workerpool/workerpool.go:263`)
- **Constants / Vars**: `ErrPoolClosed` (`workerpool/workerpool.go:17`), `ErrQueueFull` (`workerpool/workerpool.go:20`)

---

## 4. Standalone Submodule: `telemetry/otlp` (`31` exported symbols)

`github.com/abeta-dev/go-libs/telemetry/otlp` ships its own `telemetry/otlp/go.mod` (`go.opentelemetry.io/otel` `v1.48.0`, zero `replace` directives, zero coupling to root `go.mod`, released under dual tag `telemetry/otlp/v0.19.0`) so OpenTelemetry SDK and exporter dependencies never leak into the root 65-package module (`1694` root symbols).

- **Vars**: `ErrInvalidConfig` (`telemetry/otlp/otlp.go:29`)
- **Types**: `Option` (`telemetry/otlp/otlp.go:97`), `Provider` (`telemetry/otlp/provider.go:29`)
- **Functions / Methods**: `WithServiceName` (`telemetry/otlp/otlp.go:100`), `WithServiceVersion` (`telemetry/otlp/otlp.go:103`), `WithEnvironment` (`telemetry/otlp/otlp.go:107`), `WithResourceAttributes` (`telemetry/otlp/otlp.go:110`), `WithEndpoint` (`telemetry/otlp/otlp.go:119`), `WithInsecure` (`telemetry/otlp/otlp.go:123`), `WithHeaders` (`telemetry/otlp/otlp.go:127`), `WithTimeout` (`telemetry/otlp/otlp.go:147`), `WithCompression` (`telemetry/otlp/otlp.go:157`), `WithGzip` (`telemetry/otlp/otlp.go:168`), `WithTLSConfig` (`telemetry/otlp/otlp.go:172`), `WithHTTPClient` (`telemetry/otlp/otlp.go:183`), `WithPropagator` (`telemetry/otlp/otlp.go:192`), `WithSampler` (`telemetry/otlp/otlp.go:201`), `WithMetricInterval` (`telemetry/otlp/otlp.go:211`), `WithEnvLookup` (`telemetry/otlp/otlp.go:221`), `WithSpanExporter` (`telemetry/otlp/otlp.go:231`), `WithMetricReader` (`telemetry/otlp/otlp.go:241`), `*Provider.TracerProvider` (`telemetry/otlp/provider.go:39`), `*Provider.MeterProvider` (`telemetry/otlp/provider.go:47`), `*Provider.Propagator` (`telemetry/otlp/provider.go:56`), `*Provider.TracesEnabled` (`telemetry/otlp/provider.go:64`), `*Provider.MetricsEnabled` (`telemetry/otlp/provider.go:67`), `*Provider.Enabled` (`telemetry/otlp/provider.go:70`), `*Provider.ForceFlush` (`telemetry/otlp/provider.go:75`), `*Provider.Shutdown` (`telemetry/otlp/provider.go:85`), `New` (`telemetry/otlp/provider.go:122`), `Init` (`telemetry/otlp/provider.go:129`)
