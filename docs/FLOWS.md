# End-to-End Execution Flows — `go-libs` (`v0.25.0`)

> **Step 3 of the Mandatory Grounding Order** (`AGENTS.md` -> `docs/ARCHITECTURE.md` -> **`docs/FLOWS.md`** -> `skills/*/SKILL.md` -> `docs/CODEGRAPH.md` -> targeted source reads only for verification).

This document traces the canonical runtime flows across `github.com/abeta-dev/go-libs` (`v0.25.0`, Go `1.26.0`) so engineers and AI coding agents understand execution ordering, context propagation, failure boundaries, and state lifecycles before modifying any package.

---

## 1. Inbound HTTP / Gin & Stdlib `net/http` Middleware Pipeline

Both [`ginmw`](../ginmw/README.md) (including `EdgeCache`) and [`httpmw`](../httpmw/README.md) (zero-Gin, zero-`pgx`, zero-OTel stdlib `net/http` parity) enforce the same defense-in-depth ordering so identity, tracing, panic recovery, security headers, and rate limits execute in deterministic sequence:

```mermaid
flowchart LR
    Req["Inbound Request"] --> ReqID["1. requestid\n(X-Request-ID)"]
    ReqID --> OTel["2. telemetry / trace\n(trace_id + span_id)"]
    OTel --> Log["3. logger\n(structured slog)"]
    Log --> Rec["4. recovery\n(panic -> RFC 9457 500)"]
    Rec --> Sec["5. securityheaders\n(OWASP / HSTS / Cache-Control)"]
    Sec --> Loop["6. loopbackguard / CORS\n(Host + Sec-Fetch-Site + CSRF)"]
    Loop --> Comp["7. compress\n(Brotli/Gzip; SSE skipped)"]
    Comp --> ETag["8. etag\n(304 Not Modified / version-bust)"]
    ETag --> Edge["8b. ginmw.EdgeCache\n(s-maxage / stale-while-revalidate)"]
    Edge --> Metrics["9. RED metrics\n(rate, errors, duration)"]
    Metrics --> Limit["10. ratelimit + bodylimit\n(429 / 413)"]
    Limit --> Idem["11. idempotency\n(Idempotency-Key replay)"]
    Idem --> Auth["12. jwks + rbac + tenantguard\n(JWT + cross-tenant IDOR + permission)"]
    Auth --> Handler["Application Handler\n(JSON / SSE / Precompressed SPA)"]
```

