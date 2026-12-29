# System Architecture & Technical Blueprint

This document defines the architectural topology, layering boundaries, middleware pipeline ordering, and systemic engineering contracts for `github.com/abeta-dev/go-libs`.

---

## 1. Core Architectural Philosophy

`go-libs` is engineered as a unified, zero-business-logic foundation monorepo for distributed backend microservices.

### The Strict Boundary Rule
> **Golden Rule**: If a package has *any* awareness of specific business domain concepts (such as customer entities, order schemas, or payment workflow logic), it **DOES NOT** belong in `go-libs`.

- **`go-libs` provides mechanisms**: How services authenticate, rate limit, recover from panics, trace requests, connect to databases, and enforce HTTP security.
- **Microservices provide policies**: What business logic, entity schemas, and user workflows exist.

### Key Engineering Tenets
1. **Ports & Adapters (Hexagonal Independence)**: Interfaces define behavioral contracts (`metrics.Counter`, `db.DBTX`, `idempotency.Store`). In-memory implementations operate out-of-the-box with zero external dependencies, while cloud drivers (Redis, AWS, Prometheus) adapt to these contracts in application space.
2. **Zero Unbounded Goroutines**: Naked `go func()` invocations are prohibited. High-throughput concurrency must execute through bounded worker pools (`workerpool.Pool`).
3. **Reflection-Free Lifecycle**: Startup and teardown operate without runtime reflection, ensuring fast binary startup and compile-time type safety.
4. **Defense-in-Depth Pipeline**: Inbound HTTP requests traverse mandatory security barriers (body size caps, IP rate limits, OWASP headers, dynamic RBAC) before hitting application route handlers.

---

## 2. Four-Tier Dependency Hierarchy

Circular dependencies between packages are strictly forbidden. Imports must strictly flow downward.

```
Layer 4: Transport Adapters
         ├── ginmw (Gin-specific middleware pipeline & token utilities)
         ├── httpmw (Zero-Gin, zero-pgx, zero-OTel stdlib net/http middleware suite)
         └── examples/microservice (reference microservice composition)
              │
              ▼
Layer 3: Cross-Cutting Middleware & HTTP Utilities
         ├── idempotency, idempotency/pgstore (decoupled PostgreSQL adapter), pagination, rbac, rbaccontext
         ├── health, recovery, securityheaders, ratelimit, requestid, httputil
         ├── cacheepoch (`X-Cache-Epoch: g:<n>:u:<n>` invalidation protocol, bounded LRU singleflight service & fail-open middleware)
         ├── compress (Brotli/Gzip + PrecompressedFileServer), etag, loopbackguard, reverseproxy, sse, tenantguard, urlguard
         ├── hmacauth (canonical HMAC-SHA256 signing, anti-replay, private/Tailscale peer guard)
         ├── forwardauth (__Host- HMAC-SHA256 SSO cookie issuer/verifier & reverse-proxy forward_auth middleware)
         ├── httpclient (resilient client composing rate limit, circuit breaker, retry)
         └── db (PostgreSQL pgxpool), sqlite (embedded WAL helper), validation, telemetry
              │
              ▼
Layer 2: Core Infrastructure Primitives
         ├── batcher (generic bounded async event batcher with O(1) ring buffer)
         ├── budgetguard (zero-dep UTC daily spend circuit breaker in exact int64 micro-units)
         ├── cache (generic singleflight stampede protection, SWR & eviction policies)
         ├── circuitbreaker (outbound 3-state failure machine)
         ├── retry (context-aware backoff algorithms)
         ├── tokenmgr (generic per-key CAS anti-stampede proactive token refresh manager)
         ├── workerpool (bounded concurrency execution)
         └── shutdown (graceful teardown manager)
              │
              ▼
Layer 1: Low-Level Foundation & Primitives (Zero internal/external dependencies)
         ├── clock (Clock, RealClock, FakeClock mockable time abstraction)
         ├── metrics (Counter, Gauge, Histogram interfaces & noop fallbacks)
         ├── apperror (canonical application error codes)
         ├── admintoken, buildinfo, configlayer, csvimport, deltasync, featureflag, fieldcrypto, fileguard, geoutil, idgen, impersonation, markdownutil, oauthstate, obsring, phoneutil, piimask, revocation, runtimesettings, sliceutil, spacedrep, maputil, stringutil, timeutil, cryptoutil, uuidutil
         ├── env (typed OS environment parsing & zero-dep .env loader)
         └── logger (contextual slog wrapper with sampling and redaction)
```

### Layer Rules
1. **Layer 1** packages must not import any packages from Layer 2, 3, or 4.
2. **Layer 2** packages may only import Layer 1 packages.
3. **Layer 3** packages may import Layer 1 and Layer 2 packages.
4. **Layer 4** packages (`ginmw`) may compose Layer 1, 2, and 3 packages.
5. **Zero Domain Imports**: No package may import domain code from calling services.

---

## 3. Middleware Execution Topology (Pipeline Order)

When assembling an HTTP router, middleware registration order is critical for security, resource bounding, and observability:

```
requestid ➔ bodylimit ➔ cors ➔ recovery ➔ logger ➔ telemetry ➔ ratelimit ➔ auth ➔ rbac ➔ idempotency
```

### Stage Responsibilities
1. **`requestid` (`ginmw.RequestID()` / `requestid.Middleware()` )**:
   Injects or extracts `X-Request-ID`. Guaranteed to exist for all downstream logs and spans.
