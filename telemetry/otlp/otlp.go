// SPDX-License-Identifier: MIT

package otlp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// ErrInvalidConfig is returned (wrapped) when an option or an OpenTelemetry
// environment variable holds a value this bootstrap cannot honour. Failing fast
// at process start is preferred over silently exporting nothing.
var ErrInvalidConfig = errors.New("otlp: invalid configuration")

const (
	envSDKDisabled     = "OTEL_SDK_DISABLED"
	envServiceName     = "OTEL_SERVICE_NAME"
	envResourceAttrs   = "OTEL_RESOURCE_ATTRIBUTES"
	envEndpoint        = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envHeaders         = "OTEL_EXPORTER_OTLP_HEADERS"
	envTimeout         = "OTEL_EXPORTER_OTLP_TIMEOUT"
	envCompression     = "OTEL_EXPORTER_OTLP_COMPRESSION"
	envProtocol        = "OTEL_EXPORTER_OTLP_PROTOCOL"
	envInsecure        = "OTEL_EXPORTER_OTLP_INSECURE"
	envTracesExporter  = "OTEL_TRACES_EXPORTER"
	envMetricsExporter = "OTEL_METRICS_EXPORTER"
	envSampler         = "OTEL_TRACES_SAMPLER"
	envSamplerArg      = "OTEL_TRACES_SAMPLER_ARG"
	envMetricInterval  = "OTEL_METRIC_EXPORT_INTERVAL"
	envPropagators     = "OTEL_PROPAGATORS"
)

type signal struct {
	name     string // "TRACES" or "METRICS"
	path     string // OTLP/HTTP URL path
	exporter string // OTEL_<SIGNAL>_EXPORTER variable
}

var (
	signalTraces  = signal{name: "TRACES", path: "/v1/traces", exporter: envTracesExporter}
	signalMetrics = signal{name: "METRICS", path: "/v1/metrics", exporter: envMetricsExporter}
)

// httpSettings is the resolved, signal-specific OTLP/HTTP exporter configuration.
type httpSettings struct {
	url     string
	headers map[string]string
	timeout time.Duration
	gzip    bool
}

type config struct {
	serviceName    string
	serviceVersion string
	environment    string
	attrs          []attribute.KeyValue

	endpoint    string
	headers     map[string]string
	timeout     time.Duration
	insecure    bool
	compression string

	sampler        sdktrace.Sampler
	metricInterval time.Duration

	lookup        func(string) string
	traceExporter sdktrace.SpanExporter
	metricReader  sdkmetric.Reader

	// Factories are unexported strategy seams so failure paths are testable.
	newTraceExporter  func(context.Context, httpSettings) (sdktrace.SpanExporter, error)
	newMetricExporter func(context.Context, httpSettings) (sdkmetric.Exporter, error)
}

// Option configures New and Init. Explicit options always win over environment variables.
type Option func(*config)

// WithServiceName sets the service.name resource attribute (overrides OTEL_SERVICE_NAME).
func WithServiceName(name string) Option { return func(c *config) { c.serviceName = name } }

// WithServiceVersion sets the service.version resource attribute.
func WithServiceVersion(version string) Option { return func(c *config) { c.serviceVersion = version } }

// WithEnvironment sets the deployment.environment.name resource attribute
// (the stable OpenTelemetry semantic convention; pass WithResourceAttributes for legacy keys).
func WithEnvironment(env string) Option { return func(c *config) { c.environment = env } }

// WithResourceAttributes appends extra resource attributes (they override OTEL_RESOURCE_ATTRIBUTES).
func WithResourceAttributes(attrs ...attribute.KeyValue) Option {
	return func(c *config) { c.attrs = append(c.attrs, attrs...) }
}

// WithEndpoint sets the OTLP/HTTP collector base URL for traces and metrics, with the
// semantics of OTEL_EXPORTER_OTLP_ENDPOINT (/v1/traces and /v1/metrics are appended).
// A bare host:port uses https, or http when WithInsecure is set.
func WithEndpoint(endpoint string) Option { return func(c *config) { c.endpoint = endpoint } }

// WithInsecure makes scheme-less endpoints use http instead of https.
func WithInsecure() Option { return func(c *config) { c.insecure = true } }

