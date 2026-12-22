// SPDX-License-Identifier: MIT

package obsring

import (
	"cmp"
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

const (
	// DefaultMaxRoutes is the default maximum number of distinct routes tracked
	// individually before overflowing routes roll up into OverflowRoute.
	DefaultMaxRoutes = 128
	// DefaultRouteWindowSize is the default bounded latency sample window size
	// retained per tracked route for percentile computation.
	DefaultRouteWindowSize = 256
	// DefaultMaxEvents is the default maximum number of distinct event counter
	// keys tracked individually before overflowing keys roll up into OverflowEvent.
	DefaultMaxEvents = 128
	// OverflowRoute is the rollup route key used when maxRoutes is exceeded or
	// when a recorded route key is blank.
	OverflowRoute = "_other"
	// OverflowEvent is the rollup event key used when maxEvents is exceeded or
	// when a recorded event key is blank.
	OverflowEvent = "_other"
)

// RouteStats summarizes request counts, errors, and bounded-window latency
// percentiles (in milliseconds) for a single normalized route.
type RouteStats struct {
	Route     string  `json:"route"`
	Requests  uint64  `json:"requests"`
	Errors    uint64  `json:"errors"`
	ErrorRate float64 `json:"error_rate"`
	P50Ms     float64 `json:"p50_ms"`
	P95Ms     float64 `json:"p95_ms"`
	P99Ms     float64 `json:"p99_ms"`
	MaxMs     float64 `json:"max_ms"`
}

// RuntimeStats captures lock-free Go runtime telemetry via runtime/metrics
// without triggering Stop-The-World pauses.
type RuntimeStats struct {
	GoVersion  string `json:"go_version"`
	Goroutines int    `json:"goroutines"`
	NumCPU     int    `json:"num_cpu"`
	AllocBytes uint64 `json:"alloc_bytes"`
	SysBytes   uint64 `json:"sys_bytes"`
	NumGC      uint64 `json:"num_gc"`
}

// DiagnosticsSnapshot is a point-in-time snapshot of aggregate RED metrics,
// sorted per-route latency percentiles, named event counters, and runtime stats.
type DiagnosticsSnapshot struct {
	CapturedAt    time.Time         `json:"captured_at"`
	TotalRequests uint64            `json:"total_requests"`
	TotalErrors   uint64            `json:"total_errors"`
	ClientErrors  uint64            `json:"client_errors"`
	ServerErrors  uint64            `json:"server_errors"`
	InFlight      int64             `json:"in_flight"`
	Routes        []RouteStats      `json:"routes"`
	Events        map[string]uint64 `json:"events"`
	Runtime       RuntimeStats      `json:"runtime"`
}

type recorderConfig struct {
	maxRoutes       int
	routeWindowSize int
	maxEvents       int
	nowFn           func() time.Time
}

// Option configures a Recorder created by NewRecorder.
type Option func(*recorderConfig)

// WithMaxRoutes sets the maximum number of distinct routes tracked individually
// before overflowing routes roll up into OverflowRoute ("_other").
// Non-positive values are ignored.
func WithMaxRoutes(n int) Option {
	return func(c *recorderConfig) {
		if n > 0 {
			c.maxRoutes = n
		}
	}
}

// WithRouteWindowSize sets the bounded latency ring capacity per tracked route.
// Non-positive values are ignored.
func WithRouteWindowSize(n int) Option {
	return func(c *recorderConfig) {
		if n > 0 {
			c.routeWindowSize = n
		}
	}
}

// WithMaxEvents sets the maximum number of distinct event counter keys tracked
// individually before overflowing keys roll up into OverflowEvent ("_other").
// Non-positive values are ignored.
func WithMaxEvents(n int) Option {
	return func(c *recorderConfig) {
		if n > 0 {
			c.maxEvents = n
		}
	}
}

// WithClock overrides the clock used to timestamp snapshots and measure
// middleware durations. Nil functions are ignored.
func WithClock(fn func() time.Time) Option {
	return func(c *recorderConfig) {
		if fn != nil {
			c.nowFn = fn
		}
	}
}

type routeBucket struct {
	requests atomic.Uint64
	errors   atomic.Uint64
	samples  *Ring[float64]
}

type boundedEntry[V any] struct {
	key string
	val V
}

type boundedRegistry[V any] struct {
	mu       sync.RWMutex
	items    map[string]V
	tracked  int
	maxKeys  int
	overflow string
	factory  func() V
}

func newBoundedRegistry[V any](maxKeys int, overflow string, factory func() V) *boundedRegistry[V] {
	return &boundedRegistry[V]{
		items:    make(map[string]V),
		maxKeys:  maxKeys,
		overflow: overflow,
		factory:  factory,
	}
}

func (b *boundedRegistry[V]) getOrCreate(raw string) V {
	key := normalizeKey(raw, b.overflow)

	b.mu.RLock()
	if val, ok := b.items[key]; ok {
		b.mu.RUnlock()
		return val
	}
	if key != b.overflow && b.tracked >= b.maxKeys {
		if val, ok := b.items[b.overflow]; ok {
			b.mu.RUnlock()
			return val
		}
	}
	b.mu.RUnlock()

	b.mu.Lock()
	defer b.mu.Unlock()
	return b.getOrInsertLocked(key)
}

func (b *boundedRegistry[V]) getOrInsertLocked(key string) V {
	if val, ok := b.items[key]; ok {
		return val
	}
	if key != b.overflow && b.tracked >= b.maxKeys {
		key = b.overflow
		if val, ok := b.items[key]; ok {
			return val
		}
	}
	val := b.factory()
	b.items[key] = val
	if key != b.overflow {
		b.tracked++
	}
	return val
}

func (b *boundedRegistry[V]) entries() []boundedEntry[V] {
	b.mu.RLock()
	defer b.mu.RUnlock()

	out := make([]boundedEntry[V], 0, len(b.items))
	for k, v := range b.items {
		out = append(out, boundedEntry[V]{key: k, val: v})
	}
	return out
}

func (b *boundedRegistry[V]) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.items)
	b.tracked = 0
}

