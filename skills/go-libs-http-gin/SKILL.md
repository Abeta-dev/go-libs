---
name: go-libs-http-gin
description: HTTP server/client, SSRF urlguard, stdlib httpmw full parity, bounded JSON decoding, strict real-preflight CORS/URL/RFC 6266 helpers, request deadlines, feature-flag gates, RFC 8693 impersonation safety guards, canonical SLI metrics & quantiles, switched-tenant membership guards, allowlisted reverseproxy, SSE streaming/relay/Hub, ETag, global/per-user cacheepoch invalidation headers, loopback CSRF guard, tenant-scoped idempotency & pgstore adapter, and Gin middleware patterns using github.com/abeta-dev/go-libs@v0.26.0 (ginmw & httpmw sharing canonical MetricsTracker, EdgeCache, RequireTenant, Logger, RequireFeature, ImpersonationGuard & ErrorWriter, plus httpmw.LoopbackOnly & pure-stdlib httpmw.Idempotency, cacheepoch, compress, etag, loopbackguard, reverseproxy, sse, tenantguard, urlguard, httpclient, httputil, pagination, idempotency, idempotency/pgstore, health, requestid, recovery, securityheaders, bodylimit, validation — 100.0% statement coverage). Use when building REST APIs, local-first desktop BFFs, SSE streams, or SSRF-safe resilient HTTP clients.
---

# `go-libs-http-gin` Subskill (`@v0.26.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/ginmw`
- `github.com/abeta-dev/go-libs/httpmw`
- `github.com/abeta-dev/go-libs/cacheepoch`
- `github.com/abeta-dev/go-libs/compress`
- `github.com/abeta-dev/go-libs/etag`
- `github.com/abeta-dev/go-libs/loopbackguard`
- `github.com/abeta-dev/go-libs/reverseproxy`
- `github.com/abeta-dev/go-libs/sse`
- `github.com/abeta-dev/go-libs/urlguard`
- `github.com/abeta-dev/go-libs/httpclient`
- `github.com/abeta-dev/go-libs/httputil`
- `github.com/abeta-dev/go-libs/pagination`
- `github.com/abeta-dev/go-libs/idempotency`
- `github.com/abeta-dev/go-libs/idempotency/pgstore`
- `github.com/abeta-dev/go-libs/health`
- `github.com/abeta-dev/go-libs/requestid`
- `github.com/abeta-dev/go-libs/recovery`
- `github.com/abeta-dev/go-libs/securityheaders`
- `github.com/abeta-dev/go-libs/bodylimit`
- `github.com/abeta-dev/go-libs/tenantguard`
- `github.com/abeta-dev/go-libs/validation`

## 1. Canonical Gin Middleware Topology (`ginmw`)

Order matters in Gin middleware chains. Follow the canonical pipeline from `docs/ARCHITECTURE.md`:

```
requestid ➔ bodylimit ➔ compress ➔ cors ➔ recovery ➔ logger ➔ telemetry ➔ ratelimit ➔ auth ➔ rbac ➔ idempotency
```

