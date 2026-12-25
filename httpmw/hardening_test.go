// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"context"
	"errors"
	"fmt"
	"io"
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

type flushSnapRecorder struct {
	*httptest.ResponseRecorder
	ccAtFlush string
	flushed   bool
}

func (f *flushSnapRecorder) Flush() {
	if !f.flushed {
		f.ccAtFlush = f.Header().Get("Cache-Control")
		f.flushed = true
	}
	f.ResponseRecorder.Flush()
}

func TestEdgeCache_RestrictiveDirectiveFlushAndVaryClone(t *testing.T) {
	t.Parallel()

	// 1. Handler-set restrictive Cache-Control directives are preserved (never overwritten with public, s-maxage).
	for _, cc := range []string{
		"private, no-store",
		"private, max-age=60",
		"no-cache",
		`PRIVATE="Set-Cookie", max-age=30`,
		"max-age=0, no-store",
	} {
		rec := httptest.NewRecorder()
		httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", cc)
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/private", nil))

		if got := rec.Header().Get("Cache-Control"); got != cc {
			t.Fatalf("Cache-Control %q was clobbered to %q", cc, got)
		}
		if httpmw.ShouldEdgeCacheResponse(httptest.NewRequest(http.MethodGet, "/private", nil), http.StatusOK, rec.Header()) {
			t.Fatalf("ShouldEdgeCacheResponse must return false for %q", cc)
		}
	}

	// 2. Flush() before WriteHeader commits edge-cache headers (and clamps Set-Cookie to no-store) BEFORE flushing.
	recFlushOK := &flushSnapRecorder{ResponseRecorder: httptest.NewRecorder()}
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
	})).ServeHTTP(recFlushOK, httptest.NewRequest(http.MethodGet, "/stream-ok", nil))
	if !recFlushOK.flushed || recFlushOK.ccAtFlush != "public, s-maxage=60, stale-while-revalidate=120" {
		t.Fatalf("Flush before WriteHeader missed EdgeCache header: flushed=%t ccAtFlush=%q", recFlushOK.flushed, recFlushOK.ccAtFlush)
	}

	recFlushCookie := &flushSnapRecorder{ResponseRecorder: httptest.NewRecorder()}
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "secret"})
		w.(http.Flusher).Flush()
	})).ServeHTTP(recFlushCookie, httptest.NewRequest(http.MethodGet, "/stream-cookie", nil))
	if !recFlushCookie.flushed || recFlushCookie.ccAtFlush != "no-store" {
		t.Fatalf("Flush before WriteHeader with Set-Cookie missed no-store clamp: flushed=%t ccAtFlush=%q", recFlushCookie.flushed, recFlushCookie.ccAtFlush)
	}

	// 3. Post-construction mutation of cfg.Vary must not mutate emitted Vary headers or race.
	vary := []string{"Accept-Encoding", "X-Custom"}
	mw := httpmw.EdgeCacheWithConfig(httpmw.EdgeCacheConfig{
		MaxAge: 45,
		Vary:   vary,
	})
	vary[1] = "X-Mutated"
	recVary := httptest.NewRecorder()
	mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recVary, httptest.NewRequest(http.MethodGet, "/vary", nil))
	if got := recVary.Header().Get("Vary"); got != "Accept-Encoding, X-Custom" {
		t.Fatalf("Vary mutated after construction: got %q, want %q", got, "Accept-Encoding, X-Custom")
	}

	// 4. Incoming non-blank Cookie header clamps to no-store by default; opt-in IgnoreRequestCookies overrides safely.
	reqCookie := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	reqCookie.Header.Add("Cookie", "   ")
	reqCookie.Header.Add("Cookie", "session=secret-token")
	if httpmw.ShouldEdgeCacheResponse(reqCookie, http.StatusOK, http.Header{}) {
		t.Fatal("ShouldEdgeCacheResponse must reject requests with incoming Cookie header by default")
	}
	recCookie := httptest.NewRecorder()
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recCookie, reqCookie)
	if got := recCookie.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("incoming Cookie request Cache-Control = %q, want no-store", got)
	}

	// Blank-only Cookie header does not suppress edge caching.
	reqBlankCookie := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	reqBlankCookie.Header.Set("Cookie", "   ")
	if !httpmw.ShouldEdgeCacheResponse(reqBlankCookie, http.StatusOK, http.Header{}) {
		t.Fatal("blank Cookie header should remain cacheable")
	}

	// Opt-in IgnoreRequestCookies permits public caching for strictly anonymous routes while still blocking Authorization/Set-Cookie.
	optCfg := httpmw.EdgeCacheConfig{MaxAge: 60, IgnoreRequestCookies: true}
	if !httpmw.ShouldEdgeCacheResponseWithConfig(reqCookie, http.StatusOK, http.Header{}, optCfg) {
		t.Fatal("IgnoreRequestCookies=true must permit caching when only Cookie is present")
	}
	recIgnoreCookie := httptest.NewRecorder()
	httpmw.EdgeCacheWithConfig(optCfg)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recIgnoreCookie, reqCookie)
	if got := recIgnoreCookie.Header().Get("Cache-Control"); got != "public, s-maxage=60" {
		t.Fatalf("IgnoreRequestCookies=true Cache-Control = %q, want public, s-maxage=60", got)
	}
	reqCookieAndAuth := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	reqCookieAndAuth.Header.Set("Cookie", "_ga=123")
	reqCookieAndAuth.Header.Set("Authorization", "Bearer tok")
	if httpmw.ShouldEdgeCacheResponseWithConfig(reqCookieAndAuth, http.StatusOK, http.Header{}, optCfg) {
		t.Fatal("IgnoreRequestCookies=true must still block Authorization requests")
	}

	// 5. Proxy-Authorization request header and Vary: * response header clamp to no-store.
	reqProxyAuth := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	reqProxyAuth.Header.Set("Proxy-Authorization", "Basic dXNlcjpwYXNz")
	if httpmw.ShouldEdgeCacheResponse(reqProxyAuth, http.StatusOK, http.Header{}) {
		t.Fatal("Proxy-Authorization request must not be edge-cached")
	}

	varyStar := http.Header{"Vary": []string{"Accept-Encoding, *"}}
	if httpmw.ShouldEdgeCacheResponse(httptest.NewRequest(http.MethodGet, "/catalog", nil), http.StatusOK, varyStar) {
		t.Fatal("Vary: * response must not be edge-cached")
	}
	recVaryStar := httptest.NewRecorder()
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Vary", "Accept-Encoding, *")
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recVaryStar, httptest.NewRequest(http.MethodGet, "/vary-star", nil))
	if got := recVaryStar.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Vary: * Cache-Control = %q, want no-store", got)
	}

	// 6. io.Copy against a ReaderFrom-capable ResponseWriter must NOT bypass EdgeCache WriteHeader/no-store.
	rfRec := &readerFromSnapRecorder{ResponseRecorder: httptest.NewRecorder()}
	reqAuthedCopy := httptest.NewRequest(http.MethodGet, "/download", nil)
	reqAuthedCopy.Header.Set("Authorization", "Bearer secret")
	httpmw.EdgeCache(60)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.Copy(w, strings.NewReader("private-file-bytes"))
	})).ServeHTTP(rfRec, reqAuthedCopy)
	if rfRec.usedReadFrom {
		t.Fatal("edgeCacheResponseWriter promoted ReadFrom and bypassed WriteHeader")
	}
	if rfRec.ccAtFirstWrite != "no-store" {
		t.Fatalf("Cache-Control at first write during io.Copy = %q, want no-store", rfRec.ccAtFirstWrite)
	}
}

