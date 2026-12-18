// SPDX-License-Identifier: MIT

// Package pgstore provides a PostgreSQL-backed idempotency.Store adapter built on
// pgx/v5. Keeping PostgreSQL driver dependencies in this dedicated adapter
// subpackage lets consumers using in-memory, Redis, or document stores depend on
// github.com/abeta-dev/go-libs/idempotency without coupling to PostgreSQL types.
package pgstore
