// SPDX-License-Identifier: MIT

package idempotency

import "time"

const (
	// DefaultTableName is the default table name used by persistent Store
	// adapters such as idempotency/pgstore for idempotency records.
	DefaultTableName = "idempotency_keys"
	// DefaultLockTTL is the default lease duration for an in-progress operation.
	DefaultLockTTL = 30 * time.Second
	// DefaultResponseTTL is the default retention period for completed idempotent responses.
	DefaultResponseTTL = 24 * time.Hour
	// DefaultMemoryMaxEntries is the default record cap of MemoryStore.
	DefaultMemoryMaxEntries = 10000
	// DefaultMaxResponseBytes is the default response body size buffered for
	// replay by Middleware; larger responses are streamed and not cached.
	DefaultMaxResponseBytes int64 = 4 << 20
)
