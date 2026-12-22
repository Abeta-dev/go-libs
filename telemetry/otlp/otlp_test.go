// SPDX-License-Identifier: MIT

package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	mu      sync.Mutex
	reqs    map[string][]byte
	hdr     map[string]http.Header
	history map[string][]http.Header
}

func newCollectorHandler(c *capture) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rd io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer func() { _ = zr.Close() }()
			rd = zr
		}
		b, _ := io.ReadAll(rd)
		cloned := r.Header.Clone()
		c.mu.Lock()
		c.reqs[r.URL.Path] = b
		c.hdr[r.URL.Path] = cloned
		c.history[r.URL.Path] = append(c.history[r.URL.Path], cloned)
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	})
}

func newCollector(t *testing.T) (*httptest.Server, *capture) {
	t.Helper()
	c := &capture{reqs: map[string][]byte{}, hdr: map[string]http.Header{}, history: map[string][]http.Header{}}
	srv := httptest.NewServer(newCollectorHandler(c))
	t.Cleanup(srv.Close)
	return srv, c
}

func newTLSCollector(t *testing.T) (*httptest.Server, *capture, *tls.Config) {
	t.Helper()
	c := &capture{reqs: map[string][]byte{}, hdr: map[string]http.Header{}, history: map[string][]http.Header{}}
	srv := httptest.NewTLSServer(newCollectorHandler(c))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, c, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

func (c *capture) get(path string) ([]byte, http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reqs[path], c.hdr[path]
}

func (c *capture) headersHistory(path string) []http.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]http.Header, len(c.history[path]))
	copy(out, c.history[path])
	return out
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
	if err := p.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.Propagator() == nil {
		t.Fatal("propagator must always be available")
	}
}

func TestNilProviderReceiverSafety(t *testing.T) {
	var p *Provider
	if p.Enabled() || p.TracesEnabled() || p.MetricsEnabled() {
		t.Fatal("nil provider must report disabled")
	}
	if p.TracerProvider() == nil || p.MeterProvider() == nil || p.Propagator() == nil {
		t.Fatal("nil provider accessors must return non-nil no-op implementations")
	}
	emit(t, p)
	if err := p.ForceFlush(context.Background()); err != nil {
		t.Fatalf("nil ForceFlush: %v", err)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("nil Shutdown: %v", err)
	}
}

func TestEndToEndOTLPHTTPFromEnv(t *testing.T) {
	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":    srv.URL + "/",
		"OTEL_EXPORTER_OTLP_HEADERS":     "authorization=Bearer%20tok,x-team=core, ,X-Token_1.0!#$%25&'*+^`|~=val\tok",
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
		WithHeaders(nil), WithHeaders(map[string]string{"x-a": "1"}), WithHeaders(map[string]string{"x-b": "2"}),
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

func TestWithCompressionFalseOverridesEnvGzip(t *testing.T) {
	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":    srv.URL,
		"OTEL_EXPORTER_OTLP_COMPRESSION": "gzip",
	}), WithCompression(false))
	if err != nil {
		t.Fatal(err)
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		body, hdr := cap.get(path)
		if len(body) == 0 {
			t.Fatalf("expected payload at %s", path)
		}
		if hdr.Get("Content-Encoding") != "" {
			t.Fatalf("%s: WithCompression(false) must disable gzip, got %q", path, hdr.Get("Content-Encoding"))
		}
	}
}

