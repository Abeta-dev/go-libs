# `reverseproxy`

Minimal-footprint allowlisted HTTP reverse proxy importing only the Go standard library and `github.com/abeta-dev/go-libs/circuitbreaker` (zero `gin`, `pgx`, or `otel` dependencies).

## Features

- **Exact `(Method, Path)` Allowlist (`New`, `Config`, `Route`, `Proxy`)**: Rejects unlisted paths with `404 Not Found` and disallowed methods with `405 Method Not Allowed` plus a deterministic `Allow` header.
- **Per-Route Body Limits**: Enforces per-route `MaxBodyBytes` (`413 Request Entity Too Large` when exceeded).
- **Per-Route Circuit Breakers (`CircuitStates`, `RouteCircuitState`)**: Wraps each `(Method, Path)` route in its own `circuitbreaker.Breaker`, returning `503 Service Unavailable` when open, tripping on transport errors or upstream `5xx` responses, exposing nil-safe live `"METHOD /path" -> state` snapshots via `proxy.CircuitStates()`, and offering zero-allocation single-route state lookups matching `ServeHTTP` dispatch verbatim via `proxy.RouteCircuitState(method, path)`.
- **Strict Header Allowlisting (`AllowedHeaders`, `DefaultHeaders`, `StaticHeaders`, `ErrInvalidHeader`)**: Forwards only explicitly configured `AllowedHeaders`, fills in missing or whitespace-only outbound headers from `DefaultHeaders` without wiping multi-value client headers (scanning all values for a non-blank entry), unconditionally applies `StaticHeaders`, and rejects CR/LF/NUL control characters, `Host`, hop-by-hop headers, or duplicate canonical keys in `StaticHeaders`/`DefaultHeaders` fail-closed with `ErrInvalidHeader`.
- **Request-Aware Error Hooks (`OnErrorWithRequest`, `OnError`)**: Invoke `OnErrorWithRequest(w, r, status, code, msg)` when non-nil (taking precedence over `OnError` and the default JSON error writer) to emit structured telemetry or request-correlated error responses across `400`/`404`/`405`/`413`/`502`/`503`/`504` outcomes.
- **Streaming & SSE Support**: Preserves upstream status codes and response headers (`Set-Cookie`, `Location`, `Cache-Control`, `ETag`, ...; hop-by-hop headers and `Content-Length` are dropped), flushing `text/event-stream` chunks immediately via `http.ResponseController`. For event streams the route timeout bounds only the wait for response headers, so long-lived streams are not cut off, and the route circuit breaker judges only the round trip up to the headers, so an open stream never holds the half-open probe slot.

## Usage

```go
var (
	proxy *reverseproxy.Proxy
	err   error
)
proxy, err = reverseproxy.New(reverseproxy.Config{
	BaseURL:             "http://127.0.0.1:9000",
	Routes:              []reverseproxy.Route{{Method: http.MethodPost, Path: "/api/v1/chat"}},
	AllowedHeaders:      []string{"Content-Type", "X-Request-ID"},
	DefaultHeaders:      map[string]string{"Accept": "application/json"},
	StaticHeaders:       map[string]string{"X-Internal-Gateway": "bff"},
	BreakerMaxFailures:  5,
	BreakerResetTimeout: 30 * time.Second,
	OnErrorWithRequest: func(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
		state, _ := proxy.RouteCircuitState(r.Method, r.URL.Path)
		log.Printf("proxy error path=%s status=%d code=%s circuit=%s", r.URL.Path, status, code, state)
		http.Error(w, msg, status)
	},
})
if err != nil {
	log.Fatal(err)
}
mux.Handle("/api/v1/", proxy)
```
