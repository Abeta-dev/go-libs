// SPDX-License-Identifier: MIT

// Package idempotency provides two-phase atomic idempotency locking and response caching
// for HTTP mutating operations via the Idempotency-Key header, preventing duplicate side effects.
//
// Memory Characteristics:
// MemoryStore provides bounded in-memory caching for single-instance applications and testing.
// By default, in-progress locks expire after DefaultLockTTL (30s), completed responses expire
// after DefaultResponseTTL (24h), and up to DefaultMemoryMaxEntries (10,000) records are kept
// with O(1) eviction of expired and oldest completed records that never evicts active in-progress
// locks (returning ErrStoreFull if capacity is exhausted by active locks). Pass 0 to WithLockTTL,
// WithResponseTTL, or WithMaxEntries to remove a bound. For distributed, multi-instance production
// environments, use a persistent backing store such as idempotency/pgstore or Redis.
package idempotency
