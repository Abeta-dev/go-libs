# `telemetry/otlp` — Optional OTLP/HTTP Bootstrap Submodule

`github.com/abeta-dev/go-libs/telemetry/otlp` is an **opt-in OpenTelemetry OTLP/HTTP bootstrap** for traces, metrics, and structured logs (`/v1/logs` JSON batching exporter + `log/slog` handler bridge). It lives in its own Go module (`telemetry/otlp/go.mod`, released under synchronized dual tags `v0.19.0` and `telemetry/otlp/v0.19.0`) so the heavy OpenTelemetry SDK and exporter dependency graph never leaks into consumers of the root `github.com/abeta-dev/go-libs` module or its dependency-light [`telemetry`](../README.md) package.

## Install

```bash
go get github.com/abeta-dev/go-libs/telemetry/otlp@v0.19.0
```

Because `telemetry/otlp` has zero `replace` directives and does not depend on the root `github.com/abeta-dev/go-libs` module, importing it does not pull `gin` or `pgx` into your service.

## Quickstart

```go
package main

import (
	"context"
	"log"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/abeta-dev/go-libs/telemetry/otlp"
)

func main() {
	ctx := context.Background()
	p, err := otlp.Init(ctx,
		otlp.WithServiceName("billing-api"),
		otlp.WithServiceVersion("1.4.0"),
		otlp.WithEnvironment("production"),
		otlp.WithResourceAttributes(attribute.String("service.region", "ap-south-1")),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := p.Shutdown(shutdownCtx); err != nil {
			log.Printf("otlp shutdown: %v", err)
		}
	}()

	// When no OTEL_EXPORTER_OTLP_* endpoint is set (or OTEL_SDK_DISABLED=true),
	// p is a pure no-op: no network dial, globals untouched, Shutdown returns nil.
}
```

Use `otlp.New(ctx, opts...)` instead of `otlp.Init(ctx, opts...)` when you want an instance-scoped `*otlp.Provider` without mutating OpenTelemetry process globals (for example, to pass `p.TracerProvider()` into `telemetry.WithTracerProvider`).

### OTLP/HTTP JSON `/v1/logs` Batching Exporter & `slog.Handler` Bridge

```go
logExp, err := otlp.NewLogExporter(
	otlp.WithLogServiceName("billing-api"),
	otlp.WithLogServiceVersion("1.4.0"),
	otlp.WithLogEnvironment("production"),
	otlp.WithLogGzip(),
	otlp.WithLogBatchSize(100),
	otlp.WithLogFlushInterval(2*time.Second),
	otlp.WithLogQueueSize(2048),
)
if err != nil {
	log.Fatal(err)
}
defer func() {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = logExp.Shutdown(shutdownCtx)
}()

// Bridge stdlib log/slog records (including active OTel TraceID/SpanID from ctx)
logger := slog.New(otlp.NewSlogHandler(logExp, slog.LevelInfo))
logger.InfoContext(ctx, "order created", "order_id", "ord_123")
```

## Options & Lifecycle API

