// SPDX-License-Identifier: MIT

package jwks

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func rsaJWK(t *testing.T, kid string, bits int) (Key, *rsa.PublicKey) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	pub := &priv.PublicKey
	return Key{
		KID: kid, KTY: "RSA", Alg: "RS256", Use: "sig",
		N: base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}, pub
}

func ecJWK(t *testing.T, kid string) Key {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdhKey, _ := priv.PublicKey.ECDH()
	b := ecdhKey.Bytes()
	return Key{KID: kid, KTY: "EC", Crv: "P-256", X: base64.RawURLEncoding.EncodeToString(b[1:33]), Y: base64.RawURLEncoding.EncodeToString(b[33:65])}
}

func serveSet(set Set) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(set)
	}))
}

func TestResolver_RS256Keys(t *testing.T) {
	good, goodPub := rsaJWK(t, "rsa-1", 2048)
	small, _ := rsaJWK(t, "rsa-small", 1024)
	evenE := good
	evenE.KID = "rsa-even-e"
	evenE.E = base64.RawURLEncoding.EncodeToString([]byte{0x01, 0x00, 0x00})
	badN := good
	badN.KID = "rsa-bad-n"
	badN.N = "!!!"
	longE := good
	longE.KID = "rsa-long-e"
	longE.E = base64.RawURLEncoding.EncodeToString([]byte{1, 0, 0, 0, 1})
	hugeE := good
	hugeE.KID = "rsa-huge-e"
	hugeE.E = base64.RawURLEncoding.EncodeToString([]byte{0x80, 0x00, 0x00, 0x01})
	evenNVal := new(big.Int).Lsh(big.NewInt(1), 2048)
	evenN := good
	evenN.KID = "rsa-even-n"
	evenN.N = base64.RawURLEncoding.EncodeToString(evenNVal.Bytes())
	giantNVal := new(big.Int).Or(new(big.Int).Lsh(big.NewInt(1), maxRSAKeyBits), big.NewInt(1))
	giantN := good
	giantN.KID = "rsa-giant-n"
	giantN.N = base64.RawURLEncoding.EncodeToString(giantNVal.Bytes())
	ps := good
	ps.KID = "ps256"
	ps.Alg = "PS256"
	badEC := ecJWK(t, "ec-bad")
	badEC.X = "!!!"
	ec := ecJWK(t, "ec-1")

	srv := serveSet(Set{Keys: []Key{good, small, evenE, badN, longE, hugeE, evenN, giantN, ps, badEC, ec}})
	defer srv.Close()
	r := NewResolver()

	got, err := r.GetRSAPublicKey("rsa-1", srv.URL)
	if err != nil || got.N.Cmp(goodPub.N) != 0 || got.E != goodPub.E {
		t.Fatalf("GetRSAPublicKey = %v, %v", got, err)
	}
	if _, err := r.GetECPublicKey("rsa-1", srv.URL); err == nil || !strings.Contains(err.Error(), "not an EC key") {
		t.Fatalf("EC lookup of RSA key err = %v", err)
	}
	if _, err := r.GetRSAPublicKey("ec-1", srv.URL); err == nil || !strings.Contains(err.Error(), "not an RSA key") {
		t.Fatalf("RSA lookup of EC key err = %v", err)
	}
	for _, kid := range []string{"rsa-small", "rsa-even-e", "rsa-bad-n", "rsa-long-e", "rsa-huge-e", "rsa-even-n", "rsa-giant-n", "ps256", "ec-bad"} {
		r.refreshCooldown = 0
		if _, err := r.GetPublicKey(kid, srv.URL); err == nil {
			t.Fatalf("weak or unsupported key %q must be rejected", kid)
		}
	}
	if _, err := r.GetRSAPublicKey("missing", srv.URL); err == nil {
		t.Fatal("missing kid must error")
	}

	// Sole-key fallback works for a set with one RSA key.
	only := serveSet(Set{Keys: []Key{good}})
	defer only.Close()
	if k, err := NewResolver().GetRSAPublicKey("", only.URL); err != nil || k.N.Cmp(goodPub.N) != 0 {
		t.Fatalf("sole RSA key: %v, %v", k, err)
	}

	// Package-level helper.
	prev := DefaultResolver
	DefaultResolver = NewResolver()
	defer func() { DefaultResolver = prev }()
	if _, err := GetRSAPublicKey("rsa-1", srv.URL); err != nil {
		t.Fatal(err)
	}
}

func TestResolver_StaleKeyCappedByMaxStaleAge(t *testing.T) {
	ec := ecJWK(t, "k1")
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(Set{Keys: []Key{ec}})
	}))
	defer srv.Close()

	age := time.Duration(0)
	timeSince = func(time.Time) time.Duration { return age }
	defer func() { timeSince = time.Since }()

	r := NewResolver(WithMaxStaleAge(6*time.Hour), nil)
	if _, err := r.GetECPublicKey("k1", srv.URL); err != nil {
		t.Fatal(err)
	}
	down.Store(true)

	age = 3 * time.Hour // past the 2h cache TTL: refresh fails, stale key still allowed
	if _, err := r.GetECPublicKey("k1", srv.URL); err != nil {
		t.Fatalf("stale key within max age should be served: %v", err)
	}
	age = 7 * time.Hour // past max stale age
	if _, err := r.GetECPublicKey("k1", srv.URL); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("stale key past max age must not be served, err = %v", err)
	}

	// Disabled stale fallback.
	age = 0
	r2 := NewResolver(WithMaxStaleAge(0))
	down.Store(false)
	if _, err := r2.GetECPublicKey("k1", srv.URL); err != nil {
		t.Fatal(err)
	}
	down.Store(true)
	age = 3 * time.Hour
	if _, err := r2.GetECPublicKey("k1", srv.URL); err == nil {
		t.Fatal("stale fallback should be disabled")
	}
}

func TestResolver_RequiresHTTPS(t *testing.T) {
	r := NewResolver()
	for _, u := range []string{"http://idp.example.com/.well-known/jwks.json", "ftp://idp.example.com/jwks", "https:///jwks", "http://[::1%25eth0]:8080/jwks"} {
		if _, err := r.GetECPublicKey("k", u); !errors.Is(err, ErrInsecureJWKSURL) {
			t.Fatalf("%s: err = %v, want ErrInsecureJWKSURL", u, err)
		}
	}
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
		if err := r.checkURL("http://" + host + ":8080/jwks"); err != nil {
			t.Fatalf("loopback %s should be allowed: %v", host, err)
		}
	}
	if err := r.checkURL("https://idp.example.com/jwks"); err != nil {
		t.Fatal(err)
	}
	if err := NewResolver(WithAllowInsecureHTTP()).checkURL("http://idp.internal/jwks"); err != nil {
		t.Fatalf("WithAllowInsecureHTTP should allow http: %v", err)
	}
}

func TestFetchKeys_BadRequest(t *testing.T) {
	if _, err := NewResolver().fetchKeys("http://[::1]:namedport"); err == nil || !strings.Contains(err.Error(), "failed to create JWKS request") {
		t.Fatalf("err = %v", err)
	}
}
