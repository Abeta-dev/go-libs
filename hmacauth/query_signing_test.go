// SPDX-License-Identifier: MIT

package hmacauth_test

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/hmacauth"
)

const qSecret = "query-secret"

func newSignedHandler(t *testing.T, cfg hmacauth.Config) (http.Handler, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	cfg.Secret = qSecret
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return now }
	}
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

// Regression: a signature for /transfer must not be accepted on
// /transfer?amount=999999&to=attacker, and query parameter ordering,
// repeated-key value ordering, trailing ?, and escaped paths are enforced.
func TestMiddleware_QueryStringIsSigned(t *testing.T) {
	t.Parallel()

	h, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true})
	ts := strconv.FormatInt(now.Unix(), 10)

	pathOnly := hmacauth.SignRequest(qSecret, http.MethodPost, "/transfer", ts, "n1", nil)
	if code := sendSigned(h, "/transfer?amount=999999&to=attacker", ts, "n1", pathOnly); code != http.StatusUnauthorized {
		t.Fatalf("path-only signature must not authorise an added query, got %d", code)
	}
	// Trailing '?' (ForceQuery) must also reject path-only legacy signatures.
	if code := sendSigned(h, "/transfer?", ts, "n1-fq", hmacauth.SignRequest(qSecret, http.MethodPost, "/transfer", ts, "n1-fq", nil)); code != http.StatusUnauthorized {
		t.Fatalf("path-only signature must not authorise trailing '?', got %d", code)
	}
	if code := sendSigned(h, "/transfer?", ts, "n1-fq-ok", hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/transfer", "", ts, "n1-fq-ok", nil)); code != http.StatusOK {
		t.Fatalf("query-signed request with trailing '?' expected 200, got %d", code)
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

	// Repeated-key value ordering must be preserved to prevent HPP swaps.
	hppSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/transfer", "to=bob&to=alice", ts, "n-hpp", nil)
	if code := sendSigned(h, "/transfer?to=alice&to=bob", ts, "n-hpp", hppSig); code != http.StatusUnauthorized {
		t.Fatalf("reordered duplicate query values must be rejected, got %d", code)
	}
	if code := sendSigned(h, "/transfer?to=bob&to=alice", ts, "n-hpp", hppSig); code != http.StatusOK {
		t.Fatalf("original duplicate query value order expected 200, got %d", code)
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

func TestCanonicalInjectionAndEscapedPathSecurity(t *testing.T) {
	t.Parallel()

	h, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true})
	ts := strconv.FormatInt(now.Unix(), 10)

	// Cross-format newline smuggling attack:
	// A query-signed request for POST /transfer?to=bob must NEVER verify as
	// legacy POST /transfer%0Ato=bob (decoded path "/transfer\nto=bob").
	querySig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/transfer", "to=bob", ts, "n-nl-1", nil)
	if code := sendSigned(h, "/transfer%0Ato=bob", ts, "n-nl-1", querySig); code != http.StatusUnauthorized {
		t.Fatalf("newline-smuggled path must be rejected, got %d", code)
	}

	// Encoded path separator (%2F) must not collide with raw '/'.
	slashSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/api/items/a/b", "", ts, "n-esc-1", nil)
	if code := sendSigned(h, "/api/items/a%2Fb", ts, "n-esc-1", slashSig); code != http.StatusUnauthorized {
		t.Fatalf("percent-encoded slash path must not match raw slash signature, got %d", code)
	}
	escapedSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/api/items/a%2Fb", "", ts, "n-esc-2", nil)
	if code := sendSigned(h, "/api/items/a%2Fb", ts, "n-esc-2", escapedSig); code != http.StatusOK {
		t.Fatalf("escaped path signature expected 200, got %d", code)
	}

	// Direct VerifySignature / VerifySignatureWithQuery must reject CR/LF/NUL in any field.
	badFields := []struct {
		name                             string
		method, path, rawQ, timestamp, n string
	}{
		{"newline_in_method", "POST\n", "/x", "", ts, "n1"},
		{"newline_in_path", "POST", "/transfer\nto=bob", "", ts, "n1"},
		{"cr_in_path", "POST", "/transfer\r", "", ts, "n1"},
		{"nul_in_path", "POST", "/transfer\x00", "", ts, "n1"},
		{"newline_in_rawquery", "POST", "/x", "a=%zz\nb=1", ts, "n1"},
		{"newline_in_timestamp", "POST", "/x", "", ts + "\n", "n1"},
		{"newline_in_nonce", "POST", "/x", "", ts, "n1\n"},
	}
	for _, tc := range badFields {
		sigLegacy := hmacauth.SignRequest(qSecret, tc.method, tc.path, tc.timestamp, tc.n, nil)
		if tc.rawQ == "" && hmacauth.VerifySignature(qSecret, tc.method, tc.path, tc.timestamp, tc.n, nil, sigLegacy) {
			t.Fatalf("%s: VerifySignature accepted control delimiter", tc.name)
		}
		sigQuery := hmacauth.SignRequestWithQuery(qSecret, tc.method, tc.path, tc.rawQ, tc.timestamp, tc.n, nil)
		if hmacauth.VerifySignatureWithQuery(qSecret, tc.method, tc.path, tc.rawQ, tc.timestamp, tc.n, nil, sigQuery) {
			t.Fatalf("%s: VerifySignatureWithQuery accepted control delimiter", tc.name)
		}
	}
}