- **Traces & Metrics Entrypoints**: `New`, `Init`, `Provider`, `Option`, `ErrInvalidConfig`
- **Resource & Identity**: `WithServiceName`, `WithServiceVersion`, `WithEnvironment`, `WithResourceAttributes`
- **Transport & Auth**: `WithEndpoint`, `WithInsecure`, `WithHeaders` (canonicalized via `http.CanonicalHeaderKey` and validated fail-fast against RFC 7230 names and CRLF/NUL/control bytes), `WithTimeout`, `WithCompression` (`true` -> gzip, `false` -> none), `WithGzip` (sugar for `WithCompression(true)`), `WithTLSConfig` (defensively cloned `*tls.Config`), `WithHTTPClient` (takes precedence over `WithTimeout` and `WithTLSConfig` per OTel semantics)
- **Sampling, Propagation & Testing Seams**: `WithSampler`, `WithMetricInterval`, `WithPropagator`, `WithEnvLookup` (100% hermetic — never leaks real `os.Environ()` headers, compression, protocol, timeout, or resource attributes), `WithSpanExporter`, `WithMetricReader`
- **Provider Methods (all nil-receiver safe)**: `TracerProvider()`, `MeterProvider()`, `Propagator()`, `TracesEnabled()`, `MetricsEnabled()`, `Enabled()`, `ForceFlush(ctx)`, `Shutdown(ctx)`
- **OTLP/HTTP JSON `/v1/logs` Batching Exporter**: `NewLogExporter`, `LogExporter`, `LogRecord`, `LogOption`, `DefaultLogBatchSize` (`100`), `DefaultLogFlushInterval` (`2s`), `DefaultLogQueueSize` (`2048`), `DefaultLogMaxPayloadBytes` (`1 MiB`), `DefaultLogMaxRetries` (`3`), `DefaultLogMaxAttributes` (`128`), `DefaultLogMaxAttributeDepth` (`8`)
  - **Options**: `WithLogEndpoint`, `WithLogInsecure`, `WithLogHeaders`, `WithLogCompression`, `WithLogGzip`, `WithLogTimeout`, `WithLogTLSConfig`, `WithLogBatchSize`, `WithLogFlushInterval`, `WithLogQueueSize`, `WithLogMaxPayloadBytes`, `WithLogMaxRetries`, `WithLogMaxAttributes`, `WithLogMaxAttributeDepth`, `WithLogRedactedKeys`, `WithLogValueScrubber`, `WithLogHTTPClient`, `WithLogResourceAttributes`, `WithLogServiceName`, `WithLogServiceVersion`, `WithLogEnvironment`, `WithLogOnError` (panic-isolated), `WithLogEnvLookup`
  - **Hardening & Delivery Guarantees**: Automatic redirect refusal (`http.ErrUseLastResponse`) on exporter-owned HTTP clients, URL query-string credential redaction on transport errors, reserved header protection (`Content-Type`/`Content-Encoding`/`Content-Length`), bounded exponential-backoff retries with equal jitter and capped `Retry-After` on transient `429`/`5xx`/network errors (fail-fast on non-`429` `4xx` and canceled contexts), automatic batch splitting under `maxPayloadBytes`, cyclic-structure recursion depth caps, deterministic attribute limits populating OTLP `droppedAttributesCount`, built-in sensitive-key PII redaction + pluggable value scrubbers, OTLP `traceId`/`spanId`/`severityNumber` normalization, and typed-nil-safe formatting.
  - **Methods (all nil-receiver safe)**: `Enabled()`, `Emit(rec)` (non-blocking bounded O(1) enqueue; increments atomic `Dropped()` when full, closed, or oversized), `Dropped()`, `Flush(ctx)`, `Shutdown(ctx)` (prioritized idempotent drain with `sync.Once`, unblocks stalled concurrent `Flush`, closes owned idle connections, zero goroutine leaks)
- **`log/slog` Bridge**: `NewSlogHandler(exp, minLevel)`, `SlogHandler` (`Enabled`, `Handle`, `WithAttrs`, `WithGroup`, automatic `trace.SpanContextFromContext(ctx)` W3C `TraceID`/`SpanID` extraction)

## Environment Variables & Precedence

Explicit functional options always win over environment variables (except `OTEL_SDK_DISABLED=true`, which is evaluated first as an unconditional kill-switch even if other `OTEL_*` variables are invalid, and `OTEL_<SIGNAL>_EXPORTER=none`, which disables that signal).

