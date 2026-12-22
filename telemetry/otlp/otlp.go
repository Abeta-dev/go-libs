// SPDX-License-Identifier: MIT

package otlp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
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
	envTracesExporter  = "OTEL_TRACES_EXPORTER"
	envMetricsExporter = "OTEL_METRICS_EXPORTER"
	envLogsExporter    = "OTEL_LOGS_EXPORTER"
	envSampler         = "OTEL_TRACES_SAMPLER"
	envSamplerArg      = "OTEL_TRACES_SAMPLER_ARG"
	envMetricInterval  = "OTEL_METRIC_EXPORT_INTERVAL"
	envPropagators     = "OTEL_PROPAGATORS"

	defaultExportTimeout    = 10 * time.Second
	rollbackShutdownTimeout = 5 * time.Second
	maxDurationMillis       = math.MaxInt64 / int64(time.Millisecond)
)

type signal struct {
	name     string // "TRACES", "METRICS", or "LOGS"
	path     string // OTLP/HTTP URL path
	exporter string // OTEL_<SIGNAL>_EXPORTER variable
}

var (
	signalTraces  = signal{name: "TRACES", path: "/v1/traces", exporter: envTracesExporter}
	signalMetrics = signal{name: "METRICS", path: "/v1/metrics", exporter: envMetricsExporter}
	signalLogs    = signal{name: "LOGS", path: "/v1/logs", exporter: envLogsExporter}
)

