// SPDX-License-Identifier: MIT

package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

const (
	// DefaultLogBatchSize is the default maximum number of log records sent in one OTLP/HTTP batch.
	DefaultLogBatchSize = 100
	// DefaultLogFlushInterval is the default maximum interval between periodic log flushes.
	DefaultLogFlushInterval = 2 * time.Second
	// DefaultLogQueueSize is the default bounded capacity of the asynchronous log queue.
	DefaultLogQueueSize = 2048

	maxLogErrorBodyDrain = 4096
)

// LogRecord represents a single structured log event exported via OTLP/HTTP JSON (/v1/logs).
type LogRecord struct {
	Timestamp      time.Time
	SeverityNumber int
	SeverityText   string
	Body           string
	TraceID        string
	SpanID         string
	Attributes     map[string]any
}

type logConfig struct {
	base          config
	batchSize     int
	flushInterval time.Duration
	queueSize     int
	onError       func(error)
	nowFn         func() time.Time
	tickerFn      func(time.Duration) (<-chan time.Time, func())
}

// LogOption configures a LogExporter created by NewLogExporter.
// Explicit options always take precedence over OpenTelemetry environment variables.
type LogOption func(*logConfig)

// WithLogEndpoint sets the OTLP/HTTP collector endpoint for logs. A base URL has /v1/logs
// appended unless the path already ends with /v1/logs. Explicit non-loopback http:// URLs
// require WithLogInsecure or OTEL_EXPORTER_OTLP[_LOGS]_INSECURE=true.
func WithLogEndpoint(endpoint string) LogOption {
	return func(c *logConfig) { c.base.endpoint = endpoint }
}

// WithLogInsecure opts into cleartext http:// export for scheme-less endpoints and
// non-loopback explicit http:// URLs.
func WithLogInsecure() LogOption {
	return func(c *logConfig) { c.base.insecure = true }
}

// WithLogHeaders sets OTLP request headers for log exports (canonicalized via
// http.CanonicalHeaderKey and deterministically overriding OTEL_EXPORTER_OTLP[_LOGS]_HEADERS).
func WithLogHeaders(headers map[string]string) LogOption {
	return func(c *logConfig) { c.base.addHeaders(headers) }
}

// WithLogCompression enables (true -> gzip) or disables (false -> none) gzip compression
// on OTLP/HTTP log requests, overriding OTEL_EXPORTER_OTLP[_LOGS]_COMPRESSION.
func WithLogCompression(enabled bool) LogOption {
	return func(c *logConfig) {
		if enabled {
			c.base.compression = "gzip"
		} else {
			c.base.compression = "none"
		}
	}
}

// WithLogGzip enables gzip compression on OTLP/HTTP log requests (sugar for WithLogCompression(true)).
func WithLogGzip() LogOption { return WithLogCompression(true) }

// WithLogTimeout sets the per-request HTTP export timeout (overrides OTEL_EXPORTER_OTLP[_LOGS]_TIMEOUT).
// Non-positive values are ignored.
func WithLogTimeout(d time.Duration) LogOption {
	return func(c *logConfig) {
		if d > 0 {
			c.base.timeout = d
		}
	}
}

// WithLogTLSConfig sets a custom TLS configuration for OTLP/HTTP log requests (defensively cloned).
// Nil is ignored. When combined with WithLogHTTPClient, WithLogHTTPClient takes precedence.
func WithLogTLSConfig(tlsCfg *tls.Config) LogOption {
	return func(c *logConfig) {
		if tlsCfg != nil {
			c.base.tlsConfig = tlsCfg.Clone()
		}
	}
}

// WithLogBatchSize sets the maximum number of log records flushed per OTLP/HTTP POST batch.
// Non-positive values are ignored (default DefaultLogBatchSize).
func WithLogBatchSize(n int) LogOption {
	return func(c *logConfig) {
		if n > 0 {
			c.batchSize = n
		}
	}
}

// WithLogFlushInterval sets the periodic flush interval for buffered log records.
// Non-positive values are ignored (default DefaultLogFlushInterval).
func WithLogFlushInterval(d time.Duration) LogOption {
	return func(c *logConfig) {
		if d > 0 {
			c.flushInterval = d
		}
	}
}