2. **`bodylimit` (`ginmw.LimitBodyDefault()` / `bodylimit.New()` )**:
   Wraps `http.MaxBytesReader` to terminate oversized requests (2MB default, 4KB auth) before buffering.
3. **`cors` (`ginmw.CORS(...)` )**:
   Handles HTTP `OPTIONS` preflight immediately without expending database or auth cycles.
4. **`recovery` (`recovery.Middleware(...)` )**:
   Catches panics, logs formatted stack traces via `logger`, and returns safe JSON 500 envelopes.
5. **`logger` (`ginmw.Logger()` )**:
   Records inbound request start, completion latency, status codes, and context attributes.
6. **`telemetry` (`ginmw.Telemetry(...)` )**:
   Initiates root OpenTelemetry span and propagates W3C trace contexts.
7. **`ratelimit` (`ginmw.GlobalRateLimit()` / `ginmw.AuthRateLimit()` )**:
   Evaluates IP-based TokenBucket or SlidingWindow thresholds to drop volumetric bursts.
8. **`auth` (`ginmw.AuthMiddleware()` )**:
   Validates Bearer JWTs and binds authenticated `*Claims` to the request context.
9. **`rbac` (`ginmw.RBAC(provider)` )**:
   Fetches dynamic live permissions and binds them for handler-level `rbaccontext.Can` checks.
10. **`idempotency` (`ginmw.Idempotency(store)` )**:
    Enforces atomic two-phase request locking on mutating endpoints to eliminate duplicate side effects.

---

## 4. Master Module Directory (70 Packages)