// httpSettings is the resolved, signal-specific OTLP/HTTP exporter configuration.
type httpSettings struct {
	url        string
	headers    map[string]string
	timeout    time.Duration
	gzip       bool
	tlsConfig  *tls.Config
	httpClient *http.Client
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
	tlsConfig   *tls.Config
	httpClient  *http.Client

	sampler        sdktrace.Sampler
	metricInterval time.Duration
	propagator     propagation.TextMapPropagator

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
// A bare host:port uses https, or http when WithInsecure is set. Explicit http://
// endpoints targeting non-loopback hosts require WithInsecure or
// OTEL_EXPORTER_OTLP[_<SIGNAL>]_INSECURE=true to prevent accidental cleartext export.
func WithEndpoint(endpoint string) Option { return func(c *config) { c.endpoint = endpoint } }

// WithInsecure opts into cleartext http:// export for scheme-less endpoints and
// non-loopback explicit http:// URLs.
func WithInsecure() Option { return func(c *config) { c.insecure = true } }

// WithHeaders sets OTLP request headers (for example an authorization token). Header names are
// canonicalized via http.CanonicalHeaderKey and deterministically override OTEL_EXPORTER_OTLP_HEADERS.
func WithHeaders(headers map[string]string) Option {
	return func(c *config) { c.addHeaders(headers) }
}

func (c *config) addHeaders(headers map[string]string) {
	if len(headers) == 0 {
		return
	}
	if c.headers == nil {
		c.headers = make(map[string]string, len(headers))
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		c.headers[http.CanonicalHeaderKey(strings.TrimSpace(k))] = headers[k]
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

// WithCompression enables (true -> gzip) or disables (false -> none) OTLP/HTTP request compression,
// overriding OTEL_EXPORTER_OTLP_[TRACES_|METRICS_]COMPRESSION.
func WithCompression(enabled bool) Option {
	return func(c *config) {
		if enabled {
			c.compression = "gzip"
		} else {
			c.compression = "none"
		}
	}
}

// WithGzip enables gzip request compression (sugar for WithCompression(true)).
func WithGzip() Option { return WithCompression(true) }

// WithTLSConfig sets a custom TLS configuration for OTLP/HTTP exporters (cloned defensively).
// Nil is ignored. When combined with WithHTTPClient, WithHTTPClient takes precedence per OTel semantics.
func WithTLSConfig(tlsCfg *tls.Config) Option {
	return func(c *config) {
		if tlsCfg != nil {
			c.tlsConfig = tlsCfg.Clone()
		}
	}
}

// WithHTTPClient injects a custom *http.Client for OTLP/HTTP exporters. Nil is ignored.
// Per OpenTelemetry OTLP/HTTP exporter semantics, WithHTTPClient takes precedence over
// WithTimeout and WithTLSConfig.
func WithHTTPClient(client *http.Client) Option {
	return func(c *config) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithPropagator sets the text-map propagator (overrides OTEL_PROPAGATORS). Nil is ignored.
func WithPropagator(prop propagation.TextMapPropagator) Option {
	return func(c *config) {
		if prop != nil {
			c.propagator = prop
		}
	}
}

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

// signalEnv reads OTEL_EXPORTER_OTLP_<SIGNAL>_<suffix> falling back to OTEL_EXPORTER_OTLP_<suffix>,
// returning both the trimmed value and the exact environment variable name that supplied it.
func (c *config) signalEnv(s signal, suffix string) (val, envName string) {
	sigName := "OTEL_EXPORTER_OTLP_" + s.name + "_" + suffix
	if v := c.env(sigName); v != "" {
		return v, sigName
	}
	baseName := "OTEL_EXPORTER_OTLP_" + suffix
	return c.env(baseName), baseName
}

func (c *config) isInsecure(s signal) bool {
	if c.insecure {
		return true
	}
	val, _ := c.signalEnv(s, "INSECURE")
	return strings.EqualFold(val, "true")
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
	return c.resolveEndpointWithSource(s, "WithEndpoint")
}

func (c *config) resolveEndpointWithSource(s signal, optSource string) (string, error) {
	var raw, source string
	appendPath := true
	sigEnvName := "OTEL_EXPORTER_OTLP_" + s.name + "_ENDPOINT"
	switch {
	case strings.TrimSpace(c.endpoint) != "":
		raw = strings.TrimSpace(c.endpoint)
		source = optSource
	case c.env(sigEnvName) != "":
		raw = c.env(sigEnvName)
		source = sigEnvName
		appendPath = false
	default:
		raw = c.env(envEndpoint)
		source = envEndpoint
	}
	if raw == "" {
		return "", nil
	}
	if hasControlChars(raw) {
		return "", fmt.Errorf("%w: %s contains control characters", ErrInvalidConfig, source)
	}
	if !strings.Contains(raw, "://") {
		scheme := "https://"
		if c.isInsecure(s) {
			scheme = "http://"
		}
		raw = scheme + raw
	}
	u, err := validateEndpointURL(source, raw)
	if err != nil {
		return "", err
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) && !c.isInsecure(s) {
		sigInsecure := "OTEL_EXPORTER_OTLP_" + s.name + "_INSECURE=true"
		optInsecure := "WithInsecure()"
		if optSource == "WithLogEndpoint" {
			optInsecure = "WithLogInsecure()"
		}
		return "", fmt.Errorf("%w: %s uses cleartext http:// for non-loopback host; use https:// or opt in with %s, %s, or OTEL_EXPORTER_OTLP_INSECURE=true", ErrInvalidConfig, source, optInsecure, sigInsecure)
	}
	if appendPath {
		u.Path = appendSignalPath(u.Path, s.path)
	}
	return u.String(), nil
}

func appendSignalPath(basePath, signalPath string) string {
	trimmed := strings.TrimRight(basePath, "/")
	if strings.HasSuffix(trimmed, signalPath) {
		return trimmed
	}
	return trimmed + signalPath
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

func validateEndpointURL(source, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s must be a valid http(s) URL", ErrInvalidConfig, source)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: %s must not contain userinfo credentials", ErrInvalidConfig, source)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: %s scheme %q must be http or https", ErrInvalidConfig, source, u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("%w: %s must specify a non-empty hostname", ErrInvalidConfig, source)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: %s must not contain a URL fragment", ErrInvalidConfig, source)
	}
	return u, nil
}

func (c *config) resolveHTTP(s signal, endpointURL string) (httpSettings, error) {
	return c.resolveHTTPWithOptions(s, endpointURL, "WithHeaders", "http/protobuf")
}

func (c *config) resolveHTTPWithOptions(s signal, endpointURL, optHeaderSource, allowedProto string) (httpSettings, error) {
	var hs httpSettings
	if err := c.validateProtocol(s, allowedProto); err != nil {
		return hs, err
	}
	headers, err := c.resolveHeadersWithSource(s, optHeaderSource)
	if err != nil {
		return hs, err
	}
	hs.url = endpointURL
	hs.headers = headers
	hs.tlsConfig = c.tlsConfig
	hs.httpClient = c.httpClient
	hs.timeout = c.timeout
	if hs.timeout == 0 {
		if raw, timeoutEnv := c.signalEnv(s, "TIMEOUT"); raw != "" {
			if hs.timeout, err = parseMillis(timeoutEnv, raw); err != nil {
				return hs, err
			}
		} else {
			hs.timeout = defaultExportTimeout
		}
	}
	comp := c.compression
	compSource := "WithCompression"
	if comp == "" {
		var compRaw string
		compRaw, compSource = c.signalEnv(s, "COMPRESSION")
		comp = strings.ToLower(compRaw)
	}
	switch comp {
	case "", "none":
	case "gzip":
		hs.gzip = true
	default:
		return hs, fmt.Errorf("%w: %s=%q (supported: gzip, none)", ErrInvalidConfig, compSource, comp)
	}
	return hs, nil
}

func (c *config) validateProtocol(s signal, allowedProto string) error {
	protoRaw, protoEnv := c.signalEnv(s, "PROTOCOL")
	if protoRaw == "" || strings.EqualFold(protoRaw, allowedProto) {
		return nil
	}
	if allowedProto == "http/json" && protoEnv == "OTEL_EXPORTER_OTLP_PROTOCOL" && strings.EqualFold(protoRaw, "http/protobuf") {
		return nil
	}
	return fmt.Errorf("%w: %s=%q (only %s is supported by this bootstrap)", ErrInvalidConfig, protoEnv, protoRaw, allowedProto)
}

type kvPair struct {
	key   string
	value string
}

func (c *config) resolveHeadersWithSource(s signal, optSource string) (map[string]string, error) {
	merged := map[string]string{}
	if raw, headersEnv := c.signalEnv(s, "HEADERS"); raw != "" {
		parsed, err := parseKeyValues(headersEnv, raw)
		if err != nil {
			return nil, err
		}
		if err := mergeHeaderPairs(merged, headersEnv, parsed); err != nil {
			return nil, err
		}
	}
	if err := mergeHeaderMap(merged, optSource, c.headers); err != nil {
		return nil, err
	}
	return merged, nil
}

func mergeHeaderPairs(dst map[string]string, source string, pairs []kvPair) error {
	for _, pair := range pairs {
		if err := setValidatedHeader(dst, source, pair.key, pair.value); err != nil {
			return err
		}
	}
	return nil
}

func mergeHeaderMap(dst map[string]string, source string, src map[string]string) error {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if err := setValidatedHeader(dst, source, k, src[k]); err != nil {
			return err
		}
	}
	return nil
}

func setValidatedHeader(dst map[string]string, source, key, val string) error {
	canon := http.CanonicalHeaderKey(strings.TrimSpace(key))
	if !isValidHeaderName(canon) {
		return fmt.Errorf("%w: %s contains invalid HTTP header name", ErrInvalidConfig, source)
	}
	if !isValidHeaderValue(val) {
		return fmt.Errorf("%w: %s header %q contains invalid control characters", ErrInvalidConfig, source, canon)
	}
	dst[canon] = val
	return nil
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

func (c *config) resolvePropagator() (propagation.TextMapPropagator, error) {
	if c.propagator != nil {
		return c.propagator, nil
	}
	return propagatorFromEnv(c.env(envPropagators))
}

func parseMillis(name, raw string) (time.Duration, error) {
	ms, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || ms <= 0 || ms > maxDurationMillis {
		return 0, fmt.Errorf("%w: %s=%q (positive integer milliseconds <= %d required)", ErrInvalidConfig, name, raw, maxDurationMillis)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// parseKeyValues parses "k1=v1,k2=v2" (percent-decoded, W3C baggage style) preserving entry order
// and without ever interpolating raw values into error strings.
func parseKeyValues(name, raw string) ([]kvPair, error) {
	var out []kvPair
	for idx, entry := range strings.Split(raw, ",") {
		pair := strings.TrimSpace(entry)
		if pair == "" {
			continue
		}
		entryNum := idx + 1
		k, v, ok := strings.Cut(pair, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("%w: %s entry %d is malformed (expected key=value)", ErrInvalidConfig, name, entryNum)
		}
		dk, kerr := url.PathUnescape(k)
		if kerr != nil {
			return nil, fmt.Errorf("%w: %s entry %d has invalid percent-encoding in key", ErrInvalidConfig, name, entryNum)
		}
		dv, verr := url.PathUnescape(strings.TrimSpace(v))
		if verr != nil {
			return nil, fmt.Errorf("%w: %s entry %d (key %q) has invalid percent-encoding in value", ErrInvalidConfig, name, entryNum, dk)
		}
		out = append(out, kvPair{key: dk, value: dv})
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
			if err != nil || math.IsNaN(r) || math.IsInf(r, 0) || r < 0 || r > 1 {
				return nil, fmt.Errorf("%w: %s=%q (finite ratio in [0,1] required)", ErrInvalidConfig, envSamplerArg, arg)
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

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// isValidHeaderName reports whether name is a non-empty RFC 7230 HTTP field-name token.
func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isTokenByte(name[i]) {
			return false
		}
	}
	return true
}

func isTokenByte(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

// isValidHeaderValue rejects C0 control characters (including CR, LF, NUL) except HTAB, and DEL.
func isValidHeaderValue(v string) bool {
	for i := 0; i < len(v); i++ {
		if (v[i] < 0x20 && v[i] != '\t') || v[i] == 0x7f {
			return false
		}
	}
	return true
}
