// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"encoding/json"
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
}
