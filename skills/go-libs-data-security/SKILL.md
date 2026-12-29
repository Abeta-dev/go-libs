---
name: go-libs-data-security
description: Database pools (PostgreSQL pgxpool + embedded SQLite WAL helper), transactional helpers (db.WithTx, sqlite.WithImmediateTx), stateless HMAC-SHA256 admin/impersonation bearer tokens & env-safe password verification (admintoken), __Host- HMAC SSO cookie & reverse-proxy forward_auth middleware (forwardauth), deep upload content verification & lossless JPEG/PNG metadata stripping (fileguard), OAuth2 CSRF/PKCE/sealed AAD tokens, single-use StateStore/SealedStore, RedactError, safe callback redirect & error classifier (oauthstate), in-process bounded diagnostics ring buffers & RED latency snapshotter (obsring), fail-closed LRU JTI/subject revocation checker (revocation), HKDF AES-256-GCM field encryption with wire-compat options (fieldcrypto) and multi-KID AEAD FieldCipher + HMAC hex/Base64 + signed JSON tokens + bcrypt cryptography (cryptoutil), HMAC-SHA256 request auth (hmacauth), RBAC authorization, JWKS public key resolution, structured logging with value scrubbing and zero-OTel trace correlation (logger), and OpenTelemetry tracing (telemetry) using github.com/abeta-dev/go-libs@v0.25.0 (admintoken, db, sqlite, rbac, rbaccontext, hmacauth, jwks, cryptoutil, fieldcrypto, fileguard, forwardauth, oauthstate, obsring, revocation, telemetry, logger — 100.0% statement coverage).
---

# `go-libs-data-security` Subskill (`@v0.25.0` · `100.0%` coverage)

Packages covered:
- `github.com/abeta-dev/go-libs/admintoken`
- `github.com/abeta-dev/go-libs/db`
- `github.com/abeta-dev/go-libs/sqlite`
- `github.com/abeta-dev/go-libs/rbac`
- `github.com/abeta-dev/go-libs/rbaccontext`
- `github.com/abeta-dev/go-libs/hmacauth`
- `github.com/abeta-dev/go-libs/jwks`
- `github.com/abeta-dev/go-libs/cryptoutil`
- `github.com/abeta-dev/go-libs/fieldcrypto`
- `github.com/abeta-dev/go-libs/fileguard`
- `github.com/abeta-dev/go-libs/forwardauth`
- `github.com/abeta-dev/go-libs/oauthstate`
- `github.com/abeta-dev/go-libs/obsring`
- `github.com/abeta-dev/go-libs/revocation`
- `github.com/abeta-dev/go-libs/telemetry`
- `github.com/abeta-dev/go-libs/telemetry/otlp` (standalone submodule, separate `go.mod`)
- `github.com/abeta-dev/go-libs/logger`

## 1. PostgreSQL Pool, `DBTX` / `TxBeginner` & Transactions (`db`)

Connect using `db.Connect(ctx, dsn, db.WithMaxConns(25))`. Run atomic transactions with `db.WithTx(ctx, pool, fn)` (which accepts any `db.TxBeginner`, automatically injects the `pgx.Tx` into context via `db.WithQuerier(ctx, tx)`, and rolls back on error or panic). Repositories calling `db.GetQuerier(ctx, pool)` receive a `db.DBTX` that transparently executes against the active `pgx.Tx` inside `db.WithTx` or falls back to `*pgxpool.Pool`:

```go
pool, err := db.Connect(ctx, dsn, db.WithMaxConns(25))

err = db.WithTx(ctx, pool, func(txCtx context.Context, tx pgx.Tx) error {
	// db.WithTx already binds tx into txCtx via db.WithQuerier(ctx, tx)
	querier := db.GetQuerier(txCtx, pool) // Returns context-bound pgx.Tx inside WithTx, else pool
	_, err := querier.Exec(txCtx, "INSERT INTO orders (id) VALUES ($1)", orderID)
	return err
})
```

## 1b. Embedded SQLite WAL Helper (`sqlite`)

