// SPDX-License-Identifier: MIT

package ginmw

import (
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/gin-gonic/gin"
)

// MetricsOption configures a MetricsTracker created with NewMetricsTracker.
type MetricsOption = httpmw.MetricsOption

// MetricsSnapshot captures a point-in-time read of HTTP RED metrics, error rate,
// interpolated latency quantiles (in milliseconds), in-flight count, per-status
// totals, and optional per-route request totals.
type MetricsSnapshot = httpmw.MetricsSnapshot

// MetricsTracker holds thread-safe counters, gauges, and latency histogram buckets
// for HTTP request processing. Its zero value is ready for immediate use.
type MetricsTracker = httpmw.MetricsTracker

// DefaultMetrics is the package-level default metrics tracker.
var DefaultMetrics = &MetricsTracker{}

// NewMetricsTracker allocates a MetricsTracker configured with opts.
func NewMetricsTracker(opts ...MetricsOption) *MetricsTracker {
	return httpmw.NewMetricsTracker(opts...)
}

// WithServiceName sets the Prometheus "service" label emitted on canonical SLI
// metrics (http_requests_total and http_request_duration_seconds_*).
func WithServiceName(name string) MetricsOption {
	return httpmw.WithServiceName(name)
}

// WithRuntimeMetrics enables emitting Go runtime gauges (go_goroutines and
// go_memstats_alloc_bytes) in MetricsEndpoint output.
func WithRuntimeMetrics() MetricsOption {
	return httpmw.WithRuntimeMetrics()
}

// WithSkipFunc configures a predicate that excludes matching requests (for example,
// health probes, /metrics scrapes, or SSE streams) from RED metrics tracking.
func WithSkipFunc(fn func(*http.Request) bool) MetricsOption {
	return httpmw.WithSkipFunc(fn)
}

// WithMetricsRouteResolver configures a low-cardinality route template resolver
// used to record per-route request totals.
func WithMetricsRouteResolver(fn func(*http.Request) string) MetricsOption {
	return httpmw.WithMetricsRouteResolver(fn)
}

// REDMetrics returns a Gin middleware that records Rate, Errors, and Duration (RED) metrics.
func REDMetrics(tracker ...*MetricsTracker) gin.HandlerFunc {
	t := DefaultMetrics
	if len(tracker) > 0 && tracker[0] != nil {
		t = tracker[0]
	}

	return func(c *gin.Context) {
		if t.ShouldSkip(c.Request) {
			c.Next()
			return
		}
		start := time.Now()
		t.RequestsTotal.Add(1)
		t.ActiveRequests.Add(1)

		panicked := true
		defer func() {
			status := c.Writer.Status()
			if panicked && !c.Writer.Written() {
				status = http.StatusInternalServerError
			}
			t.FinishRequest(c.Request, status, time.Since(start))
		}()

		c.Next()
		panicked = false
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
		t.WriteMetricsResponse(c.Writer, c.Request)
	}
}
