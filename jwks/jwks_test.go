// SPDX-License-Identifier: MIT

package jwks_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/jwks"
)

func testExtractXY(t *testing.T, pub *ecdsa.PublicKey) (string, string) {
	t.Helper()
	ecdhKey, err := pub.ECDH()
	if err != nil {
		t.Fatalf("failed to get ECDH key: %v", err)
	}
	b := ecdhKey.Bytes()
	x := base64.RawURLEncoding.EncodeToString(b[1:33])
	y := base64.RawURLEncoding.EncodeToString(b[33:65])
	return x, y
}

func TestJWKS_GetECPublicKey(t *testing.T) {
	// Generate test ECDSA key
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate test ecdsa key: %v", err)
	}

	xStr, yStr := testExtractXY(t, &privKey.PublicKey)

	mockJWKS := jwks.Set{
		Keys: []jwks.Key{
			{
				KID: "test-kid-1",
				KTY: "EC",
				Alg: "ES256",
				Crv: "P-256",
				X:   xStr,
				Y:   yStr,
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockJWKS)
	}))
	defer server.Close()

	resolver := jwks.NewResolver()
	pubKey, err := resolver.GetECPublicKey("test-kid-1", server.URL)
	if err != nil {
		t.Fatalf("failed to get public key: %v", err)
	}

	if !pubKey.Equal(&privKey.PublicKey) {
		t.Fatal("retrieved public key does not match expected")
	}

	// Verify caching (second call doesn't error even if server is closed)
	server.Close()
	cachedKey, err := resolver.GetECPublicKey("test-kid-1", server.URL)
	if err != nil {
		t.Fatalf("expected cached key, got error: %v", err)
	}
	if !cachedKey.Equal(pubKey) {
		t.Fatal("cached key mismatch")
	}
}

func TestJWKS_EnvFallbacks(t *testing.T) {
	privKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	xStr, yStr := testExtractXY(t, &privKey.PublicKey)
	mockJWKS := jwks.Set{
		Keys: []jwks.Key{
			{
				KID: "env-kid",
				KTY: "EC",
				Alg: "ES256",
				Crv: "P-256",
				X:   xStr,
				Y:   yStr,
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(mockJWKS)
	}))
	defer server.Close()

	// 1. AUTH_JWKS_URL
	os.Setenv("AUTH_JWKS_URL", server.URL)
	defer os.Unsetenv("AUTH_JWKS_URL")

	resolver := jwks.NewResolver()
	key, err := resolver.GetECPublicKey("env-kid", "")
	if err != nil || key == nil {
		t.Fatalf("expected key resolved from AUTH_JWKS_URL, got err: %v", err)
	}

	// 2. AUTH_ISSUER_URL
	os.Unsetenv("AUTH_JWKS_URL")
	os.Setenv("AUTH_ISSUER_URL", server.URL)
	defer os.Unsetenv("AUTH_ISSUER_URL")

	resolver2 := jwks.NewResolver()
	key2, err2 := resolver2.GetECPublicKey("env-kid", "")
	if err2 != nil || key2 == nil {
		t.Fatalf("expected key resolved from AUTH_ISSUER_URL, got err: %v", err2)
	}

	// 3. No URL and no env vars
	os.Unsetenv("AUTH_ISSUER_URL")
	resolver3 := jwks.NewResolver()
	_, err3 := resolver3.GetECPublicKey("env-kid", "")
	if err3 == nil {
		t.Fatal("expected error when no URL and no env vars set")
	}
}

