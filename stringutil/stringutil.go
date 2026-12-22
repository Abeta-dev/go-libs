// SPDX-License-Identifier: MIT

// Package stringutil provides domain-agnostic string helper functions.
//
// Has zero knowledge of any business domain. Suitable for use in any service
// that imports go-libs.
package stringutil

import (
	"crypto/rand"
	"errors"
	"io"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OrDefault returns s if non-empty, otherwise returns the defaultVal.
// Replaces ad-hoc ternary patterns across the codebase.
func OrDefault(s, defaultVal string) string {
	if s == "" {
		return defaultVal
	}
	return s
}

// Truncate returns the first n runes of s. If s is shorter than n, returns s unchanged.
// If n <= 0, returns an empty string. Safe for multi-byte UTF-8 strings.
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// MaskEmail masks an email address for safe logging.
// Empty or whitespace-only inputs return "". Malformed non-empty inputs
// (missing local part or domain around '@', or containing internal whitespace
// or control characters) return "**@**".
// Local parts always mask at least one rune so short addresses never pass
// through unmasked:
//   - 1 rune:   "a@example.com"        -> "*@example.com"
//   - 2 runes:  "ab@example.com"       -> "a*@example.com"
//   - 3+ runes: "john.doe@example.com" -> "jo******@example.com"
func MaskEmail(email string) string {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return ""
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at < 0 {
		return "**@**"
	}
	local := strings.TrimSpace(trimmed[:at])
	domain := strings.TrimSpace(trimmed[at+1:])
	if local == "" || domain == "" || hasControlOrSpace(local) || hasControlOrSpace(domain) {
		return "**@**"
	}
	runeCount := utf8.RuneCountInString(local)
	switch runeCount {
	case 1:
		return "*@" + domain
	case 2:
		_, s1 := utf8.DecodeRuneInString(local)
		return local[:s1] + "*@" + domain
	default:
		_, s1 := utf8.DecodeRuneInString(local)
		_, s2 := utf8.DecodeRuneInString(local[s1:])
		maskLen := runeCount - 2
		var b strings.Builder
		b.Grow(s1 + s2 + maskLen + 1 + len(domain))
		b.WriteString(local[:s1+s2])
		for range maskLen {
			b.WriteByte('*')
		}
		b.WriteByte('@')
		b.WriteString(domain)
		return b.String()
	}
}

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// MaskPhone masks a phone number for safe logging.
// Empty or whitespace-only inputs return "".
// Non-empty inputs with 4 or fewer digits (unicode.IsDigit) return "****" so
// short, formatted, or non-numeric inputs never leak digits or raw text.
// Longer inputs preserve a leading '+' if present, mask all leading digits
// with '*', and retain only the last 4 digits.
func MaskPhone(phone string) string {
	trimmed := strings.TrimSpace(phone)
	if trimmed == "" {
		return ""
	}
	prefix := ""
	body := trimmed
	if trimmed[0] == '+' {
		prefix = "+"
		body = trimmed[1:]
	}
	var tail [4]rune
	digitCount := 0
	for _, r := range body {
		if unicode.IsDigit(r) {
			tail[digitCount%4] = r
			digitCount++
		}
	}
	if digitCount <= 4 {
		return "****"
	}
	maskLen := digitCount - 4
	tailBytes := 0
	for _, r := range tail {
		tailBytes += utf8.RuneLen(r)
	}
	var b strings.Builder
	b.Grow(len(prefix) + maskLen + tailBytes)
	b.WriteString(prefix)
	for range maskLen {
		b.WriteByte('*')
	}
	start := digitCount % 4
	for i := range 4 {
		b.WriteRune(tail[(start+i)%4])
	}
	return b.String()
}

// TrimAndLower trims whitespace and lowercases a string.
// Useful for normalising email addresses before DB lookup.
func TrimAndLower(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// IsBlank returns true if the string is empty or contains only whitespace.
func IsBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

// FirstNonEmpty returns the first whitespace-trimmed string in values that is
// non-blank. Returns "" if values is empty or every entry is blank.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// NullIfBlank returns nil when s is empty or contains only whitespace;
// otherwise it returns a pointer to the whitespace-trimmed string.
func NullIfBlank(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// ContainsAny returns true if s contains any of the given substrings.
func ContainsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

var randReader = rand.Reader

// RandomStringFromReader returns a random string of length n drawn from charset using reader r.
func RandomStringFromReader(r io.Reader, length int, charset string) (string, error) {
	if charset == "" {
		return "", errors.New("stringutil: charset cannot be empty")
	}
	password := make([]byte, length)
	for i := range password {
		n, err := rand.Int(r, big.NewInt(int64(len(charset))))
		if err != nil {
			return "", err
		}
		password[i] = charset[n.Int64()]
	}
	return string(password), nil
}

// RandomStringFromCharset returns a cryptographically secure random string of length n drawn from charset.
func RandomStringFromCharset(length int, charset string) (string, error) {
	return RandomStringFromReader(randReader, length, charset)
}

// RandomSecureString returns a random string of the specified length containing alphanumeric characters and symbols (!@#$).
// Uses crypto/rand for cryptographic security.
func RandomSecureString(length int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$"
	return RandomStringFromCharset(length, charset)
}

const alphanumericCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

var (
	// ErrInvalidPrefix is returned when a prefix is empty or contains disallowed characters.
	ErrInvalidPrefix = errors.New("stringutil: prefix must be non-empty and contain only alphanumeric, hyphen, or underscore characters")
	// ErrInvalidLength is returned when a requested random length is not positive.
	ErrInvalidLength = errors.New("stringutil: length must be greater than zero")
)

// RandomAlphanumeric returns a cryptographically secure random string of the specified length
// strictly consisting of alphanumeric characters ([a-zA-Z0-9]).
func RandomAlphanumeric(length int) (string, error) {
	return RandomStringFromCharset(length, alphanumericCharset)
}

// PrefixedIDFromReader generates an identifier of the form "<prefix>_<random>"
// where random is an alphanumeric string of the given length drawn from r.
// prefix must be non-empty and contain only ASCII letters, digits, hyphens, or underscores,
// and length must be greater than zero.
func PrefixedIDFromReader(r io.Reader, prefix string, length int) (string, error) {
	if !isValidIDPrefix(prefix) {
		return "", ErrInvalidPrefix
	}
	if length <= 0 {
		return "", ErrInvalidLength
	}
	if r == nil {
		r = randReader
	}
	suffix, err := RandomStringFromReader(r, length, alphanumericCharset)
	if err != nil {
		return "", err
	}
	return prefix + "_" + suffix, nil
}

// PrefixedID generates a cryptographically secure prefixed identifier of the form
// "<prefix>_<random>" using crypto/rand.
func PrefixedID(prefix string, length int) (string, error) {
	return PrefixedIDFromReader(randReader, prefix, length)
}

func isValidIDPrefix(prefix string) bool {
	if prefix == "" {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
