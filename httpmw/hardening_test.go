// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/abeta-dev/go-libs/tenantguard"
)

func TestCORS_WildcardParityWithGinMW(t *testing.T) {
	t.Parallel()

	h := httpmw.CORS("*")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/pub", nil)
	req.Header.Set("Origin", "https://any.example.org")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("httpmw.CORS(\"*\") ACAO = %q, want *", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("httpmw.CORS(\"*\") must not emit Allow-Credentials, got %q", got)
	}
}

func TestLoopbackOnly_MultiHeaderAndForwardedHostProto(t *testing.T) {
	t.Parallel()

	lo := httpmw.LoopbackOnly()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Empty leading X-Forwarded-For followed by external IP must be blocked.
	reqMulti := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqMulti.RemoteAddr = "127.0.0.1:54321"
	reqMulti.Header.Add("X-Forwarded-For", "  ")
	reqMulti.Header.Add("X-Forwarded-For", "203.0.113.5")
	recMulti := httptest.NewRecorder()
	lo.ServeHTTP(recMulti, reqMulti)
	if recMulti.Code != http.StatusNotFound {
		t.Fatalf("multi-value X-Forwarded-For expected 404, got %d", recMulti.Code)
	}

	// X-Forwarded-Host and X-Forwarded-Proto must also be rejected.
	for _, hdr := range []string{"X-Forwarded-Host", "X-Forwarded-Proto"} {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.RemoteAddr = "[::ffff:127.0.0.1]:54321"
		req.Header.Set(hdr, "https")
		rec := httptest.NewRecorder()
		lo.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s expected 404, got %d", hdr, rec.Code)
		}
	}

	// Dual-stack IPv4-mapped IPv6 loopback without forwarding headers passes.
	reqMapped := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqMapped.RemoteAddr = "[::ffff:127.0.0.1]:54321"
	recMapped := httptest.NewRecorder()
	lo.ServeHTTP(recMapped, reqMapped)
	if recMapped.Code != http.StatusOK {
		t.Fatalf("IPv4-mapped IPv6 loopback expected 200, got %d", recMapped.Code)
	}
}

func TestEdgeCache_SafetyGuardsAndResponseWriterContract(t *testing.T) {
	t.Parallel()

	// 1. 5xx response clamps to no-store.
	rec500 := httptest.NewRecorder()
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})).ServeHTTP(rec500, httptest.NewRequest(http.MethodGet, "/err", nil))
	if got := rec500.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("500 Cache-Control = %q, want no-store", got)
	}

	// 2. Set-Cookie clamps to no-store.
	recCookie := httptest.NewRecorder()
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "secret"})
		_, _ = w.Write([]byte("ok"))
	})).ServeHTTP(recCookie, httptest.NewRequest(http.MethodGet, "/cookie", nil))
	if got := recCookie.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Set-Cookie Cache-Control = %q, want no-store", got)
	}

	// 3. Authorization request clamps to no-store.
	reqAuth := httptest.NewRequest(http.MethodGet, "/me", nil)
	reqAuth.Header.Set("Authorization", "Bearer secret")
	recAuth := httptest.NewRecorder()
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recAuth, reqAuth)
	if got := recAuth.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Authorization Cache-Control = %q, want no-store", got)
	}

	// 4. POST request clamps to no-store.
	recPost := httptest.NewRecorder()
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/pub", nil))
	if got := recPost.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST Cache-Control = %q, want no-store", got)
	}

	// 5. 103 Early Hints + 304 Not Modified + Flush + Unwrap + implicit empty 200 + MaxInt overflow.
	var unwrapped http.ResponseWriter
	recHints := httptest.NewRecorder()
	httpmw.EdgeCache(math.MaxInt)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
			unwrapped = u.Unwrap()
		}
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusNotModified)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	})).ServeHTTP(recHints, httptest.NewRequest(http.MethodGet, "/hints", nil))
	if unwrapped != recHints {
		t.Fatal("expected Unwrap() to return underlying ResponseWriter")
	}
	if !strings.HasPrefix(recHints.Header().Get("Cache-Control"), "public, s-maxage=") {
		t.Fatalf("304 after 103 Cache-Control = %q", recHints.Header().Get("Cache-Control"))
	}

	// 6. Handler returning without Write or WriteHeader applies headers for implicit 200.
	recNoop := httptest.NewRecorder()
	httpmw.EdgeCache(30)(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {})).ServeHTTP(
		recNoop, httptest.NewRequest(http.MethodGet, "/noop", nil),
	)
	if got := recNoop.Header().Get("Cache-Control"); got != "public, s-maxage=30, stale-while-revalidate=60" {
		t.Fatalf("implicit 200 Cache-Control = %q", got)
	}
}