type readerFromSnapRecorder struct {
	*httptest.ResponseRecorder
	usedReadFrom   bool
	ccAtFirstWrite string
	wroteOnce      bool
}

func (r *readerFromSnapRecorder) Write(p []byte) (int, error) {
	if !r.wroteOnce {
		r.wroteOnce = true
		r.ccAtFirstWrite = r.Header().Get("Cache-Control")
	}
	return r.ResponseRecorder.Write(p)
}

func (r *readerFromSnapRecorder) ReadFrom(src io.Reader) (int64, error) {
	r.usedReadFrom = true
	return io.Copy(r.ResponseRecorder, src)
}

type keyCapturingIdempotencyStore struct {
	inner   *httpmw.MemoryIdempotencyStore
	lastKey string
}

func (s *keyCapturingIdempotencyStore) Lock(ctx context.Context, key string) (bool, *httpmw.IdempotencyRecord, error) {
	s.lastKey = key
	return s.inner.Lock(ctx, key)
}
func (s *keyCapturingIdempotencyStore) Save(ctx context.Context, key string, r httpmw.IdempotencyResponse) error {
	return s.inner.Save(ctx, key, r)
}
func (s *keyCapturingIdempotencyStore) Unlock(ctx context.Context, key string) error {
	return s.inner.Unlock(ctx, key)
}
func (s *keyCapturingIdempotencyStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func TestIdempotency_UnscopedLongKeyAndFlushLocksStatus(t *testing.T) {
	t.Parallel()

	// 1. Unscoped key >255 bytes is SHA-256 hashed with disjoint "u:" prefix and replays cleanly.
	capStore := &keyCapturingIdempotencyStore{inner: httpmw.NewMemoryIdempotencyStore()}
	calls := 0
	h := httpmw.Idempotency(capStore)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	}))
	longKey := strings.Repeat("k", 300)
	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/items", nil)
		req.Header.Set(httpmw.DefaultIdempotencyHeader, longKey)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("attempt %d: code=%d want 201", i+1, rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("expected 1 execution for replayed long unscoped key, got %d", calls)
	}
	if len(capStore.lastKey) > 255 || !strings.HasPrefix(capStore.lastKey, "sha256:") {
		t.Fatalf("expected hashed <=255-byte storage key, got len=%d key=%q", len(capStore.lastKey), capStore.lastKey)
	}

	// 2. Flush() before WriteHeader commits headerWritten=true so a subsequent WriteHeader(500) cannot overwrite 200.
	flushStore := httpmw.NewMemoryIdempotencyStore()
	flushCalls := 0
	hFlush := httpmw.Idempotency(flushStore)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flushCalls++
		w.(http.Flusher).Flush()
		w.WriteHeader(http.StatusInternalServerError) // ignored after Flush
		_, _ = w.Write([]byte("streamed"))
	}))
	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/flush", nil)
		req.Header.Set(httpmw.DefaultIdempotencyHeader, "k-flush")
		rec := httptest.NewRecorder()
		hFlush.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200 after Flush, got %d", i+1, rec.Code)
		}
	}
	if flushCalls != 1 {
		t.Fatalf("expected flushed 200 response to be saved and replayed, got %d executions", flushCalls)
	}
}

