// SPDX-License-Identifier: MIT

package obsring

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime/metrics"
	"sync"
	"testing"
	"time"
)

func TestRecorderOptionsAndDefaults(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	rec := NewRecorder(
		nil,
		WithMaxRoutes(-1),
		WithMaxRoutes(0),
		WithRouteWindowSize(0),
		WithMaxEvents(-5),
		WithClock(nil),
		WithClock(func() time.Time { return fixed }),
	)

	if rec.routes.maxKeys != DefaultMaxRoutes {
		t.Fatalf("maxRoutes = %d, want %d", rec.routes.maxKeys, DefaultMaxRoutes)
	}
	if rec.events.maxKeys != DefaultMaxEvents {
		t.Fatalf("maxEvents = %d, want %d", rec.events.maxKeys, DefaultMaxEvents)
	}
	snap := rec.Snapshot()
	if !snap.CapturedAt.Equal(fixed) {
		t.Fatalf("CapturedAt = %v, want %v", snap.CapturedAt, fixed)
	}
	if snap.Runtime.GoVersion == "" || snap.Runtime.Goroutines < 1 || snap.Runtime.NumCPU < 1 {
		t.Fatalf("invalid RuntimeStats: %+v", snap.Runtime)
	}
	if snap.Runtime.SysBytes == 0 {
		t.Fatalf("expected non-zero SysBytes in RuntimeStats: %+v", snap.Runtime)
	}
	if sampleUint64(metrics.Sample{}) != 0 {
		t.Fatalf("expected sampleUint64 on zero Sample to return 0")
	}
}

func TestRecorderPercentilesAndWindowEviction(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(WithRouteWindowSize(100))
	for i := 1; i <= 100; i++ {
		status := http.StatusOK
		switch i {
		case 100:
			status = http.StatusInternalServerError
		case 99:
			status = http.StatusBadRequest
		}
		rec.RecordRequest("GET /items", status, time.Duration(i)*time.Millisecond)
	}

	snap := rec.Snapshot()
	if snap.TotalRequests != 100 || snap.TotalErrors != 2 || snap.ClientErrors != 1 || snap.ServerErrors != 1 {
		t.Fatalf("unexpected totals: %+v", snap)
	}
	if len(snap.Routes) != 1 {
		t.Fatalf("len(Routes) = %d, want 1", len(snap.Routes))
	}
	rs := snap.Routes[0]
	if rs.Route != "GET /items" || rs.Requests != 100 || rs.Errors != 2 || rs.ErrorRate != 0.02 {
		t.Fatalf("unexpected RouteStats metadata: %+v", rs)
	}
	if rs.P50Ms != 50 || rs.P95Ms != 95 || rs.P99Ms != 99 || rs.MaxMs != 100 {
		t.Fatalf("unexpected percentiles: p50=%.2f p95=%.2f p99=%.2f max=%.2f", rs.P50Ms, rs.P95Ms, rs.P99Ms, rs.MaxMs)
	}

	// Evict old window with fast samples and negative duration clamp.
	recSmall := NewRecorder(WithRouteWindowSize(4))
	recSmall.RecordRequest("/fast", http.StatusOK, 500*time.Millisecond)
	recSmall.RecordRequest("/fast", http.StatusOK, -10*time.Millisecond)
	recSmall.RecordRequest("/fast", http.StatusOK, 2*time.Millisecond)
	recSmall.RecordRequest("/fast", http.StatusOK, 2*time.Millisecond)
	recSmall.RecordRequest("/fast", http.StatusOK, 2*time.Millisecond)

	rsFast := recSmall.Snapshot().Routes[0]
	if rsFast.MaxMs != 2 || rsFast.P99Ms != 2 || rsFast.P50Ms != 2 {
		t.Fatalf("expected 500ms spike evicted from 4-sample ring, got %+v", rsFast)
	}

	// Cover zero-sample, NaN, Inf, and negative percentile filtering directly.
	if p50, p95, p99, maxMs := computePercentiles(nil); p50 != 0 || p95 != 0 || p99 != 0 || maxMs != 0 {
		t.Fatalf("expected zeros for empty samples, got %.2f/%.2f/%.2f/%.2f", p50, p95, p99, maxMs)
	}
	if p50, p95, p99, maxMs := computePercentiles([]float64{math.NaN(), math.Inf(1), math.Inf(-1), -2.5}); p50 != 0 || p95 != 0 || p99 != 0 || maxMs != 0 {
		t.Fatalf("expected zeros for all-invalid samples, got %.2f/%.2f/%.2f/%.2f", p50, p95, p99, maxMs)
	}
	if p50, p95, p99, maxMs := computePercentiles([]float64{math.NaN(), -1, 10, math.Inf(1), 20}); p50 != 10 || p95 != 20 || p99 != 20 || maxMs != 20 {
		t.Fatalf("invalid samples poisoned percentiles: p50=%.2f p95=%.2f p99=%.2f max=%.2f", p50, p95, p99, maxMs)
	}
	recSmall.routes.items["/empty"] = &routeBucket{samples: NewRing[float64](4)}
	foundEmpty := false
	for _, rt := range recSmall.Snapshot().Routes {
		if rt.Route == "/empty" {
			foundEmpty = true
			if rt.Requests != 0 || rt.ErrorRate != 0 || rt.MaxMs != 0 {
				t.Fatalf("unexpected stats for empty bucket: %+v", rt)
			}
		}
	}
	if !foundEmpty {
		t.Fatalf("expected /empty bucket in snapshot")
	}
}

