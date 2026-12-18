// SPDX-License-Identifier: MIT

package httpmw

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	processStartTime            = time.Now()
	defaultDurationBuckets      = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0}
	defaultDurationBucketLabels = [...]string{"0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5", "10"}
	promLabelEscaper            = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)
)

const (
	defaultServiceName = "default"
	maxTrackedRoutes   = 512
	overflowRouteLabel = "__overflow__"
)

// MetricsOption configures a MetricsTracker created with NewMetricsTracker.
type MetricsOption func(*MetricsTracker)

// WithServiceName sets the Prometheus "service" label emitted on canonical SLI
// metrics (http_requests_total and http_request_duration_seconds_*).
func WithServiceName(name string) MetricsOption {
	return func(t *MetricsTracker) {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			t.serviceName = trimmed
		}
	}
}

// WithRuntimeMetrics enables emitting Go runtime gauges (go_goroutines and
// go_memstats_alloc_bytes) in MetricsEndpoint output using lock-free runtime/metrics.
func WithRuntimeMetrics() MetricsOption {
	return func(t *MetricsTracker) {
		t.runtimeMetrics = true
	}
}

// WithSkipFunc configures a predicate that excludes matching requests (for example,
// health probes, /metrics scrapes, or long-lived SSE streams) from RED metrics tracking.
func WithSkipFunc(fn func(*http.Request) bool) MetricsOption {
	return func(t *MetricsTracker) {
		t.skipFunc = fn
	}
}

// WithMetricsRouteResolver configures a low-cardinality route template resolver
// (for example, chi RoutePattern or net/http r.Pattern) used to record per-route
// request totals without exposing raw high-cardinality URL paths.
func WithMetricsRouteResolver(fn func(*http.Request) string) MetricsOption {
	return func(t *MetricsTracker) {
		t.routeResolver = fn
	}
}

// MetricsSnapshot captures a point-in-time read of HTTP RED metrics, error rate,
// interpolated latency quantiles (in milliseconds), in-flight count, per-status
// totals, and optional per-route request totals.
type MetricsSnapshot struct {
	ServiceName   string            `json:"service_name"`
	UptimeSeconds int64             `json:"uptime_seconds"`
	TotalRequests uint64            `json:"total_requests"`
	ErrorRequests uint64            `json:"error_requests"`
	ErrorRate     float64           `json:"error_rate"`
	LatencyP50Ms  float64           `json:"latency_p50_ms"`
	LatencyP95Ms  float64           `json:"latency_p95_ms"`
	LatencyP99Ms  float64           `json:"latency_p99_ms"`
	InFlight      int64             `json:"in_flight"`
	StatusCounts  map[int]uint64    `json:"status_counts"`
	RouteCounts   map[string]uint64 `json:"route_counts,omitempty"`
}

// MetricsTracker holds thread-safe counters, gauges, and latency histogram buckets
// for HTTP request processing. Its zero value is ready for immediate use.
type MetricsTracker struct {
	RequestsTotal  atomic.Uint64
	ErrorsTotal    atomic.Uint64
	Status2xx      atomic.Uint64
	Status4xx      atomic.Uint64
	Status5xx      atomic.Uint64
	ActiveRequests atomic.Int64
	DurationSumMs  atomic.Int64

	serviceName     string
	runtimeMetrics  bool
	skipFunc        func(*http.Request) bool
	routeResolver   func(*http.Request) string
	durationBuckets [len(defaultDurationBuckets) + 1]atomic.Uint64
	durationSumNs   atomic.Int64
	statusCounts    sync.Map // map[int]*atomic.Uint64
	routeMu         sync.Mutex
	routeCounts     sync.Map // map[string]*atomic.Uint64
	routeKeysCount  atomic.Int64
}

// DefaultMetrics is the package-level default HTTP RED metrics tracker.
var DefaultMetrics = &MetricsTracker{}

// NewMetricsTracker allocates a MetricsTracker configured with opts.
func NewMetricsTracker(opts ...MetricsOption) *MetricsTracker {
	t := &MetricsTracker{}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	return t
}

func (t *MetricsTracker) resolvedServiceName() string {
	if strings.TrimSpace(t.serviceName) == "" {
		return defaultServiceName
	}
	return t.serviceName
}

// ShouldSkip reports whether r should be excluded from metrics tracking according
// to WithSkipFunc.
func (t *MetricsTracker) ShouldSkip(r *http.Request) bool {
	return t.skipFunc != nil && r != nil && t.skipFunc(r)
}

func (t *MetricsTracker) loadHistogramCounts() [len(defaultDurationBuckets) + 1]uint64 {
	var counts [len(defaultDurationBuckets) + 1]uint64
	for i := range counts {
		counts[i] = t.durationBuckets[i].Load()
	}
	for i := 1; i < len(counts); i++ {
		counts[i] = max(counts[i], counts[i-1])
	}
	return counts
}

