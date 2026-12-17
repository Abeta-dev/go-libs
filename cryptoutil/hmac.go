// SPDX-License-Identifier: MIT

package cryptoutil

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// ConstantTimeEqual compares two strings in constant time with respect to their
// byte contents when their lengths match, avoiding timing side channels.
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func computeHMACSHA256(secret string, payload []byte) [sha256.Size]byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	var sum [sha256.Size]byte
	mac.Sum(sum[:0])
	return sum
}

// SignHMACSHA256Hex computes the lowercase hexadecimal HMAC-SHA256 digest of
// payload keyed by secret.
func SignHMACSHA256Hex(secret string, payload []byte) string {
	sum := computeHMACSHA256(secret, payload)
	return hex.EncodeToString(sum[:])
}

// VerifyHMACSHA256Hex verifies providedHex against the HMAC-SHA256 digest of
// payload keyed by secret in constant time. Fails closed if secret is empty or
// providedHex is not valid hex.
func VerifyHMACSHA256Hex(secret string, payload []byte, providedHex string) bool {
	if secret == "" {
		return false
	}
	trimmed := strings.TrimSpace(providedHex)
	if len(trimmed) != sha256.Size*2 {
		return false
	}
	provided, err := hex.DecodeString(trimmed)
	if err != nil {
		return false
	}
	sum := computeHMACSHA256(secret, payload)
	return hmac.Equal(sum[:], provided)
}

// SignHMACSHA256Base64 computes the standard Base64 HMAC-SHA256 digest of
// payload keyed by secret.
func SignHMACSHA256Base64(secret string, payload []byte) string {
	sum := computeHMACSHA256(secret, payload)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// VerifyHMACSHA256Base64 verifies providedB64 against the standard Base64
// HMAC-SHA256 digest of payload keyed by secret in constant time. Fails closed
// if secret is empty or providedB64 is not canonical standard Base64.
func VerifyHMACSHA256Base64(secret string, payload []byte, providedB64 string) bool {
	if secret == "" {
		return false
	}
	trimmed := strings.TrimSpace(providedB64)
	if len(trimmed) != base64.StdEncoding.EncodedLen(sha256.Size) || strings.ContainsAny(trimmed, "\r\n") {
		return false
	}
	provided, err := base64.StdEncoding.Strict().DecodeString(trimmed)
	if err != nil {
		return false
	}
	sum := computeHMACSHA256(secret, payload)
	return hmac.Equal(sum[:], provided)
}
