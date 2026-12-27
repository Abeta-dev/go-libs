// SPDX-License-Identifier: MIT

// Package piimask provides domain-agnostic PII masking and privacy-preserving
// digest helpers for audit logs, consent receipts, and safe observability.
package piimask

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"reflect"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	redactedOTP   = "[REDACTED_OTP]"
	redactedToken = "Bearer [REDACTED_TOKEN]" //nolint:gosec // G101: static redaction placeholder, not a credential
	redactedBasic = "Basic [REDACTED_TOKEN]"  //nolint:gosec // G101: static redaction placeholder, not a credential
	redactedKey   = "[REDACTED_KEY]"
	redactedValue = "[REDACTED]"
	maxScrubDepth = 64
)

var defaultSensitiveMapKeys = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"authorization",
	"api_key",
	"apikey",
	"private_key",
	"cvv",
	"otp",
	"mpin",
	"passcode",
	"cookie",     // Cookie, Set-Cookie
	"api-key",    // X-Api-Key and other hyphenated header names
	"session",    // session ids and session cookies
	"credential", // credentials, x-amz-credential
}

// stringSlicesMapType lets ScrubMap recognise http.Header, url.Values and other
// named map[string][]string types without importing net/http.
var stringSlicesMapType = reflect.TypeFor[map[string][]string]()

