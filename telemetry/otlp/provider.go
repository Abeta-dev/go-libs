// SPDX-License-Identifier: MIT

package otlp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

// Provider owns the OpenTelemetry trace and metric pipelines created by New or Init.
// A nil or unconfigured Provider hands out no-op providers, so callers never need nil checks.
type Provider struct {
	tp   *sdktrace.TracerProvider
	mp   *sdkmetric.MeterProvider
	prop propagation.TextMapPropagator

	once sync.Once
	err  error
}

// TracerProvider returns the trace provider (a no-op provider when p is nil or tracing is not configured).
func (p *Provider) TracerProvider() trace.TracerProvider {
	if p == nil || p.tp == nil {
		return tracenoop.NewTracerProvider()
	}
	return p.tp
}

// MeterProvider returns the meter provider (a no-op provider when p is nil or metrics are not configured).
func (p *Provider) MeterProvider() metric.MeterProvider {
	if p == nil || p.mp == nil {
		return metricnoop.NewMeterProvider()
	}
	return p.mp
}

// Propagator returns the configured text-map propagator (OTEL_PROPAGATORS, default tracecontext+baggage),
// or a no-op propagator when p is nil.
func (p *Provider) Propagator() propagation.TextMapPropagator {
	if p == nil || p.prop == nil {
		return propagation.NewCompositeTextMapPropagator()
	}
	return p.prop
}

// TracesEnabled reports whether a real trace pipeline was created.
func (p *Provider) TracesEnabled() bool { return p != nil && p.tp != nil }

// MetricsEnabled reports whether a real metric pipeline was created.
func (p *Provider) MetricsEnabled() bool { return p != nil && p.mp != nil }

// Enabled reports whether any signal is active. When false the Provider is a pure no-op.
func (p *Provider) Enabled() bool { return p != nil && (p.tp != nil || p.mp != nil) }

// ForceFlush flushes pending spans and metrics concurrently without stopping the pipelines,
// so a stalled trace exporter never starves metrics (or vice versa).
// Safe to call on a nil or unconfigured Provider and concurrently from multiple goroutines.
func (p *Provider) ForceFlush(ctx context.Context) error {
	if p == nil {
		return nil
	}
	return p.runSignals(ctx, (*sdktrace.TracerProvider).ForceFlush, (*sdkmetric.MeterProvider).ForceFlush)
}

// Shutdown flushes and stops both pipelines concurrently. It is safe to call on a nil Provider,
// more than once, and from multiple goroutines; every call returns the result of the first.
// Pass a context with a deadline to bound the final flush.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.once.Do(func() {
		p.err = p.runSignals(ctx, (*sdktrace.TracerProvider).Shutdown, (*sdkmetric.MeterProvider).Shutdown)
	})
	return p.err
}

func (p *Provider) runSignals(
	ctx context.Context,
	traceOp func(*sdktrace.TracerProvider, context.Context) error,
	metricOp func(*sdkmetric.MeterProvider, context.Context) error,
) error {
	var (
		traceErr  error
		metricErr error
		wg        sync.WaitGroup
	)
	if p.tp != nil {
		wg.Go(func() {
			traceErr = traceOp(p.tp, ctx)
		})
	}
	if p.mp != nil {
		wg.Go(func() {
			metricErr = metricOp(p.mp, ctx)
		})
	}
	wg.Wait()
	return errors.Join(traceErr, metricErr)
}

// New builds an instance-scoped Provider from options and OpenTelemetry environment variables
// without touching process-global state. Signals with no configured endpoint (and no injected
// exporter), or disabled by OTEL_SDK_DISABLED / OTEL_<SIGNAL>_EXPORTER=none, are no-ops.
func New(ctx context.Context, opts ...Option) (*Provider, error) {
	return build(ctx, newConfig(opts))
}

// Init is New plus registration of the tracer provider, meter provider, and propagator as the
// OpenTelemetry globals. Only active signals are registered: an unconfigured Provider leaves the
// globals untouched. Callers should defer Shutdown.
func Init(ctx context.Context, opts ...Option) (*Provider, error) {
	p, err := New(ctx, opts...)
	if err != nil {
		return nil, err
	}
	if p.tp != nil {
		otel.SetTracerProvider(p.tp)
	}
	if p.mp != nil {
		otel.SetMeterProvider(p.mp)
	}
	if p.Enabled() {
		otel.SetTextMapPropagator(p.prop)
	}
	return p, nil
}

