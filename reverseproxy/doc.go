// SPDX-License-Identifier: MIT

// Package reverseproxy provides a minimal-footprint allowlisted HTTP reverse proxy
// with per-route method/path enforcement, body-size limits, per-route circuit
// breakers (inspectable via nil-safe (*Proxy).CircuitStates and zero-allocation
// exact-match (*Proxy).RouteCircuitState), strict header allowlisting with
// fail-closed static/default header validation (ErrInvalidHeader), request-aware
// error hooks (OnErrorWithRequest), and immediate flushing for SSE responses.
package reverseproxy
