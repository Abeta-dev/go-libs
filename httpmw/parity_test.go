// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/abeta-dev/go-libs/impersonation"
	"github.com/abeta-dev/go-libs/rbaccontext"
	"github.com/abeta-dev/go-libs/tenantguard"
)

func TestMetricsTracker_ParitySkipFuncRouteResolverAndRuntime(t *testing.T) {
	t.Parallel()

	tracker := httpmw.NewMetricsTracker(
		nil,
		httpmw.WithServiceName("orders-bff"),
		httpmw.WithRuntimeMetrics(),
		httpmw.WithSkipFunc(func(r *http.Request) bool {
			return r.URL.Path == "/healthz" || r.URL.Path == "/metrics"
		}),
		httpmw.WithMetricsRouteResolver(func(r *http.Request) string {
			if strings.HasPrefix(r.URL.Path, "/users/") {
				return "/users/{id}"
			}
			return ""
		}),
	)

	// Empty tracker quantiles & snapshot edge cases.
	if empty := tracker.Snapshot(); empty.ServiceName != "orders-bff" || empty.TotalRequests != 0 || empty.ErrorRate != 0 || empty.LatencyP50Ms != 0 {
		t.Fatalf("unexpected empty snapshot: %+v", empty)
	}
	if tracker.Quantile(0) != 0 || tracker.Quantile(-1) != 0 || tracker.Quantile(math.NaN()) != 0 || tracker.Quantile(0.5) != 0 {
		t.Fatal("expected 0 quantile for empty tracker / invalid q")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /pattern", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /metrics", httpmw.MetricsEndpoint(tracker))

	h := httpmw.REDMetrics(tracker)(mux)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/users/42", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/users/99", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/pattern", nil))

	// Unmatched raw handler -> empty Pattern -> "unknown" route label.
	rawH := httpmw.REDMetrics(tracker)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	rawH.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/unmatched", nil))

	// /metrics is skipped by WithSkipFunc, so TotalRequests remains 4.
	recProm := httptest.NewRecorder()
	h.ServeHTTP(recProm, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := recProm.Body.String()
	for _, want := range []string{
		`http_requests_total 4`,
		`http_requests_total{service="orders-bff",status="200"} 2`,
		`http_requests_total{service="orders-bff",status="400"} 1`,
		`http_requests_total{service="orders-bff",status="500"} 1`,
		`http_request_duration_seconds_bucket{service="orders-bff",le="+Inf"} 4`,
		`http_route_requests_total{service="orders-bff",route="/users/{id}"} 2`,
		`http_route_requests_total{service="orders-bff",route="GET /pattern"} 1`,
		`http_route_requests_total{service="orders-bff",route="unknown"} 1`,
		`go_goroutines `,
		`go_memstats_alloc_bytes `,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in Prometheus output:\n%s", want, body)
		}
	}

	// JSON endpoint includes service & runtime gauges.
	recJSON := httptest.NewRecorder()
	h.ServeHTTP(recJSON, httptest.NewRequest(http.MethodGet, "/metrics?format=json", nil))
	var jsonPayload map[string]any
	if err := json.Unmarshal(recJSON.Body.Bytes(), &jsonPayload); err != nil {
		t.Fatalf("json decode failed: %v", err)
	}
	if jsonPayload["service"] != "orders-bff" || jsonPayload["go_goroutines"] == nil || jsonPayload["go_memstats_alloc_bytes"] == nil {
		t.Fatalf("unexpected json metrics: %+v", jsonPayload)
	}

	snap := tracker.Snapshot()
	if snap.TotalRequests != 4 || snap.ErrorRequests != 2 || snap.ErrorRate != 0.5 || snap.RouteCounts["/users/{id}"] != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Quantile interpolation, q > 1 clamping, and +Inf overflow (>10s).
	qTracker := httpmw.NewMetricsTracker()
	qTracker.RecordObservation(http.StatusOK, 2*time.Millisecond)
	qTracker.RecordObservation(http.StatusOK, 200*time.Millisecond)
	if got := qTracker.Quantile(0.50); math.Abs(got-0.005) > 1e-9 {
		t.Fatalf("Quantile(0.50) = %v, want 0.005", got)
	}
	if got := qTracker.Quantile(0.75); math.Abs(got-0.175) > 1e-9 {
		t.Fatalf("Quantile(0.75) = %v, want 0.175", got)
	}
	if got := qTracker.Quantile(2.0); math.Abs(got-0.25) > 1e-9 {
		t.Fatalf("Quantile(2.0) = %v, want 0.25", got)
	}
	overflow := httpmw.NewMetricsTracker()
	overflow.RecordObservation(http.StatusGatewayTimeout, 15*time.Second)
	if got := overflow.Quantile(0.95); got != 10.0 {
		t.Fatalf("overflow Quantile(0.95) = %v, want 10.0", got)
	}

	// Route cardinality cap overflow (> 512 distinct routes -> __overflow__).
	capTracker := httpmw.NewMetricsTracker(
		httpmw.WithMetricsRouteResolver(func(r *http.Request) string { return r.URL.Path }),
	)
	capH := httpmw.REDMetrics(capTracker)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := range 520 {
		capH.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, fmt.Sprintf("/r/%d", i), nil))
	}
	capSnap := capTracker.Snapshot()
	if capSnap.RouteCounts["__overflow__"] == 0 {
		t.Fatalf("expected __overflow__ route bucket after >512 routes, got len=%d", len(capSnap.RouteCounts))
	}
}

