// SPDX-License-Identifier: MIT

// Package piimask provides domain-agnostic PII masking and privacy-preserving
// digest helpers for audit logs, consent receipts, and safe observability.
package piimask

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

const (
	redactedOTP   = "[REDACTED_OTP]"
	redactedToken = "Bearer [REDACTED_TOKEN]" //nolint:gosec // G101: static redaction placeholder, not a credential
	redactedKey   = "[REDACTED_KEY]"
)

var (
	reBearerToken = regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9._~+/=-]{20,}`)
	reAPIKey      = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|AIza[0-9A-Za-z_-]{20,}|ghp_[A-Za-z0-9]{20,})`)
	reGoogleOTP   = regexp.MustCompile(`\bG-\d{6}\b`)

	reOTPDirect  = regexp.MustCompile(`(?i)\b(?:otp|verification[ \t]+code|one-time(?:[ \t]+(?:password|passcode|code|pin))?|mpin|cvv|security[ \t]+code|passcode|pin[ \t]+is)(?:[ \t]+is)?[ \t]*[:=\-]?[ \t]*(\d{4,8})\b`)
	reCVV3Direct = regexp.MustCompile(`(?i)\bcvv(?:[ \t]+is)?[ \t]*[:=\-]?[ \t]*(\d{3})\b`)
	reOTPReverse = regexp.MustCompile(`(?i)\b(\d{4,8})\b[ \t]+(?:is|as)(?:[ \t]+(?:your|the|a))?[ \t]+(?:otp|verification[ \t]+code|one-time|mpin|cvv|security[ \t]+code|passcode)\b`)
	reOTPClause  = regexp.MustCompile(`(?i)\b(?:otp|verification[ \t]+code|one-time(?:[ \t]+(?:password|passcode|code|pin))?|mpin|cvv|security[ \t]+code|passcode)\b(?:[^.!?\r\n]|Rs\.|\.\d){1,80}?(?:\bis\b|[:=])[ \t]*(\d{4,8})\b`)

	reCurrencyPrefix = regexp.MustCompile(`(?i)(?:₹|\$|€|£|\b(?:rs\.?|inr|usd|eur|gbp))$`)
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

// ScrubOTPsAndSecrets redacts one-time verification codes (Google G-###### and
// context-anchored OTP/MPIN/CVV/passcode values), HTTP Bearer tokens (20+ chars),
// and common API key prefixes (sk-, AIza, ghp_) while preserving currency amounts,
// ISO dates, and unrelated numeric values. It returns the scrubbed text and the
// total number of redactions performed.
func ScrubOTPsAndSecrets(text string) (scrubbed string, count int) {
	if text == "" {
		return "", 0
	}

	out := text
	var n int

	out, n = replaceWhole(out, reBearerToken, redactedToken)
	count += n

	out, n = replaceWhole(out, reAPIKey, redactedKey)
	count += n

	out, n = replaceWhole(out, reGoogleOTP, redactedOTP)
	count += n

	for _, re := range []*regexp.Regexp{reOTPDirect, reCVV3Direct, reOTPReverse, reOTPClause} {
		out, n = replaceDigitsGroup(out, re, redactedOTP)
		count += n
	}

	return out, count
}

func replaceWhole(text string, re *regexp.Regexp, repl string) (out string, count int) {
	out = re.ReplaceAllStringFunc(text, func(string) string {
		count++
		return repl
	})
	return out, count
}

func replaceDigitsGroup(text string, re *regexp.Regexp, repl string) (out string, count int) {
	matches := re.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	n := 0
	for _, loc := range matches {
		gStart, gEnd := loc[2], loc[3]
		if isProtectedNumber(text, gStart, gEnd) {
			continue
		}
		b.WriteString(text[last:gStart])
		b.WriteString(repl)
		last = gEnd
		n++
	}
	if n == 0 {
		return text, 0
	}
	b.WriteString(text[last:])
	return b.String(), n
}

func isProtectedNumber(text string, start, end int) bool {
	if end+1 < len(text) && (text[end] == '-' || text[end] == '.' || text[end] == ',') && isASCIIDigit(text[end+1]) {
		return true
	}
	if start >= 2 && (text[start-1] == '-' || text[start-1] == '.' || text[start-1] == ',') && isASCIIDigit(text[start-2]) {
		return true
	}
	prefix := strings.TrimRight(text[:start], " \t")
	return reCurrencyPrefix.MatchString(prefix)
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}
