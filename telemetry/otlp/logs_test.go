// SPDX-License-Identifier: MIT

package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func logEnv(m map[string]string) LogOption {
	return WithLogEnvLookup(func(k string) string { return m[k] })
}

type capturedLogBatch struct {
	path    string
	headers http.Header
	payload otlpExportLogsRequest
}

type logCollector struct {
	mu      sync.Mutex
	batches []capturedLogBatch
	notify  chan struct{}
}

func newLogCollector(t *testing.T, handler func(w http.ResponseWriter, r *http.Request) bool) (*httptest.Server, *logCollector) {
	t.Helper()
	lc := &logCollector{notify: make(chan struct{}, 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler != nil && handler(w, r) {
			return
		}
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
		raw, err := io.ReadAll(rd)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req otlpExportLogsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lc.mu.Lock()
		lc.batches = append(lc.batches, capturedLogBatch{
			path:    r.URL.Path,
			headers: r.Header.Clone(),
			payload: req,
		})
		lc.mu.Unlock()
		select {
		case lc.notify <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, lc
}

func (c *logCollector) allBatches() []capturedLogBatch {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]capturedLogBatch, len(c.batches))
	copy(out, c.batches)
	return out
}

func (c *logCollector) totalRecords() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, b := range c.batches {
		for _, rl := range b.payload.ResourceLogs {
			for _, sl := range rl.ScopeLogs {
				n += len(sl.LogRecords)
			}
		}
	}
	return n
}

func (c *logCollector) waitForBatches(t *testing.T, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if len(c.allBatches()) >= want {
			return
		}
		select {
		case <-c.notify:
		case <-deadline:
			t.Fatalf("timed out waiting for %d log batches, got %d", want, len(c.allBatches()))
		}
	}
}

func findOTLPAttr(attrs []otlpKeyValue, key string) (otlpAnyValue, bool) {
	for _, kv := range attrs {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return otlpAnyValue{}, false
}

type sampleStringer string

func (s sampleStringer) String() string { return string(s) }

type sampleOpaque struct{ code int }

type sampleLogValuer struct{ val string }

func (v sampleLogValuer) LogValue() slog.Value { return slog.StringValue(v.val) }

type failingWriter struct {
	failAfter int
	written   int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.written >= f.failAfter {
		return 0, errors.New("write boom")
	}
	f.written += len(p)
	return len(p), nil
}

type blockingRoundTripper struct {
	entered chan struct{}
	unblock chan struct{}
	once    sync.Once
}

func (b *blockingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.unblock
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("")),
		Header:     make(http.Header),
	}, nil
}

func TestLogExporterNoOpAndNilReceiverSafety(t *testing.T) {
	var nilExp *LogExporter
	if nilExp.Enabled() || nilExp.Emit(LogRecord{Body: "ignored"}) || nilExp.Dropped() != 0 {
		t.Fatal("nil LogExporter must behave as safe no-op")
	}
	if err := nilExp.Flush(context.Background()); err != nil {
		t.Fatalf("nil Flush: %v", err)
	}
	if err := nilExp.Shutdown(context.Background()); err != nil {
		t.Fatalf("nil Shutdown: %v", err)
	}

	// No endpoint configured -> pure no-op without spawning goroutines.
	before := runtime.NumGoroutine()
	exp, err := NewLogExporter(logEnv(nil), nil)
	if err != nil {
		t.Fatalf("unconfigured NewLogExporter: %v", err)
	}
	if exp.Enabled() || exp.Emit(LogRecord{Body: "noop"}) || exp.Dropped() != 0 {
		t.Fatal("unconfigured LogExporter must be disabled no-op")
	}
	if err := exp.Flush(context.Background()); err != nil {
		t.Fatalf("disabled Flush: %v", err)
	}
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("disabled Shutdown: %v", err)
	}
	if after := runtime.NumGoroutine(); after > before+1 {
		t.Fatalf("disabled LogExporter spawned unexpected goroutines: before=%d after=%d", before, after)
	}

	// OTEL_SDK_DISABLED=true short-circuits even when other OTEL_* vars are malformed.
	expDisabled, err := NewLogExporter(logEnv(map[string]string{
		"OTEL_SDK_DISABLED":           "TRUE",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "ftp://invalid",
	}))
	if err != nil || expDisabled.Enabled() {
		t.Fatalf("OTEL_SDK_DISABLED=true failed: exp=%v err=%v", expDisabled, err)
	}

	// OTEL_LOGS_EXPORTER=none disables log export cleanly.
	srv, _ := newLogCollector(t, nil)
	expNone, err := NewLogExporter(logEnv(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL,
		"OTEL_LOGS_EXPORTER":          "none",
	}))
	if err != nil || expNone.Enabled() {
		t.Fatalf("OTEL_LOGS_EXPORTER=none failed: exp=%v err=%v", expNone, err)
	}
}

