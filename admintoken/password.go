// SPDX-License-Identifier: MIT

package admintoken

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	// EnvHashBase64Prefix marks base64-encoded password hashes safe for environment
	// variables (preventing "$" interpolation in Docker Compose, systemd, and Kubernetes).
	EnvHashBase64Prefix = "b64:"
	// MaxEnvHashLength bounds accepted encoded password hash inputs.
	MaxEnvHashLength = 4096

	maxBcryptPasswordBytes = 72
)

var (
	// ErrInvalidEncodedHash is returned when an encoded password hash is empty, oversized,
	// contains control characters, has invalid base64 syntax, or is malformed for the verifier.
	ErrInvalidEncodedHash = errors.New("admintoken: invalid encoded password hash")
	// ErrPasswordMismatch is returned when a candidate plaintext credential does not match.
	ErrPasswordMismatch = errors.New("admintoken: password mismatch")
	// ErrNilVerifier is returned when VerifyPassword is called with a nil verifier callback.
	ErrNilVerifier = errors.New("admintoken: password verifier must not be nil")

	timingPadInput = []byte("admintoken-constant-time-pad")
)

// EncodeEnvHash encodes raw hash bytes into an environment-safe "b64:<base64>" string
// avoiding "$" interpolation issues in container orchestrators and shell profiles.
func EncodeEnvHash(hash []byte) (string, error) {
	if len(hash) == 0 || len(hash) > MaxEnvHashLength || hasControlByte(hash) {
		return "", ErrInvalidEncodedHash
	}
	return EnvHashBase64Prefix + base64.StdEncoding.EncodeToString(hash), nil
}

// DecodeEnvHash decodes either a raw password hash string (such as "$2a$12$...")
// or an environment-safe "b64:<standard-or-raw-base64>" encoded hash into raw bytes.
// Leading/trailing whitespace is trimmed; control characters and empty outputs are rejected.
func DecodeEnvHash(encoded string) ([]byte, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" || len(trimmed) > MaxEnvHashLength {
		return nil, ErrInvalidEncodedHash
	}
	if payload, ok := strings.CutPrefix(trimmed, EnvHashBase64Prefix); ok {
		return decodeBase64EnvHash(payload)
	}
	if hasControlChar(trimmed) {
		return nil, ErrInvalidEncodedHash
	}
	return []byte(trimmed), nil
}

func decodeBase64EnvHash(payload string) ([]byte, error) {
	clean := strings.TrimSpace(payload)
	if clean == "" || hasWhitespaceOrControl(clean) {
		return nil, ErrInvalidEncodedHash
	}
	enc := base64.RawStdEncoding.Strict()
	if strings.Contains(clean, "=") {
		enc = base64.StdEncoding.Strict()
	}
	decoded, err := enc.DecodeString(clean)
	if err != nil {
		return nil, ErrInvalidEncodedHash
	}
	if len(decoded) == 0 || len(decoded) > MaxEnvHashLength || hasControlByte(decoded) {
		clear(decoded)
		return nil, ErrInvalidEncodedHash
	}
	return decoded, nil
}

// VerifyPassword decodes encodedHash via DecodeEnvHash and verifies plaintext
// using the caller-supplied verifier function. Decoded hash and password slices
// are zeroized before returning.
func VerifyPassword(encodedHash, plaintext string, verifier func(hash, password []byte) error) error {
	if verifier == nil {
		return ErrNilVerifier
	}
	hash, err := DecodeEnvHash(encodedHash)
	if err != nil {
		return err
	}
	defer clear(hash)

	if plaintext == "" {
		return ErrPasswordMismatch
	}
	pw := []byte(plaintext)
	defer clear(pw)

	return verifier(hash, pw)
}

// VerifyBcrypt decodes encodedHash (raw bcrypt or "b64:" encoded) and verifies
// plaintext against it using constant-time bcrypt comparison. Candidate passwords
// exceeding bcrypt's 72-byte limit are rejected as ErrPasswordMismatch (never
// misclassified as ErrInvalidEncodedHash).
func VerifyBcrypt(encodedHash, plaintext string) error {
	return VerifyPassword(encodedHash, plaintext, verifyBcryptBytes)
}

func verifyBcryptBytes(hash, pw []byte) error {
	if _, err := bcrypt.Cost(hash); err != nil {
		return ErrInvalidEncodedHash
	}
	if len(pw) > maxBcryptPasswordBytes {
		return ErrPasswordMismatch
	}
	err := bcrypt.CompareHashAndPassword(hash, pw)
	if err == nil {
		return nil
	}
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return fmt.Errorf("%w: %w", ErrPasswordMismatch, err)
	}
	return ErrInvalidEncodedHash
}

// VerifyCredentialBcrypt verifies a case-insensitive identity (such as an admin email)
// and password in constant time. The stored bcrypt hash is validated upfront and always
// evaluated at its exact configured cost on both matching and non-matching identities
// (as well as empty or >72-byte passwords) to eliminate cost-mismatch timing and
// status-code enumeration oracles.
func VerifyCredentialBcrypt(expectedIdentity, encodedHash, candidateIdentity, plaintext string) error {
	hash, err := DecodeEnvHash(encodedHash)
	if err != nil {
		return err
	}
	defer clear(hash)

	if _, err := bcrypt.Cost(hash); err != nil {
		return ErrInvalidEncodedHash
	}

	want := strings.ToLower(strings.TrimSpace(expectedIdentity))
	got := strings.ToLower(strings.TrimSpace(candidateIdentity))
	idMatch := want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1

	pw := []byte(plaintext)
	defer clear(pw)

	pwValidLen := len(pw) > 0 && len(pw) <= maxBcryptPasswordBytes
	candidate := pw
	if !idMatch || !pwValidLen {
		candidate = timingPadInput
	}

	cmpErr := bcrypt.CompareHashAndPassword(hash, candidate)
	if cmpErr != nil && !errors.Is(cmpErr, bcrypt.ErrMismatchedHashAndPassword) {
		return ErrInvalidEncodedHash
	}
	if idMatch && pwValidLen && cmpErr == nil {
		return nil
	}
	return ErrPasswordMismatch
}

// VerifySHA256Hex decodes encodedHash (raw 64-char hex or "b64:" encoded SHA-256 hex digest)
// and verifies SHA-256(plaintext) against it in constant time. Suitable for high-entropy
// machine secrets or API keys; use VerifyBcrypt for human-chosen passwords.
func VerifySHA256Hex(encodedHash, plaintext string) error {
	return VerifyPassword(encodedHash, plaintext, verifySHA256HexBytes)
}

func verifySHA256HexBytes(hash, pw []byte) error {
	if len(hash) != sha256.Size*2 {
		return ErrInvalidEncodedHash
	}
	var expected [sha256.Size]byte
	if _, err := hex.Decode(expected[:], hash); err != nil {
		return ErrInvalidEncodedHash
	}
	actual := sha256.Sum256(pw)
	if subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
		return ErrPasswordMismatch
	}
	return nil
}

func hasControlByte(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

func hasWhitespaceOrControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