```go
r := gin.New()
r.Use(
	ginmw.RequestID(),                                // 1. Inject/propagate X-Request-ID
	ginmw.LimitBodyDefault(),                         // 2. Cap payload size (2MB default, LimitBodyAuth 4KB)
	ginmw.Compress(),                                 // 2b. Brotli (br) & Gzip (gzip) compression + optional decompression
	ginmw.CORS([]string{"https://app.example.com"}),  // 3. Hardened CORS ("*" auto-disables credentials; use CORSWithConfig for preview regexes)
	ginmw.Timeout(15*time.Second, ginmw.WithTimeoutExemptPaths("/events")), // 3b. Request deadline propagation
	ginmw.Recovery(log),                              // 4. Catch panics and return safe 500 JSON
	ginmw.Logger(ginmw.WithMinStatus(400), ginmw.WithSlowThreshold(500*time.Millisecond)), // 5. Filtered structured logging
	ginmw.Telemetry("order-service"),                 // 6. Root OpenTelemetry span & W3C propagation
	ginmw.REDMetrics(ginmw.NewMetricsTracker(ginmw.WithServiceName("order-service"), ginmw.WithRuntimeMetrics())), // 6b. Canonical SLI RED metrics + runtime gauges (Snapshot/Quantile + MetricsEndpoint)
	ginmw.GlobalRateLimit(),                          // 7. TokenBucket IP rate limit keyed by canonical direct peer; behind a proxy use ginmw.GlobalRateLimitWithOptions(ratelimit.WithTrustedProxies(...), ratelimit.WithStrictXFFSuffix(), ratelimit.WithIgnoreXRealIP(), ratelimit.WithIPv6PrefixMask(64), ratelimit.WithMaxKeys(100_000)) (or RateLimitWithLimiterOptions for custom limiters)
	ginmw.AuthMiddleware(),                           // 8. Validate Bearer JWT claims (exp/iat, >=32B secret via SetJWTSecret or WithJWTSecret)
	ginmw.RBAC(permissionProvider),                   // 9. Resolve permissions for RequireTenant-bound tenant into rbaccontext
	ginmw.Idempotency(idemStore),                     // 10. Caller+route-scoped idempotency with fingerprint mismatch & Set-Cookie stripping
)
```

## 2. SSE-Safe Compression & Precompressed SPA Server (`compress` + `ginmw`)

- Use `compress.Middleware(cfg...)` or `compress.New(compress.WithSkipFunc(skipFn))` on standard `net/http` routers or `ginmw.Compress(cfg...)` on Gin routers. Server-Sent Events (`Content-Type` or `Accept: text/event-stream`), WebSocket upgrades (`Connection: upgrade` / `Upgrade`), and requests matching `SkipFunc` bypass compression and buffering automatically.
- Serve build-time `<file>.br` / `<file>.gz` sidecar assets (e.g. KMP WasmJS bundles) with SPA fallback and escaped HTML `<meta>` CSRF token injection using `compress.PrecompressedFileServer(dir, compress.WithSPAFallback("index.html"), compress.WithCSRFMetaToken(guard.Token()))` or `compress.PrecompressedFS(embedFS, ...)`.

## 3. Version-Gated ETag & Local-First Loopback Security (`etag`, `securityheaders`, `loopbackguard`, `sse`, `httpmw`)