func TestLogExporterPlainJSONAndAllAttributeTypes(t *testing.T) {
	srv, col := newLogCollector(t, nil)
	exp, err := NewLogExporter(
		logEnv(map[string]string{
			"OTEL_RESOURCE_ATTRIBUTES":    "deployment.environment.name=staging,k8s.pod=pod-1",
			"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf", // base protocol must not block JSON logs
			"OTEL_EXPORTER_OTLP_HEADERS":  "authorization=Bearer%20old,x-env=yes",
		}),
		WithLogEndpoint(srv.URL),
		WithLogHeaders(nil),
		WithLogHeaders(map[string]string{"Authorization": "Bearer fresh", "x-custom": "ok"}),
		WithLogServiceName("billing-api"),
		WithLogServiceVersion("2.1.0"),
		WithLogEnvironment("prod"),
		WithLogResourceAttributes(
			attribute.String("region", "ap-south-1"),
			attribute.Bool("canary", true),
			attribute.Int64("replica", 3),
			attribute.Float64("weight", 0.5),
			attribute.StringSlice("tags", []string{"a", "b"}),
		),
		WithLogBatchSize(0),     // ignored -> default
		WithLogFlushInterval(0), // ignored -> default
		WithLogQueueSize(0),     // ignored -> default
		WithLogTimeout(0),       // ignored -> default
		WithLogTimeout(3*time.Second),
		WithLogTLSConfig(nil),
		WithLogHTTPClient(nil),
		WithLogEnvLookup(nil),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	if !exp.Enabled() {
		t.Fatal("expected enabled LogExporter")
	}

	ts := time.Date(2026, 6, 15, 10, 30, 0, 123456789, time.UTC)
	attrs := map[string]any{
		"s":          "hello",
		"b":          true,
		"i":          int(-1),
		"i8":         int8(8),
		"i16":        int16(16),
		"i32":        int32(32),
		"i64":        int64(64),
		"u":          uint(1),
		"u8":         uint8(8),
		"u16":        uint16(16),
		"u32":        uint32(32),
		"u64":        uint64(64),
		"u64_big":    uint64(math.MaxUint64),
		"f32":        float32(1.5),
		"f64":        float64(2.25),
		"f_nan":      math.NaN(),
		"f_inf":      math.Inf(1),
		"nil_val":    nil,
		"arr_str":    []string{"x", "y"},
		"arr_bool":   []bool{true, false},
		"arr_int":    []int{1, 2},
		"arr_int64":  []int64{3, 4},
		"arr_f64":    []float64{1.25},
		"arr_any":    []any{"mix", 7},
		"nested_map": map[string]any{"inner": "val"},
		"stringer":   sampleStringer("str-val"),
		"err_val":    errors.New("err-val"),
		"opaque":     sampleOpaque{code: 9},
	}
	if !exp.Emit(LogRecord{
		Timestamp:      ts,
		SeverityNumber: 17,
		SeverityText:   "ERROR",
		Body:           "payment timeout",
		TraceID:        "0102030405060708090a0b0c0d0e0f10",
		SpanID:         "0102030405060708",
		Attributes:     attrs,
	}) {
		t.Fatal("Emit must succeed")
	}
	// Mutating caller map after Emit must not race or affect queued payload.
	attrs["s"] = "mutated"
	attrs["nested_map"].(map[string]any)["inner"] = "mutated"

	// Second record with zero timestamp & pre-epoch timestamp edge case.
	if !exp.Emit(LogRecord{Body: "zero-ts"}) {
		t.Fatal("second Emit must succeed")
	}
	if !exp.Emit(LogRecord{Timestamp: time.Unix(0, -100), Body: "pre-epoch"}) {
		t.Fatal("third Emit must succeed")
	}

	if err := exp.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	batches := col.allBatches()
	if len(batches) != 1 {
		t.Fatalf("expected 1 batch, got %d", len(batches))
	}
	b := batches[0]
	if b.path != "/v1/logs" {
		t.Fatalf("path = %q, want /v1/logs", b.path)
	}
	if b.headers.Get("Content-Type") != "application/json" || b.headers.Get("Content-Encoding") != "" {
		t.Fatalf("unexpected content headers: %v", b.headers)
	}
	if b.headers.Get("Authorization") != "Bearer fresh" || b.headers.Get("X-Custom") != "ok" || b.headers.Get("X-Env") != "yes" {
		t.Fatalf("headers not propagated/canonicalized: %v", b.headers)
	}

	rl := b.payload.ResourceLogs[0]
	for k, want := range map[string]string{
		"service.name":                "billing-api",
		"service.version":             "2.1.0",
		"deployment.environment.name": "prod",
		"k8s.pod":                     "pod-1",
		"region":                      "ap-south-1",
	} {
		v, ok := findOTLPAttr(rl.Resource.Attributes, k)
		if !ok || v.StringValue == nil || *v.StringValue != want {
			t.Fatalf("resource attr %q = %+v (ok=%v), want %q", k, v, ok, want)
		}
	}

	sl := rl.ScopeLogs[0]
	if sl.Scope.Name != logScopeName || len(sl.LogRecords) != 3 {
		t.Fatalf("unexpected scope logs: scope=%q records=%d", sl.Scope.Name, len(sl.LogRecords))
	}
	lr := sl.LogRecords[0]
	if lr.TimeUnixNano != "1781519400123456789" || lr.SeverityNumber != 17 || lr.SeverityText != "ERROR" {
		t.Fatalf("unexpected record metadata: %+v", lr)
	}
	if lr.Body == nil || lr.Body.StringValue == nil || *lr.Body.StringValue != "payment timeout" {
		t.Fatalf("unexpected body: %+v", lr.Body)
	}
	if lr.TraceID != "0102030405060708090a0b0c0d0e0f10" || lr.SpanID != "0102030405060708" {
		t.Fatalf("trace correlation missing: traceId=%q spanId=%q", lr.TraceID, lr.SpanID)
	}
	if v, ok := findOTLPAttr(lr.Attributes, "s"); !ok || v.StringValue == nil || *v.StringValue != "hello" {
		t.Fatalf("caller mutation leaked into queued record: %+v", v)
	}
	if v, ok := findOTLPAttr(lr.Attributes, "nested_map"); !ok || v.KvlistValue == nil || *v.KvlistValue.Values[0].Value.StringValue != "val" {
		t.Fatalf("nested map mutation leaked: %+v", v)
	}
	if v, ok := findOTLPAttr(lr.Attributes, "u64_big"); !ok || v.StringValue == nil || *v.StringValue != "18446744073709551615" {
		t.Fatalf("uint64 overflow must serialize as stringValue: %+v", v)
	}
	if v, ok := findOTLPAttr(lr.Attributes, "f_nan"); !ok || v.StringValue == nil || *v.StringValue != "NaN" {
		t.Fatalf("NaN float must serialize safely as stringValue: %+v", v)
	}
	if sl.LogRecords[2].TimeUnixNano != "0" {
		t.Fatalf("pre-epoch timestamp should clamp to 0, got %q", sl.LogRecords[2].TimeUnixNano)
	}
}

func TestLogExporterGzipCompressionAndEndpointPathPreservation(t *testing.T) {
	srv, col := newLogCollector(t, nil)

	// 1. WithLogGzip + endpoint already ending with /v1/logs/ (must not duplicate /v1/logs).
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL+"/v1/logs/"),
		WithLogGzip(),
	)
	if err != nil {
		t.Fatalf("NewLogExporter gzip: %v", err)
	}
	exp.Emit(LogRecord{Body: "gzipped-msg"})
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	batches := col.allBatches()
	if len(batches) != 1 || batches[0].path != "/v1/logs" {
		t.Fatalf("expected single /v1/logs batch without duplication, got %+v", batches)
	}
	if batches[0].headers.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", batches[0].headers.Get("Content-Encoding"))
	}

	// 2. OTEL_EXPORTER_OTLP_LOGS_ENDPOINT preserves explicit custom path verbatim + WithLogCompression(false) overrides env gzip.
	srv2, col2 := newLogCollector(t, nil)
	exp2, err := NewLogExporter(
		logEnv(map[string]string{
			"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": srv2.URL + "/ingest/custom-logs",
			"OTEL_EXPORTER_OTLP_COMPRESSION":   "gzip",
			"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL": "http/json",
		}),
		WithLogCompression(false),
	)
	if err != nil {
		t.Fatalf("NewLogExporter custom path: %v", err)
	}
	exp2.Emit(LogRecord{Body: "plain-override"})
	if err := exp2.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	b2 := col2.allBatches()
	if len(b2) != 1 || b2[0].path != "/ingest/custom-logs" || b2[0].headers.Get("Content-Encoding") != "" {
		t.Fatalf("unexpected custom path or compression override: %+v", b2)
	}
}