### Ordering Invariants
- **`requestid` before `logger` & `recovery`**: Guarantees every error log and panic response carries a correlated `X-Request-ID`. Pair `logger.NewTraceContextHandler(base, telemetry.TraceAndSpanID)` and `logger.WithValueScrubber(...)` for zero-OTel trace correlation and automatic OTP/secret scrubbing, and filter noisy 2xx access logs with `ginmw.WithMinStatus` / `ginmw.WithSlowThreshold`.
- **`recovery` custom hooks & `net/http.Server` contract**: `recovery.Middleware`, `httpmw.Recovery`, and `ginmw.Recovery` re-panic `http.ErrAbortHandler` immediately without logging or writing HTTP 500, guard against duplicate 500 writes once headers/body bytes are committed (preserving `Unwrap() http.ResponseWriter`), and support custom error envelopes via `recovery.WithErrorWriter` / `httpmw.WithRecoveryErrorWriter` / `ginmw.WithRecoveryErrorWriter` alongside `recovery.WithPanicHook` and `recovery.WithDisableDefaultLog`.
- **Hardened `ratelimit`, bounded `httputil.DecodeJSON` & tenant-scoped `idempotency`**: Configure `ratelimit.New` / `ratelimit.NewWithLimiterOptions` (or Gin `ginmw.GlobalRateLimitWithOptions` / `AuthRateLimitWithOptions` / `RateLimitWithLimiterOptions`) with `ratelimit.StrictRealIPOptions(trusted...)` (or `WithTrustedPlatformHeader("CF-Connecting-IP")` behind static trusted proxies, or `WithServerlessPlatformHeader("X-Vercel-Forwarded-For")` on serverless platforms without static proxy CIDRs, plus `WithStrictXFFSuffix()`, `WithIgnoreXRealIP()`, `WithIPv6PrefixMask(64)`), `WithMaxKeys(n)` (wired cleanly into `MaxKeysSetter` limiters), `WithKeyFunc(...)`, `WithOnLimitHandler(...)`, and `WithMetrics(Metrics{OnAllow, OnLimit})` — or extract client IPs fail-closed via `ratelimit.RealIPStrict(r, trusted...)` — for canonical IPv4-mapped/IPv6 keying, bounded memory, atomic `AllowRemaining`, and dynamic `Retry-After` headers. Decode request bodies safely with `httputil.DecodeJSON` / `httputil.DecodeOptionalJSON` (`MaxBytesReader`, chunked/HTTP/2 `ContentLength == -1` empty/whitespace handling, `DisallowUnknownFields`, `RejectNull` with strict `ErrTrailingData` separation on `null {}`, trailing-token rejection). Scope idempotency records per tenant/actor/endpoint via `idempotency.WithKeyScope(...)` with bounded response capture via `idempotency.WithMaxResponseBytes(n)`, and wire PostgreSQL persistence through the decoupled `idempotency/pgstore.New(pool)` adapter.
- **`securityheaders` & `loopbackguard` / `CORSWithConfig` before `compress` & handlers**: Local desktop/edge BFFs disable HSTS with `securityheaders.WithDisableHSTS()`, set `securityheaders.WithCacheControl("private, no-cache")` when pairing with `etag`, and resolve per-request CSP policies dynamically with `securityheaders.WithCSPResolver(...)`. Use `httputil.CORS` / `ginmw.CORSWithConfig` with `httputil.HTTPSPreviewOriginPattern` and `RejectDisallowedPreflight` for strict HTTPS wildcard DNS-label enforcement; `"*"` never reflects origins with `Allow-Credentials: true`.
- **`Timeout` with exempt streaming paths**: Attach bounded request context deadlines via `httpmw.Timeout(d, httpmw.WithTimeoutExemptPaths("/events", "/ws/"))` or `ginmw.Timeout(...)` before handlers so downstream DB/HTTP calls cancel cleanly while SSE/WebSocket streams stay exempt.
- **`compress` excludes `text/event-stream` and `Connection: upgrade`**: Streaming SSE (`Content-Type` or `Accept: text/event-stream`) and WebSocket upgrade (`Connection: upgrade` / `Upgrade`) requests bypass dynamic compression wrapping and buffering automatically.
- **`etag` hashes canonical JSON**: Configured JSON keys (e.g., `cached_at_iso`, `generated_at_iso`) are excluded before hashing; `X-Client-App-Version` mismatch auto-busts `If-None-Match` and returns `200 OK` with fresh `X-App-Version` and `X-Page-Version`.
- **`cacheepoch` stamps global & per-user `X-Cache-Epoch: g:<n>:u:<n>` (or global-only `g:<n>`) lazily on header commit**: Mount `cacheepoch.Middleware(svc, cacheepoch.WithUserIDFunc(...), cacheepoch.WithExposeHeader(true))` after authentication (or pair an outer global middleware using `cacheepoch.WithGlobalOnly(true)` with an inner authenticated middleware, or use `cacheepoch.WithOmitZeroUser(true)`) so unauthenticated/public/401 routes emit `g:<n>` without `:u:0`, handler-initiated `BumpGlobal`/`BumpUser` mutations appear on the same response, nested authenticated epochs are preserved untouched by outer wrappers with zero duplicate headers, `Flush()` delegates through `http.NewResponseController` for Go 1.20+ `Unwrap()`-only wrappers and SSE streams, `1xx` informational statuses do not stamp prematurely, `Access-Control-Expose-Headers` merges non-destructively, singleflight TTL caching collapses concurrent misses within bounded LRU capacity, and transient store outages serve last-known epochs or fail open without breaking API responses.
- **`ginmw.EdgeCache`, `tenantguard`, `cryptoutil`, & `piimask`**: Use `ginmw.EdgeCache` / `EdgeCacheWithConfig` for CDN `Cache-Control` (`s-maxage`, `stale-while-revalidate`) with non-destructive `Vary` merging and `no-store` clamping; enforce cross-tenant membership on `net/http` (`tenantguard.RequireTenant` with `MembershipResolver` or `MembershipChecker`) and Gin (`ginmw.RequireTenant` with `WithMembershipResolver` / `WithMembershipChecker` / `WithPrincipalExtractor`, verifying switched tenants fail-closed with `403`); encrypt sensitive columns with `cryptoutil.NewKeyring` + `cryptoutil.NewFieldCipher` (`v1:<kid>:<base64>` AEAD bound to AAD); scrub nested log payloads with `piimask.ScrubMap` and `piimask.ScrubOTPsAndSecrets`.
- **`httpmw` & `ginmw` shared parity (`MetricsTracker`, `RequireTenant`, `EdgeCache`, `LoopbackOnly`, `Idempotency`, `Logger`, `ErrorWriter`)**: Both `httpmw` and `ginmw` share one canonical SLI `MetricsTracker` (`WithServiceName`, `WithRuntimeMetrics`, `WithSkipFunc`, `WithMetricsRouteResolver`, `Quantile`, `Snapshot`), unified `tenantguard.WithTenantID` context propagation + membership enforcement (`RequireTenant`), shared `EdgeCache` header appliers, filtered/route-redacted `Logger` (`WithSkipPaths`, `WithRouteResolver`, `WithMinStatus`, `WithSlowThreshold`), and customizable error writers (`httpmw.ErrorWriter`, `OnDeniedWriter`); stdlib services additionally gain `httpmw.LoopbackOnly` (delegating to `loopbackguard.IsLoopbackRemoteAddr` and blocking proxied forwarding headers by default) and zero-`pgx` `httpmw.Idempotency`. For lightweight in-process diagnostics panels without an external collector, pair `obsring.NewHub` / `obsring.NewRecorder` (`HTTPMiddleware`, bounded `"_other"` route/event cardinality rollup, windowed per-route P50/P95/P99 latency percentiles, lock-free `runtime/metrics`, and defensively cloned log/span rings).
- **Feature-Flag Gating (`featureflag`, `httpmw.RequireFeature`, `ginmw.RequireFeature`)**: Evaluate tenant-scoped flags via `featureflag.NewRegistry(store, featureflag.WithTTL(...))` (precedence: tenant override -> global disabled -> 0% rollout -> 100% rollout -> SHA-256 `featureflag.Bucket`) and enforce fail-closed HTTP `403 FEATURE_DISABLED` gates via `httpmw.RequireFeature` or `ginmw.RequireFeature` (extracting tenant ID via `tenantguard.TenantIDFromContext` by default, with optional `Bypass`, `OnErrorFailOpen`, and `ErrorWriter`).
- **RFC 8693 Impersonation Safety Guard (`impersonation`, `httpmw.ImpersonationGuard`, `ginmw.ImpersonationGuard`)**: Mount `httpmw.ImpersonationGuard` or `ginmw.ImpersonationGuard` directly after authentication so non-impersonated traffic passes through untouched, while impersonated requests receive `impersonation.WithSession` context propagation, `X-Impersonation-Active: true` & `X-Impersonation-Mode` headers, and fail-closed `impersonation.EvaluateRequest` checks (path-traversal normalization -> session expiry `401 IMPERSONATION_EXPIRED` -> always-blocked prefixes/suffixes/`BlockedPathMatcher`/`BlockedMethodPathMatcher`, with strictly deeper `AllowedReadOnlyPostPaths` unshadowed by broader prefixes -> read-only default mutation guard denying other writes with `403 IMPERSONATION_BLOCKED` or custom `OnDeniedWriter`).
- **Stateless Admin Bearer Auth & Reverse-Proxy `forward_auth` SSO (`admintoken`, `forwardauth`)**: Mint and verify domain-separated HMAC-SHA256 admin/impersonation bearer tokens with key rotation, `nbf`/`exp`/`iat` bounds, symmetric `MaxTokenLength`, and zero-clock/zero-key fail-closed guards (`admintoken.NewCodec`, `WithPreviousSecrets`, `WithIssuer`, `WithAudience`) and decode/verify `b64:` environment-safe bcrypt/SHA-256 password hashes with cost-matched constant-time evaluation (`DecodeEnvHash`, `VerifyBcrypt`, `VerifyCredentialBcrypt`, `VerifySHA256Hex`); protect reverse-proxied internal tooling (Caddy, Traefik, Envoy `ext_authz`) via `forwardauth.NewHandler` enforcing RFC 6265bis `__Host-` cookie invariants, optional `TrustedProxies` CIDRs & `AllowedHosts`, `Cache-Control: no-store` + `X-Content-Type-Options: nosniff` + `Vary: Cookie`, stripping spoofed incoming `X-WEBAUTH-*` headers, rejecting CR/LF/BiDi/UTF-8 injection, consulting `revocation.Checker` fail-closed (`401`), and emitting sanitized identity headers (`200 OK`) or open-redirect hardened login redirects (`302 Found`, `SanitizeReturnURI`, `ReturnURLParam`).