| Package | Layer | Primary Responsibility | Key Types / Constructors |
|---|:---:|---|---|
| `admintoken` | 1 | Stateless HMAC-SHA256 admin/impersonation bearer codec with key rotation, `nbf`/`exp`/`iat` bounds, issuer/audience binding, `b64:` env hash decoding & cost-matched constant-time bcrypt/SHA-256 verification | `Codec`, `NewCodec`, `Claims`, `MaxAllowedClockSkew`, `WithPreviousSecrets`, `WithClock`, `WithMaxClockSkew`, `WithIssuer`, `WithAudience`, `WithPrefix`, `WithDomain`, `WithDefaultTTL`, `EncodeEnvHash`, `DecodeEnvHash`, `VerifyPassword`, `VerifyBcrypt`, `VerifyCredentialBcrypt`, `VerifySHA256Hex` |
| `apperror` | 1 | Canonical error codes and structured error wrapping | `Error`, `Code`, `New`, `Wrap` |
| `async` | 2 | Panic-safe goroutines and bounded concurrency orchestration | `Go`, `GoCtx`, `Parallel`, `ParallelLimit` |
| `batcher` | 2 | Zero-dependency generic bounded async event batcher with O(1) ring buffer, overflow strategies & graceful drain | `Batcher`, `New`, `FlushFunc`, `OverflowPolicy`, `DropOldest`, `DropNewest`, `Block`, `Enqueue`, `Flush`, `Close` |
| `bodylimit` | 3 | HTTP request body size bounding | `New`, `MB`, `KB` |
| `budgetguard` | 2 | Zero-dependency concurrency-safe UTC daily spend circuit breaker in exact `int64` micro-units | `MicrosPerUnit`, `ErrBudgetExceeded`, `ErrInvalidAmount`, `Option`, `WithClock`, `Snapshot`, `Guard`, `New`, `USDToMicros`, `Allow`, `TrySpend`, `ReserveUSD`, `Refund` |
| `buildinfo` | 1 | Zero-dependency process build & VCS metadata extraction with linker-flag override merging, HTTP-safe response header formatting, and health map adapters | `Info`, `Current`, `Merge`, `ShortCommit`, `AppVersion`, `HeaderValue`, `Map`, `AnyMap` |
| `cache` | 2 | Typed cache with singleflight, bounded stale-while-revalidate (`GetOrFetchSWR`), prefix/tag invalidation, and `FetchStatus` | `TypedCache`, `NewTypedCache`, `GetOrFetchWithStatus`, `GetOrFetchSWR`, `FetchStatusStale`, `WithMaxSWRConcurrency`, `WithSWRRefreshTimeout`, `DeletePrefix`, `SetWithTags`, `InvalidateTag` |
| `cacheepoch` | 3 | Zero-dependency global & per-user `X-Cache-Epoch: g:<n>:u:<n>` (and global-only `g:<n>`) HTTP cache-invalidation protocol, bounded LRU singleflight TTL service & fail-open `net/http` middleware | `DefaultHeaderName`, `Epochs`, `FormatHeader`, `FormatGlobalHeader`, `ParseHeader`, `Store`, `MemoryStore`, `NewMemoryStore`, `Service`, `NewService`, `Middleware`, `WithHeaderName`, `WithUserIDFunc`, `WithExposeHeader`, `WithGlobalOnly`, `WithOmitZeroUser` |
| `circuitbreaker` | 2 | 3-state failure machine for outbound dependencies | `ConsecutiveBreaker`, `RatioBreaker`, `NewConsecutiveBreaker` |
| `clock` | 1 | Mockable time abstraction with RealClock and advanceable FakeClock | `Clock`, `RealClock`, `FakeClock`, `NewReal`, `NewFake` |
| `compress` | 3 | RFC 9110 Brotli (`br`) & Gzip (`gzip`) SSE/WebSocket-safe compression (`WithSkipFunc`) + precompressed static/SPA server | `New`, `WithSkipFunc`, `Middleware`, `Negotiate`, `PrecompressedFileServer`, `PrecompressedFS`, `Config` |
| `configlayer` | 1 | Generic typed layered configuration resolver with merge policies (`PolicyPositiveCap`), 64-bit integer rules & hard clamping | `MergePolicy`, `PolicyPositiveCap`, `IntRule`, `Int64Rule`, `BoolRule`, `StringRule`, `Layer`, `Resolution`, `ResolveInt`, `ResolveInt64`, `ResolveBool`, `ResolveString` |
| `cryptoutil` | 1 | Multi-KID AES-256-GCM AEAD field cipher + HKDF keyring, constant-time HMAC-SHA256 hex/Base64, signed JSON tokens, bcrypt (cost 12), CSPRNG | `Keyring`, `NewKeyring`, `DeriveKeyHKDF`, `FieldCipher`, `NewFieldCipher`, `ConstantTimeEqual`, `SignHMACSHA256Hex`, `VerifyHMACSHA256Hex`, `SignHMACSHA256Base64`, `VerifyHMACSHA256Base64`, `SignedTokenCodec`, `NewSignedTokenCodec`, `HashPassword`, `GenerateTempPassword` |
| `csvimport` | 1 | Memory-bounded CSV ingestion with UTF-8 BOM handling, header normalization, alias mapping, lazy quotes, partial-row truncation & 1-based line tracking | `NormalizeHeader`, `ColumnSpec`, `Options`, `Option`, `DefaultOptions`, `Row`, `Result`, `Parse`, `ParseWithOptions`, `WithLazyQuotes`, `WithTruncateOnRowLimit` |
| `db` | 3 | PostgreSQL pgxpool lifecycle, DBTX querier abstraction, and transactional helpers | `Connect`, `DBTX`, `WithTx`, `WithQuerier`, `GetQuerier`, `WithMaxConns` |
| `deltasync` | 1 | Generic bidirectional LWW delta synchronization engine with tombstone-safe conflict resolution | `Record`, `MergeStats`, `MergeResult`, `MergeLWW`, `PruneTombstones` |
| `env` | 1 | Zero-dependency typed environment variable retrieval and `.env` loader | `String`, `Int`, `Float64`, `Bool`, `Duration`, `Slice`, `MustString`, `MustInt`, `LoadDotEnv`, `LoadDotEnvOverload`, `ParseDotEnv` |
| `etag` | 3 | RFC 9110 ETag / `If-None-Match` (`304`) & version-gated JSON middleware | `Middleware`, `Compute`, `Match`, `WriteVersionedJSON`, `WithAppVersion`, `WithIgnoreJSONKeys` |
| `featureflag` | 1 | Zero-dependency deterministic feature-flag registry with TTL cache, per-tenant overrides & SHA-256 rollout bucketing | `Source`, `Flag`, `Override`, `Decision`, `Store`, `MemoryStore`, `NewMemoryStore`, `Registry`, `NewRegistry`, `WithTTL`, `WithNow`, `Bucket` |
| `fieldcrypto` | 1 | Versioned AES-256-GCM field encryption with HKDF-SHA256 subkey derivation, wire-compat encoding/KDF/normalizer/independent empty-passthrough options, blind indexing & legacy fallback | `Keyring`, `NewKeyring`, `WithLegacyKey`, `WithInfo`, `WithEncInfo`, `WithMACInfo`, `WithMACKey`, `WithBlindIndexDerivator`, `WithBlindIndexNormalizer`, `WithEncoding`, `WithEmptyPassthrough`, `WithBlindIndexEmptyPassthrough`, `WithVersionPrefix`, `Encrypt`, `Decrypt`, `BlindIndex`, `VerifyBlindIndex` |
| `fileguard` | 1 | Zero-dependency deep upload content verifier and lossless JPEG/PNG EXIF & metadata stripper (magic bytes, opt-in header-only image polyglot & prefix-only text/CSV screening, opt-in legacy OLE2 & single-byte CSV, `text/csv` compat, opt-in strict HTTP(S) OOXML hyperlinks, SVG/HTML/XML masquerade blocking, per-entry & cumulative ZIP/OOXML zip-bomb/ZipSlip & macro rejection, PDF active-content screening including fail-closed inflation of `/ObjStm` object streams, lossless JPEG/PNG container metadata stripping) | `Verify`, `New`, `Verifier`, `Result`, `StripImageMetadata`, `WithMaxZipEntries`, `WithMaxUncompressedBytes`, `WithMaxZipEntryBytes`, `WithImagePolyglotScanBytes`, `WithTextMarkupPrefixBytes`, `WithMaxCompressionRatio`, `WithAllowExternalOOXMLHyperlinks`, `WithAllowLegacySingleByteCSV`, `WithAllowLegacyOLE2`, `WithAllowPDFActiveContent`, `ErrUnsafeContent`, `ErrZipBomb`, `ErrMacroDetected`, `ErrPathTraversal`, `ErrMalformedImage` |
| `forwardauth` | 3 | Zero-dependency `__Host-` HMAC-SHA256 SSO cookie issuer/verifier & reverse-proxy `forward_auth` handler with fail-closed revocation, trusted-proxy & host validation, `nosniff`/`no-store`, spoofed header stripping, CR/LF/BiDi rejection & safe return-URL sanitization | `Handler`, `NewHandler`, `Config`, `CookieConfig`, `DefaultCookieConfig`, `HeaderConfig`, `DefaultHeaderConfig`, `Session`, `RevocationChecker`, `SanitizeReturnURI`, `MaxAllowedClockSkew`, `SetCookie`, `ClearCookie`, `ServeHTTP` |
| `fsm` | 2 | Declarative in-memory finite state machine with O(1) state transitions | `Machine`, `NewMachine`, `Transition`, `CanTransition`, `ValidateTransition` |
| `geoutil` | 1 | WGS84 spherical Haversine distance, forward azimuth bearing, circular/polygonal geofencing & travel ETA estimation | `EarthRadiusMeters`, `Point`, `HaversineMeters`, `BearingDegrees`, `CircularGeofence`, `GeofenceMatch`, `EvaluateCircular`, `PointInPolygon`, `EstimateETAMinutes` |
| `ginmw` | 4 | Complete Gin-native middleware pipeline and token utilities | `RequestID`, `Timeout`, `CORSWithConfig`, `Telemetry`, `AuthMiddleware`, `RBAC`, `RequireTenant`, `RequireFeature`, `ImpersonationGuard`, `REDMetrics`, `NewMetricsTracker`, `WithRuntimeMetrics`, `MetricsSnapshot`, `ETag`, `EdgeCache`, `LoopbackGuard`, `SSE` |
| `health` | 3 | Kubernetes-compliant liveness and readiness probes with build metadata, error redaction, zero-body `HEAD`, and lock-free `runtime/metrics` | `Handler`, `New`, `WithChecker`, `BuildInfo`, `WithBuildInfo`, `WithMetadata`, `WithTimeout`, `WithRedactErrors` |
| `hmacauth` | 3 | Canonical HMAC-SHA256 request signing (host, injective count-prefixed headers, query), anti-replay `NonceStore`, and private/Tailscale peer guard | `SignHTTPRequest`, `SignCanonicalRequest`, `VerifyCanonicalRequest`, `CanonicalRequest`, `CanonicalHost`, `ErrInvalidSignedHeader`, `SignRequest`, `VerifySignature`, `NonceStore`, `NewNonceStore`, `IsPrivateOrTailscaleIP`, `NewMiddleware` |
| `httpclient` | 3 | Resilient composed HTTP client pipeline with tuned transport, batch throttle abort guard, circuit breaker, rate limit, idempotent retries, `429`/`Retry-After`, and `WithOnAttempt` | `DefaultTransport`, `NewInstrumented`, `New`, `NewRoundTripper`, `WithRetry`, `WithIdempotentRetryOnly`, `WithOnAttempt`, `AttemptInfo`, `BatchThrottleGuard`, `NewBatchThrottleGuard`, `WithBatchThrottleGuard`, `ErrBatchThrottled`, `WithCircuitBreaker` |
| `httpmw` | 4 | Zero-Gin, zero-pgx, zero-OTel stdlib `net/http` middleware suite with full `ginmw` parity; `MemoryIdempotencyStore` adapts `idempotency.MemoryStore` (30s lock / 24h response TTLs, live locks never evicted) | `Chain`, `Use`, `Timeout`, `Logger`, `Recovery`, `REDMetrics`, `NewMetricsTracker`, `MetricsEndpoint`, `RequireTenant`, `RequireFeature`, `ImpersonationGuard`, `LoopbackOnly`, `EdgeCache`, `Idempotency`, `NewMemoryIdempotencyStore`, `WithMemoryIdempotencyLockTTL`, `WithMemoryIdempotencyResponseTTL`, `ErrorWriter`, `ETag`, `SSE` |
| `httputil` | 3 | Standard JSON response envelopes, bounded JSON request decoders (`DecodeJSON`, `DecodeOptionalJSON`), hardened real-preflight CORS (`MaxAge`, `MergeVaryHeaders`), safe URL validation, and RFC 6266 filenames | `OK`, `Created`, `ErrorFromDomain`, `DecodeJSON`, `DecodeOptionalJSON`, `DecodeJSONOptions`, `CORS`, `NewCORSApplier`, `MergeVaryHeaders`, `HTTPSPreviewOriginPattern`, `ValidateSafeURL`, `SanitizeFilename`, `FormatContentDisposition` |
| `idempotency` | 3 | Two-phase atomic request locking, tenant-scoped replay (`WithKeyScope`), and bounded response buffering (`WithMaxResponseBytes`) | `Store`, `MemoryStore`, `NewMemoryStore`, `WithClock`, `Middleware`, `WithKeyScope`, `WithMaxResponseBytes` |
| `idempotency/pgstore` | 3 | Decoupled PostgreSQL `pgx/v5` adapter implementing `idempotency.Store` | `New`, `Store`, `DBTX`, `Option`, `WithLockTTL`, `WithResponseTTL`, `WithTableName`, `WithNowFunc`, `SchemaDDL` |
| `idgen` | 1 | Zero-dependency cryptographically random prefixed public ID generator with Base62/Base32/Base64URL/Hex strategies | `New`, `MustNew`, `Validate`, `Split`, `Generator`, `NewGenerator`, `Alphabet`, `WithEntropyBytes`, `WithSeparator`, `WithReader` |
| `impersonation` | 1 | Zero-dependency RFC 8693 impersonation safety guard with fail-closed path normalization, `BlockedMethodPathMatcher`, prefix-scoped `AllowedReadOnlyPostPaths` & read-only default evaluation | `Mode`, `ModeReadOnly`, `ModeFull`, `Session`, `Policy`, `Decision`, `WithSession`, `SessionFromContext`, `DefaultPolicy`, `EffectiveMode`, `NormalizePath`, `EvaluateRequest` |
| `jwks` | 3 | Thread-safe cached JWKS public key resolver for ECDSA P-256 (ES256) and RSA (RS256, `MinRSAKeyBits` 2048) keys, https-only URLs (loopback or `WithAllowInsecureHTTP` excepted) and a bounded stale-key fallback (`DefaultMaxStaleAge`) | `Resolver`, `NewResolver`, `GetECPublicKey`, `GetRSAPublicKey`, `GetPublicKey`, `MinRSAKeyBits`, `WithAllowInsecureHTTP`, `WithMaxStaleAge` |
| `logger` | 1 | Context-aware structured JSON logging via `log/slog` with value scrubbing and zero-OTel trace correlation | `Default`, `WithContext`, `FromContext`, `WithValueScrubber`, `NewTraceContextHandler` |
| `loopbackguard` | 3 | Local-first loopback guard (`IsLoopbackRemoteAddr`), DNS-rebinding Host allowlist, Same-Origin/Referer, normalized segment-boundary exempt paths & CSRF verification | `ValidateLoopbackAddr`, `IsLoopbackRemoteAddr`, `Guard`, `New`, `GenerateCSRFToken`, `WithExemptPaths`, `WithStrictReferer`, `WithAutoNativeBypass` |
| `maputil` | 1 | Generic type-safe map transformations | `Merge`, `Filter` |
| `markdownutil` | 1 | Single-pass `O(n)` safe Markdown inline link sanitizer & extractor | `Link`, `LinkValidator`, `DefaultLinkValidator`, `SanitizeLinks`, `ExtractLinks` |
| `metrics` | 1 | Framework-agnostic instrumentation interfaces | `Counter`, `Gauge`, `Histogram` |
| `oauthstate` | 1 | Zero-dependency OAuth 2.0 CSRF state, RFC 7636 PKCE, AES-256-GCM AAD sealed tokens, single-use `StateStore`/`SealedStore`, secret-safe `RedactError`, same-origin SPA callback redirects & permanent-error classifier | `PKCEPair`, `GeneratePKCE`, `VerifyPKCE`, `GenerateState`, `Sealer`, `NewSealer`, `StateStore`, `HashState`, `MemoryStateStore`, `NewMemoryStateStore`, `SealedStore`, `NewSealedStore`, `RedactError`, `BuildSafeCallbackRedirect`, `ClassifyOAuthError`, `IsPermanentOAuthError` |
| `obsring` | 1 | Zero-dependency bounded generic diagnostics ring buffer, cardinality-capped per-route RED latency percentile snapshotter (`HTTPMiddleware`, lock-free `runtime/metrics`) & defensive-cloning log/span hub | `Ring`, `NewRing`, `RouteStats`, `RuntimeStats`, `DiagnosticsSnapshot`, `Recorder`, `NewRecorder`, `WithMaxRoutes`, `WithRouteWindowSize`, `WithMaxEvents`, `WithClock`, `LogEntry`, `SpanEntry`, `Hub`, `NewHub`, `HubSnapshot` |
| `pagination` | 3 | Clamped offset and composite `(time.Time, ID)` cursor pagination and SQL calculations | `Parse`, `Offset`, `Response`, `ParseCursor`, `EncodeCursor`, `DecodeCursor`, `TimeIDCursor`, `EncodeTimeIDCursor`, `DecodeTimeIDCursor`, `ErrInvalidCursor` |
| `phoneutil` | 1 | Zero-dependency ITU-T E.164 international phone normalization, strict validation, gateway `+` stripping, longest-prefix country calling code splitting & DPDP/GDPR-safe masking | `MinDigits`, `MaxDigits`, `MinCountryCodeDigits`, `MaxCountryCodeDigits`, `DefaultVisibleSuffix`, `ErrEmptyPhone`, `ErrInvalidPhone`, `ErrInvalidCountryCode`, `NormalizeE164`, `IsValidE164`, `StripPlus`, `Mask`, `MaskPreserveLast`, `SplitCountryCode` |
| `piimask` | 1 | Rune-safe person name/identifier masking, salted SHA-256 IP digests, OTP/secret scrubbing, configurable free-text & contact-link PII scrubbing with per-category placeholders, and recursive map redaction | `MaskPersonName`, `MaskIdentifier`, `HashClientIP`, `ScrubOTPsAndSecrets`, `ScrubText`, `ScrubTextWithOptions`, `ScrubCategory`, `WithPlaceholder`, `WithCategoryPlaceholder`, `WithRedactContactLinks`, `ScrubOption`, `ScrubMap` |
| `ratelimit` | 3 | In-memory IP/keyed rate limiting (TokenBucket, SlidingWindow) with bounded `WithMaxKeys` (`MaxKeysSetter`), atomic `AllowRemaining`, dynamic `Retry-After`, and fail-closed `RealIPStrict` / `RealIPWithOptions` / `WithTrustedPlatformHeader` / `WithServerlessPlatformHeader` | `NewTokenBucket`, `NewSlidingWindow`, `NewWithLimiterOptions`, `MaxKeysSetter`, `RealIPStrict`, `StrictRealIPOptions`, `RealIPWithOptions`, `WithTrustedPlatformHeader`, `WithServerlessPlatformHeader`, `WithMaxKeys`, `WithKeyFunc`, `WithOnLimitHandler` |
| `rbac` | 3 | Multi-segment wildcard permission evaluator | `Match`, `HasPermission` |
| `rbaccontext` | 3 | Context-bound permission attachment and verification | `WithPermissions`, `Can`, `CanAll` |
| `recovery` | 3 | Panic recovery middleware (`http.ErrAbortHandler` compliant, `headerWritten` guarded) with structured logging, custom panic hooks, and `WithErrorWriter` | `Middleware`, `WithLogger`, `WithPanicHook`, `WithErrorWriter`, `WithDisableDefaultLog` |
| `requestid` | 3 | Correlation ID extraction and context propagation | `Middleware`, `FromContext` |
| `retry` | 2 | Context-aware retry execution with backoff algorithms | `Do`, `DoWithResult`, `Constant`, `ExponentialJitter` |
| `reverseproxy` | 3 | Minimal-footprint allowlisted HTTP reverse proxy with per-route circuit breakers (`CircuitStates`, `RouteCircuitState`), body limits, validated `DefaultHeaders`/`StaticHeaders` (`ErrInvalidHeader`), request-aware error hooks (`OnErrorWithRequest`), and SSE flushing | `Route`, `Config`, `Proxy`, `New`, `CircuitStates`, `RouteCircuitState`, `ErrInvalidHeader` |
| `revocation` | 1 | Zero-dependency fail-closed positive+negative LRU cached JTI and subject revocation checker | `Backend`, `SubjectRevocationStore`, `MemoryBackend`, `NewMemoryBackend`, `Checker`, `NewChecker`, `IsTokenRevoked`, `IsSubjectRevokedBefore`, `RevokeToken`, `RevokeSubject` |
| `runtimesettings` | 1 | Zero-dependency TTL-cached singleflight runtime settings store with fail-safe fallback, clamped typed accessors, schema-typed writable `Registry` & admin HTTP handler | `Source`, `MapSource`, `FuncSource`, `WritableSource`, `WritableMapSource`, `Store`, `New`, `WithTTL`, `WithClock`, `Refresh`, `Int`, `Float64`, `Duration`, `Bool`, `String`, `Kind`, `Definition`, `Entry`, `Registry`, `NewRegistry`, `NewHTTPHandler` |
| `securityheaders` | 3 | OWASP defensive security headers middleware (`WithDisableHSTS`, `WithHSTSOnlyOverHTTPS`, `WithFrameOptionsResolver`, `WithDisableFrameOptions`, `WithCOOP`, `WithDisableXSSProtection`, `WithCacheControl`, `WithCSPResolver`) | `New`, `Default`, `WithDisableHSTS`, `WithHSTSOnlyOverHTTPS`, `WithFrameOptionsResolver`, `WithDisableFrameOptions`, `WithCOOP`, `WithDisableXSSProtection`, `WithCacheControl`, `WithCSPResolver` |
| `shutdown` | 2 | Coordinated graceful OS signal teardown manager | `Manager`, `New`, `Register`, `Wait` |
| `sliceutil` | 1 | Generic slice algorithms | `Reduce`, `GroupBy`, `Chunk`, `Unique`, `Flatten`, `First` |
| `spacedrep` | 1 | Pure mathematical FSRS v4.5 spaced-repetition memory scheduling algorithm | `Rating`, `State`, `CardState`, `Config`, `DefaultConfig`, `Retrievability`, `Next` |
| `sqlite` | 3 | Driver-agnostic embedded SQLite WAL helper (`BEGIN IMMEDIATE`, `user_version`, `VACUUM INTO`) | `Open`, `Wrap`, `DB`, `WithImmediateTx`, `Migrate`, `Backup`, `Checkpoint` |
| `sse` | 3 | First-class Server-Sent Events (`text/event-stream`) streaming, upstream relay & sharded pub/sub `Hub` | `Stream`, `Event`, `NewStream`, `Handler`, `RelayStream`, `Hub`, `NewHub`, `WithMaxSilentPerKey`, `WithEvictOldest`, `WithMaxForKey`, `WithSilentMaxForKey`, `WithSlowConsumerPolicy`, `PublishToKeys`, `PublishAll`, `WithMonotonicEventIDs`, `WithEventIDPrefix`, `WithHeartbeat`, `WithRelayHeartbeat` |
| `stringutil` | 1 | Sensitive data masking, truncation, secure random generators, prefixed IDs & blank-string helpers | `MaskEmail`, `MaskPhone`, `Truncate`, `FirstNonEmpty`, `NullIfBlank`, `RandomAlphanumeric`, `RandomSecureString`, `PrefixedID` |
| `telemetry` | 3 | OpenTelemetry provider initialization, span helpers, and W3C trace/span extraction | `InitProvider`, `NewTracerProvider`, `WithTracerProvider`, `TraceAndSpanID`, `StartSpan` |
| `tenantguard` | 3 | Zero-dependency `net/http` cross-tenant IDOR membership guard with `MembershipResolver` & fail-closed `400`/`403` | `RequireTenant`, `Config`, `Principal`, `MembershipChecker`, `MembershipResolver`, `MembershipResolverFunc`, `WithMembershipResolver`, `WithTenantID`, `TenantIDFromContext` |
| `timeutil` | 1 | UTC normalization, strict ISO dates, DST-safe calendar day diffs, parametric fiscal-year bounds, and business day calculations | `NowIn`, `FormatIn`, `DateOnly`, `ParseISODate`, `CalendarDaysBetween`, `FiscalYearRange`, `AddBusinessDays`, `StartOfDay`, `EndOfDay` |
| `tokenmgr` | 2 | Zero-dependency generic per-key anti-stampede CAS proactive token refresh manager with cold-boot seeding, atomic forced rotation & LRU bounds | `Manager`, `New`, `Token`, `RefreshFunc`, `WithRefreshBefore`, `WithMaxKeys`, `WithClock`, `Get`, `Seed`, `ForceRefresh`, `Invalidate`, `InvalidateIf` |
| `urlguard` | 3 | SSRF-safe outbound URL validator, single-label host defense, private/metadata IP classifier, cross-origin credential-stripping `SafeCheckRedirect`, `SafeDialFunc` & `ResolveAndValidateIPs` | `Validate`, `Clean`, `IsBlockedIP`, `SafeDialContext`, `SafeDialFunc`, `ResolveAndValidateIPs`, `SafeCheckRedirect`, `WithAllowSingleLabelHost`, `WithStripSensitiveHeadersOnRedirect`, `WithResolver` |
| `uuidutil` | 1 | Centralized RFC 4122 / RFC 9562 UUID v4 & v7 operations and validation | `New`, `NewString`, `NewV7`, `NewV7String`, `Parse`, `IsValid`, `Nil` |
| `validation` | 3 | Format `validator/v10` errors into clean client JSON | `FormatErrors`, `FieldError` |
| `workerpool` | 2 | Bounded, panic-safe background worker pool | `Pool`, `New`, `Submit`, `SubmitContext` |

