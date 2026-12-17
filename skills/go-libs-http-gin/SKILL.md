---
name: go-libs-http-gin
description: HTTP server/client, SSRF urlguard, stdlib httpmw, strict CORS/URL/RFC 6266 helpers, request deadlines, feature-flag gates, RFC 8693 impersonation safety guards, canonical SLI metrics & quantiles, switched-tenant membership guards, allowlisted reverseproxy, SSE streaming/relay/Hub, ETag, loopback CSRF guard, tenant-scoped idempotency & pgstore adapter, and Gin middleware patterns using github.com/abeta-dev/go-libs@v0.13.0 (ginmw including EdgeCache, RequireFeature & ImpersonationGuard, httpmw including RequireFeature, ImpersonationGuard & WithRecoveryErrorWriter, compress, etag, loopbackguard, reverseproxy, sse, tenantguard, urlguard, httpclient, httputil, pagination, idempotency, idempotency/pgstore, health, requestid, recovery, securityheaders, bodylimit, validation — 100.0% statement coverage). Use when building REST APIs, local-first desktop BFFs, SSE streams, or SSRF-safe resilient HTTP clients.
---

# `go-libs-http-gin` Subskill (`@v0.13.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/ginmw`
- `github.com/abeta-dev/go-libs/httpmw`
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
	ginmw.GlobalRateLimit(),                          // 7. TokenBucket / SlidingWindow IP rate limit (aborts on 429)
	ginmw.AuthMiddleware(),                           // 8. Validate Bearer JWT claims (via SetJWTSecret)
	ginmw.RBAC(permissionProvider),                   // 9. Resolve permissions into rbaccontext
	ginmw.Idempotency(idemStore),                     // 10. Two-phase lock on mutating endpoints
)
```

## 2. SSE-Safe Compression & Precompressed SPA Server (`compress` + `ginmw`)

- Use `compress.Middleware(cfg...)` on standard `net/http` routers or `ginmw.Compress(cfg...)` on Gin routers. Server-Sent Events (`Content-Type` or `Accept: text/event-stream`) and WebSocket upgrades (`Connection: upgrade` / `Upgrade`) bypass compression and buffering automatically.
- Serve build-time `<file>.br` / `<file>.gz` sidecar assets (e.g. KMP WasmJS bundles) with SPA fallback and escaped HTML `<meta>` CSRF token injection using `compress.PrecompressedFileServer(dir, compress.WithSPAFallback("index.html"), compress.WithCSRFMetaToken(guard.Token()))` or `compress.PrecompressedFS(embedFS, ...)`.

## 3. Version-Gated ETag & Local-First Loopback Security (`etag`, `securityheaders`, `loopbackguard`, `sse`, `httpmw`)

- Use `etag.Middleware` / `ginmw.ETag` (or `etag.WriteVersionedJSON`) with `etag.WithAppVersion(v)`, `etag.WithIgnoreJSONKeys("cached_at_iso", "generated_at_iso")`, and `etag.WithCacheControl("private, no-cache")` for `304 Not Modified` caching and `X-Client-App-Version` auto-bust.
- For local-first desktop BFFs (`http://127.0.0.1`), combine `securityheaders.New(securityheaders.WithDisableHSTS(), securityheaders.WithCacheControl("private, no-cache"), securityheaders.WithCSPResolver(resolverFn))`, `loopbackguard.ValidateLoopbackAddr(addr)`, and `loopbackguard.New(...)` (`WithStrictReferer`, `WithFallbackCSRFHeaders`, `WithCSRFCookie`, `WithAutoNativeBypass`).
- Use `sse.Handler` / `ginmw.SSE` with `sse.WithHeartbeat(15*time.Second)` for AI token streaming, `sse.RelayStream(ctx, w, src, sse.WithRelayHeartbeat(15*time.Second))` to proxy upstream SSE streams, and `sse.NewHub(sse.WithShardCount(32), sse.WithMaxPerKey(10), sse.WithBufferSize(64))` (`Subscribe`, `WithSilent`, `Publish`, `PublishJSON`, `ActiveCount`, `TotalStreams`, `CloseKey`, `CloseAll`) for sharded in-memory fan-out.
- Use `urlguard.Validate` / `urlguard.Clean` to validate outbound URLs against SSRF (rejecting single-label internal DNS hosts by default unless `WithAllowSingleLabelHost(true)` is set), wire `urlguard.SafeDialContext(&net.Dialer{...})` or `urlguard.SafeDialFunc(customDial, ...)` into `http.Transport.DialContext` (or pre-check hosts with `urlguard.ResolveAndValidateIPs`), and wire `urlguard.SafeCheckRedirect()` into `http.Client.CheckRedirect` to enforce exact redirect hop limits (including `WithMaxRedirects(0)`), re-validate every hop, prevent HTTPS-to-HTTP downgrades, and strip `Authorization`/`Cookie`/`Proxy-Authorization` across cross-origin redirects.
- Use `recovery.Middleware(recovery.WithPanicHook(hook), recovery.WithErrorWriter(errWriter), recovery.WithDisableDefaultLog())` (or `httpmw.Recovery(httpmw.WithRecoveryErrorWriter(...))` / `ginmw.Recovery(ginmw.WithRecoveryErrorWriter(...))`) — all re-panic `http.ErrAbortHandler` immediately and avoid duplicate 500 writes once headers are committed.
- Use `idempotency.Middleware(store, idempotency.WithKeyScope(scopeFn), idempotency.WithMaxResponseBytes(1<<20))` to isolate idempotency keys per tenant/actor/endpoint and bound response capture; wire PostgreSQL persistence via the decoupled `idempotency/pgstore.New(pool)` adapter (`idempotency.NewPGStore` is deprecated since `v0.13.0`).
- Use `reverseproxy.New(reverseproxy.Config{...})` for minimal-footprint allowlisted `(Method, Path)` proxying with per-route `MaxBodyBytes`, per-route `circuitbreaker.Breaker`, strict header allowlisting, and SSE chunk flushing.
- Use `ginmw.EdgeCache(maxAge, swr)` / `ginmw.EdgeCacheWithConfig(ginmw.EdgeCacheConfig{...})` to emit CDN `Cache-Control` (`s-maxage`, `stale-while-revalidate`), strip legacy `Pragma`, merge `Vary` non-destructively, and clamp responses marked `no-store`.
- Use `tenantguard.RequireTenant(tenantguard.Config{Resolver: resolver})` (or `Checker: membershipChecker`) on `net/http` routes, or `ginmw.RequireTenant(ginmw.WithMembershipResolver(resolver), ginmw.WithPrincipalExtractor(...))` on Gin routes for fail-closed `400`/`403` cross-tenant & switched-tenant IDOR protection.
- Gate routes behind tenant-scoped feature flags with `httpmw.RequireFeature(flagKey, httpmw.FeatureGateConfig{...})` or `ginmw.RequireFeature(flagKey, ginmw.FeatureGateConfig{...})` (returning `403 {"error":{"code":"FEATURE_DISABLED","message":"..."}}`, fail-closed on errors unless `OnErrorFailOpen: true`, with optional `Bypass` and default `tenantguard.TenantIDFromContext` extraction).
- Enforce RFC 8693 impersonation safety policies with `httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{...})` or `ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{...})` (passing non-impersonated requests untouched, attaching `impersonation.WithSession`, emitting `X-Impersonation-Active: true` & `X-Impersonation-Mode`, and failing closed with `401 IMPERSONATION_EXPIRED` or `403 IMPERSONATION_BLOCKED`).
- Inspect programmatic SLI latency quantiles (`p50`/`p95`/`p99`) and error rates via `(*ginmw.MetricsTracker).Quantile(q)` and `(*ginmw.MetricsTracker).Snapshot()` (`MetricsSnapshot`), and enable Prometheus `go_goroutines` / `go_memstats_alloc_bytes` runtime gauges via `ginmw.WithRuntimeMetrics()`.
- Use `httpmw.Chain(...)` with `httpmw.Timeout(d, httpmw.WithTimeoutExemptPaths(...))` for lightweight stdlib `net/http` BFFs needing `RequestID`, `Logger`, `Recovery`, `REDMetrics`, `MetricsEndpoint`, `RequireTenant`, `RequireFeature`, `ImpersonationGuard`, `ETag`, `LoopbackGuard`, and `SSE` with zero Gin/pgx/OTel imports.
- Use `httpclient.NewInstrumented(tracer, totalTimeout, opts...)` backed by `httpclient.DefaultTransport()` for production-tuned connection pooling and timeouts; for untrusted outbound URLs, compose `tr := httpclient.DefaultTransport(); tr.DialContext = urlguard.SafeDialContext(&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second})` via `httpclient.WithTransport(tr)` and set `client.CheckRedirect = urlguard.SafeCheckRedirect()`.