func TestCanonicalQuery(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"":              "",
		"b=2&a=1":       "a=1&b=2",
		"a=%zz":         "a=%zz",
		"to=b&to=a":     "to=b&to=a",
		"a=1;b=2":       "a=1;b=2",
		"q=hello%20raw": "q=hello+raw",
	}
	for in, want := range cases {
		if got := hmacauth.CanonicalQuery(in); got != want {
			t.Fatalf("CanonicalQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

type stubGuard struct{ err error }

func (g stubGuard) Check(string, time.Time) error { return g.err }

// Regression: a full or failing replay store fails closed with 503 rather than
// evicting live nonces or accepting the request.
func TestMiddleware_ReplayGuardFailuresFailClosed(t *testing.T) {
	t.Parallel()

	sign := func(now time.Time, nonce string) (string, string) {
		ts := strconv.FormatInt(now.Unix(), 10)
		return ts, hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", ts, nonce, nil)
	}

	full, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true, NonceStore: hmacauth.NewNonceStore(time.Minute, 1)})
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

	shared, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true, ReplayGuard: stubGuard{err: errors.New("redis down")}})
	ts, sig = sign(now, "c")
	if code := sendSigned(shared, "/sync", ts, "c", sig); code != http.StatusServiceUnavailable {
		t.Fatalf("failing shared guard expected 503, got %d", code)
	}
	ok, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true, ReplayGuard: stubGuard{}})
	ts, sig = sign(now, "d")
	if code := sendSigned(ok, "/sync", ts, "d", sig); code != http.StatusOK {
		t.Fatalf("custom guard expected 200, got %d", code)
	}

	// Typed-nil *NonceStore passed as ReplayGuard must fail closed with 503.
	var nilStore *hmacauth.NonceStore
	typedNil, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true, ReplayGuard: nilStore})
	ts, sig = sign(now, "e")
	if code := sendSigned(typedNil, "/sync", ts, "e", sig); code != http.StatusServiceUnavailable {
		t.Fatalf("typed-nil NonceStore ReplayGuard expected 503, got %d", code)
	}
}

