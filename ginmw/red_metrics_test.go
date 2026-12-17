// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/gin-gonic/gin"
)

func TestREDMetrics_Tracking(t *testing.T) {
	tracker := &ginmw.MetricsTracker{}
	r := gin.New()
	r.Use(ginmw.REDMetrics(tracker))

	r.GET("/ok", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.GET("/bad", func(c *gin.Context) {
		c.String(http.StatusBadRequest, "bad")
	})
	r.GET("/err", func(c *gin.Context) {
		c.String(http.StatusInternalServerError, "err")
	})
	r.GET("/metrics", ginmw.MetricsEndpoint(tracker))

	// Send requests
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ok", nil))

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/bad", nil))

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/err", nil))

	if tracker.RequestsTotal.Load() != 3 {
		t.Fatalf("expected 3 total requests, got: %d", tracker.RequestsTotal.Load())
	}
	if tracker.Status2xx.Load() != 1 {
		t.Fatalf("expected 1 2xx request, got: %d", tracker.Status2xx.Load())
	}
	if tracker.Status4xx.Load() != 1 {
		t.Fatalf("expected 1 4xx request, got: %d", tracker.Status4xx.Load())
	}
	if tracker.Status5xx.Load() != 1 {
		t.Fatalf("expected 1 5xx request, got: %d", tracker.Status5xx.Load())
	}
	if tracker.ErrorsTotal.Load() != 2 {
		t.Fatalf("expected 2 total errors, got: %d", tracker.ErrorsTotal.Load())
	}

	// Test Prometheus text exposition
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from /metrics, got: %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "http_requests_total") || !strings.Contains(body, "app_uptime_seconds") {
		t.Fatalf("expected prometheus metrics format, got: %s", body)
	}

	// Test JSON exposition
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics?format=json", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from /metrics?format=json, got: %d", w.Code)
	}
	var jsonResp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &jsonResp); err != nil {
		t.Fatalf("failed to decode JSON metrics: %v", err)
	}
	if _, ok := jsonResp["http_requests_total"]; !ok {
		t.Fatalf("missing http_requests_total in JSON: %+v", jsonResp)
	}
}

func TestREDMetrics_WithServiceNameAndCanonicalSLI(t *testing.T) {
	tracker := ginmw.NewMetricsTracker(nil, ginmw.WithServiceName("billing-api"))
	r := gin.New()
	r.Use(ginmw.REDMetrics(tracker))
	r.GET("/ok", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/notfound", func(c *gin.Context) { c.Status(http.StatusNotFound) })
	r.GET("/metrics", ginmw.MetricsEndpoint(tracker))

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/notfound", nil))

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := w.Body.String()

	for _, want := range []string{
		`http_requests_total 4`,
		`http_requests_total{service="billing-api",status="200"} 2`,
		`http_requests_total{service="billing-api",status="404"} 1`,
		`http_request_duration_seconds_bucket{service="billing-api",le="0.005"}`,
		`http_request_duration_seconds_bucket{service="billing-api",le="+Inf"} 3`,
		`http_request_duration_seconds_sum{service="billing-api"}`,
		`http_request_duration_seconds_count{service="billing-api"} 3`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in Prometheus output:\n%s", want, body)
		}
	}
	if strings.Contains(body, "go_goroutines") {
		t.Fatalf("expected go_goroutines to be omitted without WithRuntimeMetrics:\n%s", body)
	}
}