// WithHeaders sets OTLP request headers (for example an authorization token). They are merged over
// OTEL_EXPORTER_OTLP_HEADERS.
func WithHeaders(headers map[string]string) Option {
	return func(c *config) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		for k, v := range headers {
			c.headers[k] = v
		}
	}
}

// WithTimeout sets the per-export timeout (overrides OTEL_EXPORTER_OTLP_TIMEOUT). Non-positive values are ignored.
func WithTimeout(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithGzip enables gzip request compression (equivalent to OTEL_EXPORTER_OTLP_COMPRESSION=gzip).
func WithGzip() Option { return func(c *config) { c.compression = "gzip" } }

// WithSampler sets the trace sampler (overrides OTEL_TRACES_SAMPLER). Nil is ignored.
func WithSampler(s sdktrace.Sampler) Option {
	return func(c *config) {
		if s != nil {
			c.sampler = s
		}
	}
}

// WithMetricInterval sets the periodic metric export interval (overrides OTEL_METRIC_EXPORT_INTERVAL).
// Non-positive values are ignored.
func WithMetricInterval(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.metricInterval = d
		}
	}
}

// WithEnvLookup replaces os.Getenv as the configuration source, which makes bootstrap
// behaviour hermetic in tests and lets services feed config from a secret store.
func WithEnvLookup(lookup func(string) string) Option {
	return func(c *config) {
		if lookup != nil {
			c.lookup = lookup
		}
	}
}

// WithSpanExporter injects a ready span exporter (Adapter seam): tracing is enabled regardless of
// endpoint configuration and the built-in OTLP/HTTP trace exporter is not created.
func WithSpanExporter(exp sdktrace.SpanExporter) Option {
	return func(c *config) {
		if exp != nil {
			c.traceExporter = exp
		}
	}
}

// WithMetricReader injects a ready metric reader (Adapter seam): metrics are enabled regardless of
// endpoint configuration and the built-in OTLP/HTTP metric exporter is not created.
func WithMetricReader(r sdkmetric.Reader) Option {
	return func(c *config) {
		if r != nil {
			c.metricReader = r
		}
	}
}

func newConfig(opts []Option) *config {
	c := &config{lookup: os.Getenv}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *config) env(name string) string { return strings.TrimSpace(c.lookup(name)) }

func (c *config) sdkDisabled() bool { return strings.EqualFold(c.env(envSDKDisabled), "true") }

// signalEnv reads OTEL_EXPORTER_OTLP_<SIGNAL>_<suffix> falling back to OTEL_EXPORTER_OTLP_<suffix>.
func (c *config) signalEnv(s signal, suffix string) string {
	if v := c.env("OTEL_EXPORTER_OTLP_" + s.name + "_" + suffix); v != "" {
		return v
	}
	return c.env("OTEL_EXPORTER_OTLP_" + suffix)
}

func (c *config) isInsecure() bool {
	return c.insecure || strings.EqualFold(c.env(envInsecure), "true")
}

// exporterEnabled reports whether OTEL_<SIGNAL>_EXPORTER permits the OTLP exporter.
func (c *config) exporterEnabled(s signal) (bool, error) {
	switch strings.ToLower(c.env(s.exporter)) {
	case "", "otlp":
		return true, nil
	case "none":
		return false, nil
	default:
		return false, fmt.Errorf("%w: %s=%q (supported: otlp, none)", ErrInvalidConfig, s.exporter, c.env(s.exporter))
	}
}

// resolveEndpoint returns the full signal URL, or "" when no endpoint is configured.
func (c *config) resolveEndpoint(s signal) (string, error) {
	var raw string
	appendPath := true
	switch {
	case c.endpoint != "":
		raw = c.endpoint
	case c.env("OTEL_EXPORTER_OTLP_"+s.name+"_ENDPOINT") != "":
		raw = c.env("OTEL_EXPORTER_OTLP_" + s.name + "_ENDPOINT")
		appendPath = false
	default:
		raw = c.env(envEndpoint)
	}
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		scheme := "https://"
		if c.isInsecure() {
			scheme = "http://"
		}
		raw = scheme + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%w: OTLP endpoint %q must be an http(s) URL", ErrInvalidConfig, raw)
	}
	if appendPath {
		u.Path = strings.TrimRight(u.Path, "/") + s.path
	}
	return u.String(), nil
}

