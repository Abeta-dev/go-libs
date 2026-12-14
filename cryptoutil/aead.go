// SPDX-License-Identifier: MIT

package cryptoutil

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// AES256KeySize is the required key size in bytes for AES-256-GCM operations.
	AES256KeySize = 32

	envelopeVersionV1 = "v1"
)

// Sentinel errors returned by AEAD, Keyring, and HKDF operations.
var (
	// ErrEmptyKeyring is returned when creating a Keyring with no keys.
	ErrEmptyKeyring = errors.New("cryptoutil: keyring must contain at least one key")
	// ErrInvalidKeyID is returned when a key ID is empty, has surrounding whitespace, or contains ':'.
	ErrInvalidKeyID = errors.New("cryptoutil: invalid key ID")
	// ErrPrimaryKeyNotFound is returned when the primary key ID is absent from the keyring map.
	ErrPrimaryKeyNotFound = errors.New("cryptoutil: primary key ID not found in keyring")
	// ErrInvalidKeyLength is returned when any key in a Keyring is not exactly 32 bytes.
	ErrInvalidKeyLength = errors.New("cryptoutil: key must be exactly 32 bytes")
	// ErrEmptyIKM is returned when DeriveKeyHKDF receives empty input keying material.
	ErrEmptyIKM = errors.New("cryptoutil: input keying material must not be empty")
	// ErrNilKeyring is returned when a nil or uninitialized Keyring/FieldCipher is used.
	ErrNilKeyring = errors.New("cryptoutil: keyring must not be nil")
	// ErrMalformedCiphertext is returned when a sealed envelope cannot be parsed.
	ErrMalformedCiphertext = errors.New("cryptoutil: malformed sealed envelope")
	// ErrUnknownKeyID is returned when a sealed envelope references a key ID not in the keyring.
	ErrUnknownKeyID = errors.New("cryptoutil: unknown key ID")
	// ErrDecryptFailed is returned when AEAD authentication or decryption fails.
	ErrDecryptFailed = errors.New("cryptoutil: decryption or authentication failed")
)

var (
	hkdfDeriveKey = func(ikm, salt []byte, info string) ([]byte, error) {
		return hkdf.Key(sha256.New, ikm, salt, info, AES256KeySize)
	}
	aesNewCipher = aes.NewCipher
	cipherNewGCM = cipher.NewGCM
)

// Keyring holds an immutable set of validated 32-byte AES-256 keys indexed by
// key ID (KID), with one designated primary KID used for sealing new values.
type Keyring struct {
	primaryKID string
	keys       map[string][]byte
}

func isValidKID(kid string) bool {
	return kid != "" && strings.TrimSpace(kid) == kid && !strings.Contains(kid, ":")
}

// NewKeyring validates keys and constructs an immutable Keyring.
// It fails closed if primaryKID is invalid, keys is empty, any key ID is invalid,
// any key is not exactly 32 bytes, or primaryKID is missing from keys.
func NewKeyring(primaryKID string, keys map[string][]byte) (*Keyring, error) {
	if !isValidKID(primaryKID) {
		return nil, ErrInvalidKeyID
	}
	if len(keys) == 0 {
		return nil, ErrEmptyKeyring
	}

	copied := make(map[string][]byte, len(keys))
	for kid, key := range keys {
		if !isValidKID(kid) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidKeyID, kid)
		}
		if len(key) != AES256KeySize {
			return nil, fmt.Errorf("%w: key %q has %d bytes", ErrInvalidKeyLength, kid, len(key))
		}
		cp := make([]byte, AES256KeySize)
		copy(cp, key)
		copied[kid] = cp
	}

	if _, ok := copied[primaryKID]; !ok {
		return nil, fmt.Errorf("%w: %q", ErrPrimaryKeyNotFound, primaryKID)
	}

	return &Keyring{
		primaryKID: primaryKID,
		keys:       copied,
	}, nil
}

// PrimaryKID returns the active primary key ID, or "" for a nil keyring.
func (k *Keyring) PrimaryKID() string {
	if k == nil {
		return ""
	}
	return k.primaryKID
}

// Key returns a defensive copy of the 32-byte key for kid, or (nil, false) if absent.
func (k *Keyring) Key(kid string) ([]byte, bool) {
	if k == nil {
		return nil, false
	}
	key, ok := k.keys[kid]
	if !ok {
		return nil, false
	}
	cp := make([]byte, len(key))
	copy(cp, key)
	return cp, true
}

// HasKey reports whether kid exists in the keyring.
func (k *Keyring) HasKey(kid string) bool {
	if k == nil {
		return false
	}
	_, ok := k.keys[kid]
	return ok
}

