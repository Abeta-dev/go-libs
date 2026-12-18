// SPDX-License-Identifier: MIT

package oauthstate_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/oauthstate"
)

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("entropy unavailable")
}

func testKey() []byte {
	return bytes.Repeat([]byte{0x42}, oauthstate.KeySize)
}

func TestPKCEAndState(t *testing.T) {
	pair, err := oauthstate.GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	if pair.Method != oauthstate.PKCEMethodS256 {
		t.Fatalf("Method = %q, want S256", pair.Method)
	}
	if !oauthstate.VerifyPKCE(pair.Verifier, pair.Challenge) {
		t.Fatal("VerifyPKCE returned false for generated pair")
	}
	if oauthstate.VerifyPKCE(pair.Verifier, "wrong-challenge") {
		t.Fatal("VerifyPKCE returned true for wrong challenge")
	}
	if oauthstate.VerifyPKCE(pair.Verifier, "") {
		t.Fatal("VerifyPKCE returned true for empty challenge")
	}
	if oauthstate.VerifyPKCE("short", pair.Challenge) {
		t.Fatal("VerifyPKCE returned true for short verifier")
	}
	if oauthstate.VerifyPKCE(strings.Repeat("a", 129), pair.Challenge) {
		t.Fatal("VerifyPKCE returned true for >128 verifier")
	}
	if oauthstate.VerifyPKCE(strings.Repeat("!", 43), oauthstate.ComputePKCEChallenge(strings.Repeat("!", 43))) {
		t.Fatal("VerifyPKCE returned true for invalid verifier charset")
	}

	// Nil reader defaults to crypto/rand; failing reader returns error.
	if p2, err := oauthstate.GeneratePKCEFromReader(nil); err != nil || !oauthstate.VerifyPKCE(p2.Verifier, p2.Challenge) {
		t.Fatalf("GeneratePKCEFromReader(nil) = (%+v, %v)", p2, err)
	}
	if _, err := oauthstate.GeneratePKCEFromReader(errReader{}); err == nil {
		t.Fatal("expected error from failing PKCE reader")
	}

	// State generation.
	st, err := oauthstate.GenerateState(0)
	if err != nil || len(st) < 32 {
		t.Fatalf("GenerateState(0) = (%q, %v)", st, err)
	}
	st16, err := oauthstate.GenerateStateFromReader(nil, 16)
	if err != nil || len(st16) == 0 {
		t.Fatalf("GenerateStateFromReader(nil, 16) = (%q, %v)", st16, err)
	}
	if _, err := oauthstate.GenerateStateFromReader(errReader{}, 16); err == nil {
		t.Fatal("expected error from failing state reader")
	}
	if _, err := oauthstate.GenerateState(1); !errors.Is(err, oauthstate.ErrInvalidStateSize) {
		t.Fatalf("GenerateState(1) err = %v, want ErrInvalidStateSize", err)
	}
	if _, err := oauthstate.GenerateState(oauthstate.MaxStateBytes + 1); !errors.Is(err, oauthstate.ErrInvalidStateSize) {
		t.Fatalf("GenerateState(65) err = %v, want ErrInvalidStateSize", err)
	}
}