// Recorder tracks lock-free aggregate RED counters (total requests, 4xx/5xx
// errors, in-flight requests), bounded per-route latency rings for P50/P95/P99
// percentiles, and bounded named security/application event counters.
type Recorder struct {
	nowFn func() time.Time

	totalRequests atomic.Uint64
	status4xx     atomic.Uint64
	status5xx     atomic.Uint64
	inFlight      atomic.Int64

	routes *boundedRegistry[*routeBucket]
	events *boundedRegistry[*atomic.Uint64]
}

// NewRecorder creates a bounded RED metrics and latency percentile Recorder.
func NewRecorder(opts ...Option) *Recorder {
	cfg := recorderConfig{
		maxRoutes:       DefaultMaxRoutes,
		routeWindowSize: DefaultRouteWindowSize,
		maxEvents:       DefaultMaxEvents,
		nowFn:           defaultClock,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	winSize := cfg.routeWindowSize
	return &Recorder{
		nowFn: cfg.nowFn,
		routes: newBoundedRegistry(cfg.maxRoutes, OverflowRoute, func() *routeBucket {
			return &routeBucket{samples: NewRing[float64](winSize)}
		}),
		events: newBoundedRegistry(cfg.maxEvents, OverflowEvent, func() *atomic.Uint64 {
			return &atomic.Uint64{}
		}),
	}
}

// IncInFlight increments the in-flight request gauge.
func (r *Recorder) IncInFlight() {
	if r == nil {
		return
	}
	r.inFlight.Add(1)
}

// DecInFlight decrements the in-flight request gauge without ever underflowing below 0.
func (r *Recorder) DecInFlight() {
	if r == nil {
		return
	}
	for {
		cur := r.inFlight.Load()
		if cur <= 0 {
			return
		}
		if r.inFlight.CompareAndSwap(cur, cur-1) {
			return
		}
	}
}

// RecordRequest records one completed request's route, HTTP status code, and
// duration into aggregate atomic counters and the route's bounded latency ring.
// Status codes >= 400 increment error totals; negative durations are clamped to 0.
func (r *Recorder) RecordRequest(route string, statusCode int, duration time.Duration) {
	if r == nil || r.routes == nil {
		return
	}
	if duration < 0 {
		duration = 0
	}
	r.totalRequests.Add(1)

	isErr := false
	switch {
	case statusCode >= http.StatusInternalServerError:
		r.status5xx.Add(1)
		isErr = true
	case statusCode >= http.StatusBadRequest:
		r.status4xx.Add(1)
		isErr = true
	}

	bucket := r.routes.getOrCreate(route)
	bucket.requests.Add(1)
	if isErr {
		bucket.errors.Add(1)
	}
	bucket.samples.Push(float64(duration) / float64(time.Millisecond))
}

// IncrementEvent increments a named security or application event counter by 1.
// Distinct keys beyond maxEvents roll up into OverflowEvent ("_other").
func (r *Recorder) IncrementEvent(name string) {
	r.AddEvent(name, 1)
}

// AddEvent adds delta to a named event counter. Zero deltas and nil or
// uninitialized receivers are no-ops. Distinct keys beyond maxEvents roll up
// into OverflowEvent.
func (r *Recorder) AddEvent(name string, delta uint64) {
	if r == nil || r.events == nil || delta == 0 {
		return
	}
	counter := r.events.getOrCreate(name)
	counter.Add(delta)
}

// HTTPMiddleware returns standard net/http middleware that tracks in-flight
// count, captures response status codes (including 1xx safety and panic-as-500),
// resolves a bounded route label via routeResolver, and records latency.
// If routeResolver is nil, it uses req.Pattern and falls back to req.URL.Path.
func (r *Recorder) HTTPMiddleware(routeResolver func(*http.Request) string) func(http.Handler) http.Handler {
	if r == nil || r.routes == nil {
		return func(next http.Handler) http.Handler {
			if next == nil {
				return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
			}
			return next
		}
	}
	return func(next http.Handler) http.Handler {
		if next == nil {
			return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		}
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			start := r.nowFn()
			r.IncInFlight()
			sr := &statusRecorder{w: w, statusCode: http.StatusOK}
			panicked := true
			defer func() {
				r.DecInFlight()
				status := sr.statusCode
				if panicked && !sr.headerWritten {
					status = http.StatusInternalServerError
				}
				r.RecordRequest(resolveRoute(routeResolver, req), status, r.nowFn().Sub(start))
			}()
			next.ServeHTTP(sr, req)
			panicked = false
		})
	}
}

