---
name: go-libs-foundation
description: Foundational Go utilities, deterministic feature flags, RFC 8693 impersonation safety guards, WGS84 geospatial/geofencing, bounded CSV ingestion, FSRS v4.5 spaced repetition, typed layered config resolution, O(n) safe Markdown link sanitization, generic LWW delta-sync, OTP/secret & free-text/map PII scrubbing, strict ISO date & fiscal-year helpers, and domain error handling using github.com/abeta-dev/go-libs@v0.14.0 (apperror, configlayer, csvimport, deltasync, env, featureflag, geoutil, impersonation, markdownutil, piimask, sliceutil, spacedrep, maputil, stringutil, timeutil, uuidutil — 100.0% statement coverage). Use when modeling domain errors, evaluating tenant feature flags with deterministic SHA-256 rollout bucketing, enforcing read-only RFC 8693 impersonation policies, computing Haversine distances/geofences/ETAs, ingesting bounded CSVs, scheduling FSRS v4.5 spaced repetition, resolving layered config rules, sanitizing Markdown links, parsing environment config, merging multi-device deltas, scrubbing PII/secrets/maps, or manipulating slices, maps, strings, dates/calendar/business days/fiscal years, and RFC 9562 UUIDv7 / UUIDv4 identifiers.
---

# `go-libs-foundation` Subskill (`@v0.14.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/apperror`
- `github.com/abeta-dev/go-libs/configlayer`
- `github.com/abeta-dev/go-libs/csvimport`
- `github.com/abeta-dev/go-libs/deltasync`
- `github.com/abeta-dev/go-libs/env`
- `github.com/abeta-dev/go-libs/featureflag`
- `github.com/abeta-dev/go-libs/geoutil`
- `github.com/abeta-dev/go-libs/impersonation`
- `github.com/abeta-dev/go-libs/markdownutil`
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

Fail fast at process startup (`main.go`) using `env.MustString("DATABASE_URL")`, `env.MustInt("WORKERS")`, `env.String("PORT", "8080")`, `env.Int("MAX_CONNS", 25)`, `env.Bool("DEBUG", false)`, and `env.Duration("TIMEOUT", 5*time.Second)`.

## 3. Generic Slice & Map Operations (`sliceutil`, `maputil`)

- **`sliceutil`**: `sliceutil.Chunk(items, 500)`, `sliceutil.GroupBy(items, keyFn)`, `sliceutil.Unique(items)`, `sliceutil.Flatten(nested)`, `sliceutil.Reduce(items, init, fn)`, and `sliceutil.First(items, pred)`.
  - *(Note: For simple slice mapping/filtering or map keys/values, use standard library `slices`/`maps` packages; do not reference removed `sliceutil` or `maputil` helpers).*
- **`maputil`**: `maputil.Merge(m1, m2)` and `maputil.Filter(m, pred)`.

## 4. String Masking, Time & UUIDv4/UUIDv7 Helpers (`stringutil`, `timeutil`, `uuidutil`)

