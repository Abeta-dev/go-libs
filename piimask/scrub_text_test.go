// SPDX-License-Identifier: MIT

package piimask_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/abeta-dev/go-libs/piimask"
)

func TestScrubText_AllCategories(t *testing.T) {
	t.Parallel()

	if scrubbed, cats := piimask.ScrubText(""); scrubbed != "" || cats != nil {
		t.Fatalf("ScrubText(empty) = (%q, %v), want (\"\", nil)", scrubbed, cats)
	}

	clean := "Order #12345 on 2026-12-15 for Rs. 500 completed cleanly."
	if scrubbed, cats := piimask.ScrubText(clean, nil); scrubbed != clean || len(cats) != 0 {
		t.Fatalf("ScrubText(clean) = (%q, %v), want unchanged and no categories", scrubbed, cats)
	}

	input := "Email alice.smith+ops@example.com, intl +1-202-555-0199, local 9876543210, id 2345 6789 0123, tax ABCDE1234F, OTP is 482910."
	got, cats := piimask.ScrubText(input)
	want := "Email [REDACTED_EMAIL], intl [REDACTED_PHONE], local [REDACTED_PHONE], id [REDACTED_ID], tax [REDACTED_TAX_ID], OTP is [REDACTED_OTP]."
	if got != want {
		t.Fatalf("ScrubText =\n  %q\nwant:\n  %q", got, want)
	}
	wantCats := []string{"email", "numeric_id", "otp_or_secret", "phone", "tax_id"}
	if !slices.Equal(cats, wantCats) {
		t.Fatalf("categories = %v, want %v", cats, wantCats)
	}
}

func TestScrubText_OptionsAndBoundaries(t *testing.T) {
	t.Parallel()

	// Phone variants: parenthesized, international with area code, dashed, 5-5 spaced, E.164 at start of string.
	phones := "+91 98765 43210 / +1 (202) 555-0199 / (202) 555-0199 / 98765 43210 / 202-555-0199 / prefix+1234567890"
	got, cats := piimask.ScrubText(phones)
	want := "[REDACTED_PHONE] / [REDACTED_PHONE] / [REDACTED_PHONE] / [REDACTED_PHONE] / [REDACTED_PHONE] / prefix+1234567890"
	if got != want {
		t.Fatalf("ScrubText(phones) = %q, want %q", got, want)
	}
	if !slices.Equal(cats, []string{"phone"}) {
		t.Fatalf("categories = %v, want [phone]", cats)
	}

	// Numeric ID variants: contiguous, dashed, and non-matching E.164 when phones disabled.
	idSample := "234567890123 and 2345-6789-0123 and +919876543210"
	got, cats = piimask.ScrubText(idSample, piimask.WithRedactPhones(false))
	want = "[REDACTED_ID] and [REDACTED_ID] and +919876543210"
	if got != want || !slices.Equal(cats, []string{"numeric_id"}) {
		t.Fatalf("ScrubText(ids, no phones) = (%q, %v), want (%q, [numeric_id])", got, cats, want)
	}

	// Single skipped match with no other matches returns unchanged and no category.
	onlySkippedE164 := "token+1234567890"
	got, cats = piimask.ScrubText(onlySkippedE164)
	if got != onlySkippedE164 || len(cats) != 0 {
		t.Fatalf("ScrubText(alnum+digits) = (%q, %v), want unchanged", got, cats)
	}

	// Toggle all options off -> nothing redacted.
	full := "a@b.co +1-202-555-0199 9876543210 1234 5678 9012 ABCDE1234F OTP is 123456"
	got, cats = piimask.ScrubText(
		full,
		piimask.WithRedactEmails(false),
		piimask.WithRedactPhones(false),
		piimask.WithRedactNumericIDs(false),
		piimask.WithRedactTaxIDs(false),
		piimask.WithRedactSecrets(false),
	)
	if got != full || len(cats) != 0 {
		t.Fatalf("ScrubText(all disabled) = (%q, %v), want unchanged and empty categories", got, cats)
	}
}

func ExampleScrubText() {
	scrubbed, cats := piimask.ScrubText("Contact alice@example.com or +1-202-555-0199")
	fmt.Printf("%s %v\n", scrubbed, cats)
	// Output:
	// Contact [REDACTED_EMAIL] or [REDACTED_PHONE] [email phone]
}