func TestLogExporterTLSConfigAndCustomHTTPClient(t *testing.T) {
	srv, cap, tlsCfg := newTLSCollector(t)
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogTLSConfig(tlsCfg),
	)
	if err != nil {
		t.Fatalf("NewLogExporter TLS: %v", err)
	}
	exp.Emit(LogRecord{Body: "tls-log"})
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown TLS: %v", err)
	}
	if body, _ := cap.get("/v1/logs"); !bytes.Contains(body, []byte("tls-log")) {
		t.Fatal("expected TLS log payload at /v1/logs")
	}

	srv2, cap2, _ := newTLSCollector(t)
	exp2, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv2.URL),
		WithLogHTTPClient(srv2.Client()),
	)
	if err != nil {
		t.Fatalf("NewLogExporter custom client: %v", err)
	}
	exp2.Emit(LogRecord{Body: "client-log"})
	if err := exp2.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown custom client: %v", err)
	}
	if body, _ := cap2.get("/v1/logs"); !bytes.Contains(body, []byte("client-log")) {
		t.Fatal("expected custom client log payload at /v1/logs")
	}
}

func TestLogExporterSecurityAndConfigValidation(t *testing.T) {
	srv, _ := newLogCollector(t, nil)
	rejected := []struct {
		name    string
		envMap  map[string]string
		opts    []LogOption
		wantSub string
		forbid  []string
	}{
		{
			name:    "non_loopback_http_rejected",
			opts:    []LogOption{WithLogEndpoint("http://collector.example.com:4318")},
			wantSub: "WithLogEndpoint",
		},
		{
			name:    "signal_logs_non_loopback_http_rejected",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "http://collector.example.com:4318/v1/logs"},
			wantSub: "OTEL_EXPORTER_OTLP_LOGS_INSECURE=true",
		},
		{
			name:    "zoned_ipv6_loopback_rejected",
			opts:    []LogOption{WithLogEndpoint("http://[::1%25eth0]:4318")},
			wantSub: "WithLogEndpoint",
		},
		{
			name:    "userinfo_redacted",
			opts:    []LogOption{WithLogEndpoint("https://svc:SUPERSECRET@collector.example.com:4318")},
			wantSub: "WithLogEndpoint",
			forbid:  []string{"SUPERSECRET"},
		},
		{
			name:    "crlf_header_value_redacted",
			opts:    []LogOption{WithLogEndpoint(srv.URL), WithLogHeaders(map[string]string{"Authorization": "Bearer TOPSECRET\r\nX-Bad: 1"})},
			wantSub: `WithLogHeaders header "Authorization"`,
			forbid:  []string{"TOPSECRET", "X-Bad"},
		},
		{
			name:    "bad_logs_exporter",
			envMap:  map[string]string{"OTEL_LOGS_EXPORTER": "console"},
			wantSub: "OTEL_LOGS_EXPORTER",
		},
		{
			name:    "bad_logs_protocol_grpc",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL": "grpc"},
			wantSub: "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
		},
		{
			name:    "bad_base_protocol_grpc",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"},
			wantSub: "OTEL_EXPORTER_OTLP_PROTOCOL",
		},
		{
			name:    "bad_resource_attributes",
			envMap:  map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_RESOURCE_ATTRIBUTES": "broken-no-equals"},
			wantSub: "OTEL_RESOURCE_ATTRIBUTES",
		},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]LogOption{logEnv(tc.envMap)}, tc.opts...)
			_, err := NewLogExporter(opts...)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantSub) {
				t.Fatalf("expected error citing %q, got %q", tc.wantSub, msg)
			}
			for _, secret := range tc.forbid {
				if strings.Contains(msg, secret) {
					t.Fatalf("error leaked secret %q: %q", secret, msg)
				}
			}
		})
	}

	// Non-loopback http:// succeeds with WithLogInsecure().
	exp, err := NewLogExporter(logEnv(nil), WithLogEndpoint("http://collector.example.com:4318"), WithLogInsecure())
	if err != nil || !exp.Enabled() {
		t.Fatalf("WithLogInsecure should permit non-loopback http: err=%v", err)
	}
	_ = exp.Shutdown(context.Background())
}