func (c *config) resolveHTTP(s signal, endpointURL string) (httpSettings, error) {
	var hs httpSettings
	var err error
	if proto := strings.ToLower(c.signalEnv(s, "PROTOCOL")); proto != "" && proto != "http/protobuf" {
		return hs, fmt.Errorf("%w: %s=%q (only http/protobuf is supported by this bootstrap)", ErrInvalidConfig, envProtocol, proto)
	}
	hs.url = endpointURL
	hs.headers = map[string]string{}
	if raw := c.signalEnv(s, "HEADERS"); raw != "" {
		parsed, perr := parseKeyValues(envHeaders, raw)
		if perr != nil {
			return hs, perr
		}
		hs.headers = parsed
	}
	for k, v := range c.headers {
		hs.headers[k] = v
	}
	hs.timeout = c.timeout
	if hs.timeout == 0 {
		if raw := c.signalEnv(s, "TIMEOUT"); raw != "" {
			if hs.timeout, err = parseMillis(envTimeout, raw); err != nil {
				return hs, err
			}
		}
	}
	comp := c.compression
	if comp == "" {
		comp = strings.ToLower(c.signalEnv(s, "COMPRESSION"))
	}
	switch comp {
	case "", "none":
	case "gzip":
		hs.gzip = true
	default:
		return hs, fmt.Errorf("%w: %s=%q (supported: gzip, none)", ErrInvalidConfig, envCompression, comp)
	}
	return hs, nil
}

func (c *config) resolveSampler() (sdktrace.Sampler, error) {
	if c.sampler != nil {
		return c.sampler, nil
	}
	return samplerFromEnv(c.env(envSampler), c.env(envSamplerArg))
}

func (c *config) resolveMetricInterval() (time.Duration, error) {
	if c.metricInterval > 0 {
		return c.metricInterval, nil
	}
	if raw := c.env(envMetricInterval); raw != "" {
		return parseMillis(envMetricInterval, raw)
	}
	return 0, nil
}

func parseMillis(name, raw string) (time.Duration, error) {
	ms, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || ms <= 0 {
		return 0, fmt.Errorf("%w: %s=%q (positive integer milliseconds required)", ErrInvalidConfig, name, raw)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// parseKeyValues parses "k1=v1,k2=v2" (percent-decoded, W3C baggage style).
func parseKeyValues(name, raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("%w: %s has malformed pair %q", ErrInvalidConfig, name, pair)
		}
		dk, kerr := url.PathUnescape(k)
		dv, verr := url.PathUnescape(strings.TrimSpace(v))
		if kerr != nil || verr != nil {
			return nil, fmt.Errorf("%w: %s has invalid percent-encoding in %q", ErrInvalidConfig, name, pair)
		}
		out[dk] = dv
	}
	return out, nil
}

func samplerFromEnv(name, arg string) (sdktrace.Sampler, error) {
	switch strings.ToLower(name) {
	case "", "parentbased_always_on":
		return sdktrace.ParentBased(sdktrace.AlwaysSample()), nil
	case "always_on":
		return sdktrace.AlwaysSample(), nil
	case "always_off":
		return sdktrace.NeverSample(), nil
	case "parentbased_always_off":
		return sdktrace.ParentBased(sdktrace.NeverSample()), nil
	case "traceidratio", "parentbased_traceidratio":
		ratio := 1.0
		if arg != "" {
			r, err := strconv.ParseFloat(arg, 64)
			if err != nil || r < 0 || r > 1 {
				return nil, fmt.Errorf("%w: %s=%q (ratio in [0,1] required)", ErrInvalidConfig, envSamplerArg, arg)
			}
			ratio = r
		}
		if strings.EqualFold(name, "traceidratio") {
			return sdktrace.TraceIDRatioBased(ratio), nil
		}
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio)), nil
	default:
		return nil, fmt.Errorf("%w: %s=%q", ErrInvalidConfig, envSampler, name)
	}
}
