// SPDX-License-Identifier: MIT

package phoneutil

import (
	"errors"
	"strings"
)

const (
	// MinDigits is the minimum number of digits after '+' in a valid E.164 phone number.
	MinDigits = 7
	// MaxDigits is the maximum number of digits after '+' in a valid E.164 phone number (ITU-T E.164).
	MaxDigits = 15
	// MinCountryCodeDigits is the minimum number of digits in an ITU-T E.164 country calling code.
	MinCountryCodeDigits = 1
	// MaxCountryCodeDigits is the maximum number of digits in an ITU-T E.164 country calling code.
	MaxCountryCodeDigits = 3
	// DefaultVisibleSuffix is the maximum number of trailing digits preserved by Mask.
	DefaultVisibleSuffix = 4

	maxRawLength         = 128
	maxExtractedDigits   = MaxDigits + 2 // allows "00" international dialing prefix + 15 E.164 digits
	maxMaskDigits        = 32            // caps masked digit output at 33 bytes ('+' + 32 digits)
	minPrefixedDigitsLen = 11            // avoids double-prefixing 11..15 digit international inputs without '+'
	maxMaskPrefixDigits  = 2
	maskedFallback       = "****"
)

var (
	// ErrEmptyPhone is returned when a phone number input is empty or whitespace-only.
	ErrEmptyPhone = errors.New("phoneutil: empty phone number")
	// ErrInvalidPhone is returned when a phone number cannot be normalized to or fails strict E.164 validation.
	ErrInvalidPhone = errors.New("phoneutil: invalid E.164 phone number")
	// ErrInvalidCountryCode is returned when a non-empty default country calling code is malformed.
	ErrInvalidCountryCode = errors.New("phoneutil: invalid country calling code")
)

// IsValidE164 reports whether s is a strictly valid ITU-T E.164 phone number:
// a leading '+' followed by 7 to 15 ASCII digits whose first digit is in '1'..'9'.
//
// IsValidE164 performs zero heap allocations and runs in O(1) bounded time.
func IsValidE164(s string) bool {
	if len(s) < MinDigits+1 || len(s) > MaxDigits+1 || s[0] != '+' {
		return false
	}
	return isASCIIDigitsNoLeadingZero(s[1:])
}

// NormalizeE164 normalizes raw into a canonical ITU-T E.164 string ("+<digits>").
//
// It trims surrounding whitespace, strips ASCII formatting punctuation
// (' ', '-', '(', ')', '.') while rejecting leading or trailing '-' or '.'
// separators and enforcing balanced, non-empty, non-nested parentheses, rejects
// letters, control bytes, non-ASCII bytes, and misplaced '+' signs, and handles
// international and national forms:
//   - Inputs beginning with '+' must be followed immediately by a non-zero
//     ASCII digit ('1'..'9') and are validated directly as E.164 without
//     applying defaultCountryCode.
//   - Inputs beginning literally with the "00" international dialing prefix
//     (before stripping separators) are converted to '+' directly; punctuation-
//     separated leading zeros such as "0-0-..." are rejected fail-closed.
//   - Other inputs require a valid non-empty defaultCountryCode (1..3 ASCII digits,
//     first digit '1'..'9', optional leading '+'). A single leading trunk '0' is
//     stripped before prepending defaultCountryCode (for example, "09876543210"
//     with "91" or "+91" yields "+919876543210"). Inputs of 11..15 digits that
//     already begin with defaultCountryCode (without a leading trunk '0') are
//     not double-prefixed, whereas shorter national numbers whose subscriber
//     digits happen to match defaultCountryCode (such as a 10-digit number
//     "9123456789" with "91") are still prefixed cleanly.
//
// If defaultCountryCode is non-empty and invalid, ErrInvalidCountryCode is
// returned fail-closed even when raw already starts with '+'.
func NormalizeE164(raw, defaultCountryCode string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrEmptyPhone
	}

	var cc string
	if defaultCountryCode != "" {
		var err error
		cc, err = parseCountryCode(defaultCountryCode)
		if err != nil {
			return "", err
		}
	}

	if IsValidE164(trimmed) {
		return trimmed, nil
	}

	digitBuf, n, hasPlus, hasIntl00, ok := extractNormalizedDigits(trimmed)
	if !ok {
		return "", ErrInvalidPhone
	}
	return formatE164(digitBuf[:n], hasPlus, hasIntl00, cc)
}

// StripPlus validates that e164 is a strictly valid E.164 phone number and
// returns its canonical digits-only representation without the leading '+'.
// This format is commonly required by SMS and messaging gateways.
func StripPlus(e164 string) (string, error) {
	if IsValidE164(e164) {
		return e164[1:], nil
	}
	if strings.TrimSpace(e164) == "" {
		return "", ErrEmptyPhone
	}
	return "", ErrInvalidPhone
}