func build(ctx context.Context, c *config) (*Provider, error) {
	if c.sdkDisabled() {
		prop := c.propagator
		if prop == nil {
			prop = defaultPropagator()
		}
		return &Provider{prop: prop}, nil
	}
	prop, err := c.resolvePropagator()
	if err != nil {
		return nil, err
	}
	p := &Provider{prop: prop}
	res, err := c.resource(ctx)
	if err != nil {
		return nil, err
	}
	tracesURL, tracesOn, err := c.signalActive(signalTraces, c.traceExporter != nil)
	if err != nil {
		return nil, err
	}
	metricsURL, metricsOn, err := c.signalActive(signalMetrics, c.metricReader != nil)
	if err != nil {
		return nil, err
	}
	if tracesOn {
		if p.tp, err = c.buildTraces(ctx, res, tracesURL); err != nil {
			return nil, err
		}
	}
	if metricsOn {
		if p.mp, err = c.buildMetrics(ctx, res, metricsURL); err != nil {
			if p.tp != nil {
				rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackShutdownTimeout)
				defer cancel()
				err = errors.Join(err, p.tp.Shutdown(rbCtx))
			}
			return nil, err
		}
	}
	return p, nil
}

// signalActive decides whether a signal gets a real pipeline and returns its resolved
// OTLP/HTTP endpoint URL (empty when injected or disabled). An injected component always
// enables the signal; otherwise a configured endpoint is required and OTEL_<SIGNAL>_EXPORTER must not be "none".
func (c *config) signalActive(s signal, injected bool) (endpointURL string, active bool, err error) {
	allowed, err := c.exporterEnabled(s)
	if err != nil {
		return "", false, err
	}
	if !allowed {
		return "", false, nil
	}
	if injected {
		return "", true, nil
	}
	u, err := c.resolveEndpoint(s)
	return u, u != "", err
}

func (c *config) resource(ctx context.Context) (*resource.Resource, error) {
	envAttrs, err := parseKeyValues(envResourceAttrs, c.env(envResourceAttrs))
	if err != nil {
		return nil, err
	}
	merged := make(map[string]string, len(envAttrs)+3)
	for _, pair := range envAttrs {
		merged[pair.key] = pair.value
	}
	if v := c.env(envServiceName); v != "" {
		merged["service.name"] = v
	}
	if c.serviceName != "" {
		merged["service.name"] = c.serviceName
	}
	if c.serviceVersion != "" {
		merged["service.version"] = c.serviceVersion
	}
	if c.environment != "" {
		merged["deployment.environment.name"] = c.environment
	}
	kvs := make([]attribute.KeyValue, 0, len(merged)+len(c.attrs))
	for k, v := range merged {
		kvs = append(kvs, attribute.String(k, v))
	}
	kvs = append(kvs, c.attrs...)
	return resource.New(ctx, resource.WithTelemetrySDK(), resource.WithAttributes(kvs...))
}

func (c *config) buildTraces(ctx context.Context, res *resource.Resource, endpointURL string) (*sdktrace.TracerProvider, error) {
	sampler, err := c.resolveSampler()
	if err != nil {
		return nil, err
	}
	exp := c.traceExporter
	if exp == nil {
		hs, herr := c.resolveHTTP(signalTraces, endpointURL)
		if herr != nil {
			return nil, herr
		}
		factory := c.newTraceExporter
		if factory == nil {
			factory = defaultTraceExporter
		}
		if exp, err = factory(ctx, hs); err != nil {
			return nil, fmt.Errorf("otlp: create trace exporter: %w", err)
		}
	}
	return sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(pinnedResourceSpanExporter{SpanExporter: exp, res: res}),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
	), nil
}

