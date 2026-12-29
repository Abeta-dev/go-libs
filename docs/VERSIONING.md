# Versioning Policy & Package Maturity Matrix

This document outlines the versioning guarantees, breaking change communication policy, package maturity lifecycle, and path to `v1.0.0` for `github.com/abeta-dev/go-libs`.

---

## 1. Pre-1.0 Versioning Contract (`v0.x.y`)

`go-libs` follows [Semantic Versioning 2.0.0](https://semver.org/). Because the library is currently pre-1.0 (`v0.25.0` / `v0.25.x`), consumers should be aware of the following expectations:

- **Minor Releases (`v0.X.0`)**: May introduce new packages, enhancements, or breaking API refactorings as APIs are consolidated for long-term maintainability.
- **Patch Releases (`v0.x.Y`)**: Strictly reserved for backward-compatible bug fixes, performance improvements, and security patches. Zero breaking API changes occur in patch releases.
- **Breaking Change & Strict `N + 2` Minor-Release Deprecation Window Policy**:
  - Every breaking change is explicitly documented in [CHANGELOG.md](../CHANGELOG.md) under `### Removed (BREAKING)` and `### Changed`.
  - **Strict `N + 2` Deprecation Window (`./scripts/check_deprecation.sh`)**: Any symbol slated for deprecation must carry a machine-verifiable Godoc annotation matching the exact format:
    `// Deprecated: Since vX.Y.Z (remove in >= vA.B.C). Use <NewSymbol> instead.`
    where `(A > X) || (A == X && B >= Y + 2)` (at least **2 minor releases** between initial deprecation and removal). CI (`./scripts/check_deprecation.sh`) rejects malformed deprecation comments, windows shorter than `N + 2` minor releases, and premature symbol removals against the previous release tag.
  - **Leaf Import & Depth-0 DAG Isolation (`./scripts/check_leaf_imports.sh`)**: CI enforces that all **57 Depth-0 pure internal leaf packages** maintain zero internal `github.com/abeta-dev/go-libs/*` production imports and all **64 minimal-footprint leaf packages** resolve in an isolated `go.mod` sandbox with zero `gin`, `pgx`, or `otel` dependencies.
  - Compile-time breaking changes are never introduced in patch releases.

---

## 2. Package Maturity Matrix

Not all packages in `go-libs` have the same degree of API finality. To help engineering teams evaluate production risk without guessing, packages are classified into three tiers:

- **Stable**: No breaking changes are planned. High test coverage (typically >= 90%) and used in production. While `go-libs` is v0.x, a minor release can still change a Stable package's API or defaults; every such change is listed in `CHANGELOG.md` under `### Removed (BREAKING)` or `### Changed` (Section 1), and a removed API first goes through the `N + 2` minor-release deprecation window described there.
- **Early**: Production-ready implementation that has undergone recent surface consolidation or is subject to ergonomic refinements based on community feedback.
- **Experimental / Deprecated**: Transitional APIs that may be superseded by standard CNCF/Go patterns or scheduled for deprecation.

### Complete Inventory (70 Packages: 28 Stable, 42 Early, 0 Deprecated)

| Package | Maturity Tier | Measured Coverage | API Status & Production Risk |
| :--- | :--- | :--- | :--- |
| `apperror` | **Stable** | 100.0% | Canonical domain error types and JSON encoders. No breaking changes planned. |
| `async` | **Stable** | 100.0% | Panic-safe goroutines and bounded concurrency orchestration. No breaking changes planned. |
| `bodylimit` | **Stable** | 100.0% | Request body cap Gin middleware. Complete and stable. |
| `circuitbreaker` | **Stable** | 100.0% | Consecutive-failure and failure-ratio state machines. Low risk. |
| `compress` | **Stable** | 100.0% | SSE/WebSocket-safe Brotli (`br`) & Gzip (`gzip`) HTTP compression (`WithSkipFunc`), request decompression, and precompressed SPA file server. No breaking changes planned. |
| `cryptoutil` | **Stable** | 100.0% | AES-256-GCM `FieldCipher`/`Keyring`/`DeriveKeyHKDF`, constant-time HMAC-SHA256 hex & Base64, `SignedTokenCodec`, bcrypt password hashing, and CSPRNG generators. No breaking changes planned. |
| `env` | **Stable** | 100.0% | Zero-dependency typed environment variable parser (`Float64`, `Slice`) and `.env` loader (`LoadDotEnv`, `LoadDotEnvOverload`). No breaking changes planned. |
| `fsm` | **Stable** | 100.0% | Declarative in-memory finite state machine with O(1) state transitions. No breaking changes planned. |
| `ginmw` | **Stable** | 100.0% | Unified Gin middleware chain; guarded by strict 100% CI gate. |
| `health` | **Stable** | 100.0% | Parallel dependency checks (`WithBuildInfo`, `WithMetadata`, `WithTimeout`, `WithRedactErrors`, zero-body `HEAD`, lock-free `runtime/metrics`) and Kubernetes HTTP probes. No breaking changes planned. |
| `httputil` | **Stable** | 100.0% | Standardized JSON envelopes, bounded single-value JSON request decoders (`DecodeJSON`, `DecodeOptionalJSON`), strict real-preflight CORS (`MaxAge`, `MergeVaryHeaders`, HTTPS preview regexes), safe URL validation, and RFC 6266 Content-Disposition helpers. No breaking changes planned. |
| `jwks` | **Stable** | 100.0% | Thread-safe cached JWKS resolver for ES256 (P-256) and RS256 (2048 to 16384-bit) keys, https-only URLs, and stale keys capped at `DefaultMaxStaleAge` (24 h). No breaking changes planned. |
| `maputil` | **Stable** | 100.0% | Generic map helpers (Merge, Filter). No breaking changes planned. |
| `metrics` | **Stable** | *Interfaces* | Framework-agnostic Counter, Gauge, Histogram interfaces. No breaking changes planned. |
| `pagination` | **Stable** | 100.0% | Offset-based request query parser and generic slice pagination. No breaking changes planned. |
| `rbac` | **Stable** | 100.0% | Role-based access control engine with wildcard matching. Low risk. |
| `rbaccontext` | **Stable** | 100.0% | Context permission attachment and evaluation helpers. Low risk. |
| `recovery` | **Stable** | 100.0% | Panic recovery middleware (`http.ErrAbortHandler`-compliant, `headerWritten` guarded) with structured logging, `WithPanicHook`, `WithErrorWriter`, and `WithDisableDefaultLog`. Low risk. |
| `requestid` | **Stable** | 100.0% | W3C correlation ID middleware and context propagator. No breaking changes planned. |
| `retry` | **Stable** | 100.0% | Context-aware exponential backoff with full jitter. Low risk. |
| `securityheaders` | **Stable** | 100.0% | OWASP defensive HTTP security headers with `WithDisableHSTS`, `WithHSTSOnlyOverHTTPS`, `WithFrameOptionsResolver`, `WithDisableFrameOptions`, `WithCOOP`, `WithDisableXSSProtection`, `WithCacheControl`, and `WithCSPResolver`. Low risk. |
| `shutdown` | **Stable** | 100.0% | Graceful OS signal interception and teardown coordinator. Low risk. |
| `sliceutil` | **Stable** | 100.0% | Generic slice algorithms (Reduce, GroupBy, Chunk, Unique, Flatten, First). No breaking changes planned. |
| `stringutil` | **Stable** | 100.0% | Masking, cryptographically secure random strings, `FirstNonEmpty`/`NullIfBlank`, and validated `PrefixedID` generators. No breaking changes planned. |
| `timeutil` | **Stable** | 100.0% | UTC/location time arithmetic, business days, `DateOnly`, strict `ParseISODate`, `CalendarDaysBetween`, `FiscalYearRange`, and heuristic parsing. |
| `uuidutil` | **Stable** | 100.0% | Centralized RFC 4122 UUID operations and validation. No breaking changes planned. |
| `validation` | **Stable** | 100.0% | Formatter translating validator/v10 errors into client JSON. |
| `workerpool` | **Stable** | 100.0% | Bounded concurrent worker pool with task queue. Low risk. |
| `cache` | **Early** | 100.0% | Singleflight cache unified into `TypedCache` with `EvictionPolicy` and background TTL sweeping across all policies (`SampledLRU`, `LRU`, `LFU`, `FIFO`). API undergoing stabilization. |
| `clock` | **Early** | 100.0% | Mockable time abstraction with RealClock and advanceable FakeClock. API undergoing stabilization. |
| `db` | **Early** | 100.0% | pgx connection pool wrapper and transaction runner. Hardened against connection leaks. |
| `httpclient` | **Early** | 100.0% | Resilient composed HTTP client (`DefaultTransport`, `NewInstrumented`, `WithIdempotentRetryOnly`, `429`/`Retry-After`, `WithOnAttempt`, rate limiting, circuit breaking, retries). API undergoing stabilization. |
| `idempotency` | **Early** | 100.0% | In-memory idempotency store and tenant-scoped, bounded-buffer middleware (`WithKeyScope`, `WithMaxResponseBytes`); root `PGStore` helpers were removed in `v0.16.0` (announced in `v0.13.0`); use `idempotency/pgstore`. The package is now a pgx-free Depth-0 leaf. |
| `idempotency/pgstore` | **Early** | 100.0% | Decoupled PostgreSQL `pgx/v5` adapter implementing `idempotency.Store` with atomic lease reclaim and minimal `DBTX` interface. |
| `logger` | **Early** | 100.0% | Context-aware structured logging with slog, sampling, pluggable value scrubbers, zero-OTel trace correlation, and sensitive field redaction. |
| `ratelimit` | **Early** | 100.0% | In-memory Token Bucket & Sliding Window limiters with bounded `WithMaxKeys`, atomic `AllowRemaining`, dynamic `Retry-After`, and fail-closed `RealIPStrict` / `StrictRealIPOptions` / `RealIPWithOptions`. |
| `telemetry` | **Early** | 100.0% | OpenTelemetry distributed tracing wrapper with global/instance-scoped providers (`WithTracerProvider`) and `TraceAndSpanID`. Opt-in OTLP/HTTP bootstrap lives in standalone submodule `telemetry/otlp` (`go.mod` isolated). |
| `etag` | **Early** | 100.0% | RFC 9110 ETag / If-None-Match (304) and version-gated JSON middleware with client auto-bust. |
| `httpmw` | **Early** | 100.0% | Zero-Gin, zero-pgx, zero-OTel stdlib `net/http` middleware suite (`MetricsTracker`, `RequireTenant`, `Logger`, `Recovery`, `LoopbackOnly`, `EdgeCache`, `Idempotency`, `Timeout`, `RequireFeature`, `ImpersonationGuard`, `ETag`, `SSE`, `ErrorWriter`) with full `ginmw` parity. |
| `loopbackguard` | **Early** | 100.0% | Local-first loopback address guard (`IsLoopbackRemoteAddr`, `ValidateLoopbackAddr`), DNS-rebinding Host allowlist, Same-Origin & CSRF verification. |
| `sqlite` | **Early** | 100.0% | Driver-agnostic embedded SQLite WAL helper (`busy_timeout`, `BEGIN IMMEDIATE`, `user_version` migrations, `VACUUM INTO` backup). |
| `sse` | **Early** | 100.0% | First-class Server-Sent Events (`text/event-stream`) streaming, upstream `RelayStream`, and lock-striped pub/sub `Hub` (`WithEvictOldest`, `WithMaxForKey`, `WithSlowConsumerPolicy`, `PublishAll`, `WithMonotonicEventIDs`). |
| `piimask` | **Early** | 100.0% | Rune-safe person name/identifier masking, salted SHA-256 IP digests, OTP/secret scrubbing, configurable free-text `ScrubText`, and recursive `ScrubMap` for DPDP/GDPR logs. |
| `tenantguard` | **Early** | 100.0% | Zero-dependency `net/http` cross-tenant IDOR guard (`MembershipResolver`, `Principal`, `MembershipChecker`) with fail-closed `400`/`403` enforcement. |
| `deltasync` | **Early** | 100.0% | Zero-dependency generic bidirectional Last-Write-Wins (LWW) delta synchronization engine with tombstone compaction. |
| `hmacauth` | **Early** | 100.0% | Zero-dependency canonical HMAC-SHA256 request signing, anti-replay `NonceStore`, and private/Tailscale peer guard. |
| `reverseproxy` | **Early** | 100.0% | Minimal-footprint allowlisted HTTP reverse proxy with per-route circuit breakers, body limits, header allowlisting, and SSE flushing. |
| `configlayer` | **Early** | 100.0% | Zero-dependency generic layered configuration resolver with restrictive merge policies, allowlists, and hard bounds clamping. |
| `fieldcrypto` | **Early** | 100.0% | Zero-dependency versioned AES-256-GCM field encryption with HKDF-SHA256 subkey separation, wire-compatibility encoding/KDF/normalizer/independent empty-passthrough options (`WithBlindIndexEmptyPassthrough`), constant-time `VerifyBlindIndex`, and legacy-key fallback. |
| `markdownutil` | **Early** | 100.0% | Zero-dependency linear-time `O(n)` safe Markdown inline link sanitizer and extractor. |
| `urlguard` | **Early** | 100.0% | Zero-dependency SSRF-safe outbound URL validator, single-label host defense, private/metadata IP classifier, cross-origin credential-stripping `SafeCheckRedirect`, `SafeDialFunc`, and `ResolveAndValidateIPs`. |
| `csvimport` | **Early** | 100.0% | Zero-dependency memory-bounded CSV ingestion with UTF-8 BOM handling, header normalization, alias resolution, ragged-row safety, and 1-based line tracking. |
| `geoutil` | **Early** | 100.0% | Zero-dependency WGS84 spherical Haversine distance, forward azimuth bearing, circular/polygonal geofencing, and travel ETA estimation. |
| `spacedrep` | **Early** | 100.0% | Zero-dependency deterministic pure-math FSRS v4.5 spaced-repetition memory scheduling algorithm. |
| `featureflag` | **Early** | 100.0% | Zero-dependency deterministic feature-flag registry with Ports & Adapters storage, TTL caching, per-tenant overrides, and SHA-256 rollout bucketing. |
| `impersonation` | **Early** | 100.0% | Zero-dependency RFC 8693 impersonation safety guard with fail-closed path traversal normalization, sensitive prefix/suffix/matcher blocking, read-only POST allowlisting, and read-only default request evaluation. |
| `fileguard` | **Early** | 100.0% | Zero-dependency deep upload content verifier (magic bytes, active SVG/HTML/XML masquerade blocking, ZIP/OOXML zip-bomb & ZipSlip caps, and VBA/OLE/ActiveX macro rejection). |
| `oauthstate` | **Early** | 100.0% | Zero-dependency OAuth 2.0 CSRF state, RFC 7636 PKCE, AES-256-GCM AAD sealed tokens, and permanent-vs-transient error classifier. |
| `tokenmgr` | **Early** | 100.0% | Zero-dependency generic per-key anti-stampede CAS proactive token refresh manager with context-cancelable singleflight waits and bounded LRU eviction. |
| `revocation` | **Early** | 100.0% | Zero-dependency fail-closed positive+negative LRU cached JTI and subject revocation checker with pluggable `Backend` port. |
| `batcher` | **Early** | 100.0% | Zero-dependency generic bounded async event batcher with O(1) ring buffer, configurable overflow strategies, panic isolation, and graceful shutdown drain. |
| `budgetguard` | **Early** | 100.0% | Zero-dependency concurrency-safe UTC daily spend circuit breaker in exact `int64` micro-units with automatic midnight rollover, validated `ReserveUSD`, and clamped `Refund`. |
| `runtimesettings` | **Early** | 100.0% | Zero-dependency singleflight TTL-cached runtime settings store with fail-safe last-known-good fallback and clamped typed accessors. |
| `idgen` | **Early** | 100.0% | Zero-dependency cryptographically random prefixed public ID generator with Base62/Base32/Base64URL/Hex alphabet strategies. |
| `buildinfo` | **Early** | 100.0% | Zero-dependency process build & VCS metadata extraction (`runtime/debug.ReadBuildInfo`), override merging, and flat map adapters for `health` and metrics. |
| `cacheepoch` | **Early** | 100.0% | Zero-dependency global & per-user `X-Cache-Epoch: g:<n>:u:<n>` HTTP cache-invalidation protocol, pluggable `Store`/`MemoryStore`, bounded LRU singleflight TTL `Service`, and fail-open `net/http` `Middleware`. |
| `obsring` | **Early** | 100.0% | Zero-dependency generic bounded diagnostics ring buffer (`Ring[T]`), cardinality-capped per-route RED latency percentile `Recorder` (`HTTPMiddleware`, lock-free `runtime/metrics`), and defensive-cloning log/span diagnostics `Hub`. |
| `admintoken` | **Early** | 100.0% | Stateless HMAC-SHA256 admin/impersonation bearer codec with key rotation, issuer/audience binding, `b64:` env-safe hash decoding, and constant-time password verification. |
| `forwardauth` | **Early** | 100.0% | Zero-dependency `__Host-` HMAC-SHA256 SSO cookie issuer/verifier and reverse-proxy `forward_auth` handler with fail-closed revocation, spoofed header stripping, and CR/LF rejection. |
| `phoneutil` | **Early** | 100.0% | Zero-dependency pure-stdlib ITU-T E.164 international phone normalization, strict validation, gateway `+` stripping, longest-prefix country code splitting, and DPDP/GDPR-safe log/UI masking. |

---

## 3. Path to `v1.0.0`

We will not cut `v1.0.0` arbitrarily or against a calendar deadline. `v1.0.0` marks a permanent backward-compatibility commitment under the Go module compatibility promise.

Before releasing `v1.0.0`, all of the following conditions must be met:

1. **Package Stabilization**: All packages currently marked **Early** (`cache`, `clock`, `db`, `httpclient`, `idempotency`, `logger`, `ratelimit`, `telemetry`) must reach **Stable** status, with zero breaking API modifications across two consecutive minor releases.
2. **Production Validation**: Demonstration of stable production deployment across multiple independent backend services without memory leaks, goroutine leaks, or lock contention regressions.
3. **Complete Godoc & Examples**: 100% of exported packages must feature runnable, testable `Example*()` functions validated by `go test`.
4. **Truth-Gate Pass**: Zero drift in documentation, coverage, and symbol verification scripts across all quality gates.
