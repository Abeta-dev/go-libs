# `idempotency` Package & `ginmw.Idempotency`

The `idempotency` package provides HTTP middleware and store contracts to guarantee safe retries for mutating operations (`POST`, `PUT`, `PATCH`).

## When to Use
- **Financial & Payment Processing**: Charging cards, initiating bank transfers, issuing refunds.
- **Order / Entity Creation**: Placing orders, generating invoices, creating users.
- **Network Flaky Clients**: Mobile clients or web applications with automatic retry policies.

## Why It Is Written Like That
- **The Double-Click & Network Drop Problem**: If a user clicks "Pay", the server charges the card, but a mobile network disconnect drops the HTTP response, the client automatically retries the request. Without idempotency, the customer is billed twice!
- **Header-Driven (`Idempotency-Key`)**: The client generates a unique UUID per intent and sends it via the `Idempotency-Key` HTTP header.
- **Atomic Two-Phase Store**:
  1. **Lock (`IN_PROGRESS`)**: When the request arrives, the key is locked. If a concurrent duplicate arrives while the first is still processing, it immediately returns `409 Conflict` (prevents race conditions).
  2. **Save (`COMPLETED`)**: When the handler completes, the middleware captures the status code, response headers, and response body, storing them with a TTL.
  3. **Replay**: Any subsequent request with the same key bypasses the handler completely and replays the cached HTTP response directly.

## Alternatives Evaluated

| Alternative | Pros | Cons | Why We Chose `go-libs/idempotency` |
|---|---|---|---|
| **Disabling UI Buttons** | Simple | Users refresh pages, apps crash, scripted clients ignore UI state | Server-side enforcement is required for financial correctness |
| **Unique DB Constraints alone** | Catches duplicates | Returns an ugly 500 error or SQL error; does not return the original created entity | Middleware transparently replays the original 200/201 response |
| **Bespoke handler logic per endpoint** | Customized per entity | Inconsistent across services, repetitive database boilerplate | Middleware provides zero-overhead, 1-line protection |

## Quickstart

### 1. Register Idempotency Middleware (`router.go`)
```go
import (
    "github.com/abeta-dev/go-libs/ginmw"
    "github.com/abeta-dev/go-libs/idempotency/pgstore"
)

// NewMemoryStore is suitable for one process. Use idempotency/pgstore for multi-replica deployments.
store, err := pgstore.New(pool,
    pgstore.WithLockTTL(30*time.Second),
    pgstore.WithResponseTTL(24*time.Hour),
)
if err != nil {
    return err
}

r := gin.New()

// Protect mutating routes
orders := r.Group("/api/v1/orders")
orders.Use(ginmw.Idempotency(store))
orders.POST("", CreateOrderHandler)
```

### 2. Client HTTP Request
```http
POST /api/v1/orders HTTP/1.1
Host: api.example.com
Idempotency-Key: 9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d
Content-Type: application/json

{"item_id": "item-123", "quantity": 1}
```
- **1st Request**: Executes handler, creates order, caches response, returns `201 Created`.
- **2nd Request (Duplicate retry)**: Bypasses handler, returns cached `201 Created` immediately.
- **Concurrent Request (During processing)**: Returns `409 Conflict` (`"idempotent operation already in progress"`).

---

## 🛡️ Concurrency & Correctness Guarantees

- **`-race` Certified**: Verified under 100+ concurrent workers attempting simultaneous locks, completions, and unlocks on contended keys with 0 data races.
- **Atomic Two-Phase Locking**: Guarantees that only 1 concurrent worker can acquire the lock for a given key (`Lock`). Concurrent requests immediately receive `409 Conflict`.
- **Automatic Panic & Error Unlock**: If a handler panics or returns a 5xx error, `Unlock(ctx, key)` releases the in-progress lock so the client can safely retry without being locked out.
- **Deep-Copy Isolation**: Response headers and body payloads are deeply copied when saved and replayed, preventing memory corruption or data races across concurrent replay readers.

---

## PostgreSQL Store for Multi-Replica Deployments (`idempotency/pgstore`)

