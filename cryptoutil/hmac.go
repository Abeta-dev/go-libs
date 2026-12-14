// SPDX-License-Identifier: MIT

package cryptoutil

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
)

// ConstantTimeEqual compares two strings in constant time with respect to their
// byte contents when their lengths match, avoiding timing side channels.
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// SignHMACSHA256Hex computes the lowercase hexadecimal HMAC-SHA256 digest of
// payload keyed by secret.
func SignHMACSHA256Hex(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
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
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return hmac.Equal(mac.Sum(nil), provided)
}