For desktop/edge Go services using any `database/sql` SQLite driver (`modernc.org/sqlite`, `mattn/go-sqlite3`, `ncruces/go-sqlite3`), open with `sqlite.Open(ctx, path, sqlite.WithBusyTimeout(5*time.Second))` (which applies `busy_timeout`, `foreign_keys`, and configured PRAGMAs on every pooled connection via `driver.Connector`), run schema migrations via `db.Migrate(ctx, migrations)` (`PRAGMA user_version`), serialize writes via `db.WithImmediateTx(ctx, fn)` (`BEGIN IMMEDIATE`; `db.ExecContext`/`QueryContext`/`QueryRowContext` automatically route through the tx-bound `ctx`), and take atomic online backups via `db.Backup(ctx, destPath)` (`VACUUM INTO` + atomic rename).

## 2. HMAC Request Signing, JWKS Verification & Dynamic RBAC (`hmacauth`, `jwks`, `rbac`, `rbaccontext`)

1. Protect peer-to-peer or Tailscale/LAN sync endpoints with `hmacauth.NewMiddleware(hmacauth.Config{Secret, MaxClockSkew, RequirePrivateNetwork, NonceStore, ReplayGuard, AllowLegacySignatures, SignedHeaders})` (host-covering signatures only by default; `AllowLegacySignatures` re-enables the path and path-and-query forms during migration), `hmacauth.SignHTTPRequest` / `hmacauth.SignCanonicalRequest` / `hmacauth.VerifyCanonicalRequest` (`CanonicalRequest`, `CanonicalHost`, `ErrInvalidSignedHeader` — signs host, escaped path, canonical query, and injective count-prefixed headers while failing closed on empty/malformed hosts or control characters), `hmacauth.SignRequestWithQuery`, `hmacauth.VerifySignatureWithQuery`, `hmacauth.CanonicalQuery`, `hmacauth.SignRequest`, `hmacauth.VerifySignature`, `hmacauth.ErrNonceReplay`, `hmacauth.ErrNonceStoreFull`, `hmacauth.ErrInvalidNonce`, and `hmacauth.IsPrivateOrTailscaleIP`.
2. Resolve and cache remote ES256 (ECDSA P-256) and RS256 (RSA >= 2048-bit) JWKS public keys over HTTPS using `jwks.NewResolver(jwks.WithMaxStaleAge(24*time.Hour))` (opt in to plain non-loopback HTTP only via `jwks.WithAllowInsecureHTTP()`) and `resolver.GetECPublicKey(kid, jwksURL)` / `resolver.GetRSAPublicKey(kid, jwksURL)` / `resolver.GetPublicKey(kid, jwksURL)`.
3. Evaluate wildcard permissions (`orders:*`, `invoices:approve`) using `rbac.NewEngine()` or `rbac.HasPermission(granted, required)`.
4. Attach and verify request permissions in handlers via `rbaccontext.WithPermissions(ctx, perms)` and `rbaccontext.Can(ctx, "invoices:approve")`.

## 3. Field-Level AES-256-GCM Encryption, HKDF, HMAC & Password Hashing (`cryptoutil`, `fieldcrypto`)

- **Multi-KID rotation (`cryptoutil.FieldCipher`)**: Encrypt sensitive database fields fail-closed under explicit KMS/Vault key IDs using `cryptoutil.DeriveKeyHKDF(ikm, salt, info)`, `cryptoutil.NewKeyring(primaryKID, keys)`, and `cryptoutil.NewFieldCipher(kr)` (`Seal(plaintext, aad)` -> `"v1:<kid>:<base64>"` with envelope-header AAD binding and strict canonical base64, `Open(sealed, aad)`, `NeedsRotation(sealed)`).
- **Zero-dep single-master-key + blind index (`fieldcrypto.Keyring`)**: Encrypt persisted database fields with zero external dependencies and HKDF-SHA256 isolated encryption/MAC subkeys via `fieldcrypto.NewKeyring(masterKey, fieldcrypto.WithInfo("records"), fieldcrypto.WithLegacyKey(v1Key))` using `Encrypt`, `Decrypt`, `EncryptWithAAD`, `DecryptWithAAD`, `BlindIndex`, `VerifyBlindIndex`, and `IsEncrypted`. For zero-re-encryption migration from existing encrypted databases, customize encoding, KDF labels/keys, blind-index normalization, and independent empty-string handling via `WithEncoding`, `WithEncInfo`, `WithMACInfo`, `WithMACKey`, `WithBlindIndexDerivator`, `WithBlindIndexNormalizer`, `WithEmptyPassthrough`, and `WithBlindIndexEmptyPassthrough`.
- Compare secrets and verify HMAC-SHA256 hex or Base64 signatures in constant time with `cryptoutil.ConstantTimeEqual`, `cryptoutil.SignHMACSHA256Hex`, `cryptoutil.VerifyHMACSHA256Hex`, `cryptoutil.SignHMACSHA256Base64`, and `cryptoutil.VerifyHMACSHA256Base64`; issue compact expiring signed JSON cookies/tokens via `cryptoutil.NewSignedTokenCodec(secret, cryptoutil.WithClock(...), cryptoutil.WithTokenPrefix(...))`.
- Use `cryptoutil.HashPassword(plain)` (bcrypt cost 12) and `cryptoutil.ComparePassword(hash, plain)` / `cryptoutil.IsCorrectPassword(hash, plain)`.
- Generate cryptographically secure temporary passwords using `cryptoutil.GenerateTempPassword(length)`.

