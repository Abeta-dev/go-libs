// SPDX-License-Identifier: MIT

// Package hmacauth provides zero-dependency canonical HMAC-SHA256 request
// signing and verification (including versioned host- and header-covering
// HMACAUTH-SHA256-HOST-V1 signatures with injective count-prefixed header
// framing), bounded sliding-window anti-replay nonce tracking, private and
// Tailscale CGNAT IP filtering, and standard net/http authentication
// middleware.
package hmacauth
