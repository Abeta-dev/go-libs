// SPDX-License-Identifier: MIT

package fieldcrypto_test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/abeta-dev/go-libs/fieldcrypto"
)

func testMasterKey(seed byte) []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = seed + byte(i)
	}
	return key
}

func encryptRawLegacy(t *testing.T, legacyKey []byte, plaintext string, aad []byte) string {
	t.Helper()
	block, err := aes.NewCipher(legacyKey)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatalf("rand: %v", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), aad)
	return base64.StdEncoding.EncodeToString(sealed)
}

func TestKeyring_EncryptDecryptRoundTripAndAAD(t *testing.T) {
	t.Parallel()

	kr, err := fieldcrypto.NewKeyring(
		testMasterKey(1),
		nil,
		fieldcrypto.WithInfo(""),
		fieldcrypto.WithInfo("records-v2"),
	)
	if err != nil {
		t.Fatalf("NewKeyring failed: %v", err)
	}

	for _, plain := range []string{"", "hello world", "utf8: 日本語 🔐", strings.Repeat("a", 4096)} {
		ct1, err := kr.Encrypt(plain)
		if err != nil {
			t.Fatalf("Encrypt(%q) failed: %v", plain, err)
		}
		ct2, err := kr.Encrypt(plain)
		if err != nil {
			t.Fatalf("second Encrypt failed: %v", err)
		}
		if ct1 == ct2 {
			t.Fatalf("expected distinct ciphertexts for repeated encryption")
		}
		if !strings.HasPrefix(ct1, fieldcrypto.DefaultVersionPrefix) {
			t.Fatalf("expected prefix %q, got %q", fieldcrypto.DefaultVersionPrefix, ct1)
		}
		if !kr.IsEncrypted(ct1) {
			t.Fatalf("IsEncrypted(%q) = false, want true", ct1)
		}
		got, err := kr.Decrypt(ct1)
		if err != nil {
			t.Fatalf("Decrypt failed: %v", err)
		}
		if got != plain {
			t.Fatalf("Decrypt = %q, want %q", got, plain)
		}
	}

	// AAD binding verification
	aad := []byte("table:users|col:tax_id|id:42")
	ctAAD, err := kr.EncryptWithAAD("sensitive-value", aad)
	if err != nil {
		t.Fatalf("EncryptWithAAD failed: %v", err)
	}
	got, err := kr.DecryptWithAAD(ctAAD, aad)
	if err != nil || got != "sensitive-value" {
		t.Fatalf("DecryptWithAAD = (%q, %v), want (sensitive-value, nil)", got, err)
	}
	if _, err := kr.DecryptWithAAD(ctAAD, []byte("wrong-aad")); !errors.Is(err, fieldcrypto.ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed for wrong AAD, got %v", err)
	}
	if _, err := kr.Decrypt(ctAAD); !errors.Is(err, fieldcrypto.ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed for missing AAD, got %v", err)
	}
}

