// SPDX-License-Identifier: MIT

package hmacauth_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/hmacauth"
)

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (failingBody) Close() error             { return nil }

func TestSignAndVerifySignature(t *testing.T) {
	t.Parallel()

	secret := "super-shared-key"
	sig := hmacauth.SignRequest(secret, "post", "/api/sync", "1700000000", "nonce-1", []byte(`{"ok":true}`))
	if len(sig) != 64 {
		t.Fatalf("expected 64 hex chars, got %d (%q)", len(sig), sig)
	}

	if !hmacauth.VerifySignature(secret, "POST", "/api/sync", "1700000000", "nonce-1", []byte(`{"ok":true}`), sig) {
		t.Fatal("expected valid signature to verify")
	}
	if !hmacauth.VerifySignature(secret, "POST", "/api/sync", "1700000000", "nonce-1", []byte(`{"ok":true}`), strings.ToUpper(sig)) {
		t.Fatal("expected uppercase hex signature to verify")
	}
	if hmacauth.VerifySignature("", "POST", "/api/sync", "1700000000", "nonce-1", nil, sig) {
		t.Fatal("expected empty secret to fail")
	}
	if hmacauth.VerifySignature(secret, "POST", "/api/sync", "1700000000", "nonce-1", nil, "   ") {
		t.Fatal("expected empty signature to fail")
	}
	if hmacauth.VerifySignature(secret, "POST", "/api/sync", "1700000000", "nonce-1", nil, "not-valid-hex!") {
		t.Fatal("expected malformed hex signature to fail")
	}
	if hmacauth.VerifySignature(secret, "POST", "/api/sync", "1700000000", "nonce-1", nil, strings.Repeat("zz", 32)) {
		t.Fatal("expected 64-char non-hex signature to fail")
	}
	if hmacauth.VerifySignature(secret, "POST", "/api/sync", "1700000000", "nonce-1", []byte(`{"tampered":true}`), sig) {
		t.Fatal("expected tampered body to fail")
	}
}

func TestNonceStore_SlidingWindowBoundedAndConcurrent(t *testing.T) {
	t.Parallel()

	// Defaults when non-positive
	defStore := hmacauth.NewNonceStore(0, 0)
	base := time.Unix(1700000000, 0).UTC()
	if defStore.CheckAndRemember("  ", base) {
		t.Fatal("expected empty nonce to be rejected")
	}
	if !defStore.CheckAndRemember("n1", base) {
		t.Fatal("expected fresh nonce to be accepted")
	}
	if defStore.CheckAndRemember("n1", base.Add(time.Second)) {
		t.Fatal("expected duplicate nonce to be rejected")
	}

	// Bounded capacity and TTL expiration
	store := hmacauth.NewNonceStore(10*time.Second, 2)
	if !store.CheckAndRemember("a", base) {
		t.Fatal("expected a accepted")
	}
	if !store.CheckAndRemember("b", base.Add(time.Second)) {
		t.Fatal("expected b accepted")
	}
	// Regression for review finding 10: a full store refuses new nonces
	// instead of evicting live ones (which would let a and b be replayed).
	if store.CheckAndRemember("c", base.Add(2*time.Second)) {
		t.Fatal("expected c refused while the store is full of live nonces")
	}
	if err := store.Check("c", base.Add(2*time.Second)); !errors.Is(err, hmacauth.ErrNonceStoreFull) {
		t.Fatalf("expected ErrNonceStoreFull, got %v", err)
	}
	if err := store.Check("a", base.Add(3*time.Second)); !errors.Is(err, hmacauth.ErrNonceReplay) {
		t.Fatalf("expected live nonce a to stay a replay, got %v", err)
	}
	// Advance past a's TTL: a expires, freeing room for c
	if !store.CheckAndRemember("c", base.Add(10*time.Second)) {
		t.Fatal("expected c accepted once a expired")
	}
	if !store.CheckAndRemember("a", base.Add(11*time.Second+time.Millisecond)) {
		t.Fatal("expected expired a to be accepted again once b expired")
	}

	// Concurrent stress for race detector
	conc := hmacauth.NewNonceStore(time.Minute, 100)
	var wg sync.WaitGroup
	accepted := make(chan bool, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			accepted <- conc.CheckAndRemember("shared-nonce", base)
		}()
	}
	wg.Wait()
	close(accepted)

	wins := 0
	for ok := range accepted {
		if ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("expected exactly 1 concurrent winner for shared-nonce, got %d", wins)
	}
}