func TestRequireTenant_ParityMembershipUnifiedContextAndErrorWriter(t *testing.T) {
	t.Parallel()

	// Unified context key with tenantguard.
	ctx := httpmw.WithTenantContext(context.Background(), "t-unified")
	if got := tenantguard.TenantIDFromContext(ctx); got != "t-unified" {
		t.Fatalf("expected unified tenantguard context key, got %q", got)
	}
	if got := httpmw.TenantIDFromContext(tenantguard.WithTenantID(context.Background(), "t-from-guard")); got != "t-from-guard" {
		t.Fatalf("expected httpmw to read tenantguard key, got %q", got)
	}

	var customCode string
	customErrWriter := func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
		customCode = code
		w.WriteHeader(status)
		_, _ = w.Write([]byte(code + ":" + msg))
	}

	// 1. WithMembershipResolver + switched header/query + bypass role + custom ErrorWriter.
	var sawTenant string
	hResolver := httpmw.RequireTenant(
		httpmw.WithBypassRoles("PLATFORM_ADMIN"),
		httpmw.WithPrincipalExtractor(func(r *http.Request) tenantguard.Principal {
			return tenantguard.Principal{
				UserID:  r.Header.Get("X-User"),
				Subject: r.Header.Get("X-Sub"),
				Roles:   []string{r.Header.Get("X-Role")},
			}
		}),
		httpmw.WithMembershipResolver(tenantguard.MembershipResolverFunc(
			func(_ context.Context, p tenantguard.Principal, tid string) (bool, error) {
				if tid == "t-err" {
					return false, errors.New("db down")
				}
				return p.UserID == "u-1" && (tid == "t-home" || tid == "t-switch"), nil
			},
		)),
		httpmw.WithTenantErrorWriter(customErrWriter),
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawTenant = tenantguard.TenantIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	// Duplicate header -> 400 INVALID_TENANT
	reqDupH := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqDupH.Header.Add("x-tenant-id", "t1")
	reqDupH.Header.Add("x-tenant-id", "t2")
	recDupH := httptest.NewRecorder()
	hResolver.ServeHTTP(recDupH, reqDupH)
	if recDupH.Code != http.StatusBadRequest || customCode != "INVALID_TENANT" {
		t.Fatalf("duplicate header: code=%d errCode=%q", recDupH.Code, customCode)
	}

	// Duplicate query -> 400 INVALID_TENANT
	recDupQ := httptest.NewRecorder()
	hResolver.ServeHTTP(recDupQ, httptest.NewRequest(http.MethodGet, "/data?tenant_id=t1&tenant_id=t2", nil))
	if recDupQ.Code != http.StatusBadRequest || customCode != "INVALID_TENANT" {
		t.Fatalf("duplicate query: code=%d errCode=%q", recDupQ.Code, customCode)
	}

	// Control char -> 400 INVALID_TENANT
	reqCtrl := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqCtrl.Header.Set("x-tenant-id", "bad\nid")
	recCtrl := httptest.NewRecorder()
	hResolver.ServeHTTP(recCtrl, reqCtrl)
	if recCtrl.Code != http.StatusBadRequest || customCode != "INVALID_TENANT" {
		t.Fatalf("control char: code=%d errCode=%q", recCtrl.Code, customCode)
	}

	// Switched tenant via header takes precedence over context home tenant.
	reqSwitchH := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqSwitchH = reqSwitchH.WithContext(tenantguard.WithTenantID(reqSwitchH.Context(), "t-home"))
	reqSwitchH.Header.Set("x-tenant-id", "t-switch")
	reqSwitchH.Header.Set("X-User", "u-1")
	recSwitchH := httptest.NewRecorder()
	hResolver.ServeHTTP(recSwitchH, reqSwitchH)
	if recSwitchH.Code != http.StatusOK || sawTenant != "t-switch" {
		t.Fatalf("switched header failed: code=%d tenant=%q", recSwitchH.Code, sawTenant)
	}

	// Switched tenant via query.
	reqSwitchQ := httptest.NewRequest(http.MethodGet, "/data?tenant_id=t-switch", nil)
	reqSwitchQ.Header.Set("X-User", "u-1")
	recSwitchQ := httptest.NewRecorder()
	hResolver.ServeHTTP(recSwitchQ, reqSwitchQ)
	if recSwitchQ.Code != http.StatusOK || sawTenant != "t-switch" {
		t.Fatalf("switched query failed: code=%d tenant=%q", recSwitchQ.Code, sawTenant)
	}

	// Context fallback when no header/query sent.
	reqHome := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqHome = reqHome.WithContext(tenantguard.WithTenantID(reqHome.Context(), "t-home"))
	reqHome.Header.Set("X-User", "u-1")
	recHome := httptest.NewRecorder()
	hResolver.ServeHTTP(recHome, reqHome)
	if recHome.Code != http.StatusOK || sawTenant != "t-home" {
		t.Fatalf("home context failed: code=%d tenant=%q", recHome.Code, sawTenant)
	}

	// Missing identity -> 403 TENANT_FORBIDDEN
	reqNoID := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqNoID.Header.Set("x-tenant-id", "t-home")
	recNoID := httptest.NewRecorder()
	hResolver.ServeHTTP(recNoID, reqNoID)
	if recNoID.Code != http.StatusForbidden || customCode != "TENANT_FORBIDDEN" {
		t.Fatalf("missing identity: code=%d errCode=%q", recNoID.Code, customCode)
	}

	// Resolver error -> 403 fail closed
	reqErr := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqErr.Header.Set("x-tenant-id", "t-err")
	reqErr.Header.Set("X-User", "u-1")
	recErr := httptest.NewRecorder()
	hResolver.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusForbidden {
		t.Fatalf("resolver error expected 403, got %d", recErr.Code)
	}

	// Bypass role succeeds even for arbitrary tenant without membership.
	reqBypass := httptest.NewRequest(http.MethodGet, "/data", nil)
	reqBypass.Header.Set("x-tenant-id", "t-any")
	reqBypass.Header.Set("X-Role", "platform_admin")
	recBypass := httptest.NewRecorder()
	hResolver.ServeHTTP(recBypass, reqBypass)
	if recBypass.Code != http.StatusOK || sawTenant != "t-any" {
		t.Fatalf("bypass failed: code=%d tenant=%q", recBypass.Code, sawTenant)
	}

	// 2. WithMembershipChecker (UserID, Subject fallback, missing identity, error).
	hChecker := httpmw.RequireTenant(
		httpmw.WithPrincipalExtractor(func(r *http.Request) tenantguard.Principal {
			return tenantguard.Principal{
				UserID:  r.Header.Get("X-User"),
				Subject: r.Header.Get("X-Sub"),
			}
		}),
		httpmw.WithMembershipChecker(func(_ context.Context, uid, tid string) (bool, error) {
			return (uid == "u-1" || uid == "sub-1") && tid == "t-1", nil
		}),
	)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	reqSub := httptest.NewRequest(http.MethodGet, "/c", nil)
	reqSub.Header.Set("x-tenant-id", "t-1")
	reqSub.Header.Set("X-Sub", "sub-1")
	recSub := httptest.NewRecorder()
	hChecker.ServeHTTP(recSub, reqSub)
	if recSub.Code != http.StatusOK {
		t.Fatalf("checker subject fallback failed: %d", recSub.Code)
	}

	reqNoUser := httptest.NewRequest(http.MethodGet, "/c", nil)
	reqNoUser.Header.Set("x-tenant-id", "t-1")
	recNoUser := httptest.NewRecorder()
	hChecker.ServeHTTP(recNoUser, reqNoUser)
	if recNoUser.Code != http.StatusForbidden {
		t.Fatalf("checker missing user expected 403, got %d", recNoUser.Code)
	}

	reqDenied := httptest.NewRequest(http.MethodGet, "/c", nil)
	reqDenied.Header.Set("x-tenant-id", "t-other")
	reqDenied.Header.Set("X-User", "u-1")
	recDenied := httptest.NewRecorder()
	hChecker.ServeHTTP(recDenied, reqDenied)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("checker denied expected 403, got %d", recDenied.Code)
	}

	// 3. Context-injected MembershipResolver fails closed when no extractor.
	reqCtxRes := httptest.NewRequest(http.MethodGet, "/ctx", nil)
	reqCtxRes.Header.Set("x-tenant-id", "t-1")
	reqCtxRes = reqCtxRes.WithContext(tenantguard.WithMembershipResolver(
		reqCtxRes.Context(),
		tenantguard.MembershipResolverFunc(func(_ context.Context, _ tenantguard.Principal, _ string) (bool, error) {
			return true, nil
		}),
	))
	recCtxRes := httptest.NewRecorder()
	httpmw.RequireTenant()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recCtxRes, reqCtxRes)
	if recCtxRes.Code != http.StatusForbidden {
		t.Fatalf("context resolver without principal expected 403, got %d", recCtxRes.Code)
	}
}

