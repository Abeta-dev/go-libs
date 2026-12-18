// SPDX-License-Identifier: MIT

package piimask

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	redactedContactLink = "[REDACTED_CONTACT_LINK]"
	redactedEmail       = "[REDACTED_EMAIL]"
	redactedPhone       = "[REDACTED_PHONE]"
	redactedID          = "[REDACTED_ID]"
	redactedTaxID       = "[REDACTED_TAX_ID]"

	sentinelPrefix   = "\uE000"
	defaultSentinel  = "\uE000\uE001"
	sentinelTagRunes = 7
)

var (
	reContactLink = regexp.MustCompile(`(?i)\b(?:mailto:[^\s<>()\[\]"']+|tel:(?:%2[bB]|\+)?(?:[\d().\-]|%20|[ \t]+[\d(]){4,}|(?:https?://)?(?:www\.)?(?:(?:wa\.me|t\.me|telegram\.me)/[^\s<>()\[\]"']*|(?:api|web)\.whatsapp\.com/send[/?][^\s<>()\[\]"']*))`)
	reEmail       = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reTaxID       = regexp.MustCompile(`\b[A-Z]{5}\d{4}[A-Z]\b`)
	rePhoneE164   = regexp.MustCompile(`\+[1-9](?:\d{0,2}[ \t\-]?\(\d{2,4}\)(?:[ \t\-]?\d){5,10}|(?:[ \t\-]?\d){7,14})\b`)
	reNumericID12 = regexp.MustCompile(`\b\d{4}[ \-]?\d{4}[ \-]?\d{4}\b`)
	rePhoneLocal  = regexp.MustCompile(`(?:\(\d{3}\)[ \-]?\d{3}[ \-]\d{4}\b|\b(?:\d{10}|\d{5}[ \-]\d{5}|\d{3}[ \-]\d{3}[ \-]\d{4})\b)`)
)

type scrubConfig struct {
	redactEmails       bool
	redactPhones       bool
	redactNumericIDs   bool
	redactTaxIDs       bool
	redactSecrets      bool
	redactContactLinks bool
	placeholder        string
}

// ScrubOption configures which PII categories ScrubText redacts.
type ScrubOption func(*scrubConfig)

// WithRedactEmails enables or disables email address redaction ([REDACTED_EMAIL]).
func WithRedactEmails(enabled bool) ScrubOption {
	return func(c *scrubConfig) {
		c.redactEmails = enabled
	}
}

// WithRedactPhones enables or disables international E.164 and 10-digit phone
// number redaction ([REDACTED_PHONE]).
func WithRedactPhones(enabled bool) ScrubOption {
	return func(c *scrubConfig) {
		c.redactPhones = enabled
	}
}

// WithRedactNumericIDs enables or disables 12-digit grouped/contiguous national
// numeric ID redaction ([REDACTED_ID]).
func WithRedactNumericIDs(enabled bool) ScrubOption {
	return func(c *scrubConfig) {
		c.redactNumericIDs = enabled
	}
}

// WithRedactTaxIDs enables or disables standard 10-character alphanumeric tax ID
// redaction ([REDACTED_TAX_ID]).
func WithRedactTaxIDs(enabled bool) ScrubOption {
	return func(c *scrubConfig) {
		c.redactTaxIDs = enabled
	}
}

// WithRedactSecrets enables or disables OTP, Bearer token, and API key scrubbing
// via ScrubOTPsAndSecrets.
func WithRedactSecrets(enabled bool) ScrubOption {
	return func(c *scrubConfig) {
		c.redactSecrets = enabled
	}
}

// WithRedactContactLinks enables or disables redaction of direct contact links
// (mailto:, tel:, wa.me/, api.whatsapp.com/send, t.me/, telegram.me/).
// Disabled by default for backwards compatibility with existing ScrubText callers.
func WithRedactContactLinks(enabled bool) ScrubOption {
	return func(c *scrubConfig) {
		c.redactContactLinks = enabled
	}
}

// WithPlaceholder overrides the default category placeholders ([REDACTED_EMAIL],
// [REDACTED_PHONE], etc.) with a custom replacement string across all scrubbed
// categories. An empty string restores the default per-category placeholders.
func WithPlaceholder(placeholder string) ScrubOption {
	return func(c *scrubConfig) {
		c.placeholder = placeholder
	}
}

