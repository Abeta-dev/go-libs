# httpmw

Unified standard-library `net/http` middleware suite providing full parity with `ginmw` while pulling **zero Gin, pgx, or OpenTelemetry dependencies** — built for lightweight stdlib BFFs and desktop `.dmg` services.

## Included Middlewares & Handlers

- **Composition & Error Strategy**: `Chain`, `Use`, `ErrorWriter`
- **Security & Loopback**: `SecurityHeaders`, `LoopbackGuard`, `LoopbackOnly` (`WithLoopbackOnlyStatus`, `WithLoopbackOnlyAllowForwarded`, `WithLoopbackOnlyErrorWriter`), `CORS`, `CORSWithConfig`, `LimitBody`, `LimitBodyDefault`, `LimitBodyAuth`
- **Performance, Caching & Deduplication**: `Compress`, `PrecompressedFileServer`, `PrecompressedFS`, `ETag`, `EdgeCache`, `EdgeCacheWithConfig`, `EdgeCacheConfig` (rejects incoming `Cookie` headers by default; opt-in `IgnoreRequestCookies`), `ShouldEdgeCacheResponse`, `ShouldEdgeCacheResponseWithConfig`, `Idempotency` (`IdempotencyStore`, `MemoryIdempotencyStore` — adapts `idempotency.MemoryStore`: locks expire after 30s and responses after 24h, expired records are evicted first and live locks never (`idempotency.ErrStoreFull` when they alone fill it), and the zero value uses the same defaults — `NewMemoryIdempotencyStore`, `MemoryIdempotencyOption`, `WithMemoryIdempotencyLockTTL`, `WithMemoryIdempotencyResponseTTL`, `WithIdempotencyHeaderName`, `WithIdempotencyEnforceHeader`, `WithIdempotencyKeyScope`, `WithIdempotencyMaxResponseBytes`, `WithIdempotencyMaxFingerprintBytes`, `WithIdempotencyErrorWriter` — pure stdlib, zero `pgx`)
- **Streaming**: `SSE`
- **Observability & Resilience**: `RequestID`, `Timeout` (`WithTimeoutExemptPaths`), `Logger` (`WithSkipPaths`, `WithRouteResolver`, `WithMinStatus`, `WithSlowThreshold`), `Recovery` (`WithRecoveryLogger`, `WithRecoveryErrorWriter`, `http.ErrAbortHandler` compliant & header-written guarded), `NewMetricsTracker` (`WithServiceName`, `WithRuntimeMetrics`, `WithSkipFunc`, `WithMetricsRouteResolver`, `MetricsSnapshot`, `Quantile`, `Snapshot`), `REDMetrics`, `MetricsEndpoint`, `RateLimit`, `GlobalRateLimit`, `AuthRateLimit`
- **Multi-Tenancy, Feature Gating, Impersonation & Authorization**: `RequireTenant` (`WithBypassRoles`, `WithMembershipChecker`, `WithMembershipResolver`, `WithPrincipalExtractor`, `WithTenantErrorWriter`), `WithTenantContext` / `TenantIDFromContext` (unified on `tenantguard`), `RequireFeature` (`FeatureGateConfig` with `ErrorWriter`), `ImpersonationGuard` (`ImpersonationGuardConfig` with `OnDeniedWriter`), `RequirePermission` / `RequirePermissionWithOptions`, `RequireAnyPermission` / `RequireAnyPermissionWithOptions` (`WithPermissionErrorWriter`)

## Usage

```go
guard, _ := loopbackguard.New()
handler := httpmw.Chain(
	mux,
	httpmw.RequestID(),
	httpmw.SecurityHeaders(securityheaders.WithDisableHSTS(), securityheaders.WithCacheControl("private, no-cache")),
	httpmw.LoopbackGuard(guard),
	httpmw.Compress(),
	httpmw.ETag(etag.WithAppVersion("1.0.0"), etag.WithIgnoreJSONKeys("cached_at_iso")),
	httpmw.REDMetrics(),
	httpmw.Logger(),
	httpmw.Recovery(),
)
```