func quantileFromCounts(counts [len(defaultDurationBuckets) + 1]uint64, q float64) float64 {
	if math.IsNaN(q) || q <= 0 {
		return 0
	}
	if q > 1 {
		q = 1
	}

	total := counts[len(defaultDurationBuckets)]
	if total == 0 {
		return 0
	}

	rank := q * float64(total)
	prevBound := 0.0
	var prevCount uint64
	for i, bound := range defaultDurationBuckets {
		c := counts[i]
		if float64(c) >= rank {
			bucketCount := c - prevCount
			return prevBound + (bound-prevBound)*((rank-float64(prevCount))/float64(bucketCount))
		}
		prevBound = bound
		prevCount = c
	}
	return defaultDurationBuckets[len(defaultDurationBuckets)-1]
}

func sampleUint64(s metrics.Sample) uint64 {
	if s.Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s.Value.Uint64()
}

func readHeapAllocBytes() uint64 {
	samples := [1]metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples[:])
	return sampleUint64(samples[0])
}

// Quantile estimates the q-th latency quantile in seconds using Prometheus-style
// linear bucket interpolation across the canonical latency histogram buckets.
// Returns 0 when no observations have been recorded or when q <= 0 or NaN.
// Values of q > 1 are clamped to 1.
func (t *MetricsTracker) Quantile(q float64) float64 {
	return quantileFromCounts(t.loadHistogramCounts(), q)
}

// Snapshot returns a point-in-time summary of RED metrics, error rate,
// interpolated latency quantiles (in milliseconds), in-flight count, status counts,
// and optional per-route counts. All three latency quantiles are interpolated from
// a single histogram read so p50 <= p95 <= p99 is preserved under concurrent traffic.
func (t *MetricsTracker) Snapshot() MetricsSnapshot {
	total := t.RequestsTotal.Load()
	errs := t.ErrorsTotal.Load()
	var errRate float64
	if total > 0 {
		errRate = float64(errs) / float64(total)
	}
	entries := sortedStatusCounts(&t.statusCounts)
	statusMap := make(map[int]uint64, len(entries))
	for _, entry := range entries {
		statusMap[entry.code] = entry.count
	}
	routeEntries := sortedRouteCounts(&t.routeCounts)
	var routeMap map[string]uint64
	if len(routeEntries) > 0 {
		routeMap = make(map[string]uint64, len(routeEntries))
		for _, entry := range routeEntries {
			routeMap[entry.route] = entry.count
		}
	}
	counts := t.loadHistogramCounts()
	return MetricsSnapshot{
		ServiceName:   t.resolvedServiceName(),
		UptimeSeconds: int64(time.Since(processStartTime).Seconds()),
		TotalRequests: total,
		ErrorRequests: errs,
		ErrorRate:     errRate,
		LatencyP50Ms:  quantileFromCounts(counts, 0.50) * 1000,
		LatencyP95Ms:  quantileFromCounts(counts, 0.95) * 1000,
		LatencyP99Ms:  quantileFromCounts(counts, 0.99) * 1000,
		InFlight:      t.ActiveRequests.Load(),
		StatusCounts:  statusMap,
		RouteCounts:   routeMap,
	}
}

// RecordObservation records one completed HTTP status and latency observation into
// the histogram buckets, duration sums, and per-status counters.
func (t *MetricsTracker) RecordObservation(status int, elapsed time.Duration) {
	elapsed = max(elapsed, 0)
	t.DurationSumMs.Add(elapsed.Milliseconds())
	t.durationSumNs.Add(elapsed.Nanoseconds())

	sec := elapsed.Seconds()
	for i, bound := range defaultDurationBuckets {
		if sec <= bound {
			t.durationBuckets[i].Add(1)
		}
	}
	t.durationBuckets[len(defaultDurationBuckets)].Add(1)

	if existing, ok := t.statusCounts.Load(status); ok {
		existing.(*atomic.Uint64).Add(1)
	} else {
		counterAny, _ := t.statusCounts.LoadOrStore(status, &atomic.Uint64{})
		counterAny.(*atomic.Uint64).Add(1)
	}
}

func (t *MetricsTracker) recordRoute(r *http.Request) {
	if t.routeResolver == nil || r == nil {
		return
	}
	route := strings.TrimSpace(t.routeResolver(r))
	if route == "" {
		route = strings.TrimSpace(r.Pattern)
	}
	if route == "" {
		route = "unknown"
	}
	if existing, ok := t.routeCounts.Load(route); ok {
		existing.(*atomic.Uint64).Add(1)
		return
	}
	t.routeMu.Lock()
	if existing, ok := t.routeCounts.Load(route); ok {
		t.routeMu.Unlock()
		existing.(*atomic.Uint64).Add(1)
		return
	}
	key := route
	if t.routeKeysCount.Load() >= maxTrackedRoutes {
		key = overflowRouteLabel
	}
	counterAny, loaded := t.routeCounts.LoadOrStore(key, &atomic.Uint64{})
	if !loaded && key != overflowRouteLabel {
		t.routeKeysCount.Add(1)
	}
	t.routeMu.Unlock()
	counterAny.(*atomic.Uint64).Add(1)
}