func TestIsPrivateOrTailscaleIP(t *testing.T) {
	t.Parallel()

	if hmacauth.IsPrivateOrTailscaleIP(netip.Addr{}) {
		t.Fatal("expected invalid Addr to return false")
	}

	allowed := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.1",
		"172.16.5.4",
		"192.168.1.20",
		"169.254.10.2",
		"fe80::1",
		"ff02::1",
		"100.64.0.1",
		"100.127.255.254",
		"::ffff:100.64.10.5",
		"::ffff:192.168.0.1",
		"fd7a:115c:a1e0::1",
		"fc00::1",
	}
	for _, raw := range allowed {
		ip := netip.MustParseAddr(raw)
		if !hmacauth.IsPrivateOrTailscaleIP(ip) {
			t.Errorf("IsPrivateOrTailscaleIP(%s) = false, want true", raw)
		}
	}

	blocked := []string{
		"8.8.8.8",
		"1.1.1.1",
		"100.128.0.1",
		"::ffff:8.8.8.8",
		"2001:db8::1",
	}
	for _, raw := range blocked {
		ip := netip.MustParseAddr(raw)
		if hmacauth.IsPrivateOrTailscaleIP(ip) {
			t.Errorf("IsPrivateOrTailscaleIP(%s) = true, want false", raw)
		}
	}
}

