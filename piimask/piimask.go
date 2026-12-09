// SPDX-License-Identifier: MIT

// Package piimask provides domain-agnostic PII masking and privacy-preserving
// digest helpers for audit logs, consent receipts, and safe observability.
package piimask

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// MaskPersonName masks each whitespace-delimited token in fullName while
// preserving the first and last Unicode rune of tokens with three or more runes.
// Two-rune tokens keep only their leading rune, and single-rune tokens become "*".
// Example: "Aarav Sharma" -> "A***v S****a".
func MaskPersonName(fullName string) string {
	fields := strings.Fields(fullName)
	if len(fields) == 0 {
		return ""
	}

	masked := make([]string, len(fields))
	for i, field := range fields {
		runes := []rune(field)
		switch len(runes) {
		case 1:
			masked[i] = "*"
		case 2:
			masked[i] = string(runes[0]) + "*"
		default:
			masked[i] = string(runes[0]) + strings.Repeat("*", len(runes)-2) + string(runes[len(runes)-1])
		}
	}
	return strings.Join(masked, " ")
}

// MaskIdentifier masks all leading Unicode runes of value with 'X', preserving
// only the trailing keepTail runes. If value is empty, it returns "".
// If keepTail <= 0 or len([]rune(value)) <= keepTail, every rune is masked with 'X'.
func MaskIdentifier(value string, keepTail int) string {
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if keepTail <= 0 || len(runes) <= keepTail {
		return strings.Repeat("X", len(runes))
	}
	return strings.Repeat("X", len(runes)-keepTail) + string(runes[len(runes)-keepTail:])
}

// HashClientIP returns a deterministic lowercase SHA-256 hex digest of the
// trimmed client IP address and salt for DPDP/GDPR consent and audit receipts.
// Returns "" if ip is empty or whitespace-only.
func HashClientIP(ip, salt string) string {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(salt))
	h.Write([]byte{0})
	h.Write([]byte(trimmed))
	return hex.EncodeToString(h.Sum(nil))
}
