// SPDX-License-Identifier: MIT

// Package reverseproxy provides a minimal-footprint allowlisted HTTP reverse proxy
// with per-route method/path enforcement, body-size limits, per-route circuit
// breakers (inspectable via (*Proxy).CircuitStates and (*Proxy).RouteCircuitState),
// strict header allowlisting with static/default headers, request-aware error
// hooks, and immediate flushing for SSE responses.
package reverseproxy