## 3b. Upload Verification, OAuth2 State/PKCE & Token Revocation (`fileguard`, `oauthstate`, `revocation`)

- **`fileguard`**: Verify untrusted uploads against magic bytes, opt-in header-only image polyglot scan (`WithImagePolyglotScanBytes` with safe truncated-XMP handling), opt-in prefix-only text/CSV active-markup & binary-magic screening (`WithTextMarkupPrefixBytes` allowing CSV HTML columns while blocking HTML/SVG/PHP/binary smuggling), PDF active-content screening (`/JavaScript`, `/Launch`, embedded files, XFA, including names inside `/ObjStm` object streams, which are inflated in one forward pass within `WithMaxUncompressedBytes` and `WithMaxCompressionRatio` and fail closed with `ErrUnsafeContent` on indirect, chained or unknown filters, predictors, truncated zlib data or an `/Encrypt` PDF; opt out with `WithAllowPDFActiveContent`), opt-in legacy OLE2 (`WithAllowLegacyOLE2` / explicit legacy Office `WithAllowedMIMEs`), `text/csv` & opt-in single-byte CSV (`WithAllowLegacySingleByteCSV`), opt-in strict HTTP(S) OOXML hyperlinks (`WithAllowExternalOOXMLHyperlinks`), SVG/HTML/XML masquerades, per-entry & cumulative ZIP/OOXML zip-bomb limits (`WithMaxZipEntries`, `WithMaxUncompressedBytes`, `WithMaxZipEntryBytes`, `WithMaxCompressionRatio`), ZipSlip path traversal, Unicode case-folded duplicate archive entries & file-vs-directory collisions, and VBA/ActiveX/OLE/executable macros via `fileguard.New(...)` / `fileguard.Verify(data, declaredMIME, opts...)`, and losslessly strip JPEG/PNG EXIF, IPTC, XMP, comment, and text metadata without re-encoding pixel data via `fileguard.StripImageMetadata(data)` (`ErrMalformedImage`).
- **`oauthstate`**: Generate RFC 7636 S256 PKCE pairs (`GeneratePKCE`, `VerifyPKCE`), CSRF state tokens (`GenerateState`), AES-256-GCM AAD-bound expiring selection tokens (`NewSealer`, `Seal`, `Open`), replay-proof single-use server-side state persistence (`StateStore`, `HashState`, `NewMemoryStateStore`, `WithStoreClock`, `WithMaxEntries`, oldest-eviction by default against login-start floods or `WithRejectWhenFull` to fail with `ErrStoreFull`, `NewSealedStore`, `Issue`, `Consume`), idempotent secret scrubbing (`RedactError`), strict same-origin SPA callback redirects (`BuildSafeCallbackRedirect`), and permanent vs. transient OAuth error classification (`ClassifyOAuthError`, `IsPermanentOAuthError`).
- **`revocation`**: Enforce fail-closed JTI (`IsTokenRevoked`) and subject-cutoff (`IsSubjectRevokedBefore`) revocation checks backed by a pluggable `Backend` (`MemoryBackend` reference implementation) with bounded positive/negative LRU caching (`NewChecker`, `WithPositiveTTL`, `WithNegativeTTL`, `WithTokenNegativeTTL`, `WithMaxEntries`, `WithFailOpen(false)`).