---

## 5. Core Architectural Contracts

### Server-Driven Security
Client tokens (JWTs) carry identity claims (`UserID`, `Role`), but permissions are dynamically resolved from the database on every request via `ginmw.RBAC(PermissionProvider)`. This guarantees instant revocation upon role changes without waiting for token expiry.

### Resilient Outbound Calls
Outbound network interactions should be wrapped with `circuitbreaker.ConsecutiveBreaker` and `retry.Do` using `retry.ExponentialJitter`. The circuit trips after repeated failures, immediately failing fast and preserving system thread pools.

### Database Connection Management
Persistence operations must utilize thread-pooled instances via `db.Connect` (backed by `pgxpool`). Standard library `database/sql` globals are prohibited to prevent connection leakage. Repositories should accept `db.DBTX` to operate transparently across standalone connections and transactions.

### Graceful Teardown
Microservice `main.go` processes must trap OS signals (`SIGINT`, `SIGTERM`) through `shutdown.New(timeout)`, executing cleanups in ordered phases within a bounded timeout budget: HTTP server shutdown in `shutdown.PhaseIngress`, workerpool draining in `shutdown.PhaseDefault` (`Register`), and database pool / cache closing in `shutdown.PhaseResources`. Hooks in the same phase run concurrently.

---

## 6. Reference Microservice Composition Blueprint

