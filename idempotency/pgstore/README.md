# `idempotency/pgstore` Adapter Package

PostgreSQL-backed `idempotency.Store` adapter built on `pgx/v5`, decoupled from the core `idempotency` package via the Adapter Pattern so non-PostgreSQL consumers can adopt `idempotency` without pulling `pgx/v5` dependencies.

## Quickstart

```go
import (
	"time"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/abeta-dev/go-libs/idempotency/pgstore"
)

store, err := pgstore.New(
	pool, // any *pgxpool.Pool, pgx.Tx, *pgx.Conn, or db.DBTX
	pgstore.WithLockTTL(30*time.Second),
	pgstore.WithResponseTTL(24*time.Hour),
	pgstore.WithTableName("idempotency_keys"),
)
if err != nil {
	return err
}

mw := idempotency.Middleware(
	store,
	idempotency.WithKeyScope(func(r *http.Request) string {
		return tenantID(r) + ":" + r.Method + ":" + r.URL.Path
	}),
	idempotency.WithMaxResponseBytes(1<<20),
)
```

Apply `pgstore.SchemaDDL` via your application's migration system before serving requests.

## Migrating from the removed root helpers (`v0.16.0`)

`idempotency.NewPGStore`, `PGStore`, `PGOption`, `WithPGLockTTL`, `WithPGResponseTTL`, `WithPGTableName`, and `IdempotencySchemaDDL` were removed after their `N + 2` deprecation window. Replace them with `pgstore.New`, `pgstore.Store`, `pgstore.Option`, `pgstore.WithLockTTL`, `pgstore.WithResponseTTL`, `pgstore.WithTableName`, and `pgstore.SchemaDDL`. SQL, schema, and semantics are identical.

## Exports

- `New(db DBTX, opts ...Option) (*Store, error)` — constructs the PostgreSQL-backed `idempotency.Store`
- `Store` — implements `idempotency.Store` (`Lock`, `Save`, `Unlock`, `Delete`)
- `DBTX` — minimal `pgx/v5` execution interface (`Exec`, `QueryRow`)
- `Option`, `WithLockTTL`, `WithResponseTTL`, `WithTableName`, `WithNowFunc`
- `DefaultTableName`, `DefaultLockTTL`, `DefaultResponseTTL`, `SchemaDDL`
