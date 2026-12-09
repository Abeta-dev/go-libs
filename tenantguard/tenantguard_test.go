// SPDX-License-Identifier: MIT

package tenantguard_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/tenantguard"
)

func TestContextHelpers(t *testing.T) {
	t.Parallel()

	// Nil context is safe on both read and write.
	var nilCtx context.Context
	if got := tenantguard.TenantIDFromContext(nilCtx); got != "" {
		t.Fatalf("TenantIDFromContext(nil) = %q, want empty", got)
	}
	ctx := tenantguard.WithTenantID(nilCtx, "  tenant-123  ")
	if got := tenantguard.TenantIDFromContext(ctx); got != "tenant-123" {
		t.Fatalf("TenantIDFromContext(ctx) = %q, want %q", got, "tenant-123")
	}
	if got := tenantguard.TenantIDFromContext(context.Background()); got != "" {
		t.Fatalf("TenantIDFromContext(empty) = %q, want empty", got)
	}
}

func TestRequireTenant_AuthorizedAndCustomHeader(t *testing.T) {
	t.Parallel()

	var checkedUser, checkedTenant string
	mw := tenantguard.RequireTenant(tenantguard.Config{
		HeaderName: "X-Workspace-ID",
		ExtractUserID: func(r *http.Request) string {
			return r.Header.Get("X-User-ID")
		},
		Checker: func(_ context.Context, userID, tenantID string) (bool, error) {
			checkedUser = userID
			checkedTenant = tenantID
			return userID == "user-1" && tenantID == "tenant-a", nil
		},
	})

	var gotTenant string
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTenant = tenantguard.TenantIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/resources", nil)
	req.Header.Set("X-Workspace-ID", " tenant-a ")
	req.Header.Set("X-User-ID", " user-1 ")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if checkedUser != "user-1" || checkedTenant != "tenant-a" || gotTenant != "tenant-a" {
		t.Fatalf("unexpected verification result: user=%q tenant=%q ctx=%q", checkedUser, checkedTenant, gotTenant)
	}
}

func TestRequireTenant_Rejections(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		cfg        tenantguard.Config
		tenantHdr  string
		userHdr    string
		wantStatus int
		wantCode   string
	}{
		{
			name: "missing tenant header returns 400",
			cfg: tenantguard.Config{
				ExtractUserID: func(r *http.Request) string { return "user-1" },
				Checker:       func(context.Context, string, string) (bool, error) { return true, nil },
			},
			tenantHdr:  "   ",
			wantStatus: http.StatusBadRequest,
			wantCode:   "TENANT_REQUIRED",
		},
		{
			name:       "nil extractor fails closed with 403",
			cfg:        tenantguard.Config{Checker: func(context.Context, string, string) (bool, error) { return true, nil }},
			tenantHdr:  "tenant-a",
			wantStatus: http.StatusForbidden,
			wantCode:   "TENANT_FORBIDDEN",
		},
		{
			name:       "nil checker fails closed with 403",
			cfg:        tenantguard.Config{ExtractUserID: func(*http.Request) string { return "user-1" }},
			tenantHdr:  "tenant-a",
			wantStatus: http.StatusForbidden,
			wantCode:   "TENANT_FORBIDDEN",
		},
		{
			name: "empty user id fails closed with 403",
			cfg: tenantguard.Config{
				ExtractUserID: func(*http.Request) string { return "  " },
				Checker:       func(context.Context, string, string) (bool, error) { return true, nil },
			},
			tenantHdr:  "tenant-a",
			wantStatus: http.StatusForbidden,
			wantCode:   "TENANT_FORBIDDEN",
		},
		{
			name: "cross-tenant IDOR attempt returns 403",
			cfg: tenantguard.Config{
				ExtractUserID: func(r *http.Request) string { return r.Header.Get("X-User-ID") },
				Checker: func(_ context.Context, userID, tenantID string) (bool, error) {
					return userID == "user-1" && tenantID == "tenant-a", nil
				},
			},
			tenantHdr:  "tenant-b",
			userHdr:    "user-1",
			wantStatus: http.StatusForbidden,
			wantCode:   "TENANT_FORBIDDEN",
		},
		{
			name: "checker error fails closed with 403",
			cfg: tenantguard.Config{
				ExtractUserID: func(*http.Request) string { return "user-1" },
				Checker:       func(context.Context, string, string) (bool, error) { return false, errors.New("db unavailable") },
			},
			tenantHdr:  "tenant-a",
			wantStatus: http.StatusForbidden,
			wantCode:   "TENANT_FORBIDDEN",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			downstreamCalled := false
			handler := tenantguard.RequireTenant(tc.cfg)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				downstreamCalled = true
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/entities", nil)
			if tc.tenantHdr != "" {
				req.Header.Set(tenantguard.DefaultHeaderName, tc.tenantHdr)
			}
			if tc.userHdr != "" {
				req.Header.Set("X-User-ID", tc.userHdr)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if downstreamCalled {
				t.Fatalf("downstream handler must not be called on rejection")
			}
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantCode) {
				t.Fatalf("expected error code %q in body %s", tc.wantCode, rec.Body.String())
			}
		})
	}
}

func TestRequireTenant_Bypass(t *testing.T) {
	t.Parallel()

	checkerCalled := false
	mw := tenantguard.RequireTenant(tenantguard.Config{
		AllowBypass: func(r *http.Request) bool {
			return r.Header.Get("X-Platform-Admin") == "true"
		},
		Checker: func(context.Context, string, string) (bool, error) {
			checkerCalled = true
			return false, nil
		},
	})

	var gotTenant string
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTenant = tenantguard.TenantIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	// Bypass without tenant header
	req1 := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req1.Header.Set("X-Platform-Admin", "true")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || gotTenant != "" {
		t.Fatalf("bypass without header failed: status=%d tenant=%q", rec1.Code, gotTenant)
	}

	// Bypass with optional target tenant header
	req2 := httptest.NewRequest(http.MethodGet, "/admin/tenants", nil)
	req2.Header.Set("X-Platform-Admin", "true")
	req2.Header.Set("X-Tenant-ID", "tenant-target")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || gotTenant != "tenant-target" {
		t.Fatalf("bypass with header failed: status=%d tenant=%q", rec2.Code, gotTenant)
	}

	if checkerCalled {
		t.Fatalf("membership checker should not run when AllowBypass returns true")
	}
}
