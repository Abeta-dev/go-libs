---
name: go-libs
description: Umbrella router and integration guide for github.com/abeta-dev/go-libs (v0.11.0, 53 Go packages, 100.0% statement coverage). Use when selecting packages, wiring HTTP/Gin or stdlib net/http services with strict CORS, AEAD/HKDF field encryption, request timeouts, SLI metrics, SSRF urlguard, SSE streaming/relay/Hub, ETag, loopback CSRF guards, allowlisted reverseproxy, hmacauth, deltasync, configlayer, markdownutil, geoutil, csvimport, spacedrep, resilience, RBAC, PostgreSQL/SQLite, or OpenTelemetry, or running go-libs truth gates.
---

# `go-libs` Umbrella Skill (`v0.11.0`)

Module (`go.mod` import path): `github.com/abeta-dev/go-libs` (`@v0.11.0`, `Go 1.26.0`, **100.0% statement coverage**)

## When to Use

- Choosing which of the **53 packages** in `github.com/abeta-dev/go-libs` solves a backend engineering requirement
- Wiring a production HTTP/Gin or zero-Gin stdlib `net/http` desktop/edge BFF with SSRF `urlguard`, SSE streaming/pub-sub, ETag/304, loopback CSRF guards, HKDF field encryption, layered config, structured logging, OpenTelemetry, resilience, PostgreSQL/SQLite, and RBAC
- Maintaining or contributing to `go-libs` and passing `./scripts/check_secrets.sh`, `./scripts/check_version.sh`, `./scripts/check_leaf_imports.sh`, `./scripts/check_deprecation.sh`, and `./scripts/check_coverage.sh`

## Subskill Routing

| Domain | Subskill | Covered Packages |
| :--- | :--- | :--- |
| **Resilience & Concurrency** | [`go-libs-resilience`](../go-libs-resilience/SKILL.md) | `retry`, `circuitbreaker`, `ratelimit`, `workerpool`, `cache`, `async`, `shutdown`, `fsm`, `clock`, `metrics` |
| **HTTP, Gin & Edge Middleware** | [`go-libs-http-gin`](../go-libs-http-gin/SKILL.md) | `ginmw`, `httpmw`, `compress`, `etag`, `loopbackguard`, `reverseproxy`, `sse`, `urlguard`, `httpclient`, `httputil`, `pagination`, `idempotency`, `health`, `requestid`, `recovery`, `securityheaders`, `bodylimit`, `tenantguard`, `validation` |
| **Data, Security & Observability** | [`go-libs-data-security`](../go-libs-data-security/SKILL.md) | `db`, `sqlite`, `rbac`, `rbaccontext`, `hmacauth`, `jwks`, `cryptoutil`, `fieldcrypto`, `telemetry`, `logger` |
| **Foundation & Type-Safe Utilities** | [`go-libs-foundation`](../go-libs-foundation/SKILL.md) | `apperror`, `configlayer`, `csvimport`, `deltasync`, `env`, `geoutil`, `markdownutil`, `piimask`, `sliceutil`, `spacedrep`, `maputil`, `stringutil`, `timeutil`, `uuidutil` |

## Complete 53-Package Inventory