func TestLogger_SkipPathsRouteResolverMinStatusAndSlowThreshold(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	customLog := slog.New(slog.NewJSONHandler(&logBuf, nil))

	mw := httpmw.Logger(
		httpmw.WithLogger(customLog),
		httpmw.WithSkipPaths("/healthz", "/internal/", "  "),
		httpmw.WithRouteResolver(func(r *http.Request) string {
			if strings.HasPrefix(r.URL.Path, "/reset/") {
				return "/reset/{token}"
			}
			return ""
		}),
		httpmw.WithMinStatus(http.StatusBadRequest),
		httpmw.WithSlowThreshold(15*time.Millisecond),
	)

	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/slow":
			time.Sleep(20 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/reset/"):
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))

	// Skipped exact & prefix paths emit no log.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/internal/metrics", nil))
	// Fast 200 filtered out by MinStatus + SlowThreshold.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/fast", nil))
	if logBuf.Len() != 0 {
		t.Fatalf("expected zero logs for skipped/fast-200 requests, got %q", logBuf.String())
	}

	// 401 on sensitive token route logs redacted route template.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/reset/secret-tok-999", nil))
	if !strings.Contains(logBuf.String(), `"/reset/{token}"`) || strings.Contains(logBuf.String(), "secret-tok-999") {
		t.Fatalf("expected redacted route template in log, got %q", logBuf.String())
	}

	// Slow 200 logged via SlowThreshold.
	logBuf.Reset()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/slow", nil))
	if !strings.Contains(logBuf.String(), `"/slow"`) {
		t.Fatalf("expected slow request log, got %q", logBuf.String())
	}

	// Nil URL safety.
	nilReq := &http.Request{Method: http.MethodGet}
	httpmw.Logger(httpmw.WithLogger(customLog))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(httptest.NewRecorder(), nilReq)
}