func (c *config) buildMetrics(ctx context.Context, res *resource.Resource, endpointURL string) (*sdkmetric.MeterProvider, error) {
	reader := c.metricReader
	if reader == nil {
		hs, err := c.resolveHTTP(signalMetrics, endpointURL)
		if err != nil {
			return nil, err
		}
		interval, err := c.resolveMetricInterval()
		if err != nil {
			return nil, err
		}
		factory := c.newMetricExporter
		if factory == nil {
			factory = defaultMetricExporter
		}
		exp, err := factory(ctx, hs)
		if err != nil {
			return nil, fmt.Errorf("otlp: create metric exporter: %w", err)
		}
		var ropts []sdkmetric.PeriodicReaderOption
		if interval > 0 {
			ropts = append(ropts, sdkmetric.WithInterval(interval))
		}
		reader = sdkmetric.NewPeriodicReader(pinnedResourceMetricExporter{Exporter: exp, res: res}, ropts...)
	}
	return sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader), sdkmetric.WithResource(res)), nil
}

func defaultTraceExporter(ctx context.Context, hs httpSettings) (sdktrace.SpanExporter, error) {
	comp := otlptracehttp.NoCompression
	if hs.gzip {
		comp = otlptracehttp.GzipCompression
	}
	opts := []otlptracehttp.Option{
		otlptracehttp.WithEndpointURL(hs.url),
		otlptracehttp.WithEncoding(otlptracehttp.EncodingProtobuf),
		otlptracehttp.WithHeaders(hs.headers),
		otlptracehttp.WithTimeout(hs.timeout),
		otlptracehttp.WithCompression(comp),
	}
	if hs.tlsConfig != nil {
		opts = append(opts, otlptracehttp.WithTLSClientConfig(hs.tlsConfig))
	}
	if hs.httpClient != nil {
		opts = append(opts, otlptracehttp.WithHTTPClient(hs.httpClient))
	}
	return otlptracehttp.New(ctx, opts...)
}

func defaultMetricExporter(ctx context.Context, hs httpSettings) (sdkmetric.Exporter, error) {
	comp := otlpmetrichttp.NoCompression
	if hs.gzip {
		comp = otlpmetrichttp.GzipCompression
	}
	opts := []otlpmetrichttp.Option{
		otlpmetrichttp.WithEndpointURL(hs.url),
		otlpmetrichttp.WithHeaders(hs.headers),
		otlpmetrichttp.WithTimeout(hs.timeout),
		otlpmetrichttp.WithCompression(comp),
	}
	if hs.tlsConfig != nil {
		opts = append(opts, otlpmetrichttp.WithTLSClientConfig(hs.tlsConfig))
	}
	if hs.httpClient != nil {
		opts = append(opts, otlpmetrichttp.WithHTTPClient(hs.httpClient))
	}
	return otlpmetrichttp.New(ctx, opts...)
}

func defaultPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
}

func propagatorFromEnv(raw string) (propagation.TextMapPropagator, error) {
	if raw == "" {
		return defaultPropagator(), nil
	}
	var props []propagation.TextMapPropagator
	for _, name := range strings.Split(raw, ",") {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "tracecontext":
			props = append(props, propagation.TraceContext{})
		case "baggage":
			props = append(props, propagation.Baggage{})
		case "none", "":
		default:
			return nil, fmt.Errorf("%w: %s=%q (supported: tracecontext, baggage, none)", ErrInvalidConfig, envPropagators, name)
		}
	}
	return propagation.NewCompositeTextMapPropagator(props...), nil
}

// pinnedResourceSpan overrides ReadOnlySpan.Resource so that sdktrace.WithResource's
// internal merge of resource.Environment() never leaks OS env vars past WithEnvLookup.
type pinnedResourceSpan struct {
	sdktrace.ReadOnlySpan
	res *resource.Resource
}

func (s pinnedResourceSpan) Resource() *resource.Resource { return s.res }

type pinnedResourceSpanExporter struct {
	sdktrace.SpanExporter
	res *resource.Resource
}

func (e pinnedResourceSpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	pinned := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, sp := range spans {
		pinned[i] = pinnedResourceSpan{ReadOnlySpan: sp, res: e.res}
	}
	return e.SpanExporter.ExportSpans(ctx, pinned)
}

type pinnedResourceMetricExporter struct {
	sdkmetric.Exporter
	res *resource.Resource
}

func (e pinnedResourceMetricExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	cloned := *rm
	cloned.Resource = e.res
	return e.Exporter.Export(ctx, &cloned)
}