func TestKeyring_ValidationAndErrors(t *testing.T) {
	t.Parallel()

	shortKey := []byte("secret-key-too-short")
	if _, err := fieldcrypto.NewKeyring(shortKey); !errors.Is(err, fieldcrypto.ErrInvalidKey) {
		t.Fatalf("expected ErrInvalidKey for short master key, got %v", err)
	} else if strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("error leaked key material: %v", err)
	}

	for _, badPrefix := range []string{"", "  ", "v2", "v2_", "v2-", "v2 ", "v2:\n"} {
		if _, err := fieldcrypto.NewKeyring(testMasterKey(2), fieldcrypto.WithVersionPrefix(badPrefix)); !errors.Is(err, fieldcrypto.ErrInvalidPrefix) {
			t.Fatalf("expected ErrInvalidPrefix for %q, got %v", badPrefix, err)
		}
	}

	// Nil and zero-value *Keyring receivers fail closed on every method without panicking.
	var nilKR *fieldcrypto.Keyring
	var zeroKR fieldcrypto.Keyring
	for _, tc := range []struct {
		name string
		kr   *fieldcrypto.Keyring
	}{
		{name: "nil_keyring", kr: nilKR},
		{name: "zero_value_keyring", kr: &zeroKR},
	} {
		if _, err := tc.kr.Encrypt("secret"); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
			t.Fatalf("%s.Encrypt() = %v, want ErrKeyringClosed", tc.name, err)
		}
		if _, err := tc.kr.EncryptWithAAD("secret", []byte("aad")); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
			t.Fatalf("%s.EncryptWithAAD() = %v, want ErrKeyringClosed", tc.name, err)
		}
		if _, err := tc.kr.Decrypt("v2:abc"); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
			t.Fatalf("%s.Decrypt() = %v, want ErrKeyringClosed", tc.name, err)
		}
		if _, err := tc.kr.DecryptWithAAD("v2:abc", []byte("aad")); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
			t.Fatalf("%s.DecryptWithAAD() = %v, want ErrKeyringClosed", tc.name, err)
		}
		if got := tc.kr.BlindIndex("value"); got != "" {
			t.Fatalf("%s.BlindIndex() = %q, want empty string", tc.name, got)
		}
		if tc.kr.VerifyBlindIndex("value", "deadbeef") || tc.kr.VerifyBlindIndex("value", "") {
			t.Fatalf("%s.VerifyBlindIndex() = true, want false", tc.name)
		}
		if tc.kr.IsEncrypted("v2:abc") {
			t.Fatalf("%s.IsEncrypted() = true, want false", tc.name)
		}
		tc.kr.Close()
	}

	if _, err := fieldcrypto.NewKeyring(testMasterKey(2), fieldcrypto.WithLegacyKey([]byte("bad-len"))); !errors.Is(err, fieldcrypto.ErrInvalidKey) {
		t.Fatalf("expected ErrInvalidKey for invalid legacy key length, got %v", err)
	}

	kr, err := fieldcrypto.NewKeyring(testMasterKey(3), fieldcrypto.WithVersionPrefix("v3:"))
	if err != nil {
		t.Fatalf("NewKeyring failed: %v", err)
	}

	for _, bad := range []string{"", "unversioned", "v3:", "v3:!!!not-base64!!!", "v3:" + base64.StdEncoding.EncodeToString([]byte("short"))} {
		if kr.IsEncrypted(bad) {
			t.Fatalf("IsEncrypted(%q) = true, want false", bad)
		}
		if _, err := kr.Decrypt(bad); !errors.Is(err, fieldcrypto.ErrInvalidCiphertext) {
			t.Fatalf("Decrypt(%q) = %v, want ErrInvalidCiphertext", bad, err)
		}
	}

	// Tampered ciphertext fails authentication cleanly
	ct, err := kr.Encrypt("payload")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	// Embedded newline in base64 payload must be rejected strictly.
	withNewline := ct[:6] + "\n" + ct[6:]
	if kr.IsEncrypted(withNewline) {
		t.Fatal("IsEncrypted must reject embedded newline in base64")
	}
	if _, err := kr.Decrypt(withNewline); !errors.Is(err, fieldcrypto.ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext for embedded newline, got %v", err)
	}
	// Non-canonical trailing padding bits in base64 must be rejected strictly.
	// Find a payload whose base64 ends with '=' padding and flip an unused trailing bit.
	ctPad, err := kr.Encrypt("a") // 12 + 1 + 16 = 29 bytes -> base64 ends with '='
	if err != nil {
		t.Fatalf("Encrypt padded: %v", err)
	}
	b64Part := strings.TrimPrefix(ctPad, "v3:")
	nonCanonical := "v3:" + b64Part[:len(b64Part)-2] + "B="
	if nonCanonical == ctPad {
		nonCanonical = "v3:" + b64Part[:len(b64Part)-2] + "C="
	}
	if kr.IsEncrypted(nonCanonical) {
		t.Fatal("IsEncrypted must reject non-canonical base64 padding bits")
	}
	if _, err := kr.Decrypt(nonCanonical); !errors.Is(err, fieldcrypto.ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext for non-canonical base64, got %v", err)
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ct, "v3:"))
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	raw[len(raw)-1] ^= 0xff
	tampered := "v3:" + base64.StdEncoding.EncodeToString(raw)
	if _, err := kr.Decrypt(tampered); !errors.Is(err, fieldcrypto.ErrDecryptionFailed) {
		t.Fatalf("expected ErrDecryptionFailed for tampered ciphertext, got %v", err)
	}
}