func TestREDMetrics_RuntimeMetricsAndSnapshot(t *testing.T) {
	tracker := ginmw.NewMetricsTracker(
		ginmw.WithServiceName("edge-gateway"),
		ginmw.WithRuntimeMetrics(),
	)

	// Empty tracker snapshot & quantile edge cases.
	empty := tracker.Snapshot()
	if empty.ServiceName != "edge-gateway" || empty.TotalRequests != 0 || empty.ErrorRate != 0 || empty.LatencyP50Ms != 0 {
		t.Fatalf("unexpected empty snapshot: %+v", empty)
	}
	if tracker.Quantile(0) != 0 || tracker.Quantile(-0.5) != 0 || tracker.Quantile(math.NaN()) != 0 || tracker.Quantile(0.95) != 0 {
		t.Fatal("expected 0 quantile for empty tracker / non-positive / NaN q")
	}

	r := gin.New()
	r.Use(ginmw.REDMetrics(tracker))
	r.GET("/ok", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/err", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })
	r.GET("/metrics", ginmw.MetricsEndpoint(tracker))

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ok", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/err", nil))

	snap := tracker.Snapshot()
	if snap.TotalRequests != 2 || snap.ErrorRequests != 1 || snap.ErrorRate != 0.5 {
		t.Fatalf("unexpected snapshot totals: %+v", snap)
	}
	if snap.StatusCounts[http.StatusOK] != 1 || snap.StatusCounts[http.StatusInternalServerError] != 1 {
		t.Fatalf("unexpected status counts: %+v", snap.StatusCounts)
	}
	if snap.LatencyP50Ms <= 0 || snap.LatencyP95Ms < snap.LatencyP50Ms || snap.LatencyP99Ms < snap.LatencyP95Ms {
		t.Fatalf("expected non-decreasing positive quantiles: p50=%v p95=%v p99=%v",
			snap.LatencyP50Ms, snap.LatencyP95Ms, snap.LatencyP99Ms)
	}

	// Prometheus text exposition includes runtime metrics.
	wProm := httptest.NewRecorder()
	r.ServeHTTP(wProm, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	promBody := wProm.Body.String()
	for _, want := range []string{
		"# TYPE go_goroutines gauge",
		"go_goroutines ",
		"# TYPE go_memstats_alloc_bytes gauge",
		"go_memstats_alloc_bytes ",
	} {
		if !strings.Contains(promBody, want) {
			t.Fatalf("expected %q in Prometheus output:\n%s", want, promBody)
		}
	}

	// JSON exposition includes runtime metrics.
	wJSON := httptest.NewRecorder()
	r.ServeHTTP(wJSON, httptest.NewRequest(http.MethodGet, "/metrics?format=json", nil))
	var jsonResp map[string]any
	if err := json.Unmarshal(wJSON.Body.Bytes(), &jsonResp); err != nil {
		t.Fatalf("failed to decode JSON metrics: %v", err)
	}
	if _, ok := jsonResp["go_goroutines"]; !ok {
		t.Fatalf("missing go_goroutines in JSON: %+v", jsonResp)
	}
	if _, ok := jsonResp["go_memstats_alloc_bytes"]; !ok {
		t.Fatalf("missing go_memstats_alloc_bytes in JSON: %+v", jsonResp)
	}
}

func TestREDMetrics_SkipFuncAndRouteResolver(t *testing.T) {
	tracker := ginmw.NewMetricsTracker(
		ginmw.WithServiceName("orders-gin"),
		ginmw.WithSkipFunc(func(r *http.Request) bool { return r.URL.Path == "/healthz" }),
		ginmw.WithMetricsRouteResolver(func(r *http.Request) string { return r.URL.Path }),
	)
	r := gin.New()
	r.Use(ginmw.REDMetrics(tracker))
	r.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/orders", func(c *gin.Context) { c.Status(http.StatusOK) })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/orders", nil))

	snap := tracker.Snapshot()
	if snap.TotalRequests != 1 || snap.RouteCounts["/orders"] != 1 {
		t.Fatalf("expected skip + route tracking, got %+v", snap)
	}
}

func TestREDMetrics_PanicBeforeWriteRecords500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tracker := ginmw.NewMetricsTracker()
	r := gin.New()
	r.Use(ginmw.REDMetrics(tracker))
	r.GET("/boom", func(_ *gin.Context) {
		panic("handler-crash")
	})

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
	}()
	if recovered != "handler-crash" {
		t.Fatalf("expected panic propagation, got %v", recovered)
	}
	if tracker.Status5xx.Load() != 1 || tracker.ErrorsTotal.Load() != 1 || tracker.Status2xx.Load() != 0 {
		t.Fatalf("expected panic recorded as 500 error, got 5xx=%d errs=%d 2xx=%d",
			tracker.Status5xx.Load(), tracker.ErrorsTotal.Load(), tracker.Status2xx.Load())
	}
}

func ExampleMetricsTracker_Snapshot() {
	gin.SetMode(gin.TestMode)
	tracker := ginmw.NewMetricsTracker(
		ginmw.WithServiceName("orders-api"),
		ginmw.WithRuntimeMetrics(),
	)
	r := gin.New()
	r.Use(ginmw.REDMetrics(tracker))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ping", nil))
	snap := tracker.Snapshot()
	fmt.Printf("service=%s total=%d errors=%d\n", snap.ServiceName, snap.TotalRequests, snap.ErrorRequests)
	// Output:
	// service=orders-api total=1 errors=0
}
