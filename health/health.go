// SPDX-License-Identifier: MIT

// Package health provides a generic, zero-dependency HTTP health check handler
// for Go microservices. It exposes liveness, readiness, and a detailed system
// info endpoint that any service can embed.
//
// Usage:
//
//	import "github.com/abeta-dev/go-libs/health"
//
//	// Minimal — liveness only
//	router.Get("/health", health.LivenessHandler)
//
//	// Full detail — with custom checkers, build info, and error redaction
//	checker := health.New(
//	     health.WithStartTime(startTime),
//	     health.WithBuildInfo(health.BuildInfo{Version: "1.0.0", Commit: "abc123"}),
//	     health.WithTimeout(3 * time.Second),
//	     health.WithRedactErrors(true),
//	     health.WithChecker("database", dbChecker),
//	)
//	router.Get("/health", checker.Handler)
package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"runtime"
	"runtime/metrics"
	"time"
)

const defaultCheckTimeout = 5 * time.Second

// ── Response shapes ────────────────────────────────────────────────────────────

// BuildInfo exposes static service version and build metadata in health responses.
type BuildInfo struct {
	Version   string `json:"version,omitempty"`
	Commit    string `json:"commit,omitempty"`
	BuildTime string `json:"build_time,omitempty"`
}

// Response is the standard health check JSON payload.
type Response struct {
	Status    string                 `json:"status"` // "healthy" | "degraded" | "unhealthy"
	Timestamp time.Time              `json:"timestamp"`
	Uptime    string                 `json:"uptime,omitempty"`
	Build     *BuildInfo             `json:"build,omitempty"`
	Metadata  map[string]any         `json:"metadata,omitempty"`
	Checks    map[string]CheckResult `json:"checks,omitempty"`
	Runtime   *RuntimeInfo           `json:"runtime,omitempty"`
}

// CheckResult represents the result of one named dependency check.
type CheckResult struct {
	Status  string `json:"status"` // "pass" | "fail"
	Message string `json:"message,omitempty"`
}

// RuntimeInfo exposes Go runtime statistics.
type RuntimeInfo struct {
	GoVersion  string `json:"go_version"`
	Goroutines int    `json:"goroutines"`
	NumCPU     int    `json:"num_cpu"`
	AllocMB    uint64 `json:"mem_alloc_mb"`
	SysMB      uint64 `json:"mem_sys_mb"`
	GCRuns     uint32 `json:"gc_runs"`
}

// ── Checker interface ──────────────────────────────────────────────────────────

// Checker is implemented by any dependency that can report its health.
// func checkDB(ctx context.Context) error { return pool.Ping(ctx) }
type Checker func(ctx context.Context) error

// ── Checker configuration ──────────────────────────────────────────────────────

// Service is the main health service with pluggable dependency checkers.
type Service struct {
	startTime    time.Time
	checkers     map[string]Checker
	withRuntime  bool
	buildInfo    *BuildInfo
	metadata     map[string]any
	timeout      time.Duration
	redactErrors bool
}

// Option configures a Service.
type Option func(*Service)

// WithStartTime records the service start time for uptime calculation.
func WithStartTime(t time.Time) Option {
	return func(s *Service) { s.startTime = t }
}

// WithChecker registers a named dependency health checker.
// Multiple checkers can be registered; all run in parallel.
func WithChecker(name string, fn Checker) Option {
	return func(s *Service) { s.checkers[name] = fn }
}

// WithRuntimeInfo includes Go runtime statistics in the response.
func WithRuntimeInfo() Option {
	return func(s *Service) { s.withRuntime = true }
}

// WithBuildInfo attaches static service build metadata (version, commit, build time)
// to responses emitted by Service.Handler. Empty BuildInfo values are ignored.
func WithBuildInfo(info BuildInfo) Option {
	return func(s *Service) {
		if info != (BuildInfo{}) {
			cp := info
			s.buildInfo = &cp
		}
	}
}

// WithMetadata attaches a defensive shallow copy of custom key-value metadata
// to responses emitted by Service.Handler.
func WithMetadata(meta map[string]any) Option {
	return func(s *Service) {
		if len(meta) > 0 {
			s.metadata = maps.Clone(meta)
		}
	}
}

// WithTimeout overrides the per-request deadline applied when running dependency
// checkers. Non-positive durations are ignored (defaulting to 5 seconds).
func WithTimeout(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.timeout = d
		}
	}
}

// WithRedactErrors omits raw checker error strings from CheckResult.Message when
// redact is true, preventing internal topology or credential leakage on
// unauthenticated readiness probes.
func WithRedactErrors(redact bool) Option {
	return func(s *Service) { s.redactErrors = redact }
}