func TestKeyring_LegacyFallbackAndKeyIsolation(t *testing.T) {
	t.Parallel()

	for _, keyLen := range []int{16, 24, 32} {
		legacyKey := make([]byte, keyLen)
		for i := range legacyKey {
			legacyKey[i] = byte(0x50 + i)
		}
		origLegacy := append([]byte(nil), legacyKey...)

		kr, err := fieldcrypto.NewKeyring(testMasterKey(7), fieldcrypto.WithLegacyKey(legacyKey))
		if err != nil {
			t.Fatalf("NewKeyring(legacyLen=%d): %v", keyLen, err)
		}
		// Mutate caller slice to verify defensive copy
		for i := range legacyKey {
			legacyKey[i] = 0
		}

		legacyCT := encryptRawLegacy(t, origLegacy, "legacy-secret", nil)
		if kr.IsEncrypted(legacyCT) {
			t.Fatalf("unversioned legacy ciphertext should not match current prefix IsEncrypted")
		}
		got, err := kr.Decrypt(legacyCT)
		if err != nil || got != "legacy-secret" {
			t.Fatalf("legacy Decrypt = (%q, %v), want (legacy-secret, nil)", got, err)
		}

		aad := []byte("row:99")
		legacyAAD := encryptRawLegacy(t, origLegacy, "legacy-aad-secret", aad)
		gotAAD, err := kr.DecryptWithAAD(legacyAAD, aad)
		if err != nil || gotAAD != "legacy-aad-secret" {
			t.Fatalf("legacy DecryptWithAAD = (%q, %v)", gotAAD, err)
		}
		if _, err := kr.DecryptWithAAD(legacyAAD, []byte("wrong")); !errors.Is(err, fieldcrypto.ErrDecryptionFailed) {
			t.Fatalf("expected ErrDecryptionFailed on legacy AAD mismatch, got %v", err)
		}
		if _, err := kr.Decrypt("not-base64!!!"); !errors.Is(err, fieldcrypto.ErrInvalidCiphertext) {
			t.Fatalf("expected ErrInvalidCiphertext on malformed legacy payload, got %v", err)
		}
	}
}

func TestKeyring_BlindIndexDomainSeparationAndConcurrency(t *testing.T) {
	t.Parallel()

	master := testMasterKey(11)
	masterOrig := append([]byte(nil), master...)
	kr1, err := fieldcrypto.NewKeyring(master, fieldcrypto.WithInfo("svc-a"))
	if err != nil {
		t.Fatalf("NewKeyring kr1: %v", err)
	}
	// Mutating caller's masterKey slice after construction must not affect keyring operations.
	for i := range master {
		master[i] = 0
	}
	kr2, err := fieldcrypto.NewKeyring(masterOrig, fieldcrypto.WithInfo("svc-b"))
	if err != nil {
		t.Fatalf("NewKeyring kr2: %v", err)
	}

	idx1 := kr1.BlindIndex("user@example.com")
	idx1Repeat := kr1.BlindIndex("user@example.com")
	idx2 := kr2.BlindIndex("user@example.com")

	if len(idx1) != 64 {
		t.Fatalf("expected 64-char hex digest, got len=%d (%q)", len(idx1), idx1)
	}
	if idx1 != idx1Repeat {
		t.Fatalf("BlindIndex not deterministic: %q vs %q", idx1, idx1Repeat)
	}
	if !kr1.VerifyBlindIndex("user@example.com", idx1) {
		t.Fatal("VerifyBlindIndex must return true for matching digest")
	}
	if kr1.VerifyBlindIndex("user@example.com", idx2) || kr1.VerifyBlindIndex("user@example.com", strings.ToUpper(idx1)) || kr1.VerifyBlindIndex("other@example.com", idx1) {
		t.Fatal("VerifyBlindIndex must return false for mismatched or non-canonical digest")
	}
	if idx1 == idx2 {
		t.Fatalf("domain separation failed: distinct infos produced identical blind index")
	}

	// Verify BlindIndex does not equal HMAC computed with raw master key
	rawMAC := hmac.New(sha256.New, masterOrig)
	rawMAC.Write([]byte("user@example.com"))
	if idx1 == hex.EncodeToString(rawMAC.Sum(nil)) {
		t.Fatalf("BlindIndex must use HKDF-derived MAC subkey, not raw master key")
	}

	// Concurrency safety check under -race
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			msg := "concurrent-record"
			ct, err := kr1.Encrypt(msg)
			if err != nil {
				t.Errorf("Encrypt: %v", err)
				return
			}
			pt, err := kr1.Decrypt(ct)
			if err != nil || pt != msg {
				t.Errorf("Decrypt: (%q, %v)", pt, err)
			}
			if kr1.BlindIndex(msg) == "" || !kr1.IsEncrypted(ct) {
				t.Errorf("unexpected BlindIndex or IsEncrypted result")
			}
		}(i)
	}
	wg.Wait()
}