// ScrubTextWithOptions redacts sensitive PII categories from free-form text
// using opts. It is equivalent to ScrubText(text, opts...).
func ScrubTextWithOptions(text string, opts ...ScrubOption) (scrubbed string, categories []string) {
	return ScrubText(text, opts...)
}

// ScrubText redacts sensitive PII categories from free-form text and returns the
// scrubbed string alongside a deterministic, sorted, deduplicated slice of
// redacted category names ("contact_link", "email", "numeric_id", "otp_or_secret",
// "phone", "tax_id"). By default email, phone, numeric_id, tax_id, and secret
// categories are enabled; pass ScrubOption values to toggle categories (including
// WithRedactContactLinks) or override replacement text (WithPlaceholder).
func ScrubText(text string, opts ...ScrubOption) (scrubbed string, categories []string) {
	if text == "" {
		return "", nil
	}

	cfg := applyScrubOptions(opts)
	out := text
	sentinel := ""
	if cfg.placeholder != "" {
		sentinel = makeScrubSentinel(text)
	}

	var hasContactLink, hasEmail, hasNumericID, hasSecret, hasPhone, hasTaxID bool

	if cfg.redactContactLinks {
		out, hasContactLink = replaceContactLinks(out, resolvePlaceholder(sentinel, redactedContactLink))
	}
	if cfg.redactSecrets {
		var n int
		out, n = scrubOTPsAndSecretsWithPlaceholders(
			out,
			resolvePlaceholder(sentinel, redactedOTP),
			resolvePlaceholder(sentinel, redactedToken),
			resolvePlaceholder(sentinel, redactedKey),
		)
		hasSecret = n > 0
	}
	if cfg.redactEmails {
		var n int
		out, n = replaceWhole(out, reEmail, resolvePlaceholder(sentinel, redactedEmail))
		hasEmail = n > 0
	}
	if cfg.redactTaxIDs {
		var n int
		out, n = replaceWhole(out, reTaxID, resolvePlaceholder(sentinel, redactedTaxID))
		hasTaxID = n > 0
	}
	if cfg.redactPhones {
		var changed bool
		out, changed = replaceIfAllowed(out, rePhoneE164, resolvePlaceholder(sentinel, redactedPhone), allowE164Boundary)
		hasPhone = hasPhone || changed
	}
	if cfg.redactNumericIDs {
		out, hasNumericID = replaceIfAllowed(out, reNumericID12, resolvePlaceholder(sentinel, redactedID), allowNumericIDBoundary)
	}
	if cfg.redactPhones {
		var changed bool
		out, changed = replaceIfAllowed(out, rePhoneLocal, resolvePlaceholder(sentinel, redactedPhone), allowLocalPhoneBoundary)
		hasPhone = hasPhone || changed
	}

	cats := collectRedactedCategories(hasContactLink, hasEmail, hasNumericID, hasSecret, hasPhone, hasTaxID)
	if sentinel != "" && len(cats) > 0 {
		out = strings.ReplaceAll(out, sentinel, cfg.placeholder)
	}
	return out, cats
}

func makeScrubSentinel(text string) string {
	if !strings.Contains(text, sentinelPrefix) {
		return defaultSentinel
	}
	used := make(map[uint64]struct{})
	for pos := 0; pos < len(text); {
		idx := strings.Index(text[pos:], sentinelPrefix)
		if idx < 0 {
			break
		}
		pos += idx + len(sentinelPrefix)
		if tag, ok := decodePUATag(text[pos:]); ok {
			used[tag] = struct{}{}
		}
	}
	for k := uint64(0); ; k++ {
		if _, exists := used[k]; !exists {
			return encodePUASentinel(k)
		}
	}
}

func encodePUASentinel(k uint64) string {
	var buf [3 + sentinelTagRunes*3]byte
	buf[0], buf[1], buf[2] = 0xEE, 0x80, 0x80
	for i := sentinelTagRunes - 1; i >= 0; i-- {
		off := 3 + i*3
		buf[off] = 0xEE
		buf[off+1] = 0x80
		buf[off+2] = byte(0x81 + (k & 0x1F))
		k >>= 5
	}
	return string(buf[:])
}

func decodePUATag(s string) (uint64, bool) {
	if len(s) < sentinelTagRunes*3 {
		return 0, false
	}
	var k uint64
	for i := range sentinelTagRunes {
		off := i * 3
		if s[off] != 0xEE || s[off+1] != 0x80 || s[off+2] < 0x81 || s[off+2] > 0xA0 {
			return 0, false
		}
		k = (k << 5) | uint64(s[off+2]-0x81)
	}
	return k, true
}