func TestLogExporterBatchSizeAndTimerFlush(t *testing.T) {
	// 1. Batch-size flush fires immediately without waiting for long flush interval.
	srv, col := newLogCollector(t, nil)
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogBatchSize(2),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	// Emit 5 records -> triggers consecutive full batches (2 + 2) leaving 1 buffered.
	for range 5 {
		if !exp.Emit(LogRecord{Body: "burst"}) {
			t.Fatal("Emit failed unexpectedly")
		}
	}
	col.waitForBatches(t, 2, 2*time.Second)
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if got := col.totalRecords(); got != 5 {
		t.Fatalf("expected all 5 records flushed across batch+shutdown, got %d", got)
	}

	// 2. Timer flush delivers partial batches (< batchSize) and safely ignores empty ticks.
	srv2, col2 := newLogCollector(t, nil)
	exp2, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv2.URL),
		WithLogBatchSize(50),
		WithLogFlushInterval(15*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewLogExporter timer: %v", err)
	}
	// Allow at least one empty tick before emitting.
	time.Sleep(35 * time.Millisecond)
	exp2.Emit(LogRecord{Body: "timer-flushed"})
	col2.waitForBatches(t, 1, 2*time.Second)
	if err := exp2.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown timer: %v", err)
	}
	if got := col2.totalRecords(); got != 1 {
		t.Fatalf("expected 1 timer-flushed record, got %d", got)
	}
}