// FinishRequest completes tracking for an in-flight request previously started
// with RequestsTotal.Add(1) and ActiveRequests.Add(1).
func (t *MetricsTracker) FinishRequest(r *http.Request, status int, elapsed time.Duration) {
	t.ActiveRequests.Add(-1)
	t.RecordObservation(status, elapsed)
	t.recordRoute(r)

	switch {
	case status >= 200 && status < 300:
		t.Status2xx.Add(1)
	case status >= 400 && status < 500:
		t.Status4xx.Add(1)
		t.ErrorsTotal.Add(1)
	case status >= 500:
		t.Status5xx.Add(1)
		t.ErrorsTotal.Add(1)
	}
}

// REDMetrics records Rate, Errors, and Duration (RED) metrics for stdlib net/http handlers.
func REDMetrics(tracker ...*MetricsTracker) Middleware {
	t := resolveTracker(tracker...)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if t.ShouldSkip(r) {
				next.ServeHTTP(w, r)
				return
			}
			start := time.Now()
			t.RequestsTotal.Add(1)
			t.ActiveRequests.Add(1)

			sw := &statusResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			panicked := true
			defer func() {
				status := sw.statusCode
				if panicked && !sw.headerWritten {
					status = http.StatusInternalServerError
				}
				t.FinishRequest(r, status, time.Since(start))
			}()

			next.ServeHTTP(sw, r)
			panicked = false
		})
	}
}

// MetricsEndpoint returns a standard net/http HandlerFunc exposing canonical SLI
// RED metrics in OpenMetrics Prometheus text format or JSON (?format=json or
// Accept: application/json).
func MetricsEndpoint(tracker ...*MetricsTracker) http.HandlerFunc {
	t := resolveTracker(tracker...)
	return t.WriteMetricsResponse
}