// Snapshot computes a consistent point-in-time DiagnosticsSnapshot containing
// aggregate RED totals, sorted per-route latency percentiles, a defensive copy
// of named event counters, and lock-free Go runtime metrics.
func (r *Recorder) Snapshot() DiagnosticsSnapshot {
	if r == nil || r.routes == nil || r.events == nil {
		return DiagnosticsSnapshot{
			CapturedAt: defaultClock(),
			Routes:     []RouteStats{},
			Events:     map[string]uint64{},
			Runtime:    readRuntimeStats(),
		}
	}
	// Load error counters BEFORE totalRequests to match RecordRequest's atomic
	// write order (totalRequests before status4xx/status5xx), guaranteeing
	// TotalErrors == ClientErrors + ServerErrors and TotalErrors <= TotalRequests.
	clientErrs := r.status4xx.Load()
	serverErrs := r.status5xx.Load()
	totalErrs := clientErrs + serverErrs
	totalReqs := max(r.totalRequests.Load(), totalErrs)
	return DiagnosticsSnapshot{
		CapturedAt:    r.nowFn().UTC(),
		TotalRequests: totalReqs,
		TotalErrors:   totalErrs,
		ClientErrors:  clientErrs,
		ServerErrors:  serverErrs,
		InFlight:      max(int64(0), r.inFlight.Load()),
		Routes:        r.snapshotRoutes(),
		Events:        r.snapshotEvents(),
		Runtime:       readRuntimeStats(),
	}
}

// Reset clears cumulative request/error counters, per-route latency windows,
// and event counters without clobbering the live InFlight gauge of active requests.
func (r *Recorder) Reset() {
	if r == nil || r.routes == nil || r.events == nil {
		return
	}
	r.totalRequests.Store(0)
	r.status4xx.Store(0)
	r.status5xx.Store(0)
	r.routes.reset()
	r.events.reset()
}