func TestRecorderCardinalityCapsRoutesAndEvents(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(WithMaxRoutes(2), WithMaxEvents(2))

	rec.RecordRequest("GET /a", http.StatusOK, time.Millisecond)
	rec.RecordRequest("GET /b", http.StatusOK, 2*time.Millisecond)
	rec.RecordRequest("GET /c", http.StatusInternalServerError, 3*time.Millisecond)
	rec.RecordRequest("GET /d", http.StatusNotFound, 4*time.Millisecond)
	rec.RecordRequest("   ", http.StatusOK, 5*time.Millisecond)

	// Hit existing-key and double-checked overflow branches under write lock deterministically.
	rec.routes.mu.Lock()
	existing := rec.routes.getOrInsertLocked("GET /a")
	overflowExisting := rec.routes.getOrInsertLocked("GET /overflow-race")
	rec.routes.mu.Unlock()
	if existing == nil || overflowExisting == nil {
		t.Fatalf("expected existing and overflow buckets for GET /a and GET /overflow-race")
	}

	rec.IncrementEvent("auth.denied")
	rec.AddEvent("rate.limited", 3)
	rec.AddEvent("rate.limited", 0)
	rec.IncrementEvent("overflow.one")
	rec.IncrementEvent("overflow.two")
	rec.IncrementEvent("")

	snap := rec.Snapshot()
	if len(snap.Routes) != 3 {
		t.Fatalf("expected 2 tracked routes + _other, got %d: %+v", len(snap.Routes), snap.Routes)
	}
	routeMap := make(map[string]RouteStats, len(snap.Routes))
	for _, rs := range snap.Routes {
		routeMap[rs.Route] = rs
	}
	if routeMap[OverflowRoute].Requests != 3 || routeMap[OverflowRoute].Errors != 2 {
		t.Fatalf("unexpected _other route stats: %+v", routeMap[OverflowRoute])
	}

	if len(snap.Events) != 3 {
		t.Fatalf("expected 2 tracked events + _other, got %v", snap.Events)
	}
	if snap.Events["auth.denied"] != 1 || snap.Events["rate.limited"] != 3 || snap.Events[OverflowEvent] != 3 {
		t.Fatalf("unexpected event counts: %v", snap.Events)
	}

	// Mutating snapshot Events map must not affect internal state.
	snap.Events["auth.denied"] = 999
	if rec.Snapshot().Events["auth.denied"] != 1 {
		t.Fatalf("event map was mutated through snapshot")
	}
}