var (
	reBearerToken = regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9._~+/=-]{20,}`)
	reBasicAuth   = regexp.MustCompile(`(?i)\bBasic[ \t]+[A-Za-z0-9+/]{4,}={0,2}`)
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
//
// Deprecated: Since v0.24.0 (remove in >= v0.26.0). Use HMACClientIP instead.
// There are only about four billion IPv4 addresses, so anyone who learns the
// salt can recover every IP from these digests in minutes.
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

// HMACClientIP returns the lowercase hex HMAC-SHA256 of the trimmed client IP
// under key, for DPDP/GDPR consent and audit receipts. Keep key secret and at
// least 32 random bytes: the IPv4 space is small enough to brute-force, so the
// digest is only as private as the key. Returns "" if ip is blank or key is empty.
func HMACClientIP(ip string, key []byte) string {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" || len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(trimmed))
	return hex.EncodeToString(mac.Sum(nil))
}

// ScrubOTPsAndSecrets redacts one-time verification codes (Google G-###### and
// context-anchored OTP/MPIN/CVV/passcode values), HTTP Bearer tokens (20+ chars),
// and common API key prefixes (sk-, AIza, ghp_) while preserving currency amounts,
// ISO dates, and unrelated numeric values. It returns the scrubbed text and the
// total number of redactions performed.
func ScrubOTPsAndSecrets(text string) (scrubbed string, count int) {
	return scrubOTPsAndSecretsWithPlaceholders(text, redactedOTP, redactedToken, redactedKey)
}

func scrubOTPsAndSecretsWithPlaceholders(text, otpRepl, tokenRepl, keyRepl string) (scrubbed string, count int) {
	if text == "" {
		return "", 0
	}

	out := text
	var n int

	out, n = replaceWhole(out, reBearerToken, tokenRepl)
	count += n

	basicRepl := tokenRepl
	if tokenRepl == redactedToken {
		basicRepl = redactedBasic
	}
	out, n = replaceBasicAuth(out, basicRepl)
	count += n

	out, n = replaceWhole(out, reAPIKey, keyRepl)
	count += n

	out, n = replaceWhole(out, reGoogleOTP, otpRepl)
	count += n

	for _, re := range []*regexp.Regexp{reOTPDirect, reCVV3Direct, reOTPReverse, reOTPClause} {
		out, n = replaceDigitsGroup(out, re, otpRepl)
		count += n
	}

	return out, count
}

// replaceBasicAuth redacts "Basic <base64>" only when the base64 decodes to a
// printable UTF-8 "user:password" pair, catching short credentials (e.g. "a:123")
// while leaving ordinary words such as "Basic Optional" or "Basic membership" untouched.
func replaceBasicAuth(text, repl string) (out string, count int) {
	out = reBasicAuth.ReplaceAllStringFunc(text, func(m string) string {
		fields := strings.Fields(m)
		raw := strings.TrimRight(fields[len(fields)-1], "=")
		decoded, err := base64.RawStdEncoding.DecodeString(raw)
		if err != nil || !isBasicAuthPayload(decoded) {
			return m
		}
		count++
		return repl
	})
	return out, count
}

func isBasicAuthPayload(decoded []byte) bool {
	if bytes.IndexByte(decoded, ':') < 0 || !utf8.Valid(decoded) {
		return false
	}
	for _, r := range string(decoded) {
		if r < 0x20 || r == 0x7f || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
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
	return hasCurrencyPrefix(text, start)
}

func hasCurrencyPrefix(text string, start int) bool {
	prefix := strings.TrimRight(text[:start], " \t")
	if len(prefix) > 16 {
		prefix = prefix[len(prefix)-16:]
		for prefix != "" && !utf8.RuneStart(prefix[0]) {
			prefix = prefix[1:]
		}
	}
	return reCurrencyPrefix.MatchString(prefix)
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// ScrubMap returns a deep-copied map with values under sensitive keys replaced
// by "[REDACTED]" and all remaining string values (including inside nested maps
// and slices) scrubbed via ScrubOTPsAndSecrets.
//
// Matching against sensitive keys is case-insensitive and merges default
// sensitive key substrings (password, secret, token, authorization, api_key,
// private_key, cvv, otp, mpin, passcode, cookie, api-key, session, credential)
// with any caller-supplied sensitiveKeys. Values of type http.Header, url.Values
// or any other map[string][]string are scrubbed the same way and returned as
// map[string][]string.
// Returns nil if in is nil. The input map is never mutated.
func ScrubMap(in map[string]any, sensitiveKeys ...string) map[string]any {
	if in == nil {
		return nil
	}
	keys := make([]string, 0, len(defaultSensitiveMapKeys)+len(sensitiveKeys))
	keys = append(keys, defaultSensitiveMapKeys...)
	for _, k := range sensitiveKeys {
		if trimmed := strings.ToLower(strings.TrimSpace(k)); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	return scrubMapRecursive(in, keys, 0)
}

func scrubMapRecursive(in map[string]any, sensitiveKeys []string, depth int) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isSensitiveMapKey(k, sensitiveKeys) {
			out[k] = redactedValue
			continue
		}
		out[k] = scrubAnyValue(v, sensitiveKeys, depth+1)
	}
	return out
}

func scrubStringMap(in map[string]string, sensitiveKeys []string) any {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if isSensitiveMapKey(k, sensitiveKeys) {
			out[k] = redactedValue
			continue
		}
		out[k], _ = ScrubOTPsAndSecrets(v)
	}
	return out
}

func scrubAnySlice(in []any, sensitiveKeys []string, depth int) any {
	if in == nil {
		return nil
	}
	out := make([]any, len(in))
	for i, elem := range in {
		out[i] = scrubAnyValue(elem, sensitiveKeys, depth+1)
	}
	return out
}

func scrubMapSlice(in []map[string]any, sensitiveKeys []string, depth int) any {
	if in == nil {
		return nil
	}
	out := make([]map[string]any, len(in))
	for i, elem := range in {
		if elem != nil {
			out[i] = scrubMapRecursive(elem, sensitiveKeys, depth+1)
		}
	}
	return out
}

func scrubStringSlice(in []string) any {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, elem := range in {
		out[i], _ = ScrubOTPsAndSecrets(elem)
	}
	return out
}

func scrubAnyValue(v any, sensitiveKeys []string, depth int) any {
	if depth >= maxScrubDepth {
		return redactedValue
	}
	switch val := v.(type) {
	case string:
		scrubbed, _ := ScrubOTPsAndSecrets(val)
		return scrubbed
	case map[string]any:
		if val == nil {
			return nil
		}
		return scrubMapRecursive(val, sensitiveKeys, depth)
	case map[string]string:
		return scrubStringMap(val, sensitiveKeys)
	case []any:
		return scrubAnySlice(val, sensitiveKeys, depth)
	case []map[string]any:
		return scrubMapSlice(val, sensitiveKeys, depth)
	case []string:
		return scrubStringSlice(val)
	default:
		return scrubReflectedMap(v, sensitiveKeys)
	}
}

// scrubReflectedMap handles named map[string][]string types such as
// http.Header and url.Values, redacting sensitive keys (Authorization, Cookie,
// X-Api-Key, ...) and scrubbing every remaining value. Other values pass
// through unchanged.
func scrubReflectedMap(v any, sensitiveKeys []string) any {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Kind() != reflect.Map || !rv.Type().ConvertibleTo(stringSlicesMapType) {
		return v
	}
	in := rv.Convert(stringSlicesMapType).Interface().(map[string][]string)
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, vals := range in {
		if isSensitiveMapKey(k, sensitiveKeys) {
			out[k] = []string{redactedValue}
			continue
		}
		out[k], _ = scrubStringSlice(vals).([]string)
	}
	return out
}

func isSensitiveMapKey(key string, sensitiveKeys []string) bool {
	lower := strings.ToLower(key)
	for _, s := range sensitiveKeys {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}