func TestLogExporterQueueFullDropCounterAndClosedDrop(t *testing.T) {
	unblock := make(chan struct{})
	inFlight := make(chan struct{}, 1)
	srv, _ := newLogCollector(t, func(w http.ResponseWriter, r *http.Request) bool {
		select {
		case inFlight <- struct{}{}:
		default:
		}
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
		return true
	})

	// QueueSize < DefaultLogBatchSize clamps batchSize to queueSize (4).
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogQueueSize(4),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	if exp.batchSize != 4 {
		t.Fatalf("expected batchSize clamped to queueSize=4, got %d", exp.batchSize)
	}

	// Emit 4 records so worker pops them and blocks inside HTTP handler.
	for range 4 {
		exp.Emit(LogRecord{Body: "occupy-worker"})
	}
	select {
	case <-inFlight:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start HTTP export")
	}

	// Fill the 4-slot queue while worker is blocked, then emit 3 extras that must drop non-blockingly.
	for range 4 {
		if !exp.Emit(LogRecord{Body: "queued"}) {
			t.Fatal("expected queue slot to accept record")
		}
	}
	for range 3 {
		if exp.Emit(LogRecord{Body: "overflow"}) {
			t.Fatal("expected Emit to return false when queue is full")
		}
	}
	if got := exp.Dropped(); got != 3 {
		t.Fatalf("Dropped() = %d, want 3", got)
	}

	close(unblock)
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// Emitting after Shutdown must return false and increment Dropped().
	if exp.Emit(LogRecord{Body: "after-shutdown"}) {
		t.Fatal("Emit after Shutdown must return false")
	}
	if got := exp.Dropped(); got != 4 {
		t.Fatalf("Dropped() after closed emit = %d, want 4", got)
	}
}

