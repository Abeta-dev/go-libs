// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/abeta-dev/go-libs/tenantguard"
)

func TestRequireFeature(t *testing.T) {
	t.Parallel()

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// 1. Enabled via default tenantguard context extractor.
	var gotTenant, gotFlag string
	hEnabled := httpmw.RequireFeature("  beta_export  ", httpmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, tenantID, flagKey string) (bool, error) {
			gotTenant = tenantID
			gotFlag = flagKey
			return tenantID == "tenant-1" && flagKey == "beta_export", nil
		},
	})(okHandler)

	req := httptest.NewRequest(http.MethodGet, "/export", nil)
	req = req.WithContext(tenantguard.WithTenantID(req.Context(), "tenant-1"))
	rec := httptest.NewRecorder()
	hEnabled.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotTenant != "tenant-1" || gotFlag != "beta_export" {
		t.Fatalf("enabled path failed: code=%d tenant=%q flag=%q", rec.Code, gotTenant, gotFlag)
	}

	// 2. Fallback to httpmw.WithTenantContext when tenantguard context is absent.
	reqFallback := httptest.NewRequest(http.MethodGet, "/export", nil)
	reqFallback = reqFallback.WithContext(httpmw.WithTenantContext(reqFallback.Context(), "tenant-1"))
	recFallback := httptest.NewRecorder()
	hEnabled.ServeHTTP(recFallback, reqFallback)
	if recFallback.Code != http.StatusOK {
		t.Fatalf("httpmw tenant fallback failed: code=%d", recFallback.Code)
	}

	// 3. Disabled returns 403 JSON {"error":{"code":"FEATURE_DISABLED","message":"..."}}.
	reqDenied := httptest.NewRequest(http.MethodGet, "/export", nil)
	reqDenied = reqDenied.WithContext(tenantguard.WithTenantID(reqDenied.Context(), "tenant-2"))
	recDenied := httptest.NewRecorder()
	hEnabled.ServeHTTP(recDenied, reqDenied)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when disabled, got %d", recDenied.Code)
	}
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recDenied.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON error payload: %v (%s)", err, recDenied.Body.String())
	}
	if payload.Error.Code != "FEATURE_DISABLED" || !strings.Contains(payload.Error.Message, "beta_export") {
		t.Fatalf("unexpected error payload: %+v", payload)
	}

	// 4. Custom TenantExtractor & Bypass.
	hCustom := httpmw.RequireFeature("ops_flag", httpmw.FeatureGateConfig{
		TenantExtractor: func(r *http.Request) string { return r.Header.Get("X-Custom-Tenant") },
		Bypass:          func(r *http.Request) bool { return r.URL.Path == "/healthz" },
		Evaluator: func(_ context.Context, tenantID, _ string) (bool, error) {
			return tenantID == "allowed-tenant", nil
		},
	})(okHandler)

	recBypass := httptest.NewRecorder()
	hCustom.ServeHTTP(recBypass, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recBypass.Code != http.StatusOK {
		t.Fatalf("bypass failed: code=%d", recBypass.Code)
	}

	reqCustom := httptest.NewRequest(http.MethodGet, "/api", nil)
	reqCustom.Header.Set("X-Custom-Tenant", "  allowed-tenant ")
	recCustom := httptest.NewRecorder()
	hCustom.ServeHTTP(recCustom, reqCustom)
	if recCustom.Code != http.StatusOK {
		t.Fatalf("custom extractor failed: code=%d", recCustom.Code)
	}

	// 5. Evaluator error: fail-closed by default, fail-open when configured.
	evalErr := errors.New("flag backend timeout")
	hFailClosed := httpmw.RequireFeature("strict_flag", httpmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, _, _ string) (bool, error) { return false, evalErr },
	})(okHandler)
	recFC := httptest.NewRecorder()
	hFailClosed.ServeHTTP(recFC, httptest.NewRequest(http.MethodGet, "/api", nil))
	if recFC.Code != http.StatusForbidden {
		t.Fatalf("expected 403 fail-closed on evaluator error, got %d", recFC.Code)
	}

	hFailOpen := httpmw.RequireFeature("soft_flag", httpmw.FeatureGateConfig{
		OnErrorFailOpen: true,
		Evaluator:       func(_ context.Context, _, _ string) (bool, error) { return false, evalErr },
	})(okHandler)
	recFO := httptest.NewRecorder()
	hFailOpen.ServeHTTP(recFO, httptest.NewRequest(http.MethodGet, "/api", nil))
	if recFO.Code != http.StatusOK {
		t.Fatalf("expected 200 fail-open on evaluator error, got %d", recFO.Code)
	}

	// 6. Nil Evaluator fails closed (also exercises empty flagKey message).
	hNilEval := httpmw.RequireFeature("", httpmw.FeatureGateConfig{})(okHandler)
	recNil := httptest.NewRecorder()
	hNilEval.ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/api", nil))
	if recNil.Code != http.StatusForbidden || !strings.Contains(recNil.Body.String(), `"feature is disabled"`) {
		t.Fatalf("nil evaluator failed: code=%d body=%s", recNil.Code, recNil.Body.String())
	}
}

func ExampleRequireFeature() {
	handler := httpmw.RequireFeature("export_v2", httpmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, tenantID, _ string) (bool, error) {
			return tenantID == "tenant-a", nil
		},
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("allowed"))
	}))

	req := httptest.NewRequest(http.MethodGet, "/export", nil)
	req = req.WithContext(tenantguard.WithTenantID(req.Context(), "tenant-a"))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	fmt.Println(rec.Code, rec.Body.String())
	// Output:
	// 200 allowed
}