func TestRecorderInFlightAndReset(t *testing.T) {
	t.Parallel()

	rec := NewRecorder()
	rec.IncInFlight()
	rec.IncInFlight()
	if got := rec.Snapshot().InFlight; got != 2 {
		t.Fatalf("InFlight = %d, want 2", got)
	}
	rec.DecInFlight()
	rec.DecInFlight()
	rec.DecInFlight() // Extra dec must floor at 0 without underflowing below 0.
	if got := rec.Snapshot().InFlight; got != 0 {
		t.Fatalf("InFlight after extra dec = %d, want 0", got)
	}
	// Verify subsequent IncInFlight immediately reads 1 (no negative drift).
	rec.IncInFlight()
	if got := rec.Snapshot().InFlight; got != 1 {
		t.Fatalf("InFlight after extra dec + inc = %d, want 1", got)
	}

	rec.RecordRequest("/ping", http.StatusOK, time.Millisecond)
	rec.IncrementEvent("evt")
	rec.Reset()

	snap := rec.Snapshot()
	if snap.TotalRequests != 0 || snap.TotalErrors != 0 || len(snap.Routes) != 0 || len(snap.Events) != 0 {
		t.Fatalf("expected clean state after Reset, got %+v", snap)
	}
	if snap.InFlight != 1 {
		t.Fatalf("Reset must preserve live InFlight gauge: got %d, want 1", snap.InFlight)
	}
	rec.DecInFlight()
}

type nonFlusherWriter struct {
	header http.Header
	codes  []int
	body   []byte
}

func (n *nonFlusherWriter) Header() http.Header {
	if n.header == nil {
		n.header = make(http.Header)
	}
	return n.header
}

func (n *nonFlusherWriter) WriteHeader(code int) {
	n.codes = append(n.codes, code)
}

func (n *nonFlusherWriter) Write(p []byte) (int, error) {
	n.body = append(n.body, p...)
	return len(p), nil
}

