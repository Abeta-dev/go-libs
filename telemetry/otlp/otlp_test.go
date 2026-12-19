// SPDX-License-Identifier: MIT

package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func env(m map[string]string) Option {
	return WithEnvLookup(func(k string) string { return m[k] })
}

type capture struct {
	mu   sync.Mutex
	reqs map[string][]byte
	hdr  map[string]http.Header
}

func newCollector(t *testing.T) (*httptest.Server, *capture) {
	t.Helper()
	c := &capture{reqs: map[string][]byte{}, hdr: map[string]http.Header{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rd io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			rd = zr
		}
		b, _ := io.ReadAll(rd)
		c.mu.Lock()
		c.reqs[r.URL.Path] = b
		c.hdr[r.URL.Path] = r.Header.Clone()
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

func (c *capture) get(path string) ([]byte, http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reqs[path], c.hdr[path]
}

func emit(t *testing.T, p *Provider) {
	t.Helper()
	_, span := p.TracerProvider().Tracer("t").Start(context.Background(), "op")
	span.End()
	ctr, err := p.MeterProvider().Meter("m").Int64Counter("requests_total")
	if err != nil {
		t.Fatal(err)
	}
	ctr.Add(context.Background(), 3)
}

func TestUnconfiguredIsNoOp(t *testing.T) {
	before := otel.GetTracerProvider()
	p, err := Init(context.Background(), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled() || p.TracesEnabled() || p.MetricsEnabled() {
		t.Fatal("unconfigured provider must be a no-op")
	}
	emit(t, p) // no-op providers must be usable
	if otel.GetTracerProvider() != before {
		t.Fatal("Init must not touch globals when unconfigured")
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.Propagator() == nil {
		t.Fatal("propagator must always be available")
	}
}

func TestEndToEndOTLPHTTPFromEnv(t *testing.T) {
	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":    srv.URL + "/",
		"OTEL_EXPORTER_OTLP_HEADERS":     "authorization=Bearer%20tok,x-team=core",
		"OTEL_SERVICE_NAME":              "svc-from-env",
		"OTEL_RESOURCE_ATTRIBUTES":       "k8s.pod=pod-1,deployment.environment.name=staging",
		"OTEL_EXPORTER_OTLP_TIMEOUT":     "5000",
		"OTEL_METRIC_EXPORT_INTERVAL":    "100",
		"OTEL_TRACES_SAMPLER":            "always_on",
		"OTEL_EXPORTER_OTLP_PROTOCOL":    "http/protobuf",
		"OTEL_EXPORTER_OTLP_COMPRESSION": "none",
	}), WithServiceVersion("1.2.3"), WithEnvironment("prod"), WithResourceAttributes(attribute.String("team", "core")))
	if err != nil {
		t.Fatal(err)
	}
	if !p.TracesEnabled() || !p.MetricsEnabled() || !p.Enabled() {
		t.Fatal("both signals expected")
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Shutdown(context.Background()); err != nil { // idempotent
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		body, hdr := cap.get(path)
		if len(body) == 0 {
			t.Fatalf("no payload at %s", path)
		}
		if hdr.Get("Authorization") != "Bearer tok" || hdr.Get("X-Team") != "core" {
			t.Fatalf("%s headers not forwarded: %v", path, hdr)
		}
		for _, want := range []string{"svc-from-env", "1.2.3", "prod", "pod-1", "core"} {
			if !bytes.Contains(body, []byte(want)) {
				t.Fatalf("%s payload missing resource value %q", path, want)
			}
		}
		if bytes.Contains(body, []byte("staging")) {
			t.Fatalf("%s: explicit option must override OTEL_RESOURCE_ATTRIBUTES", path)
		}
	}
}

func TestOptionsOverrideEnvAndGzip(t *testing.T) {
	srv, cap := newCollector(t)
	host := strings.TrimPrefix(srv.URL, "http://")
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://ignored.invalid:1",
		"OTEL_SERVICE_NAME":           "env-name",
	}), WithEndpoint(host), WithInsecure(), WithServiceName("opt-name"), WithGzip(),
		WithHeaders(map[string]string{"x-a": "1"}), WithHeaders(map[string]string{"x-b": "2"}),
		WithTimeout(0), WithTimeout(3*time.Second), WithMetricInterval(0), WithMetricInterval(50*time.Millisecond),
		WithSampler(nil), WithSampler(sdktrace.AlwaysSample()), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	body, hdr := cap.get("/v1/traces")
	if !bytes.Contains(body, []byte("opt-name")) || bytes.Contains(body, []byte("env-name")) {
		t.Fatal("WithServiceName must override OTEL_SERVICE_NAME")
	}
	if hdr.Get("Content-Encoding") != "gzip" || hdr.Get("X-A") != "1" || hdr.Get("X-B") != "2" {
		t.Fatalf("unexpected headers %v", hdr)
	}
}