func resolvePlaceholder(custom, fallback string) string {
	if custom != "" {
		return custom
	}
	return fallback
}

func replaceContactLinks(text, repl string) (string, bool) {
	locs := reContactLink.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text, false
	}

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	changed := false
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if !allowContactLinkBoundary(text, start) {
			continue
		}
		for end > start && isTrailingLinkPunct(text[end-1]) {
			end--
		}
		if !isValidContactLinkMatch(text[start:end]) {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(repl)
		last = end
		changed = true
	}
	if !changed {
		return text, false
	}
	b.WriteString(text[last:])
	return b.String(), true
}

func allowContactLinkBoundary(text string, start int) bool {
	if start == 0 {
		return true
	}
	prev := text[start-1]
	return prev != '-' && prev != '.' && prev != '/'
}

func isValidContactLinkMatch(match string) bool {
	lower := strings.ToLower(match)
	if strings.HasPrefix(lower, "tel:") {
		digits := 0
		for i := len("tel:"); i < len(lower); i++ {
			if isASCIIDigit(lower[i]) {
				digits++
			}
		}
		return digits >= 5
	}
	if strings.HasPrefix(lower, "mailto:") {
		return len(lower) > len("mailto:")
	}
	return strings.Contains(lower, "/")
}

func isTrailingLinkPunct(c byte) bool {
	return c == '.' || c == ',' || c == ';' || c == '!' || c == '?' || c == ':'
}

func applyScrubOptions(opts []ScrubOption) scrubConfig {
	cfg := scrubConfig{
		redactEmails:     true,
		redactPhones:     true,
		redactNumericIDs: true,
		redactTaxIDs:     true,
		redactSecrets:    true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func collectRedactedCategories(hasContactLink, hasEmail, hasNumericID, hasSecret, hasPhone, hasTaxID bool) []string {
	var cats []string
	if hasContactLink {
		cats = append(cats, "contact_link")
	}
	if hasEmail {
		cats = append(cats, "email")
	}
	if hasNumericID {
		cats = append(cats, "numeric_id")
	}
	if hasSecret {
		cats = append(cats, "otp_or_secret")
	}
	if hasPhone {
		cats = append(cats, "phone")
	}
	if hasTaxID {
		cats = append(cats, "tax_id")
	}
	return cats
}

func replaceIfAllowed(text string, re *regexp.Regexp, repl string, allow func(string, int, int) bool) (string, bool) {
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text, false
	}

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	changed := false
	for _, loc := range locs {
		if !allow(text, loc[0], loc[1]) {
			continue
		}
		b.WriteString(text[last:loc[0]])
		b.WriteString(repl)
		last = loc[1]
		changed = true
	}
	if !changed {
		return text, false
	}
	b.WriteString(text[last:])
	return b.String(), true
}

func allowE164Boundary(text string, start, _ int) bool {
	return allowNonAlnumBefore(text, start)
}

func allowNumericIDBoundary(text string, start, end int) bool {
	if start > 0 && text[start-1] == '+' {
		return false
	}
	return !isDecimalAdjacent(text, start, end) &&
		!hasCurrencyPrefix(text, start) &&
		!isUUIDTail(text, start, end)
}

func allowLocalPhoneBoundary(text string, start, end int) bool {
	if start > 0 && text[start-1] == '+' {
		return false
	}
	if text[start] == '(' && !allowNonAlnumBefore(text, start) {
		return false
	}
	return !isDecimalAdjacent(text, start, end) && !hasCurrencyPrefix(text, start)
}

func allowNonAlnumBefore(text string, start int) bool {
	if start == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:start])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func isDecimalAdjacent(text string, start, end int) bool {
	if start >= 2 && text[start-1] == '.' && isASCIIDigit(text[start-2]) {
		return true
	}
	return end+1 < len(text) && text[end] == '.' && isASCIIDigit(text[end+1])
}

func isUUIDTail(text string, start, end int) bool {
	if end-start != 12 || start < 24 || text[start-1] != '-' {
		return false
	}
	u := text[start-24 : end]
	if u[8] != '-' || u[13] != '-' || u[18] != '-' || u[23] != '-' {
		return false
	}
	for i := 0; i < 24; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !isASCIIHex(u[i]) {
			return false
		}
	}
	return true
}

func isASCIIHex(b byte) bool {
	return isASCIIDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
