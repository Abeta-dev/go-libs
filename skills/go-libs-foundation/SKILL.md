---
name: go-libs-foundation
description: Foundational Go utilities, process build metadata, cryptographic prefixed IDs, singleflight TTL-cached clamped runtime settings, deterministic feature flags, RFC 8693 impersonation safety guards, E.164 phone normalization & privacy-safe masking, WGS84 geospatial/geofencing, bounded CSV ingestion, FSRS v4.5 spaced repetition, typed layered config resolution, O(n) safe Markdown link sanitization, generic LWW delta-sync, OTP/secret & free-text/contact-link/map PII scrubbing, strict ISO date & fiscal-year helpers, and domain error handling using github.com/abeta-dev/go-libs@v0.25.0 (apperror, buildinfo, configlayer, csvimport, deltasync, env, featureflag, geoutil, idgen, impersonation, markdownutil, phoneutil, piimask, runtimesettings, sliceutil, spacedrep, maputil, stringutil, timeutil, uuidutil — 100.0% statement coverage). Use when modeling domain errors, loading runtime settings or .env files, generating prefixed IDs, reading build VCS metadata, evaluating tenant feature flags, enforcing read-only RFC 8693 impersonation policies, normalizing/validating/splitting/masking E.164 phone numbers, computing Haversine distances/geofences/ETAs, ingesting bounded CSVs, scheduling FSRS v4.5 spaced repetition, resolving layered config rules, sanitizing Markdown links, merging multi-device deltas, scrubbing PII/secrets/maps, or manipulating slices, maps, strings, dates/calendar/business days/fiscal years, and RFC 9562 UUIDv7 / UUIDv4 identifiers.
---

# `go-libs-foundation` Subskill (`@v0.25.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/apperror`
- `github.com/abeta-dev/go-libs/buildinfo`
- `github.com/abeta-dev/go-libs/configlayer`
- `github.com/abeta-dev/go-libs/csvimport`
- `github.com/abeta-dev/go-libs/deltasync`
- `github.com/abeta-dev/go-libs/env`
- `github.com/abeta-dev/go-libs/featureflag`
- `github.com/abeta-dev/go-libs/geoutil`
- `github.com/abeta-dev/go-libs/idgen`
- `github.com/abeta-dev/go-libs/impersonation`
- `github.com/abeta-dev/go-libs/markdownutil`
- `github.com/abeta-dev/go-libs/phoneutil`
- `github.com/abeta-dev/go-libs/runtimesettings`
- `github.com/abeta-dev/go-libs/sliceutil`
- `github.com/abeta-dev/go-libs/spacedrep`
- `github.com/abeta-dev/go-libs/maputil`
- `github.com/abeta-dev/go-libs/piimask`
- `github.com/abeta-dev/go-libs/stringutil`
- `github.com/abeta-dev/go-libs/timeutil`
- `github.com/abeta-dev/go-libs/uuidutil`

## 1. Domain Error Taxonomy (`apperror`)

Never return raw database or internal errors (`pgx.ErrNoRows`, SQL syntax errors) directly to HTTP clients. Construct typed `*apperror.Error` instances so `httputil.ErrorFromDomain` and `ginmw.ErrorHandler` map them deterministically to HTTP status codes:

| Constructor | Error Code | Typical Use |
| :--- | :--- | :--- |
| `apperror.BadRequest(msg)` | `CodeBadRequest` (`400`) | Malformed input or business rule violation |
| `apperror.Unauthorized(msg)` | `CodeUnauthorized` (`401`) | Missing or expired JWT |
| `apperror.Forbidden(msg)` | `CodeForbidden` (`403`) | RBAC permission denied |
| `apperror.NotFound(msg)` | `CodeNotFound` (`404`) | Entity lookup miss |
| `apperror.Conflict(msg)` | `CodeConflict` (`409`) | Duplicate idempotency key or state conflict |
| `apperror.Internal(cause)` | `CodeInternal` (`500`) | Unexpected infrastructure failure (cause wrapped, never leaked) |

Inspect error codes using `apperror.Is(err, apperror.CodeNotFound)` and `apperror.CodeOf(err)`.

## 2. Typed Environment Configuration (`env`)

Fail fast at process startup (`main.go`) using `env.MustString("DATABASE_URL")`, `env.MustInt("WORKERS")`, `env.String("PORT", "8080")`, `env.Int("MAX_CONNS", 25)`, `env.Float64("SAMPLE_RATE", 0.5)`, `env.Bool("DEBUG", false)`, `env.Duration("TIMEOUT", 5*time.Second)`, `env.Slice("ORIGINS", ",", nil)`, and zero-dependency `.env` loading via `env.LoadDotEnv(".env")` / `env.LoadDotEnvOverload` / `env.ParseDotEnv`.

## 3. Generic Slice & Map Operations (`sliceutil`, `maputil`)