Use the decoupled PostgreSQL adapter subpackage `github.com/abeta-dev/go-libs/idempotency/pgstore` (`pgstore.New`, `pgstore.Store`, `pgstore.SchemaDDL`) for multi-replica PostgreSQL deployments. The root `PGStore` / `NewPGStore` symbols were removed in `v0.16.0`, so `idempotency` is a pgx-free Depth-0 leaf (standard library only) and non-PostgreSQL consumers never compile PostgreSQL drivers.

```go
store, err := pgstore.New(pool,
    pgstore.WithLockTTL(30*time.Second),
    pgstore.WithResponseTTL(24*time.Hour),
    pgstore.WithTableName("idempotency_keys"), // optional; identifiers are validated
)
```

`Lock` first uses `INSERT ... ON CONFLICT DO NOTHING`, then reads the conflicting row. An expired record or `IN_PROGRESS` lease is reclaimed with a conditional update, so only one replica obtains the next lease. `Save` persists the status code, headers, body, and response expiry; `Unlock` removes only an in-progress record.

### Migration from the removed root PostgreSQL helpers (`v0.16.0`)

| Removed (`idempotency`) | Replacement (`idempotency/pgstore`) |
|---|---|
| `NewPGStore(pool, opts...)` | `pgstore.New(pool, opts...)` |
| `PGStore` / `PGOption` | `pgstore.Store` / `pgstore.Option` |
| `WithPGLockTTL(d)` | `pgstore.WithLockTTL(d)` |
| `WithPGResponseTTL(d)` | `pgstore.WithResponseTTL(d)` |
| `WithPGTableName(n)` | `pgstore.WithTableName(n)` |
| `IdempotencySchemaDDL` | `pgstore.SchemaDDL` |

The table schema, SQL statements, lock/reclaim semantics, and the `idempotency.Store` contract are unchanged: existing tables and in-flight keys keep working with no data migration. `idempotency.DefaultTableName`, `DefaultLockTTL`, and `DefaultResponseTTL` remain available (pgx-free) and are re-exported by `pgstore`.

## Caller/Route Scoping, Request Fingerprinting & Memory Bounds

- **Caller & Route Isolation (`DefaultKeyScope`, `WithKeyScope`, `BuildStorageKey`)**: Storage keys always include collision-free length-prefixed framing (`v2|<mLen>:<method>|<pLen>:<escapedPath>|<sLen>:<scope>|<key>`, SHA-256 hashed when >255 bytes) so identical client keys never collide across HTTP methods, routes, or callers. By default `DefaultKeyScope` hashes all non-blank `Authorization` values (or `Cookie`, or `X-API-Key` when absent); pass `idempotency.WithKeyScope(...)` to scope by explicit principal/tenant claims.
- **Request Fingerprinting & Fail-Closed Body Limits (`WithMaxFingerprintBytes`)**: Requests are fingerprinted over method, escaped path, query string, and full body up to `DefaultMaxFingerprintBytes` (1 MiB); reusing a key for a different request returns `422 IDEMPOTENCY_KEY_MISMATCH`, and bodies exceeding the limit (or an upstream `http.MaxBytesReader`) fail closed with `413 IDEMPOTENCY_BODY_TOO_LARGE` rather than silently truncating. Conflicting duplicate `Idempotency-Key` headers are rejected with `400 INVALID_IDEMPOTENCY_KEY`.
- **Sensitive & Hop-by-Hop Header Filtering**: `Set-Cookie`, `Set-Cookie2`, `Authorization`, `WWW-Authenticate`, `X-Request-Id`, `FingerprintHeader`, hop-by-hop headers, and `Connection`-nominated headers are never stored or replayed, and headers are snapshotted at commit time so post-`WriteHeader` mutations never pollute cached entries.
- **Bounded Response Capture & O(1) Store Eviction (`WithMaxResponseBytes`, `MemoryStore`)**: `Middleware` defaults to `DefaultMaxResponseBytes` (4 MiB) and releases the lock rather than caching truncated responses. `NewMemoryStore` defaults to `DefaultLockTTL` (30s), `DefaultResponseTTL` (24h), and `DefaultMemoryMaxEntries` (10,000) with O(1) eviction that never evicts active unexpired in-progress locks (failing closed with `ErrStoreFull` if capacity is filled by active locks). Pass `0` to `WithLockTTL`, `WithResponseTTL`, or `WithMaxEntries` to disable a bound, and `WithClock` to inject a deterministic clock for tests or simulations.