func TestRecorderHTTPMiddlewareAndStatusCapture(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		cur := now
		now = now.Add(5 * time.Millisecond)
		return cur
	}

	rec := NewRecorder(WithClock(clockFn))

	// 1. Custom route resolver + in-flight observation + 1xx Early Hints + duplicate WriteHeader + Flush + Unwrap.
	var seenInFlight int64
	mw := rec.HTTPMiddleware(func(r *http.Request) string {
		if r.URL.Path == "/orders/42" {
			return "GET /orders/{id}"
		}
		return ""
	})
	rr := httptest.NewRecorder()
	var unwrapped http.ResponseWriter
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenInFlight = rec.Snapshot().InFlight
		w.Header().Set("X-Test", "1")
		if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
			unwrapped = u.Unwrap()
		}
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusTeapot) // ignored duplicate
		if rc := http.NewResponseController(w); rc != nil {
			_ = rc.Flush()
		}
		_, _ = w.Write([]byte("created"))
	}))

	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/orders/42", nil))
	if seenInFlight != 1 {
		t.Fatalf("seenInFlight = %d, want 1", seenInFlight)
	}
	if unwrapped != rr {
		t.Fatalf("Unwrap() did not return underlying ResponseWriter")
	}

	// Verify 1xx Early Hints + final 201 both forwarded on a multi-WriteHeader writer.
	nfEarly := &nonFlusherWriter{}
	mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusTeapot)
	})).ServeHTTP(nfEarly, httptest.NewRequest(http.MethodGet, "/orders/42", nil))
	if len(nfEarly.codes) != 2 || nfEarly.codes[0] != http.StatusEarlyHints || nfEarly.codes[1] != http.StatusCreated {
		t.Fatalf("forwarded status codes = %v, want [103 201]", nfEarly.codes)
	}

	// 2. Implicit 200 via Write + non-flusher ResponseWriter + resolver fallback to req.Pattern then _other.
	nf := &nonFlusherWriter{}
	reqPattern := httptest.NewRequest(http.MethodGet, "/pat/1", nil)
	reqPattern.Pattern = "GET /pat/{id}"
	mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("ok"))
	})).ServeHTTP(nf, reqPattern)
	if len(nf.codes) != 1 || nf.codes[0] != http.StatusOK {
		t.Fatalf("implicit write status = %v, want [200]", nf.codes)
	}

	// Resolver returns blank and req.Pattern is empty -> OverflowRoute.
	mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusSwitchingProtocols)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/unmatched", nil))

	// 3. Nil resolver: uses req.Pattern, falls back to req.URL.Path, and handles nil req / empty URL.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	rec.HTTPMiddleware(nil)(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/users/7", nil))

	rec.HTTPMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/raw-path", nil))

	if got := resolveRoute(nil, nil); got != OverflowRoute {
		t.Fatalf("resolveRoute(nil, nil) = %q, want %q", got, OverflowRoute)
	}
	if got := resolveRoute(nil, &http.Request{}); got != OverflowRoute {
		t.Fatalf("resolveRoute(nil, emptyReq) = %q, want %q", got, OverflowRoute)
	}

	// 4. Panic before WriteHeader records 500 and decrements InFlight.
	func() {
		defer func() { _ = recover() }()
		rec.HTTPMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			panic("boom before header")
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic-500", nil))
	}()

	// 5. Panic after WriteHeader(202) preserves 202 and decrements InFlight.
	func() {
		defer func() { _ = recover() }()
		rec.HTTPMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			panic("boom after header")
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic-202", nil))
	}()

	snap := rec.Snapshot()
	if snap.InFlight != 0 {
		t.Fatalf("InFlight after requests/panics = %d, want 0", snap.InFlight)
	}
	if snap.TotalRequests != 8 || snap.ServerErrors != 1 || snap.TotalErrors != 1 {
		t.Fatalf("unexpected middleware snapshot totals: %+v", snap)
	}

	routes := make(map[string]RouteStats, len(snap.Routes))
	for _, rs := range snap.Routes {
		routes[rs.Route] = rs
	}
	if routes["GET /orders/{id}"].Requests != 2 || routes["GET /orders/{id}"].P50Ms != 5 {
		t.Fatalf("unexpected /orders/{id} route stats: %+v", routes["GET /orders/{id}"])
	}
	if routes["GET /pat/{id}"].Requests != 1 {
		t.Fatalf("expected pattern fallback route GET /pat/{id}, got %+v", routes)
	}
	if routes["GET /users/{id}"].Requests != 1 || routes["/raw-path"].Requests != 1 {
		t.Fatalf("expected nil-resolver routes, got %+v", routes)
	}
	if routes["/panic-500"].Errors != 1 || routes["/panic-202"].Errors != 0 {
		t.Fatalf("unexpected panic route accounting: 500=%+v 202=%+v", routes["/panic-500"], routes["/panic-202"])
	}
}