---

## 2. Stampede-Protected Caching & Tag/Prefix Invalidation (`cache`)

```mermaid
sequenceDiagram
    participant C1 as Caller 1
    participant C2 as Caller 2 (concurrent)
    participant Cache as cache.TypedCache[T]
    participant SF as Singleflight Group
    participant Origin as DB / Upstream

    C1->>Cache: GetOrFetchWithStatus(ctx, key, loader)
    Cache-->>C1: cache miss -> enter singleflight
    C2->>Cache: GetOrFetchWithStatus(ctx, key, loader)
    Cache->>SF: coalesce on in-flight key
    SF->>Origin: loader(ctx) (called ONCE)
    Origin-->>SF: value + TTL
    SF-->>Cache: store value (LRU / LFU / FIFO / SampledLRU)
    Cache-->>C1: (val, FetchStatusMiss, nil)
    Cache-->>C2: (val, FetchStatusCoalesced, nil)
    Note over Cache: Subsequent read before TTL -> FetchStatusHit
    Note over C1,Cache: Write-through mutation calls DeletePrefix("screen:") or InvalidateTag("screen:people")
```

- Use `SetWithTags` / `GetOrFetchWithTags` + `InvalidateTag` / `InvalidateTags` or `DeletePrefix` on mutation paths to drop dependent view keys atomically.
- Use `GetOrFetchSWR(ctx, key, freshTTL, staleTTL, fetchFn)` (bounded by `WithMaxSWRConcurrency` and `WithSWRRefreshTimeout`) for stale-while-revalidate endpoints: hits within `freshTTL` return `FetchStatusHit`, hits in the `staleTTL` window immediately return `FetchStatusStale` while ensuring at most one bounded, timeout-capped, panic-isolated background singleflight refresh goroutine (canceled and drained by `Close()` and atomically detached on `Delete`/`Set`/`DeletePrefix`), and expired misses block on singleflight.
- Emit `FetchStatus` (`HIT`, `MISS`, `COALESCED`, `STALE`) directly into diagnostic headers (e.g., `X-BFF-Cache`).