- **`piimask`**: Rune-safe DPDP/GDPR consent & audit masking via `piimask.MaskPersonName(name)`, `piimask.MaskIdentifier(id, keepLast)`, deterministic salted SHA-256 IP digests via `piimask.HashClientIP(ip, salt)`, OTP/Bearer/API-key scrubbing via `piimask.ScrubOTPsAndSecrets(text)`, configurable free-text PII scrubbing via `piimask.ScrubText(text, opts...)` (`WithRedactEmails`, `WithRedactPhones`, `WithRedactNumericIDs`, `WithRedactTaxIDs`, `WithRedactSecrets`), and recursive non-mutating map/slice redaction via `piimask.ScrubMap(m, sensitiveKeys...)`.
- **`geoutil`**: WGS84 spherical geometry via `geoutil.Point`, `geoutil.HaversineMeters(a, b)`, `geoutil.BearingDegrees(a, b)`, circular geofencing (`geoutil.CircularGeofence`, `geoutil.EvaluateCircular`), boundary-safe polygonal containment (`geoutil.PointInPolygon`), and travel ETA estimation (`geoutil.EstimateETAMinutes`).
- **`csvimport`**: Memory-bounded CSV ingestion via `csvimport.Parse(r, specs, csvimport.DefaultOptions())` with UTF-8 BOM stripping, `csvimport.NormalizeHeader`, `ColumnSpec` alias mapping, ragged-row safety, blank-row skipping, and 1-based line numbers.
- **`spacedrep`**: Deterministic pure-math FSRS v4.5 spaced-repetition scheduling via `spacedrep.Retrievability(elapsedDays, stability)` and `spacedrep.Next(card, rating, now, spacedrep.DefaultConfig())`.
- **`deltasync`**: Generic bidirectional Last-Write-Wins delta synchronization via `deltasync.MergeLWW(local, incoming, deviceID, sinceCursorMs, allowedTypes)` and tombstone compaction via `deltasync.PruneTombstones(records, olderThanMs)`.
- **`configlayer`**: Generic typed layered configuration resolver via `configlayer.ResolveInt`, `configlayer.ResolveBool`, and `configlayer.ResolveString` with `PolicyLastWins`, `PolicyMostRestrictiveMin`, `PolicyMostRestrictiveMax`, `PolicyMostRestrictiveAND`, `PolicyMostRestrictiveOR`, string `Allowed` enforcement, and hard `[Min, Max]` bounds clamping.
- **`featureflag`**: Zero-dependency deterministic feature-flag registry via `featureflag.NewRegistry(store, featureflag.WithTTL(15*time.Second), featureflag.WithNow(clockFn))` backed by `featureflag.Store` / `featureflag.NewMemoryStore(...)`, evaluating `Evaluate` / `IsEnabled` / `ResolveAll` with 5-step precedence (tenant override -> global disabled -> 0% rollout -> 100% rollout -> deterministic SHA-256 `featureflag.Bucket(tenantID, key)`), generation-guarded instant write invalidation (`UpsertFlag`, `SetTenantOverride`, `DeleteTenantOverride`, `Invalidate`, `InvalidateTenant`), and fail-safe `Flag.DefaultOn` fallback.
- **`impersonation`**: Zero-dependency RFC 8693 actor-subject impersonation safety guard via `impersonation.EvaluateRequest(method, rawPath, session, impersonation.DefaultPolicy(), now)` with fail-closed `impersonation.NormalizePath` (rejecting `..`, backslashes, null/control bytes, invalid encodings, and double-encoded separators with `ErrPathTraversal`), session expiry checks (`ErrSessionExpired`), always-blocked sensitive path prefixes/suffixes/`BlockedPathMatcher` (`ErrPathBlocked`), `AllowedReadOnlyPostPaths` exact/template POST allowlisting, `EffectiveMode` read-only default/downgrade (`ModeReadOnly`, `ModeFull`, `ErrInvalidMode`, `ErrMutationBlocked`), and context propagation (`WithSession`, `SessionFromContext`).
- **`markdownutil`**: Single-pass `O(n)` safe Markdown inline link neutralization (`markdownutil.SanitizeLinks`) and extraction (`markdownutil.ExtractLinks`) with `DefaultLinkValidator` allowing only `http://`, `https://`, and `mailto:` while resisting adversarial unbalanced brackets/parentheses.
- **`stringutil`**: `stringutil.MaskEmail(email)`, `stringutil.MaskPhone(phone)`, `stringutil.Truncate(s, n)`, `stringutil.FirstNonEmpty(values...)`, `stringutil.NullIfBlank(s)`, `stringutil.RandomAlphanumeric(n)`, `stringutil.RandomSecureString(n)`, `stringutil.PrefixedID(prefix, n)`, and `stringutil.PrefixedIDFromReader(r, prefix, n)`.
- **`timeutil`**: `timeutil.DateOnly(t)`, `timeutil.ParseISODate(raw)`, `timeutil.CalendarDaysBetween(start, end, loc)`, `timeutil.FiscalYearRange(t, startMonth, loc)`, `timeutil.AddBusinessDays(t, days)`, `timeutil.BusinessDays(start, end)`, `timeutil.StartOfDay(t, loc)`, `timeutil.EndOfDay(t, loc)`, `timeutil.NowIn(tz)`.
- **`uuidutil`**:
  - Time-ordered RFC 9562 UUIDv7 (recommended for B-Tree database primary keys): `uuidutil.NewV7()` (`uuid.UUID`) and `uuidutil.NewV7String()` (`string`).
  - Random RFC 4122 UUIDv4 & parsing/validation: `uuidutil.New()`, `uuidutil.NewString()`, `uuidutil.Parse(s)`, `uuidutil.ParsePtr(s)`, `uuidutil.MustParse(s)`, `uuidutil.IsValid(s)`, `uuidutil.IsNil(id)`, `uuidutil.Nil`.
