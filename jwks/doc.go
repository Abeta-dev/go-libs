// SPDX-License-Identifier: MIT

// Package jwks provides an in-memory cached JSON Web Key Set (JWKS) resolver
// for ES256 (ECDSA P-256) and RS256 (RSA, at least 2048-bit) signing keys, with
// automatic TTL refresh, https-only JWKS URLs, and a stale-key fallback during
// upstream outages that is capped by WithMaxStaleAge.
package jwks
