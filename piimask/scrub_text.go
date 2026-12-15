// SPDX-License-Identifier: MIT

package piimask

import (
	"regexp"
	"strings"
)

const (
	redactedEmail = "[REDACTED_EMAIL]"
	redactedPhone = "[REDACTED_PHONE]"
	redactedID    = "[REDACTED_ID]"
	redactedTaxID = "[REDACTED_TAX_ID]"
)

var (
	reEmail       = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reTaxID       = regexp.MustCompile(`\b[A-Z]{5}\d{4}[A-Z]\b`)
	rePhoneE164   = regexp.MustCompile(`\+[1-9](?:\d{0,2}[ \t\-]?\(\d{2,4}\)(?:[ \t\-]?\d){5,10}|(?:[ \t\-]?\d){7,14})\b`)
	reNumericID12 = regexp.MustCompile(`\b\d{4}[ \-]?\d{4}[ \-]?\d{4}\b`)
	rePhoneLocal  = regexp.MustCompile(`(?:\(\d{3}\)[ \-]?\d{3}[ \-]\d{4}\b|\b(?:\d{10}|\d{5}[ \-]\d{5}|\d{3}[ \-]\d{3}[ \-]\d{4})\b)`)
)

type scrubConfig struct {
	redactEmails     bool
	redactPhones     bool
	redactNumericIDs bool
	redactTaxIDs     bool
	redactSecrets    bool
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

// ScrubText redacts sensitive PII categories from free-form text and returns the
// scrubbed string alongside a deterministic, sorted, deduplicated slice of
// redacted category names ("email", "numeric_id", "otp_or_secret", "phone",
// "tax_id"). By default all five categories are enabled; pass ScrubOption
// values to toggle individual categories.
func ScrubText(text string, opts ...ScrubOption) (scrubbed string, categories []string) {
	if text == "" {
		return "", nil
	}

	cfg := applyScrubOptions(opts)
	out := text

	var hasEmail, hasNumericID, hasSecret, hasPhone, hasTaxID bool

	if cfg.redactSecrets {
		var n int
		out, n = ScrubOTPsAndSecrets(out)
		hasSecret = n > 0
	}
	if cfg.redactEmails {
		var n int
		out, n = replaceWhole(out, reEmail, redactedEmail)
		hasEmail = n > 0
	}
	if cfg.redactTaxIDs {
		var n int
		out, n = replaceWhole(out, reTaxID, redactedTaxID)
		hasTaxID = n > 0
	}
	if cfg.redactPhones {
		var changed bool
		out, changed = replaceIfAllowed(out, rePhoneE164, redactedPhone, allowE164Boundary)
		hasPhone = hasPhone || changed
	}
	if cfg.redactNumericIDs {
		out, hasNumericID = replaceIfAllowed(out, reNumericID12, redactedID, allowNotPlusPrefixed)
	}
	if cfg.redactPhones {
		var changed bool
		out, changed = replaceIfAllowed(out, rePhoneLocal, redactedPhone, allowNotPlusPrefixed)
		hasPhone = hasPhone || changed
	}

	return out, collectRedactedCategories(hasEmail, hasNumericID, hasSecret, hasPhone, hasTaxID)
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

func collectRedactedCategories(hasEmail, hasNumericID, hasSecret, hasPhone, hasTaxID bool) []string {
	var cats []string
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

func replaceIfAllowed(text string, re *regexp.Regexp, repl string, allow func(string, int) bool) (string, bool) {
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text, false
	}

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	changed := false
	for _, loc := range locs {
		if !allow(text, loc[0]) {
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

func allowE164Boundary(text string, start int) bool {
	if start == 0 {
		return true
	}
	prev := text[start-1]
	isAlpha := (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z')
	return !isAlpha && !isASCIIDigit(prev)
}

func allowNotPlusPrefixed(text string, start int) bool {
	return start == 0 || text[start-1] != '+'
}
