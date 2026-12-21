// SPDX-License-Identifier: MIT

package jwks

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolver_InternalBranches(t *testing.T) {
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate key: %v", err)
	}
	ecdhKey, err := privKey.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("failed to get ECDH key: %v", err)
	}
	b := ecdhKey.Bytes()
	xStr := base64.RawURLEncoding.EncodeToString(b[1:33])
	yStr := base64.RawURLEncoding.EncodeToString(b[33:65])

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Set{
			Keys: []Key{
				{
					KID: "bad-b64",
					KTY: "EC",
					Crv: "P-256",
					X:   "!!!invalid-base64!!!",
					Y:   yStr,
				},
				{
					KID: "good-kid",
					KTY: "EC",
					Crv: "P-256",
					X:   xStr,
					Y:   yStr,
				},
			},
		})
	}))

	r := NewResolver()
	r.defaultJWKSURL = server.URL

	// 1. Initial fetch via defaultJWKSURL and skip bad-b64 key
	pub, err := r.GetECPublicKey("good-kid", "")
	if err != nil || pub == nil {
		t.Fatalf("expected good-kid via defaultJWKSURL, got err: %v", err)
	}

	// 2. Double-check under write lock: first timeSince call (in lookupCached) reports expired,
	// second timeSince call (under write lock in refreshURL) reports fresh (concurrent refresh completed).
	origTimeSince := timeSince
	var calls atomic.Int32
	timeSince = func(t time.Time) time.Duration {
		if calls.Add(1) == 1 {
			return 3 * time.Hour
		}
		return 0
	}
	pubDoubleCheck, err := r.GetECPublicKey("good-kid", "")
	timeSince = origTimeSince
	if err != nil || pubDoubleCheck == nil {
		t.Fatalf("expected key from write-lock double-check, got err: %v", err)
	}

	// 2b. Double-check unknown-kid cooldown under write lock: lookupCached sees cooldown elapsed,
	// refreshURL sees a concurrent refresh just completed within cooldown.
	calls.Store(0)
	timeSince = func(t time.Time) time.Duration {
		if calls.Add(1) == 1 {
			return time.Minute // > 30s cooldown, < 2h TTL
		}
		return time.Second // < 30s cooldown
	}
	if _, err := r.GetECPublicKey("still-missing-kid", ""); err == nil {
		t.Fatal("expected not-found error after write-lock cooldown double-check")
	}
	timeSince = origTimeSince

	// 3. Expire cache TTL and close server to hit network error + stale cache fallback
	r.mu.Lock()
	r.cache[server.URL].lastFetch = time.Now().Add(-3 * time.Hour)
	r.mu.Unlock()
	server.Close()

	stalePub, err := r.GetECPublicKey("good-kid", "")
	if err != nil || stalePub == nil {
		t.Fatalf("expected stale cached key on network failure, got err: %v", err)
	}
}