func TestSealer_SealOpenExpiryAADAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	sealer, err := oauthstate.NewSealer(
		testKey(),
		nil,
		oauthstate.WithTTL(5*time.Minute),
		oauthstate.WithNowFunc(func() time.Time { return now }),
		oauthstate.WithMaxClockSkew(10*time.Second),
	)
	if err != nil {
		t.Fatalf("NewSealer: %v", err)
	}

	type selectionPayload struct {
		TenantID string `json:"tenant_id"`
		Provider string `json:"provider"`
	}
	in := selectionPayload{TenantID: "t_1", Provider: "github"}
	aad := []byte("oauth:select:t_1")

	tok, err := sealer.Seal(in, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	var out selectionPayload
	if err := sealer.Open(tok, aad, &out); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if out != in {
		t.Fatalf("Open decoded %+v, want %+v", out, in)
	}
	// Open with nil dst validates without decoding.
	if err := sealer.Open(tok, aad, nil); err != nil {
		t.Fatalf("Open(nil dst): %v", err)
	}

	// Wrong AAD fails closed.
	if err := sealer.Open(tok, []byte("oauth:select:t_2"), &out); !errors.Is(err, oauthstate.ErrInvalidToken) {
		t.Fatalf("wrong AAD err = %v, want ErrInvalidToken", err)
	}

	// Clock skew allows 10s past exp, rejects 11s past exp.
	now = now.Add(5*time.Minute + 10*time.Second)
	if err := sealer.Open(tok, aad, &out); err != nil {
		t.Fatalf("Open within skew err = %v", err)
	}
	now = now.Add(time.Second)
	if err := sealer.Open(tok, aad, &out); !errors.Is(err, oauthstate.ErrExpiredToken) {
		t.Fatalf("Open expired err = %v, want ErrExpiredToken", err)
	}

	// Future-dated iat beyond skew is rejected.
	now = time.Date(2026, 12, 17, 11, 59, 0, 0, time.UTC)
	if err := sealer.Open(tok, aad, &out); !errors.Is(err, oauthstate.ErrInvalidToken) {
		t.Fatalf("future iat err = %v, want ErrInvalidToken", err)
	}

	// Payload type mismatch returns unmarshal error.
	now = time.Date(2026, 12, 17, 12, 1, 0, 0, time.UTC)
	var wrongDst int
	if err := sealer.Open(tok, aad, &wrongDst); err == nil {
		t.Fatal("expected unmarshal error for mismatched dst type")
	}

	// Malformed inputs fail closed.
	for _, bad := range []string{"", "bad\ntoken", "!!!not-base64!!!", base64.RawURLEncoding.EncodeToString([]byte("short"))} {
		if err := sealer.Open(bad, aad, &out); !errors.Is(err, oauthstate.ErrInvalidToken) {
			t.Fatalf("Open(%q) err = %v, want ErrInvalidToken", bad, err)
		}
	}

	// Valid AEAD ciphertext containing invalid JSON or invalid iat/exp envelope fails closed.
	block, _ := aes.NewCipher(testKey())
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, aead.NonceSize())
	for _, rawPlain := range []string{"not-json", `{"iat":0,"exp":100,"pl":{}}`, `{"iat":200,"exp":100,"pl":{}}`} {
		sealed := aead.Seal(append([]byte(nil), nonce...), nonce, []byte(rawPlain), aad)
		if err := sealer.Open(base64.RawURLEncoding.EncodeToString(sealed), aad, &out); !errors.Is(err, oauthstate.ErrInvalidToken) {
			t.Fatalf("envelope %q err = %v, want ErrInvalidToken", rawPlain, err)
		}
	}

	// Sub-millisecond TTL advances expMs past iatMs and extreme skew does not overflow.
	subTok, err := sealer.SealWithTTL(in, aad, 500*time.Microsecond)
	if err != nil {
		t.Fatalf("SealWithTTL(500us): %v", err)
	}
	if err := sealer.Open(subTok, aad, &out); err != nil {
		t.Fatalf("Open(subTok): %v", err)
	}
	skewSealer, err := oauthstate.NewSealer(
		testKey(),
		oauthstate.WithNowFunc(func() time.Time { return now }),
		oauthstate.WithMaxClockSkew(time.Duration(math.MaxInt64)),
	)
	if err != nil {
		t.Fatalf("NewSealer(MaxInt64 skew): %v", err)
	}
	skewTok, err := skewSealer.Seal(in, aad)
	if err != nil {
		t.Fatalf("skewSealer.Seal: %v", err)
	}
	if err := skewSealer.Open(skewTok, aad, &out); err != nil {
		t.Fatalf("skewSealer.Open: %v", err)
	}
}