- **`sliceutil`**: `sliceutil.Chunk(items, 500)`, `sliceutil.GroupBy(items, keyFn)`, `sliceutil.Unique(items)`, `sliceutil.Flatten(nested)`, `sliceutil.Reduce(items, init, fn)`, and `sliceutil.First(items, pred)`.
  - *(Note: For simple slice mapping/filtering or map keys/values, use standard library `slices`/`maps` packages; do not reference removed `sliceutil` or `maputil` helpers).*
- **`maputil`**: `maputil.Merge(m1, m2)` and `maputil.Filter(m, pred)`.

## 4. String Masking, Time & UUIDv4/UUIDv7 Helpers (`stringutil`, `timeutil`, `uuidutil`)

- **`piimask`**: Rune-safe DPDP/GDPR consent & audit masking via `piimask.MaskPersonName(name)`, `piimask.MaskIdentifier(id, keepLast)`, keyed HMAC-SHA256 IP digests via `piimask.HMACClientIP(ip, key)` (preferred over deprecated `HashClientIP`), OTP/Bearer/Basic-auth/API-key scrubbing via `piimask.ScrubOTPsAndSecrets(text)`, configurable free-text & contact-link (`wa.link/`, `chat.whatsapp.com/`, `wa.me/`, `t.me/`) PII scrubbing via `piimask.ScrubText` / `piimask.ScrubTextWithOptions` (`WithRedactEmails`, `WithRedactPhones`, `WithRedactNumericIDs`, `WithRedactTaxIDs`, `WithRedactSecrets`, `WithRedactContactLinks`, `WithPlaceholder`, `WithCategoryPlaceholder` with `ScrubCategory`), and recursive non-mutating map/`http.Header`/`url.Values`/slice redaction via `piimask.ScrubMap(m, sensitiveKeys...)`.
- **`geoutil`**: WGS84 spherical geometry via `geoutil.Point`, `geoutil.HaversineMeters(a, b)`, `geoutil.BearingDegrees(a, b)`, circular geofencing (`geoutil.CircularGeofence`, `geoutil.EvaluateCircular`), boundary-safe polygonal containment (`geoutil.PointInPolygon`), and travel ETA estimation (`geoutil.EstimateETAMinutes`).
- **`csvimport`**: Memory-bounded CSV ingestion via `csvimport.Parse` or `csvimport.ParseWithOptions(r, specs, csvimport.WithLazyQuotes(true), csvimport.WithTruncateOnRowLimit(true))` with UTF-8 BOM stripping, `csvimport.NormalizeHeader`, `ColumnSpec` alias mapping, `Result.Truncated`, ragged-row safety, blank-row skipping, and 1-based line numbers.
- **`runtimesettings`**: Singleflight TTL-cached runtime settings via `runtimesettings.New(source, runtimesettings.WithTTL(30*time.Second), runtimesettings.WithClock(fn))` backed by `Source`/`MapSource`/`FuncSource`/`WritableSource`/`WritableMapSource`, fail-safe last-known-good fallback on reload errors, clamped typed accessors (`Int`, `Float64`, `Duration`, `Bool`, `String`), schema-validated writable `Registry` (`NewRegistry`, `Definition`, `Entry`, `Kind*`, `Validate`, `Set`, `Reset`, `Get`, `List`, secret masking as `"***"`), and optional stdlib admin HTTP handler (`NewHTTPHandler`, `WithActorFunc`, `WithMaxBodyBytes`).
- **`idgen`**: Cryptographically random prefixed public IDs via `idgen.New("usr", idgen.WithAlphabet(idgen.AlphabetBase62), idgen.WithEntropyBytes(16))`, `idgen.MustNew`, `idgen.Validate`, `idgen.Split`, and reusable `idgen.NewGenerator`.
- **`buildinfo`**: Process build & VCS metadata via `buildinfo.Merge(buildinfo.Current(), overrides)` with `ShortCommit()`, `AppVersion()`, sanitized HTTP response header `HeaderValue()`, `Map()`, and `AnyMap()` ready for `health.WithMetadata`.
- **`spacedrep`**: Deterministic pure-math FSRS v4.5 spaced-repetition scheduling via `spacedrep.Retrievability(elapsedDays, stability)` and `spacedrep.Next(card, rating, now, spacedrep.DefaultConfig())`.
- **`deltasync`**: Generic bidirectional Last-Write-Wins delta synchronization via `deltasync.MergeLWW(local, incoming, deviceID, sinceCursorMs, allowedTypes, opts...)` (clamping far-future client timestamps to `DefaultMaxClockSkew` by default; configurable via `WithMaxClockSkew` and `WithClock`; `OriginDeviceID` is stamped server-side from `deviceID` unless `WithStampOrigin(false)`) and tombstone compaction via `deltasync.PruneTombstones(records, olderThanMs)`.
- **`configlayer`**: Generic typed layered configuration resolver via `configlayer.ResolveInt`, `configlayer.ResolveInt64`, `configlayer.ResolveBool`, and `configlayer.ResolveString` with `IntRule`, `Int64Rule`, `PolicyLastWins`, `PolicyMostRestrictiveMin`, `PolicyMostRestrictiveMax`, `PolicyMostRestrictiveAND`, `PolicyMostRestrictiveOR`, monotonic `PolicyPositiveCap` (`0` = unlimited vs strict positive upper cap), string `Allowed` enforcement, and hard `[Min, Max]` bounds clamping.
- **`featureflag`**: Zero-dependency deterministic feature-flag registry via `featureflag.NewRegistry(store, featureflag.WithTTL(15*time.Second), featureflag.WithNow(clockFn))` backed by `featureflag.Store` / `featureflag.NewMemoryStore(...)`, evaluating `Evaluate` / `IsEnabled` / `ResolveAll` with 5-step precedence (tenant override -> global disabled -> 0% rollout -> 100% rollout -> deterministic SHA-256 `featureflag.Bucket(tenantID, key)`), generation-guarded instant write invalidation (`UpsertFlag`, `SetTenantOverride`, `DeleteTenantOverride`, `Invalidate`, `InvalidateTenant`), and fail-safe `Flag.DefaultOn` fallback.
- **`impersonation`**: Zero-dependency RFC 8693 actor-subject impersonation safety guard via `impersonation.EvaluateRequest(method, rawPath, session, impersonation.DefaultPolicy(), now)` with fail-closed `impersonation.NormalizePath` (rejecting `..`, backslashes, null/control bytes, invalid encodings, and double-encoded separators with `ErrPathTraversal`), session expiry checks (`ErrSessionExpired`), always-blocked sensitive path prefixes/suffixes/`BlockedPathMatcher`/method-scoped `BlockedMethodPathMatcher` (`ErrPathBlocked`), `AllowedReadOnlyPostPaths` exact/template POST allowlisting (strictly deeper allowlisted POST paths unshadowed by broader prefixes), `EffectiveMode` read-only default/downgrade (`ModeReadOnly`, `ModeFull`, `ErrInvalidMode`, `ErrMutationBlocked`), and context propagation (`WithSession`, `SessionFromContext`).
- **`markdownutil`**: Single-pass `O(n)` safe Markdown inline link neutralization (`markdownutil.SanitizeLinks`) and extraction (`markdownutil.ExtractLinks`) with `DefaultLinkValidator` allowing only `http://`, `https://`, and `mailto:` while resisting adversarial unbalanced brackets/parentheses.
- **`phoneutil`**: Zero-dependency pure-stdlib ITU-T E.164 international phone normalization (`phoneutil.NormalizeE164`, handling `+`, `00`, trunk `0`, and avoiding double-prefixing 11..15 digit international inputs while rejecting non-ASCII/control/letter characters), zero-allocation strict validation (`phoneutil.IsValidE164`), gateway digits-only form (`phoneutil.StripPlus`), longest-prefix country calling code splitting (`phoneutil.SplitCountryCode`), and DPDP/GDPR-safe masking (`phoneutil.Mask`, `phoneutil.MaskPreserveLast` clamping visible digits so at least half are always masked).
- **`stringutil`**: `stringutil.MaskEmail(email)`, `stringutil.MaskPhone(phone)`, `stringutil.Truncate(s, n)`, `stringutil.FirstNonEmpty(values...)`, `stringutil.NullIfBlank(s)`, `stringutil.RandomAlphanumeric(n)`, `stringutil.RandomSecureString(n)`, `stringutil.PrefixedID(prefix, n)`, and `stringutil.PrefixedIDFromReader(r, prefix, n)`.
- **`timeutil`**: `timeutil.DateOnly(t)`, `timeutil.ParseISODate(raw)`, `timeutil.CalendarDaysBetween(start, end, loc)`, `timeutil.FiscalYearRange(t, startMonth, loc)`, `timeutil.AddBusinessDays(t, days)`, `timeutil.BusinessDays(start, end)`, `timeutil.StartOfDay(t, loc)`, `timeutil.EndOfDay(t, loc)`, `timeutil.NowIn(tz)`.
- **`uuidutil`**:
  - Time-ordered RFC 9562 UUIDv7 (recommended for B-Tree database primary keys): `uuidutil.NewV7()` (`uuid.UUID`) and `uuidutil.NewV7String()` (`string`).
  - Random RFC 4122 UUIDv4 & parsing/validation: `uuidutil.New()`, `uuidutil.NewString()`, `uuidutil.Parse(s)`, `uuidutil.ParsePtr(s)`, `uuidutil.MustParse(s)`, `uuidutil.IsValid(s)`, `uuidutil.IsNil(id)`, `uuidutil.Nil`.