func TestRecorderNilAndZeroValueSafety(t *testing.T) {
	t.Parallel()

	for _, rec := range []*Recorder{nil, {}} {
		rec.IncInFlight()
		rec.DecInFlight()
		rec.RecordRequest("/a", http.StatusOK, time.Millisecond)
		rec.IncrementEvent("e")
		rec.AddEvent("e", 2)
		rec.Reset()

		snap := rec.Snapshot()
		if snap.TotalRequests != 0 || len(snap.Routes) != 0 || len(snap.Events) != 0 {
			t.Fatalf("unexpected snapshot from nil/zero recorder: %+v", snap)
		}

		called := false
		mw := rec.HTTPMiddleware(nil)
		mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		if !called {
			t.Fatalf("nil/zero recorder middleware failed to invoke next handler")
		}
		// Nil next handler must be safe no-op.
		mw(nil).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}

	// Active recorder with nil next handler must also be a safe no-op.
	active := NewRecorder()
	active.HTTPMiddleware(nil)(nil).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestRecorderConcurrentStressAndCardinalityBound(t *testing.T) {
	t.Parallel()

	const maxRoutes = 8
	const maxEvents = 8
	rec := NewRecorder(
		WithMaxRoutes(maxRoutes),
		WithRouteWindowSize(64),
		WithMaxEvents(maxEvents),
	)

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 250 {
				route := fmt.Sprintf("/r/%d", (id*250+i)%50)
				status := http.StatusOK
				if i%7 == 0 {
					status = http.StatusBadRequest
				} else if i%13 == 0 {
					status = http.StatusInternalServerError
				}
				rec.RecordRequest(route, status, time.Duration(i%20)*time.Millisecond)
				rec.IncrementEvent(fmt.Sprintf("evt.%d", i%30))
			}
		}(g)
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 150 {
				snap := rec.Snapshot()
				if snap.TotalErrors != snap.ClientErrors+snap.ServerErrors {
					t.Errorf("torn totals: TotalErrors=%d != 4xx(%d)+5xx(%d)", snap.TotalErrors, snap.ClientErrors, snap.ServerErrors)
				}
				if snap.TotalErrors > snap.TotalRequests {
					t.Errorf("torn totals: TotalErrors(%d) > TotalRequests(%d)", snap.TotalErrors, snap.TotalRequests)
				}
				for _, rs := range snap.Routes {
					if rs.Errors > rs.Requests || rs.ErrorRate > 1.0 || rs.ErrorRate < 0 {
						t.Errorf("torn route stats for %s: %+v", rs.Route, rs)
					}
				}
				if len(snap.Routes) > maxRoutes+1 {
					t.Errorf("routes cardinality exceeded bound: %d > %d", len(snap.Routes), maxRoutes+1)
				}
				if len(snap.Events) > maxEvents+1 {
					t.Errorf("events cardinality exceeded bound: %d > %d", len(snap.Events), maxEvents+1)
				}
			}
		}()
	}
	wg.Wait()

	snap := rec.Snapshot()
	if snap.TotalRequests != 2000 {
		t.Fatalf("TotalRequests = %d, want 2000", snap.TotalRequests)
	}
	if len(snap.Routes) != maxRoutes+1 {
		t.Fatalf("len(Routes) = %d, want %d", len(snap.Routes), maxRoutes+1)
	}
	if len(snap.Events) != maxEvents+1 {
		t.Fatalf("len(Events) = %d, want %d", len(snap.Events), maxEvents+1)
	}
}

func BenchmarkRecorderRecordRequest(b *testing.B) {
	rec := NewRecorder(WithMaxRoutes(64), WithRouteWindowSize(256))
	rec.RecordRequest("GET /items", http.StatusOK, 5*time.Millisecond)
	b.ReportAllocs()
	for b.Loop() {
		rec.RecordRequest("GET /items", http.StatusOK, 5*time.Millisecond)
	}
}

func BenchmarkRecorderRecordRequestOverflow(b *testing.B) {
	rec := NewRecorder(WithMaxRoutes(2), WithRouteWindowSize(256))
	rec.RecordRequest("GET /a", http.StatusOK, time.Millisecond)
	rec.RecordRequest("GET /b", http.StatusOK, time.Millisecond)
	rec.RecordRequest("GET /overflow-seed", http.StatusOK, time.Millisecond)
	b.ReportAllocs()
	for b.Loop() {
		rec.RecordRequest("GET /random-404-scan", http.StatusNotFound, time.Millisecond)
	}
}
