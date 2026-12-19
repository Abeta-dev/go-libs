# `telemetry/otlp` — Optional OTLP/HTTP Bootstrap Submodule

`github.com/abeta-dev/go-libs/telemetry/otlp` is an **opt-in OpenTelemetry OTLP/HTTP bootstrap** for traces and metrics. It lives in its own Go module (`telemetry/otlp/go.mod`) so the heavy OpenTelemetry SDK and exporter dependency graph never leaks into consumers of the root `github.com/abeta-dev/go-libs` module or its dependency-light [`telemetry`](../README.md) package.

## Install

```bash
go get github.com/abeta-dev/go-libs/telemetry/otlp@v0.17.0
```

Because `telemetry/otlp` does not depend on the root `github.com/abeta-dev/go-libs` module, importing it does not pull `gin` or `pgx` into your service.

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

## Environment Variables & Precedence

Explicit functional options always win over environment variables (except `OTEL_SDK_DISABLED=true`, which disables all signals, and `OTEL_<SIGNAL>_EXPORTER=none`, which disables that signal).

| Variable | Effect |
| :--- | :--- |
| `OTEL_SDK_DISABLED` | `true` (case-insensitive) forces a pure no-op `Provider` with zero exporter creation or network dials. |
| `OTEL_SERVICE_NAME` | Sets `service.name` (overridden by `WithServiceName`). |
| `OTEL_RESOURCE_ATTRIBUTES` | W3C baggage-style `k1=v1,k2=v2` resource attributes (percent-decoded). |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Base collector URL; `/v1/traces` and `/v1/metrics` are appended. |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Full traces URL used as-is (no path appended). |
| `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` | Full metrics URL used as-is (no path appended). |
| `OTEL_EXPORTER_OTLP_HEADERS` | Percent-decoded `k=v` headers (signal-specific `TRACES_HEADERS` / `METRICS_HEADERS` override). |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` uses `http://` for scheme-less endpoints (default: `https://`). |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | Only `http/protobuf` (or empty) is accepted; other values fail fast with `ErrInvalidConfig`. |
| `OTEL_EXPORTER_OTLP_COMPRESSION` | `gzip` or `none` (signal-specific overrides supported). |
| `OTEL_EXPORTER_OTLP_TIMEOUT` | Positive integer milliseconds per export (signal-specific overrides supported). |
| `OTEL_TRACES_EXPORTER` / `OTEL_METRICS_EXPORTER` | `otlp` (default) or `none`. |
| `OTEL_TRACES_SAMPLER` / `OTEL_TRACES_SAMPLER_ARG` | `parentbased_always_on` (default), `always_on`, `always_off`, `parentbased_always_off`, `traceidratio`, `parentbased_traceidratio`. |
| `OTEL_METRIC_EXPORT_INTERVAL` | Positive integer milliseconds for the periodic metric reader. |
| `OTEL_PROPAGATORS` | Comma-separated `tracecontext`, `baggage`, `none` (default: `tracecontext,baggage`). |

## Resource Attribute Note

`WithEnvironment` sets `deployment.environment.name` (the stable OpenTelemetry semantic convention in OTel v1.48+). If a backend still queries the legacy `deployment.environment` key, also pass `otlp.WithResourceAttributes(attribute.String("deployment.environment", env))`.

## Shutdown & Error Semantics

- `Shutdown(ctx)` is idempotent (`sync.Once`), safe for concurrent calls, flushes both trace and metric pipelines bounded by `ctx`, and returns `errors.Join` across any pipeline shutdown errors.
- Unconfigured signals return real OpenTelemetry no-op providers (`tracenoop.NewTracerProvider()`, `metricnoop.NewMeterProvider()`), so callers never need nil checks.
- Invalid configuration fails fast with a wrapped `otlp.ErrInvalidConfig` instead of silently dropping telemetry; if metrics initialization fails after traces are built, traces are shut down before returning the joined error.
- `Init` leaves global providers and propagators untouched when initialization fails or when no signal is enabled.

## Verification

```bash
cd telemetry/otlp
go mod verify
go vet ./...
GODEBUG=asyncpreemptoff=1 go test -race -cover ./...
golangci-lint run -c ../../.golangci.yml ./...
```
