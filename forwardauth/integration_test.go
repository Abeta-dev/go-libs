// SPDX-License-Identifier: MIT

package forwardauth_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/forwardauth"
	"github.com/abeta-dev/go-libs/revocation"
)

// Compile-time guarantee that *revocation.Checker satisfies forwardauth.RevocationChecker directly.
var _ forwardauth.RevocationChecker = (*revocation.Checker)(nil)

func TestForwardAuthWithRevocationCheckerIntegration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC)
	clockFn := func() time.Time { return now }

	backend := revocation.NewMemoryBackend(revocation.WithMemoryClock(clockFn))
	checker, err := revocation.NewChecker(
		backend,
		revocation.WithClock(clockFn),
		revocation.WithNegativeTTL(0),
	)
	if err != nil {
		t.Fatalf("revocation.NewChecker() error = %v", err)
	}

	h, err := forwardauth.NewHandler(forwardauth.Config{
		Secret:      bytes.Repeat([]byte("k"), forwardauth.MinSecretLength),
		Revocations: checker,
		Now:         clockFn,
	})
	if err != nil {
		t.Fatalf("forwardauth.NewHandler() error = %v", err)
	}
	defer h.Close()

	// Issue SSO cookie.
	loginRec := httptest.NewRecorder()
	err = h.SetCookie(loginRec, forwardauth.Session{
		JTI:     "sess-jti-1",
		Subject: "usr-42",
		Email:   "ops@example.com",
		Role:    "Admin",
	})
	if err != nil {
		t.Fatalf("SetCookie() error = %v", err)
	}
	ck := loginRec.Result().Cookies()[0]

	callAuth := func(c *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Active session succeeds with X-WEBAUTH-* headers.
	if rec := callAuth(ck); rec.Code != http.StatusOK || rec.Header().Get("X-WEBAUTH-USER") != "usr-42" {
		t.Fatalf("expected 200 OK, got %d %+v", rec.Code, rec.Header())
	}

	// Revoking JTI rejects session immediately.
	if err := checker.RevokeToken(context.Background(), "sess-jti-1", now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeToken() error = %v", err)
	}
	if rec := callAuth(ck); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked JTI status = %d, want 401", rec.Code)
	}

	// Mint second session, then revoke subject at now+1s -> rejected.
	loginRec2 := httptest.NewRecorder()
	if err := h.SetCookie(loginRec2, forwardauth.Session{JTI: "sess-jti-2", Subject: "usr-42"}); err != nil {
		t.Fatalf("SetCookie(2) error = %v", err)
	}
	ck2 := loginRec2.Result().Cookies()[0]
	now = now.Add(time.Second)
	if err := checker.RevokeSubject(context.Background(), "usr-42", now.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeSubject() error = %v", err)
	}
	if rec := callAuth(ck2); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked subject status = %d, want 401", rec.Code)
	}
}

func ExampleNewHandler() {
	fixedNow := time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC)
	secret := bytes.Repeat([]byte("k"), forwardauth.MinSecretLength)

	h, err := forwardauth.NewHandler(forwardauth.Config{
		Secret: secret,
		Now:    func() time.Time { return fixedNow },
	})
	if err != nil {
		panic(err)
	}
	defer h.Close()

	issueRec := httptest.NewRecorder()
	if err := h.SetCookie(issueRec, forwardauth.Session{
		JTI:     "sso-1",
		Subject: "ops-admin",
		Email:   "ops@example.com",
		Role:    "Admin",
	}); err != nil {
		panic(err)
	}

	req := httptest.NewRequest(http.MethodGet, "https://obs.example.com/auth", nil)
	req.AddCookie(issueRec.Result().Cookies()[0])
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, req)

	fmt.Printf("status=%d user=%s role=%s\n",
		authRec.Code,
		authRec.Header().Get("X-WEBAUTH-USER"),
		authRec.Header().Get("X-WEBAUTH-ROLE"),
	)
	// Output:
	// status=200 user=ops-admin role=Admin
}