func TestNewMiddleware(t *testing.T) {
	t.Parallel()

	if _, err := hmacauth.NewMiddleware(hmacauth.Config{Secret: "  "}); !errors.Is(err, hmacauth.ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret, got %v", err)
	}

	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	mw, err := hmacauth.NewMiddleware(hmacauth.Config{
		AllowLegacySignatures: true,
		Secret:                "sync-secret",
		RequirePrivateNetwork: true,
		MaxBodyBytes:          32,
		Now:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewMiddleware failed: %v", err)
	}

	var receivedBody string
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			receivedBody = string(b)
		}
		w.WriteHeader(http.StatusOK)
	}))

	signReq := func(r *http.Request, ts, nonce string, body []byte) {
		r.Header.Set(hmacauth.DefaultTimestampHeader, ts)
		r.Header.Set(hmacauth.DefaultNonceHeader, nonce)
		r.Header.Set(hmacauth.DefaultSignatureHeader, hmacauth.SignRequest("sync-secret", r.Method, r.URL.Path, ts, nonce, body))
	}

	t.Run("valid_signed_request_unix_ts_and_body_restored", func(t *testing.T) {
		payload := []byte(`{"delta":1}`)
		req := httptest.NewRequest(http.MethodPost, "/api/sync", bytes.NewReader(payload))
		req.RemoteAddr = "100.64.1.2:41000"
		signReq(req, strconv.FormatInt(now.Unix(), 10), "nonce-ok-1", payload)

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
		}
		if receivedBody != string(payload) {
			t.Fatalf("body not restored: got %q want %q", receivedBody, string(payload))
		}
	})

	t.Run("valid_signed_request_rfc3339_and_nil_body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/sync", nil)
		req.Body = nil
		req.RemoteAddr = "127.0.0.1"
		signReq(req, now.Add(30*time.Second).Format(time.RFC3339), "nonce-ok-2", nil)

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for RFC3339 + nil body, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("non_private_peer_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/sync", nil)
		req.RemoteAddr = "8.8.8.8:443"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "FORBIDDEN_NETWORK") {
			t.Fatalf("expected 403 FORBIDDEN_NETWORK, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing_headers_rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/sync", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "MISSING_AUTH_HEADERS") {
			t.Fatalf("expected 401 MISSING_AUTH_HEADERS, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid_and_skewed_timestamps_rejected", func(t *testing.T) {
		for _, badTS := range []string{"not-a-timestamp", strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10)} {
			req := httptest.NewRequest(http.MethodGet, "/api/sync", nil)
			req.RemoteAddr = "127.0.0.1:1234"
			signReq(req, badTS, "nonce-ts-"+badTS, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "TIMESTAMP_SKEW") {
				t.Fatalf("ts %q: expected 401 TIMESTAMP_SKEW, got %d %s", badTS, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("body_read_error_and_body_too_large", func(t *testing.T) {
		reqErr := httptest.NewRequest(http.MethodPost, "/api/sync", failingBody{})
		reqErr.RemoteAddr = "127.0.0.1:1234"
		signReq(reqErr, strconv.FormatInt(now.Unix(), 10), "nonce-err-body", nil)
		recErr := httptest.NewRecorder()
		h.ServeHTTP(recErr, reqErr)
		if recErr.Code != http.StatusBadRequest || !strings.Contains(recErr.Body.String(), "BODY_READ_ERROR") {
			t.Fatalf("expected 400 BODY_READ_ERROR, got %d %s", recErr.Code, recErr.Body.String())
		}

		big := bytes.Repeat([]byte("x"), 64)
		reqBig := httptest.NewRequest(http.MethodPost, "/api/sync", bytes.NewReader(big))
		reqBig.RemoteAddr = "127.0.0.1:1234"
		signReq(reqBig, strconv.FormatInt(now.Unix(), 10), "nonce-big-body", big)
		recBig := httptest.NewRecorder()
		h.ServeHTTP(recBig, reqBig)
		if recBig.Code != http.StatusRequestEntityTooLarge || !strings.Contains(recBig.Body.String(), "BODY_TOO_LARGE") {
			t.Fatalf("expected 413 BODY_TOO_LARGE, got %d %s", recBig.Code, recBig.Body.String())
		}
	})

	t.Run("invalid_signature_and_nonce_replay", func(t *testing.T) {
		reqBadSig := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader("hi"))
		reqBadSig.RemoteAddr = "127.0.0.1:1234"
		reqBadSig.Header.Set(hmacauth.DefaultTimestampHeader, strconv.FormatInt(now.Unix(), 10))
		reqBadSig.Header.Set(hmacauth.DefaultNonceHeader, "nonce-replay-test")
		reqBadSig.Header.Set(hmacauth.DefaultSignatureHeader, strings.Repeat("00", 32))
		recBadSig := httptest.NewRecorder()
		h.ServeHTTP(recBadSig, reqBadSig)
		if recBadSig.Code != http.StatusUnauthorized || !strings.Contains(recBadSig.Body.String(), "INVALID_SIGNATURE") {
			t.Fatalf("expected 401 INVALID_SIGNATURE, got %d %s", recBadSig.Code, recBadSig.Body.String())
		}

		// Forged signature must NOT have consumed nonce-replay-test.
		reqGood := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader("hi"))
		reqGood.RemoteAddr = "127.0.0.1:1234"
		signReq(reqGood, strconv.FormatInt(now.Unix(), 10), "nonce-replay-test", []byte("hi"))
		recGood := httptest.NewRecorder()
		h.ServeHTTP(recGood, reqGood)
		if recGood.Code != http.StatusOK {
			t.Fatalf("expected 200 on first valid use of nonce, got %d %s", recGood.Code, recGood.Body.String())
		}

		// Replaying same nonce with valid signature is rejected.
		reqReplay := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader("hi"))
		reqReplay.RemoteAddr = "127.0.0.1:1234"
		signReq(reqReplay, strconv.FormatInt(now.Unix(), 10), "nonce-replay-test", []byte("hi"))
		recReplay := httptest.NewRecorder()
		h.ServeHTTP(recReplay, reqReplay)
		if recReplay.Code != http.StatusUnauthorized || !strings.Contains(recReplay.Body.String(), "NONCE_REPLAY") {
			t.Fatalf("expected 401 NONCE_REPLAY, got %d %s", recReplay.Code, recReplay.Body.String())
		}
	})

	t.Run("default_now_and_body_bytes", func(t *testing.T) {
		defaultMW, err := hmacauth.NewMiddleware(hmacauth.Config{Secret: "k", AllowLegacySignatures: true})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		dh := defaultMW(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
		req.Header.Set(hmacauth.DefaultNonceHeader, "fresh-default")
		req.Header.Set(hmacauth.DefaultSignatureHeader, hmacauth.SignRequest("k", "GET", "/ping", ts, "fresh-default", nil))
		rec := httptest.NewRecorder()
		dh.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", rec.Code)
		}
	})
}
