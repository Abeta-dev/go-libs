// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestLogger_StructuredLoggingAndRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	customLogger := slog.New(slog.NewJSONHandler(&buf, nil))

	r := gin.New()
	r.Use(ginmw.Logger(ginmw.WithLogger(customLogger)))
	r.GET("/items", func(c *gin.Context) {
		c.Set("request_id", "req-test-999")
		c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/items", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var logEntry map[string]any
	err := json.Unmarshal(buf.Bytes(), &logEntry)
	assert.NoError(t, err)

	assert.Equal(t, "HTTP request handled", logEntry["msg"])
	assert.Equal(t, "req-test-999", logEntry["request_id"])
	assert.Equal(t, "GET", logEntry["method"])
	assert.Equal(t, "/items", logEntry["path"])
	assert.Equal(t, float64(200), logEntry["status"])
	assert.NotEmpty(t, logEntry["client_ip"])
	assert.NotNil(t, logEntry["latency"])
}

func TestLogger_DefaultAndContextRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(ginmw.RequestID())
	r.Use(ginmw.Logger(nil))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set("X-Request-ID", "inbound-trace-123")
	w := httptest.NewRecorder()

	assert.NotPanics(t, func() {
		r.ServeHTTP(w, req)
	})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "inbound-trace-123", w.Header().Get("X-Request-ID"))
}

func TestLogger_MinStatusAndSlowThresholdFiltering(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	customLogger := slog.New(slog.NewJSONHandler(&buf, nil))

	r := gin.New()
	r.Use(ginmw.Logger(
		ginmw.WithLogger(customLogger),
		ginmw.WithMinStatus(http.StatusBadRequest),
		ginmw.WithSlowThreshold(15*time.Millisecond),
	))
	r.GET("/fast-ok", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/error", func(c *gin.Context) { c.Status(http.StatusBadRequest) })
	r.GET("/slow-ok", func(c *gin.Context) {
		time.Sleep(20 * time.Millisecond)
		c.Status(http.StatusOK)
	})

	// Fast 200 -> filtered out
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fast-ok", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, buf.String())

	// 400 -> logged via WithMinStatus
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/error", nil))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, buf.String(), "/error")

	// Slow 200 -> logged via WithSlowThreshold
	buf.Reset()
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/slow-ok", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, buf.String(), "/slow-ok")
}