func TestLogExporterErrorsOnErrorPanicRecoveryAndFlushShutdownEdges(t *testing.T) {
	// 1. Background HTTP 500 error + panicking OnError callback recovered safely.
	var sawErr atomic.Bool
	srv500, _ := newLogCollector(t, func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	})
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv500.URL),
		WithLogBatchSize(1),
		WithLogFlushInterval(30*time.Second),
		WithLogOnError(func(err error) {
			if strings.Contains(err.Error(), "HTTP 500") {
				sawErr.Store(true)
			}
			panic("user callback panic must not crash worker")
		}),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	t.Cleanup(func() { _ = exp.Shutdown(context.Background()) })
	exp.Emit(LogRecord{Body: "fail-500"})
	deadline := time.After(2 * time.Second)
	for !sawErr.Load() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for WithLogOnError callback")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	// Explicit Flush propagates HTTP 500 error (use batchSize > 1 so background batch flush does not drain first).
	expFlush, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv500.URL),
		WithLogBatchSize(10),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter flush-500: %v", err)
	}
	t.Cleanup(func() { _ = expFlush.Shutdown(context.Background()) })
	expFlush.Emit(LogRecord{Body: "flush-500"})
	if err := expFlush.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error from Flush, got %v", err)
	}
	// Flush with nil ctx and canceled ctx.
	if err := exp.Flush(nil); err != nil { //nolint:staticcheck // intentional nil-ctx defense test
		t.Fatalf("Flush(nil) on empty queue: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := exp.Flush(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	// Shutdown with nil ctx and concurrent idempotency.
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			_ = exp.Shutdown(nil) //nolint:staticcheck // intentional nil-ctx defense test
		})
	}
	wg.Wait()
	// Flush after Shutdown returns nil immediately.
	if err := exp.Flush(context.Background()); err != nil {
		t.Fatalf("Flush after Shutdown: %v", err)
	}
	// Background error without OnError callback (covers e.onError == nil).
	expNoCb, err := NewLogExporter(logEnv(nil), WithLogEndpoint(srv500.URL), WithLogBatchSize(1))
	if err != nil {
		t.Fatalf("NewLogExporter no callback: %v", err)
	}
	expNoCb.Emit(LogRecord{Body: "drop-err"})
	_ = expNoCb.Shutdown(context.Background())
}