func TestJWKS_ErrorCases(t *testing.T) {
	// 500 Internal Server Error
	server500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server500.Close()

	resolver := jwks.NewResolver()
	_, err := resolver.GetECPublicKey("kid-1", server500.URL)
	if err == nil {
		t.Fatal("expected error for HTTP 500 response")
	}

	// Malformed JSON
	serverBadJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{invalid-json"))
	}))
	defer serverBadJSON.Close()

	_, err = resolver.GetECPublicKey("kid-1", serverBadJSON.URL)
	if err == nil {
		t.Fatal("expected error for malformed JSON")
	}

	// Empty keys
	serverEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks.Set{})
	}))
	defer serverEmpty.Close()

	_, err = resolver.GetECPublicKey("kid-missing", serverEmpty.URL)
	if err == nil {
		t.Fatal("expected error when key not found in JWKS")
	}

	// Invalid URL
	_, err = resolver.GetECPublicKey("kid-1", "http://[::1]:namedport")
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}

	// Redirects must not be followed (SSRF protection)
	var redirectTargetHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHits.Add(1)
		_ = json.NewEncoder(w).Encode(jwks.Set{})
	}))
	defer redirectTarget.Close()

	serverRedirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
	}))
	defer serverRedirect.Close()

	_, err = resolver.GetECPublicKey("kid-redirect", serverRedirect.URL)
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("expected HTTP 302 redirect rejection, got: %v", err)
	}
	if redirectTargetHits.Load() != 0 {
		t.Fatalf("JWKS resolver followed HTTP redirect (%d hits to target)", redirectTargetHits.Load())
	}

	// Oversized response (> 1 MiB) is truncated by LimitReader and rejected cleanly
	serverOversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"keys":[{"kid":"` + strings.Repeat("a", (1<<20)+1024) + `"}]}`))
	}))
	defer serverOversized.Close()

	if _, err := resolver.GetECPublicKey("kid-huge", serverOversized.URL); err == nil {
		t.Fatal("expected error for oversized JWKS response")
	}
}

func TestJWKS_PackageLevelHelper(t *testing.T) {
	privKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	xStr, yStr := testExtractXY(t, &privKey.PublicKey)
	mockJWKS := jwks.Set{
		Keys: []jwks.Key{
			{
				KID: "pkg-kid",
				KTY: "EC",
				Alg: "ES256",
				Crv: "P-256",
				X:   xStr,
				Y:   yStr,
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(mockJWKS)
	}))
	defer server.Close()

	key, err := jwks.GetECPublicKey("pkg-kid", server.URL)
	if err != nil || key == nil {
		t.Fatalf("expected package-level GetECPublicKey to succeed, got: %v", err)
	}

	// Empty kid falls back to single key in JWKS
	keyEmpty, err := jwks.GetECPublicKey("", server.URL)
	if err != nil || keyEmpty == nil {
		t.Fatalf("expected empty kid to fall back to sole key, got: %v", err)
	}

	// Explicit mismatched kid returns error instead of wrong key
	resolver := jwks.NewResolver()
	if _, err := resolver.GetECPublicKey("wrong-kid", server.URL); err == nil {
		t.Fatal("expected error for mismatched kid")
	}
}

func TestJWKS_IssuerIsolationSoleKeyCachingNonBlockingFetchAndCurveValidation(t *testing.T) {
	privA, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	privB, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	xA, yA := testExtractXY(t, &privA.PublicKey)
	xB, yB := testExtractXY(t, &privB.PublicKey)

	var hitsA atomic.Int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitsA.Add(1)
		_ = json.NewEncoder(w).Encode(jwks.Set{
			Keys: []jwks.Key{{KID: "shared-kid", KTY: "EC", Crv: "P-256", X: xA, Y: yA}},
		})
	}))
	defer srvA.Close()

	inFlightStarted := make(chan struct{})
	releaseFetch := make(chan struct{})
	var hitsB atomic.Int32
	var blockOnce atomic.Bool
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitsB.Add(1)
		if blockOnce.CompareAndSwap(false, true) {
			close(inFlightStarted)
			<-releaseFetch
		}
		_ = json.NewEncoder(w).Encode(jwks.Set{
			Keys: []jwks.Key{{KID: "shared-kid", KTY: "EC", Crv: "P-256", X: xB, Y: yB}},
		})
	}))
	defer srvB.Close()

	resolver := jwks.NewResolver()

	// 1. Prime issuer A and verify omitted-kid sole-key lookup hits cache with zero extra HTTP fetches.
	keyA1, err := resolver.GetECPublicKey("shared-kid", srvA.URL)
	if err != nil || !keyA1.Equal(&privA.PublicKey) {
		t.Fatalf("issuer A fetch = (%v, %v)", keyA1, err)
	}
	keyASole, err := resolver.GetECPublicKey("", srvA.URL)
	if err != nil || !keyASole.Equal(&privA.PublicKey) {
		t.Fatalf("issuer A sole-key omitted kid = (%v, %v)", keyASole, err)
	}
	if hitsA.Load() != 1 {
		t.Fatalf("omitted-kid sole-key lookup refetched JWKS: hitsA = %d, want 1", hitsA.Load())
	}

	// 2. Concurrent slow fetch on issuer B (two coalesced callers) MUST NOT block cached reads on issuer A,
	//    and MUST coalesce into a single HTTP request to issuer B.
	var wg sync.WaitGroup
	errsB := make([]error, 2)
	keysB := make([]*ecdsa.PublicKey, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			keysB[idx], errsB[idx] = resolver.GetECPublicKey("shared-kid", srvB.URL)
		}(i)
	}
	<-inFlightStarted

	// While srvB is blocked, cached read on issuer A must return immediately!
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		k, err := resolver.GetECPublicKey("shared-kid", srvA.URL)
		if err != nil || !k.Equal(&privA.PublicKey) {
			t.Errorf("concurrent cached read on issuer A failed: (%v, %v)", k, err)
		}
	}()
	select {
	case <-doneA:
	case <-time.After(2 * time.Second):
		t.Fatal("cached read on issuer A blocked while issuer B HTTP fetch was in-flight")
	}

	// Allow second goroutine a brief moment to join inflight, then release srvB.
	time.Sleep(20 * time.Millisecond)
	close(releaseFetch)
	wg.Wait()

	for i := range 2 {
		if errsB[i] != nil || !keysB[i].Equal(&privB.PublicKey) {
			t.Fatalf("issuer B goroutine %d = (%v, %v)", i, keysB[i], errsB[i])
		}
	}
	if hitsB.Load() != 1 {
		t.Fatalf("expected singleflight dedup to issue 1 HTTP request to issuer B, got %d", hitsB.Load())
	}

	// 3. Cross-issuer isolation: issuer A still returns privA (not poisoned by issuer B's shared-kid!).
	keyAAfter, err := resolver.GetECPublicKey("shared-kid", srvA.URL)
	if err != nil || !keyAAfter.Equal(&privA.PublicKey) {
		t.Fatalf("cross-issuer cache poisoning: issuer A returned wrong key (%v, %v)", keyAAfter, err)
	}
	if hitsA.Load() != 1 {
		t.Fatalf("issuer A cache was clobbered by issuer B fetch: hitsA = %d", hitsA.Load())
	}

	// 4. EC P-256 validation rejects (0,0), off-curve points, and non-32-byte coordinates.
	zero32 := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	one32 := base64.RawURLEncoding.EncodeToString(append(make([]byte, 31), 1))
	short31 := base64.RawURLEncoding.EncodeToString(make([]byte, 31))
	long33 := base64.RawURLEncoding.EncodeToString(make([]byte, 33))
	srvBadEC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks.Set{
			Keys: []jwks.Key{
				{KID: "origin", KTY: "EC", Crv: "P-256", X: zero32, Y: zero32},
				{KID: "off-curve", KTY: "EC", Crv: "P-256", X: one32, Y: one32},
				{KID: "short-coord", KTY: "EC", Crv: "P-256", X: short31, Y: yA},
				{KID: "long-coord", KTY: "EC", Crv: "P-256", X: xA, Y: long33},
			},
		})
	}))
	defer srvBadEC.Close()

	badResolver := jwks.NewResolver()
	for _, kid := range []string{"origin", "off-curve", "short-coord", "long-coord"} {
		if _, err := badResolver.GetECPublicKey(kid, srvBadEC.URL); err == nil {
			t.Fatalf("invalid EC P-256 key %q must be rejected", kid)
		}
	}
}