1. `apperror` — Canonical error codes and structured domain errors (`Error`, `Code`, `New`, `Wrap`, `BadRequest`, `Unauthorized`, `Forbidden`, `NotFound`, `Conflict`, `Internal`).
2. `async` — Panic-safe goroutines and bounded concurrency orchestration (`Go`, `GoCtx`, `Parallel`, `ParallelLimit`).
3. `bodylimit` — `net/http` request body byte-limit middleware (`New`, `MB`, `KB`).
4. `cache` — Generic singleflight stampede-protected multi-policy cache with prefix/tag invalidation and fetch status (`TypedCache[T]`, `NewTypedCache`, `GetOrFetchWithStatus`, `GetOrFetchWithTags`, `DeletePrefix`, `SetWithTags`, `InvalidateTag`, `FetchStatus`).
5. `circuitbreaker` — Outbound 3-state (`Closed`, `Open`, `HalfOpen`) failure machine (`ConsecutiveBreaker`, `RatioBreaker`, `NewConsecutiveBreaker`, `NewRatioBreaker`).
6. `clock` — Deterministic mockable time abstraction (`Clock`, `RealClock`, `FakeClock`, `NewReal`, `NewFake`).
7. `compress` — SSE/WebSocket-safe RFC 9110 Brotli (`br`) & Gzip (`gzip`) HTTP compression, bounded request decompression, and precompressed `.br`/`.gz` SPA file server (`Middleware`, `Negotiate`, `PrecompressedFileServer`, `PrecompressedFS`, `WithSPAFallback`, `WithCSRFMetaToken`).
8. `configlayer` — Zero-dependency generic layered configuration resolver with merge policies, allowlists, and hard clamping (`MergePolicy`, `IntRule`, `BoolRule`, `StringRule`, `Layer`, `Resolution`, `ResolveInt`, `ResolveBool`, `ResolveString`).
9. `cryptoutil` — Multi-KID fail-closed AES-256-GCM AEAD field cipher + HKDF keyring (`Keyring`, `NewKeyring`, `DeriveKeyHKDF`, `FieldCipher`, `NewFieldCipher`), constant-time HMAC-SHA256 hex (`ConstantTimeEqual`, `SignHMACSHA256Hex`, `VerifyHMACSHA256Hex`), bcrypt hashing (cost 12), and CSPRNG password generation (`HashPassword`, `ComparePassword`, `IsCorrectPassword`, `GenerateTempPassword`).
10. `csvimport` — Zero-dependency memory-bounded CSV ingestion with UTF-8 BOM stripping, header normalization, column alias mapping, ragged-row safety, blank-row skipping, and 1-based CSV line tracking (`NormalizeHeader`, `ColumnSpec`, `Options`, `DefaultOptions`, `Row`, `Result`, `Parse`).
11. `db` — PostgreSQL `pgxpool` lifecycle management, `DBTX` / `TxBeginner` abstractions, and transactional helpers (`Connect`, `DBTX`, `TxBeginner`, `WithTx`, `WithQuerier`, `GetQuerier`, `WithMaxConns`).
12. `deltasync` — Zero-dependency generic bidirectional Last-Write-Wins (LWW) delta synchronization engine (`Record`, `MergeStats`, `MergeResult`, `MergeLWW`, `PruneTombstones`).
13. `env` — Zero-dependency typed environment variable parsers (`String`, `Int`, `Bool`, `Duration`, `MustString`, `MustInt`).
14. `etag` — RFC 9110 `ETag` / `If-None-Match` (`304 Not Modified`) and version-gated JSON middleware with volatile JSON key stripping and `X-Client-App-Version` auto-bust (`Middleware`, `Compute`, `Match`, `WriteVersionedJSON`, `WithAppVersion`, `WithIgnoreJSONKeys`).
15. `fieldcrypto` — Zero-dependency versioned AES-256-GCM field encryption with HKDF-SHA256 subkey separation, optional AAD binding, deterministic blind indexing (`VerifyBlindIndex`), and legacy-key fallback (`Keyring`, `NewKeyring`, `WithLegacyKey`, `WithInfo`, `WithVersionPrefix`, `Encrypt`, `Decrypt`, `EncryptWithAAD`, `DecryptWithAAD`, `BlindIndex`, `VerifyBlindIndex`, `IsEncrypted`).
16. `fsm` — Declarative in-memory finite state machine with O(1) state transitions (`Machine`, `NewMachine`, `Transition`, `CanTransition`, `ValidateTransition`).
17. `geoutil` — Zero-dependency WGS84 spherical distance, forward azimuth bearing, circular/polygonal geofencing, and travel ETA estimation (`EarthRadiusMeters`, `Point`, `HaversineMeters`, `BearingDegrees`, `CircularGeofence`, `GeofenceMatch`, `EvaluateCircular`, `PointInPolygon`, `EstimateETAMinutes`).
18. `ginmw` — Unified Gin middleware pipeline (`RequestID`, `Timeout`, `WithTimeoutExemptPaths`, `LimitBodyDefault`, `LimitBodyAuth`, `Compress`, `PrecompressedFileServer`, `ETag`, `WriteVersionedJSON`, `SecurityHeaders`, `SecurityHeadersWithOptions`, `LoopbackGuard`, `EdgeCache`, `EdgeCacheWithConfig`, `SSE`, `CORS`, `CORSWithConfig`, `Logger`, `WithMinStatus`, `WithSlowThreshold`, `Telemetry`, `REDMetrics`, `NewMetricsTracker`, `WithServiceName`, `MetricsEndpoint`, `GlobalRateLimit`, `AuthRateLimit`, `AuthMiddleware`, `RBAC`, `RequirePermission`, `RequireTenant`, `WithMembershipChecker`, `WithMembershipResolver`, `WithPrincipalExtractor`, `Idempotency`, `ErrorHandler`).
19. `health` — Parallel dependency health check and Kubernetes probe handler (`Service`, `New`, `WithChecker`, `LivenessHandler`, `ReadinessHandler`).
20. `hmacauth` — Zero-dependency canonical HMAC-SHA256 request signing, anti-replay `NonceStore`, and private/Tailscale CGNAT peer guard (`SignRequest`, `VerifySignature`, `NonceStore`, `NewNonceStore`, `IsPrivateOrTailscaleIP`, `Config`, `NewMiddleware`).
21. `httpclient` — Resilient composed HTTP client (`DefaultTransport`, `NewInstrumented`, `New`, `NewRoundTripper`, `WithRetry`, `WithCircuitBreaker`, `WithRateLimiter`, `WithPerAttemptTimeout`).
22. `httpmw` — Zero-Gin, zero-pgx, zero-OTel stdlib `net/http` middleware suite (`Chain`, `Use`, `Timeout`, `WithTimeoutExemptPaths`, `RequestID`, `LimitBodyDefault`, `Compress`, `PrecompressedFileServer`, `ETag`, `SecurityHeaders`, `LoopbackGuard`, `CORS`, `Recovery`, `Logger`, `REDMetrics`, `MetricsEndpoint`, `GlobalRateLimit`, `RequirePermission`, `RequireTenant`, `SSE`).
23. `httputil` — Standardized JSON response envelopes, hardened CORS (`CORS`, `HTTPSPreviewOriginPattern`, `MatchCORSOrigin`), safe URL validation (`ValidateSafeURL`, `IsSafeHTTPURL`, `IsSafeHTTPSURL`), and RFC 6266 filenames (`SanitizeFilename`, `FormatContentDisposition`).
24. `idempotency` — Two-phase atomic HTTP request deduplication (`Store`, `MemoryStore`, `PGStore`, `NewMemoryStore`, `NewPGStore`, `Middleware`).
25. `jwks` — Thread-safe cached ECDSA P-256 JWKS public key resolver (`Resolver`, `NewResolver`, `GetECPublicKey`).
26. `logger` — Request-context aware structured `slog` logging with sampling, sensitive field redaction, pluggable value scrubbers, and zero-OTel trace correlation (`Default`, `WithContext`, `FromContext`, `NewRedactingHandler`, `WithValueScrubber`, `NewTraceContextHandler`, `NewSamplingHandler`).
27. `loopbackguard` — Local-first loopback address validator, DNS-rebinding `Host` allowlist, `Sec-Fetch-Site` / `Origin` / `Referer` Same-Origin guard, and constant-time CSRF middleware (`ValidateLoopbackAddr`, `New`, `Guard.Middleware`, `GenerateCSRFToken`, `WithStrictReferer`, `WithFallbackCSRFHeaders`, `WithCSRFCookie`, `WithAutoNativeBypass`).
28. `maputil` — Generic type-safe map transformations (`Merge`, `Filter`).
29. `markdownutil` — Zero-dependency single-pass `O(n)` safe Markdown inline link sanitizer and extractor (`Link`, `LinkValidator`, `DefaultLinkValidator`, `SanitizeLinks`, `ExtractLinks`).
30. `metrics` — Framework-agnostic `Counter`, `Gauge`, and `Histogram` interfaces with atomic/noop implementations.
31. `pagination` — Clamped offset and cursor pagination parsers and response envelopes (`Parse`, `Offset`, `Response`, `ParseCursor`, `EncodeCursor`, `DecodeCursor`).
32. `piimask` — Rune-safe person name/identifier masking, salted SHA-256 client IP digests, OTP/secret scrubbing, configurable free-text PII scrubbing, and recursive map redaction (`MaskPersonName`, `MaskIdentifier`, `HashClientIP`, `ScrubOTPsAndSecrets`, `ScrubText`, `ScrubOption`, `ScrubMap`).
33. `ratelimit` — IP rate limiters (`TokenBucketLimiter`, `SlidingWindowLimiter`, `NewTokenBucket`, `NewSlidingWindow`, `NewPGRateLimiter`) with CIDR proxy parsing.
34. `rbac` — Multi-segment wildcard Role-Based Access Control evaluator (`Engine`, `NewEngine`, `Match`, `HasPermission`, `HasAnyPermission`, `HasAllPermissions`).
35. `rbaccontext` — Context-bound permission lookup helpers (`WithPermissions`, `Permissions`, `Can`, `CanAny`, `CanAll`).
36. `recovery` — Panic-to-JSON-500 middleware with structured logging and custom panic hooks (`Middleware`, `WithLogger`, `WithPanicHook`, `WithDisableDefaultLog`).
37. `requestid` — Correlation ID generator and context propagator (`Middleware`, `FromContext`, `GetRequestID`).
38. `retry` — Context-aware backoff and retry execution algorithms (`Do`, `DoWithResult`, `Constant`, `ExponentialJitter`).
39. `reverseproxy` — Minimal-footprint allowlisted HTTP reverse proxy with per-route circuit breakers, body limits, strict header allowlisting, and SSE flushing (`Route`, `Config`, `Proxy`, `New`).
40. `securityheaders` — OWASP defensive security headers middleware (`New`, `Default`, `WithDisableHSTS`, `WithCacheControl`, `WithCSPResolver`).
41. `shutdown` — Coordinated graceful OS signal teardown manager (`Manager`, `New`, `Register`, `Wait`).
42. `sliceutil` — Generic slice algorithms (`Reduce`, `GroupBy`, `Chunk`, `Unique`, `Flatten`, `First`).
43. `spacedrep` — Zero-dependency pure-math FSRS v4.5 spaced-repetition memory scheduling algorithm (`Rating`, `State`, `CardState`, `Config`, `DefaultConfig`, `Retrievability`, `Next`).
44. `sqlite` — Driver-agnostic embedded SQLite WAL helper (`Open`, `Wrap`, `WithImmediateTx`, `Migrate`, `Backup`, `Checkpoint`, `WithBusyTimeout`).
45. `sse` — First-class Server-Sent Events (`text/event-stream`) streaming, upstream relay, and sharded pub/sub `Hub` (`NewStream`, `Handler`, `RelayStream`, `WithRelayHeartbeat`, `Hub`, `NewHub`, `Subscribe`, `Publish`, `PublishJSON`, `WithSilent`, `Event`, `WithHeartbeat`, `WithRetry`).
46. `stringutil` — Sensitive info masking, truncation, blank-string helpers, CSPRNG string helpers, and validated prefixed IDs (`MaskEmail`, `MaskPhone`, `Truncate`, `FirstNonEmpty`, `NullIfBlank`, `RandomAlphanumeric`, `RandomSecureString`, `PrefixedID`, `PrefixedIDFromReader`).
47. `telemetry` — OpenTelemetry distributed tracing provider and span helpers (`InitProvider`, `NewTracerProvider`, `WithTracerProvider`, `TraceAndSpanID`, `StartSpan`).
48. `tenantguard` — Zero-dependency `net/http` cross-tenant IDOR membership guard enforcing fail-closed `400`/`403` tenant isolation (`RequireTenant`, `Config`, `Principal`, `MembershipChecker`, `MembershipResolver`, `MembershipResolverFunc`, `WithMembershipResolver`, `MembershipResolverFromContext`, `WithTenantID`, `TenantIDFromContext`).
49. `timeutil` — UTC normalization, strict ISO date parsing, DST-safe calendar day diffs, parametric fiscal-year bounds, RFC parsing, business days, and day boundaries (`NowIn`, `FormatIn`, `DateOnly`, `ParseISODate`, `CalendarDaysBetween`, `FiscalYearRange`, `AddBusinessDays`, `BusinessDays`, `StartOfDay`, `EndOfDay`).
50. `urlguard` — Zero-dependency SSRF-safe outbound URL validator, private/metadata IP classifier, DNS-rebinding-resistant dialer, and redirect guard (`Validate`, `Clean`, `IsBlockedIP`, `SafeDialContext`, `SafeCheckRedirect`, `Resolver`, `WithResolver`, `WithAllowHTTP`, `WithAllowPrivateIPs`, `WithMaxRedirects`).
51. `uuidutil` — Centralized RFC 4122 / RFC 9562 UUID v4 & v7 operations and validation (`New`, `NewString`, `NewV7`, `NewV7String`, `Parse`, `IsValid`, `Nil`).
52. `validation` — Declarative `validator/v10` error formatter (`FormatErrors`, `FieldError`).
53. `workerpool` — Bounded panic-safe concurrent worker pool (`Pool`, `New`, `Submit`, `SubmitContext`, `Stop`).

## Truth Gates & Verification (`./scripts/check_*.sh`)

- **`./scripts/check_secrets.sh`**: Scans git commit history and the working tree with TruffleHog (`--results=verified,unknown --fail`) to ensure zero leaked credentials or keys.
- **`./scripts/check_version.sh`**: Enforces `EXPECTED_PKG_COUNT=53`, `@v0.11.0` tag parity across docs, `Go 1.26.0` baseline, and AST verification of `CHANGELOG.md` symbols.
- **`./scripts/check_deprecation.sh`**: Enforces strict `N + 2` minor-release deprecation windows on any `// Deprecated:` annotations.
- **`./scripts/check_coverage.sh`**: Verifies **100.0% statement coverage** across all 53 packages and zero drift against `README.md`, `docs/VERSIONING.md`, and `.github/badges/coverage.json`.
- **`./scripts/check_leaf_imports.sh`**: Verifies that all **40 Depth-0 pure internal leaves** have 0 internal imports and all **47 minimal-footprint leaf packages** never pull heavy frameworks (`gin`, `pgx`, `opentelemetry`).
