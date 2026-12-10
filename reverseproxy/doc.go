// SPDX-License-Identifier: MIT

// Package reverseproxy provides a minimal-footprint allowlisted HTTP reverse proxy
// with per-route method/path enforcement, body-size limits, per-route circuit
// breakers (inspectable via (*Proxy).CircuitStates), strict header allowlisting,
// and immediate flushing for SSE responses.
package reverseproxy
