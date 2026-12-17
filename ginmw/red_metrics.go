// SPDX-License-Identifier: MIT

package ginmw

import (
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

	"github.com/gin-gonic/gin"
)

var (
	processStartTime            = time.Now()
	defaultDurationBuckets      = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0}
	defaultDurationBucketLabels = [...]string{"0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5", "10"}
	promLabelEscaper            = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)
)

const defaultServiceName = "default"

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
// go_memstats_alloc_bytes) in MetricsEndpoint output.
func WithRuntimeMetrics() MetricsOption {
	return func(t *MetricsTracker) {
		t.runtimeMetrics = true
	}
}

// MetricsSnapshot captures a point-in-time read of HTTP RED metrics, error rate,
// interpolated latency quantiles (in milliseconds), in-flight count, and per-status totals.
type MetricsSnapshot struct {
	ServiceName   string         `json:"service_name"`
	UptimeSeconds int64          `json:"uptime_seconds"`
	TotalRequests uint64         `json:"total_requests"`
	ErrorRequests uint64         `json:"error_requests"`
	ErrorRate     float64        `json:"error_rate"`
	LatencyP50Ms  float64        `json:"latency_p50_ms"`
	LatencyP95Ms  float64        `json:"latency_p95_ms"`
	LatencyP99Ms  float64        `json:"latency_p99_ms"`
	InFlight      int64          `json:"in_flight"`
	StatusCounts  map[int]uint64 `json:"status_counts"`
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
	durationBuckets [len(defaultDurationBuckets) + 1]atomic.Uint64
	durationSumNs   atomic.Int64
	statusCounts    sync.Map // map[int]*atomic.Uint64
}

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

func readHeapAllocBytes() uint64 {
	samples := [1]metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples[:])
	return samples[0].Value.Uint64()
}

// Quantile estimates the q-th latency quantile in seconds using Prometheus-style
// linear bucket interpolation across the canonical latency histogram buckets.
// Returns 0 when no observations have been recorded or when q <= 0 or NaN.
// Values of q > 1 are clamped to 1.
func (t *MetricsTracker) Quantile(q float64) float64 {
	return quantileFromCounts(t.loadHistogramCounts(), q)
}

// Snapshot returns a point-in-time summary of RED metrics, error rate,
// interpolated latency quantiles (in milliseconds), in-flight count, and status counts.
// All three latency quantiles are interpolated from a single histogram read so
// p50 <= p95 <= p99 is preserved under concurrent traffic.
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
	}
}

