// SPDX-License-Identifier: MIT

package ginmw

import (
	"log/slog"
	"time"

	"github.com/abeta-dev/go-libs/logger"
	"github.com/abeta-dev/go-libs/requestid"
	"github.com/gin-gonic/gin"
)

// LoggerOption defines functional configuration for the Logger middleware.
type LoggerOption func(*loggerConfig)

type loggerConfig struct {
	logger        *slog.Logger
	minStatus     int
	slowThreshold time.Duration
}

// WithLogger sets a custom structured logger for the Logger middleware.
func WithLogger(l *slog.Logger) LoggerOption {
	return func(cfg *loggerConfig) {
		cfg.logger = l
	}
}

// WithMinStatus restricts access log emission to requests whose HTTP response
// status is greater than or equal to minStatus (unless WithSlowThreshold also
// triggers). Values <= 0 disable status filtering.
func WithMinStatus(minStatus int) LoggerOption {
	return func(cfg *loggerConfig) {
		cfg.minStatus = minStatus
	}
}

// WithSlowThreshold emits access logs for requests whose latency is greater than
// or equal to d. When combined with WithMinStatus, a request is logged if either
// status >= minStatus or latency >= d. Values <= 0 disable latency filtering.
func WithSlowThreshold(d time.Duration) LoggerOption {
	return func(cfg *loggerConfig) {
		cfg.slowThreshold = d
	}
}

func shouldLogRequest(cfg *loggerConfig, status int, latency time.Duration) bool {
	if cfg.minStatus <= 0 && cfg.slowThreshold <= 0 {
		return true
	}
	if cfg.minStatus > 0 && status >= cfg.minStatus {
		return true
	}
	if cfg.slowThreshold > 0 && latency >= cfg.slowThreshold {
		return true
	}
	return false
}

// Logger returns a Gin middleware that records structured access logs
// with request-ID correlation, method, path, status, latency, and client IP.
func Logger(opts ...LoggerOption) gin.HandlerFunc {
	cfg := &loggerConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	return func(c *gin.Context) {
		start := time.Now()

		baseLogger := cfg.logger
		if baseLogger == nil {
			baseLogger = logger.FromContext(c.Request.Context())
		}

		preReqID := c.GetString("request_id")
		if preReqID == "" {
			preReqID = requestid.FromContext(c.Request.Context())
		}
		if preReqID != "" {
			c.Request = c.Request.WithContext(
				logger.WithContext(c.Request.Context(), baseLogger.With(slog.String("request_id", preReqID))),
			)
		}

		c.Next()
		latency := time.Since(start)
		status := c.Writer.Status()

		if !shouldLogRequest(cfg, status, latency) {
			return
		}

		reqID := c.GetString("request_id")
		if reqID == "" {
			reqID = requestid.FromContext(c.Request.Context())
		}

		baseLogger.Info("HTTP request handled",
			slog.String("request_id", reqID),
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.Int("status", status),
			slog.Duration("latency", latency),
			slog.String("client_ip", c.ClientIP()),
		)
	}
}
