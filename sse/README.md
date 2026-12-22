# sse

First-class Server-Sent Events (`text/event-stream`) streaming helper for AI token streaming, background sync progress, and real-time SDUI delta updates.

## Features

- **Zero External Dependencies**: Pure Go standard library Depth-0 leaf package.
- **Unbuffered Proxy-Safe Headers**: Sets `Content-Type: text/event-stream; charset=utf-8`, `Cache-Control: no-cache, no-transform`, `Connection: keep-alive`, and `X-Accel-Buffering: no`.
- **Thread-Safe Framing & Heartbeats**: Serializes event frames and periodic `WithHeartbeat` comment keepalives cleanly without goroutine leaks.
- **Resumption & Cancellation**: Exposes `LastEventID()` from the `Last-Event-ID` header and cancels `Context()` cleanly on client disconnect or `Close()`.
- **Upstream Stream Relay (`RelayStream`)**: Proxies raw `io.Reader` SSE streams with immediate line/frame flushing, clean `ctx.Done()` cancellation, and optional idle keepalive comments (`WithRelayHeartbeat`).
- **Sharded In-Memory Pub/Sub Hub (`Hub`, `NewHub`, `Subscribe`, `Publish`, `PublishJSON`, `PublishToKeys`, `PublishAll`)**: Lock-striped `hash/maphash` multi-subscriber fan-out with per-key stream quotas (`WithMaxPerKey`, per-subscribe `WithMaxForKey`, and isolated silent-subscriber pools via `WithMaxSilentPerKey` and `WithSilentMaxForKey`), oldest-stream eviction (`WithEvictOldest`, `WithEvictEvent`), configurable slow-consumer backpressure (`WithSlowConsumerPolicy(SlowConsumerDrop | SlowConsumerClose)`), atomic monotonic event IDs with restart-safe sanitized prefixes (`WithMonotonicEventIDs`, `WithEventIDPrefix`), custom subscriber IDs (`WithClientID`, `Subscription.ID()`, `Subscription.Key()`), silent observers excluded from `ActiveCount` (`WithSilent`), `TotalStreams`, `CloseKey`, and `CloseAll`.

## Usage

```go
mux.Handle("/api/stream", sse.Handler(func(ctx context.Context, stream *sse.Stream) error {
	lastID := stream.LastEventID()
	return stream.SendJSON("delta", map[string]any{"after": lastID, "status": "ready"})
}, sse.WithHeartbeat(15*time.Second), sse.WithRetry(3*time.Second)))
```