// Regression for review finding 2 (httpmw copy): Bob reusing Alice's key must
// not receive Alice's response or session cookie.
func TestIdempotency_KeysAreScopedPerCaller(t *testing.T) {
	calls := 0
	h := httpmw.Idempotency(httpmw.NewMemoryIdempotencyStore())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "for-" + r.Header.Get("Authorization")})
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("data of " + r.Header.Get("Authorization")))
	}))
	do := func(auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/checkout", nil)
		req.Header.Set("Idempotency-Key", "shared")
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	do("alice")
	bob := do("bob")
	if calls != 2 || bob.Body.String() != "data of bob" {
		t.Fatalf("Bob must not get Alice's response: calls=%d body=%q", calls, bob.Body.String())
	}
	again := do("alice")
	if calls != 2 || len(again.Header().Values("Set-Cookie")) != 0 {
		t.Fatalf("replay must not include Set-Cookie: calls=%d cookies=%v", calls, again.Header().Values("Set-Cookie"))
	}

	// Parity: WithIdempotencyMaxFingerprintBytes fails closed with 413 + nosniff.
	hBounded := httpmw.Idempotency(
		httpmw.NewMemoryIdempotencyStore(),
		httpmw.WithIdempotencyMaxFingerprintBytes(0),
		httpmw.WithIdempotencyMaxFingerprintBytes(4),
	)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	reqBig := httptest.NewRequest(http.MethodPost, "/bounded", strings.NewReader("012345"))
	reqBig.Header.Set("Idempotency-Key", "k-big")
	recBig := httptest.NewRecorder()
	hBounded.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge || recBig.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected 413 + nosniff, got code=%d nosniff=%q", recBig.Code, recBig.Header().Get("X-Content-Type-Options"))
	}
}