// Mask returns a privacy-safe (DPDP/GDPR) masked phone representation suitable
// for logs and UI display.
//
// Empty or whitespace-only inputs return "". Inputs exceeding 128 trimmed
// bytes, containing more than 32 ASCII digits, or containing fewer than
// MinDigits ASCII digits fail closed and return "****" so oversized, short, or
// malformed values never allocate unbounded output or leak raw digits or text.
// Inputs starting with '+' followed by a non-zero digit and having 11..15 ASCII
// digits preserve up to 2 leading country-code digits (capped at 1 digit for
// ITU-T E.164 1-digit calling-code zones +1 and +7 so subscriber/area-code
// digits are never exposed) and the last 4 digits while masking at least half
// of all digits (for example, "+919876543210" -> "+91******3210",
// "+14155550199" -> "+1******0199"). All other bounded inputs with at least
// MinDigits ASCII digits preserve an optional leading '+' and up to the last 4
// digits while guaranteeing at least half of all digits are masked.
func Mask(raw string) string {
	digitBuf, n, hasPlus, empty, tooLong := extractMaskInput(raw)
	if empty {
		return ""
	}
	if tooLong || n < MinDigits {
		return maskedFallback
	}
	digits := digitBuf[:n]
	suffix := min(DefaultVisibleSuffix, n/2)
	prefix := maskPrefixDigits(digits, hasPlus, suffix)
	return formatMasked(hasPlus, digits, prefix, suffix)
}

// MaskPreserveLast returns a privacy-safe masked phone representation that
// preserves an optional leading '+' and up to visibleSuffix trailing ASCII
// digits while masking all preceding digits with '*'.
//
// Empty or whitespace-only inputs return "". Non-empty inputs exceeding 128
// trimmed bytes, containing more than 32 ASCII digits, or containing fewer
// than DefaultVisibleSuffix (4) ASCII digits fail closed and return "****" so
// short PINs, CVVs, or malformed values never leak digits or exact length. For
// inputs with at least DefaultVisibleSuffix digits, visibleSuffix is clamped
// to [0, digitCount/2] so at least half of all digits are always masked and
// the full number is never exposed.
func MaskPreserveLast(raw string, visibleSuffix int) string {
	digitBuf, n, hasPlus, empty, tooLong := extractMaskInput(raw)
	if empty {
		return ""
	}
	if tooLong || n < DefaultVisibleSuffix {
		return maskedFallback
	}
	keep := max(0, min(visibleSuffix, n/2))
	return formatMasked(hasPlus, digitBuf[:n], 0, keep)
}

