// SPDX-License-Identifier: MIT

package cryptoutil_test

import (
	"bytes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/cryptoutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustDeriveKey(t *testing.T, label string) []byte {
	t.Helper()
	k, err := cryptoutil.DeriveKeyHKDF([]byte("master-seed-"+label), []byte("salt-1"), "field-aead")
	require.NoError(t, err)
	return k[:]
}

func TestDeriveKeyHKDF(t *testing.T) {
	k1, err := cryptoutil.DeriveKeyHKDF([]byte("input-key-material"), []byte("salt"), "context-a")
	require.NoError(t, err)
	k2, err := cryptoutil.DeriveKeyHKDF([]byte("input-key-material"), []byte("salt"), "context-a")
	require.NoError(t, err)
	k3, err := cryptoutil.DeriveKeyHKDF([]byte("input-key-material"), []byte("salt"), "context-b")
	require.NoError(t, err)

	assert.Equal(t, k1, k2)
	assert.NotEqual(t, k1, k3)

	_, err = cryptoutil.DeriveKeyHKDF(nil, []byte("salt"), "context")
	assert.True(t, errors.Is(err, cryptoutil.ErrEmptyIKM))

	cryptoutil.SetHKDFDeriveKey(func(_, _ []byte, _ string) ([]byte, error) {
		return nil, errors.New("hkdf failure")
	})
	defer cryptoutil.ResetHKDFDeriveKey()

	_, err = cryptoutil.DeriveKeyHKDF([]byte("ikm"), nil, "info")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "hkdf failure")
}

func TestNewKeyring(t *testing.T) {
	key1 := mustDeriveKey(t, "k1")
	key2 := mustDeriveKey(t, "k2")

	kr, err := cryptoutil.NewKeyring("k1", map[string][]byte{
		"k1": key1,
		"k2": key2,
	})
	require.NoError(t, err)
	assert.Equal(t, "k1", kr.PrimaryKID())
	assert.True(t, kr.HasKey("k1"))
	assert.True(t, kr.HasKey("k2"))
	assert.False(t, kr.HasKey("k3"))

	// Defensive copy on input and output
	key1[0] ^= 0xff
	got, ok := kr.Key("k1")
	require.True(t, ok)
	assert.NotEqual(t, key1[0], got[0])

	got[0] ^= 0xff
	gotAgain, ok := kr.Key("k1")
	require.True(t, ok)
	assert.NotEqual(t, got[0], gotAgain[0])

	_, ok = kr.Key("missing")
	assert.False(t, ok)

	// Nil keyring behavior
	var nilKR *cryptoutil.Keyring
	assert.Equal(t, "", nilKR.PrimaryKID())
	assert.False(t, nilKR.HasKey("k1"))
	_, ok = nilKR.Key("k1")
	assert.False(t, ok)

	// Error cases
	_, err = cryptoutil.NewKeyring("", map[string][]byte{"k1": key2})
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidKeyID))

	_, err = cryptoutil.NewKeyring("bad:kid", map[string][]byte{"bad:kid": key2})
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidKeyID))

	_, err = cryptoutil.NewKeyring("k 1", map[string][]byte{"k 1": key2})
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidKeyID))

	_, err = cryptoutil.NewKeyring("k1\x00", map[string][]byte{"k1\x00": key2})
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidKeyID))

	_, err = cryptoutil.NewKeyring("k1", nil)
	assert.True(t, errors.Is(err, cryptoutil.ErrEmptyKeyring))

	_, err = cryptoutil.NewKeyring("k1", map[string][]byte{"k1": key2, "bad:id": key2})
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidKeyID))

	_, err = cryptoutil.NewKeyring("k1", map[string][]byte{"k1": key2, "k2": make([]byte, 16)})
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidKeyLength))

	_, err = cryptoutil.NewKeyring("k1", map[string][]byte{"k2": key2})
	assert.True(t, errors.Is(err, cryptoutil.ErrPrimaryKeyNotFound))
}

