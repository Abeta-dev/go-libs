// SPDX-License-Identifier: MIT

// Package otlp is an opt-in OpenTelemetry OTLP/HTTP bootstrap for go-libs services. It lives in
// its own Go module (github.com/abeta-dev/go-libs/telemetry/otlp) so the heavy OpenTelemetry SDK
// and exporter dependency tree never reaches consumers of the dependency-light root telemetry package.
//
// New builds traces and metrics pipelines (resource attributes, batching span processor, periodic
// metric reader) from options and the standard OpenTelemetry environment variables; Init also
// installs them as the process globals. With no endpoint configured everything is a no-op.
//
// Supported environment variables: OTEL_SDK_DISABLED, OTEL_SERVICE_NAME, OTEL_RESOURCE_ATTRIBUTES,
// OTEL_EXPORTER_OTLP_[TRACES_|METRICS_]{ENDPOINT,HEADERS,TIMEOUT,COMPRESSION,PROTOCOL},
// OTEL_EXPORTER_OTLP_INSECURE, OTEL_TRACES_EXPORTER, OTEL_METRICS_EXPORTER, OTEL_TRACES_SAMPLER,
// OTEL_TRACES_SAMPLER_ARG, OTEL_METRIC_EXPORT_INTERVAL, and OTEL_PROPAGATORS.
package otlp