// WithLogQueueSize sets the bounded in-memory log queue capacity. When full, incoming records
// are dropped without blocking caller goroutines and increment Dropped().
// Non-positive values are ignored (default DefaultLogQueueSize).
func WithLogQueueSize(n int) LogOption {
	return func(c *logConfig) {
		if n > 0 {
			c.queueSize = n
		}
	}
}

// WithLogHTTPClient injects a custom *http.Client for OTLP/HTTP log delivery. Nil is ignored.
// Takes precedence over WithLogTimeout and WithLogTLSConfig.
func WithLogHTTPClient(client *http.Client) LogOption {
	return func(c *logConfig) {
		if client != nil {
			c.base.httpClient = client
		}
	}
}

// WithLogResourceAttributes appends resource attributes to exported resourceLogs
// (overriding OTEL_RESOURCE_ATTRIBUTES).
func WithLogResourceAttributes(attrs ...attribute.KeyValue) LogOption {
	return func(c *logConfig) { c.base.attrs = append(c.base.attrs, attrs...) }
}

// WithLogServiceName sets the service.name resource attribute (overrides OTEL_SERVICE_NAME).
func WithLogServiceName(name string) LogOption {
	return func(c *logConfig) { c.base.serviceName = name }
}

// WithLogServiceVersion sets the service.version resource attribute.
func WithLogServiceVersion(version string) LogOption {
	return func(c *logConfig) { c.base.serviceVersion = version }
}

// WithLogEnvironment sets the deployment.environment.name resource attribute.
func WithLogEnvironment(env string) LogOption {
	return func(c *logConfig) { c.base.environment = env }
}

// WithLogOnError registers a callback invoked on background flush errors.
// Panics inside fn are recovered so the background exporter loop never crashes.
func WithLogOnError(fn func(error)) LogOption {
	return func(c *logConfig) { c.onError = fn }
}

// WithLogEnvLookup replaces os.Getenv for hermetic configuration resolution in tests
// or secret-store backed environments. Nil is ignored.
func WithLogEnvLookup(lookup func(string) string) LogOption {
	return func(c *logConfig) {
		if lookup != nil {
			c.base.lookup = lookup
		}
	}
}

type logFlushRequest struct {
	ctx  context.Context
	done chan error
}

// LogExporter asynchronously batches LogRecord entries and exports them over OTLP/HTTP JSON
// to /v1/logs. When no endpoint is configured (or OTEL_SDK_DISABLED=true / OTEL_LOGS_EXPORTER=none),
// NewLogExporter returns a zero-goroutine no-op exporter whose methods are safe to call.
type LogExporter struct {
	enabled       bool
	endpoint      string
	headers       map[string]string
	gzip          bool
	timeout       time.Duration
	batchSize     int
	flushInterval time.Duration
	client        *http.Client
	resourceAttrs []otlpKeyValue
	onError       func(error)
	nowFn         func() time.Time
	tickerFn      func(time.Duration) (<-chan time.Time, func())
	marshalFn     func(any) ([]byte, error)
	compressFn    func(io.Writer, []byte) error

	mu     sync.Mutex
	buf    []otlpLogRecord
	head   int
	count  int
	closed bool

	dropped atomic.Uint64

	notifyCh   chan struct{}
	flushCh    chan logFlushRequest
	shutdownCh chan logFlushRequest
	doneCh     chan struct{}

	bgCtx    context.Context
	bgCancel context.CancelFunc

	shutdownOnce sync.Once
	shutdownErr  error
}