// New creates a configured health Service.
func New(opts ...Option) *Service {
	svc := &Service{
		startTime: time.Now(),
		checkers:  make(map[string]Checker),
		timeout:   defaultCheckTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
}

// Handler is an http.HandlerFunc that returns the full health response.
// Returns 200 if all checks pass, 503 if any fail. For HEAD requests, all checks
// execute and status/headers are written with zero response body.
func (s *Service) Handler(w http.ResponseWriter, r *http.Request) {
	timeout := s.timeout
	if timeout <= 0 {
		timeout = defaultCheckTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	checks, allPass := s.runCheckers(ctx)

	status := http.StatusOK
	respStatus := "healthy"
	if !allPass {
		status = http.StatusServiceUnavailable
		respStatus = "degraded"
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}

	resp := Response{
		Status:    respStatus,
		Timestamp: time.Now().UTC(),
		Checks:    checks,
	}
	if !s.startTime.IsZero() {
		resp.Uptime = time.Since(s.startTime).Round(time.Second).String()
	}
	if s.buildInfo != nil {
		cp := *s.buildInfo
		resp.Build = &cp
	}
	if len(s.metadata) > 0 {
		resp.Metadata = maps.Clone(s.metadata)
	}
	if s.withRuntime {
		resp.Runtime = getRuntimeInfo()
	}

	_ = json.NewEncoder(w).Encode(resp)
}

func invokeChecker(ctx context.Context, fn Checker) (err error) {
	if fn == nil {
		return errors.New("health: nil checker")
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("health: checker panicked: %v", rec)
		}
	}()
	return fn(ctx)
}

func (s *Service) failResult(err error) CheckResult {
	msg := err.Error()
	if s.redactErrors {
		msg = ""
	}
	return CheckResult{Status: "fail", Message: msg}
}

func (s *Service) runCheckers(ctx context.Context) (map[string]CheckResult, bool) {
	if len(s.checkers) == 0 {
		return map[string]CheckResult{}, true
	}

	type checkOutput struct {
		name string
		res  CheckResult
		pass bool
	}

	resultsChan := make(chan checkOutput, len(s.checkers))
	for name, fn := range s.checkers {
		go func(checkName string, checkFn Checker) {
			if err := invokeChecker(ctx, checkFn); err != nil {
				resultsChan <- checkOutput{name: checkName, res: s.failResult(err), pass: false}
				return
			}
			resultsChan <- checkOutput{name: checkName, res: CheckResult{Status: "pass"}, pass: true}
		}(name, fn)
	}

	checks := make(map[string]CheckResult, len(s.checkers))
	allPass := true
	for range len(s.checkers) {
		select {
		case out := <-resultsChan:
			checks[out.name] = out.res
			if !out.pass {
				allPass = false
			}
		case <-ctx.Done():
			for name := range s.checkers {
				if _, done := checks[name]; !done {
					checks[name] = s.failResult(ctx.Err())
					allPass = false
				}
			}
			return checks, allPass
		}
	}
	return checks, allPass
}

// ── Standalone handlers ────────────────────────────────────────────────────────

// LivenessHandler returns 200 OK with {"status":"ok"} — no dependency checks.
// Kubernetes liveness probes should point here. It NEVER returns 503.
// HEAD requests write headers and status 200 with zero body.
func LivenessHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// ReadinessHandler returns 200 OK with runtime stats. No dependency checks.
// Use as a readiness probe before registering with load balancers.
// HEAD requests write headers and status 200 with zero body.
func ReadinessHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	resp := Response{
		Status:    "ready",
		Timestamp: time.Now().UTC(),
		Runtime:   getRuntimeInfo(),
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func sampleUint64(s metrics.Sample) uint64 {
	if s.Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s.Value.Uint64()
}

func getRuntimeInfo() *RuntimeInfo {
	samples := [3]metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples[:])
	gcTotal := sampleUint64(samples[2])
	// #nosec G115 -- clamped to math.MaxUint32 before conversion.
	gcRuns := uint32(min(gcTotal, math.MaxUint32))
	return &RuntimeInfo{
		GoVersion:  runtime.Version(),
		Goroutines: runtime.NumGoroutine(),
		NumCPU:     runtime.NumCPU(),
		AllocMB:    sampleUint64(samples[0]) / 1024 / 1024,
		SysMB:      sampleUint64(samples[1]) / 1024 / 1024,
		GCRuns:     gcRuns,
	}
}
