// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/tenantguard"
	"github.com/gin-gonic/gin"
)

func TestRequireFeature(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	// 1. Enabled via Gin context "tenant_id" key.
	var gotTenant, gotFlag string
	r := gin.New()
	r.GET("/gin-tenant", func(c *gin.Context) {
		c.Set(ginmw.DefaultTenantContextKey, "tenant-a")
		c.Next()
	}, ginmw.RequireFeature("  beta_search  ", ginmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, tenantID, flagKey string) (bool, error) {
			gotTenant = tenantID
			gotFlag = flagKey
			return tenantID == "tenant-a", nil
		},
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/gin-tenant", nil))
	if rec.Code != http.StatusOK || gotTenant != "tenant-a" || gotFlag != "beta_search" {
		t.Fatalf("gin tenant path failed: code=%d tenant=%q flag=%q", rec.Code, gotTenant, gotFlag)
	}

	// 2. Fallback to tenantguard.TenantIDFromContext when Gin key absent.
	rTG := gin.New()
	rTG.GET("/tg", ginmw.RequireFeature("beta_search", ginmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, tenantID, _ string) (bool, error) {
			return tenantID == "tenant-tg", nil
		},
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	reqTG := httptest.NewRequest(http.MethodGet, "/tg", nil)
	reqTG = reqTG.WithContext(tenantguard.WithTenantID(reqTG.Context(), "tenant-tg"))
	recTG := httptest.NewRecorder()
	rTG.ServeHTTP(recTG, reqTG)
	if recTG.Code != http.StatusOK {
		t.Fatalf("tenantguard fallback failed: code=%d", recTG.Code)
	}

	// 3. Disabled returns 403 JSON {"error":{"code":"FEATURE_DISABLED","message":"..."}}.
	recDenied := httptest.NewRecorder()
	rTG.ServeHTTP(recDenied, httptest.NewRequest(http.MethodGet, "/tg", nil))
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
		t.Fatalf("invalid JSON payload: %v", err)
	}
	if payload.Error.Code != "FEATURE_DISABLED" || !strings.Contains(payload.Error.Message, "beta_search") {
		t.Fatalf("unexpected error payload: %+v", payload)
	}

	// 4. Custom TenantExtractor & Bypass.
	rCustom := gin.New()
	rCustom.Use(ginmw.RequireFeature("ops_feature", ginmw.FeatureGateConfig{
		TenantExtractor: func(c *gin.Context) string { return c.GetHeader("X-Org") },
		Bypass:          func(c *gin.Context) bool { return c.Request.URL.Path == "/healthz" },
		Evaluator: func(_ context.Context, tenantID, _ string) (bool, error) {
			return tenantID == "org-1", nil
		},
	}))
	rCustom.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })
	rCustom.GET("/api", func(c *gin.Context) { c.Status(http.StatusOK) })

	recBypass := httptest.NewRecorder()
	rCustom.ServeHTTP(recBypass, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recBypass.Code != http.StatusOK {
		t.Fatalf("bypass failed: code=%d", recBypass.Code)
	}
	reqCustom := httptest.NewRequest(http.MethodGet, "/api", nil)
	reqCustom.Header.Set("X-Org", "org-1")
	recCustom := httptest.NewRecorder()
	rCustom.ServeHTTP(recCustom, reqCustom)
	if recCustom.Code != http.StatusOK {
		t.Fatalf("custom extractor failed: code=%d", recCustom.Code)
	}

	// 5. Evaluator error: fail-closed vs fail-open.
	evalErr := errors.New("store error")
	rErr := gin.New()
	rErr.GET("/closed", ginmw.RequireFeature("strict_flag", ginmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, _, _ string) (bool, error) { return false, evalErr },
	}), func(c *gin.Context) { c.Status(http.StatusOK) })
	rErr.GET("/open", ginmw.RequireFeature("soft_flag", ginmw.FeatureGateConfig{
		OnErrorFailOpen: true,
		Evaluator:       func(_ context.Context, _, _ string) (bool, error) { return false, evalErr },
	}), func(c *gin.Context) { c.Status(http.StatusOK) })
	rErr.GET("/nil", ginmw.RequireFeature("", ginmw.FeatureGateConfig{}), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	recFC := httptest.NewRecorder()
	rErr.ServeHTTP(recFC, httptest.NewRequest(http.MethodGet, "/closed", nil))
	if recFC.Code != http.StatusForbidden {
		t.Fatalf("expected 403 fail-closed, got %d", recFC.Code)
	}
	recFO := httptest.NewRecorder()
	rErr.ServeHTTP(recFO, httptest.NewRequest(http.MethodGet, "/open", nil))
	if recFO.Code != http.StatusOK {
		t.Fatalf("expected 200 fail-open, got %d", recFO.Code)
	}
	recNil := httptest.NewRecorder()
	rErr.ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/nil", nil))
	if recNil.Code != http.StatusForbidden || !strings.Contains(recNil.Body.String(), `"feature is disabled"`) {
		t.Fatalf("nil evaluator failed: code=%d body=%s", recNil.Code, recNil.Body.String())
	}
}

func ExampleRequireFeature() {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/reports", ginmw.RequireFeature("reports_v2", ginmw.FeatureGateConfig{
		Evaluator: func(_ context.Context, tenantID, _ string) (bool, error) {
			return tenantID == "tenant-1", nil
		},
	}), func(c *gin.Context) {
		c.String(http.StatusOK, "enabled")
	})

	req := httptest.NewRequest(http.MethodGet, "/reports", nil)
	req = req.WithContext(tenantguard.WithTenantID(req.Context(), "tenant-1"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	fmt.Println(rec.Code, rec.Body.String())
	// Output:
	// 200 enabled
}