func TestFieldCipher_SealOpenRotateAndFailClosed(t *testing.T) {
	k1 := mustDeriveKey(t, "v1")
	k2 := mustDeriveKey(t, "v2")

	kr1, err := cryptoutil.NewKeyring("k1", map[string][]byte{"k1": k1})
	require.NoError(t, err)
	fc1, err := cryptoutil.NewFieldCipher(kr1)
	require.NoError(t, err)

	aad := []byte("tenant:42|field:email")
	sealed, err := fc1.Seal("alice@example.com", aad)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(sealed, "v1:k1:"))
	assert.False(t, fc1.NeedsRotation(sealed))

	plain, err := fc1.Open(sealed, aad)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", plain)

	// Empty plaintext works cleanly
	sealedEmpty, err := fc1.Seal("", aad)
	require.NoError(t, err)
	plainEmpty, err := fc1.Open(sealedEmpty, aad)
	require.NoError(t, err)
	assert.Equal(t, "", plainEmpty)

	// Two seals produce distinct ciphertexts (fresh random nonces)
	sealed2, err := fc1.Seal("alice@example.com", aad)
	require.NoError(t, err)
	assert.NotEqual(t, sealed, sealed2)

	// Wrong AAD fails closed
	_, err = fc1.Open(sealed, []byte("tenant:99|field:email"))
	assert.True(t, errors.Is(err, cryptoutil.ErrDecryptFailed))

	// Tampered ciphertext fails closed
	parts := strings.Split(sealed, ":")
	raw, err := base64.StdEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	raw[len(raw)-1] ^= 0x01
	tampered := parts[0] + ":" + parts[1] + ":" + base64.StdEncoding.EncodeToString(raw)
	_, err = fc1.Open(tampered, aad)
	assert.True(t, errors.Is(err, cryptoutil.ErrDecryptFailed))

	// Key rotation: k2 primary, k1 retained for decryption
	kr2, err := cryptoutil.NewKeyring("k2", map[string][]byte{"k1": k1, "k2": k2})
	require.NoError(t, err)
	fc2, err := cryptoutil.NewFieldCipher(kr2)
	require.NoError(t, err)

	assert.True(t, fc2.NeedsRotation(sealed))
	plainRotated, err := fc2.Open(sealed, aad)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", plainRotated)

	reSealed, err := fc2.Seal(plainRotated, aad)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(reSealed, "v1:k2:"))
	assert.False(t, fc2.NeedsRotation(reSealed))

	// Unknown KID fails closed on fc1
	_, err = fc1.Open(reSealed, aad)
	assert.True(t, errors.Is(err, cryptoutil.ErrUnknownKeyID))

	// Envelope header KID substitution fails closed even if two KIDs share key material
	krAlias, err := cryptoutil.NewKeyring("k1", map[string][]byte{"k1": k1, "k1-alias": k1})
	require.NoError(t, err)
	fcAlias, err := cryptoutil.NewFieldCipher(krAlias)
	require.NoError(t, err)
	swappedKID := "v1:k1-alias:" + parts[2]
	_, err = fcAlias.Open(swappedKID, aad)
	assert.True(t, errors.Is(err, cryptoutil.ErrDecryptFailed))

	// Strict base64 rejects embedded CR/LF and non-canonical trailing padding bits
	withNewline := "v1:k1:" + parts[2][:4] + "\n" + parts[2][4:]
	_, err = fc1.Open(withNewline, aad)
	assert.True(t, errors.Is(err, cryptoutil.ErrMalformedCiphertext))

	sealed1Byte, err := fc1.Seal("x", aad) // len(raw)=12+1+16=29 bytes -> 1 padding '=' -> 2 unused trailing bits
	require.NoError(t, err)
	p1 := strings.Split(sealed1Byte, ":")
	payloadBytes := []byte(p1[2])
	// Flip lowest bit of last non-padding base64 char (non-canonical padding bit)
	idx := len(payloadBytes) - 2
	const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	pos := strings.IndexByte(b64Alphabet, payloadBytes[idx])
	require.GreaterOrEqual(t, pos, 0)
	payloadBytes[idx] = b64Alphabet[pos^1]
	_, err = fc1.Open("v1:k1:"+string(payloadBytes), aad)
	assert.True(t, errors.Is(err, cryptoutil.ErrMalformedCiphertext))

	// Malformed envelopes fail closed
	for _, bad := range []string{
		"",
		"v2:k1:AAAA",
		"v1::AAAA",
		"v1:bad kid:AAAA",
		"v1:k1:",
		"v1:k1:extra:part",
		"v1:k1:not-valid-base64!!!",
		"v1:k1:" + base64.StdEncoding.EncodeToString([]byte("too-short")),
	} {
		_, err = fc1.Open(bad, aad)
		assert.True(t, errors.Is(err, cryptoutil.ErrMalformedCiphertext), "envelope %q: got %v", bad, err)
	}
	assert.False(t, fc1.NeedsRotation("malformed"))

	// Nil receiver / zero-value FieldCipher / nil keyring fail closed
	_, err = cryptoutil.NewFieldCipher(nil)
	assert.True(t, errors.Is(err, cryptoutil.ErrNilKeyring))

	var nilFC *cryptoutil.FieldCipher
	_, err = nilFC.Seal("x", nil)
	assert.True(t, errors.Is(err, cryptoutil.ErrNilKeyring))
	_, err = nilFC.Open(sealed, nil)
	assert.True(t, errors.Is(err, cryptoutil.ErrNilKeyring))
	assert.False(t, nilFC.NeedsRotation(sealed))

	var zeroFC cryptoutil.FieldCipher
	assert.False(t, zeroFC.NeedsRotation(sealed))
}