// DeriveKeyHKDF derives a deterministic 32-byte key from ikm, optional salt,
// and domain-separation context info using RFC 5869 HKDF-SHA256 (stdlib crypto/hkdf).
// Fails closed if ikm is empty.
func DeriveKeyHKDF(ikm, salt []byte, info string) ([AES256KeySize]byte, error) {
	var out [AES256KeySize]byte
	if len(ikm) == 0 {
		return out, ErrEmptyIKM
	}
	derived, err := hkdfDeriveKey(ikm, salt, info)
	if err != nil {
		return out, fmt.Errorf("cryptoutil: hkdf key derivation failed: %w", err)
	}
	copy(out[:], derived)
	return out, nil
}

// FieldCipher performs fail-closed AES-256-GCM AEAD encryption and decryption
// of individual fields using versioned envelopes ("v1:<kid>:<base64(nonce||ciphertext||tag)>")
// with key rotation support via Keyring.
type FieldCipher struct {
	primaryKID  string
	primaryAEAD cipher.AEAD
	aeads       map[string]cipher.AEAD
}

// NewFieldCipher creates a FieldCipher pre-initialized with AES-256-GCM AEAD
// instances for every key in kr. Fails closed if kr is nil or uninitialized.
func NewFieldCipher(kr *Keyring) (*FieldCipher, error) {
	if kr == nil || kr.primaryKID == "" || len(kr.keys) == 0 {
		return nil, ErrNilKeyring
	}

	aeads := make(map[string]cipher.AEAD, len(kr.keys))
	for kid, key := range kr.keys {
		block, err := aesNewCipher(key)
		if err != nil {
			return nil, fmt.Errorf("cryptoutil: aes cipher init failed for key %q: %w", kid, err)
		}
		aead, err := cipherNewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("cryptoutil: gcm init failed for key %q: %w", kid, err)
		}
		aeads[kid] = aead
	}

	primaryAEAD, ok := aeads[kr.primaryKID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrPrimaryKeyNotFound, kr.primaryKID)
	}

	return &FieldCipher{
		primaryKID:  kr.primaryKID,
		primaryAEAD: primaryAEAD,
		aeads:       aeads,
	}, nil
}

// Seal encrypts and authenticates plaintext bound to aad using the keyring's
// primary key and a fresh CSPRNG nonce. The returned envelope has the format
// "v1:<kid>:<base64(nonce||ciphertext||tag)>".
func (fc *FieldCipher) Seal(plaintext string, aad []byte) (string, error) {
	if fc == nil || fc.primaryAEAD == nil {
		return "", ErrNilKeyring
	}

	nonce := make([]byte, fc.primaryAEAD.NonceSize())
	if _, err := io.ReadFull(randReader, nonce); err != nil {
		return "", fmt.Errorf("cryptoutil: nonce generation failed: %w", err)
	}

	sealed := fc.primaryAEAD.Seal(nonce, nonce, []byte(plaintext), aad)
	encoded := base64.StdEncoding.EncodeToString(sealed)
	return envelopeVersionV1 + ":" + fc.primaryKID + ":" + encoded, nil
}

func parseSealedEnvelope(sealed string) (kid, payload string, ok bool) {
	parts := strings.SplitN(sealed, ":", 4)
	if len(parts) != 3 || parts[0] != envelopeVersionV1 || parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// Open authenticates and decrypts a versioned sealed envelope bound to aad.
// It fails closed on malformed envelopes, unknown key IDs, tampered ciphertext
// or authentication tags, and mismatched aad.
func (fc *FieldCipher) Open(sealed string, aad []byte) (string, error) {
	if fc == nil || len(fc.aeads) == 0 {
		return "", ErrNilKeyring
	}

	kid, payload, ok := parseSealedEnvelope(sealed)
	if !ok {
		return "", ErrMalformedCiphertext
	}

	aead, exists := fc.aeads[kid]
	if !exists {
		return "", fmt.Errorf("%w: %q", ErrUnknownKeyID, kid)
	}

	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrMalformedCiphertext, err)
	}

	nonceSize := aead.NonceSize()
	if len(raw) < nonceSize+aead.Overhead() {
		return "", ErrMalformedCiphertext
	}

	plain, err := aead.Open(nil, raw[:nonceSize], raw[nonceSize:], aad)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrDecryptFailed, err)
	}
	return string(plain), nil
}

// NeedsRotation reports whether sealed is a valid v1 envelope sealed with a
// key ID other than the FieldCipher's current primary KID.
func (fc *FieldCipher) NeedsRotation(sealed string) bool {
	if fc == nil {
		return false
	}
	kid, _, ok := parseSealedEnvelope(sealed)
	if !ok {
		return false
	}
	return kid != fc.primaryKID
}