func (r *Recorder) snapshotRoutes() []RouteStats {
	entries := r.routes.entries()
	slices.SortFunc(entries, func(a, b boundedEntry[*routeBucket]) int {
		return cmp.Compare(a.key, b.key)
	})

	out := make([]RouteStats, 0, len(entries))
	for _, entry := range entries {
		// Load errors BEFORE requests to match RecordRequest write order,
		// ensuring Errors <= Requests and ErrorRate in [0, 1].
		errs := entry.val.errors.Load()
		reqs := max(entry.val.requests.Load(), errs)
		var errRate float64
		if reqs > 0 {
			errRate = float64(errs) / float64(reqs)
		}
		p50, p95, p99, maxMs := computePercentiles(entry.val.samples.Snapshot(0))
		out = append(out, RouteStats{
			Route:     entry.key,
			Requests:  reqs,
			Errors:    errs,
			ErrorRate: errRate,
			P50Ms:     p50,
			P95Ms:     p95,
			P99Ms:     p99,
			MaxMs:     maxMs,
		})
	}
	return out
}

func (r *Recorder) snapshotEvents() map[string]uint64 {
	entries := r.events.entries()
	out := make(map[string]uint64, len(entries))
	for _, entry := range entries {
		out[entry.key] = entry.val.Load()
	}
	return out
}

func computePercentiles(samples []float64) (p50, p95, p99, maxMs float64) {
	valid := samples[:0]
	for _, v := range samples {
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
			valid = append(valid, v)
		}
	}
	if len(valid) == 0 {
		return 0, 0, 0, 0
	}
	slices.Sort(valid)
	return nearestRank(valid, 0.50),
		nearestRank(valid, 0.95),
		nearestRank(valid, 0.99),
		valid[len(valid)-1]
}

func nearestRank(sorted []float64, q float64) float64 {
	idx := int(math.Ceil(q*float64(len(sorted)))) - 1
	idx = max(0, min(idx, len(sorted)-1))
	return sorted[idx]
}

func resolveRoute(resolver func(*http.Request) string, req *http.Request) string {
	if resolver != nil {
		if route := strings.TrimSpace(resolver(req)); route != "" {
			return route
		}
		if req != nil {
			if pat := strings.TrimSpace(req.Pattern); pat != "" {
				return pat
			}
		}
		return OverflowRoute
	}
	if req == nil {
		return OverflowRoute
	}
	if pat := strings.TrimSpace(req.Pattern); pat != "" {
		return pat
	}
	if req.URL != nil {
		if p := strings.TrimSpace(req.URL.Path); p != "" {
			return p
		}
	}
	return OverflowRoute
}

func normalizeKey(raw, fallback string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return fallback
}

func defaultClock() time.Time {
	return time.Now().UTC()
}

func sampleUint64(s metrics.Sample) uint64 {
	if s.Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s.Value.Uint64()
}

func readRuntimeStats() RuntimeStats {
	samples := [3]metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples[:])
	return RuntimeStats{
		GoVersion:  runtime.Version(),
		Goroutines: runtime.NumGoroutine(),
		NumCPU:     runtime.NumCPU(),
		AllocBytes: sampleUint64(samples[0]),
		SysBytes:   sampleUint64(samples[1]),
		NumGC:      sampleUint64(samples[2]),
	}
}

type statusRecorder struct {
	w             http.ResponseWriter
	statusCode    int
	headerWritten bool
}

func (s *statusRecorder) Header() http.Header {
	return s.w.Header()
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.headerWritten {
		return
	}
	if code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols {
		s.w.WriteHeader(code)
		return
	}
	s.statusCode = code
	s.headerWritten = true
	s.w.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	if !s.headerWritten {
		s.WriteHeader(http.StatusOK)
	}
	return s.w.Write(p)
}

func (s *statusRecorder) Flush() {
	if f, ok := s.w.(http.Flusher); ok {
		s.headerWritten = true
		f.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.w
}