func TestLoopbackOnly_EdgeCache_Permissions_AndStrategyErrorWriters(t *testing.T) {
	t.Parallel()

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// 1. LoopbackOnly: direct IPv4/IPv6 allowed, non-loopback & forwarded rejected.
	lo := httpmw.LoopbackOnly(nil)(okHandler)

	reqV4 := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqV4.RemoteAddr = "127.0.0.1:51234"
	recV4 := httptest.NewRecorder()
	lo.ServeHTTP(recV4, reqV4)
	if recV4.Code != http.StatusOK {
		t.Fatalf("loopback IPv4 expected 200, got %d", recV4.Code)
	}

	reqV6 := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqV6.RemoteAddr = "[::1]:51234"
	recV6 := httptest.NewRecorder()
	lo.ServeHTTP(recV6, reqV6)
	if recV6.Code != http.StatusOK {
		t.Fatalf("loopback IPv6 expected 200, got %d", recV6.Code)
	}

	reqExt := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqExt.RemoteAddr = "203.0.113.5:443"
	recExt := httptest.NewRecorder()
	lo.ServeHTTP(recExt, reqExt)
	if recExt.Code != http.StatusNotFound {
		t.Fatalf("non-loopback expected 404, got %d", recExt.Code)
	}

	for _, hdr := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded"} {
		reqFwd := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		reqFwd.RemoteAddr = "127.0.0.1:51234"
		reqFwd.Header.Set(hdr, "203.0.113.5")
		recFwd := httptest.NewRecorder()
		lo.ServeHTTP(recFwd, reqFwd)
		if recFwd.Code != http.StatusNotFound {
			t.Fatalf("proxied header %s expected 404, got %d", hdr, recFwd.Code)
		}
	}

	// Custom status, allowForwarded, and ErrorWriter.
	loCustom := httpmw.LoopbackOnly(
		httpmw.WithLoopbackOnlyStatus(http.StatusForbidden),
		httpmw.WithLoopbackOnlyAllowForwarded(true),
		httpmw.WithLoopbackOnlyErrorWriter(func(w http.ResponseWriter, _ *http.Request, status int, code, _ string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(code))
		}),
	)(okHandler)

	reqFwdAllowed := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqFwdAllowed.RemoteAddr = "127.0.0.1:51234"
	reqFwdAllowed.Header.Set("X-Forwarded-For", "10.0.0.1")
	recFwdOK := httptest.NewRecorder()
	loCustom.ServeHTTP(recFwdOK, reqFwdAllowed)
	if recFwdOK.Code != http.StatusOK {
		t.Fatalf("allowForwarded expected 200, got %d", recFwdOK.Code)
	}

	reqExtCustom := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqExtCustom.RemoteAddr = "198.51.100.1:8080"
	recExtCustom := httptest.NewRecorder()
	loCustom.ServeHTTP(recExtCustom, reqExtCustom)
	if recExtCustom.Code != http.StatusForbidden || recExtCustom.Body.String() != "LOOPBACK_ONLY" {
		t.Fatalf("custom LoopbackOnly failed: code=%d body=%q", recExtCustom.Code, recExtCustom.Body.String())
	}

	// 2. EdgeCache & EdgeCacheWithConfig.
	recEC := httptest.NewRecorder()
	recEC.Header().Set("Pragma", "no-cache")
	recEC.Header().Set("Vary", "User-Agent, origin")
	httpmw.EdgeCache(60)(okHandler).ServeHTTP(recEC, httptest.NewRequest(http.MethodGet, "/pub", nil))
	if recEC.Header().Get("Cache-Control") != "public, s-maxage=60, stale-while-revalidate=120" ||
		recEC.Header().Get("Pragma") != "" ||
		recEC.Header().Get("Vary") != "User-Agent, origin, Accept-Encoding" {
		t.Fatalf("EdgeCache headers mismatch: cc=%q pragma=%q vary=%q",
			recEC.Header().Get("Cache-Control"), recEC.Header().Get("Pragma"), recEC.Header().Get("Vary"))
	}

	recClamp := httptest.NewRecorder()
	httpmw.EdgeCache(0)(okHandler).ServeHTTP(recClamp, httptest.NewRequest(http.MethodGet, "/zero", nil))
	if recClamp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("EdgeCache(0) expected no-store, got %q", recClamp.Header().Get("Cache-Control"))
	}

	recCustomEC := httptest.NewRecorder()
	httpmw.EdgeCacheWithConfig(httpmw.EdgeCacheConfig{MaxAge: 45})(okHandler).ServeHTTP(recCustomEC, httptest.NewRequest(http.MethodGet, "/default-vary", nil))
	if recCustomEC.Header().Get("Cache-Control") != "public, s-maxage=45" || recCustomEC.Header().Get("Vary") != "Accept-Encoding, Origin" {
		t.Fatalf("EdgeCacheWithConfig default vary mismatch: cc=%q vary=%q", recCustomEC.Header().Get("Cache-Control"), recCustomEC.Header().Get("Vary"))
	}

	// 3. RequirePermissionWithOptions & RequireAnyPermissionWithOptions with custom ErrorWriter.
	permCustom := httpmw.RequirePermissionWithOptions("orders:write",
		nil,
		httpmw.WithPermissionErrorWriter(func(w http.ResponseWriter, _ *http.Request, status int, code, _ string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("custom:" + code))
		}),
	)(okHandler)
	recPerm := httptest.NewRecorder()
	permCustom.ServeHTTP(recPerm, httptest.NewRequest(http.MethodPost, "/orders", nil))
	if recPerm.Code != http.StatusForbidden || recPerm.Body.String() != "custom:FORBIDDEN" {
		t.Fatalf("RequirePermissionWithOptions failed: code=%d body=%q", recPerm.Code, recPerm.Body.String())
	}

	anyCustom := httpmw.RequireAnyPermissionWithOptions([]string{"a", "b"},
		httpmw.WithPermissionErrorWriter(func(w http.ResponseWriter, _ *http.Request, status int, code, _ string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("any:" + code))
		}),
	)(okHandler)
	recAny := httptest.NewRecorder()
	anyCustom.ServeHTTP(recAny, httptest.NewRequest(http.MethodPost, "/orders", nil))
	if recAny.Code != http.StatusForbidden || recAny.Body.String() != "any:FORBIDDEN" {
		t.Fatalf("RequireAnyPermissionWithOptions failed: code=%d body=%q", recAny.Code, recAny.Body.String())
	}
	reqAnyOK := httptest.NewRequest(http.MethodPost, "/orders", nil)
	reqAnyOK = reqAnyOK.WithContext(rbaccontext.WithPermissions(reqAnyOK.Context(), []string{"b"}))
	recAnyOK := httptest.NewRecorder()
	anyCustom.ServeHTTP(recAnyOK, reqAnyOK)
	if recAnyOK.Code != http.StatusOK {
		t.Fatalf("RequireAnyPermissionWithOptions allowed path failed: %d", recAnyOK.Code)
	}

	// 4. FeatureGateConfig.ErrorWriter.
	hFeat := httpmw.RequireFeature("flag_x", httpmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, _, _ string) (bool, error) { return false, nil },
		ErrorWriter: func(w http.ResponseWriter, _ *http.Request, status int, code, msg string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(code + "|" + msg))
		},
	})(okHandler)
	recFeat := httptest.NewRecorder()
	hFeat.ServeHTTP(recFeat, httptest.NewRequest(http.MethodGet, "/f", nil))
	if recFeat.Code != http.StatusForbidden || !strings.HasPrefix(recFeat.Body.String(), "FEATURE_DISABLED|") {
		t.Fatalf("FeatureGateConfig.ErrorWriter failed: code=%d body=%q", recFeat.Code, recFeat.Body.String())
	}

	// 5. ImpersonationGuardConfig.OnDeniedWriter.
	hImp := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			return impersonation.Session{SessionID: "s1", ActorID: "a1", SubjectID: "u1", Mode: impersonation.ModeReadOnly}, true
		},
		OnDeniedWriter: func(w http.ResponseWriter, _ *http.Request, s impersonation.Session, d impersonation.Decision) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(s.SessionID + ":" + d.Reason))
		},
	})(okHandler)
	recImp := httptest.NewRecorder()
	hImp.ServeHTTP(recImp, httptest.NewRequest(http.MethodPost, "/mutate", nil))
	if recImp.Code != http.StatusForbidden || !strings.HasPrefix(recImp.Body.String(), "s1:") {
		t.Fatalf("ImpersonationGuard OnDeniedWriter failed: code=%d body=%q", recImp.Code, recImp.Body.String())
	}
}