// NewLogExporter validates configuration and creates a batching OTLP/HTTP JSON /v1/logs exporter.
// Invalid endpoints, cleartext non-loopback http:// URLs without opt-in, malformed headers,
// or unsupported OTEL_* log settings fail fast with a wrapped ErrInvalidConfig.
func NewLogExporter(opts ...LogOption) (*LogExporter, error) {
	cfg := newLogConfig(opts)
	if cfg.base.sdkDisabled() {
		return &LogExporter{}, nil
	}
	allowed, err := cfg.base.exporterEnabled(signalLogs)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return &LogExporter{}, nil
	}
	endpointURL, err := cfg.base.resolveEndpointWithSource(signalLogs, "WithLogEndpoint")
	if err != nil {
		return nil, err
	}
	if endpointURL == "" {
		return &LogExporter{}, nil
	}
	hs, err := cfg.base.resolveHTTPWithOptions(signalLogs, endpointURL, "WithLogHeaders", "http/json")
	if err != nil {
		return nil, err
	}
	res, err := cfg.base.resource(context.Background())
	if err != nil {
		return nil, err
	}
	return startLogExporter(cfg, hs, resourceToOTLPAttributes(res)), nil
}

func newLogConfig(opts []LogOption) *logConfig {
	c := &logConfig{
		base:          config{lookup: os.Getenv},
		batchSize:     DefaultLogBatchSize,
		flushInterval: DefaultLogFlushInterval,
		queueSize:     DefaultLogQueueSize,
		nowFn:         time.Now,
		tickerFn:      defaultLogTicker,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.batchSize > c.queueSize {
		c.batchSize = c.queueSize
	}
	return c
}

func startLogExporter(cfg *logConfig, hs httpSettings, resAttrs []otlpKeyValue) *LogExporter {
	bgCtx, bgCancel := context.WithCancel(context.Background())
	e := &LogExporter{
		enabled:       true,
		endpoint:      hs.url,
		headers:       hs.headers,
		gzip:          hs.gzip,
		timeout:       hs.timeout,
		batchSize:     cfg.batchSize,
		flushInterval: cfg.flushInterval,
		client:        buildLogHTTPClient(hs),
		resourceAttrs: resAttrs,
		onError:       cfg.onError,
		nowFn:         cfg.nowFn,
		tickerFn:      cfg.tickerFn,
		marshalFn:     json.Marshal,
		compressFn:    compressGzip,
		buf:           make([]otlpLogRecord, cfg.queueSize),
		notifyCh:      make(chan struct{}, 1),
		flushCh:       make(chan logFlushRequest),
		shutdownCh:    make(chan logFlushRequest, 1),
		doneCh:        make(chan struct{}),
		bgCtx:         bgCtx,
		bgCancel:      bgCancel,
	}
	go e.run()
	return e
}

func buildLogHTTPClient(hs httpSettings) *http.Client {
	if hs.httpClient != nil {
		return hs.httpClient
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if hs.tlsConfig != nil {
		tr.TLSClientConfig = hs.tlsConfig.Clone()
	}
	return &http.Client{
		Timeout:   hs.timeout,
		Transport: tr,
	}
}

func defaultLogTicker(d time.Duration) (ch <-chan time.Time, stop func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// Enabled reports whether the exporter has an active OTLP/HTTP logs pipeline.
func (e *LogExporter) Enabled() bool { return e != nil && e.enabled }

// Dropped returns the cumulative count of log records dropped because the queue was full
// or Shutdown had already been initiated. Safe to call on a nil receiver.
func (e *LogExporter) Dropped() uint64 {
	if e == nil {
		return 0
	}
	return e.dropped.Load()
}

// Emit enqueues rec for asynchronous batched export without blocking the caller.
// Returns false without incrementing Dropped when e is nil or disabled; returns false
// and increments Dropped when the bounded queue is full or the exporter is shut down.
func (e *LogExporter) Emit(rec LogRecord) bool {
	if e == nil || !e.enabled {
		return false
	}
	encoded := toOTLPLogRecord(rec, e.nowFn().UTC())
	e.mu.Lock()
	if e.closed || e.count >= len(e.buf) {
		e.mu.Unlock()
		e.dropped.Add(1)
		return false
	}
	tail := (e.head + e.count) % len(e.buf)
	e.buf[tail] = encoded
	e.count++
	shouldWake := e.count >= e.batchSize
	e.mu.Unlock()
	if shouldWake {
		e.signalNotify()
	}
	return true
}

func (e *LogExporter) signalNotify() {
	select {
	case e.notifyCh <- struct{}{}:
	default:
	}
}

// Flush synchronously exports all log records currently queued at the time Flush runs,
// bounded by ctx. Safe to call on a nil, disabled, or already shut-down exporter.
func (e *LogExporter) Flush(ctx context.Context) error {
	if e == nil || !e.enabled {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	req := logFlushRequest{ctx: ctx, done: make(chan error, 1)}
	select {
	case e.flushCh <- req:
	case <-e.doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Shutdown stops accepting new log records, drains all buffered records bounded by ctx,
// and stops the background worker goroutine. Safe to call on a nil or disabled exporter,
// concurrently, and multiple times (every call returns the result of the first).
func (e *LogExporter) Shutdown(ctx context.Context) error {
	if e == nil || !e.enabled {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.shutdownOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		e.mu.Unlock()
		req := logFlushRequest{ctx: ctx, done: make(chan error, 1)}
		e.shutdownCh <- req
		select {
		case err := <-req.done:
			e.shutdownErr = err
		case <-ctx.Done():
			e.bgCancel()
			e.shutdownErr = ctx.Err()
		}
		<-e.doneCh
		e.bgCancel()
	})
	return e.shutdownErr
}

func (e *LogExporter) run() {
	defer close(e.doneCh)
	tickCh, stopTick := e.tickerFn(e.flushInterval)
	defer stopTick()
	for {
		select {
		case req := <-e.shutdownCh:
			req.done <- e.drain(req.ctx, e.queuedCount())
			return
		case req := <-e.flushCh:
			req.done <- e.drain(req.ctx, e.queuedCount())
		case <-e.notifyCh:
			e.flushBackground(e.batchSize)
			if e.queuedCount() >= e.batchSize && e.bgCtx.Err() == nil {
				e.signalNotify()
			}
		case <-tickCh:
			e.flushBackground(e.queuedCount())
		}
	}
}

func (e *LogExporter) flushBackground(limit int) {
	if limit <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(e.bgCtx, e.timeout)
	defer cancel()
	if err := e.drain(ctx, limit); err != nil {
		e.reportError(err)
	}
}

func (e *LogExporter) drain(ctx context.Context, limit int) error {
	var errs []error
	for remaining := limit; remaining > 0; {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		batch := e.popBatch(min(remaining, e.batchSize))
		if len(batch) == 0 {
			break
		}
		remaining -= len(batch)
		if err := e.sendBatch(ctx, batch); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (e *LogExporter) queuedCount() int {
	e.mu.Lock()
	n := e.count
	e.mu.Unlock()
	return n
}

func (e *LogExporter) popBatch(maxItems int) []otlpLogRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.count == 0 {
		return nil
	}
	n := min(e.count, maxItems)
	batch := make([]otlpLogRecord, n)
	for i := range n {
		idx := (e.head + i) % len(e.buf)
		batch[i] = e.buf[idx]
		e.buf[idx] = otlpLogRecord{}
	}
	e.head = (e.head + n) % len(e.buf)
	e.count -= n
	return batch
}

func (e *LogExporter) sendBatch(ctx context.Context, batch []otlpLogRecord) error {
	payload := otlpExportLogsRequest{
		ResourceLogs: []otlpResourceLogs{{
			Resource: otlpResource{Attributes: e.resourceAttrs},
			ScopeLogs: []otlpScopeLogs{{
				Scope:      otlpScope{Name: logScopeName},
				LogRecords: batch,
			}},
		}},
	}
	raw, err := e.marshalFn(payload)
	if err != nil {
		return fmt.Errorf("otlp: marshal logs payload: %w", err)
	}
	body := raw
	if e.gzip {
		var buf bytes.Buffer
		if err := e.compressFn(&buf, raw); err != nil {
			return fmt.Errorf("otlp: compress logs payload: %w", err)
		}
		body = buf.Bytes()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("otlp: build logs request: %w", err)
	}
	for k, v := range e.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	if e.gzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("otlp: post logs: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxLogErrorBodyDrain))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("otlp: logs endpoint returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (e *LogExporter) reportError(err error) {
	if e.onError == nil {
		return
	}
	defer func() { _ = recover() }()
	e.onError(err)
}

func compressGzip(dst io.Writer, raw []byte) error {
	zw := gzip.NewWriter(dst)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}