// WriteMetricsResponse writes the tracker's metrics to w in JSON format (when
// Accept includes application/json or query ?format=json) or Prometheus OpenMetrics
// text format otherwise.
func (t *MetricsTracker) WriteMetricsResponse(w http.ResponseWriter, r *http.Request) {
	uptime := int64(time.Since(processStartTime).Seconds())
	svc := t.resolvedServiceName()
	isHead := r != nil && r.Method == http.MethodHead
	isJSON := r != nil && (strings.Contains(r.Header.Get("Accept"), "application/json") ||
		(r.URL != nil && r.URL.Query().Get("format") == "json"))

	w.Header().Set("Cache-Control", "no-store")
	if isJSON {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if isHead {
			return
		}
		payload := map[string]any{
			"service":               svc,
			"uptime_seconds":        uptime,
			"http_requests_total":   t.RequestsTotal.Load(),
			"http_errors_total":     t.ErrorsTotal.Load(),
			"http_status_2xx_total": t.Status2xx.Load(),
			"http_status_4xx_total": t.Status4xx.Load(),
			"http_status_5xx_total": t.Status5xx.Load(),
			"http_active_requests":  t.ActiveRequests.Load(),
			"http_duration_sum_ms":  t.DurationSumMs.Load(),
		}
		if t.runtimeMetrics {
			payload["go_goroutines"] = runtime.NumGoroutine()
			payload["go_memstats_alloc_bytes"] = readHeapAllocBytes()
		}
		_ = json.NewEncoder(w).Encode(payload)
		return
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if isHead {
		return
	}
	_, _ = w.Write([]byte(t.formatPrometheusMetrics(svc, uptime)))
}

func resolveTracker(tracker ...*MetricsTracker) *MetricsTracker {
	if len(tracker) > 0 && tracker[0] != nil {
		return tracker[0]
	}
	return DefaultMetrics
}

func (t *MetricsTracker) formatPrometheusMetrics(svc string, uptime int64) string {
	escapedSvc := promLabelEscaper.Replace(svc)
	var sb strings.Builder
	sb.Grow(2048)

	fmt.Fprintf(&sb, "# HELP app_uptime_seconds Total service uptime in seconds\n# TYPE app_uptime_seconds gauge\napp_uptime_seconds %d\n\n", uptime)
	fmt.Fprintf(&sb, "# HELP http_requests_total Total number of HTTP requests processed\n# TYPE http_requests_total counter\nhttp_requests_total %d\n", t.RequestsTotal.Load())
	for _, entry := range sortedStatusCounts(&t.statusCounts) {
		fmt.Fprintf(&sb, "http_requests_total{service=\"%s\",status=\"%d\"} %d\n", escapedSvc, entry.code, entry.count)
	}
	sb.WriteByte('\n')

	fmt.Fprintf(&sb, "# HELP http_errors_total Total number of failed HTTP requests\n# TYPE http_errors_total counter\nhttp_errors_total %d\n\n", t.ErrorsTotal.Load())
	fmt.Fprintf(&sb, "# HELP http_status_total HTTP responses partitioned by status class\n# TYPE http_status_total counter\nhttp_status_total{class=\"2xx\"} %d\nhttp_status_total{class=\"4xx\"} %d\nhttp_status_total{class=\"5xx\"} %d\n\n",
		t.Status2xx.Load(), t.Status4xx.Load(), t.Status5xx.Load())
	fmt.Fprintf(&sb, "# HELP http_active_requests Current number of in-flight HTTP requests\n# TYPE http_active_requests gauge\nhttp_active_requests %d\n\n", t.ActiveRequests.Load())
	fmt.Fprintf(&sb, "# HELP http_duration_sum_ms Total request processing time in milliseconds\n# TYPE http_duration_sum_ms counter\nhttp_duration_sum_ms %d\n\n", t.DurationSumMs.Load())

	t.writeHistogramPrometheus(&sb, escapedSvc)
	t.writeRoutePrometheus(&sb, escapedSvc)
	if t.runtimeMetrics {
		writeRuntimePrometheus(&sb)
	}
	return sb.String()
}

func (t *MetricsTracker) writeHistogramPrometheus(sb *strings.Builder, escapedSvc string) {
	sb.WriteString("# HELP http_request_duration_seconds HTTP request duration distribution in seconds\n")
	sb.WriteString("# TYPE http_request_duration_seconds histogram\n")
	counts := t.loadHistogramCounts()
	for i, le := range defaultDurationBucketLabels {
		fmt.Fprintf(sb, "http_request_duration_seconds_bucket{service=\"%s\",le=\"%s\"} %d\n", escapedSvc, le, counts[i])
	}
	totalObs := counts[len(defaultDurationBuckets)]
	fmt.Fprintf(sb, "http_request_duration_seconds_bucket{service=\"%s\",le=\"+Inf\"} %d\n", escapedSvc, totalObs)
	fmt.Fprintf(sb, "http_request_duration_seconds_sum{service=\"%s\"} %g\n",
		escapedSvc, float64(t.durationSumNs.Load())/float64(time.Second))
	fmt.Fprintf(sb, "http_request_duration_seconds_count{service=\"%s\"} %d\n", escapedSvc, totalObs)
}

func (t *MetricsTracker) writeRoutePrometheus(sb *strings.Builder, escapedSvc string) {
	routes := sortedRouteCounts(&t.routeCounts)
	if len(routes) == 0 {
		return
	}
	sb.WriteByte('\n')
	sb.WriteString("# HELP http_route_requests_total Total number of HTTP requests partitioned by route\n")
	sb.WriteString("# TYPE http_route_requests_total counter\n")
	for _, entry := range routes {
		fmt.Fprintf(sb, "http_route_requests_total{service=\"%s\",route=\"%s\"} %d\n",
			escapedSvc, promLabelEscaper.Replace(entry.route), entry.count)
	}
}

func writeRuntimePrometheus(sb *strings.Builder) {
	sb.WriteByte('\n')
	sb.WriteString("# HELP go_goroutines Number of goroutines that currently exist.\n")
	sb.WriteString("# TYPE go_goroutines gauge\n")
	fmt.Fprintf(sb, "go_goroutines %d\n\n", runtime.NumGoroutine())
	sb.WriteString("# HELP go_memstats_alloc_bytes Number of bytes allocated and still in use.\n")
	sb.WriteString("# TYPE go_memstats_alloc_bytes gauge\n")
	fmt.Fprintf(sb, "go_memstats_alloc_bytes %d\n", readHeapAllocBytes())
}

type statusCount struct {
	code  int
	count uint64
}

func sortedStatusCounts(m *sync.Map) []statusCount {
	var out []statusCount
	m.Range(func(key, val any) bool {
		out = append(out, statusCount{
			code:  key.(int),
			count: val.(*atomic.Uint64).Load(),
		})
		return true
	})
	slices.SortFunc(out, func(a, b statusCount) int {
		return cmp.Compare(a.code, b.code)
	})
	return out
}

type routeCount struct {
	route string
	count uint64
}

func sortedRouteCounts(m *sync.Map) []routeCount {
	var out []routeCount
	m.Range(func(key, val any) bool {
		out = append(out, routeCount{
			route: key.(string),
			count: val.(*atomic.Uint64).Load(),
		})
		return true
	})
	slices.SortFunc(out, func(a, b routeCount) int {
		return cmp.Compare(a.route, b.route)
	})
	return out
}
