// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/impersonation"
	"github.com/gin-gonic/gin"
)

func TestImpersonationGuard(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	readSession := impersonation.Session{
		SessionID: "imp-1",
		ActorID:   "actor-1",
		SubjectID: "user-42",
		TenantID:  "tenant-a",
		Mode:      impersonation.ModeReadOnly,
		ExpiresAt: fixedNow.Add(10 * time.Minute),
	}

	// 1. Non-impersonated requests pass through untouched.
	var sawSession bool
	rDefault := gin.New()
	rDefault.Use(ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{}))
	rDefault.Any("/api/v1/orders", func(c *gin.Context) {
		_, sawSession = impersonation.SessionFromContext(c.Request.Context())
		c.String(http.StatusOK, "ok")
	})

	recPass := httptest.NewRecorder()
	rDefault.ServeHTTP(recPass, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))
	if recPass.Code != http.StatusOK || sawSession {
		t.Fatalf("expected non-impersonated passthrough, code=%d sawSession=%t", recPass.Code, sawSession)
	}
	if recPass.Header().Get(impersonation.HeaderActive) != "" {
		t.Fatalf("unexpected header on non-impersonated request: %q", recPass.Header().Get(impersonation.HeaderActive))
	}

	// 2. Context-based fallback allows GET and sets headers.
	reqCtx := httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	reqCtx = reqCtx.WithContext(impersonation.WithSession(reqCtx.Context(), impersonation.Session{
		SessionID: "imp-ctx",
		ActorID:   "actor-1",
		SubjectID: "user-42",
		Mode:      impersonation.ModeReadOnly,
	}))
	recCtx := httptest.NewRecorder()
	rDefault.ServeHTTP(recCtx, reqCtx)
	if recCtx.Code != http.StatusOK || !sawSession {
		t.Fatalf("expected allowed context read, code=%d sawSession=%t", recCtx.Code, sawSession)
	}
	if recCtx.Header().Get(impersonation.HeaderActive) != "true" || recCtx.Header().Get(impersonation.HeaderMode) != "read_only" {
		t.Fatalf("unexpected headers: active=%q mode=%q", recCtx.Header().Get(impersonation.HeaderActive), recCtx.Header().Get(impersonation.HeaderMode))
	}

	// 3. Read-only blocks POST, fires OnBlocked, and returns 403 IMPERSONATION_BLOCKED.
	var blockedErr error
	var handlerRan bool
	rGuarded := gin.New()
	rGuarded.Use(ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			return readSession, true
		},
		Now: func() time.Time { return fixedNow },
		OnBlocked: func(_ *gin.Context, _ impersonation.Session, d impersonation.Decision) {
			blockedErr = d.Err
		},
	}))
	rGuarded.POST("/api/v1/orders", func(c *gin.Context) {
		handlerRan = true
		c.String(http.StatusOK, "created")
	})

	recBlocked := httptest.NewRecorder()
	rGuarded.ServeHTTP(recBlocked, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))
	if recBlocked.Code != http.StatusForbidden || handlerRan || !errors.Is(blockedErr, impersonation.ErrMutationBlocked) {
		t.Fatalf("expected 403 mutation block: code=%d ran=%t err=%v body=%s", recBlocked.Code, handlerRan, blockedErr, recBlocked.Body.String())
	}
	var errPayload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recBlocked.Body.Bytes(), &errPayload); err != nil {
		t.Fatalf("invalid JSON payload: %v", err)
	}
	if errPayload.Error.Code != "IMPERSONATION_BLOCKED" || errPayload.Error.Message == "" {
		t.Fatalf("unexpected payload: %+v", errPayload)
	}

	// 4. Expired session aborts with 401 IMPERSONATION_EXPIRED.
	rExpired := gin.New()
	rExpired.Use(ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			s := readSession
			s.ExpiresAt = fixedNow.Add(-time.Second)
			return s, true
		},
		Now: func() time.Time { return fixedNow },
	}))
	rExpired.GET("/api/v1/orders", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	recExpired := httptest.NewRecorder()
	reqExpired := httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	rExpired.ServeHTTP(recExpired, reqExpired)
	if _, leaked := impersonation.SessionFromContext(reqExpired.Context()); leaked {
		t.Fatal("expired session must not be attached to request context")
	}
	if recExpired.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired session, got %d", recExpired.Code)
	}
	if recExpired.Header().Get(impersonation.HeaderActive) != "false" {
		t.Fatalf("expected X-Impersonation-Active=false on expired session, got %q", recExpired.Header().Get(impersonation.HeaderActive))
	}
	if err := json.Unmarshal(recExpired.Body.Bytes(), &errPayload); err != nil {
		t.Fatalf("invalid JSON payload: %v", err)
	}
	if errPayload.Error.Code != "IMPERSONATION_EXPIRED" {
		t.Fatalf("expected IMPERSONATION_EXPIRED, got %+v", errPayload)
	}

	// 5. Full mode policy allows safe POST, blocks sensitive paths, handles RawPath and nil URL.
	fullPolicy := impersonation.DefaultPolicy()
	fullPolicy.AllowFullMode = true
	fullMW := ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			s := readSession
			s.Mode = impersonation.ModeFull
			return s, true
		},
		Policy: fullPolicy,
		Now:    func() time.Time { return fixedNow },
	})
	rFull := gin.New()
	rFull.Use(fullMW)
	rFull.POST("/api/v1/orders", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	rFull.GET("/auth/password", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	recFullOK := httptest.NewRecorder()
	rFull.ServeHTTP(recFullOK, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))
	if recFullOK.Code != http.StatusOK || recFullOK.Header().Get(impersonation.HeaderMode) != "full" {
		t.Fatalf("expected 200 full mode, code=%d mode=%q", recFullOK.Code, recFullOK.Header().Get(impersonation.HeaderMode))
	}

	recSensitive := httptest.NewRecorder()
	rFull.ServeHTTP(recSensitive, httptest.NewRequest(http.MethodGet, "/auth/password", nil))
	if recSensitive.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on blocked path in full mode, got %d", recSensitive.Code)
	}

	// Partial Policy{AllowFullMode: true} with nil slices must still inherit DefaultPolicy blocked paths.
	rPartialFull := gin.New()
	rPartialFull.Use(ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			s := readSession
			s.Mode = impersonation.ModeFull
			return s, true
		},
		Policy: impersonation.Policy{AllowFullMode: true},
		Now:    func() time.Time { return fixedNow },
	}))
	rPartialFull.GET("/auth/password", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	recPartialBlocked := httptest.NewRecorder()
	rPartialFull.ServeHTTP(recPartialBlocked, httptest.NewRequest(http.MethodGet, "/auth/password", nil))
	if recPartialBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /auth/password with Policy{AllowFullMode: true}, got %d", recPartialBlocked.Code)
	}

	// Direct Gin test context to cover RawPath traversal & nil URL branches deterministically.
	recRaw := httptest.NewRecorder()
	cRaw, _ := gin.CreateTestContext(recRaw)
	cRaw.Request = &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			Path:    "/api/auth/password",
			RawPath: "/api/%2e%2e/auth/password",
		},
	}
	fullMW(cRaw)
	if recRaw.Code != http.StatusForbidden || !cRaw.IsAborted() {
		t.Fatalf("expected 403 abort on RawPath traversal, code=%d aborted=%t", recRaw.Code, cRaw.IsAborted())
	}

	recNilURL := httptest.NewRecorder()
	cNilURL, _ := gin.CreateTestContext(recNilURL)
	cNilURL.Request = &http.Request{Method: http.MethodGet}
	fullMW(cNilURL)
	if cNilURL.IsAborted() {
		t.Fatalf("expected non-aborted nil URL GET, code=%d", recNilURL.Code)
	}

	// 6. Invalid mode produces 403 and static "invalid" mode header.
	recInvalid := httptest.NewRecorder()
	cInvalid, _ := gin.CreateTestContext(recInvalid)
	cInvalid.Request = httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			s := readSession
			s.Mode = impersonation.Mode("unknown")
			return s, true
		},
		Now: func() time.Time { return fixedNow },
	})(cInvalid)
	if recInvalid.Code != http.StatusForbidden || recInvalid.Header().Get(impersonation.HeaderMode) != "invalid" {
		t.Fatalf("expected 403 + invalid mode header, code=%d mode=%q", recInvalid.Code, recInvalid.Header().Get(impersonation.HeaderMode))
	}

	// 7. Custom OnDeniedWriter overrides default error envelope and aborts pipeline.
	nextCalled := false
	rDenied := gin.New()
	rDenied.Use(ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			return readSession, true
		},
		Now: func() time.Time { return fixedNow },
		OnDeniedWriter: func(c *gin.Context, s impersonation.Session, d impersonation.Decision) {
			c.String(http.StatusForbidden, s.SessionID+":"+d.Reason)
		},
	}))
	rDenied.POST("/mutate", func(c *gin.Context) {
		nextCalled = true
		c.Status(http.StatusOK)
	})
	recCustomDenied := httptest.NewRecorder()
	rDenied.ServeHTTP(recCustomDenied, httptest.NewRequest(http.MethodPost, "/mutate", nil))
	if recCustomDenied.Code != http.StatusForbidden || nextCalled || recCustomDenied.Body.String() == "" {
		t.Fatalf("custom OnDeniedWriter failed: code=%d nextCalled=%t body=%q", recCustomDenied.Code, nextCalled, recCustomDenied.Body.String())
	}
}

func ExampleImpersonationGuard() {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	r := gin.New()
	r.Use(ginmw.ImpersonationGuard(ginmw.ImpersonationGuardConfig{
		Extractor: func(_ *gin.Context) (impersonation.Session, bool) {
			return impersonation.Session{
				SessionID: "imp-1",
				ActorID:   "operator-7",
				SubjectID: "user-42",
				Mode:      impersonation.ModeReadOnly,
				ExpiresAt: now.Add(15 * time.Minute),
			}, true
		},
		Now: func() time.Time { return now },
	}))
	r.GET("/api/v1/orders", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.POST("/api/v1/orders", func(c *gin.Context) { c.String(http.StatusOK, "created") })

	recGet := httptest.NewRecorder()
	r.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))

	recPost := httptest.NewRecorder()
	r.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))

	fmt.Println(recGet.Code, recGet.Header().Get(impersonation.HeaderMode), recPost.Code)
	// Output:
	// 200 read_only 403
}