func TestClockSkewOverflowAndBoundaryReplayProtection(t *testing.T) {
	t.Parallel()

	// Far-future timestamps (> 292 years) must NOT bypass skew via math.MinInt64 negation overflow.
	h, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true, MaxClockSkew: 5 * time.Minute})
	extremeTimestamps := []string{
		"999999999999",
		strconv.FormatInt(math.MaxInt64, 10),
		strconv.FormatInt(math.MinInt64, 10),
		"9999-12-31T23:59:59Z",
	}
	for i, badTS := range extremeTimestamps {
		nonce := "overflow-" + strconv.Itoa(i)
		sig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", badTS, nonce, nil)
		if code := sendSigned(h, "/sync", badTS, nonce, sig); code != http.StatusUnauthorized {
			t.Fatalf("extreme timestamp %q must return 401 TIMESTAMP_SKEW, got %d", badTS, code)
		}
	}

	// Exact boundary replay protection at t0 + 2*MaxClockSkew:
	// Request signed with ts = t0 + MaxClockSkew accepted at t0 must still be
	// rejected as a replay at exact t1 = t0 + 2*MaxClockSkew.
	curNow := now
	boundaryHandler, _ := newSignedHandler(t, hmacauth.Config{
		AllowLegacySignatures: true,
		MaxClockSkew:          5 * time.Minute,
		Now:                   func() time.Time { return curNow },
	})
	futureTS := strconv.FormatInt(now.Add(5*time.Minute).Unix(), 10)
	sig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", futureTS, "boundary-nonce", nil)
	if code := sendSigned(boundaryHandler, "/sync", futureTS, "boundary-nonce", sig); code != http.StatusOK {
		t.Fatalf("initial boundary-skew request expected 200, got %d", code)
	}
	curNow = now.Add(10 * time.Minute)
	if code := sendSigned(boundaryHandler, "/sync", futureTS, "boundary-nonce", sig); code != http.StatusUnauthorized {
		t.Fatalf("exact 2*MaxClockSkew boundary replay must be rejected with 401, got %d", code)
	}

	// Slow body read advancing clock past MaxClockSkew must be rejected post-read.
	calls := 0
	slowClockHandler, _ := newSignedHandler(t, hmacauth.Config{
		AllowLegacySignatures: true,
		MaxClockSkew:          time.Minute,
		Now: func() time.Time {
			calls++
			if calls == 1 {
				return now
			}
			return now.Add(2 * time.Minute)
		},
	})
	ts := strconv.FormatInt(now.Unix(), 10)
	slowSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", ts, "slow-body", nil)
	if code := sendSigned(slowClockHandler, "/sync", ts, "slow-body", slowSig); code != http.StatusUnauthorized {
		t.Fatalf("post-body expired timestamp must return 401, got %d", code)
	}

	// Extreme MaxClockSkew must not overflow defaultNonceTTL.
	hugeSkewHandler, _ := newSignedHandler(t, hmacauth.Config{
		AllowLegacySignatures: true,
		MaxClockSkew:          time.Duration(math.MaxInt64),
	})
	hugeSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", ts, "huge-skew", nil)
	if code := sendSigned(hugeSkewHandler, "/sync", ts, "huge-skew", hugeSig); code != http.StatusOK {
		t.Fatalf("huge MaxClockSkew handler expected 200, got %d", code)
	}
}