| Variable | Effect |
| :--- | :--- |
| `OTEL_SDK_DISABLED` | `true` (case-insensitive) unconditionally returns a pure no-op `Provider` before parsing other `OTEL_*` variables. |
| `OTEL_SERVICE_NAME` | Sets `service.name` (overridden by `WithServiceName`). |
| `OTEL_RESOURCE_ATTRIBUTES` | W3C baggage-style `k1=v1,k2=v2` resource attributes (percent-decoded). |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Base collector URL; `/v1/traces`, `/v1/metrics`, and `/v1/logs` are appended (without duplicating an already-present signal path suffix). Userinfo, empty hostnames, fragments, control chars, and explicit non-loopback `http://` URLs without `WithInsecure()` / `WithLogInsecure()` or `OTEL_EXPORTER_OTLP[_<SIGNAL>]_INSECURE=true` are rejected fail-closed without echoing secrets. |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Full traces URL used as-is (no path appended). |
| `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` | Full metrics URL used as-is (no path appended). |
| `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` | Full logs URL used as-is (no path appended). |
| `OTEL_EXPORTER_OTLP_HEADERS` | Percent-decoded `k=v` headers (signal-specific `TRACES_HEADERS` / `METRICS_HEADERS` / `LOGS_HEADERS` override; keys canonicalized via `http.CanonicalHeaderKey`; errors never leak raw values). |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` uses `http://` for scheme-less endpoints and permits explicit non-loopback `http://` URLs (default: `https://`; loopback `localhost`/`127.0.0.0/8`/`::1` `http://` remains allowed; signal-specific `TRACES_INSECURE` / `METRICS_INSECURE` / `LOGS_INSECURE` supported). |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` (or empty) for traces/metrics; `LogExporter` accepts `http/json` (or `OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/json`, and tolerates base `http/protobuf`). Unsupported protocols (such as `grpc`) fail fast with `ErrInvalidConfig` citing the exact env var name. |
| `OTEL_EXPORTER_OTLP_COMPRESSION` | `gzip` or `none` (signal-specific overrides supported; overridden by `WithCompression(bool)` / `WithGzip()` / `WithLogCompression(bool)` / `WithLogGzip()`). |
| `OTEL_EXPORTER_OTLP_TIMEOUT` | Positive integer milliseconds per export, bounded against `int64` duration overflow (default `10s`; signal-specific overrides supported). |
| `OTEL_TRACES_EXPORTER` / `OTEL_METRICS_EXPORTER` / `OTEL_LOGS_EXPORTER` | `otlp` (default) or `none`. |
| `OTEL_TRACES_SAMPLER` / `OTEL_TRACES_SAMPLER_ARG` | `parentbased_always_on` (default), `always_on`, `always_off`, `parentbased_always_off`, `traceidratio`, `parentbased_traceidratio` (`NaN` / `±Inf` rejected fail-closed). |
| `OTEL_METRIC_EXPORT_INTERVAL` | Positive integer milliseconds for the periodic metric reader (bounded against `int64` duration overflow). |
| `OTEL_PROPAGATORS` | Comma-separated `tracecontext`, `baggage`, `none` (default: `tracecontext,baggage`; overridden by `WithPropagator`). |

## Resource Attribute Note

`WithEnvironment` sets `deployment.environment.name` (the stable OpenTelemetry semantic convention in OTel v1.48+). If a backend still queries the legacy `deployment.environment` key, also pass `otlp.WithResourceAttributes(attribute.String("deployment.environment", env))`.

## Shutdown, Rollback & Error Semantics

- `Shutdown(ctx)` is idempotent (`sync.Once`), nil-receiver safe, safe for concurrent calls, flushes/shuts down trace and metric pipelines **concurrently** bounded by `ctx` (preventing a stalled trace exporter from starving metrics), and returns `errors.Join` across any pipeline shutdown errors.
- `ForceFlush(ctx)` flushes pending spans and metrics **concurrently** without stopping pipelines, is nil-receiver safe, and joins any flush errors.
- Unconfigured or `nil` `*Provider` receivers return real OpenTelemetry no-op providers (`tracenoop.NewTracerProvider()`, `metricnoop.NewMeterProvider()`, no-op propagator), so callers never need nil checks.
- Invalid configuration fails fast with a wrapped `otlp.ErrInvalidConfig` without ever echoing raw header values or URL userinfo credentials; if metrics initialization fails after traces are built, traces are shut down using a detached 5-second timeout (`context.WithoutCancel(ctx)`) before returning the joined error.
- `Init` leaves global providers and propagators untouched when initialization fails or when no signal is enabled.

## Verification

```bash
cd telemetry/otlp
go mod verify
go vet ./...
go test -race -cover ./...
golangci-lint run -c ../../.golangci.yml ./...
```