- Use `etag.Middleware` / `ginmw.ETag` (or `etag.WriteVersionedJSON`) with `etag.WithAppVersion(v)`, `etag.WithIgnoreJSONKeys("cached_at_iso", "generated_at_iso")`, and `etag.WithCacheControl("private, no-cache")` for `304 Not Modified` caching and `X-Client-App-Version` auto-bust.
- Use `cacheepoch.NewService(store, cacheepoch.WithTTL(3*time.Second), cacheepoch.WithMaxEntries(10000), cacheepoch.WithReadTimeout(500*time.Millisecond))` with `cacheepoch.Middleware(svc, cacheepoch.WithUserIDFunc(...), cacheepoch.WithExposeHeader(true))` (or opt-in `cacheepoch.WithGlobalOnly(true)` / `cacheepoch.WithOmitZeroUser(true)` for global-only `g:<n>` stamping on unauthenticated/public/401 routes, paired with `cacheepoch.FormatGlobalHeader` & `cacheepoch.ParseHeader`) to stamp canonical `X-Cache-Epoch` headers lazily on response commit with singleflight coalescing, immediate `BumpGlobal`/`BumpUser` cache updates, `http.NewResponseController` `Flush()` delegation for Go 1.20+ `Unwrap()`-only wrappers & SSE streams, non-destructive `Access-Control-Expose-Headers` merging, and fail-open outage resilience.
- For local-first desktop BFFs (`http://127.0.0.1`), combine `securityheaders.New(securityheaders.WithDisableHSTS(), securityheaders.WithHSTSOnlyOverHTTPS(true), securityheaders.WithFrameOptionsResolver(...), securityheaders.WithCOOP("same-origin"), securityheaders.WithDisableXSSProtection(), securityheaders.WithCacheControl("private, no-cache"), securityheaders.WithCSPResolver(resolverFn))` (default `X-XSS-Protection: 0` per OWASP guidance; opt into HSTS `preload` explicitly via `securityheaders.WithHSTSPreload()`), `loopbackguard.ValidateLoopbackAddr(addr)` / `loopbackguard.IsLoopbackRemoteAddr(r.RemoteAddr)`, `httpmw.LoopbackOnly(...)`, and `loopbackguard.New(...)` (`WithExemptPaths` normalized via `path.Clean` on segment boundaries, `WithStrictReferer`, `WithFallbackCSRFHeaders`, `WithCSRFCookie`, `WithAutoNativeBypass`).
- Use `sse.Handler` / `ginmw.SSE` with `sse.WithHeartbeat(15*time.Second)` for AI token streaming, `sse.RelayStream(ctx, w, src, sse.WithRelayHeartbeat(15*time.Second))` to proxy upstream SSE streams, and `sse.NewHub(sse.WithShardCount(32), sse.WithMaxPerKey(10), sse.WithMaxSilentPerKey(2), sse.WithBufferSize(64), sse.WithEvictOldest(onEvict), sse.WithSlowConsumerPolicy(sse.SlowConsumerClose), sse.WithMonotonicEventIDs(), sse.WithEventIDPrefix(bootID))` (`Subscribe`, `WithMaxForKey`, `WithSilentMaxForKey`, `WithClientID`, `WithSilent`, `Publish`, `PublishJSON`, `PublishToKeys`, `PublishAll`, `ActiveCount`, `TotalStreams`, `CloseKey`, `CloseAll`) for sharded in-memory fan-out.
- Use `urlguard.Validate` / `urlguard.Clean` to validate outbound URLs against SSRF (rejecting single-label internal DNS hosts by default unless `WithAllowSingleLabelHost(true)` is set), wire `urlguard.SafeDialContext(&net.Dialer{...})` or `urlguard.SafeDialFunc(customDial, ...)` into `http.Transport.DialContext` (or pre-check hosts with `urlguard.ResolveAndValidateIPs`), and wire `urlguard.SafeCheckRedirect()` into `http.Client.CheckRedirect` to enforce exact redirect hop limits (including `WithMaxRedirects(0)`), re-validate every hop, prevent HTTPS-to-HTTP downgrades, and strip `Authorization`/`Cookie`/`Proxy-Authorization` across cross-origin redirects.
- Use `recovery.Middleware(recovery.WithPanicHook(hook), recovery.WithErrorWriter(errWriter), recovery.WithDisableDefaultLog())` (or `httpmw.Recovery(httpmw.WithRecoveryErrorWriter(...))` / `ginmw.Recovery(ginmw.WithRecoveryErrorWriter(...))`) — all re-panic `http.ErrAbortHandler` immediately and avoid duplicate 500 writes once headers are committed.
- Use `idempotency.Middleware(store, idempotency.WithKeyScope(scopeFn), idempotency.WithMaxResponseBytes(1<<20))` to isolate idempotency keys per tenant/actor/endpoint and bound response capture; wire PostgreSQL persistence via the decoupled `idempotency/pgstore.New(pool)` adapter (the root `NewPGStore` helpers were removed in `v0.16.0`).
- Use `reverseproxy.New(reverseproxy.Config{...})` for minimal-footprint allowlisted `(Method, Path)` proxying with per-route `MaxBodyBytes`, per-route `circuitbreaker.Breaker` (inspectable via nil-safe `CircuitStates` and zero-allocation exact-match `RouteCircuitState`), strict header allowlisting with fail-closed `DefaultHeaders`/`StaticHeaders` validation (`ErrInvalidHeader`), request-aware error hooks (`OnErrorWithRequest`), and SSE chunk flushing.
- Use `ginmw.EdgeCache(maxAge, swr)` / `ginmw.EdgeCacheWithConfig(ginmw.EdgeCacheConfig{...})` (or `httpmw.EdgeCache` / `httpmw.EdgeCacheWithConfig`) to emit CDN `Cache-Control` (`s-maxage`, `stale-while-revalidate`), strip legacy `Pragma`, merge `Vary` non-destructively, and clamp `Authorization`, incoming `Cookie` (unless `IgnoreRequestCookies: true`), `Set-Cookie`, and restrictive `Cache-Control` responses to `no-store`.
- Use `tenantguard.RequireTenant(tenantguard.Config{Resolver: resolver})` (or `Checker: membershipChecker`) on `net/http` routes, or `ginmw.RequireTenant(ginmw.WithMembershipResolver(resolver), ginmw.WithPrincipalExtractor(...))` on Gin routes for fail-closed `400`/`403` cross-tenant & switched-tenant IDOR protection.
- Gate routes behind tenant-scoped feature flags with `httpmw.RequireFeature(flagKey, httpmw.FeatureGateConfig{...})` or `ginmw.RequireFeature(flagKey, ginmw.FeatureGateConfig{...})` (returning `403 {"error":{"code":"FEATURE_DISABLED","message":"..."}}`, fail-closed on errors unless `OnErrorFailOpen: true`, with optional `Bypass` and default `tenantguard.TenantIDFromContext` extraction).
- Enforce RFC 8693 impersonation safety policies with `httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{...})` or `ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{...})` (passing non-impersonated requests untouched, attaching `impersonation.WithSession`, emitting `X-Impersonation-Active: true` & `X-Impersonation-Mode`, and failing closed with `401 IMPERSONATION_EXPIRED` / `403 IMPERSONATION_BLOCKED` or custom `OnDeniedWriter`).
- Inspect programmatic SLI latency quantiles (`p50`/`p95`/`p99`) and error rates via `(*httpmw.MetricsTracker).Quantile(q)` / `(*ginmw.MetricsTracker).Quantile(q)` and `Snapshot()` (`MetricsSnapshot`), skip health/probe routes with `WithSkipFunc`, bound route cardinality with `WithMetricsRouteResolver`, and enable lock-free `runtime/metrics` gauges via `WithRuntimeMetrics()`.
- Use `httpmw.Chain(...)` with `httpmw.Timeout(d, httpmw.WithTimeoutExemptPaths(...))` for lightweight stdlib `net/http` BFFs needing full `ginmw` parity (`RequestID`, filtered/redacted `Logger`, `Recovery`, canonical SLI `REDMetrics` + `MetricsEndpoint`, membership-enforced `RequireTenant` unified on `tenantguard.WithTenantID`, `LoopbackOnly`, `EdgeCache`, pure-stdlib zero-`pgx` `Idempotency` backed by `httpmw.NewMemoryIdempotencyStore(httpmw.WithMemoryIdempotencyLockTTL(30*time.Second), httpmw.WithMemoryIdempotencyResponseTTL(24*time.Hour))` for single instances (it adapts `idempotency.MemoryStore`: expired records are evicted first, live locks never, `idempotency.ErrStoreFull` when locks alone fill it) or a shared `IdempotencyStore` across replicas, `RequireFeature`, `ImpersonationGuard`, `ErrorWriter`, `ETag`, `LoopbackGuard`, and `SSE`) with zero Gin/pgx/OTel imports.
- Use `httpclient.NewInstrumented(tracer, totalTimeout, opts...)` backed by `httpclient.DefaultTransport()` for production-tuned connection pooling, lazy retry body buffering (zero 10 MiB buffering when `Attempts <= 1` or non-idempotent), default idempotent-only retries (`WithIdempotentRetryOnly(true)` by default; retries RFC 9110 idempotent methods and requests with non-blank `Idempotency-Key`/`X-Idempotency-Key`, opt out via `WithIdempotentRetryOnly(false)`), RFC 9110 `429`/`Retry-After` handling, context-scoped lock-free `BatchThrottleGuard` (`NewBatchThrottleGuard`, `WithBatchThrottleGuard`, `BatchThrottleGuardFromContext`, `ErrBatchThrottled` — failing pre-tripped requests fast before dialing and tripping on HTTP `429`), and `WithOnAttempt(func(AttemptInfo))`; for untrusted outbound URLs, compose `tr := httpclient.DefaultTransport(); tr.DialContext = urlguard.SafeDialContext(&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second})` via `httpclient.WithTransport(tr)` and set `client.CheckRedirect = urlguard.SafeCheckRedirect()`.