func (t *MetricsTracker) recordObservation(status int, elapsed time.Duration) {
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

func escapePromLabel(v string) string {
	return promLabelEscaper.Replace(v)
}

// DefaultMetrics is the package-level default metrics tracker.
var DefaultMetrics = &MetricsTracker{}

// REDMetrics returns a Gin middleware that records Rate, Errors, and Duration (RED) metrics.
func REDMetrics(tracker ...*MetricsTracker) gin.HandlerFunc {
	t := DefaultMetrics
	if len(tracker) > 0 && tracker[0] != nil {
		t = tracker[0]
	}

	return func(c *gin.Context) {
		start := time.Now()
		t.RequestsTotal.Add(1)
		t.ActiveRequests.Add(1)

		defer func() {
			t.ActiveRequests.Add(-1)
			elapsed := time.Since(start)

			status := c.Writer.Status()
			t.recordObservation(status, elapsed)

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
		}()

		c.Next()
	}
}

// MetricsEndpoint returns a Gin handler serving OpenMetrics Prometheus text format or JSON.
// In Prometheus text format, canonical SLI series (`http_requests_total{service=...,status="..."}`
// and `http_request_duration_seconds_bucket`) are exposed alongside legacy aggregate metrics.
func MetricsEndpoint(tracker ...*MetricsTracker) gin.HandlerFunc {
	t := DefaultMetrics
	if len(tracker) > 0 && tracker[0] != nil {
		t = tracker[0]
	}

	return func(c *gin.Context) {
		accept := c.GetHeader("Accept")
		format := c.Query("format")
		uptime := int64(time.Since(processStartTime).Seconds())
		svc := t.resolvedServiceName()

		if strings.Contains(accept, "application/json") || format == "json" {
			payload := gin.H{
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
			c.JSON(http.StatusOK, payload)
			return
		}

		c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		c.String(http.StatusOK, formatPrometheusMetrics(t, svc, uptime))
	}
}

func formatPrometheusMetrics(t *MetricsTracker, svc string, uptime int64) string {
	escapedSvc := escapePromLabel(svc)
	var sb strings.Builder
	sb.Grow(2048)

	sb.WriteString("# HELP app_uptime_seconds Total service uptime in seconds\n")
	sb.WriteString("# TYPE app_uptime_seconds gauge\n")
	fmt.Fprintf(&sb, "app_uptime_seconds %d\n\n", uptime)

	sb.WriteString("# HELP http_requests_total Total number of HTTP requests processed\n")
	sb.WriteString("# TYPE http_requests_total counter\n")
	fmt.Fprintf(&sb, "http_requests_total %d\n", t.RequestsTotal.Load())
	for _, entry := range sortedStatusCounts(&t.statusCounts) {
		fmt.Fprintf(&sb, "http_requests_total{service=\"%s\",status=\"%d\"} %d\n",
			escapedSvc, entry.code, entry.count)
	}
	sb.WriteByte('\n')

	sb.WriteString("# HELP http_errors_total Total number of failed HTTP requests\n")
	sb.WriteString("# TYPE http_errors_total counter\n")
	fmt.Fprintf(&sb, "http_errors_total %d\n\n", t.ErrorsTotal.Load())

	sb.WriteString("# HELP http_status_total HTTP responses partitioned by status class\n")
	sb.WriteString("# TYPE http_status_total counter\n")
	fmt.Fprintf(&sb, "http_status_total{class=\"2xx\"} %d\n", t.Status2xx.Load())
	fmt.Fprintf(&sb, "http_status_total{class=\"4xx\"} %d\n", t.Status4xx.Load())
	fmt.Fprintf(&sb, "http_status_total{class=\"5xx\"} %d\n\n", t.Status5xx.Load())

	sb.WriteString("# HELP http_active_requests Current number of in-flight HTTP requests\n")
	sb.WriteString("# TYPE http_active_requests gauge\n")
	fmt.Fprintf(&sb, "http_active_requests %d\n\n", t.ActiveRequests.Load())

	sb.WriteString("# HELP http_duration_sum_ms Total request processing time in milliseconds\n")
	sb.WriteString("# TYPE http_duration_sum_ms counter\n")
	fmt.Fprintf(&sb, "http_duration_sum_ms %d\n\n", t.DurationSumMs.Load())

	sb.WriteString("# HELP http_request_duration_seconds HTTP request duration distribution in seconds\n")
	sb.WriteString("# TYPE http_request_duration_seconds histogram\n")
	counts := t.loadHistogramCounts()
	for i, le := range defaultDurationBucketLabels {
		fmt.Fprintf(&sb, "http_request_duration_seconds_bucket{service=\"%s\",le=\"%s\"} %d\n",
			escapedSvc, le, counts[i])
	}
	totalObs := counts[len(defaultDurationBuckets)]
	fmt.Fprintf(&sb, "http_request_duration_seconds_bucket{service=\"%s\",le=\"+Inf\"} %d\n", escapedSvc, totalObs)
	fmt.Fprintf(&sb, "http_request_duration_seconds_sum{service=\"%s\"} %g\n",
		escapedSvc, float64(t.durationSumNs.Load())/float64(time.Second))
	fmt.Fprintf(&sb, "http_request_duration_seconds_count{service=\"%s\"} %d\n", escapedSvc, totalObs)

	if t.runtimeMetrics {
		sb.WriteByte('\n')
		sb.WriteString("# HELP go_goroutines Number of goroutines that currently exist.\n")
		sb.WriteString("# TYPE go_goroutines gauge\n")
		fmt.Fprintf(&sb, "go_goroutines %d\n\n", runtime.NumGoroutine())
		sb.WriteString("# HELP go_memstats_alloc_bytes Number of bytes allocated and still in use.\n")
		sb.WriteString("# TYPE go_memstats_alloc_bytes gauge\n")
		fmt.Fprintf(&sb, "go_memstats_alloc_bytes %d\n", readHeapAllocBytes())
	}

	return sb.String()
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
		return a.code - b.code
	})
	return out
}