type failingIdempotencyStore struct {
	lockErr error
}

func (f failingIdempotencyStore) Lock(context.Context, string) (bool, *httpmw.IdempotencyRecord, error) {
	return false, nil, f.lockErr
}
func (f failingIdempotencyStore) Save(context.Context, string, httpmw.IdempotencyResponse) error {
	return nil
}
func (f failingIdempotencyStore) Unlock(context.Context, string) error { return nil }
func (f failingIdempotencyStore) Delete(context.Context, string) error { return nil }

func TestIdempotency_StdlibZeroPGXFullLifecycle(t *testing.T) {
	t.Parallel()

	// Nil store passthrough.
	recNilStore := httptest.NewRecorder()
	httpmw.Idempotency(nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recNilStore, httptest.NewRequest(http.MethodPost, "/nil", nil))
	if recNilStore.Code != http.StatusOK {
		t.Fatalf("nil store passthrough failed: %d", recNilStore.Code)
	}

	// MemoryIdempotencyStore unit edge cases (empty key, Lock/Save/Unlock/Delete).
	mem := httpmw.NewMemoryIdempotencyStore()
	if _, _, err := mem.Lock(context.Background(), ""); err == nil {
		t.Fatal("expected error on empty Lock key")
	}
	if err := mem.Save(context.Background(), "", httpmw.IdempotencyResponse{}); err == nil {
		t.Fatal("expected error on empty Save key")
	}
	if err := mem.Unlock(context.Background(), ""); err == nil {
		t.Fatal("expected error on empty Unlock key")
	}
	if err := mem.Delete(context.Background(), ""); err == nil {
		t.Fatal("expected error on empty Delete key")
	}
	if _, _, err := mem.Lock(context.Background(), "k-inprog"); err != nil {
		t.Fatal(err)
	}
	if exists, rec, err := mem.Lock(context.Background(), "k-inprog"); err != nil || !exists || rec.Status != httpmw.IdempotencyStatusInProgress {
		t.Fatalf("expected existing IN_PROGRESS record, got exists=%t rec=%+v err=%v", exists, rec, err)
	}
	if err := mem.Delete(context.Background(), "k-inprog"); err != nil {
		t.Fatal(err)
	}

	// Full middleware with KeyScope, MaxResponseBytes, EnforceHeader, ErrorWriter.
	calls := 0
	mw := httpmw.Idempotency(
		mem,
		nil,
		httpmw.WithIdempotencyHeaderName("X-Idem-Key"),
		httpmw.WithIdempotencyEnforceHeader(true),
		httpmw.WithIdempotencyIgnoredMethods(http.MethodGet, http.MethodHead),
		httpmw.WithIdempotencyStatusCodeMatcher(func(code int) bool { return code >= 200 && code < 500 }),
		httpmw.WithIdempotencyKeyScope(func(r *http.Request) string { return r.Header.Get("X-Tenant") }),
		httpmw.WithIdempotencyMaxResponseBytes(32),
		httpmw.WithIdempotencyErrorWriter(func(w http.ResponseWriter, _ *http.Request, status int, code, _ string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("err:" + code))
		}),
	)

	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/panic":
			panic("boom-idem")
		case "/err500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("fail"))
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 64)))
		default:
			w.Header().Set("X-Custom", "v1")
			w.WriteHeader(http.StatusCreated)
			w.WriteHeader(http.StatusAccepted) // duplicate ignored
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if r.Method == http.MethodPost {
				if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); !ok || u.Unwrap() == nil {
					t.Error("expected Unwrap()")
				}
			}
			_, _ = w.Write([]byte(`{"id":1}`))
		}
	}))

	// Ignored GET passes through without key.
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/orders", nil))
	if recGet.Code != http.StatusCreated {
		t.Fatalf("GET expected 201, got %d", recGet.Code)
	}

	// Missing enforced header -> 400.
	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, httptest.NewRequest(http.MethodPost, "/orders", nil))
	if recMissing.Code != http.StatusBadRequest || recMissing.Body.String() != "err:MISSING_IDEMPOTENCY_KEY" {
		t.Fatalf("missing key failed: code=%d body=%q", recMissing.Code, recMissing.Body.String())
	}

	// Optional missing key (EnforceHeader false) passes through, and default statusCodeMatcher saves 200.
	defIdemH := httpmw.Idempotency(mem)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	recOpt := httptest.NewRecorder()
	defIdemH.ServeHTTP(recOpt, httptest.NewRequest(http.MethodPost, "/opt", nil))
	if recOpt.Code != http.StatusOK {
		t.Fatalf("optional missing key expected 200, got %d", recOpt.Code)
	}
	reqDefKey := httptest.NewRequest(http.MethodPost, "/opt", nil)
	reqDefKey.Header.Set(httpmw.DefaultIdempotencyHeader, "k-def-matcher")
	recDefKey := httptest.NewRecorder()
	defIdemH.ServeHTTP(recDefKey, reqDefKey)
	if recDefKey.Code != http.StatusOK {
		t.Fatalf("default matcher POST expected 200, got %d", recDefKey.Code)
	}

	// First scoped POST executes & caches; second replays; other tenant isolates.
	calls = 0
	req1 := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req1.Header.Set("X-Idem-Key", "k1")
	req1.Header.Set("X-Tenant", "t-a")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated || calls != 1 {
		t.Fatalf("first POST failed: code=%d calls=%d", rec1.Code, calls)
	}

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req1.Clone(context.Background()))
	if rec2.Code != http.StatusCreated || calls != 1 || rec2.Header().Get("X-Cache-Lookup") != "HIT - Idempotency" || rec2.Header().Get("X-Custom") != "v1" {
		t.Fatalf("replay POST failed: code=%d calls=%d hit=%q", rec2.Code, calls, rec2.Header().Get("X-Cache-Lookup"))
	}

	reqOther := httptest.NewRequest(http.MethodPost, "/orders", nil)
	reqOther.Header.Set("X-Idem-Key", "k1")
	reqOther.Header.Set("X-Tenant", "t-b")
	recOther := httptest.NewRecorder()
	h.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusCreated || calls != 2 {
		t.Fatalf("other tenant should execute independently: code=%d calls=%d", recOther.Code, calls)
	}

	// In-progress lock conflict -> 409.
	reqConflict := httptest.NewRequest(http.MethodPost, "/orders", nil)
	reqConflict.Header.Set("X-Idem-Key", "inprog")
	reqConflict.Header.Set("X-Tenant", "t-a")
	_, _, _ = mem.Lock(context.Background(), idempotency.BuildStorageKey(func(r *http.Request) string {
		return r.Header.Get("X-Tenant")
	}, reqConflict, "inprog"))
	recConflict := httptest.NewRecorder()
	h.ServeHTTP(recConflict, reqConflict)
	if recConflict.Code != http.StatusConflict || recConflict.Body.String() != "err:IDEMPOTENCY_IN_PROGRESS" {
		t.Fatalf("in-progress conflict failed: code=%d body=%q", recConflict.Code, recConflict.Body.String())
	}

	// 5xx unlocks key for retry.
	req500 := httptest.NewRequest(http.MethodPost, "/err500", nil)
	req500.Header.Set("X-Idem-Key", "k-500")
	req500.Header.Set("X-Tenant", "t-a")
	rec500 := httptest.NewRecorder()
	h.ServeHTTP(rec500, req500)
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec500.Code)
	}

	// Oversized response (> 32 bytes) streams cleanly and unlocks.
	reqBig := httptest.NewRequest(http.MethodPost, "/big", nil)
	reqBig.Header.Set("X-Idem-Key", "k-big")
	reqBig.Header.Set("X-Tenant", "t-a")
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusOK || recBig.Body.Len() != 64 {
		t.Fatalf("oversized response failed: code=%d len=%d", recBig.Code, recBig.Body.Len())
	}

	// Panic unlocks and re-panics.
	func() {
		defer func() {
			if rec := recover(); rec != "boom-idem" {
				t.Fatalf("expected boom-idem panic, got %v", rec)
			}
		}()
		reqPanic := httptest.NewRequest(http.MethodPost, "/panic", nil)
		reqPanic.Header.Set("X-Idem-Key", "k-panic")
		reqPanic.Header.Set("X-Tenant", "t-a")
		h.ServeHTTP(httptest.NewRecorder(), reqPanic)
	}()

	// Store Lock failure -> 500 (default JSON writer).
	hFail := httpmw.Idempotency(failingIdempotencyStore{lockErr: errors.New("store down")})(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
	)
	reqFail := httptest.NewRequest(http.MethodPost, "/fail", nil)
	reqFail.Header.Set(httpmw.DefaultIdempotencyHeader, "k-fail")
	recFail := httptest.NewRecorder()
	hFail.ServeHTTP(recFail, reqFail)
	if recFail.Code != http.StatusInternalServerError || !strings.Contains(recFail.Body.String(), "IDEMPOTENCY_STORE_ERROR") {
		t.Fatalf("store error failed: code=%d body=%q", recFail.Code, recFail.Body.String())
	}
}
