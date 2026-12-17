// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/abeta-dev/go-libs/impersonation"
)

func TestImpersonationGuard(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	activeReadSession := impersonation.Session{
		SessionID: "imp-1",
		ActorID:   "actor-1",
		SubjectID: "user-42",
		TenantID:  "tenant-a",
		Mode:      impersonation.ModeReadOnly,
		ExpiresAt: fixedNow.Add(10 * time.Minute),
	}

	// 1. Non-impersonated requests pass through untouched without headers.
	var sawSession bool
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawSession = impersonation.SessionFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	hDefault := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{})(okHandler)
	recPass := httptest.NewRecorder()
	hDefault.ServeHTTP(recPass, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))
	if recPass.Code != http.StatusOK || sawSession {
		t.Fatalf("expected non-impersonated passthrough, code=%d sawSession=%t", recPass.Code, sawSession)
	}
	if recPass.Header().Get(impersonation.HeaderActive) != "" || recPass.Header().Get(impersonation.HeaderMode) != "" {
		t.Fatalf("unexpected impersonation headers on normal request: %v", recPass.Header())
	}

	// 2. Context-based fallback (Extractor == nil) allows GET and sets headers.
	reqFromCtx := httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	reqFromCtx = reqFromCtx.WithContext(impersonation.WithSession(reqFromCtx.Context(), impersonation.Session{
		SessionID: "imp-ctx",
		ActorID:   "actor-1",
		SubjectID: "user-42",
		Mode:      impersonation.ModeReadOnly,
	}))
	recCtx := httptest.NewRecorder()
	hDefault.ServeHTTP(recCtx, reqFromCtx)
	if recCtx.Code != http.StatusOK || !sawSession {
		t.Fatalf("expected allowed read via context session, code=%d sawSession=%t", recCtx.Code, sawSession)
	}
	if recCtx.Header().Get(impersonation.HeaderActive) != "true" || recCtx.Header().Get(impersonation.HeaderMode) != "read_only" {
		t.Fatalf("unexpected headers: active=%q mode=%q", recCtx.Header().Get(impersonation.HeaderActive), recCtx.Header().Get(impersonation.HeaderMode))
	}

	// 3. Blocked mutation invokes OnBlocked and returns 403 IMPERSONATION_BLOCKED.
	var blockedCalled bool
	var blockedErr error
	hGuarded := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			return activeReadSession, true
		},
		Now: func() time.Time { return fixedNow },
		OnBlocked: func(_ *http.Request, _ impersonation.Session, d impersonation.Decision) {
			blockedCalled = true
			blockedErr = d.Err
		},
	})(okHandler)

	recBlocked := httptest.NewRecorder()
	hGuarded.ServeHTTP(recBlocked, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))
	if recBlocked.Code != http.StatusForbidden || !blockedCalled || !errors.Is(blockedErr, impersonation.ErrMutationBlocked) {
		t.Fatalf("expected 403 mutation block: code=%d called=%t err=%v body=%s", recBlocked.Code, blockedCalled, blockedErr, recBlocked.Body.String())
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
		t.Fatalf("unexpected error payload: %+v", errPayload)
	}

	// 4. Expired session returns 401 IMPERSONATION_EXPIRED.
	hExpired := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			s := activeReadSession
			s.ExpiresAt = fixedNow.Add(-time.Second)
			return s, true
		},
		Now: func() time.Time { return fixedNow },
	})(okHandler)
	recExpired := httptest.NewRecorder()
	hExpired.ServeHTTP(recExpired, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))
	if recExpired.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired session, got %d (%s)", recExpired.Code, recExpired.Body.String())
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

	// 5. Custom full-mode policy allows mutations on safe paths, blocks sensitive paths,
	//    and inspects RawPath for encoded traversal.
	fullPolicy := impersonation.DefaultPolicy()
	fullPolicy.AllowFullMode = true
	hFull := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			s := activeReadSession
			s.Mode = impersonation.ModeFull
			return s, true
		},
		Policy: fullPolicy,
		Now:    func() time.Time { return fixedNow },
	})(okHandler)

	recFullOK := httptest.NewRecorder()
	hFull.ServeHTTP(recFullOK, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))
	if recFullOK.Code != http.StatusOK || recFullOK.Header().Get(impersonation.HeaderMode) != "full" {
		t.Fatalf("expected 200 full mode, code=%d mode=%q", recFullOK.Code, recFullOK.Header().Get(impersonation.HeaderMode))
	}

	reqRawTraversal := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			Path:    "/api/auth/password",
			RawPath: "/api/%2e%2e/auth/password",
		},
	}
	recTraversal := httptest.NewRecorder()
	hFull.ServeHTTP(recTraversal, reqRawTraversal)
	if recTraversal.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on encoded traversal in RawPath, got %d", recTraversal.Code)
	}

	// Partial Policy{AllowFullMode: true} with nil slices must still inherit DefaultPolicy blocked paths.
	hPartialFull := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			s := activeReadSession
			s.Mode = impersonation.ModeFull
			return s, true
		},
		Policy: impersonation.Policy{AllowFullMode: true},
		Now:    func() time.Time { return fixedNow },
	})(okHandler)
	recPartialBlocked := httptest.NewRecorder()
	hPartialFull.ServeHTTP(recPartialBlocked, httptest.NewRequest(http.MethodGet, "/auth/password", nil))
	if recPartialBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /auth/password with Policy{AllowFullMode: true}, got %d", recPartialBlocked.Code)
	}

	// 6. Nil request URL and invalid session mode handled safely.
	reqNilURL := &http.Request{Method: http.MethodGet}
	recNilURL := httptest.NewRecorder()
	hFull.ServeHTTP(recNilURL, reqNilURL)
	if recNilURL.Code != http.StatusOK {
		t.Fatalf("expected 200 on nil URL GET, got %d", recNilURL.Code)
	}

	hInvalidMode := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			s := activeReadSession
			s.Mode = impersonation.Mode("bogus")
			return s, true
		},
		Now: func() time.Time { return fixedNow },
	})(okHandler)
	recInvalid := httptest.NewRecorder()
	hInvalidMode.ServeHTTP(recInvalid, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))
	if recInvalid.Code != http.StatusForbidden || recInvalid.Header().Get(impersonation.HeaderMode) != "invalid" {
		t.Fatalf("expected 403 + invalid mode header, code=%d mode=%q", recInvalid.Code, recInvalid.Header().Get(impersonation.HeaderMode))
	}
}

func ExampleImpersonationGuard() {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	handler := httpmw.ImpersonationGuard(httpmw.ImpersonationGuardConfig{
		Extractor: func(_ *http.Request) (impersonation.Session, bool) {
			return impersonation.Session{
				SessionID: "imp-1",
				ActorID:   "operator-7",
				SubjectID: "user-42",
				Mode:      impersonation.ModeReadOnly,
				ExpiresAt: now.Add(15 * time.Minute),
			}, true
		},
		Now: func() time.Time { return now },
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))

	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))

	recPost := httptest.NewRecorder()
	handler.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/api/v1/orders", nil))

	fmt.Println(recGet.Code, recGet.Header().Get(impersonation.HeaderMode), recPost.Code)
	// Output:
	// 200 read_only 403
}