type hardeningIdempotencyStore struct {
	lockExists   bool
	lockRecord   *httpmw.IdempotencyRecord
	saveErr      error
	saveCtxErr   error
	unlockCnt    atomic.Int32
	unlockCtxErr error
}

func (s *hardeningIdempotencyStore) Lock(context.Context, string) (bool, *httpmw.IdempotencyRecord, error) {
	return s.lockExists, s.lockRecord, nil
}
func (s *hardeningIdempotencyStore) Save(ctx context.Context, _ string, _ httpmw.IdempotencyResponse) error {
	s.saveCtxErr = ctx.Err()
	return s.saveErr
}
func (s *hardeningIdempotencyStore) Unlock(ctx context.Context, _ string) error {
	s.unlockCtxErr = ctx.Err()
	s.unlockCnt.Add(1)
	return nil
}
func (s *hardeningIdempotencyStore) Delete(context.Context, string) error { return nil }

func TestIdempotency_HardeningCleanupCorruptedKeyHashReplayAnd1xx(t *testing.T) {
	t.Parallel()

	// 1. Corrupted exists==true with nil record fails closed (500) without executing handler.
	var handlerRan bool
	corruptStore := &hardeningIdempotencyStore{lockExists: true, lockRecord: nil}
	hCorrupt := httpmw.Idempotency(corruptStore)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		handlerRan = true
		w.WriteHeader(http.StatusOK)
	}))
	reqCorrupt := httptest.NewRequest(http.MethodPost, "/pay", nil)
	reqCorrupt.Header.Set(httpmw.DefaultIdempotencyHeader, "k-corrupt")
	recCorrupt := httptest.NewRecorder()
	hCorrupt.ServeHTTP(recCorrupt, reqCorrupt)
	if recCorrupt.Code != http.StatusInternalServerError || handlerRan {
		t.Fatalf("corrupted record must fail closed 500 without running handler: code=%d ran=%t", recCorrupt.Code, handlerRan)
	}

	// 2. Save error triggers Unlock using non-canceled cleanup context even if request ctx is canceled!
	saveFailStore := &hardeningIdempotencyStore{saveErr: errors.New("db write error")}
	hSaveFail := httpmw.Idempotency(saveFailStore)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("ok"))
	}))
	ctx, cancel := context.WithCancel(context.Background())
	reqSaveFail := httptest.NewRequest(http.MethodPost, "/pay", nil).WithContext(ctx)
	reqSaveFail.Header.Set(httpmw.DefaultIdempotencyHeader, "k-savefail")
	cancel() // simulate client disconnect before Save/Unlock
	hSaveFail.ServeHTTP(httptest.NewRecorder(), reqSaveFail)
	if saveFailStore.saveCtxErr != nil {
		t.Fatalf("Save must use WithoutCancel cleanup ctx, got err=%v", saveFailStore.saveCtxErr)
	}
	if saveFailStore.unlockCnt.Load() != 1 || saveFailStore.unlockCtxErr != nil {
		t.Fatalf("Save failure must unlock with live ctx: unlocks=%d ctxErr=%v", saveFailStore.unlockCnt.Load(), saveFailStore.unlockCtxErr)
	}

	// 3. Long scoped key (>255 bytes) hashes cleanly, 103 Early Hints preserves 201,
	//    and replay preserves Request #2's X-Request-Id, strips hop-by-hop, and avoids duplicate headers.
	mem := httpmw.NewMemoryIdempotencyStore()
	calls := 0
	hFull := httpmw.Idempotency(
		mem,
		httpmw.WithIdempotencyKeyScope(func(_ *http.Request) string {
			return strings.Repeat("tenant-scope-", 25) // >255 bytes
		}),
	)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	req1 := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req1.Header.Set(httpmw.DefaultIdempotencyHeader, "k-long")
	rec1 := httptest.NewRecorder()
	rec1.Header().Set("X-Request-Id", "req-1")
	rec1.Header().Set("X-Content-Type-Options", "nosniff")
	hFull.ServeHTTP(rec1, req1)
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req2.Header.Set(httpmw.DefaultIdempotencyHeader, "k-long")
	rec2 := httptest.NewRecorder()
	rec2.Header().Set("X-Request-Id", "req-2")
	rec2.Header().Set("X-Content-Type-Options", "nosniff")
	hFull.ServeHTTP(rec2, req2)

	if calls != 1 || rec2.Code != http.StatusCreated {
		t.Fatalf("expected replayed 201 without re-exec: calls=%d code=%d", calls, rec2.Code)
	}
	if got := rec2.Header().Get("X-Request-Id"); got != "req-2" {
		t.Fatalf("replay leaked Request #1 X-Request-Id: got %q, want req-2", got)
	}
	if got := rec2.Header().Values("X-Content-Type-Options"); len(got) != 1 {
		t.Fatalf("replay duplicated outer header: %v", got)
	}
	if got := rec2.Header().Get("Connection"); got != "" {
		t.Fatalf("replay must strip hop-by-hop Connection header, got %q", got)
	}
}

