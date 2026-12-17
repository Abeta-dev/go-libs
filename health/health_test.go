// SPDX-License-Identifier: MIT

package health_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abeta-dev/go-libs/health"
)

func TestLivenessHandler_AlwaysReturns200(t *testing.T) {
	r := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	health.LivenessHandler(w, r)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"status":"ok"`)
}

func TestReadinessHandler_ReturnsRuntimeInfo(t *testing.T) {
	r := httptest.NewRequest("GET", "/ready", nil)
	w := httptest.NewRecorder()
	health.ReadinessHandler(w, r)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "go_version")
}

func TestService_AllCheckersPass_Returns200(t *testing.T) {
	svc := health.New(
		health.WithStartTime(time.Now().Add(-10*time.Second)),
		health.WithChecker("db", func(_ context.Context) error { return nil }),
		health.WithRuntimeInfo(),
	)

	r := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	svc.Handler(w, r)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp health.Response
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "healthy", resp.Status)
	assert.Equal(t, "pass", resp.Checks["db"].Status)
	assert.NotEmpty(t, resp.Uptime)
	assert.NotNil(t, resp.Runtime)
}

func TestService_FailingChecker_Returns503(t *testing.T) {
	svc := health.New(
		health.WithChecker("cache", func(_ context.Context) error {
			return errors.New("connection refused")
		}),
	)

	r := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	svc.Handler(w, r)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	var resp health.Response
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "degraded", resp.Status)
	assert.Equal(t, "fail", resp.Checks["cache"].Status)
	assert.Contains(t, resp.Checks["cache"].Message, "connection refused")
}

func TestService_NoCheckers_Returns200(t *testing.T) {
	svc := health.New()
	r := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	svc.Handler(w, r)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestService_CacheControlHeaderSet(t *testing.T) {
	r := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	health.LivenessHandler(w, r)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}

func TestService_BuildInfoMetadataTimeoutRedactErrorsAndHead(t *testing.T) {
	t.Run("build_info_metadata_clone_and_redact_errors", func(t *testing.T) {
		meta := map[string]any{"region": "ap-south-1"}
		svc := health.New(
			nil,
			health.WithBuildInfo(health.BuildInfo{
				Version:   "v1.2.3",
				Commit:    "abcdef0",
				BuildTime: "2026-12-17T00:00:00Z",
			}),
			health.WithMetadata(meta),
			health.WithRedactErrors(true),
			health.WithChecker("db", func(_ context.Context) error {
				return errors.New("secret-dsn-password-leak")
			}),
		)
		// Mutating caller map after New must not mutate stored metadata.
		meta["region"] = "mutated"

		rec := httptest.NewRecorder()
		svc.Handler(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.NotContains(t, rec.Body.String(), "secret-dsn-password-leak")

		var resp health.Response
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		require.NotNil(t, resp.Build)
		assert.Equal(t, "v1.2.3", resp.Build.Version)
		assert.Equal(t, "abcdef0", resp.Build.Commit)
		assert.Equal(t, "ap-south-1", resp.Metadata["region"])
		assert.Equal(t, "fail", resp.Checks["db"].Status)
		assert.Empty(t, resp.Checks["db"].Message)
	})

	t.Run("custom_timeout_cancels_slow_checker", func(t *testing.T) {
		svc := health.New(
			health.WithTimeout(20*time.Millisecond),
			health.WithChecker("slow", func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}),
		)
		rec := httptest.NewRecorder()
		svc.Handler(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Contains(t, rec.Body.String(), "context deadline exceeded")
	})

	t.Run("zero_timeout_on_struct_literal_falls_back_to_default", func(t *testing.T) {
		svc := &health.Service{}
		rec := httptest.NewRecorder()
		svc.Handler(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("head_requests_write_headers_and_zero_body", func(t *testing.T) {
		svc := health.New(health.WithChecker("ok", func(_ context.Context) error { return nil }))

		recSvc := httptest.NewRecorder()
		svc.Handler(recSvc, httptest.NewRequest(http.MethodHead, "/readyz", nil))
		assert.Equal(t, http.StatusOK, recSvc.Code)
		assert.Equal(t, "no-store", recSvc.Header().Get("Cache-Control"))
		assert.Equal(t, 0, recSvc.Body.Len())

		recLive := httptest.NewRecorder()
		health.LivenessHandler(recLive, httptest.NewRequest(http.MethodHead, "/healthz", nil))
		assert.Equal(t, http.StatusOK, recLive.Code)
		assert.Equal(t, 0, recLive.Body.Len())

		recReady := httptest.NewRecorder()
		health.ReadinessHandler(recReady, httptest.NewRequest(http.MethodHead, "/ready", nil))
		assert.Equal(t, http.StatusOK, recReady.Code)
		assert.Equal(t, 0, recReady.Body.Len())
	})

	t.Run("nil_and_panicking_checkers_do_not_crash_process", func(t *testing.T) {
		svc := health.New(
			health.WithChecker("nil_chk", nil),
			health.WithChecker("panic_chk", func(_ context.Context) error {
				panic("unexpected driver panic")
			}),
			health.WithChecker("ok_chk", func(_ context.Context) error { return nil }),
		)
		rec := httptest.NewRecorder()
		svc.Handler(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

		var resp health.Response
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.Equal(t, "degraded", resp.Status)
		assert.Equal(t, "fail", resp.Checks["nil_chk"].Status)
		assert.Equal(t, "fail", resp.Checks["panic_chk"].Status)
		assert.Contains(t, resp.Checks["panic_chk"].Message, "panicked")
		assert.Equal(t, "pass", resp.Checks["ok_chk"].Status)
	})

	t.Run("hung_checker_ignoring_context_respects_timeout_and_redacts", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)

		svc := health.New(
			health.WithTimeout(25*time.Millisecond),
			health.WithRedactErrors(true),
			health.WithChecker("hung", func(_ context.Context) error {
				<-release
				return nil
			}),
			health.WithChecker("fast", func(_ context.Context) error { return nil }),
		)

		start := time.Now()
		rec := httptest.NewRecorder()
		svc.Handler(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		elapsed := time.Since(start)

		assert.Less(t, elapsed, time.Second, "Handler must not block indefinitely on hung checker")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

		var resp health.Response
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
		assert.Equal(t, "fail", resp.Checks["hung"].Status)
		assert.Empty(t, resp.Checks["hung"].Message)
		assert.Equal(t, "pass", resp.Checks["fast"].Status)
	})
}