func TestFieldCipher_InitAndRandFailureBranches(t *testing.T) {
	k1 := mustDeriveKey(t, "err")
	kr, err := cryptoutil.NewKeyring("k1", map[string][]byte{"k1": k1})
	require.NoError(t, err)

	t.Run("aes init failure", func(t *testing.T) {
		cryptoutil.SetAESNewCipher(func([]byte) (cipher.Block, error) {
			return nil, errors.New("aes failure")
		})
		defer cryptoutil.ResetAESNewCipher()

		_, err := cryptoutil.NewFieldCipher(kr)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "aes failure")
	})

	t.Run("gcm init failure", func(t *testing.T) {
		cryptoutil.SetCipherNewGCM(func(cipher.Block) (cipher.AEAD, error) {
			return nil, errors.New("gcm failure")
		})
		defer cryptoutil.ResetCipherNewGCM()

		_, err := cryptoutil.NewFieldCipher(kr)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "gcm failure")
	})

	t.Run("missing primary in constructed keyring", func(t *testing.T) {
		_, err := cryptoutil.NewFieldCipher(cryptoutil.NewKeyringMissingPrimaryForTest())
		assert.True(t, errors.Is(err, cryptoutil.ErrPrimaryKeyNotFound))
	})

	t.Run("nonce rand reader failure", func(t *testing.T) {
		fc, err := cryptoutil.NewFieldCipher(kr)
		require.NoError(t, err)

		cryptoutil.SetRandReader(errorReader{})
		defer cryptoutil.ResetRandReader()

		_, err = fc.Seal("hello", nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "nonce generation failed")
	})
}

func TestConstantTimeAndHMACSHA256Hex(t *testing.T) {
	assert.True(t, cryptoutil.ConstantTimeEqual("abc123", "abc123"))
	assert.False(t, cryptoutil.ConstantTimeEqual("abc123", "abc124"))
	assert.False(t, cryptoutil.ConstantTimeEqual("abc", "abcd"))

	payload := bytes.Repeat([]byte("webhook-event"), 3)
	sig := cryptoutil.SignHMACSHA256Hex("top-secret", payload)
	assert.Len(t, sig, 64)
	assert.True(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", payload, sig))
	assert.True(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", payload, strings.ToUpper(sig)))
	assert.True(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", payload, "  "+sig+"  "))
	assert.False(t, cryptoutil.VerifyHMACSHA256Hex("wrong-secret", payload, sig))
	assert.False(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", []byte("tampered"), sig))
	assert.False(t, cryptoutil.VerifyHMACSHA256Hex("", payload, sig))
	assert.False(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", payload, "not-hex!"))
	assert.False(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", payload, strings.Repeat("z", 64)))
	assert.False(t, cryptoutil.VerifyHMACSHA256Hex("top-secret", payload, strings.Repeat("a", 128)))
}