Below is an end-to-end blueprint demonstrating how `go-libs` components assemble in a production service:

```go
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/abeta-dev/go-libs/cache"
	"github.com/abeta-dev/go-libs/circuitbreaker"
	"github.com/abeta-dev/go-libs/db"
	"github.com/abeta-dev/go-libs/env"
	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/health"
	"github.com/abeta-dev/go-libs/httputil"
	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/abeta-dev/go-libs/logger"
	"github.com/abeta-dev/go-libs/recovery"
	"github.com/abeta-dev/go-libs/shutdown"
	"github.com/abeta-dev/go-libs/telemetry"
	"github.com/abeta-dev/go-libs/workerpool"
)

func main() {
	log := logger.Default()
	port := env.String("PORT", "8080")

	// 1. Telemetry Provider (Instance-scoped or Global)
	tp, tpCleanup, _ := telemetry.NewTracerProvider("order-service")
	_ = tp
	defer tpCleanup(context.Background())

	// 2. Database Connection Pool
	ctx := context.Background()
	pool, err := db.Connect(ctx, env.String("DATABASE_URL", "postgres://localhost:5432/orders"), db.WithMaxConns(25))
	if err != nil {
		log.Error("database connection failed", slog.Any("error", err))
		os.Exit(1)
	}

	// 3. Resiliency Components
	memCache := cache.NewTypedCache[string](
		cache.WithCapacity[string](5000),
		cache.WithEvictionPolicy[string](cache.EvictionLRU),
	)
	idemStore := idempotency.NewMemoryStore()
	breaker := circuitbreaker.NewConsecutiveBreaker(5, 30*time.Second)
	poolWorker := workerpool.New(8, 200)

	// 4. HTTP Router Setup
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()

	// Pipeline adhering to execution topology
	r.Use(ginmw.RequestID())
	r.Use(ginmw.LimitBodyDefault())
	r.Use(ginmw.CORS([]string{"*"}))
	r.Use(ginmw.Recovery(log))
	r.Use(ginmw.Logger())
	r.Use(ginmw.Telemetry("order-service"))
	r.Use(ginmw.GlobalRateLimit())

	// Health Probes
	h := health.New(health.WithChecker("db", func(c context.Context) error { return pool.Ping(c) }))
	r.GET("/healthz", gin.WrapF(health.LivenessHandler))
	r.GET("/readyz", gin.WrapF(h.Handler))

	// Mutating route protected by idempotency
	api := r.Group("/api/v1")
	api.Use(ginmw.Idempotency(idemStore))
	api.POST("/orders", func(c *gin.Context) {
		err := breaker.Execute(c.Request.Context(), func() error {
			// External payment gateway call
			return nil
		})
		if err != nil {
			httputil.Error(c.Writer, "Payment gateway unavailable", http.StatusBadGateway)
			return
		}
		_ = poolWorker.Submit(func() {
			// Asynchronous fulfillment processing
		})
		httputil.Created(c.Writer, map[string]string{"status": "created"})
	})

	// 5. Server Lifecycle and Teardown
	srv := &http.Server{Addr: ":" + port, Handler: r}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("server fatal error", slog.Any("error", err))
		}
	}()

	mgr := shutdown.New(15 * time.Second)
	mgr.RegisterPhase(shutdown.PhaseIngress, "http", func(c context.Context) error { return srv.Shutdown(c) })
	mgr.Register("workers", func(c context.Context) error { poolWorker.Stop(); return nil })
	mgr.RegisterPhase(shutdown.PhaseResources, "postgres", func(c context.Context) error { pool.Close(); return nil })
	mgr.RegisterPhase(shutdown.PhaseResources, "cache", func(c context.Context) error { memCache.Close(); return nil })

	mgr.Wait()
}
```