// SplitCountryCode splits a strictly valid E.164 phone number into its
// digits-only country calling code (1..3 digits per ITU-T E.164) and national
// significant number using longest-prefix matching against caller-supplied
// knownCodes (for example, "1", "44", "91", "971", with or without a leading '+').
//
// Invalid entries in knownCodes (including empty strings, non-digit entries,
// leading zeros, or codes longer than MaxCountryCodeDigits) are ignored.
// Returns ("", "", false) if e164 is not strictly valid E.164 or no valid
// supplied code matches a prefix.
func SplitCountryCode(e164 string, knownCodes ...string) (countryCode, nationalNumber string, ok bool) {
	if !IsValidE164(e164) {
		return "", "", false
	}
	digits := e164[1:]
	bestLen := 0
	for _, rawCode := range knownCodes {
		code, err := parseCountryCode(rawCode)
		if err != nil {
			continue
		}
		if len(code) > bestLen && strings.HasPrefix(digits, code) {
			bestLen = len(code)
		}
	}
	if bestLen == 0 {
		return "", "", false
	}
	return digits[:bestLen], digits[bestLen:], true
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isASCIIDigitsNoLeadingZero(s string) bool {
	if s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

func parseCountryCode(raw string) (string, error) {
	if len(raw) > maxRawLength {
		return "", ErrInvalidCountryCode
	}
	cc := strings.TrimPrefix(strings.TrimSpace(raw), "+")
	if len(cc) < MinCountryCodeDigits || len(cc) > MaxCountryCodeDigits || !isASCIIDigitsNoLeadingZero(cc) {
		return "", ErrInvalidCountryCode
	}
	return cc, nil
}

type parenState struct {
	open   bool
	digits int
}

func (p *parenState) step(b byte) bool {
	switch b {
	case '(':
		if p.open {
			return false
		}
		p.open = true
		p.digits = 0
	case ')':
		if !p.open || p.digits == 0 {
			return false
		}
		p.open = false
	}
	return true
}

func isBoundarySeparator(b byte) bool {
	return b == '-' || b == '.'
}

func parseLeadingPrefix(trimmed string) (start int, hasPlus, hasIntl00, ok bool) {
	if isBoundarySeparator(trimmed[0]) || isBoundarySeparator(trimmed[len(trimmed)-1]) {
		return 0, false, false, false
	}
	if trimmed[0] == '+' {
		if len(trimmed) < 2 || trimmed[1] < '1' || trimmed[1] > '9' {
			return 0, false, false, false
		}
		return 1, true, false, true
	}
	return 0, false, strings.HasPrefix(trimmed, "00"), true
}

func isSeparator(b byte) bool {
	return b == ' ' || b == '-' || b == '.'
}

func extractNormalizedDigits(trimmed string) (digits [maxExtractedDigits]byte, n int, hasPlus, hasIntl00, ok bool) {
	if len(trimmed) > maxRawLength {
		return digits, 0, false, false, false
	}
	start, hasPlus, hasIntl00, prefixOK := parseLeadingPrefix(trimmed)
	if !prefixOK {
		return digits, 0, false, false, false
	}
	var parens parenState
	for i := start; i < len(trimmed); i++ {
		b := trimmed[i]
		switch {
		case isASCIIDigit(b):
			if n >= len(digits) {
				return digits, 0, false, false, false
			}
			digits[n] = b
			n++
			parens.digits++
		case b == '(' || b == ')':
			if !parens.step(b) {
				return digits, 0, false, false, false
			}
		case isSeparator(b):
			continue
		default:
			return digits, 0, false, false, false
		}
	}
	return digits, n, hasPlus, hasIntl00, n > 0 && !parens.open
}

func formatE164(digits []byte, hasPlus, hasIntl00 bool, cc string) (string, error) {
	if hasPlus {
		return finalizeE164(digits)
	}
	if hasIntl00 {
		return finalizeE164(digits[2:])
	}
	if len(digits) >= 2 && digits[0] == '0' && digits[1] == '0' {
		return "", ErrInvalidPhone
	}
	if cc == "" {
		return "", ErrInvalidPhone
	}
	if digits[0] == '0' {
		return prependCountryCode(cc, digits[1:])
	}
	if len(digits) >= minPrefixedDigitsLen && len(digits) <= MaxDigits && hasPrefixString(digits, cc) {
		return finalizeE164(digits)
	}
	return prependCountryCode(cc, digits)
}

func finalizeE164(digits []byte) (string, error) {
	if len(digits) < MinDigits || len(digits) > MaxDigits || digits[0] == '0' {
		return "", ErrInvalidPhone
	}
	var out [MaxDigits + 1]byte
	out[0] = '+'
	copy(out[1:], digits)
	return string(out[:1+len(digits)]), nil
}

func prependCountryCode(cc string, national []byte) (string, error) {
	total := len(cc) + len(national)
	if total < MinDigits || total > MaxDigits {
		return "", ErrInvalidPhone
	}
	var out [MaxDigits + 1]byte
	out[0] = '+'
	copy(out[1:], cc)
	copy(out[1+len(cc):], national)
	return string(out[:1+total]), nil
}

func hasPrefixString(b []byte, prefix string) bool {
	for i := 0; i < len(prefix); i++ {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

func maskPrefixDigits(digits []byte, hasPlus bool, suffix int) int {
	n := len(digits)
	if !hasPlus || n < minPrefixedDigitsLen || n > MaxDigits || digits[0] == '0' {
		return 0
	}
	maxPrefix := maxMaskPrefixDigits
	if digits[0] == '1' || digits[0] == '7' {
		maxPrefix = MinCountryCodeDigits
	}
	return min(maxPrefix, n/2-suffix)
}

func extractMaskInput(raw string) (digits [maxMaskDigits]byte, n int, hasPlus, empty, tooLong bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return digits, 0, false, true, false
	}
	if len(trimmed) > maxRawLength {
		return digits, 0, false, false, true
	}
	if trimmed[0] == '+' {
		hasPlus = true
		trimmed = trimmed[1:]
	}
	for i := 0; i < len(trimmed); i++ {
		if isASCIIDigit(trimmed[i]) {
			if n >= len(digits) {
				return digits, 0, false, false, true
			}
			digits[n] = trimmed[i]
			n++
		}
	}
	return digits, n, hasPlus, false, false
}

func formatMasked(hasPlus bool, digits []byte, visiblePrefix, visibleSuffix int) string {
	var out [maxMaskDigits + 1]byte
	pos := 0
	if hasPlus {
		out[pos] = '+'
		pos++
	}
	if visiblePrefix > 0 {
		pos += copy(out[pos:], digits[:visiblePrefix])
	}
	maskedCount := len(digits) - visiblePrefix - visibleSuffix
	for range maskedCount {
		out[pos] = '*'
		pos++
	}
	if visibleSuffix > 0 {
		pos += copy(out[pos:], digits[len(digits)-visibleSuffix:])
	}
	return string(out[:pos])
}