func TestKeyring_WireCompatibilityOptions(t *testing.T) {
	t.Parallel()

	master := testMasterKey(42)

	t.Run("custom_encoding_enc_info_mac_derivator_normalizer_passthrough", func(t *testing.T) {
		hmacDerivator := func(mk []byte) ([]byte, error) {
			h := hmac.New(sha256.New, mk)
			h.Write([]byte("custom-blind-index-domain"))
			return h.Sum(nil), nil
		}

		kr, err := fieldcrypto.NewKeyring(
			master,
			fieldcrypto.WithEncoding(nil),
			fieldcrypto.WithEncoding(base64.RawStdEncoding),
			fieldcrypto.WithEncInfo("  "),
			fieldcrypto.WithEncInfo("custom-aead-v2"),
			fieldcrypto.WithMACInfo("  "),
			fieldcrypto.WithMACInfo("unused-because-derivator-wins"),
			fieldcrypto.WithBlindIndexDerivator(nil),
			fieldcrypto.WithBlindIndexDerivator(hmacDerivator),
			fieldcrypto.WithBlindIndexNormalizer(func(s string) string {
				return strings.ToLower(strings.TrimSpace(s))
			}),
			fieldcrypto.WithEmptyPassthrough(true),
		)
		if err != nil {
			t.Fatalf("NewKeyring failed: %v", err)
		}

		// Empty passthrough on Encrypt, Decrypt, EncryptWithAAD, DecryptWithAAD, BlindIndex, VerifyBlindIndex
		if ct, err := kr.Encrypt(""); err != nil || ct != "" {
			t.Fatalf("Encrypt(\"\") with passthrough = (%q, %v), want (\"\", nil)", ct, err)
		}
		if pt, err := kr.Decrypt(""); err != nil || pt != "" {
			t.Fatalf("Decrypt(\"\") with passthrough = (%q, %v), want (\"\", nil)", pt, err)
		}
		if kr.IsEncrypted("") {
			t.Fatal("IsEncrypted(\"\") must be false")
		}
		if bi := kr.BlindIndex("   "); bi != "" {
			t.Fatalf("BlindIndex(\"   \") with normalizer+passthrough = %q, want \"\"", bi)
		}
		if kr.VerifyBlindIndex("", "") || kr.VerifyBlindIndex("   ", "") {
			t.Fatal("VerifyBlindIndex must return false for empty digests")
		}

		// Unpadded RawStdEncoding round-trip (must contain no '=' padding)
		ct, err := kr.Encrypt("alice@example.com")
		if err != nil {
			t.Fatalf("Encrypt failed: %v", err)
		}
		if strings.Contains(ct, "=") {
			t.Fatalf("RawStdEncoding ciphertext must not contain padding: %q", ct)
		}
		if !kr.IsEncrypted(ct) {
			t.Fatalf("IsEncrypted(%q) = false, want true", ct)
		}
		pt, err := kr.Decrypt(ct)
		if err != nil || pt != "alice@example.com" {
			t.Fatalf("Decrypt = (%q, %v), want (alice@example.com, nil)", pt, err)
		}

		// Normalizer makes whitespace/case variants produce identical blind index
		idx1 := kr.BlindIndex("  Alice@Example.COM ")
		idx2 := kr.BlindIndex("alice@example.com")
		if idx1 == "" || idx1 != idx2 {
			t.Fatalf("normalized blind indexes mismatch: %q vs %q", idx1, idx2)
		}
		if !kr.VerifyBlindIndex("ALICE@EXAMPLE.COM", idx2) {
			t.Fatal("VerifyBlindIndex failed for normalized variant")
		}

		// Verify derivator produced exact expected HMAC vector
		expectedMACKey, _ := hmacDerivator(master)
		h := hmac.New(sha256.New, expectedMACKey)
		h.Write([]byte("alice@example.com"))
		if idx2 != hex.EncodeToString(h.Sum(nil)) {
			t.Fatalf("BlindIndex vector mismatch: got %q", idx2)
		}
	})

	t.Run("custom_mac_info_and_explicit_mac_key_and_raw_url_encoding", func(t *testing.T) {
		explicitMAC := testMasterKey(99)
		origMAC := append([]byte(nil), explicitMAC...)

		krMAC, err := fieldcrypto.NewKeyring(
			master,
			fieldcrypto.WithEncoding(base64.RawURLEncoding),
			fieldcrypto.WithMACKey(explicitMAC),
		)
		if err != nil {
			t.Fatalf("NewKeyring(WithMACKey): %v", err)
		}
		// Mutate caller slice to verify defensive copy
		for i := range explicitMAC {
			explicitMAC[i] = 0
		}

		h := hmac.New(sha256.New, origMAC)
		h.Write([]byte("token-value"))
		wantIdx := hex.EncodeToString(h.Sum(nil))
		if got := krMAC.BlindIndex("token-value"); got != wantIdx {
			t.Fatalf("WithMACKey BlindIndex = %q, want %q", got, wantIdx)
		}

		ct, err := krMAC.Encrypt("url-safe-payload-123456")
		if err != nil {
			t.Fatalf("Encrypt RawURL: %v", err)
		}
		if strings.ContainsAny(ct, "+/=") {
			t.Fatalf("RawURLEncoding ciphertext must not contain +/= : %q", ct)
		}
		if pt, err := krMAC.Decrypt(ct); err != nil || pt != "url-safe-payload-123456" {
			t.Fatalf("Decrypt RawURL = (%q, %v)", pt, err)
		}

		// WithMACInfo derives under explicit HKDF info label
		krMACInfo, err := fieldcrypto.NewKeyring(master, fieldcrypto.WithMACInfo("custom-mac-label"))
		if err != nil {
			t.Fatalf("NewKeyring(WithMACInfo): %v", err)
		}
		krDefault, err := fieldcrypto.NewKeyring(master)
		if err != nil {
			t.Fatalf("NewKeyring(default): %v", err)
		}
		if krMACInfo.BlindIndex("x") == krDefault.BlindIndex("x") {
			t.Fatal("WithMACInfo must produce distinct MAC subkey from default")
		}
	})

	t.Run("invalid_mac_key_and_derivator_errors", func(t *testing.T) {
		if _, err := fieldcrypto.NewKeyring(master, fieldcrypto.WithMACKey([]byte("too-short"))); !errors.Is(err, fieldcrypto.ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey for short WithMACKey, got %v", err)
		}
		if _, err := fieldcrypto.NewKeyring(master, fieldcrypto.WithBlindIndexDerivator(func([]byte) ([]byte, error) {
			return nil, errors.New("kdf failed")
		})); !errors.Is(err, fieldcrypto.ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey for failing derivator, got %v", err)
		}
		if _, err := fieldcrypto.NewKeyring(master, fieldcrypto.WithBlindIndexDerivator(func([]byte) ([]byte, error) {
			return []byte("short"), nil
		})); !errors.Is(err, fieldcrypto.ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey for short derived key, got %v", err)
		}
	})
}