## 3c. Admin Bearer Tokens & Reverse-Proxy `forward_auth` SSO (`admintoken`, `forwardauth`)

- **`admintoken`**: Mint and verify domain-separated HMAC-SHA256 admin/impersonation bearer tokens via `admintoken.NewCodec(secret, WithPreviousSecrets(...), WithPrefix("adm."), WithIssuer(...), WithAudience(...), WithMaxClockSkew(...), WithDefaultTTL(...))` (`Sign`, `Verify`, `HasPrefix`, `Close`, `Claims.NotBefore`, `MaxTokenLength`, `MaxAllowedClockSkew`), and decode/verify environment-safe `b64:` password hashes via `EncodeEnvHash`, `DecodeEnvHash`, `VerifyPassword`, `VerifyBcrypt`, cost-matched `VerifyCredentialBcrypt`, and `VerifySHA256Hex`.
- **`forwardauth`**: Issue/verify RFC 6265bis `__Host-` HMAC-SHA256 SSO session cookies (`SetCookie`, `ClearCookie`, `Sign`, `Verify`, `Close`) and serve reverse-proxy `forward_auth` (`ServeHTTP`, `VerifyRequest`, `SanitizeReturnURI`) via `forwardauth.NewHandler(Config{Secret, PreviousSecrets, Cookie, Headers, Revocations, Authorize, TrustedProxies, AllowedHosts, LoginRedirectURL, ReturnURLParam})`, emitting `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`, and `Vary: Cookie`, stripping spoofed incoming `X-WEBAUTH-*` headers, rejecting CR/LF/BiDi/UTF-8 injection and open redirects, and wiring `*revocation.Checker` directly into `RevocationChecker` fail-closed (`401`).

## 4. OpenTelemetry & Context-Aware `slog` Logging (`telemetry`, `logger`)

- Initialize OpenTelemetry tracing in `main.go` via `telemetry.NewTracerProvider(telemetry.WithServiceName("order-service"), telemetry.WithTracerProvider(sdkTP))` (or `telemetry.InitProvider(tp)`) and create child spans with `telemetry.StartSpan(ctx, "service", "operation")`.
- For full OTLP/HTTP traces, metrics, and batched JSON `/v1/logs` export from `OTEL_*` environment variables without pulling OTel SDK/exporters into root `go-libs`, import standalone submodule `github.com/abeta-dev/go-libs/telemetry/otlp@v0.25.0` (`otlp.New`/`otlp.Init`, `WithTLSConfig`, `WithHTTPClient`, `WithPropagator`, `WithCompression`, hermetic `WithEnvLookup`, cleartext non-loopback `http://` guard requiring `WithInsecure()`/`WithLogInsecure()`, nil-safe concurrent `ForceFlush`/`Shutdown`, hardened bounded async `NewLogExporter`/`LogExporter` with `429`/`5xx` retry/backoff + `Retry-After` cap, payload splitting, sensitive-key redaction & scrubbers, depth/attribute caps, and trace-correlated `NewSlogHandler`/`SlogHandler`).
- Correlate `slog` records with W3C trace/span IDs without adding OTel dependencies to `logger` via `logger.NewTraceContextHandler(baseHandler, telemetry.TraceAndSpanID)`.
- Use `logger.FromContext(ctx)` paired with `logger.NewRedactingHandler(base, logger.WithValueScrubber(...))` and `logger.NewSamplingHandler` so logs automatically redact sensitive keys, scrub OTPs/secrets, and include request correlation attributes.
- For zero-dependency in-process diagnostics panels, combine `obsring.NewHub(obsring.WithLogCapacity(256), obsring.WithSpanCapacity(256), obsring.WithRecorderOptions(obsring.WithMaxRoutes(64), obsring.WithRouteWindowSize(256), obsring.WithMaxEvents(64)))` with `hub.RED.HTTPMiddleware(routeResolver)` to capture bounded per-route P50/P95/P99 latency percentiles, `"_other"` cardinality rollup, lock-free `runtime/metrics` runtime snapshots, and defensively cloned recent `LogEntry` / `SpanEntry` rings.