func TestMetricsAndTenant_HardeningRaceAndPanicRecording(t *testing.T) {
	t.Parallel()

	// 1. Concurrent route cardinality race stays strictly <= 512 non-overflow routes.
	tracker := httpmw.NewMetricsTracker(
		httpmw.WithMetricsRouteResolver(func(r *http.Request) string { return r.URL.Path }),
	)
	h := httpmw.REDMetrics(tracker)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusCreated)
	}))

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, fmt.Sprintf("/r/%d/%d", id, i), nil))
			}
		}(g)
	}
	wg.Wait()

	snap := tracker.Snapshot()
	if len(snap.RouteCounts) > 513 {
		t.Fatalf("route cardinality exceeded 512+overflow cap: len=%d", len(snap.RouteCounts))
	}
	if snap.StatusCounts[http.StatusCreated] != 800 {
		t.Fatalf("103 Early Hints broke status capture: got %+v", snap.StatusCounts)
	}

	// 2. Panicking handler before headers recorded as 500 error.
	pTracker := httpmw.NewMetricsTracker()
	pH := httpmw.REDMetrics(pTracker)(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		panic("boom-metrics")
	}))
	func() {
		defer func() { _ = recover() }()
		pH.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
	}()
	if pTracker.Status5xx.Load() != 1 || pTracker.ErrorsTotal.Load() != 1 || pTracker.Status2xx.Load() != 0 {
		t.Fatalf("panic not recorded as 500: 5xx=%d errs=%d 2xx=%d",
			pTracker.Status5xx.Load(), pTracker.ErrorsTotal.Load(), pTracker.Status2xx.Load())
	}

	// 3. MetricsEndpoint sets Cache-Control: no-store and writes zero body for HEAD (Prometheus & JSON).
	ep := httpmw.MetricsEndpoint(pTracker)
	for _, target := range []string{"/metrics", "/metrics?format=json"} {
		recHead := httptest.NewRecorder()
		ep(recHead, httptest.NewRequest(http.MethodHead, target, nil))
		if recHead.Code != http.StatusOK || recHead.Header().Get("Cache-Control") != "no-store" || recHead.Body.Len() != 0 {
			t.Fatalf("HEAD %s failed: code=%d cc=%q len=%d", target, recHead.Code, recHead.Header().Get("Cache-Control"), recHead.Body.Len())
		}
	}

	// 4. Tenant helpers: VerifyTenantMembership nil-safe, IsValidTenantID empty/length, conflicting header+query.
	if _, ok := httpmw.VerifyTenantMembership(context.Background(), tenantguard.Principal{UserID: "u1"}, "t1", nil, nil); ok {
		t.Fatal("VerifyTenantMembership with nil resolver and nil checker must fail closed")
	}
	if httpmw.IsValidTenantID("") || httpmw.IsValidTenantID(strings.Repeat("a", 129)) {
		t.Fatal("IsValidTenantID must reject empty and >128-byte tenant IDs")
	}

	reqConflict := httptest.NewRequest(http.MethodGet, "/data?tenant_id=t-query", nil)
	reqConflict.Header.Set("x-tenant-id", "t-header")
	if msg := httpmw.CheckDuplicateTenantSources(reqConflict, "x-tenant-id", "tenant_id"); msg == "" {
		t.Fatal("expected error for conflicting tenant header and query parameter")
	}
}
