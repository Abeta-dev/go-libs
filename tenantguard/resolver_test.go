// SPDX-License-Identifier: MIT

package tenantguard_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/tenantguard"
)

func TestMembershipResolverContextAndFunc(t *testing.T) {
	t.Parallel()

	var nilCtx context.Context
	if got := tenantguard.MembershipResolverFromContext(nilCtx); got != nil {
		t.Fatalf("expected nil resolver from nil context, got %v", got)
	}
	if got := tenantguard.MembershipResolverFromContext(context.Background()); got != nil {
		t.Fatalf("expected nil resolver from empty context, got %v", got)
	}

	var nilFunc tenantguard.MembershipResolverFunc
	ok, err := nilFunc.HasMembership(context.Background(), tenantguard.Principal{UserID: "u1"}, "t1")
	if ok || err != nil {
		t.Fatalf("nil MembershipResolverFunc should fail closed (false, nil), got (%v, %v)", ok, err)
	}

	resolver := tenantguard.MembershipResolverFunc(func(_ context.Context, p tenantguard.Principal, tid string) (bool, error) {
		return p.Subject == "sub-1" && tid == "t-1", nil
	})
	ctx := tenantguard.WithMembershipResolver(nilCtx, resolver)
	if got := tenantguard.MembershipResolverFromContext(ctx); got == nil {
		t.Fatal("expected resolver in derived context")
	}

	ok, err = resolver.HasMembership(ctx, tenantguard.Principal{Subject: "sub-1", Roles: []string{"member"}}, "t-1")
	if !ok || err != nil {
		t.Fatalf("expected true, nil; got (%v, %v)", ok, err)
	}
}

func TestRequireTenant_WithMembershipResolver(t *testing.T) {
	t.Parallel()

	t.Run("config resolver with ExtractPrincipal", func(t *testing.T) {
		t.Parallel()
		var seenPrincipal tenantguard.Principal
		mw := tenantguard.RequireTenant(tenantguard.Config{
			ExtractPrincipal: func(r *http.Request) tenantguard.Principal {
				return tenantguard.Principal{
					UserID:  r.Header.Get("X-User-ID"),
					Subject: r.Header.Get("X-Sub"),
					Roles:   []string{"editor"},
				}
			},
			Resolver: tenantguard.MembershipResolverFunc(func(_ context.Context, p tenantguard.Principal, tid string) (bool, error) {
				seenPrincipal = p
				return p.UserID == "u-1" && tid == "t-1", nil
			}),
		})

		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(tenantguard.TenantIDFromContext(r.Context())))
		}))

		req := httptest.NewRequest(http.MethodGet, "/items", nil)
		req.Header.Set("X-Tenant-ID", "t-1")
		req.Header.Set("X-User-ID", "u-1")
		req.Header.Set("X-Sub", "sub-1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || rec.Body.String() != "t-1" {
			t.Fatalf("unexpected response: %d %q", rec.Code, rec.Body.String())
		}
		if seenPrincipal.UserID != "u-1" || seenPrincipal.Subject != "sub-1" {
			t.Fatalf("unexpected principal: %+v", seenPrincipal)
		}
	})

	t.Run("context resolver fallback with ExtractUserID and rejections", func(t *testing.T) {
		t.Parallel()
		mw := tenantguard.RequireTenant(tenantguard.Config{
			ExtractUserID: func(r *http.Request) string { return r.Header.Get("X-User-ID") },
		})
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Allowed via context resolver
		ctx := tenantguard.WithMembershipResolver(context.Background(), tenantguard.MembershipResolverFunc(
			func(_ context.Context, p tenantguard.Principal, tid string) (bool, error) {
				if tid == "t-err" {
					return false, errors.New("resolver error")
				}
				return p.UserID == "u-1" && tid == "t-ok", nil
			},
		))

		reqOK := httptest.NewRequest(http.MethodGet, "/items", nil).WithContext(ctx)
		reqOK.Header.Set("X-Tenant-ID", "t-ok")
		reqOK.Header.Set("X-User-ID", "u-1")
		recOK := httptest.NewRecorder()
		h.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", recOK.Code)
		}

		// Missing user identity -> 403
		reqNoUser := httptest.NewRequest(http.MethodGet, "/items", nil).WithContext(ctx)
		reqNoUser.Header.Set("X-Tenant-ID", "t-ok")
		recNoUser := httptest.NewRecorder()
		h.ServeHTTP(recNoUser, reqNoUser)
		if recNoUser.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for missing identity, got %d", recNoUser.Code)
		}

		// Resolver error -> 403
		reqErr := httptest.NewRequest(http.MethodGet, "/items", nil).WithContext(ctx)
		reqErr.Header.Set("X-Tenant-ID", "t-err")
		reqErr.Header.Set("X-User-ID", "u-1")
		recErr := httptest.NewRecorder()
		h.ServeHTTP(recErr, reqErr)
		if recErr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on resolver error, got %d", recErr.Code)
		}

		// Multiple X-Tenant-ID headers -> 400 INVALID_TENANT (blocks header smuggling)
		reqDup := httptest.NewRequest(http.MethodGet, "/items", nil).WithContext(ctx)
		reqDup.Header.Add("X-Tenant-ID", "t-ok")
		reqDup.Header.Add("X-Tenant-ID", "t-victim")
		reqDup.Header.Set("X-User-ID", "u-1")
		recDup := httptest.NewRecorder()
		h.ServeHTTP(recDup, reqDup)
		if recDup.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on duplicate tenant headers, got %d", recDup.Code)
		}

		// Control character / embedded whitespace in tenant header -> 400 INVALID_TENANT
		for _, badTID := range []string{"t-ok\r\nEvil: 1", "t-ok\x00admin", "t ok"} {
			reqBad := httptest.NewRequest(http.MethodGet, "/items", nil).WithContext(ctx)
			reqBad.Header.Set("X-Tenant-ID", badTID)
			reqBad.Header.Set("X-User-ID", "u-1")
			recBad := httptest.NewRecorder()
			h.ServeHTTP(recBad, reqBad)
			if recBad.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for invalid tenant ID %q, got %d", badTID, recBad.Code)
			}
		}
	})
}