func TestSealer_ConstructorAndFailureBranches(t *testing.T) {
	if _, err := oauthstate.NewSealer([]byte("short")); !errors.Is(err, oauthstate.ErrInvalidKey) {
		t.Fatalf("short key err = %v, want ErrInvalidKey", err)
	}
	if _, err := oauthstate.NewSealer(testKey(), oauthstate.WithTTL(0)); !errors.Is(err, oauthstate.ErrInvalidTTL) {
		t.Fatalf("zero ttl err = %v, want ErrInvalidTTL", err)
	}

	var nilSealer *oauthstate.Sealer
	if _, err := nilSealer.Seal("x", nil); !errors.Is(err, oauthstate.ErrInvalidKey) {
		t.Fatalf("nil Seal err = %v, want ErrInvalidKey", err)
	}
	if _, err := nilSealer.SealWithTTL("x", nil, time.Minute); !errors.Is(err, oauthstate.ErrInvalidKey) {
		t.Fatalf("nil SealWithTTL err = %v, want ErrInvalidKey", err)
	}
	if err := nilSealer.Open("tok", nil, nil); !errors.Is(err, oauthstate.ErrInvalidKey) {
		t.Fatalf("nil Open err = %v, want ErrInvalidKey", err)
	}

	s, err := oauthstate.NewSealer(testKey(), oauthstate.WithRandReader(errReader{}))
	if err != nil {
		t.Fatalf("NewSealer: %v", err)
	}
	if _, err := s.SealWithTTL("x", nil, 0); !errors.Is(err, oauthstate.ErrInvalidTTL) {
		t.Fatalf("SealWithTTL(0) err = %v, want ErrInvalidTTL", err)
	}
	if _, err := s.Seal(make(chan int), nil); err == nil {
		t.Fatal("expected marshal error for chan payload")
	}
	if _, err := s.Seal("ok", nil); err == nil {
		t.Fatal("expected nonce generation error from failing rand reader")
	}

	// Injectable AES / GCM init failures.
	oauthstate.SetAESNewCipherForTest(func([]byte) (cipher.Block, error) {
		return nil, errors.New("aes boom")
	})
	if _, err := oauthstate.NewSealer(testKey()); err == nil || !strings.Contains(err.Error(), "aes boom") {
		t.Fatalf("expected aes init error, got %v", err)
	}
	oauthstate.ResetAESNewCipherForTest()

	oauthstate.SetCipherNewGCMForTest(func(cipher.Block) (cipher.AEAD, error) {
		return nil, errors.New("gcm boom")
	})
	if _, err := oauthstate.NewSealer(testKey()); err == nil || !strings.Contains(err.Error(), "gcm boom") {
		t.Fatalf("expected gcm init error, got %v", err)
	}
	oauthstate.ResetCipherNewGCMForTest()

	oauthstate.SetRandReaderForTest(errReader{})
	if _, err := oauthstate.GeneratePKCE(); err == nil {
		t.Fatal("expected pkce error when global rand fails")
	}
	oauthstate.ResetRandReaderForTest()
}

func TestClassifyOAuthError(t *testing.T) {
	t.Parallel()

	cases := []struct {
		status    int
		code      string
		wantClass oauthstate.ErrorClass
		wantPerm  bool
	}{
		{400, "invalid_grant", oauthstate.ErrorClassPermanent, true},
		{401, "INVALID_CLIENT", oauthstate.ErrorClassPermanent, true},
		{400, "unauthorized_client", oauthstate.ErrorClassPermanent, true},
		{403, "access_denied", oauthstate.ErrorClassPermanent, true},
		{503, "temporarily_unavailable", oauthstate.ErrorClassTransient, false},
		{429, "rate_limit_exceeded", oauthstate.ErrorClassTransient, false},
		{502, "", oauthstate.ErrorClassTransient, false},
		{429, "", oauthstate.ErrorClassTransient, false},
		{408, "", oauthstate.ErrorClassTransient, false},
		{401, "", oauthstate.ErrorClassPermanent, true},
		{403, "", oauthstate.ErrorClassPermanent, true},
		{400, "custom_other", oauthstate.ErrorClassUnknown, false},
		{999, "", oauthstate.ErrorClassUnknown, false},
	}

	for _, tc := range cases {
		if got := oauthstate.ClassifyOAuthError(tc.status, tc.code); got != tc.wantClass {
			t.Fatalf("ClassifyOAuthError(%d, %q) = %q, want %q", tc.status, tc.code, got, tc.wantClass)
		}
		if got := oauthstate.IsPermanentOAuthError(tc.status, tc.code); got != tc.wantPerm {
			t.Fatalf("IsPermanentOAuthError(%d, %q) = %v, want %v", tc.status, tc.code, got, tc.wantPerm)
		}
	}
}

func ExampleGeneratePKCE() {
	pair, _ := oauthstate.GeneratePKCE()
	fmt.Println(pair.Method, oauthstate.VerifyPKCE(pair.Verifier, pair.Challenge))
	// Output:
	// S256 true
}