func TestWithEnvLookupHermeticityAgainstOSEnv(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-os-leak=os-secret,authorization=Bearer%20os-leaked-tok")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "x-os-trace-leak=1")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_HEADERS", "x-os-metric-leak=1")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "gzip")
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "1")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/json")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "os.leak=OS_LEAKED_RESOURCE_VALUE")
	t.Setenv("OTEL_SERVICE_NAME", "os-leaked-service-name")

	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL,
		"OTEL_SERVICE_NAME":           "hermetic-svc",
	}))
	if err != nil {
		t.Fatal(err)
	}
	emit(t, p)
	if err := p.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		body, hdr := cap.get(path)
		if len(body) == 0 {
			t.Fatalf("no payload at %s", path)
		}
		for _, leaked := range []string{"X-Os-Leak", "X-Os-Trace-Leak", "X-Os-Metric-Leak", "Authorization"} {
			if v := hdr.Get(leaked); v != "" {
				t.Fatalf("%s leaked real OS header %s=%q across WithEnvLookup", path, leaked, v)
			}
		}
		if hdr.Get("Content-Encoding") != "" {
			t.Fatalf("%s leaked real OS OTEL_EXPORTER_OTLP_COMPRESSION=%q", path, hdr.Get("Content-Encoding"))
		}
		if ct := hdr.Get("Content-Type"); ct != "application/x-protobuf" {
			t.Fatalf("%s expected application/x-protobuf, got %q (OS protocol leaked?)", path, ct)
		}
		if !bytes.Contains(body, []byte("hermetic-svc")) {
			t.Fatalf("%s missing hermetic service.name", path)
		}
		if bytes.Contains(body, []byte("OS_LEAKED_RESOURCE_VALUE")) || bytes.Contains(body, []byte("os-leaked-service-name")) {
			t.Fatalf("%s leaked real OS resource attributes across WithEnvLookup", path)
		}
	}
}

func TestHeaderCaseCanonicalizationDeterministicOverride(t *testing.T) {
	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL,
		"OTEL_EXPORTER_OTLP_HEADERS":  "authorization=Bearer%20REVOKED_OLD,x-team=old-team",
	}), WithHeaders(map[string]string{
		"Authorization": "Bearer FRESH_NEW",
		"X-Team":        "new-team",
	}))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		emit(t, p)
		if err := p.ForceFlush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		hist := cap.headersHistory(path)
		if len(hist) == 0 {
			t.Fatalf("expected recorded requests for %s", path)
		}
		for i, hdr := range hist {
			if got := hdr.Get("Authorization"); got != "Bearer FRESH_NEW" {
				t.Fatalf("%s req %d: expected canonical override Bearer FRESH_NEW, got %q", path, i, got)
			}
			if got := hdr.Get("X-Team"); got != "new-team" {
				t.Fatalf("%s req %d: expected X-Team=new-team, got %q", path, i, got)
			}
		}
	}
}