func TestKeyring_OptionReuseAndPostCloseFailClosed(t *testing.T) {
	t.Parallel()

	master := testMasterKey(61)
	macKey := testMasterKey(73)
	legacyKey := testMasterKey(89)
	legacyCT := encryptRawLegacy(t, legacyKey, "legacy-payload", nil)

	// Zero-key HMAC reference to guarantee we NEVER silently sign with 0x00*32.
	zeroMAC := hmac.New(sha256.New, make([]byte, 32))
	zeroMAC.Write([]byte("alice@example.com"))
	zeroDigest := hex.EncodeToString(zeroMAC.Sum(nil))

	wantMAC := hmac.New(sha256.New, macKey)
	wantMAC.Write([]byte("alice@example.com"))
	wantDigest := hex.EncodeToString(wantMAC.Sum(nil))

	// Reuse the SAME Option closures across sequential and concurrent NewKeyring calls.
	macOpt := fieldcrypto.WithMACKey(macKey)
	legacyOpt := fieldcrypto.WithLegacyKey(legacyKey)
	// Mutate caller slices immediately after constructing options.
	clear(macKey)
	clear(legacyKey)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			kr, err := fieldcrypto.NewKeyring(master, macOpt, legacyOpt)
			if err != nil {
				t.Errorf("NewKeyring with reused options failed: %v", err)
				return
			}
			gotDigest := kr.BlindIndex("alice@example.com")
			if gotDigest != wantDigest {
				t.Errorf("BlindIndex = %q, want %q (zeroDigest=%q)", gotDigest, wantDigest, zeroDigest)
			}
			if gotDigest == zeroDigest {
				t.Errorf("BlindIndex silently signed with zeroized 0x00*32 key")
			}
			if !kr.VerifyBlindIndex("alice@example.com", wantDigest) {
				t.Errorf("VerifyBlindIndex returned false for valid digest")
			}
			pt, err := kr.Decrypt(legacyCT)
			if err != nil || pt != "legacy-payload" {
				t.Errorf("legacy Decrypt with reused option = (%q, %v)", pt, err)
			}
			kr.Close()
		}()
	}
	wg.Wait()

	// Post-Close fail-closed behavior and concurrent Close race safety.
	kr, err := fieldcrypto.NewKeyring(master, macOpt, legacyOpt)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	ct, err := kr.Encrypt("secret-record")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !kr.VerifyBlindIndex("alice@example.com", wantDigest) {
		t.Fatal("VerifyBlindIndex should succeed before Close")
	}

	// Race readers against concurrent Close() under -race.
	var closeWG sync.WaitGroup
	for i := 0; i < 8; i++ {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			for j := 0; j < 20; j++ {
				_ = kr.BlindIndex("alice@example.com")
				_ = kr.VerifyBlindIndex("alice@example.com", wantDigest)
				_, _ = kr.Encrypt("x")
				_, _ = kr.Decrypt(ct)
				_ = kr.IsEncrypted(ct)
			}
		}()
	}
	kr.Close()
	kr.Close() // idempotent
	closeWG.Wait()

	if got := kr.BlindIndex("alice@example.com"); got != "" {
		t.Fatalf("post-Close BlindIndex = %q, want empty string", got)
	}
	if kr.VerifyBlindIndex("alice@example.com", zeroDigest) {
		t.Fatal("post-Close VerifyBlindIndex accepted zero-key HMAC digest!")
	}
	if kr.VerifyBlindIndex("alice@example.com", wantDigest) {
		t.Fatal("post-Close VerifyBlindIndex accepted prior digest!")
	}
	if kr.VerifyBlindIndex("alice@example.com", "") {
		t.Fatal("post-Close VerifyBlindIndex accepted empty digest!")
	}
	if _, err := kr.Encrypt("after-close"); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
		t.Fatalf("post-Close Encrypt error = %v, want ErrKeyringClosed", err)
	}
	if _, err := kr.Decrypt(ct); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
		t.Fatalf("post-Close Decrypt error = %v, want ErrKeyringClosed", err)
	}
	if kr.IsEncrypted(ct) {
		t.Fatal("post-Close IsEncrypted = true, want false")
	}
}