func TestResolver_CooldownRotationAndNonBlockingSingleflight(t *testing.T) {
	priv1, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	priv2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	extract := func(pub *ecdsa.PublicKey) (string, string) {
		ecdhKey, _ := pub.ECDH()
		b := ecdhKey.Bytes()
		return base64.RawURLEncoding.EncodeToString(b[1:33]), base64.RawURLEncoding.EncodeToString(b[33:65])
	}
	x1, y1 := extract(&priv1.PublicKey)
	x2, y2 := extract(&priv2.PublicKey)

	var hits atomic.Int32
	var rotated atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		keys := []Key{{KID: "k1", KTY: "EC", Crv: "P-256", X: x1, Y: y1}}
		if rotated.Load() {
			keys = append(keys, Key{KID: "k2", KTY: "EC", Crv: "P-256", X: x2, Y: y2})
		}
		_ = json.NewEncoder(w).Encode(Set{Keys: keys})
	}))
	defer srv.Close()

	r := NewResolver()
	if _, err := r.GetECPublicKey("k1", srv.URL); err != nil {
		t.Fatalf("initial k1 fetch: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// Random unknown-kid flood within cooldown must NOT trigger extra HTTP fetches.
	for i := range 25 {
		if _, err := r.GetECPublicKey("attacker-random-"+string(rune('a'+i)), srv.URL); err == nil {
			t.Fatal("expected error for unknown kid")
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("cooldown bypassed: expected 1 total HTTP hit, got %d", hits.Load())
	}

	// Simulate key rotation after cooldown window elapses -> triggers 1 refresh and finds k2.
	rotated.Store(true)
	r.mu.Lock()
	r.cache[srv.URL].lastFetch = time.Now().Add(-time.Minute)
	r.mu.Unlock()
	pub2, err := r.GetECPublicKey("k2", srv.URL)
	if err != nil || !pub2.Equal(&priv2.PublicKey) {
		t.Fatalf("rotated k2 fetch = (%v, %v)", pub2, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits after rotation = %d, want 2", hits.Load())
	}
}

type panicOnceRoundTripper struct {
	panicked atomic.Bool
	entered  chan struct{}
	release  chan struct{}
	base     http.RoundTripper
}

func (rt *panicOnceRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt.panicked.CompareAndSwap(false, true) {
		close(rt.entered)
		<-rt.release
		panic("simulated transport panic")
	}
	return rt.base.RoundTrip(req)
}

func TestResolver_InflightPanicCleanupAlgUseAndDuplicateEmptyKID(t *testing.T) {
	priv1, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	priv2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	extract := func(pub *ecdsa.PublicKey) (string, string) {
		ecdhKey, _ := pub.ECDH()
		b := ecdhKey.Bytes()
		return base64.RawURLEncoding.EncodeToString(b[1:33]), base64.RawURLEncoding.EncodeToString(b[33:65])
	}
	x1, y1 := extract(&priv1.PublicKey)
	x2, y2 := extract(&priv2.PublicKey)

	// 1. Panic inside HTTP RoundTripper cleans up inflight entry, unblocks concurrent waiters with error,
	//    and allows subsequent fetches to succeed without deadlocking.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Set{
			Keys: []Key{{KID: "sig-ok", KTY: "EC", Use: "sig", Alg: "ES256", Crv: "P-256", X: x1, Y: y1}},
		})
	}))
	defer srv.Close()

	rt := &panicOnceRoundTripper{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		base:    srv.Client().Transport,
	}
	r := NewResolver()
	r.httpClient = &http.Client{Transport: rt}

	var wg sync.WaitGroup
	var panicCaught atomic.Bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				panicCaught.Store(true)
			}
		}()
		_, _ = r.GetECPublicKey("sig-ok", srv.URL)
	}()
	<-rt.entered

	waiterErr := make(chan error, 1)
	go func() {
		_, err := r.GetECPublicKey("sig-ok", srv.URL)
		waiterErr <- err
	}()
	time.Sleep(20 * time.Millisecond)
	close(rt.release)
	wg.Wait()

	if !panicCaught.Load() {
		t.Fatal("expected transport panic to propagate to initiating caller")
	}
	select {
	case err := <-waiterErr:
		if err == nil || !strings.Contains(err.Error(), "panicked") {
			t.Fatalf("expected waiter to receive panic error, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter deadlocked after inflight fetch panicked")
	}

	// Subsequent fetch after panic must succeed cleanly.
	pub, err := r.GetECPublicKey("sig-ok", srv.URL)
	if err != nil || !pub.Equal(&priv1.PublicKey) {
		t.Fatalf("post-panic recovery fetch = (%v, %v)", pub, err)
	}

	// 2. Reject non-sig use ("enc") and non-ES256 alg ("RS256", "ES384"), and reject ambiguous
	//    duplicate empty-kid keys instead of promoting one to soleKey.
	srvStrict := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Set{
			Keys: []Key{
				{KID: "rsa-key", KTY: "RSA"},
				{KID: "enc-key", KTY: "EC", Use: "enc", Alg: "ES256", Crv: "P-256", X: x1, Y: y1},
				{KID: "bad-alg", KTY: "EC", Use: "sig", Alg: "ES384", Crv: "P-256", X: x1, Y: y1},
				{KID: "", KTY: "EC", Crv: "P-256", X: x1, Y: y1},
				{KID: "", KTY: "EC", Crv: "P-256", X: x2, Y: y2},
			},
		})
	}))
	defer srvStrict.Close()

	rStrict := NewResolver()
	for _, kid := range []string{"rsa-key", "enc-key", "bad-alg", ""} {
		if _, err := rStrict.GetECPublicKey(kid, srvStrict.URL); err == nil {
			t.Fatalf("expected error for rejected/ambiguous kid %q", kid)
		}
	}

	// 3. Single valid key with empty kid is still returned via soleKey.
	srvSoleEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Set{
			Keys: []Key{{KID: "", KTY: "EC", Crv: "P-256", X: x2, Y: y2}},
		})
	}))
	defer srvSoleEmpty.Close()

	pubSole, err := NewResolver().GetECPublicKey("", srvSoleEmpty.URL)
	if err != nil || !pubSole.Equal(&priv2.PublicKey) {
		t.Fatalf("single empty-kid soleKey = (%v, %v)", pubSole, err)
	}
}