func TestSecretRedactionInErrors(t *testing.T) {
	srv, _ := newCollector(t)
	cases := []struct {
		name    string
		envMap  map[string]string
		opts    []Option
		wantSub string
		forbid  []string
	}{
		{
			name:    "malformed header pair omits raw bearer token",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_HEADERS": "Bearer TOPSECRET_MALFORMED"},
			wantSub: "OTEL_EXPORTER_OTLP_HEADERS entry 1",
			forbid:  []string{"TOPSECRET_MALFORMED"},
		},
		{
			name:    "invalid key percent encoding omits value",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_HEADERS": "%zz=TOPSECRET_KEY"},
			wantSub: "OTEL_EXPORTER_OTLP_HEADERS entry 1",
			forbid:  []string{"TOPSECRET_KEY"},
		},
		{
			name:    "invalid value percent encoding emits var index and key only",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_HEADERS": "x-ok=1,authorization=Bearer%zzTOPSECRET_VAL"},
			wantSub: `OTEL_EXPORTER_OTLP_HEADERS entry 2 (key "authorization")`,
			forbid:  []string{"TOPSECRET_VAL"},
		},
		{
			name:    "signal specific header error cites exact signal env var",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_TRACES_HEADERS": "authorization=Bearer%zzSIGSECRET"},
			wantSub: `OTEL_EXPORTER_OTLP_TRACES_HEADERS entry 1 (key "authorization")`,
			forbid:  []string{"SIGSECRET"},
		},
		{
			name:    "endpoint userinfo rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "https://svcuser:TOPSECRETPASS@collector.example.com:4318"},
			wantSub: "OTEL_EXPORTER_OTLP_ENDPOINT",
			forbid:  []string{"TOPSECRETPASS", "svcuser"},
		},
		{
			name:    "unparseable endpoint with userinfo redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "https://svcuser:TOPSECRETPASS@%zz:4318"},
			wantSub: "OTEL_EXPORTER_OTLP_ENDPOINT",
			forbid:  []string{"TOPSECRETPASS", "svcuser"},
		},
		{
			name:    "endpoint control chars rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "https://svcuser:TOPSECRETPASS@collector.example.com\r\nX-Injected: 1"},
			wantSub: "OTEL_EXPORTER_OTLP_ENDPOINT",
			forbid:  []string{"TOPSECRETPASS", "X-Injected"},
		},
		{
			name:    "env header CRLF value rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer%20TOPSECRET_CRLF%0d%0aX-Evil:1"},
			wantSub: `OTEL_EXPORTER_OTLP_HEADERS header "Authorization"`,
			forbid:  []string{"TOPSECRET_CRLF", "X-Evil"},
		},
		{
			name:    "option header NUL value rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL},
			opts:    []Option{WithHeaders(map[string]string{"Authorization": "Bearer TOPSECRET_NUL\x00"})},
			wantSub: `WithHeaders header "Authorization"`,
			forbid:  []string{"TOPSECRET_NUL"},
		},
		{
			name:    "option header DEL value rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL},
			opts:    []Option{WithHeaders(map[string]string{"Authorization": "Bearer TOPSECRET_DEL\x7f"})},
			wantSub: `WithHeaders header "Authorization"`,
			forbid:  []string{"TOPSECRET_DEL"},
		},
		{
			name:    "env invalid header name rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_HEADERS": "Bad Header=TOPSECRET_NAME"},
			wantSub: "OTEL_EXPORTER_OTLP_HEADERS contains invalid HTTP header name",
			forbid:  []string{"TOPSECRET_NAME"},
		},
		{
			name:    "option invalid empty header name rejected and redacted",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL},
			opts:    []Option{WithHeaders(map[string]string{"": "TOPSECRET_EMPTY"})},
			wantSub: "WithHeaders contains invalid HTTP header name",
			forbid:  []string{"TOPSECRET_EMPTY"},
		},
		{
			name:    "option invalid space header name rejected",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL},
			opts:    []Option{WithHeaders(map[string]string{"Bad Key": "TOPSECRET_SPACE"})},
			wantSub: "WithHeaders contains invalid HTTP header name",
			forbid:  []string{"TOPSECRET_SPACE"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]Option{env(tc.envMap)}, tc.opts...)
			_, err := New(context.Background(), opts...)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantSub) {
				t.Fatalf("expected error containing %q, got %q", tc.wantSub, msg)
			}
			for _, bad := range tc.forbid {
				if strings.Contains(msg, bad) {
					t.Fatalf("error leaked secret %q: %q", bad, msg)
				}
			}
		})
	}
}

func TestSignalSpecificEndpointAndInsecure(t *testing.T) {
	srv, cap := newCollector(t)
	host := strings.TrimPrefix(srv.URL, "http://")
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT":  host + "/custom/traces",
		"OTEL_EXPORTER_OTLP_TRACES_INSECURE":  "true",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS":   "x-sig=t",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": host + "/custom/metrics",
		"OTEL_EXPORTER_OTLP_METRICS_INSECURE": "true",
		"OTEL_EXPORTER_OTLP_METRICS_HEADERS":  "x-sig=m",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !p.TracesEnabled() || !p.MetricsEnabled() {
		t.Fatal("both signals expected")
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if body, hdr := cap.get("/custom/traces"); len(body) == 0 || hdr.Get("X-Sig") != "t" {
		t.Fatal("signal-specific traces endpoint/insecure/headers not honoured")
	}
	if body, hdr := cap.get("/custom/metrics"); len(body) == 0 || hdr.Get("X-Sig") != "m" {
		t.Fatal("signal-specific metrics endpoint/insecure/headers not honoured")
	}
}

func TestEnterpriseOptionsTLSHTTPClientAndPropagator(t *testing.T) {
	srv, cap, tlsCfg := newTLSCollector(t)
	customProp := propagation.Baggage{}

	// 1. WithTLSConfig + WithPropagator (overrides invalid OTEL_PROPAGATORS)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL,
		"OTEL_PROPAGATORS":            "b3-ignored-because-option-wins",
	}), WithTLSConfig(nil), WithTLSConfig(tlsCfg), WithPropagator(nil), WithPropagator(customProp))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Propagator().Fields(), ","); got != "baggage" {
		t.Fatalf("expected custom baggage propagator, got %q", got)
	}
	emit(t, p)
	if err := p.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		if body, _ := cap.get(path); len(body) == 0 {
			t.Fatalf("expected TLS export at %s", path)
		}
	}

	// 2. WithHTTPClient
	srv2, cap2, _ := newTLSCollector(t)
	p2, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv2.URL,
	}), WithHTTPClient(nil), WithHTTPClient(srv2.Client()))
	if err != nil {
		t.Fatal(err)
	}
	emit(t, p2)
	if err := p2.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/traces", "/v1/metrics"} {
		if body, _ := cap2.get(path); len(body) == 0 {
			t.Fatalf("expected custom http.Client export at %s", path)
		}
	}
}