func TestSignalSpecificEndpointUsedAsIs(t *testing.T) {
	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": srv.URL + "/custom/traces",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS":  "x-sig=t",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !p.TracesEnabled() || p.MetricsEnabled() {
		t.Fatal("only traces configured")
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if body, hdr := cap.get("/custom/traces"); len(body) == 0 || hdr.Get("X-Sig") != "t" {
		t.Fatal("signal-specific endpoint/headers not honoured")
	}
}

func TestExporterNoneAndSDKDisabled(t *testing.T) {
	srv, _ := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_TRACES_EXPORTER": "none",
	}))
	if err != nil || p.TracesEnabled() || !p.MetricsEnabled() {
		t.Fatalf("traces none: err=%v enabled=%v/%v", err, p.TracesEnabled(), p.MetricsEnabled())
	}
	_ = p.Shutdown(context.Background())

	p, err = New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_SDK_DISABLED": "TRUE",
	}))
	if err != nil || p.Enabled() {
		t.Fatalf("disabled: err=%v enabled=%v", err, p.Enabled())
	}
}

func TestInjectedExportersAndGlobals(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	reader := sdkmetric.NewManualReader()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() { otel.SetTracerProvider(prevTP); otel.SetTextMapPropagator(prevProp) })

	p, err := Init(context.Background(), env(nil), WithServiceName("inj"), WithSpanExporter(nil), WithSpanExporter(exp), WithMetricReader(nil), WithMetricReader(reader))
	if err != nil {
		t.Fatal(err)
	}
	if otel.GetTracerProvider() != p.TracerProvider() {
		t.Fatal("Init must register the global tracer provider")
	}
	_, span := otel.Tracer("g").Start(context.Background(), "global-span")
	span.End()
	ctr, _ := otel.Meter("g").Int64Counter("c")
	ctr.Add(context.Background(), 1)
	if err := p.tp.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Capture before Shutdown: tracetest.InMemoryExporter resets stored spans on Shutdown.
	spans := exp.GetSpans()
	if len(spans) != 1 || spans[0].Name != "global-span" {
		t.Fatalf("spans = %v", spans)
	}
	found := false
	for _, kv := range spans[0].Resource.Attributes() {
		if kv.Key == "service.name" && kv.Value.AsString() == "inj" {
			found = true
		}
	}
	if !found {
		t.Fatal("service.name missing from resource")
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if len(rm.ScopeMetrics) == 0 {
		t.Fatal("expected collected metric")
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

type failingExporter struct {
	tracetest.InMemoryExporter
	err error
}

func (f *failingExporter) Shutdown(ctx context.Context) error {
	if f.err != nil {
		return f.err
	}
	<-ctx.Done()
	return ctx.Err()
}

type failingMetricExporter struct {
	err error
}

func (failingMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

func (failingMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(sdkmetric.InstrumentKindCounter)
}

func (failingMetricExporter) Export(context.Context, *metricdata.ResourceMetrics) error {
	return nil
}

func (failingMetricExporter) ForceFlush(context.Context) error { return nil }

func (f failingMetricExporter) Shutdown(context.Context) error { return f.err }

func TestShutdownJoinsErrorsAndRespectsTimeout(t *testing.T) {
	traceErr := errors.New("trace shutdown boom")
	metricErr := errors.New("metric shutdown boom")
	reader := sdkmetric.NewPeriodicReader(failingMetricExporter{err: metricErr})
	p, err := New(context.Background(), env(nil),
		WithSpanExporter(&failingExporter{err: traceErr}),
		WithMetricReader(reader),
	)
	if err != nil {
		t.Fatal(err)
	}
	err = p.Shutdown(context.Background())
	if !errors.Is(err, traceErr) || !errors.Is(err, metricErr) {
		t.Fatalf("expected joined trace+metric shutdown errors, got %v", err)
	}

	// Verify Shutdown honours caller deadline when an exporter blocks.
	p2, err := New(context.Background(), env(nil), WithSpanExporter(&failingExporter{}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := p2.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on timed-out shutdown, got %v", err)
	}
}

func TestInitInvalidConfigReturnsError(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	if _, err := Init(context.Background(), env(map[string]string{"OTEL_PROPAGATORS": "b3"})); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig from Init, got %v", err)
	}
	if otel.GetTracerProvider() != prevTP {
		t.Fatal("failed Init must not mutate global tracer provider")
	}
}

func TestEnvInsecureSchemeLessEndpoint(t *testing.T) {
	srv, cap := newCollector(t)
	host := strings.TrimPrefix(srv.URL, "http://")
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": host,
		"OTEL_EXPORTER_OTLP_INSECURE": "true",
		"OTEL_SERVICE_NAME":           "insecure-env-svc",
	}))
	if err != nil {
		t.Fatal(err)
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if body, _ := cap.get("/v1/traces"); !bytes.Contains(body, []byte("insecure-env-svc")) {
		t.Fatal("expected trace export over http via OTEL_EXPORTER_OTLP_INSECURE=true")
	}
}

func TestPropagators(t *testing.T) {
	p, err := New(context.Background(), env(map[string]string{"OTEL_PROPAGATORS": "tracecontext, baggage ,none"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Propagator().Fields()) == 0 {
		t.Fatal("expected tracecontext/baggage fields")
	}
	d, _ := New(context.Background(), env(nil))
	fields := strings.Join(d.Propagator().Fields(), ",")
	if !strings.Contains(fields, "traceparent") || !strings.Contains(fields, "baggage") {
		t.Fatalf("default propagator fields = %s", fields)
	}
	n, _ := New(context.Background(), env(map[string]string{"OTEL_PROPAGATORS": "none"}))
	if len(n.Propagator().Fields()) != 0 {
		t.Fatal("none must disable propagation")
	}
}

func TestInvalidConfigurationFailsFast(t *testing.T) {
	srv, _ := newCollector(t)
	good := map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for kk, vv := range good {
			m[kk] = vv
		}
		m[k] = v
		return m
	}
	cases := map[string]map[string]string{
		"bad propagator":        {"OTEL_PROPAGATORS": "b3"},
		"bad resource attrs":    {"OTEL_RESOURCE_ATTRIBUTES": "novalue"},
		"bad traces exporter":   {"OTEL_TRACES_EXPORTER": "jaeger"},
		"bad metrics exporter":  with("OTEL_METRICS_EXPORTER", "prometheus"),
		"bad endpoint scheme":   {"OTEL_EXPORTER_OTLP_ENDPOINT": "ftp://host"},
		"bad endpoint url":      {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://%zz"},
		"grpc protocol":         with("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc"),
		"bad headers":           with("OTEL_EXPORTER_OTLP_HEADERS", "=x"),
		"bad header encoding":   with("OTEL_EXPORTER_OTLP_HEADERS", "k=%zz"),
		"bad header key coding": with("OTEL_EXPORTER_OTLP_HEADERS", "%zz=v"),
		"bad timeout":           with("OTEL_EXPORTER_OTLP_TIMEOUT", "-1"),
		"bad compression":       with("OTEL_EXPORTER_OTLP_COMPRESSION", "zstd"),
		"bad sampler":           with("OTEL_TRACES_SAMPLER", "weird"),
		"bad sampler arg":       with("OTEL_TRACES_SAMPLER_ARG", "2"),
		"bad interval":          with("OTEL_METRIC_EXPORT_INTERVAL", "abc"),
	}
	cases["bad sampler arg"]["OTEL_TRACES_SAMPLER"] = "traceidratio"
	for name, m := range cases {
		if _, err := New(context.Background(), env(m)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: expected ErrInvalidConfig, got %v", name, err)
		}
	}
	// A bad metrics-only setting must surface even when traces were already built, and tear traces down.
	if _, err := New(context.Background(), env(with("OTEL_METRICS_EXPORTER", "x"))); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("metrics exporter validation: %v", err)
	}
	if _, err := New(context.Background(), env(map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": srv.URL, "OTEL_METRIC_EXPORT_INTERVAL": "0"})); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("interval validation: %v", err)
	}
	if _, err := New(context.Background(), env(map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL": "grpc"})); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("metrics protocol validation: %v", err)
	}
}

func TestSamplerVariants(t *testing.T) {
	for _, name := range []string{"", "always_on", "always_off", "traceidratio", "parentbased_always_on", "parentbased_always_off", "parentbased_traceidratio"} {
		s, err := samplerFromEnv(strings.ToUpper(name), "0.5")
		if err != nil || s == nil {
			t.Fatalf("%q: %v", name, err)
		}
	}
	s, _ := samplerFromEnv("traceidratio", "")
	if s.Description() != sdktrace.TraceIDRatioBased(1).Description() {
		t.Fatalf("missing arg must default to ratio 1.0, got %s", s.Description())
	}
}

func TestExporterFactoryFailures(t *testing.T) {
	srv, _ := newCollector(t)
	boom := errors.New("factory failed")
	cfgEnv := env(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL})
	_, err := build(context.Background(), func() *config {
		c := newConfig([]Option{cfgEnv})
		c.newTraceExporter = func(context.Context, httpSettings) (sdktrace.SpanExporter, error) { return nil, boom }
		return c
	}())
	if !errors.Is(err, boom) {
		t.Fatalf("trace factory error not propagated: %v", err)
	}
	_, err = build(context.Background(), func() *config {
		c := newConfig([]Option{cfgEnv})
		c.newMetricExporter = func(context.Context, httpSettings) (sdkmetric.Exporter, error) { return nil, boom }
		return c
	}())
	if !errors.Is(err, boom) {
		t.Fatalf("metric factory error not propagated: %v", err)
	}
}

func TestSpanContextPropagationRoundTrip(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	p, err := New(context.Background(), env(nil), WithSpanExporter(exp))
	if err != nil {
		t.Fatal(err)
	}
	ctx, span := p.TracerProvider().Tracer("t").Start(context.Background(), "parent")
	carrier := propagation.MapCarrier{}
	p.Propagator().Inject(ctx, carrier)
	span.End()
	if carrier.Get("traceparent") == "" {
		t.Fatal("traceparent not injected")
	}
	remote := p.Propagator().Extract(context.Background(), carrier)
	if !trace.SpanContextFromContext(remote).IsRemote() {
		t.Fatal("extracted span context must be remote")
	}
	_ = p.Shutdown(context.Background())
}
