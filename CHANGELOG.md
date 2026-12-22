# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- `oauthstate`: Added replay-proof stateful single-use persistence (`StateStore`, `HashState`, `MemoryStateStore`, `NewMemoryStateStore`, `StoreOption`, `WithStoreClock`, `WithMaxEntries`, `DefaultMaxStoreEntries`, `ErrStateNotFound`, `ErrStoreFull`, `ErrEmptyState`, `ErrNilSealer`, `ErrNilStore`, plus `Save`, `Consume`, and `Len` with SHA-256 hashed keys, defensive payload cloning, lazy expiry pruning on write, buffer zeroization on overwrite/expiry, and strict capacity enforcement), `SealedStore` (`NewSealedStore`, `SealedStoreOption`, `WithStateBytes`, `WithStateRandReader`, `Issue`, `Consume`) combining AES-256-GCM state-hash-bound domain-separated AAD `Sealer` encryption with atomic single-use `StateStore` replay protection, idempotent precompiled-regex credential scrubbing via `RedactError` (scrubbing client secrets, access/refresh/ID tokens, authorization codes, PKCE verifiers, Authorization headers, Bearer/DPoP tokens, percent-encoded query secrets, and embedded URL userinfo credentials), and strict same-origin SPA callback redirect construction via `BuildSafeCallbackRedirect` (`ErrInvalidCallbackURL`, enforcing HTTPS or localhost/127.0.0.1 HTTP origins, RFC 1123 hostnames, fail-closed IPv6 literals, and clean UTF-8 relative paths rejecting protocol-relative URLs, backslashes, scheme injection, traversal segments, double percent-encoding, overlong UTF-8, BiDi/format/control characters, and query/fragment smuggling).
- `runtimesettings`: Added schema-typed writable `Registry` (`Kind`, `KindInt`, `KindFloat`, `KindBool`, `KindString`, `KindDuration`, `KindEnum`, `RedactedValue`, `Definition`, `Entry`, `WritableSource`, `WritableMapSource`, `NewWritableMapSource`, `NewRegistry`, `Validate`, `Set`, `Reset`, `Get`, `List`, `ErrNilStore`, `ErrUnknownKey`, `ErrInvalidDefinition`, `ErrInvalidValue`, `ErrReadOnlySource`) enforcing unique non-empty URL-safe keys (rejecting `.`/`..`, whitespace, control chars, and `/\?#%`), kind/exact-`int64`+`time.Duration` bounds/UTF-8+non-NUL string/enum validation, defensive schema cloning, immediate `*Store` invalidation and refresh on writes/resets, deterministic key-sorted listing, secret masking (`"***"` plus redacted enum options in views and errors), nil-receiver/nil-context fail-closed safety, and fail-closed read-only mode when no writer is supplied; added optional stdlib admin HTTP handler (`NewHTTPHandler`, `HTTPOption`, `WithActorFunc`, `WithMaxBodyBytes`, `DefaultMaxHTTPBodyBytes`) serving `GET /`, `GET /{key}`, bounded `PUT`/`PATCH /{key}` (`64 KiB` default cap, `application/json` `Content-Type` enforcement returning `415`, `DisallowUnknownFields`, trailing-token rejection), and `DELETE /{key}` with `RawPath` encoded-traversal rejection, upfront read-only `405` + `Allow: GET`, sanitized committed-write refresh-failure `500` responses, `Cache-Control: no-store`, and `X-Content-Type-Options: nosniff` while leaving authentication/RBAC to caller middleware.
- `fileguard`: Added `StripImageMetadata` and `ErrMalformedImage` for zero-dependency lossless JPEG and PNG binary container metadata stripping without pixel re-encoding — validating JPEG `SOF`/`SOS` framing, entropy scan `FF 00` byte stuffing and `RST0..RST7` markers, `EOI` with zero trailing bytes, and segment count bounds while applying a fail-closed APP allowlist preserving only `APP0` (`JFIF\x00`), `APP2` (`ICC_PROFILE\x00`), and `APP14` (`Adobe` color-transform blocks) and stripping `COM`, `APP1` (EXIF/GPS/XMP), non-ICC `APP2` (`MPF`/FPXR), `APP3`–`APP13`, non-Adobe `APP14`, and `APP15`; and verifying PNG chunk IEEE CRC-32 checksums, `IHDR`-first (13-byte) and consecutive `IDAT` structure, zero-length `IEND` at EOF, unknown critical chunk rejection, and chunk count bounds while preserving critical chunks (`IHDR`/`PLTE`/`IDAT`/`IEND`) and W3C safe rendering/color/APNG ancillary chunks (`iCCP`, `sRGB`, `gAMA`, `cHRM`, `sBIT`, `cICP`, `mDCV`, `cLLI`, `tRNS`, `bKGD`, `pHYs`, `sPLT`, `acTL`, `fcTL`, `fdAT`) and stripping all other ancillary chunks (`eXIf`, `tEXt`, `iTXt`, `zTXt`, `tIME`, `dSIG`, and private vendor metadata), returning an unchanged defensive copy with `stripped=false` for non-JPEG/PNG payloads and failing closed with `ErrEmptyPayload` or `ErrMalformedImage` on empty or malformed containers.
- `buildinfo`: Added `Info.HeaderValue` returning a sanitized, single-token, length-bounded (max 128 bytes) HTTP response header value suitable for `X-App-Version`, `X-API-Version`, and `X-Build-Version` (restricting tokens to RFC 9110 Section 5.6.2 `tchar` so whitespace, CR/LF/NUL/control bytes, non-ASCII/obs-text/BiDi bytes, and HTTP delimiters `;`, `,`, `"`, `\`, `:` are impossible; truncating on embedded CR/LF/NUL to discard injected lines; combining `<version>+<shortCommit>` when both are non-empty, distinct, and no `+`-delimited metadata segment already matches `shortCommit` or a prefix of `commit`; returning the single populated component when only one is present; and falling back to `"dev"` when both are blank).
- `configlayer`: Added `Int64Rule`, `ResolveInt64`, and `PolicyPositiveCap` (`"positive_cap"` in `MergePolicy.String`) for zero-allocation 64-bit layered integer resolution and monotonic positive-cap merging (where `0` represents unlimited / no cap, positive values `> 0` establish strict upper caps that downstream layers can tighten but never relax back to `0` or a larger value, equal ties preserve earlier layer provenance, and negative resolved values—including under negative `[Min, Max]` rule bounds—clamp to `0` with `Clamped` set to `true`), unified cleanly across `ResolveInt` and `ResolveInt64` via shared generic helpers.

## [0.19.0] - 2026-12-22

### Added
- `tokenmgr`: Added `Seed` to pre-populate the in-memory cache with already-persisted credentials without invoking `RefreshFunc` (respecting `WithMaxKeys` LRU eviction and `WithRefreshBefore` lead-window bounds while rejecting expired, older/equal-expiry, or in-flight keys) and `ForceRefresh` for atomic version-CAS stale-token invalidation and singleflight rotation returning a refreshed `Token`, a single-winner `rotated` indicator (`true` for exactly one surviving coalesced caller only when the refreshed token actually commits to the cache, suppressing `rotated=true` on concurrent `Invalidate`/`Clear`, error, or cancellation), and an error; hardened `Manager` methods to fail closed on nil/uninitialized receivers and `nil` contexts, and evicted stale proactive-window entries cleanly on `ForceRefresh`.
- `piimask`: Expanded `WithRedactContactLinks` contact-link detection to redact `wa.link/` short links and `chat.whatsapp.com/` invite URLs (with optional `http://`/`https://` scheme, case-insensitive matching, rune-aware boundary guards, backtick/brace wrapper preservation, bare `send`/fragment-only rejection, and trailing-punctuation preservation), and added `ScrubCategory` (`CategoryContactLink`, `CategoryEmail`, `CategoryNumericID`, `CategoryOTPOrSecret`, `CategoryPhone`, `CategoryTaxID`) plus `WithCategoryPlaceholder` for single-pass sentinel-isolated per-category replacement overrides that take precedence over global `WithPlaceholder` and default category placeholders in `ScrubText` / `ScrubTextWithOptions`.
- `sse`: Added strictly partitioned isolated silent-subscriber per-key quota pools (`WithMaxSilentPerKey` and per-subscribe `WithSilentMaxForKey`) so isolated silent observers (`WithSilent`) are counted and evicted strictly within their own pool without evicting or affecting non-silent or shared-pool subscribers (and vice versa, preserving backward-compatible shared-pool behavior when unset); added restart-safe monotonic event ID prefixes (`WithEventIDPrefix`, stripping all C0/C1/DEL control characters, Unicode line/paragraph separators, and surrounding whitespace to format `<prefix>-<seq>` under `WithMonotonicEventIDs`); and added deduplicated multi-key fan-out (`PublishToKeys`) using zero-alloc stack deduplication for small key slices and closed-hub short-circuiting so deliveries happen once per unique non-empty key while stamping a single shared monotonic event ID without burning sequences after `CloseAll`.
- `fileguard`: Added `WithAllowExternalOOXMLHyperlinks` (opt-in, default false, allowing external OOXML relationships only when the relationship type is a canonical OOXML hyperlink URI and the target is a strict `http://` or `https://` URL without userinfo, spaces, backslashes, or control characters while rejecting duplicate/namespaced relationship attributes, external templates, frames, subdocuments, OLE objects, and non-HTTP schemes), `WithAllowLegacyOLE2` (opt-in legacy OLE2 Compound File Binary magic-byte detection mapping to declared legacy Office media types when explicitly allowed via `WithAllowedMIMEs` or `WithAllowLegacyOLE2`), and `WithAllowLegacySingleByteCSV` (opt-in Latin-1/Windows-1252 printable single-byte text fallback without NUL bytes when the declared media type is `text/csv`), alongside `text/csv` compatibility with sniffed `text/plain`.
- `ratelimit`: Added `WithServerlessPlatformHeader` for serverless environments without static proxy CIDRs where the ingress platform unconditionally sets a client-IP header (strictly validating every comma-separated hop before extracting the leftmost IP, enforcing trusted-proxy checks if combined with `WithTrustedProxies`, supporting deterministic last-option-wins precedence with `WithTrustedPlatformHeader`, rejecting duplicate header lines, and failing closed to the direct peer address on blank/invalid header names or missing/malformed values); added `MaxKeysSetter` (`SetMaxKeys`) implemented by `TokenBucketLimiter` and `SlidingWindowLimiter` with nil-receiver safety; aligned HTTP 429 JSON error responses with `Content-Type: application/json; charset=utf-8` and `X-Content-Type-Options: nosniff`.
- `impersonation`: Added `BlockedMethodPathMatcher` on `Policy` (copied in `ResolvePolicy` and evaluated in `EvaluateRequest` with uppercased method and normalized lowercase path) for method-scoped hard blocks that apply even in `ModeFull`.

### Security
- `fileguard`: Hardened `Verify` archive inspection to canonicalize ZIP entry paths with full Unicode simple case-folding, reject exact, case-folded, path-normalized, and implicit-directory-vs-file duplicate archive entries with `ErrUnsafeContent`, reject directory entries carrying non-empty payloads and exclude directory entries from OOXML MIME/XML identification, reject root `.` / `./` paths with `ErrPathTraversal`, and strip trailing dots/spaces when screening dangerous executable archive extensions.
- `stringutil`: Fixed zero-masking PII leaks and log-injection vectors in `MaskEmail` and `MaskPhone` — `MaskEmail` now masks 1-rune local parts as `"*@domain"` and 2-rune local parts as `"<r1>*@domain"` (preserving `"<r1><r2>***@domain"` for 3+ runes), rejects missing domains and inputs containing internal whitespace or control characters in local/domain parts as `"**@**"`, trims surrounding/adjacent whitespace, and returns `""` for empty or whitespace-only inputs; `MaskPhone` now counts actual Unicode digits (`unicode.IsDigit`), returns `"****"` whenever 4 or fewer digits are present (including formatted inputs such as `"-1234"`, `"+-1234"`, `"12-34"`, `"(1234)"`, `"tel: 1234"`, and non-digit text), preserves a leading `'+'` and emits only masked digits plus the last 4 digits for longer numbers (preventing CRLF/control-character log injection and non-digit leakage), and returns `""` for empty or whitespace-only inputs.
- `ratelimit`: Hardened `WithTrustedPlatformHeader` to fail closed to the direct peer address when given a blank or invalid header name instead of falling back to forwarded headers.
- `loopbackguard`: Hardened `WithExemptPaths` path matching in `Guard` by normalizing exempt prefixes and request paths with `path.Clean`, rejecting traversal segments (`..`), multi-level percent-encoded escapes in `RawPath`, backslashes, control bytes, and empty paths (including preventing malformed traversal prefixes from collapsing to `/`), enforcing segment-boundary matching so `/health` exempts only `/health` and `/health/*` (never `/health-admin`, `/health/../admin`, or `/admin/../health`), and emitting `X-Content-Type-Options: nosniff` on 403 JSON responses.
- `telemetry/otlp`: Hardened `WithEndpoint` and environment endpoint resolution to reject explicit cleartext `http://` non-loopback collector URLs (and zoned IPv6 loopback literals) with `ErrInvalidConfig` unless `WithInsecure` (or the corresponding insecure environment variable) is explicitly enabled, while continuing to allow loopback addresses (`localhost`, `127.0.0.0/8`, `::1`).

### Changed
- **Behaviour (`stringutil.MaskEmail`, `stringutil.MaskPhone`)**: Empty and whitespace-only inputs now return `""` instead of `"**@**"` / `"****"`, 1- and 2-rune email local parts (`"a@example.com"`, `"ab@example.com"`) now return `"*@example.com"` / `"a*@example.com"` instead of passing through unmasked, malformed emails containing internal whitespace or control characters return `"**@**"`, and phone inputs with 4 or fewer digits (`"1234"`, `"+1234"`, `"-1234"`, `"12-34"`, non-digit strings) now return `"****"` while longer formatted numbers emit only the leading `'+'`, masked digit stars, and the last 4 digits.

### Fixed
- `fileguard`: Refined active-markup scanning in `Verify` so innocent math and prose expressions (such as `<a + b` or `<math` without tag structure) no longer false-positive on plain-text and CSV uploads while continuing to block `<?xml-stylesheet`, `<foreignObject>`, boolean-attribute and leading-token HTML5 tags (`<style scoped>`, `<details open>`, `<meta "" http-equiv=...>`), and permitted benign `<?xml` declarations inside bounded, strictly validated ISO 16684-1 XMP metadata packets (`<?xpacket` with `<x:xmpmeta`, `adobe:ns:meta/`, whitespace-only post-`</x:xmpmeta>` padding, and zero forbidden XML C0 control bytes) embedded in verified binary images and PDFs while continuing to block bare `<?xml` polyglots, unclosed or malformed XMP packets, XXE `<!entity` / `<!doctype` declarations, active HTML/SVG/script tags, `xlink:href`, dangerous URI schemes, and inline event handlers.
- `ratelimit`: Wired `WithMaxKeys` through `NewWithLimiterOptions` via `MaxKeysSetter` so key-cardinality caps apply to `TokenBucketLimiter` and `SlidingWindowLimiter` instances passed to middleware builders instead of silently no-oping.
- `ginmw`: Ensured `RateLimitWithLimiterOptions` applies `ratelimit.WithMaxKeys` (via `ratelimit.MaxKeysSetter`) and supports `ratelimit.WithServerlessPlatformHeader`.
- `impersonation`: Evaluated strictly deeper `AllowedReadOnlyPostPaths` routes whose pattern literally names every segment of the deepest matched `BlockedPathPrefixes` entry without being shadowed while keeping wildcard routes, exact prefix matches, non-allowlisted paths, other methods, `BlockedPathSuffixes`, `BlockedPathMatcher`, and `BlockedMethodPathMatcher` blocked.
- `httputil`: Fixed `DecodeJSON` and `DecodeOptionalJSON` invalid-payload classification when `DecodeJSONOptions` sets `RejectNull` so payloads such as `null {}` or `null garbage` return `ErrTrailingData` or `ErrInvalidJSON` instead of `ErrNullBody`.
- `telemetry/otlp`: Updated `Provider` `ForceFlush` and `Shutdown` to execute trace and metric pipelines concurrently and join errors via `errors.Join`, preventing a stalled trace exporter from starving metric flushing or teardown.

### Documentation
- **Release `v0.19.0` Security Hardening, Ergonomic Features, CodeGraph & Grounding Sync**: Synchronized `v0.19.0` (root module + dual-tag standalone submodule `telemetry/otlp/v0.19.0`) across `CHANGELOG.md` (`#82`–`#87`), `README.md`, `AGENTS.md`, `SECURITY.md` (`0.19.x` active series), `TESTING_PARAMETERS.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/CODEGRAPH.md` (64 root packages / 51 Depth-0 leaves / 58 minimal-footprint leaves / 1579 root AST symbols + 31 `telemetry/otlp` exported symbols), `docs/index.html`, `llms.txt` / `docs/llms.txt`, `skills/*/SKILL.md`, `telemetry/README.md`, `telemetry/otlp/README.md`, `.github/workflows/release.yml`, and `.github` agent instructions.

## [0.18.0] - 2026-12-21

### Security
- `ratelimit`: Scaled `SlidingWindowLimiter` and `TokenBucketLimiter` idle GC timeouts to `max(5m, 2*window)` and `max(5m, capacity*refillRate)` (overflow-clamped) and guarded token-bucket eviction until full refill so active multi-minute/hourly windows cannot be reset mid-window; guarded `TokenBucketLimiter` refill and `Remaining` against backward clock skew (never returning negative remaining tokens) and signed-`int` / `int64` duration overflow; fixed `ParseCIDRorIP` on single IPv4-mapped IPv6 addresses (e.g., `::ffff:10.0.0.1`) via `netip.ParseAddr` + `Unmap()` while rejecting IPv6 zone IDs so mapped single IPs produce canonical `/32` masks instead of `::/32`; hardened `WithTrustedPlatformHeader` and `X-Real-IP` single-IP header parsing via strict `netip.ParseAddr`/`ParseAddrPort` (rejecting multi-brackets, invalid ports, and zone IDs); guarded `NewWithLimiter` / `NewWithLimiterOptions` against nil `Limiter` panics (fail-closed HTTP 429).
- `revocation`: Tracked lookup-start cache-insertion timestamps in `Checker` so `IsSubjectRevokedBefore` only serves cached non-revoked decisions within `WithNegativeTTL` (and immediately re-queries `SubjectRevocationStore` when `WithNegativeTTL(0)` is configured) and slow backend RPCs cannot extend negative-TTL staleness beyond the configured TTL; prevented `MemoryBackend.Revoke`, `MemoryBackend.RevokeSubjectAt`, and `Checker` cache updates from shortening or deleting an active longer revocation when given an earlier or already-expired expiry.
- `fileguard`: Hardened `Verify` active-markup detection with ASCII and non-ASCII UTF-8 XML namespace-prefix stripping (`svg:script`, `xhtml:svg`, `é:svg`), expanded active HTML5/SVG tags (`textarea`, `select`, `a`, `dialog`, `template`, `animate`, `set`), quote-state-independent inline `on[a-z]+=` event-handler detection inside tags, WHATWG control-whitespace-aware scheme matching (`java\tscript:`, `vb\tscript:`, `data:`), and expanded dangerous `data:` URI blocking (`text/html`, `image/svg+xml`, `application/xhtml+xml`, `text/javascript`, `application/javascript`, `text/xml`, `application/xml`); replaced raw byte scanning of OOXML `[Content_Types].xml` and `*.rels` with bounded `encoding/xml` decoding supporting UTF-16 BOM/encoding and XML entities while rejecting `vbaProject`, `activeX`, `oleObject`, `macrosheet`, XML directives (including in `[Content_Types].xml` even when `WithAllowMacros(true)` is set), relative drive-letter ZipSlip (`./C:/...`), and `TargetMode="External"` relationships; pre-bounded archive inflation by the configured compression-ratio ceiling to stop ratio zip-bombs before buffering XML; made empty/blank `WithAllowedMIMEs` fail closed (`ErrUnsupportedType`); added polyglot active-markup screening (including `<img>`/`<body>` and control-whitespace schemes) for binary-magic image/PDF uploads.
- `jwks`: Isolated `Resolver` cache entries by `(jwksURL, kid)` to eliminate cross-issuer cache poisoning, moved HTTP JWKS fetches outside the cache mutex with panic-safe `defer` cleanup for per-URL in-flight deduplication and a 30s unknown-`kid` refresh cooldown so unknown-`kid` floods cannot block cached reads or deadlock waiters, enforced RFC 7517/7518 `use` (`""`/`"sig"`) and `alg` (`""`/`"ES256"`) filtering alongside strict 32-byte coordinate lengths and `ECDH()` curve validation on EC P-256 keys, and prevented duplicate empty-`kid` keys from falsely promoting to `soleKey`.
- `httpmw`: Hardened `ShouldEdgeCacheResponse` and `EdgeCache` / `EdgeCacheWithConfig` to clamp requests carrying any non-blank Cookie or Proxy-Authorization header and responses emitting wildcard Vary to `Cache-Control: no-store` by default (preventing shared CDN caching of authenticated or uncacheable responses), with explicit opt-in `IgnoreRequestCookies` on `EdgeCacheConfig` and `ShouldEdgeCacheResponseWithConfig`; removed `http.ResponseWriter` embedding from `edgeCacheResponseWriter` so `io.Copy` / `http.ServeContent` cannot bypass `WriteHeader` via promoted `io.ReaderFrom`.
- `ginmw`: Propagated `EdgeCacheConfig` (including default Cookie, Proxy-Authorization, and wildcard Vary rejection plus opt-in request-cookie bypass via `httpmw.EdgeCacheConfig`) through `EdgeCache` / `EdgeCacheWithConfig`, and inherited fail-closed nil-limiter handling in `RateLimitWithLimiter` / `RateLimitWithLimiterOptions`.
- `impersonation`: Lowercased `NormalizePath` output before invoking `Policy.BlockedPathMatcher` in `EvaluateRequest` to eliminate case-sensitivity bypasses (e.g., `/API/v1/admin`).
- **CI Governance**: Hardened `.github/workflows/module-agent-review.yml` so `github-actions[bot]` withholds `--approve`, dismisses stale bot approvals, posts a `⏸️ HOLD — Unresolved Review Findings` comment review, and fails the job whenever unresolved non-outdated review threads, unaddressed blocking reviews on HEAD, or active non-bot `CHANGES_REQUESTED` reviews exist; strengthened `scripts/module_agent_review.sh` with a changed-files naming & brand hygiene gate.

### Added
- `fieldcrypto`: Added `WithBlindIndexEmptyPassthrough` so callers can independently control whether empty (post-normalized) inputs to `BlindIndex` pass through as `""` or compute deterministic HMAC-SHA256 digests (`WithEmptyPassthrough(true)` paired with `WithBlindIndexEmptyPassthrough(false)` preserves empty-string passthrough on `Encrypt`/`Decrypt` while still hashing empty inputs in `BlindIndex` and verifying them via `VerifyBlindIndex`; leaving `WithBlindIndexEmptyPassthrough` unset inherits `WithEmptyPassthrough` for full backward compatibility).
- `ratelimit`: Added `RealIPStrict` and `StrictRealIPOptions` for fail-closed client IP extraction that always ignores `X-Real-IP`, enforces strict right-to-left `X-Forwarded-For` suffix traversal (`WithStrictXFFSuffix` + `WithIgnoreXRealIP`), and returns canonical `ExtractIP` of `r.RemoteAddr` when trusted proxies are empty or the direct peer is untrusted; documented why untrusted-header deployments behind reverse proxies should prefer `RealIPStrict` over backward-compatible `RealIP`; added `WithTrustedPlatformHeader` to resolve client IPs exclusively from an edge-overwritten platform header (such as `CF-Connecting-IP` or `X-Vercel-Forwarded-For`) only when the direct TCP peer matches an explicitly configured trusted proxy range, failing closed to `RemoteAddr` on missing, malformed, or duplicate headers.
- `httputil`: Added stdlib-only bounded JSON request decoders `DecodeJSON`, `DecodeOptionalJSON`, `DecodeJSONOptions`, `DefaultMaxJSONBodyBytes` (`1 << 20`), and sentinel errors `ErrEmptyBody`, `ErrBodyTooLarge`, `ErrUnknownField`, `ErrNullBody`, `ErrTrailingData`, and `ErrInvalidJSON`, safely handling nil requests/bodies, `http.NoBody`, chunked and HTTP/2 requests (`r.ContentLength == -1`) with empty or JSON-whitespace-only bodies, `http.MaxBytesReader` limits, unknown-field rejection, optional top-level null rejection, trailing tokens, and malformed payloads while preserving Depth-0 stdlib-only leaf isolation.
- `httpmw`: Added `ShouldEdgeCacheResponseWithConfig` and `EdgeCacheConfig.IgnoreRequestCookies` for explicit opt-in shared caching on strictly anonymous cookie-carrying routes.

### Fixed
- `tokenmgr`: Released the internal mutex before invoking the `InvalidateIf` predicate and guarded deletion with a per-entry version CAS, preventing re-entrant callback deadlocks and protecting concurrent refreshes from stale deletion.
- `telemetry/otlp`: Treated whitespace-only `WithEndpoint` values as unset so `OTEL_EXPORTER_OTLP_ENDPOINT` and signal-specific endpoint environment variable fallbacks remain active.

### Documentation
- **Release `v0.18.0` Security Hardening, Fuzzing, CodeGraph & Grounding Sync**: Wired `FuzzDecodeJSON` into `.github/workflows/ci.yml` alongside extended `FuzzRealIP` strict-mode invariants; regenerated `docs/CODEGRAPH.md` (64 root packages / 51 Depth-0 leaves / 58 minimal-footprint leaves / 1558 root AST symbols + 31 `telemetry/otlp` exported symbols) and synchronized `AGENTS.md`, `README.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `llms.txt` / `docs/llms.txt`, `docs/index.html`, `skills/*/SKILL.md`, package READMEs, `docs_truth_test.go`, and `.github` agent instructions.

## [0.17.0] - 2026-12-19

### Added
- `telemetry/otlp`: Added optional standalone OTLP/HTTP bootstrap submodule (`ErrInvalidConfig`, `Option`, `WithServiceName`, `WithServiceVersion`, `WithEnvironment`, `WithResourceAttributes`, `WithEndpoint`, `WithInsecure`, `WithHeaders`, `WithTimeout`, `WithCompression`, `WithGzip`, `WithTLSConfig`, `WithHTTPClient`, `WithPropagator`, `WithSampler`, `WithMetricInterval`, `WithEnvLookup`, `WithSpanExporter`, `WithMetricReader`, `Provider`, `New`, `Init`, `TracerProvider`, `MeterProvider`, `Propagator`, `TracesEnabled`, `MetricsEnabled`, `Enabled`, `ForceFlush`, `Shutdown`) in its own `telemetry/otlp/go.mod` (`go.opentelemetry.io/otel` `v1.48.0`, `golang.org/x/net` `v0.64.0`, `golang.org/x/sys` `v0.51.0`, `golang.org/x/text` `v0.45.0`, zero `replace` directives, zero coupling to root `go.mod`). Configures traces and metrics from standard `OTEL_*` environment variables (including signal-specific `OTEL_EXPORTER_OTLP_[TRACES_|METRICS_]INSECURE`) with explicit option overrides, nil-receiver safety on all `*Provider` methods, `ForceFlush(ctx)`, idempotent concurrent-safe `Shutdown(ctx)` joining errors with `errors.Join`, and `100.0%` statement coverage.

### Security
- `telemetry/otlp`: Redacted raw header values and endpoint userinfo from all `ErrInvalidConfig` errors (reporting only exact env var name, 1-based entry index, and validated key name), rejected URL userinfo, empty hostnames, fragments, and control characters fail-closed, canonicalized and validated RFC 7230 header names and CRLF/NUL/control header values deterministically via `http.CanonicalHeaderKey` (eliminating env-vs-option auth token collision), sealed `WithEnvLookup` 100% hermetically against real `os.Environ()` headers/compression/protocol/timeout/resource-attribute leaks, rejected `NaN`/`±Inf` in `OTEL_TRACES_SAMPLER_ARG` and `int64` duration overflow in `parseMillis`, evaluated `OTEL_SDK_DISABLED=true` unconditionally before other env parsing, and used a detached 5s timeout (`context.WithoutCancel`) for partial-init trace rollback.

### Documentation
- **Release `v0.17.0` Multi-Module Release, Supply-Chain, CI & Grounding Sync**: Extended `.github/workflows/release.yml`, `scripts/verify_release.sh`, `scripts/test_release_workflow.sh`, and `scripts/test_release_scripts.sh` for dual-tag releases (`vX.Y.Z` + `telemetry/otlp/vX.Y.Z`) and `telemetry/otlp` verification; wired `telemetry/otlp` into `.github/workflows/ci.yml` (`golangci-lint`, `go mod verify`, `go vet`, `-race`, `100.0%` coverage, `govulncheck`, CycloneDX SBOM), `.github/workflows/codeql.yml` (manual multi-module build), `.github/workflows/nightly.yml` (`-race -count=10`), `scripts/check_coverage.sh`, `scripts/module_agent_review.sh`, `scripts/check_version.sh` (including `telemetry/README.md` & `telemetry/otlp/README.md`), `.github/module-agents.json`, `.github/dependabot.yml`, `.github/CODEOWNERS`, and `Makefile`; regenerated `docs/CODEGRAPH.md` (64 root packages / 51 Depth-0 leaves / 58 minimal-footprint leaves / 1543 root AST symbols + 31 `telemetry/otlp` exported symbols) and synchronized `AGENTS.md`, `README.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `llms.txt` / `docs/llms.txt`, `docs/index.html`, `skills/*/SKILL.md`, `docs_truth_test.go`, and `.github` agent instructions.

## [0.16.0] - 2026-12-18

### Security
- `ginmw`: `RateLimitWithLimiter` now keys by the direct TCP peer (`ratelimit.DefaultKeyFunc`) instead of gin's `c.ClientIP()`. gin trusts every proxy unless `Engine.SetTrustedProxies` is called, so a client could rotate `X-Forwarded-For` / `X-Real-IP` to mint a fresh bucket per request. Forwarded headers are now honoured only when an explicit trusted-proxy range is configured via `RateLimitWithLimiterOptions`, `GlobalRateLimitWithOptions`, or `AuthRateLimitWithOptions` with `ratelimit.WithTrustedProxies`.
- `ratelimit`: Canonicalized `ExtractIP` via `netip.ParseAddr` + `Unmap()` so IPv4-mapped IPv6 (`::ffff:203.0.113.9` -> `203.0.113.9`) and non-canonical IPv6 spellings (`2001:0db8::0001`, `2001:DB8::1` -> `2001:db8::1`) never split into separate rate-limit buckets, and added opt-in `WithIPv6PrefixMask` (e.g., `/64`) to prevent IPv6 host-bit rotation bypass.

### Added
- `ginmw`: Added `GlobalRateLimitWithOptions`, `AuthRateLimitWithOptions`, `RateLimitWithLimiterOptions`, and `LegacyClientIPKeyFunc` so Gin services can configure trusted proxies (`ratelimit.WithTrustedProxies`, `ratelimit.WithIgnoreXRealIP`, `ratelimit.WithStrictXFFSuffix`, `ratelimit.WithIPv6PrefixMask`, `ratelimit.WithMaxKeys`) and full `ratelimit.Option` behavior, or explicitly keep the legacy `c.ClientIP()` key during the deprecation window.
- `ratelimit`: Added `WithIPv6PrefixMask` to mask resolved IPv6 client addresses to their `/bits` network prefix (valid `1..128`, leaving IPv4 and non-IP endpoints untouched).
- `idempotency`: Added Depth-0 `DefaultTableName`, `DefaultLockTTL`, and `DefaultResponseTTL` in a pgx-free `defaults.go` (relocated, unchanged values) so `idempotency` stays importable without PostgreSQL drivers.
- `urlguard`: Added end-to-end `http.Client` redirect-budget tests and an `ExampleSafeCheckRedirect_hopSemantics` example pinning exact `WithMaxRedirects` semantics (see Changed).

### Fixed
- `ginmw`: Unified `RateLimitWithLimiter` and `RateLimitWithLimiterOptions` onto `ratelimit.NewWithLimiterOptions` so all `ratelimit.Option` settings (`ratelimit.WithKeyFunc`, `ratelimit.WithOnLimitHandler`, `ratelimit.WithLimitHeaders`, `ratelimit.WithMetrics`, `ratelimit.WithClock`, `ratelimit.WithIPv6PrefixMask`) take effect without silent drops, replacing the duplicated handler loop (eliminating hardcoded `Retry-After: 1`, missing `RateLimit-Limit`/`RateLimit-Reset` headers, and the two-step `ratelimit.Limiter` allow/remaining TOCTOU double-lock).

### Changed
- **Behaviour (`urlguard.SafeCheckRedirect`, documented retroactively for v0.13.0)**: `WithMaxRedirects(N)` allows exactly `N` redirect hops and blocks hop `N+1` with `ErrTooManyRedirects`. Through v0.12.x the guard compared `len(via) >= N`, so only `N-1` hops passed and the `N`th hop was rejected (with the default budget of `10`, only 9 hops passed); the v0.13.0 fix compares `len(via) > N`, so an `N`-hop chain now succeeds. Example: with `WithMaxRedirects(3)`, a 3-hop chain succeeds and a 4-hop chain fails (default `DefaultMaxRedirects` is `10`: 10 hops pass, the 11th fails). `WithMaxRedirects(0)` rejects the first redirect. **Migration**: update SSRF regression tests that asserted a rejected `N`-hop chain to expect success, and assert on a chain of `N+1` hops for the rejection case. Tests: `TestSafeCheckRedirect_MaxRedirectsSemantics` and `TestSafeCheckRedirect_DefaultAllowsTenHops`.
- **Behaviour (`ginmw.RateLimitWithLimiter` default key)**: see Security. **Migration**: behind a reverse proxy (Caddy, nginx, a load balancer) pass `RateLimitWithLimiterOptions(limiter, ratelimit.WithTrustedProxies("<proxy CIDR>"), ratelimit.WithStrictXFFSuffix(), ratelimit.WithIgnoreXRealIP(), ratelimit.WithIPv6PrefixMask(64))` (and `ratelimit.WithMaxKeys(100_000)` on `GlobalRateLimitWithOptions` / `AuthRateLimitWithOptions` or the underlying limiter to bound memory), otherwise every client shares the proxy's bucket. To restore the old keying temporarily pass `LegacyClientIPKeyFunc` as the key function.
- `ratelimit`: Documented that `New`, `NewGlobal`, `NewAuth`, `NewWithLimiter`, `NewWithLimiterOptions`, and `DefaultKeyFunc` ignore `X-Forwarded-For` / `X-Real-IP` unless a trusted-proxy option is supplied, canonicalized `ExtractIP` (IPv4-mapped IPv6 + IPv6 forms), and pinned the contract with Gin-level spoofing and normalization tests.

### Deprecated
- `ginmw`: Deprecated `LegacyClientIPKeyFunc` since `v0.16.0` (remove in `>= v0.18.0`); use `RateLimitWithLimiterOptions` with `ratelimit.WithTrustedProxies`.

### Removed
- **`idempotency` PostgreSQL helpers**: Removed the root PostgreSQL store (`PGStore`, `NewPGStore`, `PGOption`, `WithPGLockTTL`, `WithPGResponseTTL`, `WithPGTableName`, `IdempotencySchemaDDL`) that were deprecated since `v0.13.0` with removal scheduled for `>= v0.15.0`. `idempotency` now imports nothing outside the standard library, so it is a Depth-0 pure leaf and no longer pulls `pgx/v5` or `db`. **Migration**: import `github.com/abeta-dev/go-libs/idempotency/pgstore` and replace `idempotency.NewPGStore(pool, idempotency.WithPGLockTTL(d), ...)` with `pgstore.New(pool, pgstore.WithLockTTL(d), ...)`, `idempotency.WithPGResponseTTL` with `pgstore.WithResponseTTL`, `idempotency.WithPGTableName` with `pgstore.WithTableName`, and `idempotency.IdempotencySchemaDDL` with `pgstore.SchemaDDL`. The table schema, SQL, lock/reclaim semantics, and `idempotency.Store` contract are unchanged, so existing tables and in-flight keys keep working.

### Documentation
- **Release `v0.16.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 64 packages (51 Depth-0 pure leaves, 58 minimal-footprint leaves, 1543 exported AST symbols), added `idempotency` to both `check_leaf_imports.sh` gates and `.github/module-agents.json`, restored `0.15.x` Maintenance coverage in `SECURITY.md`, and synchronized `AGENTS.md`, `README.md`, `TESTING_PARAMETERS.md`, `docs/VERSIONING.md`, `llms.txt` / `docs/llms.txt`, the docs portal, `skills/*/SKILL.md`, and `.github` agent instructions.

## [0.15.0] - 2026-12-17

### Security
- `fileguard`: Added `DefaultMaxPayloadBytes`, `DefaultMaxZipEntries`, `DefaultMaxUncompressedBytes`, `DefaultMaxCompressionRatio`, `ErrEmptyPayload`, `ErrPayloadTooLarge`, `ErrUnsafeContent`, `ErrZipBomb`, `ErrMacroDetected`, `ErrPathTraversal`, `ErrMIMEMismatch`, `ErrUnsupportedType`, `Result`, `Option`, `WithMaxPayloadBytes`, `WithMaxZipEntries`, `WithMaxUncompressedBytes`, `WithMaxCompressionRatio`, `WithAllowedMIMEs`, `WithRequireDeclaredMatch`, `WithAllowMacros`, `Verifier`, `New`, and `Verify` for zero-dependency deep upload content verification (magic-byte sniffing, full-payload zero-alloc active SVG/HTML/XML/script masquerade blocking, ZIP/OOXML zip-bomb & ZipSlip/ZipSymlink path-traversal enforcement, and VBA/XLM/OLE/ActiveX/executable macro rejection).
- `oauthstate`: Added `KeySize`, `PKCEMethodS256`, `DefaultPKCEVerifierBytes`, `DefaultStateBytes`, `MinStateBytes`, `MaxStateBytes`, `DefaultTTL`, `ErrInvalidKey`, `ErrInvalidToken`, `ErrExpiredToken`, `ErrInvalidTTL`, `ErrInvalidStateSize`, `PKCEPair`, `GeneratePKCE`, `GeneratePKCEFromReader`, `ComputePKCEChallenge`, `VerifyPKCE`, `GenerateState`, `GenerateStateFromReader`, `Option`, `WithTTL`, `WithNowFunc`, `WithRandReader`, `WithMaxClockSkew`, `Sealer`, `NewSealer`, `Seal`, `SealWithTTL`, `Open`, `ErrorClass`, `ErrorClassPermanent`, `ErrorClassTransient`, `ErrorClassUnknown`, `ClassifyOAuthError`, and `IsPermanentOAuthError` for zero-dependency OAuth 2.0 / OIDC CSRF state, RFC 7636 PKCE, AES-256-GCM AAD-bound sealed tokens, and permanent-vs-transient error classification.
- `revocation`: Added `Kind`, `KindToken`, `KindSubject`, `DefaultPositiveTTL`, `DefaultNegativeTTL`, `DefaultMaxEntries`, `ErrNilBackend`, `ErrEmptyKey`, `ErrInvalidKind`, `Backend`, `SubjectRevocationStore`, `MemoryOption`, `WithMemoryClock`, `WithMemoryPruneThreshold`, `MemoryBackend`, `NewMemoryBackend`, `PruneExpired`, `Len`, `Option`, `WithPositiveTTL`, `WithNegativeTTL`, `WithTokenNegativeTTL`, `WithMaxEntries`, `WithFailOpen`, `WithClock`, `WithOnBackendError`, `Checker`, `NewChecker`, `IsTokenRevoked`, `IsSubjectRevokedBefore`, `RevokeToken`, `RevokeSubject`, `Invalidate`, `Clear`, and `CacheLen` for zero-dependency fail-closed positive+negative cached JTI and subject revocation checking backed by a generation-guarded bounded LRU cache.

### Added
- `tokenmgr`: Added `DefaultMaxKeys`, `ErrNilRefreshFunc`, `ErrInvalidExpiry`, `Token`, `RefreshFunc`, `Option`, `WithRefreshBefore`, `WithMaxKeys`, `WithClock`, `Manager`, `New`, `Get`, `Invalidate`, `InvalidateIf`, `Len`, and `Clear` for zero-dependency generic per-key anti-stampede proactive token refresh management with context-cancelable singleflight waits, panic isolation, CAS invalidation safety, short-TTL lead clamping, and LRU bounds.
- `batcher`: Added `DefaultFlushSize`, `DefaultFlushInterval`, `DefaultMaxBuffer`, `DefaultFlushTimeout`, `ErrNilFlushFunc`, `ErrClosed`, `ErrBufferFull`, `OverflowPolicy`, `Block`, `DropNewest`, `DropOldest`, `FlushFunc`, `Stats`, `Option`, `WithFlushSize`, `WithFlushInterval`, `WithMaxBuffer`, `WithOverflowPolicy`, `WithFlushTimeout`, `WithOnError`, `WithClock`, `WithTicker`, `Batcher`, `New`, `Enqueue`, `Flush`, `Close`, and `Len` for zero-dependency generic bounded asynchronous event batching with O(1) ring buffering, panic isolation, starvation-free draining, and graceful shutdown draining.
- `runtimesettings`: Added `DefaultTTL`, `DefaultLoadTimeout`, `DefaultErrorBackoff`, `ErrNilSource`, `Source`, `FuncSource`, `MapSource`, `NewMapSource`, `Option`, `WithTTL`, `WithLoadTimeout`, `WithErrorBackoff`, `WithClock`, `WithOnError`, `WithInitial`, `Store`, `New`, `Refresh`, `Invalidate`, `Snapshot`, `Int`, `Float64`, `Duration`, `Bool`, and `String` for zero-dependency TTL-cached singleflight-reloaded runtime settings with fail-safe last-known-good fallback, failure backoff, and clamped typed accessors.
- `idgen`: Added `DefaultEntropyBytes`, `MinEntropyBytes`, `MaxEntropyBytes`, `DefaultSeparator`, `ErrInvalidPrefix`, `ErrInvalidEntropy`, `ErrInvalidSeparator`, `ErrInvalidAlphabet`, `ErrNilGenerator`, `Alphabet`, `AlphabetBase62`, `AlphabetBase32`, `AlphabetBase64URL`, `AlphabetHex`, `Option`, `WithEntropyBytes`, `WithAlphabet`, `WithSeparator`, `WithReader`, `Generator`, `NewGenerator`, `New`, `MustNew`, `Validate`, and `Split` for zero-dependency cryptographically random prefixed public identifier generation (stack-allocated Base62) and bounded validation.
- `buildinfo`: Added `Info`, `Current`, `Merge`, `ShortCommit`, `AppVersion`, `Map`, and `AnyMap` for zero-dependency process build metadata extraction from `runtime/debug.ReadBuildInfo`, linker-flag override merging, and flat map adapters for health endpoints and metrics.
- `cryptoutil`: Added `SignHMACSHA256Base64`, `VerifyHMACSHA256Base64`, `MinSigningSecretLength`, `ErrEmptySigningSecret`, `ErrWeakSigningSecret`, `ErrSignedTokenCodecClosed`, `ErrInvalidSignedToken`, `ErrExpiredSignedToken`, `ErrInvalidTokenTTL`, `ErrInvalidTokenPrefix`, `SignedTokenOption`, `WithClock`, `WithTokenPrefix`, `WithTokenClockSkew`, `SignedTokenCodec`, `NewSignedTokenCodec`, `Close`, `Sign`, and `Verify` for constant-time Base64 HMAC-SHA256 webhooks and domain-separated compact expiring signed JSON tokens with fail-closed key zeroization.
- `csvimport`: Added `Option`, `WithMaxBytes`, `WithMaxRows`, `WithMaxColumns`, `WithSkipBlankRows`, `WithComma`, `WithLazyQuotes`, `WithTruncateOnRowLimit`, `ParseWithOptions`, `LazyQuotes`, `TruncateOnRowLimit`, and `Truncated` for bare-quote leniency, multi-column leading blank-row skipping, and clean partial-row truncation metadata.
- `piimask`: Added `WithPlaceholder`, `WithRedactContactLinks`, and `ScrubTextWithOptions` for sentinel-protected custom redaction placeholders and opt-in `mailto:`, `tel:`, `wa.me/`, and `t.me/` direct contact link scrubbing.
- `env`: Added `Float64`, `Slice`, `ErrInvalidDotEnvLine`, `ErrDotEnvTooLarge`, `ParseDotEnv`, `LoadDotEnv`, and `LoadDotEnvOverload` for finite float parsing, trimmed delimited slices, and bounded zero-dependency `.env` file loading.

### Fixed
- `fileguard`, `cryptoutil`, `oauthstate`, `batcher`, `revocation`, `tokenmgr`, `runtimesettings`, `env`, `piimask`, `buildinfo`, `idgen`, `csvimport`: Remediated all Round-1 and Round-2 adversarial PR #75 security, concurrency, DoS, and correctness findings — enforced `n > remaining` zip-bomb budget & `math.MaxInt64` guard, single-pass O(N) HTML5 active-content & inline `on[a-z]+=` event-handler scanning with UTF-16LE/BE BOM & NUL-interleaved payload folding, ZIP symlink rejection, XLM `macrosheets`/`intlMacroSheets`/`dialogsheets`/`vbaproject` and streaming `[Content_Types].xml` macro content-type checks, finite compression ratio validation, and nil `*Verifier` safety in `fileguard`; length-prefixed `(prefix, body)` MAC domain separation, `Close()` mutex-guarded secret/payload buffer zeroization (`ErrSignedTokenCodecClosed`), minimum 16-byte non-blank secret enforcement (`ErrWeakSigningSecret`), ASCII control-char/NUL prefix & token rejection, millisecond timestamps with overflow-free skew arithmetic, and `env.Pl` zeroization + `[16, 64]` CSRF state bounds + 5xx status cap in `cryptoutil`/`oauthstate`; checked `ctx.Err()` before `popBatch` in `drainSnapshot`, prioritized/yielded to `manualFlushCh` in `drainBackgroundSnapshot` and `run`, preserved `closeErr` across `Close` timeouts, and isolated `onError` panics in `batcher`; generation-checked all positive & negative cache writes, enforced monotonic `revokedAt` and non-downgrade of active positive revocations in `upsertLocked`, isolated `onBackendError` panics, and added opportunistic/explicit expiry pruning + monotonic subject cutoffs in `revocation`; separated waiter timeout cancellation from explicit `Invalidate()` so `WithLoadTimeout` engages `WithErrorBackoff`, isolated panicking `onError` callbacks in `runReload`, detached canceled singleflight calls, added refresh/reload panic recovery, zeroed values on `ErrInvalidExpiry`, and clamped short-TTL proactive refresh lead windows in `tokenmgr`/`runtimesettings`; eliminated `.env` key leakage in errors, nil-reader panics, random-order `os.Setenv` partial mutations, NUL-byte values, and unknown-escape corruption in `env`; replaced growing PUA sentinel loop with O(N) fixed-width 35-bit PUA tag selection to eliminate quadratic DoS and updated WhatsApp click-to-chat regex (`send[/?]`) in `piimask`; preserved non-blank `base.Extra[k]` against whitespace-only overrides and normalized `Extra` key/value trimming + UTF-8 `ShortCommit` in `buildinfo`; bounded `idgen.Validate` token length, guarded nil `*Generator`, and replaced `math/big` Base62 with zero-alloc stack division; skipped multi-column leading blank rows in `csvimport`; and added 6 native Go fuzz targets (`fileguard`, `piimask`, `csvimport`, `cryptoutil`, `oauthstate`, `env`) wired into CI.

### Documentation
- **Release `v0.15.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 64 packages (50 Depth-0 pure leaves, 57 minimal-footprint leaves, 1549 exported AST symbols), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/CODEOWNERS`, `.github/module-agents.json`, `.github/copilot-instructions.md`, `.github/agents/*.agent.md`, `.github/instructions/docs.instructions.md`, `.github/PULL_REQUEST_TEMPLATE.md`, and `.github/workflows/nightly.yml` with `100.0%` statement coverage.

## [0.14.0] - 2026-12-17

### Security
- `httpmw`: Added `LoopbackOnly` (delegating peer validation to `loopbackguard.IsLoopbackRemoteAddr` with IPv4-mapped IPv6 `Unmap()` support and rejecting all values of `X-Forwarded-For` / `X-Real-IP` / `Forwarded` / `X-Forwarded-Host` / `X-Forwarded-Proto` headers by default) to protect operational `/metrics` and `/readyz` routes; unified `RequireTenant` context propagation onto `tenantguard.WithTenantID` with full cross-tenant membership verification (`WithMembershipResolver`, `WithMembershipChecker`, `WithPrincipalExtractor`, `WithBypassRoles`, duplicate & conflicting header/query rejection, nil-verifier fail-closed guards, and bounded control-character validation); guarded `EdgeCache` / `ginmw.EdgeCache` (`ShouldEdgeCacheResponse`) so non-GET/HEAD, non-2xx/304, `Authorization`, `Set-Cookie`, and handler-set restrictive `Cache-Control` (`private`, `no-store`, `no-cache`) responses are never overwritten with `public, s-maxage`, with `Flush()` header commit and defensive `Vary` cloning.
- `impersonation`: Extended `Policy` with `BlockedPathSuffixes` (fail-closed segment-boundary suffix matching such as `/oauth/url`), `BlockedPathMatcher`, and `AllowedReadOnlyPostPaths` (exact and parameterized read-only RPC POST allowlisting evaluated strictly after traversal and blocked-path guards).
- `health`: Added `WithRedactErrors` to prevent leaking raw internal error strings on unauthenticated readiness endpoints, and replaced STW `runtime.ReadMemStats` with lock-free `runtime/metrics`.
- `securityheaders`: Added `WithFrameOptionsResolver`, `WithDisableFrameOptions`, `WithCOOP`, `WithHSTSOnlyOverHTTPS`, and `WithDisableXSSProtection`.

### Added
- `httpmw`: Added canonical SLI `MetricsOption`, `MetricsSnapshot`, `NewMetricsTracker`, `WithServiceName`, `WithRuntimeMetrics`, `WithSkipFunc`, `WithMetricsRouteResolver`, `Quantile`, `Snapshot`, `RecordObservation`, `ShouldSkip`, `FinishRequest`, and `WriteMetricsResponse`; added `WithBypassRoles`, `WithMembershipChecker`, `WithMembershipResolver`, `WithPrincipalExtractor`, `WithTenantErrorWriter`, `CheckDuplicateTenantSources`, `IsValidTenantID`, `HasBypassRole`, and `VerifyTenantMembership`; added `WithSkipPaths`, `WithRouteResolver`, `WithMinStatus`, `WithSlowThreshold`, and `ShouldLogRequest` to `Logger`; added `ErrorWriter`, `LoopbackOnly`, `LoopbackOnlyOption`, `WithLoopbackOnlyStatus`, `WithLoopbackOnlyAllowForwarded`, `WithLoopbackOnlyErrorWriter`, `EdgeCacheConfig`, `EdgeCache`, `EdgeCacheWithConfig`, `NewEdgeCacheHeaderApplier`, `ShouldEdgeCacheResponse`, `PermissionOption`, `WithPermissionErrorWriter`, `RequirePermissionWithOptions`, `RequireAnyPermissionWithOptions`, `DefaultIdempotencyHeader`, `IdempotencyStatus`, `IdempotencyStatusInProgress`, `IdempotencyStatusCompleted`, `IdempotencyResponse`, `IdempotencyRecord`, `IdempotencyStore`, `MemoryIdempotencyStore`, `NewMemoryIdempotencyStore`, `IdempotencyOption`, `WithIdempotencyHeaderName`, `WithIdempotencyEnforceHeader`, `WithIdempotencyIgnoredMethods`, `WithIdempotencyStatusCodeMatcher`, `WithIdempotencyKeyScope`, `WithIdempotencyMaxResponseBytes`, `WithIdempotencyErrorWriter`, and `Idempotency`; added `ErrorWriter` on `FeatureGateConfig` and `OnDeniedWriter` on `ImpersonationGuardConfig`.
- `ginmw`: Added `WithSkipFunc` and `WithMetricsRouteResolver` on `MetricsTracker`, added `OnDeniedWriter` on `ImpersonationGuardConfig`, and unified `MetricsTracker`, `EdgeCache`, `RequireTenant`, `Logger`, and `CORSWithConfig` onto shared single-source-of-truth helpers in `httpmw` and `httputil`.
- `loopbackguard`: Added `IsLoopbackRemoteAddr` for validating direct loopback client peer addresses.
- `impersonation`: Added `BlockedPathSuffixes`, `BlockedPathMatcher`, and `AllowedReadOnlyPostPaths` to `Policy` and `ResolvePolicy`.
- `sse`: Added `SlowConsumerPolicy`, `SlowConsumerDrop`, `SlowConsumerClose`, `WithEvictOldest`, `WithEvictEvent`, `WithSlowConsumerPolicy`, `WithMonotonicEventIDs`, `WithMaxForKey`, `WithClientID`, `ID`, `Key`, and `PublishAll` on `Hub` and `Subscription`.
- `securityheaders`: Added `WithFrameOptionsResolver`, `WithDisableFrameOptions`, `WithCOOP`, `WithHSTSOnlyOverHTTPS`, and `WithDisableXSSProtection`.
- `health`: Added `BuildInfo`, `WithBuildInfo`, `WithMetadata`, `WithTimeout`, and `WithRedactErrors`.
- `compress`: Added `Option`, `WithSkipFunc`, `New`, and `SkipFunc` on `Config`.
- `httputil`: Added `MaxAge` on `CORSConfig`, `MergeVaryHeaders`, and `NewCORSApplier` with strict real-preflight detection (`OPTIONS` + `Origin` + `Access-Control-Request-Method`) and preflight `Vary` merging.
- `httpclient`: Added `AttemptInfo`, `WithIdempotentRetryOnly`, and `WithOnAttempt` observer hook, plus `429 Too Many Requests` retry with RFC 9110 `Retry-After` delta-seconds and HTTP-date support.

### Fixed
- `httpclient`, `retry`: Eliminated eager 10 MiB request-body buffering in `prepareRequestBody` when retries are disabled or rate-limited, preserved caller `*http.Request` immutability, propagated `GetBody()` errors on retry instead of sending drained bodies, bounded-drained retryable response bodies (`64 KiB`) before close for HTTP/1.1 keep-alive reuse, clamped `ExponentialJitter` ceilings to `MaxWait` before random sampling to prevent high-attempt thundering herds, guarded backoff overflow, and honored bounded `Retry-After` on both `429` and `503`.
- `cache`: Fixed background `WithEvictionInterval` sweeper across all 4 eviction policies, eliminated `EvictionLFU` empty `freqBuckets` map memory leaks and stale `minFreq` eviction bypasses, and released all backend and stripe locks (`sweepSampledExpired`, `Get`, `storeSampledItem`, `setValue`) before invoking tag eviction hooks.
- `health`: Hardened `runCheckers` against nil/panicking checkers and non-context-aware hung checkers at `WithTimeout` deadlines, guarded `runtime/metrics` `KindUint64` reads, and suppressed response JSON bodies on `HEAD` requests across `Handler`, `LivenessHandler`, and `ReadinessHandler`.
- `compress`, `httpmw`, `ginmw`, `httputil`, `impersonation`, `loopbackguard`, `securityheaders`, `sse`: Fixed panic flushing/EOF trailers in `compress`; `1xx` interim status forwarding across response wrappers; `httpmw.Idempotency` `O(1)` doubly-linked list eviction in `MemoryIdempotencyStore` (eliminating ghost-key live-lock eviction and slice-backing retention), disjoint `"u:"`-prefixed SHA-256 hashing of unscoped keys `> 255` bytes, `Flush()` status locking, canceled-context cleanup, and replay header sanitization; `httpmw`/`ginmw` `EdgeCache` restrictive `Cache-Control` preservation, `Flush()` header commits, and `Vary` cloning; `httpmw.CORS("*")` parity with `ginmw.CORS`; `REDMetrics` panic-as-500 & double-checked 512th-route locking; `ginmw.ExtractTenantID` fallback to `tenantguard.TenantIDFromContext`; `httputil` all-values `Origin` preflight rejection & zero-map `MergeVaryHeaders`; `loopbackguard` bracketed IPv6 host literals (`[::1]`, `[::1]:8080`) and multi-value `Origin`/`Referer` enforcement; `impersonation` residual `%HH` double-encoding & `EscapedPath` handling; `securityheaders` negative `HSTSMaxAge` & multi-header `X-Forwarded-Proto`; `sse.Hub` `O(N log N)` bulk eviction + monotonic `WithEvictEvent` IDs; and wired `loopbackguard` & `impersonation` fuzz targets into CI.

### Documentation
- **Release `v0.14.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 56 packages (42 Depth-0 pure leaves, 49 minimal-footprint leaves, 1299 exported AST symbols), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/agents/*.agent.md`, and `.github/instructions/docs.instructions.md` with `100.0%` statement coverage.

## [0.13.0] - 2026-12-17

### Security
- `ratelimit`: Added fail-closed `X-Forwarded-For` suffix traversal (`WithStrictXFFSuffix`), multi-header `X-Real-IP` fail-closed rejection, and `X-Real-IP` fallback opt-out (`WithIgnoreXRealIP`) in `RealIPWithOptions` and middleware constructors, plus bounded `WithMaxKeys` LRU eviction on `TokenBucketLimiter` and `SlidingWindowLimiter` to prevent memory-exhaustion OOM under distributed IP floods.
- `urlguard`: Rejected single-label internal hostnames (such as `redis`, `postgres`, `intranet.`), whitespace in hostnames, and non-digit port syntax (`+443`) by default when private IPs are disallowed (with explicit single-label opt-in via `WithAllowSingleLabelHost`), and stripped `Authorization`, `Cookie`, and `Proxy-Authorization` headers across all multi-hop cross-origin redirects (checking the full `via` chain including `via[0]`) by default in `SafeCheckRedirect` (configurable via `WithStripSensitiveHeadersOnRedirect`).
- `idempotency`: Eliminated cross-tenant response replay collisions in `Middleware` via collision-free length-prefixed key scoping (`WithKeyScope`), hashed oversized unscoped keys (`> 255` bytes) with a disjoint domain prefix (`"u:"`), failed closed (`500 IDEMPOTENCY_STORE_ERROR`) on corrupt/incomplete store records instead of double-executing handlers, filtered hop-by-hop headers and preserved the current request's `X-Request-Id` without duplicating outer headers on replay, and prevented unbounded response-body buffering OOM via `WithMaxResponseBytes`.
- `fieldcrypto`: Cloned retained `WithMACKey` / `WithLegacyKey` option slices per `NewKeyring` invocation so option reuse never corrupts keys on `defer clear(...)`, and synchronized `Close()` with `sync.RWMutex` so post-`Close()` operations fail closed (`""` / `false` / `ErrKeyringClosed`) rather than signing under an all-zero key.
- `httputil`: Hardened `ErrorFromDomain` to emit client-safe `GetMessage()` for `*apperror.Error` (omitting wrapped internal causes) and opaque `"internal server error"` for unknown errors instead of leaking raw internal error text over HTTP 500 responses.
- `jwks`: Bounded JWKS HTTP response decoding to `1 MiB` (`io.LimitReader`) and blocked outbound HTTP redirects (`http.ErrUseLastResponse`) to mitigate SSRF and memory-exhaustion vectors.

### Added
- `apperror`: Added `GetMessage` on `*Error` to expose client-safe messages without internal wrapped causes.
- `ratelimit`: Added `RealIPOption`, `RealIPWithOptions`, `KeyFuncWithRealIPOptions`, `WithIgnoreXRealIP`, `WithStrictXFFSuffix`, `WithKeyFunc`, `OnLimitHandler`, `WithOnLimitHandler`, `WithLimitHeaders`, `WithMaxKeys`, `ResultLimiter`, `LimitReporter`, `NewWithLimiterOptions`, `AllowRemaining`, and `Limit` across `TokenBucketLimiter` and `SlidingWindowLimiter`, plus optional `OnAllow` and `OnLimit` observer callbacks on `Metrics`.
- `urlguard`: Added `DialFunc`, `SafeDialFunc`, `ResolveAndValidateIPs`, `WithAllowSingleLabelHost`, and `WithStripSensitiveHeadersOnRedirect`.
- `recovery`: Added `ErrorWriter` and `WithErrorWriter` for custom panic response envelopes alongside `Unwrap`-compatible response header tracking.
- `httpmw`: Added `RecoveryErrorWriter` and `WithRecoveryErrorWriter` for custom stdlib panic response envelopes.
- `ginmw`: Added `WithRecoveryErrorWriter` for custom Gin panic response envelopes.
- `fieldcrypto`: Added `WithEncoding`, `WithEncInfo`, `WithMACInfo`, `WithMACKey`, `WithBlindIndexDerivator`, `WithBlindIndexNormalizer`, `WithEmptyPassthrough`, `Close`, and `ErrKeyringClosed` for additive multi-consumer wire compatibility without re-encryption and fail-closed shutdown key zeroization, and required non-base64 separators on `WithVersionPrefix`.
- `idempotency`: Added `KeyScopeFunc`, `WithKeyScope`, and `WithMaxResponseBytes` to `MiddlewareOptions` and `Middleware`, plus `Unwrap` and header-written tracking on the response recorder.
- `idempotency/pgstore`: Added decoupled PostgreSQL adapter subpackage (`DefaultTableName`, `DefaultLockTTL`, `DefaultResponseTTL`, `SchemaDDL`, `DBTX`, `Store`, `Option`, `WithLockTTL`, `WithResponseTTL`, `WithTableName`, `WithNowFunc`, `New`) implementing `idempotency.Store` over a minimal `pgx/v5` interface.

### Fixed
- `ratelimit`: Replaced hardcoded `Retry-After` values (`60` and `1`) with dynamic integer-second calculations derived from actual token refill or sliding-window reset duration (`>= 1`) and eliminated TOCTOU double-locking in middleware via atomic `AllowRemaining`.
- `urlguard`: Fixed the `SafeCheckRedirect` off-by-one hop check (`len(via) > maxRedirects`) and allowed `WithMaxRedirects(0)` to reject all redirects cleanly.
- `recovery`: Re-panicked `http.ErrAbortHandler` immediately per the `net/http.Server` contract, forwarded 1xx interim status codes (except HTTP 101 Switching Protocols) without locking `headerWritten`, and guarded against writing duplicate HTTP 500 responses after headers or body bytes have already been committed.
- `httpmw`: Re-panicked `http.ErrAbortHandler` immediately, forwarded `1xx` interim status codes without locking `headerWritten`, isolated panicking `WithRecoveryErrorWriter` callbacks, and skipped duplicate HTTP 500 writes after headers have been committed in `Recovery`.
- `ginmw`: Re-panicked `http.ErrAbortHandler` immediately, isolated panicking `WithRecoveryErrorWriter` callbacks, and checked `c.Writer.Written()` before writing HTTP 500 in `Recovery`.
- `idempotency` / `idempotency/pgstore`: Forwarded `1xx` interim status codes in `responseRecorder` without locking the final status code, and clamped `expires_at >= locked_until` in `Lock` when `WithResponseTTL < WithLockTTL` so active `IN_PROGRESS` leases cannot be reclaimed early.
- CI / Fuzzing: Replaced the stale `FuzzDecodeCursor` CI job entry with `FuzzParse` + `FuzzTotalPages` (`./pagination`), `FuzzNegotiate` (`./compress`), `FuzzValidate` (`./urlguard`), and `FuzzEncryptDecrypt` (`./fieldcrypto`), and enabled `feat/**` and `stack/**` PR triggers on `aidlc-gates.yml` and `codeql.yml`.

### Deprecated
- `idempotency`: Deprecated PostgreSQL-coupled root symbols (`PGStore`, `NewPGStore`, `PGOption`, `WithPGLockTTL`, `WithPGResponseTTL`, `WithPGTableName`, `IdempotencySchemaDDL`) since `v0.13.0` (remove in `>= v0.15.0`); migrate to `github.com/abeta-dev/go-libs/idempotency/pgstore`.

### Documentation
- **Release `v0.13.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 56 packages (42 Depth-0 pure leaves, 49 minimal-footprint leaves, 1192 exported AST symbols), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/agents/*.agent.md`, `.github/instructions/docs.instructions.md`, `.github/CODEOWNERS`, `.github/module-agents.json`, and `.github/PULL_REQUEST_TEMPLATE.md` with `100.0%` statement coverage.

## [0.12.0] - 2026-12-16

### Added
- `featureflag`: Added `DefaultTTL`, `Source`, `SourceTenantOverride`, `SourceGlobalDisabled`, `SourceGlobalEnabled`, `SourceRolloutZero`, `SourceRolloutBucket`, `SourceDefault`, `ErrFlagNotFound`, `ErrInvalidFlagKey`, `ErrInvalidRolloutPct`, `ErrEmptyTenantID`, `Flag`, `Override`, `Decision`, `Store`, `MemoryStore`, `NewMemoryStore`, `Option`, `WithTTL`, `WithNow`, `Registry`, `NewRegistry`, `Evaluate`, `IsEnabled`, `ResolveAll`, `ListFlags`, `UpsertFlag`, `SetTenantOverride`, `DeleteTenantOverride`, `Invalidate`, `InvalidateTenant`, and `Bucket` for zero-dependency deterministic feature-flag evaluation with Ports & Adapters storage, TTL-cached reads with generation-guarded instant write invalidation, per-tenant overrides, fail-safe defaults, and SHA-256 percentage rollout bucketing.
- `impersonation`: Added `Mode`, `ModeReadOnly`, `ModeFull`, `HeaderActive`, `HeaderMode`, `ErrorCodeBlocked`, `ErrorCodeExpired`, `Session`, `Policy`, `Decision`, `ErrMutationBlocked`, `ErrPathBlocked`, `ErrSessionExpired`, `ErrInvalidMode`, `ErrPathTraversal`, `WithSession`, `SessionFromContext`, `DefaultPolicy`, `ResolvePolicy`, `ModeHeader`, `RequestRawPath`, `EffectiveMode`, `NormalizePath`, and `EvaluateRequest` for a zero-dependency RFC 8693 actor-subject impersonation safety guard with fail-closed path traversal normalization, session expiry enforcement, sensitive path prefix blocking, and read-only default request evaluation.
- `httpmw`: Added `FeatureGateConfig` and `RequireFeature` for fail-closed standard-library feature-flag HTTP route gating returning HTTP 403 JSON envelopes with optional bypass predicates, configurable fail-open error handling, and automatic `tenantguard` context tenant extraction; added `ImpersonationGuardConfig` and `ImpersonationGuard` for RFC 8693 impersonation safety enforcement with `impersonation.WithSession` propagation, `X-Impersonation-Active` / `X-Impersonation-Mode` headers, and HTTP 401/403 JSON error envelopes.
- `ginmw`: Added `FeatureGateConfig` and `RequireFeature` for fail-closed Gin feature-flag route gating; added `ImpersonationGuardConfig` and `ImpersonationGuard` mirroring `httpmw` RFC 8693 impersonation safety enforcement for Gin routers; added `MetricsSnapshot`, `WithRuntimeMetrics`, `Quantile`, and `Snapshot` to `MetricsTracker` for Prometheus-style linear latency bucket interpolation, programmatic SLI snapshots, and optional Go runtime gauges (`go_goroutines` and `go_memstats_alloc_bytes`) in `MetricsEndpoint`.

### Documentation
- **Release `v0.12.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 55 packages (42 Depth-0 pure leaves, 49 minimal-footprint leaves, 1131 exported AST symbols), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/agents/*.agent.md`, `.github/instructions/*.instructions.md`, `.github/CODEOWNERS`, `.github/module-agents.json`, `.github/PULL_REQUEST_TEMPLATE.md`, `.github/workflows/issue-triage.yml`, and `.github/workflows/nightly.yml` with `100.0%` statement coverage.

## [0.11.0] - 2026-12-15

### Security
- dependencies: Upgraded `golang.org/x/crypto` from `v0.60.0` to `v0.61.0` (updating indirect `golang.org/x/sys` to `v0.51.0` and `golang.org/x/text` to `v0.45.0`) in root `go.mod` and `examples/microservice/go.mod` (#67).
- `piimask`: Eliminated quadratic prefix scanning in `ScrubOTPsAndSecrets` by bounding currency-prefix inspection to a 16-byte rune-aligned trailing window, and hardened `ScrubText` with rune-safe multi-byte boundary checks plus false-positive guards preserving standard 36-char UUIDs, decimal coordinates/amounts, and currency-prefixed values.

### Added
- `geoutil`: Added `EarthRadiusMeters`, `Point`, `HaversineMeters`, `BearingDegrees`, `CircularGeofence`, `GeofenceMatch`, `EvaluateCircular`, `PointInPolygon`, `EstimateETAMinutes`, `ErrInvalidCoordinate`, `ErrInvalidRadius`, and `ErrInvalidPolygon` for zero-dependency WGS84 spherical distance (with exact polar and antimeridian identity handling), forward azimuth bearing, circular/polygonal geofencing (with scale-invariant boundary checks), and travel ETA estimation.
- `csvimport`: Added `DefaultMaxBytes`, `DefaultMaxRows`, `DefaultMaxColumns`, `ColumnSpec`, `Options`, `DefaultOptions`, `Row`, `Result`, `NormalizeHeader`, `Parse`, `ErrEmptyInput`, `ErrSizeLimitExceeded`, `ErrRowLimitExceeded`, `ErrColumnLimitExceeded`, and `ErrMissingRequiredColumn` for zero-dependency streaming memory-bounded CSV ingestion with UTF-8 BOM stripping, header normalization, column alias resolution, ragged-row memory-amplification protection, blank-row skipping, and 1-based line tracking.
- `spacedrep`: Added `Rating`, `RatingAgain`, `RatingHard`, `RatingGood`, `RatingEasy`, `State`, `StateNew`, `StateLearning`, `StateReview`, `StateRelearning`, `CardState`, `Config`, `DefaultConfig`, `Retrievability`, `Next`, and `ErrInvalidRating` implementing the deterministic pure-math FSRS v4.5 spaced-repetition memory scheduling algorithm with overflow-safe interval caps and clamped state normalization.
- `timeutil`: Added `CalendarDaysBetween` (O(1) DST-safe signed whole calendar day difference in a caller-specified `*time.Location`) and `FiscalYearRange` (parametric DST-safe inclusive fiscal-year start/end range for any `startMonth` and `*time.Location`).
- `piimask`: Added `ScrubOption`, `WithRedactEmails`, `WithRedactPhones`, `WithRedactNumericIDs`, `WithRedactTaxIDs`, `WithRedactSecrets`, and `ScrubText` for configurable free-text PII scrubbing across emails, international E.164 and 10-digit phones, 12-digit numeric identifiers, 10-character alphanumeric tax identifiers, and OTPs/secrets with deterministic sorted category reporting.
- `stringutil`: Added `FirstNonEmpty` and `NullIfBlank` for whitespace-trimmed non-blank string fallback selection and nullable pointer construction.

### Documentation
- **Release `v0.11.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 53 packages (40 Depth-0 pure leaves, 47 minimal-footprint leaves, 1057 exported AST symbols), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/agents/*.agent.md`, `.github/instructions/docs.instructions.md`, `.github/CODEOWNERS`, `.github/module-agents.json`, `.github/PULL_REQUEST_TEMPLATE.md`, and `.github/workflows/issue-triage.yml` with `100.0%` statement coverage.

## [0.10.0] - 2026-12-14

### Security
- `ginmw`: Hardened `CORS` so wildcard `"*"` automatically disables `AllowCredentials` and never reflects requesting `Origin` headers with `Access-Control-Allow-Credentials: true`; added `Vary: Origin` cache-poisoning protection on origin-restricted policies in `CORSWithConfig`, rejected duplicate tenant headers/query parameters and control-character or whitespace tenant identifiers with HTTP 400 in `RequireTenant`, canonicalized `Timeout` exemption paths via `path.Clean` with nil-URL safety, and escaped carriage returns in Prometheus service labels in `REDMetrics`.
- `httputil`: Hardened `CORS` and `MatchCORSOrigin` to reject `Origin: null` (even if configured), enforce strict `https`-only lowercase scheme, valid port bounds (`1..65535`), empty userinfo/path/query (`ForceQuery`)/fragment, and RFC 1123 DNS label boundaries on `*.example.com` while emitting `Vary: Origin` on origin-restricted policies; hardened `ValidateSafeURL` against out-of-range ports, IPv6 zone IDs (`%`), leading/multi-dot hostnames, embedded whitespace, Unicode C1 controls, and BiDi overrides; hardened `SanitizeFilename` / `FormatContentDisposition` against Unicode C1 controls, BiDi override/isolate extension spoofing (`U+202E`), BOM, and `".."` re-introduction during ASCII fallback.
- `cryptoutil`: Hardened `FieldCipher` with strict canonical base64 decoding (rejecting CR/LF and non-zero padding bits), envelope header (`v1:<kid>`) AAD authentication, strict printable non-whitespace KID validation, ephemeral derived-key and plaintext slice zeroization (`clear`), zero-value `NeedsRotation` safety, and bounded-length `VerifyHMACSHA256Hex` decoding.
- `tenantguard`: Rejected duplicate/conflicting tenant headers and control-character or whitespace tenant identifiers with HTTP 400 (`INVALID_TENANT`) before bypass or membership checks in `RequireTenant`.
- `httpmw`: Canonicalized request paths via `path.Clean` in `Timeout` exemption matching to prevent `/exempt/../target` path-traversal timeout bypasses and added nil-URL safety.
- `piimask`: Added max recursion depth protection (`64`) plus `map[string]string` and `[]map[string]any` scrubbing while preserving nil containers in `ScrubMap`.
- `logger`: Resolved `slog.LogValuer` attributes before redaction and value scrubbing in `RedactingHandler`.
- `urlguard`: Hardened `Validate`, `IsBlockedIP`, `SafeDialContext`, and `SafeCheckRedirect` against multi-dot trailing hostnames, zoned IPv6 bypasses, RFC 6890 non-public/metadata/loopback ranges and hostnames, empty ports, backslashes, opaque URLs, trailing colons, Unicode C1 controls, and redirect-chain SSRF / HTTPS-to-HTTP downgrades.
- `markdownutil`: Eliminated nested link re-assembly XSS bypasses and multi-quoted title injection in `SanitizeLinks` while enforcing strict linear-time `O(n)` performance resistant to adversarial unbalanced delimiters.
- `fieldcrypto`: Enforced strict canonical base64 decoding (rejecting non-canonical padding bits and embedded CR/LF), constant-time `VerifyBlindIndex`, and ephemeral derived-key zeroization (`clear`) in `Keyring`.
- **GitHub Agents & Fork-Safe PR Automation**: Added repository and path-scoped Copilot instructions (`.github/copilot-instructions.md`, `.github/instructions/{go,docs,workflows}.instructions.md`), 4 official GitHub Custom Agents (`.github/agents/{pr-reviewer,security-auditor,docs-sync,go-module-engineer}.agent.md`), Copilot setup workflow (`.github/workflows/copilot-setup-steps.yml`), CVE-2026-54316-hardened maintainer `/ai-review` workflow (`.github/workflows/ai-pr-review.yml`, checking out trusted `main` only, verifying `admin`/`write` collaborator permission, and delimiting read-only diffs inside `<UNTRUSTED_PR_DATA>`), and 50-package zero-secret deterministic issue triage (`.github/workflows/issue-triage.yml`).

### Added
- `fieldcrypto`: Added `Keyring`, `NewKeyring`, `Option`, `WithLegacyKey`, `WithInfo`, `WithVersionPrefix`, `Encrypt`, `Decrypt`, `EncryptWithAAD`, `DecryptWithAAD`, `BlindIndex`, `VerifyBlindIndex`, `IsEncrypted`, `DefaultVersionPrefix`, `DefaultInfo`, `MinKeyLength`, `ErrInvalidKey`, `ErrInvalidPrefix`, `ErrInvalidCiphertext`, and `ErrDecryptionFailed` for zero-dependency versioned AES-256-GCM field-level encryption with HKDF-SHA256 subkey domain separation, associated-data binding, constant-time deterministic blind indexing, strict base64 decoding, and transparent legacy-key decryption fallback.
- `urlguard`: Added `Validate`, `Clean`, `IsBlockedIP`, `SafeDialContext`, `SafeCheckRedirect`, `Resolver`, `Option`, `WithAllowHTTP`, `WithAllowPrivateIPs`, `WithMaxLength`, `WithMaxRedirects`, `WithAllowedSchemes`, `WithResolver`, `DefaultMaxLength`, `DefaultMaxRedirects`, `ErrEmptyURL`, `ErrURLTooLong`, `ErrInvalidURL`, `ErrSchemeNotAllowed`, `ErrUserInfoNotAllowed`, `ErrHostNotAllowed`, `ErrBlockedIP`, `ErrResolutionFailed`, and `ErrTooManyRedirects` for zero-dependency outbound SSRF-safe URL validation, canonicalization, non-public/metadata IP blocking, redirect-chain verification, and DNS-rebinding-resistant dialing.
- `markdownutil`: Added `Link`, `LinkValidator`, `DefaultLinkValidator`, `SanitizeLinks`, and `ExtractLinks` for single-pass linear-time safe Markdown inline link sanitization and extraction resistant to XSS URI schemes and adversarial unbalanced delimiters.
- `configlayer`: Added `MergePolicy`, `PolicyLastWins`, `PolicyMostRestrictiveMin`, `PolicyMostRestrictiveMax`, `PolicyMostRestrictiveAND`, `PolicyMostRestrictiveOR`, `DefaultLayerName`, `IntRule`, `BoolRule`, `StringRule`, `Layer`, `Resolution`, `ResolveInt`, `ResolveBool`, and `ResolveString` for generic zero-dependency layered configuration resolution with restrictive merge policies, allowlists, and hard bounds clamping.
- `sse`: Added `Hub`, `NewHub`, `HubOption`, `WithShardCount`, `WithMaxPerKey`, `WithBufferSize`, `SubscribeOption`, `WithSilent`, `Subscription`, `Subscribe`, `Unsubscribe`, `Publish`, `PublishJSON`, `ActiveCount`, `TotalStreams`, `CloseKey`, `CloseAll`, `DefaultHubShards`, `DefaultHubBufferSize`, `ErrTooManyStreams`, and `ErrHubClosed` for lock-striped sharded in-memory pub/sub fan-out with per-key quotas, non-blocking backpressure drops, and silent observers.
- `stringutil`: Added `PrefixedID`, `PrefixedIDFromReader`, `ErrInvalidPrefix`, and `ErrInvalidLength` for validated cryptographic prefixed identifier generation (defaulting nil `io.Reader` to `crypto/rand.Reader`).
- `securityheaders`: Added `WithCSPResolver` and `CSPResolver` for dynamic per-request Content-Security-Policy resolution with automatic fallback to the configured static policy.
- `recovery`: Added `WithPanicHook` and `WithDisableDefaultLog` for custom panic logging and telemetry callbacks with panic isolation so HTTP 500 JSON responses are still written safely.

### Fixed
- `ginmw`: Eliminated per-request heap allocation on hot-path HTTP status lookup in `REDMetrics` and hardened `RequireTenant` to ignore empty option overrides.
- `sse`: Guarded `Hub` `Unsubscribe` to only close subscriptions owned by that hub/shard, preventing cross-hub send-on-closed-channel races and zero-value `Subscription` nil-channel panics.

### Documentation
- **Release `v0.10.0` Grounding, Agents & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 50 packages (37 Depth-0 pure leaves, 44 minimal-footprint leaves, 999 exported AST symbols), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/copilot-instructions.md`, `.github/agents/*.agent.md`, `.github/instructions/*.instructions.md`, `.github/CODEOWNERS`, `.github/module-agents.json`, `.github/PULL_REQUEST_TEMPLATE.md`, and `.github/workflows/nightly.yml` with `100.0%` statement coverage.

## [0.9.0] - 2026-12-14

### Security
- `ginmw`: Hardened `CORS` so wildcard `"*"` automatically disables `AllowCredentials` and never reflects requesting `Origin` headers with `Access-Control-Allow-Credentials: true`; added `CORSWithConfig` sharing strict `httputil.CORSConfig` evaluation and optional `403` preflight rejection.
- `httputil`: Hardened `*.example.com` wildcard origin matching in `CORS` and `MatchCORSOrigin` via `url.Parse` with strict `https`-only scheme enforcement, empty userinfo/path/query/fragment validation, and exact DNS label boundary checks (blocking `http://`, path-suffix, and userinfo spoofing).

### Added
- `cryptoutil`: Added pure-stdlib fail-closed AES-256-GCM field encryption and HMAC helpers: `AES256KeySize`, `Keyring`, `NewKeyring`, `DeriveKeyHKDF` (using stdlib `crypto/hkdf`), `FieldCipher`, `NewFieldCipher` (`Seal`, `Open`, `NeedsRotation` with versioned `v1:<kid>:<base64>` envelopes and AAD binding), `ConstantTimeEqual`, `SignHMACSHA256Hex`, `VerifyHMACSHA256Hex`, and sentinel errors (`ErrEmptyKeyring`, `ErrInvalidKeyID`, `ErrPrimaryKeyNotFound`, `ErrInvalidKeyLength`, `ErrEmptyIKM`, `ErrNilKeyring`, `ErrMalformedCiphertext`, `ErrUnknownKeyID`, `ErrDecryptFailed`).
- `httputil`: Added `HTTPSPreviewOriginPattern`, `MatchCORSOrigin`, `CORSConfig.AllowedOriginPatterns`, and `CORSConfig.RejectDisallowedPreflight` for strict HTTPS preview-origin regex matching and preflight rejection; added strict safe URL validation (`DefaultMaxURLLength`, `URLOptions`, `ValidateSafeURL`, `IsSafeHTTPURL`, `IsSafeHTTPSURL`, `ErrInvalidURL`, `ErrURLTooLong`, `ErrDisallowedURLScheme`, `ErrURLUserInfoDisallowed`) and RFC 6266 / RFC 5987 filename sanitization (`SanitizeFilename`, `FormatContentDisposition`).
- `tenantguard`: Added `Principal`, `MembershipResolver`, `MembershipResolverFunc`, `WithMembershipResolver`, and `MembershipResolverFromContext`, plus optional `Config.Resolver` and `Config.ExtractPrincipal` support.
- `ginmw`: Added `CORSWithConfig`, `WithMembershipChecker`, `WithMembershipResolver`, and `WithPrincipalExtractor` (fail-closed switched-tenant verification in `RequireTenant`), `Timeout`, `TimeoutOption`, and `WithTimeoutExemptPaths`, `WithMinStatus` and `WithSlowThreshold` access-log filtering in `Logger`, and `MetricsOption`, `WithServiceName`, and `NewMetricsTracker` exposing canonical SLI Prometheus series (`http_requests_total{service=...,status="..."}` and `http_request_duration_seconds_bucket`) alongside existing metrics.
- `httpmw`: Added `Timeout`, `TimeoutOption`, and `WithTimeoutExemptPaths` for clean `context.WithTimeout` request deadline propagation with exempt exact/prefix path support.
- `httpclient`: Added `DefaultTransport` (cloned `http.DefaultTransport` with tuned dial/TLS/header/idle timeouts and `MaxIdleConnsPerHost: 20`) and `NewInstrumented` combining `DefaultTransport`, optional tracing, and total request timeout.
- `piimask`: Added `ScrubMap` for pure-stdlib recursive map/slice redaction of sensitive keys and embedded OTPs/tokens/API keys without mutating inputs.
- `logger`: Added `WithValueScrubber` for pluggable string scrubbing inside `RedactingHandler` and `NewTraceContextHandler` for zero-OTel callback-based `trace_id`/`span_id` log correlation.
- `telemetry`: Added `WithTracerProvider` (including graceful `Shutdown` forwarding) and `TraceAndSpanID` for direct wiring into `logger.NewTraceContextHandler`.
- `compress`: Automatically bypasses compression wrapping for `Connection: upgrade` (WebSocket) and `Accept: text/event-stream` requests.
- `timeutil`: Added `DateOnly` and strict `ParseISODate` (`YYYY-MM-DD`, wrapping `ErrInvalidTimeFormat`).

### Documentation
- docs: Regenerated `docs/CODEGRAPH.md` across all 46 packages (33 Depth-0 pure leaves, 40 minimal-footprint leaves) and synchronized `README.md`, `AGENTS.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, and `skills/*/SKILL.md` to `v0.9.0` with `100.0%` statement coverage.

## [0.8.1] - 2026-12-14

### Security
- dependencies: Upgraded `golang.org/x/net` from `v0.62.0` to `v0.64.0` (and `golang.org/x/crypto` to `v0.60.0`) in root `go.mod` and `examples/microservice/go.mod` to remediate `GO-2026-7051` verified by `govulncheck`.

### Changed
- ci: Bumped SHA-pinned `github/codeql-action` workflows (`codeql.yml`, `scorecard.yml`) to `v4.39.6`.

### Documentation
- docs: Synchronized `SECURITY.md`, `TESTING_PARAMETERS.md`, `README.md`, `AGENTS.md`, `CONTRIBUTING.md`, `docs/ARCHITECTURE.md`, `docs/CODEGRAPH.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, and `skills/go-libs/SKILL.md` to `v0.8.1` (and companion `go-app-kit v0.9.3`).

## [0.8.0] - 2026-12-10

### Added
- `hmacauth`: Added `SignRequest`, `VerifySignature`, `NonceStore`, `NewNonceStore`, `IsPrivateOrTailscaleIP`, `Config`, `NewMiddleware`, `DefaultTimestampHeader`, `DefaultNonceHeader`, `DefaultSignatureHeader`, `DefaultMaxClockSkew`, `DefaultMaxBodyBytes`, `DefaultNonceTTL`, `DefaultNonceMaxEntries`, and `ErrMissingSecret` for zero-dependency canonical HMAC-SHA256 request signing/verification, bounded sliding-window anti-replay tracking, and private/Tailscale CGNAT peer filtering.
- `deltasync`: Added `Record`, `MergeStats`, `MergeResult`, `MergeLWW`, and `PruneTombstones` for zero-dependency generic bidirectional Last-Write-Wins (LWW) delta synchronization with deterministic tombstone-safe conflict resolution and cursor advancement.
- `reverseproxy`: Added `Route`, `Config`, `Proxy`, `New`, `CircuitStates`, `DefaultTimeout`, `DefaultMaxBodyBytes`, `DefaultBreakerMaxFailures`, `DefaultBreakerResetTimeout`, `ErrInvalidBaseURL`, `ErrNoRoutes`, and `ErrInvalidRoute` for minimal-footprint allowlisted HTTP reverse proxying with per-route circuit breakers, circuit-state inspection, body limits, strict header allowlisting, and SSE chunk flushing.
- `loopbackguard`: Added `WithStrictReferer`, `WithFallbackCSRFHeaders`, `WithCSRFCookie`, and `WithAutoNativeBypass` for Referer same-origin validation when `Origin` is absent, ordered fallback CSRF headers, CSRF cookie fallback, and automatic native non-browser bypass.
- `piimask`: Added `ScrubOTPsAndSecrets` for redacting Google `G-######` codes, context-anchored OTP/MPIN/CVV/passcodes, HTTP Bearer tokens, and common API key prefixes while preserving currency amounts and ISO dates.
- `sse`: Added `RelayStream`, `RelayOption`, `WithRelayHeartbeat`, and `ErrNilSource` for proxying upstream `io.Reader` Server-Sent Events streams with immediate flushing, clean context cancellation, and idle keepalive comments.

### Fixed
- `httpclient`: Fixed `WithTotalTimeout` and `WithPerAttemptTimeout` context cancellation in `NewRoundTripper` so active response bodies are no longer prematurely aborted with `context.Canceled` before callers finish reading chunked or SSE streams; timeout cancel functions are now attached to `resp.Body` and released on `Close()` (or immediately on error or nil body).
- `cache`: Fixed `GetOrFetch`, `GetOrFetchWithStatus`, and `GetOrFetchWithTags` across all eviction policies (`EvictionSampledLRU`, `EvictionLRU`, `EvictionLFU`, `EvictionFIFO`) to recover panics inside `singleflight` callbacks and re-panic synchronously on caller goroutines rather than crashing the process on an unrecoverable background goroutine.

### Documentation
- **Release `v0.8.0` Grounding & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 46 packages (33 Depth-0 pure leaves, 40 minimal-footprint leaves), updated `AGENTS.md`, `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, `.github/CODEOWNERS`, and `.github/module-agents.json` with 100.0% statement coverage.

## [0.7.1] - 2026-12-10

### Changed
- **Automated PR Docs, `llms.txt`, CodeGraph & Path-Agnostic Guardrails**: Added Bash 3.2-compatible `scripts/check_docs_guardrails.sh` (invoked automatically by `scripts/check_version.sh` in CI, Module Code-Owner Agent Review, and Release workflows) enforcing byte-for-byte `llms.txt` ↔ `docs/llms.txt` parity, `vX.Y.Z` doc lock-step, live 43-package inventory & `docs/CODEGRAPH.md` completeness, portal grounding links, and zero hardcoded local paths across all tracked files.

### Documentation
- **Ecosystem & Governance Sync**: Synchronized `CONTRIBUTING.md`, `.github/module-agents.json`, `.github/PULL_REQUEST_TEMPLATE.md`, `AGENTS.md`, `README.md`, `docs/FLOWS.md`, `docs/CODEGRAPH.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, and `skills/*/SKILL.md` to `v0.7.1`.

## [0.7.0] - 2026-12-09

### Added
- `tenantguard`: Added `RequireTenant`, `Config`, `MembershipChecker`, `WithTenantID`, `TenantIDFromContext`, and `DefaultHeaderName` for zero-dependency `net/http` cross-tenant IDOR protection.
- `ginmw`: Added `EdgeCache`, `EdgeCacheWithConfig`, and `EdgeCacheConfig` for shared edge/CDN `Cache-Control` (`s-maxage`, `stale-while-revalidate`), `Pragma` removal, non-destructive `Vary` merging, and `no-store` clamping.
- `piimask`: Added `MaskPersonName`, `MaskIdentifier`, and `HashClientIP` for rune-safe PII masking and deterministic salted SHA-256 client IP digests for DPDP/GDPR consent and audit receipts.

### Changed
- **Dependency & Workflow Maintenance**: Updated pinned Go dependencies (`github.com/gin-gonic/gin`, `github.com/jackc/pgx/v5`, `golang.org/x/crypto`) and SHA-pinned GitHub Actions across all workflows, and hardened `module-agent-review.yml` to dismiss stale `CHANGES_REQUESTED` reviews before approving.

### Documentation
- **Release `v0.7.0` Grounding & Portal Sync**: Regenerated `docs/CODEGRAPH.md` across all 43 packages (788 exported `file:line` AST symbol coordinates), updated `AGENTS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/VERSIONING.md`, `README.md`, `llms.txt`, `docs/llms.txt`, `skills/*/SKILL.md`, and `/impeccable`-audited `docs/index.html` (43 packages, 31 Depth-0 pure leaves, 37 minimal-footprint leaves).

## [0.6.1] - 2026-11-29

### Documentation
- **Mandatory 6-Step Agent Grounding Contract**: Added a fixed pre-generation analysis order (`AGENTS.md` -> `docs/ARCHITECTURE.md` -> `docs/FLOWS.md` -> `skills/<domain>/SKILL.md` -> `docs/CODEGRAPH.md` & `llms.txt` -> targeted source reads only for verification) across `AGENTS.md`, `docs/FLOWS.md`, `docs/CODEGRAPH.md` (deterministic AST DAG and 776 exported `file:line` symbol coordinates across all 41 packages), `llms.txt`, and `docs/llms.txt`.
- **`/impeccable` Docs Portal Polish (`docs/index.html`)**: Replaced the blanket `0.01ms` reduced-motion override with intentional reduced-motion transitions preserving state feedback, linked grounding artifacts (`AGENTS.md`, `docs/FLOWS.md`, `docs/CODEGRAPH.md`), and synchronized Abeta Go Ecosystem version references to `v0.6.1`.

## [0.6.0] - 2026-11-25

### Fixed
- `compress`: Excluded Server-Sent Events (`text/event-stream`) from `"text/"` prefix matching in `isCompressible` and bypassed threshold buffering immediately on `WriteHeader` so streaming SSE chunks flush straight through uncompressed.

### Added
- `compress`: Added `PrecompressedFileServer`, `PrecompressedFS`, `FileServerOption`, `WithSPAFallback`, `WithFallbackExcludePrefixes`, `WithCSRFMetaToken`, `WithCSRFMetaTokenProvider`, `WithCSRFMetaName`, `WithImmutableCacheControl`, `WithHTMLCacheControl`, and `WithPathPrefix` for serving build-time `.br` / `.gz` sidecar assets (such as KMP WasmJS bundles) with SPA fallback and escaped HTML `<meta>` CSRF token injection.
- `etag`: Added `Middleware`, `Compute`, `Match`, `WriteVersionedJSON`, `WithAppVersion`, `WithPageVersion`, `WithIgnoreJSONKeys`, `WithCacheControl`, `WithWeak`, `WithClientVersionHeader`, `WithMaxBufferBytes`, and `WithMethods` for RFC 9110 `ETag` / `If-None-Match` (`304 Not Modified`) caching with volatile JSON key stripping and `X-Client-App-Version` mismatch auto-bust.
- `cache`: Added `FetchStatus`, `FetchStatusHit`, `FetchStatusMiss`, `FetchStatusCoalesced`, `InvalidatingCache`, `GetOrFetchWithStatus`, `GetOrFetchWithTags`, `DeletePrefix`, `SetWithTags`, `InvalidateTag`, and `InvalidateTags` across all 4 eviction policies (`EvictionSampledLRU`, `EvictionLRU`, `EvictionLFU`, `EvictionFIFO`) with leak-free tag index cleanup.
- `securityheaders`: Added `WithDisableHSTS` and `WithCacheControl` so local-first loopback BFFs (`http://127.0.0.1`) can disable HSTS and ETag-revalidating SDUI routes can configure `private, no-cache` or omit `Cache-Control`.
- `loopbackguard`: Added `ValidateLoopbackAddr`, `GenerateCSRFToken`, `Guard`, `New`, `WithAllowedHosts`, `WithAllowedOrigins`, `WithCSRFToken`, `WithCSRFHeader`, `WithDisableCSRF`, `WithSafeMethods`, `WithExemptPaths`, `WithStrictSecFetchSite`, `WithRequireLoopbackPeer`, and `WithRandReader` for DNS-rebinding `Host` allowlisting, `Sec-Fetch-Site` / `Origin` Same-Origin enforcement, and constant-time per-boot ephemeral CSRF token verification.
- `sse`: Added `Stream`, `Event`, `NewStream`, `Handler`, `WithHeartbeat`, `WithHeartbeatComment`, `WithRetry`, `WithHeaders`, `ErrStreamingUnsupported`, and `ErrStreamClosed` for thread-safe Server-Sent Events streaming with heartbeat keepalives, `Last-Event-ID`, and context cancellation.
- `httpmw`: Added `Chain`, `Use`, `RequestID`, `LimitBody`, `LimitBodyDefault`, `LimitBodyAuth`, `Compress`, `PrecompressedFileServer`, `PrecompressedFS`, `ETag`, `SecurityHeaders`, `LoopbackGuard`, `CORS`, `CORSWithConfig`, `Recovery`, `Logger`, `MetricsTracker`, `DefaultMetrics`, `REDMetrics`, `MetricsEndpoint`, `RateLimit`, `GlobalRateLimit`, `AuthRateLimit`, `RequirePermission`, `RequireAnyPermission`, `RequireTenant`, `WithTenantContext`, `TenantIDFromContext`, and `SSE` providing zero-Gin, zero-pgx, zero-OTel stdlib `net/http` middleware parity.
- `sqlite`: Added `DB`, `Open`, `Wrap`, `Querier`, `WithQuerier`, `GetQuerier`, `Migration`, `MigrationResult`, `CheckpointMode`, `CheckpointStats`, `SynchronousMode`, `WithDriver`, `WithBusyTimeout`, `WithJournalMode`, `WithSynchronous`, `WithForeignKeys`, `WithTempStoreMemory`, `WithCacheSizeKB`, `WithMaxOpenConns`, `WithReadOnly`, `WithEnsureDir`, `ErrNoSQLiteDriver`, and `ErrInvalidConfig` for driver-agnostic embedded SQLite WAL tuning, `BEGIN IMMEDIATE` write-serialized transactions, `PRAGMA user_version` migrations, and atomic `VACUUM INTO` backups.
- `ginmw`: Added `ETag`, `WriteVersionedJSON`, `PrecompressedFileServer`, `PrecompressedFS`, `SecurityHeadersWithOptions`, `LoopbackGuard`, `NewLoopbackGuard`, and `SSE` Gin adapters.

## [0.5.0] - 2026-11-21

### Added
- `compress`: Added `Middleware`, `Negotiate`, `Config`, `DefaultConfig`, `EncodingBrotli`, `EncodingGzip`, and `EncodingIdentity` for RFC 9110 Brotli (`br`) and Gzip (`gzip`) HTTP response compression with pooled writers, minimum-size threshold buffering, and bounded request decompression with zip-bomb protection.
- `ginmw`: Added `Compress` middleware adapter integrating Brotli and Gzip response compression and request decompression with Gin handlers.
- **Module Code-Owner Agent System & Multi-Skill PR Review**: Added 5 Module Code-Owner Agents (`.github/CODEOWNERS`, `.github/module-agents.json`), Bash 3.2-compatible scoped PR verifier (`scripts/module_agent_review.sh`), and automated GitHub Actions PR review workflow (`.github/workflows/module-agent-review.yml`) executing `/impeccable`, `@uncle-bob-craft`, `@effective-agent-skills`, and `@security-auditor` quality gates.
- **AI Discovery & Ecosystem Documentation**: Added `llms.txt` and `docs/llms.txt` AI discovery indexes, Abeta Go Ecosystem cross-project navigation in `docs/index.html`, unified Dependabot governance (`.github/dependabot.yml`), and enterprise PR template (`.github/PULL_REQUEST_TEMPLATE.md`).

### Changed
- **Dependencies & CI Actions**: Upgraded Go module dependencies across root and `examples/microservice`, pinned GitHub Actions to latest commit SHAs with `FORCE_JAVASCRIPT_ACTIONS_TO_NODE24: true` across all 8 workflows, and expanded `ci.yml` PR branch triggers to include `feat/**` and `stack/**`.

## [0.4.0] - 2026-11-05

### Added
- `db`: Added `WithTx`, `WithQuerier`, and `TxBeginner` to execute transactional closures with automatic panic/error rollback and context-bound `DBTX` propagation via `GetQuerier`.
- `uuidutil`: Added `NewV7` and `NewV7String` for RFC 9562 time-ordered UUIDv7 generation, plus `example_test.go` across `async`, `fsm`, `jwks`, and `uuidutil`, and package `README.md` documentation for `clock` and `httpclient`.
- **Security & Secret Scanning**: Added `scripts/check_secrets.sh` and CI TruffleHog secret scanning (`secret-scan` job) across git commit history and working tree.

### Changed
- **Module Path Migration**: Migrated canonical Go module path from `github.com/umesh0492/go-libs` to `github.com/abeta-dev/go-libs` across `go.mod`, `examples/microservice`, all 36 packages, CI/CD workflows, and documentation.
- `ginmw`:
  - Fixed `GlobalRateLimit` and `AuthRateLimit` to call `c.Abort()` when the underlying rate limiter writes `429 Too Many Requests`, preventing downstream handlers from executing.
  - Updated `CORS` to support `"*"` wildcard in `allowedOrigins` and omit `Access-Control-Allow-*` headers on disallowed origins.
  - Updated `RequestID` and `Logger` to enrich `c.Request.Context()` with a request-scoped `slog.Logger` carrying `request_id`.
- `jwks`: Fixed `Resolver` cache refresh to atomically swap the key map (evicting rotated-out keys) and restricted single-key fallback in `GetECPublicKey` to empty `kid` headers (`kid == ""`).
- **Test Coverage**: Achieved 100.0% statement coverage across all packages in the repository.

## [0.3.3] - 2026-11-05

### Security & Hardening
- Dependency Updates: Upgraded `golang.org/x/net` to `v0.60.0` (remediating HTTP/2 vulnerabilities `GO-2026-6617`, `GO-2026-6612`, `GO-2026-6611`, `GO-2026-6610`, and `GO-2026-6603`), `golang.org/x/crypto` to `v0.58.0`, `golang.org/x/sync` to `v0.24.0`, `go.opentelemetry.io/otel` and `go.opentelemetry.io/otel/trace` to `v1.47.0`, `github.com/go-playground/validator/v10` to `v10.30.5`, and `github.com/gabriel-vasile/mimetype` to latest unretracted version.

### Documentation
- AI Agent Skills & Context Routing: Added portable multi-model `AGENTS.md` router and 5 modular Agent Skills (`skills/go-libs`, `skills/go-libs-resilience`, `skills/go-libs-http-gin`, `skills/go-libs-data-security`, `skills/go-libs-foundation`), plus `docs_truth_test.go` coverage across `AGENTS.md` and `skills/`.

## [0.3.2] - 2026-10-01

### Added
- **`async`**: Concurrency orchestration package with panic-safe `Go`, context-aware `GoCtx`, fan-out `Parallel` with first-error cancellation, and bounded `ParallelLimit` using semaphores for worker quota protection.
- **`fsm`**: Declarative in-memory Finite State Machine with $O(1)$ compiled transition table lookups, `CanTransition`, and structured `ValidateTransition` errors.
- **`uuidutil`**: Centralized RFC 4122 UUID manipulation helpers (`New`, `NewString`, `ParsePtr`, `MustParse`, `IsValid`, `IsNil`).
- **`pagination`**: Added `PaginateSlice[T any]` and `PageMeta` in `slice.go` for bounds-safe generic slice slicing preventing out-of-bounds slice indexing.
- **`jwks`**: Thread-safe in-memory cached ECDSA P-256 JWKS public key resolver with 2-hour TTL and network-interruption stale fallback.
- **`ginmw`**:
  - `RequireTenant` middleware with flexible source extraction (Gin context, claims, `x-tenant-id` header, or query parameters) and role-based bypass (`WithBypassRoles`).
  - Standardized JSON response helpers (`RespondSuccess`, `RespondCreated`, `RespondError`, `RespondErrorWithDetail`) implementing JSend-compatible `Envelope[T any]`.
  - Lock-free, low-latency RED metrics middleware (`REDMetrics`) and Prometheus text/JSON `/metrics` endpoint handler (`MetricsEndpoint`).

## [0.3.1] - 2026-09-24

### Security & Hardening
- Dependency Updates: Bumped `github.com/gin-gonic/gin` to v1.12.0, `github.com/jackc/pgx/v5` to v5.11.0, `golang.org/x/crypto` to v0.57.0, and `golang.org/x/sync` to v0.23.0 to resolve downstream security advisories including transitive `quic-go` vulnerabilities.
- OpenSSF Scorecard & CI Pinning: Corrected repository paths and OpenSSF Scorecard configuration for `abeta-dev/go-libs`, and pinned GitHub Actions across all workflows to immutable commit SHAs.

### Added
- CI & Quality Gate: Introduced unified CI Quality Gate workflow with intelligent path filtering (`dorny/paths-filter`) to optimize build times and conserve CI minutes.
- Documentation Portal: Added GitHub Pages deployment workflow deploying the interactive web portal for enterprise library documentation.

### Changed
- Repository Attribution: Standardized canonical documentation links, code of conduct, and security disclosure policies to `abeta-dev`.

## [0.3.0] - 2026-09-17

### Highlights
- **Pre-1.0 Minor Reconciliation & Release Baseline**: Reconciled branch history following PR #18 integration and cut monotonic minor version `v0.3.0` to establish clean-slate architecture and prevent version drift across downstream consumers.
- **Cryptographic Release Verification & Manifest Provenance**: Integrated `scripts/verify_release.sh` into release workflows, generating cryptographically verified `release-manifest.json` with bounded exponential proxy retry backoff (5 attempts, isolated `GOMODCACHE`), SHA-256 module digests, and read-only cache permission safety.
- **Downstream Baseline Audit**: Added `scripts/verify_release_baseline.sh` and `docs/RELEASE_BASELINE.md` for historical release verification against Go module proxy and checksum database.
- **Automated Shell & Release Verification Guards**: Introduced `scripts/test_shell_compatibility.sh`, `scripts/test_release_scripts.sh`, and `scripts/test_release_workflow.sh` ensuring strict Bash 3.2 portability, 90-day manifest artifact retention, and release immutability.
- **Dynamic Truth-Gate & Coverage Enforcement**: Fully synchronized 96.0% measured statement coverage across all documentation, meta tags, and web portal, enforced by AST-based `docs_truth_test.go` and Go 1.26.0+ toolchain baseline assertions.

### Added
- logger: Decoupled `Sampler` interface and `WithSampler` functional option for custom log sampling algorithms.
- httpclient: `DefaultMaxRetryBodySize` constant defining 10MB memory threshold for retry body buffering.
- db: `CopyDBTX` interface extending `DBTX` with `CopyFrom` bulk ingestion.
- CI & Release Pipelines: Added `scripts/verify_release.sh` generating `release-manifest.json` with multi-attempt proxy backoff.
- Baseline Verifier: Added `scripts/verify_release_baseline.sh` and `docs/RELEASE_BASELINE.md` for downstream module integrity checks.
- Test Guards: Added `scripts/test_shell_compatibility.sh`, `scripts/test_release_scripts.sh`, and `scripts/test_release_workflow.sh`.

### Changed
- `logger`: Decoupled `SamplingHandler` from `ratelimit`; instantiates an internal token-bucket sampler when no custom sampler is supplied.
- `httpclient`: Bounded retry buffering using `io.LimitReader`; streams exceeding `DefaultMaxRetryBodySize` are executed as a single attempt without replay buffering.
- `db`: Streamlined `DBTX` interface to `Exec`, `Query`, and `QueryRow`; batch `CopyFrom` moved to segregated `CopyDBTX` interface.
- Release Workflow: Configured `.github/workflows/release.yml` to automatically verify immutable release artifacts, attach `release-manifest.json` to GitHub releases, and retain artifacts for 90 days.
- Documentation: Updated baseline toolchain to Go 1.26.0+ and synchronized overall statement coverage to 96.0%.

### Fixed
- Cache Cleanup Permissions: Prepended `chmod -R u+w` before `rm -rf` on temporary module caches and test fixtures, preventing permission errors on read-only Go cache trees.
- Prerequisite Validation: Added checks for `python3` in `verify_release.sh` and `bc` in `check_coverage.sh`.
- Version Check Regex: Hardened stale version regex in `check_version.sh` to be backtick-tolerant.
- `httputil`: Preserved raw error transparency in `ErrorFromDomain` returning `err.Error()` verbatim.

## [0.2.1] - 2026-09-17

### Highlights
- **Decoupled Logger Sampler (`logger/sampler.go`)**: Eliminated architectural layering breach by removing dependency on `ratelimit`. Defined standalone `Sampler` interface and an internal lock-synchronized token-bucket sampler with zero third-party dependencies.
- **Bounded HTTP Client Retry Buffering (`httpclient/roundtripper.go`)**: Bounded memory ingestion on retries with `DefaultMaxRetryBodySize` (10MB) via `io.LimitReader`. Oversized streaming request bodies bypass buffering and execute as a single attempt without rewind to prevent process OOM.
- **Interface Segregation on `db.DBTX` (`db/context.go`)**: Segregated core querier interface `DBTX` (`Exec`, `Query`, `QueryRow`) from bulk copy operations, introducing `CopyDBTX` for `CopyFrom`.
- **Raw Error Transparency (`httputil/response.go`)**: Preserved transparent `err.Error()` propagation in `ErrorFromDomain` without unrequested sanitization.

### Added
- logger: Decoupled `Sampler` interface and `WithSampler` functional option for custom log sampling algorithms.
- httpclient: `DefaultMaxRetryBodySize` constant defining 10MB memory threshold for retry body buffering.
- db: `CopyDBTX` interface extending `DBTX` with `CopyFrom` bulk ingestion.

### Changed
- `logger`: Decoupled `SamplingHandler` from `ratelimit`; instantiates an internal token-bucket sampler when no custom sampler is supplied.
- `httpclient`: Bounded retry buffering using `io.LimitReader`; streams exceeding `DefaultMaxRetryBodySize` are executed as a single attempt without replay buffering.
- `db`: Streamlined `DBTX` interface to `Exec`, `Query`, and `QueryRow`; batch `CopyFrom` moved to segregated `CopyDBTX` interface.

### Fixed
- Source Formatting: Applied canonical `gofmt` to `circuitbreaker/consecutive_test.go` and `httpclient/roundtripper_test.go`.
- `httputil`: Verified raw error transparency in `ErrorFromDomain` returning `err.Error()` verbatim.

## [0.2.0] - 2026-09-17

### Highlights
- **PostgreSQL Distributed Idempotency Store (`idempotency/postgres.go` with `db.DBTX`)**: High-performance, production-ready distributed idempotency store using two-phase atomic locking (`Lock` and `Save`) over any `db.DBTX` connection pool or transaction. Features automatic lock expiration recovery, status conflict detection, SHA-256 payload fingerprint validation, and configurable lock/response TTLs.
- **PostgreSQL Atomic Distributed Rate Limiter (`db/ratelimit.go`)**: Clustered, atomic sliding-window rate limiter powered by PostgreSQL CTE queries over `db.DBTX`. Synchronizes request counters across multi-pod deployments without Redis or external infrastructure.
- **Decoupled Universal `net/http` Standard Middleware**: Universal middleware implementations adhering strictly to standard Go `func(http.Handler) http.Handler` signatures:
  - `httputil.CORS`: Flexible CORS handling with credential support, exposed headers, configurable max age, and wildcard/origin validation.
  - `telemetry.Middleware`: W3C distributed tracing extraction and automatic OpenTelemetry span instrumentation.
  - `logger.Middleware`: Structured access logging using standard library `log/slog` with latency tracking, status capture, and request ID correlation.
  - `idempotency.Middleware`: End-to-end HTTP idempotency filter with in-memory or PostgreSQL stores, automatic payload caching, concurrent in-progress 409 Conflict handling, and replay headers.
- **Utility API Consolidation**: Removed redundant standard-library wrappers in favor of idiomatic Go loops and the `slices` and `maps` packages. Stabilized and expanded high-value algorithmic extensions: `sliceutil.Chunk`, `sliceutil.GroupBy`, `sliceutil.Unique`, `sliceutil.Flatten`, `sliceutil.Reduce`, and `maputil.Merge`.
- **Reference Microservice (`examples/microservice`) Updates**: Enhanced reference implementation demonstrating production best practices, item batching via `sliceutil.Chunk`, clean loops, and composition of operational primitives.

### Compatibility Notice
Clean-slate architecture: No backward compatibility preserved. Legacy deprecated interfaces and backwards-compatibility shims have been dropped, as no external developers or downstream production systems are actively consuming pre-release revisions.

### Added
- idempotency: PostgreSQL Distributed Idempotency Store (`PGStore`, `NewPGStore`, `WithPGLockTTL`, `WithPGResponseTTL`, `WithPGTableName`) backed by `db.DBTX` for distributed two-phase atomic locking, conflict mitigation, and crash recovery.
- idempotency: Universal `net/http` standard idempotency middleware (`Middleware`, `MiddlewareOptions`, `MiddlewareOption`, `WithHeaderName`, `WithEnforceHeader`, `WithIgnoredMethods`, `WithStatusCodeMatcher`).
- db: PostgreSQL Atomic Distributed Rate Limiter (`PGRateLimiter`, `NewPGRateLimiter`, `WithPGRateLimiterTableName`, `WithPGRateLimiterTimeout`) implementing sliding window rate limiting via `DBTX`.
- httputil: Decoupled universal `net/http` standard CORS middleware (`CORS`, `CORSConfig`, `DefaultCORSConfig`).
- telemetry: Decoupled universal `net/http` standard OpenTelemetry tracing middleware (`Middleware`, `MiddlewareOption`, `WithPropagator`).
- logger: Decoupled universal `net/http` standard structured logging middleware (`Middleware`, `MiddlewareOption`, `WithLogger`, `WithRequestIDHeader`, `WithExtraAttributes`).

### Changed
- `sliceutil`: Pruned redundant standard-library duplication; expanded and stabilized algorithmic utilities: `Chunk`, `GroupBy`, `Unique`, `Flatten`, `Reduce`, `First`.
- `maputil`: Pruned redundant standard-library duplication in favor of `maps`; retained zero-dependency extensions: `Merge`, `Filter`.
- `examples/microservice`: Updated reference microservice showcasing `sliceutil.Chunk` for item batch processing, clean standard filtering loops, and universal middleware composition.
- `securityheaders`: Transitioned `securityheaders.New(cfg Config)` to functional options `securityheaders.New(opts ...Option)` with `WithServerName`, `WithHSTSMaxAge`, `WithCSP`, `WithPermissionsPolicy`.
- `telemetry`: Transitioned `telemetry.NewTracerProvider(cfg Config)` to functional options `telemetry.NewTracerProvider(opts ...Option)` with `WithServiceName`, `WithServiceVersion`, `WithEnvironment`, `WithSampleRate`.
- `cryptoutil`: `ComparePassword` wraps malformed password hashes with sentinel `ErrInvalidHash`.
- `ginmw`: `Idempotency` logs store errors during `Lock`, `Unlock`, and `Save` operations.

### Removed (BREAKING)
- `sliceutil`: Removed redundant standard-library wrapper APIs.
- `maputil`: Removed redundant standard-library wrapper APIs.
- `circuitbreaker`: Removed redundant type alias `CircuitBreaker` and deprecated `New(...)` constructor; use `ConsecutiveBreaker` and `NewConsecutiveBreaker(...)` instead.
- `cache`: Removed redundant `NewTTL[T]` constructor; use `NewTypedCache[T]` instead.
- `httpclient`: Removed redundant `WithTimeout` alias; use `WithTotalTimeout` instead.
- `ratelimit`: Removed unexported pass-through wrappers `realIP`, `isTrusted`, `extractIP`, `parseTrustedProxies`.

### Fixed
- `cache`, `circuitbreaker`, `ratelimit`: Added lazy initialization guards to `TypedCache`, `ConsecutiveBreaker`, `RatioBreaker`, `TokenBucketLimiter`, and `SlidingWindowLimiter` so `var x T{}` zero-values execute safely without panicking.
- Dependencies: Bumped `golang.org/x/crypto` from `v0.55.0` to `v0.56.0` to eliminate CVEs `GO-2026-6354` and `GO-2026-6355`.

### Security
- Workflows: Pinned all GitHub Actions to immutable 40-character commit SHAs.
- Containers: Pinned base container images in `examples/microservice/Dockerfile` to immutable `@sha256:` digests.
- Least Privilege: Set top-level `permissions: read-all` across all GitHub Actions workflows.
- SAST: Added automated GitHub CodeQL analysis workflow for continuous static application security testing.

## [0.1.0] - 2026-09-14

### Compatibility Notice
Clean-slate architecture: No backward compatibility preserved. Legacy deprecated interfaces and backwards-compatibility shims have been dropped, as no external developers or downstream production systems are actively consuming pre-release revisions.

### Added
- apperror: Structured application errors with canonical machine-readable error codes (`Code`), human-readable messages, structured details, and cause wrapping.
- bodylimit: HTTP request body size limiting middleware wrapping `http.MaxBytesReader` (`New`, `MB`, `KB`).
- cache: In-memory TTL cache with 16-way striped mutex locking, singleflight stampede protection, and configurable eviction policies (`Cache`, `TypedCache`, `NewTypedCache`, `EvictionPolicy`, `WithEvictionPolicy`, `WithCapacity`).
- circuitbreaker: Consecutive-failure and failure-ratio circuit breakers with 3-state machine, single-probe half-open state, and context cancellation safety (`Breaker`, `ConsecutiveBreaker`, `RatioBreaker`, `NewConsecutiveBreaker`, `NewRatioBreaker`, `State`).
- clock: Mockable time interfaces (`Clock`, `Timer`, `Ticker`) with production `RealClock` and deterministic advanceable `FakeClock` (`NewReal`, `NewFake`).
- cryptoutil: Bcrypt password hashing (`HashPassword`, `ComparePassword`, `IsCorrectPassword`) and cryptographically secure password generation (`GenerateTempPassword`).
- db: PostgreSQL connection pool lifecycle management, context-aware querier retrieval, and distributed rate limiting (`Connect`, `GetQuerier`, `DBTX`, `WithMaxConns`, `WithMinConns`, `NewPGRateLimiter`, `PGRateLimiter`).
- env: Type-safe environment variable parsing with defaults (`String`, `Int`, `Bool`, `Duration`, `MustString`, `MustInt`).
- ginmw: HTTP middleware suite for Gin covering CORS (`CORS`), structured access logging (`Logger`), panic recovery (`Recovery`), correlation IDs (`RequestID`), security headers (`SecurityHeaders`), distributed tracing (`Telemetry`), and idempotency (`Idempotency`).
- health: HTTP health, readiness, and liveness probe handlers with pluggable dependency checkers (`New`, `Checker`, `Service`, `LivenessHandler`, `ReadinessHandler`, `Response`).
- httpclient: Resilient HTTP client pipeline composing rate limiting (`WithRateLimiter`), circuit breaking (`WithCircuitBreaker`), retry with backoff (`WithRetry`), timeouts (`WithTotalTimeout`, `WithPerAttemptTimeout`), and telemetry (`WithMetrics`, `WithTelemetry`, `New`, `NewRoundTripper`).
- httputil: Standardized JSON envelope responses, domain error translation, and universal CORS middleware (`OK`, `Created`, `NoContent`, `Error`, `ErrorFromDomain`, `WriteJSON`, `APIError`, `CORS`, `CORSConfig`).
- idempotency: Two-phase atomic idempotency locking, in-memory store, PostgreSQL distributed store, and universal HTTP middleware (`Store`, `MemoryStore`, `NewMemoryStore`, `PGStore`, `NewPGStore`, `Middleware`, `Record`, `Response`).
- logger: Context-aware structured logging with `slog` context propagation, log rate sampling, sensitive field redaction, and HTTP middleware (`Default`, `WithContext`, `FromContext`, `NewSamplingHandler`, `NewRedactingHandler`, `Middleware`).
- maputil: Generic, zero-dependency map operations (`Merge`, `Filter`).
- metrics: Framework-agnostic instrumentation interfaces (`Counter`, `Gauge`, `Histogram`) with zero-allocation no-op fallbacks (`NoopCounter`, `NoopGauge`, `NoopHistogram`).
- pagination: Offset and cursor pagination parameter parsing, SQL calculations, and response envelopers (`Parse`, `Params`, `TotalPages`, `Response`, `ParseCursor`, `CursorResponse`).
- ratelimit: Multi-algorithm rate limiting (`Limiter`, `TokenBucketLimiter`, `SlidingWindowLimiter`, `NewTokenBucket`, `NewSlidingWindow`, `NewWithLimiter`) with trusted proxy CIDR parsing.
- rbac: Role-based access control evaluator supporting multi-segment wildcard pattern matching (`Engine`, `NewEngine`, `Match`, `HasPermission`, `HasAnyPermission`, `HasAllPermissions`).
- rbaccontext: Standard context permission attachment and evaluation helpers (`WithPermissions`, `Permissions`, `Can`, `CanAny`, `CanAll`).
- recovery: Panic recovery middleware with structured stack trace logging and OpenTelemetry error recording (`Middleware`, `Option`, `WithLogger`).
- requestid: HTTP middleware injecting and propagating canonical correlation identifiers (`Header`, `Middleware`, `FromContext`).
- retry: Context-aware retry execution supporting constant, linear, exponential, and full jitter backoff strategies (`Do`, `DoWithResult`, `Config`, `Strategy`, `Constant`, `Linear`, `Exponential`, `ExponentialJitter`).
- securityheaders: OWASP recommended defensive HTTP security headers middleware (`New`, `Default`, `Config`, `DefaultConfig`).
- shutdown: Graceful OS signal interception and coordinated concurrent resource teardown manager (`Manager`, `New`, `Hook`).
- sliceutil: Generic algorithmic slice operations (`Reduce`, `GroupBy`, `Chunk`, `Unique`, `Flatten`, `First`).
- stringutil: Sensitive data masking (`MaskEmail`, `MaskPhone`), string truncation (`Truncate`), and cryptographically secure random string generation (`RandomSecureString`, `RandomAlphanumeric`).
- telemetry: OpenTelemetry trace provider initialization, composite text map propagation, span lifecycle helpers, and universal HTTP middleware (`InitProvider`, `NewTracerProvider`, `TracerProvider`, `Config`, `StartSpan`, `Middleware`).
- timeutil: UTC and timezone conversions, heuristic date parsing (`ParseTime`), and business day calculations (`AddBusinessDays`, `BusinessDays`, `BusinessDaysBetween`).
- validation: Request validation error formatting translating validator errors into structured client responses (`FieldError`, `FormatErrors`).
- workerpool: Bounded concurrent worker pool with task queue and saturation handling (`Pool`, `New`, `Submit`, `SubmitContext`).

### Known limitations
- In-memory cache: local per-process only, no distributed clustering.
- Idempotency store: in-memory store provided for single-node testing; production multi-pod clusters should use `PGStore` for distributed atomic locking.
- Rate limiting: in-memory `TokenBucket` and `SlidingWindow` provided for single-node deployments; production multi-pod clusters should use `PGRateLimiter` for distributed PostgreSQL synchronization.
- Packages in Early maturity tier: `cache`, `db`, `idempotency`, `logger`, `ratelimit`, `telemetry`, `clock`, `httpclient`.