func TestExporterNoneAndSDKDisabledKillSwitch(t *testing.T) {
	srv, _ := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_TRACES_EXPORTER": "none",
	}))
	if err != nil || p.TracesEnabled() || !p.MetricsEnabled() {
		t.Fatalf("traces none: err=%v enabled=%v/%v", err, p.TracesEnabled(), p.MetricsEnabled())
	}
	_ = p.Shutdown(context.Background())

	// Kill-switch must succeed cleanly even when OTEL_PROPAGATORS / ENDPOINT / RESOURCE_ATTRIBUTES are invalid.
	p, err = New(context.Background(), env(map[string]string{
		"OTEL_SDK_DISABLED":           "TRUE",
		"OTEL_PROPAGATORS":            "unsupported-b3",
		"OTEL_RESOURCE_ATTRIBUTES":    "broken",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "ftp://invalid",
	}))
	if err != nil || p.Enabled() {
		t.Fatalf("disabled kill-switch must ignore invalid config: err=%v enabled=%v", err, p.Enabled())
	}
	if len(p.Propagator().Fields()) == 0 {
		t.Fatal("disabled kill-switch must still provide default propagator")
	}

	// Kill-switch respects explicit WithPropagator.
	p2, err := New(context.Background(), env(map[string]string{
		"OTEL_SDK_DISABLED": "true",
		"OTEL_PROPAGATORS":  "invalid",
	}), WithPropagator(propagation.Baggage{}))
	if err != nil || p2.Enabled() || strings.Join(p2.Propagator().Fields(), ",") != "baggage" {
		t.Fatalf("disabled with custom propagator failed: err=%v enabled=%v fields=%v", err, p2.Enabled(), p2.Propagator().Fields())
	}
}

func TestInjectedExportersAndGlobals(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	reader := sdkmetric.NewManualReader()
	prevTP, prevMP, prevProp := otel.GetTracerProvider(), otel.GetMeterProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetMeterProvider(prevMP)
		otel.SetTextMapPropagator(prevProp)
	})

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
	if err := p.ForceFlush(context.Background()); err != nil {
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
	err            error
	mu             sync.Mutex
	shutdownCtxErr error
	shutdownCalled bool
	hasDeadline    bool
}

func (f *failingExporter) Shutdown(ctx context.Context) error {
	f.mu.Lock()
	f.shutdownCalled = true
	f.shutdownCtxErr = ctx.Err()
	_, f.hasDeadline = ctx.Deadline()
	f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	<-ctx.Done()
	return ctx.Err()
}