## 4. Standardized JSON Envelopes, Safe URLs, RFC 6266 Filenames & Validation (`httputil` + `validation`)

- Return consistent JSON envelopes using `httputil.OK(w, data)`, `httputil.Created(w, data)`, `httputil.NoContent(w)`, and `httputil.ErrorFromDomain(w, err)`.
- Decode inbound JSON request bodies safely with `httputil.DecodeJSON(w, r, &dst, opts...)` and `httputil.DecodeOptionalJSON(w, r, &dst, opts...)` (`DecodeJSONOptions{MaxBytes, DisallowUnknownFields, RejectNull}` with default `DefaultMaxJSONBodyBytes` = 1 MiB, chunked/HTTP/2 `ContentLength == -1` empty/whitespace handling, strict `ErrTrailingData` classification for `null {}` when `RejectNull: true`, and typed sentinel errors `ErrEmptyBody`, `ErrBodyTooLarge`, `ErrUnknownField`, `ErrNullBody`, `ErrTrailingData`, `ErrInvalidJSON`).
- Validate syntactic HTTP(S) URLs (UI links/dev callbacks) with `httputil.ValidateSafeURL(raw, httputil.URLOptions{...})`, `httputil.IsSafeHTTPURL`, and `httputil.IsSafeHTTPSURL` (for outbound SSRF blocking of private/metadata IPs and DNS rebinding, use `urlguard`); sanitize download headers with `httputil.SanitizeFilename` and `httputil.FormatContentDisposition`.
- Compile strict HTTPS preview CORS patterns with `httputil.HTTPSPreviewOriginPattern(hostPattern)` and enforce strict real-preflight CORS (`OPTIONS` + `Origin` + `Access-Control-Request-Method`, `MaxAge`, non-destructive `Vary` merging via `httputil.MergeVaryHeaders`) via `httputil.CORS` / `ginmw.CORSWithConfig`.
- Format `validator/v10` errors into clean client field diagnostics using `validation.FormatErrors(err)`.

## 5. Cursor & Offset Pagination (`pagination`)

- Use `pagination.Parse(r)` and `pagination.NewTypedResponse(items, total, params)` for bounded offset pagination.
- Use `pagination.ParseCursor(r)`, `pagination.EncodeCursor`, `pagination.DecodeCursor`, `pagination.TimeIDCursor` (`EncodeTimeIDCursor`, `DecodeTimeIDCursor`, `ErrInvalidCursor`), and `pagination.NewTypedCursorResponse` for keyset cursor pagination on large tables.

## 6. Kubernetes Health Probes (`health`)

```go
h := health.New(
	health.WithBuildInfo(health.BuildInfo{Version: "1.0.0", Commit: "abc123"}),
	health.WithTimeout(2*time.Second),
	health.WithRedactErrors(true),
	health.WithChecker("db", func(ctx context.Context) error {
		return pool.Ping(ctx)
	}),
)
r.GET("/healthz", gin.WrapF(health.LivenessHandler))
r.HEAD("/healthz", gin.WrapF(health.LivenessHandler))
r.GET("/readyz", gin.WrapF(h.Handler))
r.HEAD("/readyz", gin.WrapF(h.Handler))
```