func TestKeyring_BlindIndexEmptyPassthroughMatrixAndGoldenVectors(t *testing.T) {
	t.Parallel()

	master := []byte("0123456789abcdef0123456789abcdef")
	explicitMACKey := []byte("fedcba9876543210fedcba9876543210")

	// Independent RFC 5869 / HMAC-SHA256 golden vectors for "".
	const (
		goldenExplicitEmpty = "fe7faf20348a0778cafb2a8ed5923c74cf296d8e582b7b6bf713d0f1f05eae34"
		goldenExplicitAlice = "367d73bff8d25d0cdb79c7f2af6ab7651fbf4f9e5e65fc463d2db95384e9c11e"
		goldenHKDFEmpty     = "42a97003b032c5fba0691a029ba0f67cd4ea63b8dbdcba8e8fd285e52f5eface"
	)

	// Verify HKDF-derived golden vector with WithEmptyPassthrough(true) + WithBlindIndexEmptyPassthrough(false).
	t.Run("hkdf_golden_vector_empty_passthrough_with_blind_index_computed", func(t *testing.T) {
		kr, err := fieldcrypto.NewKeyring(
			master,
			fieldcrypto.WithEmptyPassthrough(true),
			fieldcrypto.WithBlindIndexEmptyPassthrough(false),
		)
		if err != nil {
			t.Fatalf("NewKeyring: %v", err)
		}
		if ct, err := kr.Encrypt(""); err != nil || ct != "" {
			t.Fatalf("Encrypt(\"\") = (%q, %v), want (\"\", nil)", ct, err)
		}
		if pt, err := kr.Decrypt(""); err != nil || pt != "" {
			t.Fatalf("Decrypt(\"\") = (%q, %v), want (\"\", nil)", pt, err)
		}
		if got := kr.BlindIndex(""); got != goldenHKDFEmpty {
			t.Fatalf("BlindIndex(\"\") = %q, want golden %q", got, goldenHKDFEmpty)
		}
		if !kr.VerifyBlindIndex("", goldenHKDFEmpty) {
			t.Fatal("VerifyBlindIndex(\"\", goldenHKDFEmpty) = false, want true")
		}
		if kr.VerifyBlindIndex("", "") {
			t.Fatal("VerifyBlindIndex(\"\", \"\") = true, want false")
		}
	})

	// Full 2x2 matrix + inherited defaults + reversed option ordering.
	cases := []struct {
		name               string
		opts               []fieldcrypto.Option
		wantEncPassthrough bool
		wantBIPassthrough  bool
	}{
		{
			name:               "default_both_false",
			opts:               nil,
			wantEncPassthrough: false,
			wantBIPassthrough:  false,
		},
		{
			name:               "empty_passthrough_true_inherited_by_blind_index",
			opts:               []fieldcrypto.Option{fieldcrypto.WithEmptyPassthrough(true)},
			wantEncPassthrough: true,
			wantBIPassthrough:  true,
		},
		{
			name: "matrix_false_false",
			opts: []fieldcrypto.Option{
				fieldcrypto.WithEmptyPassthrough(false),
				fieldcrypto.WithBlindIndexEmptyPassthrough(false),
			},
			wantEncPassthrough: false,
			wantBIPassthrough:  false,
		},
		{
			name: "matrix_false_true",
			opts: []fieldcrypto.Option{
				fieldcrypto.WithEmptyPassthrough(false),
				fieldcrypto.WithBlindIndexEmptyPassthrough(true),
			},
			wantEncPassthrough: false,
			wantBIPassthrough:  true,
		},
		{
			name: "matrix_true_false",
			opts: []fieldcrypto.Option{
				fieldcrypto.WithEmptyPassthrough(true),
				fieldcrypto.WithBlindIndexEmptyPassthrough(false),
			},
			wantEncPassthrough: true,
			wantBIPassthrough:  false,
		},
		{
			name: "matrix_true_false_reversed_option_order",
			opts: []fieldcrypto.Option{
				fieldcrypto.WithBlindIndexEmptyPassthrough(false),
				fieldcrypto.WithEmptyPassthrough(true),
			},
			wantEncPassthrough: true,
			wantBIPassthrough:  false,
		},
		{
			name: "matrix_true_true",
			opts: []fieldcrypto.Option{
				fieldcrypto.WithEmptyPassthrough(true),
				fieldcrypto.WithBlindIndexEmptyPassthrough(true),
			},
			wantEncPassthrough: true,
			wantBIPassthrough:  true,
		},
		{
			name: "matrix_false_true_reversed_option_order",
			opts: []fieldcrypto.Option{
				fieldcrypto.WithBlindIndexEmptyPassthrough(true),
				fieldcrypto.WithEmptyPassthrough(false),
			},
			wantEncPassthrough: false,
			wantBIPassthrough:  true,
		},
	}

	aad := []byte("table:records|col:field")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]fieldcrypto.Option{
				fieldcrypto.WithMACKey(explicitMACKey),
				fieldcrypto.WithBlindIndexNormalizer(strings.TrimSpace),
			}, tc.opts...)
			kr, err := fieldcrypto.NewKeyring(master, opts...)
			if err != nil {
				t.Fatalf("NewKeyring: %v", err)
			}

			// 1. Encrypt / Decrypt empty behavior.
			ct, err := kr.Encrypt("")
			if err != nil {
				t.Fatalf("Encrypt(\"\"): %v", err)
			}
			ctAAD, err := kr.EncryptWithAAD("", aad)
			if err != nil {
				t.Fatalf("EncryptWithAAD(\"\"): %v", err)
			}
			if tc.wantEncPassthrough {
				if ct != "" || ctAAD != "" {
					t.Fatalf("expected empty passthrough ciphertexts, got %q and %q", ct, ctAAD)
				}
				if pt, err := kr.Decrypt(""); err != nil || pt != "" {
					t.Fatalf("Decrypt(\"\") = (%q, %v), want (\"\", nil)", pt, err)
				}
				if pt, err := kr.DecryptWithAAD("", aad); err != nil || pt != "" {
					t.Fatalf("DecryptWithAAD(\"\") = (%q, %v), want (\"\", nil)", pt, err)
				}
			} else {
				if !kr.IsEncrypted(ct) || !kr.IsEncrypted(ctAAD) {
					t.Fatalf("expected versioned encrypted ciphertexts, got %q and %q", ct, ctAAD)
				}
				if pt, err := kr.Decrypt(ct); err != nil || pt != "" {
					t.Fatalf("Decrypt(ct) = (%q, %v), want (\"\", nil)", pt, err)
				}
				if pt, err := kr.DecryptWithAAD(ctAAD, aad); err != nil || pt != "" {
					t.Fatalf("DecryptWithAAD(ctAAD) = (%q, %v), want (\"\", nil)", pt, err)
				}
				if _, err := kr.Decrypt(""); !errors.Is(err, fieldcrypto.ErrInvalidCiphertext) {
					t.Fatalf("Decrypt(\"\") = %v, want ErrInvalidCiphertext", err)
				}
			}

			// 2. BlindIndex / VerifyBlindIndex empty & whitespace-normalized behavior.
			gotEmpty := kr.BlindIndex("")
			gotSpaces := kr.BlindIndex("  \t\n ")
			if tc.wantBIPassthrough {
				if gotEmpty != "" || gotSpaces != "" {
					t.Fatalf("expected empty blind index passthrough, got %q and %q", gotEmpty, gotSpaces)
				}
				if kr.VerifyBlindIndex("", "") || kr.VerifyBlindIndex("", goldenExplicitEmpty) || kr.VerifyBlindIndex("   ", "") {
					t.Fatal("VerifyBlindIndex must return false when blind-index empty passthrough is enabled")
				}
			} else {
				if gotEmpty != goldenExplicitEmpty {
					t.Fatalf("BlindIndex(\"\") = %q, want golden %q", gotEmpty, goldenExplicitEmpty)
				}
				if gotSpaces != goldenExplicitEmpty {
					t.Fatalf("BlindIndex(spaces) = %q, want golden %q", gotSpaces, goldenExplicitEmpty)
				}
				if !kr.VerifyBlindIndex("", goldenExplicitEmpty) || !kr.VerifyBlindIndex("   ", goldenExplicitEmpty) {
					t.Fatal("VerifyBlindIndex must verify golden HMAC digest for empty/whitespace values")
				}
				if kr.VerifyBlindIndex("", "") {
					t.Fatal("VerifyBlindIndex(\"\", \"\") must return false")
				}
			}

			// 3. Non-empty inputs behave identically across every combination.
			nonEmptyCT, err := kr.Encrypt("alice@example.com")
			if err != nil {
				t.Fatalf("Encrypt(non-empty): %v", err)
			}
			if pt, err := kr.Decrypt(nonEmptyCT); err != nil || pt != "alice@example.com" {
				t.Fatalf("Decrypt(non-empty) = (%q, %v)", pt, err)
			}
			if got := kr.BlindIndex(" alice@example.com "); got != goldenExplicitAlice {
				t.Fatalf("BlindIndex(non-empty) = %q, want golden %q", got, goldenExplicitAlice)
			}
			if !kr.VerifyBlindIndex("alice@example.com", goldenExplicitAlice) {
				t.Fatal("VerifyBlindIndex(non-empty) = false, want true")
			}

			// 4. Post-Close always fails closed regardless of passthrough configuration.
			kr.Close()
			if _, err := kr.Encrypt(""); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
				t.Fatalf("post-Close Encrypt(\"\") = %v, want ErrKeyringClosed", err)
			}
			if _, err := kr.Decrypt(""); !errors.Is(err, fieldcrypto.ErrKeyringClosed) {
				t.Fatalf("post-Close Decrypt(\"\") = %v, want ErrKeyringClosed", err)
			}
			if got := kr.BlindIndex(""); got != "" {
				t.Fatalf("post-Close BlindIndex(\"\") = %q, want \"\"", got)
			}
			if kr.VerifyBlindIndex("", goldenExplicitEmpty) {
				t.Fatal("post-Close VerifyBlindIndex accepted empty digest")
			}
		})
	}

	t.Run("blind_index_does_not_invoke_normalizer_after_close", func(t *testing.T) {
		normalizerCalls := 0
		kr, err := fieldcrypto.NewKeyring(
			master,
			fieldcrypto.WithBlindIndexNormalizer(func(s string) string {
				normalizerCalls++
				return strings.ToLower(strings.TrimSpace(s))
			}),
		)
		if err != nil {
			t.Fatalf("NewKeyring: %v", err)
		}
		digest := kr.BlindIndex(" Alice@Example.COM ")
		if digest == "" || normalizerCalls != 1 {
			t.Fatalf("pre-Close BlindIndex = (%q, calls=%d), want non-empty and 1 call", digest, normalizerCalls)
		}
		kr.Close()
		if got := kr.BlindIndex(" Alice@Example.COM "); got != "" {
			t.Fatalf("post-Close BlindIndex = %q, want empty string", got)
		}
		if kr.VerifyBlindIndex(" Alice@Example.COM ", digest) {
			t.Fatal("post-Close VerifyBlindIndex = true, want false")
		}
		if normalizerCalls != 1 {
			t.Fatalf("normalizer was invoked %d times after Close, want 1", normalizerCalls)
		}
	})
}