---

## 7. Go 1.26 Baseline Architecture Justification

`go-libs` pins its minimum supported language toolchain and runtime baseline to **Go 1.26.0**. This decision is rooted in systemic architectural requirements rather than arbitrary version chasing:

1. **Standard Library `slog` & Context Improvements**: Go 1.26 provides optimized allocation profiles and enhanced attribute handling in standard library `log/slog`, which `logger`, `ginmw.Logger`, and `recovery` rely on for zero-alloc structured telemetry.
2. **Runtime Map & Generics Enhancements**: `cache.TypedCache[T]`, `sliceutil`, and `maputil` rely on the current Go compiler's generic function inlining and Swiss-table runtime map behavior, delivering sub-100ns execution without interface boxing.
3. **Deterministic Testing Infrastructure**: The mockable `clock.Clock` and fuzzing harnesses take advantage of Go 1.26's expanded testing primitives and fuzz corpus scheduler.
4. **Upstream CVE Mitigation**: Go 1.26 carries critical security patches in standard `crypto/tls`, `net/http`, and `net/url` implementations, establishing a hardened baseline across all consuming microservices.

---

## 8. AI Agent Skills & Context Routing (`AGENTS.md` + `skills/`)

To prevent LLM context bloat across all 70 packages, `go-libs` ships progressive-disclosure Agent Skills (`SKILL.md`) routed via the root [`AGENTS.md`](../AGENTS.md):
- [`skills/go-libs/SKILL.md`](../skills/go-libs/SKILL.md) — Umbrella 70-package router and truth-gate guide
- [`skills/go-libs-resilience/SKILL.md`](../skills/go-libs-resilience/SKILL.md) — Layer 2 resilience, caching (prefix/tag invalidation + `FetchStatus` + `GetOrFetchSWR`), bounded async `batcher`, UTC daily spend `budgetguard`, anti-stampede `tokenmgr`, concurrency, and deterministic time
- [`skills/go-libs-http-gin/SKILL.md`](../skills/go-libs-http-gin/SKILL.md) — Layer 3 & 4 Gin & stdlib `httpmw` pipelines (including `RequireFeature`, `ImpersonationGuard`, and SLI `Snapshot`/`Quantile`/`WithRuntimeMetrics`), `cacheepoch` (`X-Cache-Epoch` invalidation protocol), SSE-safe `compress` + `PrecompressedFileServer`, `etag`, `loopbackguard`, `reverseproxy`, `sse` (`RelayStream` + sharded `Hub`), `tenantguard`, `urlguard`, `ginmw.EdgeCache`, HTTP client/utilities, `recovery` panic hooks, `securityheaders` dynamic CSP, idempotency, and pagination
- [`skills/go-libs-data-security/SKILL.md`](../skills/go-libs-data-security/SKILL.md) — PostgreSQL `db.DBTX`, embedded `sqlite` WAL helper, `admintoken`, `forwardauth`, `fileguard`, `oauthstate`, `obsring`, `revocation`, `hmacauth`, `fieldcrypto`, JWKS, dynamic RBAC, `cryptoutil` (AEAD/HMAC/signed tokens/bcrypt), `logger`, and `telemetry`
- [`skills/go-libs-foundation/SKILL.md`](../skills/go-libs-foundation/SKILL.md) — Layer 1 `apperror`, `buildinfo`, `configlayer`, `csvimport`, `deltasync`, `env`, `featureflag`, `geoutil`, `idgen`, `impersonation`, `markdownutil`, `phoneutil`, `runtimesettings`, `sliceutil`, `spacedrep`, `maputil`, `stringutil` (`PrefixedID`, `FirstNonEmpty`, `NullIfBlank`), `piimask` (`ScrubText`, `ScrubTextWithOptions`, `ScrubMap`), `timeutil` (`CalendarDaysBetween`, `FiscalYearRange`), and `uuidutil`