// Regression: with no membership verifier, a client-supplied tenant header or
// query parameter must not be bound as verified (review finding 7).
func TestRequireTenant_NoVerifier_RejectsClientSuppliedTenant(t *testing.T) {
	called := false
	h := httpmw.RequireTenant()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	reqHdr := httptest.NewRequest(http.MethodGet, "/t", nil)
	reqHdr.Header.Set(httpmw.DefaultTenantHeader, "victim")
	for _, req := range []*http.Request{reqHdr, httptest.NewRequest(http.MethodGet, "/t?tenant_id=victim", nil)} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without verifier, got %d %s", rec.Code, rec.Body.String())
		}
	}
	if called {
		t.Fatal("handler must not run for an unverified client-supplied tenant")
	}

	// A tenant already bound by a trusted upstream layer is still admitted.
	reqCtx := httptest.NewRequest(http.MethodGet, "/t", nil)
	reqCtx = reqCtx.WithContext(httpmw.WithTenantContext(reqCtx.Context(), "bound"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqCtx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for bound tenant, got %d", rec.Code)
	}
}

// With a verifier configured but no tenant anywhere, RequireTenant rejects.
func TestRequireTenant_VerifierNoTenant_Rejects(t *testing.T) {
	h := httpmw.RequireTenant(httpmw.WithMembershipChecker(func(context.Context, string, string) (bool, error) {
		return true, nil
	}))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/t", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", rec.Header().Get("X-Content-Type-Options"))
	}
}

func TestRequireTenant_HardeningValidationBypassAndQuerySmuggling(t *testing.T) {
	t.Parallel()

	// 1. Nil request safety & percent-encoded duplicate query param detection.
	if msg := httpmw.CheckDuplicateTenantSources(nil, "x-tenant-id", "tenant_id"); msg != "" {
		t.Fatalf("expected empty message for nil request, got %q", msg)
	}
	reqPct := httptest.NewRequest(http.MethodGet, "/t?tenant%5Fid=t1&tenant%5Fid=t2", nil)
	if msg := httpmw.CheckDuplicateTenantSources(reqPct, "x-tenant-id", "tenant_id"); msg == "" {
		t.Fatal("expected duplicate detection for percent-encoded query param key")
	}

	// 2. IsValidTenantID rejects invalid UTF-8, BiDi override, zero-width, and BOM.
	for _, bad := range []string{"\xff\xfe", "t\u202eid", "t\u200bid", "\ufefft1", "\nt1", "t1\r"} {
		if httpmw.IsValidTenantID(bad) {
			t.Fatalf("IsValidTenantID accepted invalid tenant %q", bad)
		}
	}

	// 3. Leading/trailing CR/LF in query param is rejected (not silently trimmed away).
	hUnver := httpmw.RequireTenant(httpmw.WithUnverifiedTenantHeader())(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
	)
	recCRLF := httptest.NewRecorder()
	hUnver.ServeHTTP(recCRLF, httptest.NewRequest(http.MethodGet, "/t?tenant_id=%0at1%0d", nil))
	if recCRLF.Code != http.StatusBadRequest || recCRLF.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected 400 + nosniff for CRLF tenant, got %d hdr=%q", recCRLF.Code, recCRLF.Header().Get("X-Content-Type-Options"))
	}

	// 4. Bypass role switches to requested header even without a verifier when context carries a home tenant.
	var sawTenant string
	hBypass := httpmw.RequireTenant(
		httpmw.WithBypassRoles("PLATFORM_ADMIN"),
		httpmw.WithPrincipalExtractor(func(r *http.Request) tenantguard.Principal {
			return tenantguard.Principal{Roles: []string{r.Header.Get("X-Role")}}
		}),
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawTenant = httpmw.TenantIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	reqBypass := httptest.NewRequest(http.MethodGet, "/t?other=1", nil)
	reqBypass = reqBypass.WithContext(httpmw.WithTenantContext(reqBypass.Context(), "home-tenant"))
	reqBypass.Header.Set("X-Role", "platform_admin")
	reqBypass.Header.Set(httpmw.DefaultTenantHeader, "target-tenant")
	recBypass := httptest.NewRecorder()
	hBypass.ServeHTTP(recBypass, reqBypass)
	if recBypass.Code != http.StatusOK || sawTenant != "target-tenant" {
		t.Fatalf("bypass role without verifier should switch to requested tenant, got %d %q", recBypass.Code, sawTenant)
	}
}
