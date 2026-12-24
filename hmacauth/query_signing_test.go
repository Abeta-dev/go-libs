// SPDX-License-Identifier: MIT

package hmacauth_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/hmacauth"
)

const qSecret = "query-secret"

func newSignedHandler(t *testing.T, cfg hmacauth.Config) (http.Handler, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	cfg.Secret = qSecret
	cfg.Now = func() time.Time { return now }
	mw, err := hmacauth.NewMiddleware(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })), now
}

func sendSigned(h http.Handler, target, ts, nonce, sig string) int {
	req := httptest.NewRequest(http.MethodPost, target, nil)
	req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
	req.Header.Set(hmacauth.DefaultNonceHeader, nonce)
	req.Header.Set(hmacauth.DefaultSignatureHeader, sig)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// Regression for review finding 9: a signature for /transfer must not be
// accepted on /transfer?amount=999999&to=attacker.
func TestMiddleware_QueryStringIsSigned(t *testing.T) {
	h, now := newSignedHandler(t, hmacauth.Config{})
	ts := strconv.FormatInt(now.Unix(), 10)

	pathOnly := hmacauth.SignRequest(qSecret, http.MethodPost, "/transfer", ts, "n1", nil)
	if code := sendSigned(h, "/transfer?amount=999999&to=attacker", ts, "n1", pathOnly); code != http.StatusUnauthorized {
		t.Fatalf("path-only signature must not authorise an added query, got %d", code)
	}

	signed := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/transfer", "to=bob&amount=10", ts, "n2", nil)
	if code := sendSigned(h, "/transfer?to=bob&amount=10", ts, "n2", signed); code != http.StatusOK {
		t.Fatalf("query-signed request expected 200, got %d", code)
	}
	reordered := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/transfer", "to=bob&amount=10", ts, "n3", nil)
	if code := sendSigned(h, "/transfer?amount=10&to=bob", ts, "n3", reordered); code != http.StatusOK {
		t.Fatalf("parameter order must not matter, got %d", code)
	}
	tampered := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/transfer", "to=bob&amount=10", ts, "n4", nil)
	if code := sendSigned(h, "/transfer?to=bob&amount=999999", ts, "n4", tampered); code != http.StatusUnauthorized {
		t.Fatalf("tampered query must be rejected, got %d", code)
	}

	// Existing path-only clients keep working for requests without a query.
	if code := sendSigned(h, "/transfer", ts, "n5", hmacauth.SignRequest(qSecret, http.MethodPost, "/transfer", ts, "n5", nil)); code != http.StatusOK {
		t.Fatalf("legacy signature without query expected 200, got %d", code)
	}
	if !hmacauth.VerifySignatureWithQuery(qSecret, "post", "/x", "b=2&a=1", ts, "n", nil,
		hmacauth.SignRequestWithQuery(qSecret, "POST", "/x", "a=1&b=2", ts, "n", nil)) {
		t.Fatal("VerifySignatureWithQuery should accept an equivalent canonical query")
	}
}

func TestCanonicalQuery(t *testing.T) {
	cases := map[string]string{"": "", "b=2&a=1": "a=1&b=2", "a=%zz": "a=%zz"}
	for in, want := range cases {
		if got := hmacauth.CanonicalQuery(in); got != want {
			t.Fatalf("CanonicalQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

type stubGuard struct{ err error }

func (g stubGuard) Check(string, time.Time) error { return g.err }

// Regression for review finding 10: a full or failing replay store fails
// closed with 503 rather than accepting the request.
func TestMiddleware_ReplayGuardFailuresFailClosed(t *testing.T) {
	sign := func(now time.Time, nonce string) (string, string) {
		ts := strconv.FormatInt(now.Unix(), 10)
		return ts, hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", ts, nonce, nil)
	}

	full, now := newSignedHandler(t, hmacauth.Config{NonceStore: hmacauth.NewNonceStore(time.Minute, 1)})
	ts, sig := sign(now, "a")
	if code := sendSigned(full, "/sync", ts, "a", sig); code != http.StatusOK {
		t.Fatalf("first nonce expected 200, got %d", code)
	}
	ts, sig = sign(now, "b")
	if code := sendSigned(full, "/sync", ts, "b", sig); code != http.StatusServiceUnavailable {
		t.Fatalf("full store expected 503, got %d", code)
	}
	ts, sig = sign(now, "a")
	if code := sendSigned(full, "/sync", ts, "a", sig); code != http.StatusUnauthorized {
		t.Fatalf("replay expected 401, got %d", code)
	}

	shared, now := newSignedHandler(t, hmacauth.Config{ReplayGuard: stubGuard{err: errors.New("redis down")}})
	ts, sig = sign(now, "c")
	if code := sendSigned(shared, "/sync", ts, "c", sig); code != http.StatusServiceUnavailable {
		t.Fatalf("failing shared guard expected 503, got %d", code)
	}
	ok, now := newSignedHandler(t, hmacauth.Config{ReplayGuard: stubGuard{}})
	ts, sig = sign(now, "d")
	if code := sendSigned(ok, "/sync", ts, "d", sig); code != http.StatusOK {
		t.Fatalf("custom guard expected 200, got %d", code)
	}
}