func TestLogExporterFlushAndShutdownTimeoutsZeroGoroutineLeaks(t *testing.T) {
	// 1. Test both select timeout branches in Flush using a RoundTripper that blocks until released.
	rt := &blockingRoundTripper{
		entered: make(chan struct{}),
		unblock: make(chan struct{}),
	}
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint("http://127.0.0.1:4318"),
		WithLogHTTPClient(&http.Client{Transport: rt}),
		WithLogBatchSize(10),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter blocking RT: %v", err)
	}
	exp.Emit(LogRecord{Body: "blocked"})

	// First Flush sends to flushCh immediately, then times out waiting on req.done.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel1()
	if err := exp.Flush(ctx1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on waiting Flush, got %v", err)
	}
	<-rt.entered

	// Second Flush cannot send to flushCh because worker is busy in RoundTrip; times out on first select.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	if err := exp.Flush(ctx2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on queued Flush, got %v", err)
	}

	close(rt.unblock)
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown blocking RT: %v", err)
	}

	// 2. Shutdown timeout against a hung server cancels background flush cleanly with zero goroutine leaks.
	beforeG := runtime.NumGoroutine()
	started := make(chan struct{}, 1)
	releaseHung := make(chan struct{})
	hungSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-releaseHung:
		}
		w.WriteHeader(http.StatusRequestTimeout)
	}))
	t.Cleanup(func() {
		close(releaseHung)
		hungSrv.Close()
	})

	expHung, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(hungSrv.URL),
		WithLogBatchSize(1),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter hung: %v", err)
	}
	expHung.Emit(LogRecord{Body: "hung-1"})
	<-started
	expHung.Emit(LogRecord{Body: "hung-2"})

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shutCancel()
	if err := expHung.Shutdown(shutCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on hung Shutdown, got %v", err)
	}
	// Verify worker goroutine exited cleanly.
	leaked := true
	for range 40 {
		if runtime.NumGoroutine() <= beforeG+2 {
			leaked = false
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if leaked {
		t.Fatalf("goroutine leak suspected: before=%d after=%d", beforeG, runtime.NumGoroutine())
	}
}

func TestLogExporterInternalEncodingAndTransportErrors(t *testing.T) {
	// 1. compressGzip write error & close error.
	if err := compressGzip(&failingWriter{failAfter: 0}, []byte("payload")); err == nil {
		t.Fatal("expected compressGzip error on failing writer")
	}
	// Large enough failAfter allows header write during Write, fails during Close trailer flush.
	if err := compressGzip(&failingWriter{failAfter: 10}, []byte("a")); err == nil {
		t.Fatal("expected compressGzip close error")
	}

	// 2. sendBatch marshal error, compress error, invalid URL error, transport error, drain empty/canceled.
	e := &LogExporter{
		enabled:    true,
		endpoint:   "http://127.0.0.1:1/v1/logs",
		client:     &http.Client{Timeout: time.Second},
		batchSize:  2,
		marshalFn:  func(any) ([]byte, error) { return nil, errors.New("marshal boom") },
		compressFn: compressGzip,
	}
	if err := e.sendBatch(context.Background(), []otlpLogRecord{{}}); err == nil || !strings.Contains(err.Error(), "marshal boom") {
		t.Fatalf("expected marshal error, got %v", err)
	}

	e.marshalFn = json.Marshal
	e.gzip = true
	e.compressFn = func(io.Writer, []byte) error { return errors.New("compress boom") }
	if err := e.sendBatch(context.Background(), []otlpLogRecord{{}}); err == nil || !strings.Contains(err.Error(), "compress boom") {
		t.Fatalf("expected compress error, got %v", err)
	}

	e.gzip = false
	e.endpoint = "://bad-url"
	if err := e.sendBatch(context.Background(), []otlpLogRecord{{}}); err == nil || !strings.Contains(err.Error(), "build logs request") {
		t.Fatalf("expected build request error, got %v", err)
	}

	e.endpoint = "http://127.0.0.1:1/v1/logs"
	e.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial boom")
	})}
	if err := e.sendBatch(context.Background(), []otlpLogRecord{{}}); err == nil || !strings.Contains(err.Error(), "dial boom") {
		t.Fatalf("expected transport error, got %v", err)
	}

	// drain with empty queue stops cleanly; drain with canceled ctx records cancellation.
	if err := e.drain(context.Background(), 5, false); err != nil {
		t.Fatalf("drain on empty queue must return nil, got %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.drain(canceled, 1, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from drain, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSlogHandlerBridgeAndTraceCorrelation(t *testing.T) {
	// 1. Nil receiver & nil exporter safety.
	var nilH *SlogHandler
	if nilH.Enabled(context.Background(), slog.LevelError) {
		t.Fatal("nil SlogHandler must be disabled")
	}
	if nilH.WithAttrs([]slog.Attr{slog.String("k", "v")}) != nilH || nilH.WithGroup("g") != nilH {
		t.Fatal("nil SlogHandler WithAttrs/WithGroup must return nil")
	}
	if err := nilH.Handle(context.Background(), slog.Record{}); err != nil {
		t.Fatalf("nil SlogHandler Handle: %v", err)
	}
	noopH := NewSlogHandler(nil, nil)
	if noopH.Enabled(context.Background(), slog.LevelError) {
		t.Fatal("nil-exporter SlogHandler must be disabled")
	}

	// 2. End-to-end slog bridge with active OTel trace span, groups, attrs, and all severity levels.
	srv, col := newLogCollector(t, nil)
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogServiceName("orders-api"),
		WithLogBatchSize(100),
		WithLogFlushInterval(30*time.Second),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}

	spanExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	baseH := NewSlogHandler(exp, slog.LevelDebug-4)
	if baseH.WithAttrs(nil) != baseH || baseH.WithGroup("") != baseH {
		t.Fatal("empty WithAttrs/WithGroup must return receiver unchanged")
	}

	// Derived sibling loggers must remain completely isolated.
	reqLogger := slog.New(baseH).
		With("component", "checkout", slog.Attr{}, slog.String("", "orphan")).
		WithGroup("http").
		With(
			slog.String("method", "POST"),
			slog.Bool("tls", true),
			slog.Int64("attempt", 2),
			slog.Uint64("bytes", 512),
			slog.Float64("ratio", 0.75),
			slog.Duration("dur", 15*time.Millisecond),
			slog.Time("at", time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)),
			slog.Any("custom", sampleStringer("any-val")),
			slog.Any("lazy", sampleLogValuer{val: "resolved"}),
			slog.Group("empty_grp"),
			slog.Group("", slog.String("inlined", "yes")),
			slog.Group("nested", slog.String("sub", "ok")),
		).
		WithGroup("client")

	ctx, span := tp.Tracer("orders").Start(context.Background(), "create-order")
	wantTraceID := span.SpanContext().TraceID().String()
	wantSpanID := span.SpanContext().SpanID().String()

	reqLogger.Log(ctx, slog.LevelDebug-4, "trace-msg", "ip", "10.0.0.1")
	reqLogger.DebugContext(ctx, "debug-msg")
	reqLogger.InfoContext(ctx, "info-msg")
	reqLogger.WarnContext(ctx, "warn-msg")
	reqLogger.ErrorContext(ctx, "error-msg")
	reqLogger.Log(ctx, slog.LevelError+4, "fatal-msg")
	span.End()

	// Below-level filtering with default Info leveler.
	infoH := NewSlogHandler(exp, nil)
	if infoH.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("default minLevel must filter Debug")
	}
	if err := infoH.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelDebug, "filtered", 0)); err != nil {
		t.Fatalf("filtered Handle: %v", err)
	}
	// Direct Handle with nil context and no attributes must succeed cleanly without trace IDs.
	if err := infoH.Handle(nil, slog.NewRecord(time.Now(), slog.LevelInfo, "no-ctx", 0)); err != nil { //nolint:staticcheck // intentional nil-ctx test
		t.Fatalf("nil-ctx Handle: %v", err)
	}

	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	batches := col.allBatches()
	if len(batches) != 1 {
		t.Fatalf("expected 1 batch, got %d", len(batches))
	}
	recs := batches[0].payload.ResourceLogs[0].ScopeLogs[0].LogRecords
	if len(recs) != 7 {
		t.Fatalf("expected 7 log records, got %d", len(recs))
	}

	wantSevs := []struct {
		num  int
		text string
	}{
		{1, "TRACE"},
		{5, "DEBUG"},
		{9, "INFO"},
		{13, "WARN"},
		{17, "ERROR"},
		{21, "FATAL"},
		{9, "INFO"},
	}
	for i, want := range wantSevs {
		if recs[i].SeverityNumber != want.num || recs[i].SeverityText != want.text {
			t.Fatalf("record %d severity = (%d, %q), want (%d, %q)", i, recs[i].SeverityNumber, recs[i].SeverityText, want.num, want.text)
		}
	}

	first := recs[0]
	if first.TraceID != wantTraceID || first.SpanID != wantSpanID {
		t.Fatalf("trace correlation mismatch: got (%q, %q), want (%q, %q)", first.TraceID, first.SpanID, wantTraceID, wantSpanID)
	}
	for k, want := range map[string]string{
		"component":       "checkout",
		"http.method":     "POST",
		"http.inlined":    "yes",
		"http.nested.sub": "ok",
		"http.client.ip":  "10.0.0.1",
		"http.lazy":       "resolved",
		"http.dur":        "15ms",
		"http.at":         "2026-06-15T00:00:00Z",
		"http.custom":     "any-val",
	} {
		v, ok := findOTLPAttr(first.Attributes, k)
		if !ok || v.StringValue == nil || *v.StringValue != want {
			t.Fatalf("slog attr %q = %+v (ok=%v), want %q", k, v, ok, want)
		}
	}
	if _, ok := findOTLPAttr(first.Attributes, "http.empty_grp"); ok {
		t.Fatal("empty slog.Group must not be emitted")
	}
	last := recs[6]
	if last.TraceID != "" || last.SpanID != "" || len(last.Attributes) != 0 {
		t.Fatalf("no-ctx record must have empty trace/span/attrs, got %+v", last)
	}
}

func TestSlogHandlerConcurrentRaceSafety(t *testing.T) {
	srv, col := newLogCollector(t, nil)
	exp, err := NewLogExporter(
		logEnv(nil),
		WithLogEndpoint(srv.URL),
		WithLogBatchSize(16),
		WithLogFlushInterval(20*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewLogExporter: %v", err)
	}
	base := slog.New(NewSlogHandler(exp, slog.LevelDebug))
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			l := base.WithGroup("worker").With("id", g)
			for i := range 20 {
				l.Info("event", "seq", i)
			}
		})
	}
	wg.Wait()
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if got := col.totalRecords(); got != 160 {
		t.Fatalf("expected 160 concurrent slog records, got %d", got)
	}
}