func TestNonceStore_OutOfOrderExpiryNilZeroAndValidation(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	// Nil receiver fails closed without panic.
	var nilStore *hmacauth.NonceStore
	if err := nilStore.Check("a", base); !errors.Is(err, hmacauth.ErrNonceStoreFull) {
		t.Fatalf("nil NonceStore expected ErrNonceStoreFull, got %v", err)
	}

	// Zero-value NonceStore initializes lazily and tracks replays.
	var zeroStore hmacauth.NonceStore
	if err := zeroStore.Check("z1", base); err != nil {
		t.Fatalf("zero-value NonceStore first check failed: %v", err)
	}
	if err := zeroStore.Check("z1", base.Add(time.Second)); !errors.Is(err, hmacauth.ErrNonceReplay) {
		t.Fatalf("zero-value NonceStore replay expected ErrNonceReplay, got %v", err)
	}

	// Invalid nonces (over MaxNonceLength or containing control chars) fail with ErrInvalidNonce.
	store := hmacauth.NewNonceStore(10*time.Second, 5)
	if err := store.Check(strings.Repeat("a", hmacauth.MaxNonceLength+1), base); !errors.Is(err, hmacauth.ErrInvalidNonce) {
		t.Fatalf("oversized nonce expected ErrInvalidNonce, got %v", err)
	}
	if err := store.Check("bad\nnonce", base); !errors.Is(err, hmacauth.ErrInvalidNonce) {
		t.Fatalf("newline nonce expected ErrInvalidNonce, got %v", err)
	}

	// Out-of-order timestamps must prune earliest-expiring entries accurately via min-heap
	// (covering siftUp, right-child siftDown, left-child siftDown, and empty popMin).
	inserts := []struct {
		nonce  string
		offset time.Duration
	}{
		{"t5", 5 * time.Second},
		{"t4", 4 * time.Second},
		{"t2", 2 * time.Second},
		{"t3", 3 * time.Second},
		{"t1", 1 * time.Second},
	}
	for _, in := range inserts {
		if err := store.Check(in.nonce, base.Add(in.offset)); err != nil {
			t.Fatalf("insert %s failed: %v", in.nonce, err)
		}
	}
	// Store is full at t+6s: all 5 entries expire at t+11s..t+15s.
	if err := store.Check("blocked", base.Add(6*time.Second)); !errors.Is(err, hmacauth.ErrNonceStoreFull) {
		t.Fatalf("full out-of-order store expected ErrNonceStoreFull, got %v", err)
	}
	// At t+11s, t1 (added LAST, expires at t+11s) must expire even though t5 (t+15s) was added FIRST!
	if err := store.Check("t6", base.Add(11*time.Second)); err != nil {
		t.Fatalf("expected t1 to expire at t+11s freeing space for t6, got %v", err)
	}
	// At t+14s, t2 (12s), t3 (13s), t4 (14s) all expire, leaving t5 (15s) and t6 (21s).
	if err := store.Check("t7", base.Add(14*time.Second)); err != nil {
		t.Fatalf("expected t2..t4 expired at t+14s, got %v", err)
	}
	// At t+30s, every entry expires (drains heap down to last == 0).
	if err := store.Check("t8", base.Add(30*time.Second)); err != nil {
		t.Fatalf("expected full drain at t+30s, got %v", err)
	}
}

func TestMiddleware_NilRequestDuplicateHeadersNonceBoundsAndSecurityHeaders(t *testing.T) {
	t.Parallel()

	h, now := newSignedHandler(t, hmacauth.Config{AllowLegacySignatures: true})
	ts := strconv.FormatInt(now.Unix(), 10)

	// Nil *http.Request and nil r.URL fail closed with 400 and security headers.
	for _, tc := range []struct {
		name string
		req  *http.Request
	}{
		{"nil_request", nil},
		{"nil_url", &http.Request{Method: http.MethodPost, Header: make(http.Header)}},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, tc.req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_REQUEST") {
			t.Fatalf("%s: expected 400 INVALID_REQUEST, got %d %s", tc.name, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s: expected X-Content-Type-Options=nosniff, got %q", tc.name, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s: expected Cache-Control=no-store, got %q", tc.name, got)
		}
	}

	// Duplicate auth headers must fail closed with 401.
	dupReq := httptest.NewRequest(http.MethodPost, "/sync", nil)
	dupSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", ts, "dup-1", nil)
	dupReq.Header.Add(hmacauth.DefaultTimestampHeader, ts)
	dupReq.Header.Add(hmacauth.DefaultNonceHeader, "dup-1")
	dupReq.Header.Add(hmacauth.DefaultSignatureHeader, dupSig)
	dupReq.Header.Add(hmacauth.DefaultSignatureHeader, dupSig)
	recDup := httptest.NewRecorder()
	h.ServeHTTP(recDup, dupReq)
	if recDup.Code != http.StatusUnauthorized || !strings.Contains(recDup.Body.String(), "MISSING_AUTH_HEADERS") {
		t.Fatalf("duplicate signature header expected 401 MISSING_AUTH_HEADERS, got %d %s", recDup.Code, recDup.Body.String())
	}

	// Oversized nonce rejected upfront with 401 INVALID_NONCE.
	longNonce := strings.Repeat("x", hmacauth.MaxNonceLength+1)
	longSig := hmacauth.SignRequestWithQuery(qSecret, http.MethodPost, "/sync", "", ts, longNonce, nil)
	if code := sendSigned(h, "/sync", ts, longNonce, longSig); code != http.StatusUnauthorized {
		t.Fatalf("oversized nonce expected 401 INVALID_NONCE, got %d", code)
	}
}