---

## 3. SSE Streaming & Precompressed Static/SPA Delivery (`sse`, `compress`)

### Server-Sent Events (`sse` / `ginmw.SSE`)
1. Handler upgrades response via `sse.NewStream(w, r)` (validates `http.Flusher`, sets `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `X-Accel-Buffering: no`).
2. Reads optional `Last-Event-ID` header for client resume semantics.
3. Optional heartbeat loop sends `: keepalive\n\n` comments on the configured interval to prevent proxy idle timeouts.
4. `Send(sse.Event{ID, Event, Data, Retry})` writes framed SSE payloads and immediately flushes; exits cleanly when `r.Context().Done()` fires.
5. For proxying upstream SSE streams, `sse.RelayStream(ctx, w, src, sse.WithRelayHeartbeat(interval))` streams lines/frames with immediate flushing, idle keepalive comments, and clean cancellation.
6. For multi-subscriber in-memory fan-out, `sse.NewHub(...)` maintains lock-striped shards (`hash/maphash`), enforces per-key quotas (`WithMaxPerKey`, per-subscribe `WithMaxForKey`, isolated silent-observer pools via `WithMaxSilentPerKey`/`WithSilentMaxForKey`, optional `WithEvictOldest` + `WithEvictEvent`), supports `WithSlowConsumerPolicy` (`SlowConsumerDrop` or race-free `SlowConsumerClose`), fans out deduplicated multi-key updates via `PublishToKeys` and broadcasts across shards via `PublishAll`, assigns atomic monotonic event IDs with optional restart-safe prefixes (`WithMonotonicEventIDs`, `WithEventIDPrefix`), and supports silent observers (`WithSilent`) excluded from `ActiveCount`.

### Precompressed Static / SPA Assets (`compress.PrecompressedFileServer`)
1. Cleans request path and prevents traversal outside `rootDir`.
2. Negotiates `Accept-Encoding` (`br` -> `gzip` -> raw file) and checks for build-time `<file>.br` / `<file>.gz` sidecars with `Vary: Accept-Encoding`.
3. For unmatched SPA client routes (non-asset paths), falls back to `index.html` with optional `<meta name="csrf-token" ...>` injection when paired with `loopbackguard`.

---

## 4. Local-First Loopback Security & CSRF Guard (`loopbackguard`)

1. **Bind-address validation**: `ValidateLoopbackAddr(addr)` refuses non-loopback listeners before `net.Listen`.
2. **DNS-rebinding defense**: Request `Host` header must match the configured loopback allowlist (`127.0.0.1`, `localhost`, `[::1]`).
3. **Browser fetch metadata & origin/referer check**: Rejects cross-site requests via `Sec-Fetch-Site`, `Origin`, and optional `WithStrictReferer(true)` verification.
4. **State-changing CSRF verification**: Mutating methods (`POST`, `PUT`, `PATCH`, `DELETE`) require constant-time match against the per-boot ephemeral token via primary header, `WithFallbackCSRFHeaders(...)`, or `WithCSRFCookie(...)`, with optional `WithAutoNativeBypass(true)` for non-browser native clients and `path.Clean`-normalized segment-boundary `WithExemptPaths(...)` exemptions.
5. **Signed peer-to-peer sync & allowlisted proxying**: Combine `hmacauth.NewMiddleware` (canonical HMAC-SHA256 + `NonceStore` + `IsPrivateOrTailscaleIP`), `deltasync.MergeLWW` / `PruneTombstones`, and `reverseproxy.New` (exact `(Method, Path)` allowlist + per-route circuit breakers + SSE flushing) for multi-device BFFs.

---

## 5. Outbound Resilient HTTP Client (`httpclient`)

Outbound requests compose three resilience barriers in strict inside-out order:

```mermaid
flowchart LR
    Call["Client.Do(req)"] --> RL["1. ratelimit\n(prevent upstream flood)"]
    RL --> CB["2. circuitbreaker\n(fail fast when Open)"]
    CB --> Retry["3. retry\n(ExponentialJitter;\nskip retry.MarkPermanent)"]
    Retry --> Net["net/http.Transport\n(context deadline + pooling)"]
```

- Permanent 4xx errors are wrapped with `retry.MarkPermanent(err)` so retries abort immediately without tripping retry budgets.
- `circuitbreaker` trips on consecutive or ratio failures, transitions `Closed` -> `Open` -> `HalfOpen`, and probes recovery safely.
- Use `httpclient.NewInstrumented(tracer, totalTimeout, opts...)` backed by `httpclient.DefaultTransport()` for production-tuned dial/TLS/header/idle timeouts and higher per-host pooling (`MaxIdleConnsPerHost: 20`). Attach `httpclient.WithBatchThrottleGuard(ctx, httpclient.NewBatchThrottleGuard())` across concurrent batch requests so a single upstream HTTP `429` trips the lock-free guard and fails sibling requests fast with `httpclient.ErrBatchThrottled` before dialing; pair with `budgetguard.New(dailyLimitMicros)` for exact `int64` micro-unit UTC daily spend caps.
- **Outbound SSRF Defense (`urlguard`)**: Validate user-supplied destinations with `urlguard.Validate` / `urlguard.Clean` (rejecting single-label internal DNS hosts by default unless `WithAllowSingleLabelHost(true)` is set), install `urlguard.SafeDialContext(&net.Dialer{...})` or `urlguard.SafeDialFunc(customDial, ...)` on `http.Transport.DialContext` (or pre-check hosts with `urlguard.ResolveAndValidateIPs`), and install `urlguard.SafeCheckRedirect()` on `http.Client.CheckRedirect` to enforce exact redirect budgets (including `WithMaxRedirects(0)`), re-validate every hop, and strip `Authorization`/`Cookie`/`Proxy-Authorization` across cross-origin redirects.
- **Field Protection, Upload Security, OAuth/Revocation, Content Sanitization, Phone Normalization, Geospatial, Bounded CSV & Runtime Ops (`fieldcrypto`, `fileguard`, `oauthstate`, `revocation`, `tokenmgr`, `batcher`, `runtimesettings`, `idgen`, `buildinfo`, `markdownutil`, `phoneutil`, `configlayer`, `geoutil`, `csvimport`, `spacedrep`)**: Encrypt sensitive persisted fields with HKDF-isolated AES-256-GCM and blind-index lookups via `fieldcrypto.NewKeyring`, verify untrusted uploads against magic bytes, active SVG/HTML masquerades, zip-bombs, ZipSlip traversal, and VBA/ActiveX macros via `fileguard.Verify` and losslessly strip JPEG/PNG EXIF & text metadata via `fileguard.StripImageMetadata`, manage stateless and replay-proof stateful single-use OAuth 2.0 CSRF/PKCE/AAD-sealed tokens (`StateStore`, `MemoryStateStore`, `SealedStore`), secret-safe `RedactError` scrubbing, safe same-origin `BuildSafeCallbackRedirect` URLs, and permanent-vs-transient error classification via `oauthstate`, enforce fail-closed positive+negative LRU JTI/subject revocation checks via `revocation.NewChecker`, deduplicate proactive per-key token refreshes via `tokenmgr.New`, buffer async events in bounded O(1) rings via `batcher.New`, serve singleflight TTL-cached clamped settings via `runtimesettings.New`, mint cryptographic prefixed public IDs via `idgen.New`, attach VCS-aware binary metadata to `health` and HTTP version headers via `buildinfo.Merge(buildinfo.Current(), ...)` and `Info.HeaderValue()`, sanitize untrusted Markdown links in `O(n)` via `markdownutil.SanitizeLinks`, normalize, validate, split, and mask international E.164 phone numbers without libphonenumber bloat via `phoneutil.NormalizeE164`/`IsValidE164`/`StripPlus`/`SplitCountryCode`/`Mask`, merge hierarchical runtime rules with hard bounds clamping via `configlayer.ResolveInt` / `ResolveInt64` (`PolicyPositiveCap`) / `ResolveBool` / `ResolveString`, evaluate WGS84 circular/polygonal geofences and travel ETAs via `geoutil`, parse memory-bounded BOM/alias/lazy-quote/truncatable CSV streams via `csvimport.ParseWithOptions`, scrub free-form text and direct contact-link PII via `piimask.ScrubTextWithOptions`, and schedule deterministic FSRS v4.5 recall intervals via `spacedrep.Next`.

---

## 6. Database Transactions & Embedded SQLite WAL (`db`, `sqlite`)

### PostgreSQL (`db`)
1. `db.Connect(ctx, cfg)` configures a `pgxpool.Pool` with health ping and pool bounds.
2. `db.WithTx(ctx, pool, fn)` starts a transaction (or a nested `SAVEPOINT` if already inside a transaction in `ctx`) and binds the active `DBTX` via `db.WithQuerier`.
3. Panic or non-nil error triggers guaranteed rollback; nil return commits cleanly.

### Embedded SQLite (`sqlite`)
1. `sqlite.Open(ctx, dsn, opts...)` enforces WAL journal mode, `busy_timeout`, foreign keys, and `synchronous=NORMAL` (driver-agnostic via `WithDriver`).
2. `(*sqlite.DB).Migrate(ctx, migrations)` applies monotonic `PRAGMA user_version` schema migrations inside `BEGIN IMMEDIATE` write transactions.
3. `(*sqlite.DB).WithImmediateTx(ctx, fn)` acquires write locks upfront to avoid mid-transaction `SQLITE_BUSY` deadlocks.
4. `(*sqlite.DB).Backup(ctx, destPath)` creates a consistent atomic snapshot via `VACUUM INTO`.

---

## 7. Bounded Concurrency & Graceful Shutdown (`workerpool`, `shutdown`)

1. Background work executes via `workerpool.New(workers, queueSize)` (never unbounded `go func()`), propagating context cancellation and routing panics to `WithPanicHandler`.
2. `shutdown.New(d)` listens for `SIGINT` / `SIGTERM` (`Wait`), then runs registered teardown hooks phase by phase (`RegisterPhase`; hooks sharing a phase run concurrently):
   1. Mark `health` readiness probe unready.
   2. Drain HTTP server (`srv.Shutdown(ctx)`).
   3. Stop `workerpool` and flush async telemetry/logs.
   4. Close PostgreSQL (`db`) or SQLite (`sqlite`) pools.
