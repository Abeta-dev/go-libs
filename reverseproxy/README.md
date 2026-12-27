# `reverseproxy`

Minimal-footprint allowlisted HTTP reverse proxy importing only the Go standard library and `github.com/abeta-dev/go-libs/circuitbreaker` (zero `gin`, `pgx`, or `otel` dependencies).

## Features

- **Exact `(Method, Path)` Allowlist (`New`, `Config`, `Route`, `Proxy`)**: Rejects unlisted paths with `404 Not Found` and disallowed methods with `405 Method Not Allowed` plus a deterministic `Allow` header.
- **Per-Route Body Limits**: Enforces per-route `MaxBodyBytes` (`413 Request Entity Too Large` when exceeded).
- **Per-Route Circuit Breakers (`CircuitStates`)**: Wraps each `(Method, Path)` route in its own `circuitbreaker.Breaker`, returning `503 Service Unavailable` when open, tripping on transport errors or upstream `5xx` responses, and exposing live `"METHOD /path" -> state` snapshots via `proxy.CircuitStates()` for `/health` diagnostics.
- **Strict Header Allowlisting**: Forwards only explicitly configured `AllowedHeaders` and `StaticHeaders` without leaking arbitrary `Cookie` or hop-by-hop headers.
- **Streaming & SSE Support**: Preserves upstream status codes and response headers (`Set-Cookie`, `Location`, `Cache-Control`, `ETag`, ...; hop-by-hop headers and `Content-Length` are dropped), flushing `text/event-stream` chunks immediately via `http.ResponseController`. For event streams the route timeout bounds only the wait for response headers, so long-lived streams are not cut off.

## Usage

```go
proxy, err := reverseproxy.New(reverseproxy.Config{
	BaseURL:             "http://127.0.0.1:9000",
	Routes:              []reverseproxy.Route{{Method: http.MethodPost, Path: "/api/v1/chat"}},
	AllowedHeaders:      []string{"Content-Type", "X-Request-ID"},
	StaticHeaders:       map[string]string{"X-Internal-Gateway": "bff"},
	BreakerMaxFailures:  5,
	BreakerResetTimeout: 30 * time.Second,
})
if err != nil {
	log.Fatal(err)
}
mux.Handle("/api/v1/", proxy)
```