type failingMetricExporter struct {
	err      error
	flushErr error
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

func (f failingMetricExporter) ForceFlush(context.Context) error { return f.flushErr }

func (f failingMetricExporter) Shutdown(context.Context) error { return f.err }

func TestShutdownJoinsErrorsAndRespectsTimeout(t *testing.T) {
	traceErr := errors.New("trace shutdown boom")
	metricErr := errors.New("metric shutdown boom")
	flushErr := errors.New("metric flush boom")
	reader := sdkmetric.NewPeriodicReader(failingMetricExporter{err: metricErr, flushErr: flushErr})
	p, err := New(context.Background(), env(nil),
		WithSpanExporter(&failingExporter{err: traceErr}),
		WithMetricReader(reader),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ForceFlush(context.Background()); !errors.Is(err, flushErr) {
		t.Fatalf("expected ForceFlush to propagate metric flush error, got %v", err)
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

func TestConcurrentShutdownRace(t *testing.T) {
	traceErr := errors.New("concurrent trace boom")
	reader := sdkmetric.NewManualReader()
	p, err := New(context.Background(), env(nil),
		WithSpanExporter(&failingExporter{err: traceErr}),
		WithMetricReader(reader),
	)
	if err != nil {
		t.Fatal(err)
	}
	const goroutines = 32
	var wg sync.WaitGroup
	errs := make([]error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = p.Shutdown(context.Background())
		}(i)
	}
	wg.Wait()
	for i, got := range errs {
		if !errors.Is(got, traceErr) {
			t.Fatalf("goroutine %d expected joined error %v, got %v", i, traceErr, got)
		}
	}
}

func TestRollbackUsesDetachedContextWhenCallerCanceled(t *testing.T) {
	srv, _ := newCollector(t)
	spy := &failingExporter{err: errors.New("rollback-ok")}
	boom := errors.New("metric factory failed")
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	c := newConfig([]Option{
		env(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL}),
		WithSpanExporter(spy),
	})
	c.newMetricExporter = func(context.Context, httpSettings) (sdkmetric.Exporter, error) {
		return nil, boom
	}
	_, err := build(canceledCtx, c)
	if !errors.Is(err, boom) {
		t.Fatalf("expected metric factory error, got %v", err)
	}
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if !spy.shutdownCalled {
		t.Fatal("expected rollback Shutdown on trace provider")
	}
	if spy.shutdownCtxErr != nil {
		t.Fatalf("rollback Shutdown received canceled context: %v", spy.shutdownCtxErr)
	}
	if !spy.hasDeadline {
		t.Fatal("rollback Shutdown context must have a bounded timeout deadline")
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
		"empty endpoint host":   {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://:4318"},
		"endpoint fragment":     {"OTEL_EXPORTER_OTLP_ENDPOINT": "https://collector.example.com:4318#frag"},
		"endpoint nul control":  {"OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost:4318/\x00"},
		"grpc protocol":         with("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc"),
		"bad headers":           with("OTEL_EXPORTER_OTLP_HEADERS", "=x"),
		"bad header encoding":   with("OTEL_EXPORTER_OTLP_HEADERS", "k=%zz"),
		"bad header key coding": with("OTEL_EXPORTER_OTLP_HEADERS", "%zz=v"),
		"bad timeout":           with("OTEL_EXPORTER_OTLP_TIMEOUT", "-1"),
		"overflow timeout":      with("OTEL_EXPORTER_OTLP_TIMEOUT", strconv.FormatInt(maxDurationMillis+1, 10)),
		"bad compression":       with("OTEL_EXPORTER_OTLP_COMPRESSION", "zstd"),
		"bad sampler":           with("OTEL_TRACES_SAMPLER", "weird"),
		"bad sampler arg":       with("OTEL_TRACES_SAMPLER_ARG", "2"),
		"sampler arg NaN":       with("OTEL_TRACES_SAMPLER_ARG", "NaN"),
		"sampler arg +Inf":      with("OTEL_TRACES_SAMPLER_ARG", "+Inf"),
		"sampler arg -Inf":      with("OTEL_TRACES_SAMPLER_ARG", "-Inf"),
		"bad interval":          with("OTEL_METRIC_EXPORT_INTERVAL", "abc"),
		"overflow interval":     with("OTEL_METRIC_EXPORT_INTERVAL", "9223372036854775807"),
	}
	for _, k := range []string{"bad sampler arg", "sampler arg NaN", "sampler arg +Inf", "sampler arg -Inf"} {
		cases[k]["OTEL_TRACES_SAMPLER"] = "traceidratio"
	}
	for name, m := range cases {
		if _, err := New(context.Background(), env(m)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: expected ErrInvalidConfig, got %v", name, err)
		}
	}
	// Exact signal-specific env var names must be reported in ErrInvalidConfig.
	sigCases := []struct {
		envMap  map[string]string
		wantEnv string
	}{
		{map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "grpc"}, "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"},
		{map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL": "grpc"}, "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL"},
		{map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION": "zstd"}, "OTEL_EXPORTER_OTLP_METRICS_COMPRESSION"},
		{map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_TRACES_TIMEOUT": "-5"}, "OTEL_EXPORTER_OTLP_TRACES_TIMEOUT"},
		{map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": srv.URL, "OTEL_METRIC_EXPORT_INTERVAL": "0"}, "OTEL_METRIC_EXPORT_INTERVAL"},
	}
	for _, sc := range sigCases {
		_, err := New(context.Background(), env(sc.envMap))
		if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), sc.wantEnv) {
			t.Errorf("expected ErrInvalidConfig citing %s, got %v", sc.wantEnv, err)
		}
	}
	// Verify maxDurationMillis boundary itself succeeds cleanly.
	if d, err := parseMillis("TEST_MS", strconv.FormatInt(maxDurationMillis, 10)); err != nil || d <= 0 {
		t.Fatalf("expected maxDurationMillis to parse as positive duration, got d=%v err=%v", d, err)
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
	for _, bad := range []string{"NaN", "nan", "+Inf", "-Inf", "Inf"} {
		if _, err := samplerFromEnv("parentbased_traceidratio", bad); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for sampler arg %q, got %v", bad, err)
		}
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

func TestWithEndpointWhitespaceFallsBackToEnv(t *testing.T) {
	srv, cap := newCollector(t)
	p, err := New(context.Background(), env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL,
		"OTEL_SERVICE_NAME":           "fallback-svc",
	}), WithEndpoint("   \t "))
	if err != nil {
		t.Fatalf("New with blank WithEndpoint: %v", err)
	}
	if !p.TracesEnabled() || !p.MetricsEnabled() {
		t.Fatal("whitespace-only WithEndpoint must fall back to OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	emit(t, p)
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if body, _ := cap.get("/v1/traces"); !bytes.Contains(body, []byte("fallback-svc")) {
		t.Fatal("expected trace export via env fallback when WithEndpoint is whitespace-only")
	}
}

type blockingSpanExporter struct{}

func (*blockingSpanExporter) ExportSpans(ctx context.Context, _ []sdktrace.ReadOnlySpan) error {
	<-ctx.Done()
	return ctx.Err()
}

func (*blockingSpanExporter) Shutdown(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

type notifyingMetricExporter struct {
	flushed  chan struct{}
	shutDown chan struct{}
	onceF    sync.Once
	onceS    sync.Once
}

func (*notifyingMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

func (*notifyingMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(sdkmetric.InstrumentKindCounter)
}

func (*notifyingMetricExporter) Export(context.Context, *metricdata.ResourceMetrics) error {
	return nil
}

func (n *notifyingMetricExporter) ForceFlush(context.Context) error {
	n.onceF.Do(func() { close(n.flushed) })
	return nil
}

func (n *notifyingMetricExporter) Shutdown(context.Context) error {
	n.onceS.Do(func() { close(n.shutDown) })
	return nil
}

func TestForceFlushAndShutdownRunConcurrently(t *testing.T) {
	mExp := &notifyingMetricExporter{
		flushed:  make(chan struct{}),
		shutDown: make(chan struct{}),
	}
	reader := sdkmetric.NewPeriodicReader(mExp)
	p, err := New(context.Background(), env(nil),
		WithSpanExporter(&blockingSpanExporter{}),
		WithMetricReader(reader),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Emit a span so BatchSpanProcessor invokes ExportSpans during ForceFlush.
	emit(t, p)

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer flushCancel()
	flushDone := make(chan error, 1)
	go func() { flushDone <- p.ForceFlush(flushCtx) }()

	// Metrics must flush immediately in parallel without waiting for the hung trace exporter.
	select {
	case <-mExp.flushed:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("metric ForceFlush was starved by hung trace exporter")
	}
	if err := <-flushDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected trace DeadlineExceeded from ForceFlush, got %v", err)
	}

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer shutCancel()
	shutDone := make(chan error, 1)
	go func() { shutDone <- p.Shutdown(shutCtx) }()

	select {
	case <-mExp.shutDown:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("metric Shutdown was starved by hung trace exporter")
	}
	if err := <-shutDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected trace DeadlineExceeded from Shutdown, got %v", err)
	}
}

func TestCleartextHTTPGuardForNonLoopbackEndpoints(t *testing.T) {
	// Non-loopback explicit http:// URLs MUST be rejected without WithInsecure() / OTEL_EXPORTER_OTLP_*_INSECURE=true.
	rejectedCases := []struct {
		name    string
		envMap  map[string]string
		opts    []Option
		wantSub string
	}{
		{
			name:    "with_endpoint_remote_http",
			opts:    []Option{WithEndpoint("http://collector.example.com:4318")},
			wantSub: "WithEndpoint",
		},
		{
			name:    "env_base_remote_http",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector.example.com:4318"},
			wantSub: "OTEL_EXPORTER_OTLP_ENDPOINT",
		},
		{
			name:    "env_uppercase_scheme_private_ip",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "HTTP://10.0.0.5:4318"},
			wantSub: "OTEL_EXPORTER_OTLP_ENDPOINT",
		},
		{
			name:    "env_localhost_lookalike_domain",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost.evil.example:4318"},
			wantSub: "OTEL_EXPORTER_OTLP_ENDPOINT",
		},
		{
			name: "signal_traces_http_metrics_only_insecure",
			envMap: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT":  "http://collector.example.com:4318/v1/traces",
				"OTEL_EXPORTER_OTLP_METRICS_INSECURE": "true",
			},
			wantSub: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		},
		{
			name: "signal_metrics_http_without_insecure",
			envMap: map[string]string{
				"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "http://collector.example.com:4318/v1/metrics",
			},
			wantSub: "OTEL_EXPORTER_OTLP_METRICS_INSECURE=true",
		},
		{
			name:    "zoned_ipv6_loopback_http_rejected",
			opts:    []Option{WithEndpoint("http://[::1%25eth0]:4318")},
			wantSub: "WithEndpoint",
		},
	}
	for _, tc := range rejectedCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]Option{env(tc.envMap)}, tc.opts...)
			_, err := New(context.Background(), opts...)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error citing %q, got %q", tc.wantSub, err.Error())
			}
		})
	}

	// Non-loopback explicit http:// succeeds when opted in via WithInsecure() or OTEL_EXPORTER_OTLP[_SIGNAL]_INSECURE=true,
	// and loopback explicit http:// (localhost, 127.0.0.1, [::1], ::ffff:127.0.0.1) + https:// succeed without WithInsecure().
	allowedCases := []struct {
		name   string
		envMap map[string]string
		opts   []Option
	}{
		{
			name: "remote_http_with_insecure_option",
			opts: []Option{WithEndpoint("http://collector.example.com:4318"), WithInsecure()},
		},
		{
			name: "remote_http_with_env_insecure",
			envMap: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector.example.com:4318",
				"OTEL_EXPORTER_OTLP_INSECURE": "true",
			},
		},
		{
			name: "signal_traces_http_with_signal_insecure",
			envMap: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://collector.example.com:4318/v1/traces",
				"OTEL_EXPORTER_OTLP_TRACES_INSECURE": "true",
			},
		},
		{
			name: "loopback_localhost_http",
			opts: []Option{WithEndpoint("http://localhost:4318")},
		},
		{
			name: "loopback_ipv6_http",
			opts: []Option{WithEndpoint("http://[::1]:4318")},
		},
		{
			name: "loopback_ipv4_mapped_http",
			opts: []Option{WithEndpoint("http://[::ffff:127.0.0.1]:4318")},
		},
		{
			name: "remote_https_default",
			opts: []Option{WithEndpoint("https://collector.example.com:4318")},
		},
	}
	for _, tc := range allowedCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]Option{env(tc.envMap)}, tc.opts...)
			p, err := New(context.Background(), opts...)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			_ = p.Shutdown(context.Background())
		})
	}
}