## 4. Standardized JSON Envelopes, Safe URLs, RFC 6266 Filenames & Validation (`httputil` + `validation`)

- Return consistent JSON envelopes using `httputil.OK(w, data)`, `httputil.Created(w, data)`, `httputil.NoContent(w)`, and `httputil.ErrorFromDomain(w, err)`.
- Validate syntactic HTTP(S) URLs (UI links/dev callbacks) with `httputil.ValidateSafeURL(raw, httputil.URLOptions{...})`, `httputil.IsSafeHTTPURL`, and `httputil.IsSafeHTTPSURL` (for outbound SSRF blocking of private/metadata IPs and DNS rebinding, use `urlguard`); sanitize download headers with `httputil.SanitizeFilename` and `httputil.FormatContentDisposition`.
- Compile strict HTTPS preview CORS patterns with `httputil.HTTPSPreviewOriginPattern(hostPattern)` and enforce them via `httputil.CORS` / `ginmw.CORSWithConfig`.
- Format `validator/v10` errors into clean client field diagnostics using `validation.FormatErrors(err)`.

## 5. Cursor & Offset Pagination (`pagination`)

- Use `pagination.Parse(r)` and `pagination.NewTypedResponse(items, total, params)` for bounded offset pagination.
- Use `pagination.ParseCursor(r)`, `pagination.EncodeCursor`, `pagination.DecodeCursor`, and `pagination.NewTypedCursorResponse` for keyset cursor pagination on large tables.

## 6. Kubernetes Health Probes (`health`)

```go
h := health.New(health.WithChecker("db", func(ctx context.Context) error {
	return pool.Ping(ctx)
}))
r.GET("/healthz", gin.WrapF(health.LivenessHandler))
r.GET("/readyz", gin.WrapF(h.Handler))
```
