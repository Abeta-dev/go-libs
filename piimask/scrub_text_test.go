// SPDX-License-Identifier: MIT

package piimask_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestScrubText_FalsePositivesUTF8AndLinearTime(t *testing.T) {
	t.Parallel()

	// Preserve standard UUIDs with numeric 12-digit tails, decimal coordinates/amounts,
	// currency-prefixed amounts, multi-byte UTF-8 prefixes, and alnum-prefixed parens.
	preserved := []string{
		"request_id=550e8400-e29b-41d4-a716-446655440000",
		"lat=37.7749123456 lon=-122.419412345678",
		"amount=1234567890.50 total=$1234567890 inr=Rs. 123456789012",
		"café+1234567890",
		"fn1(202) 555-0199",
		// Long multi-byte UTF-8 prefix (>16 bytes) where byte-window cut lands inside a rune.
		"日本語日本語日本語日本語₹1234567890",
	}
	for _, sample := range preserved {
		got, cats := piimask.ScrubText(sample)
		if got != sample || len(cats) != 0 {
			t.Fatalf("ScrubText(%q) = (%q, %v), want preserved with no categories", sample, got, cats)
		}
	}

	// Non-UUID dashed prefixes with 12-digit tails MUST still redact as numeric_id,
	// and parenthesized local phones at string start or after whitespace MUST still redact.
	nonUUID := "aaaaaaaaaaaaaaaaaaaaaaaa-234567890123 and zzzzzzzz-zzzz-zzzz-zzzz-234567890123 and (202) 555-0199"
	got, cats := piimask.ScrubText(nonUUID)
	want := "aaaaaaaaaaaaaaaaaaaaaaaa-[REDACTED_ID] and zzzzzzzz-zzzz-zzzz-zzzz-[REDACTED_ID] and [REDACTED_PHONE]"
	if got != want || !slices.Equal(cats, []string{"numeric_id", "phone"}) {
		t.Fatalf("ScrubText(non-UUID) = (%q, %v), want (%q, [numeric_id phone])", got, cats, want)
	}

	// Adversarial 50 KiB repeated payload must complete rapidly in linear time (no O(N^2) prefix scan).
	large := strings.Repeat("OTP is 482910 ", 3600)
	start := time.Now()
	scrubbed, cats := piimask.ScrubText(large)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ScrubText(50 KiB adversarial) took %v, expected linear-time execution", elapsed)
	}
	if !strings.Contains(scrubbed, "[REDACTED_OTP]") || !slices.Equal(cats, []string{"otp_or_secret"}) {
		t.Fatalf("ScrubText(50 KiB adversarial) unexpected categories: %v", cats)
	}
}

func ExampleScrubText() {
	scrubbed, cats := piimask.ScrubText("Contact alice@example.com or +1-202-555-0199")
	fmt.Printf("%s %v\n", scrubbed, cats)
	// Output:
	// Contact [REDACTED_EMAIL] or [REDACTED_PHONE] [email phone]
}

func TestScrubTextWithOptions_PlaceholderAndContactLinks(t *testing.T) {
	t.Parallel()

	input := "Reach mailto:alice@example.com?subject=hi, call tel:+1-202-555-0199; chat https://wa.me/919876543210 or t.me/alice_handle!"
	got, cats := piimask.ScrubTextWithOptions(
		input,
		piimask.WithRedactContactLinks(true),
	)
	want := "Reach [REDACTED_CONTACT_LINK], call [REDACTED_CONTACT_LINK]; chat [REDACTED_CONTACT_LINK] or [REDACTED_CONTACT_LINK]!"
	if got != want {
		t.Fatalf("contact links =\n  %q\nwant:\n  %q", got, want)
	}
	if !slices.Equal(cats, []string{"contact_link"}) {
		t.Fatalf("categories = %v, want [contact_link]", cats)
	}

	// Custom placeholder overrides all scrubbed categories cleanly.
	customIn := "Email alice@example.com, chat wa.me/919876543210, OTP is 482910."
	gotCustom, catsCustom := piimask.ScrubTextWithOptions(
		customIn,
		piimask.WithRedactContactLinks(true),
		piimask.WithPlaceholder("[hidden]"),
	)
	wantCustom := "Email [hidden], chat [hidden], OTP is [hidden]."
	if gotCustom != wantCustom {
		t.Fatalf("custom placeholder = %q, want %q", gotCustom, wantCustom)
	}
	if !slices.Equal(catsCustom, []string{"contact_link", "email", "otp_or_secret"}) {
		t.Fatalf("custom categories = %v", catsCustom)
	}

	// Clean text with contact link scrubbing enabled stays unchanged.
	clean := "No links or contacts here."
	gotClean, catsClean := piimask.ScrubTextWithOptions(clean, piimask.WithRedactContactLinks(true))
	if gotClean != clean || len(catsClean) != 0 {
		t.Fatalf("clean = (%q, %v)", gotClean, catsClean)
	}

	// Custom placeholder resembling PII must NOT be re-scanned or fabricate extra categories,
	// even if input already contains the internal sentinel prefix.
	piiLikePlaceholder := "redacted@invalid.local"
	sentinelCollisionIn := "\uE000\uE001 Call tel:+91 98765 43210 or tel:%2B919876543210"
	gotPh, catsPh := piimask.ScrubTextWithOptions(
		sentinelCollisionIn,
		piimask.WithRedactContactLinks(true),
		piimask.WithRedactPhones(false),
		piimask.WithPlaceholder(piiLikePlaceholder),
	)
	wantPh := "\uE000\uE001 Call redacted@invalid.local or redacted@invalid.local"
	if gotPh != wantPh || !slices.Equal(catsPh, []string{"contact_link"}) {
		t.Fatalf("sentinel/tel = (%q, %v), want (%q, [contact_link])", gotPh, catsPh, wantPh)
	}

	// Contact link at index 0 is redacted, while hyphenated domains (not-t.me) and degenerate tel:..... are preserved.
	atStart, catsStart := piimask.ScrubTextWithOptions("t.me/alice_handle", piimask.WithRedactContactLinks(true))
	if atStart != "[REDACTED_CONTACT_LINK]" || !slices.Equal(catsStart, []string{"contact_link"}) {
		t.Fatalf("atStart = (%q, %v)", atStart, catsStart)
	}
	nonLinks := "Visit https://not-t.me/foo and tel:..... and mailto:."
	gotNon, catsNon := piimask.ScrubTextWithOptions(nonLinks, piimask.WithRedactContactLinks(true))
	if gotNon != nonLinks || len(catsNon) != 0 {
		t.Fatalf("nonLinks = (%q, %v), want unchanged with no categories", gotNon, catsNon)
	}
}

func TestScrubTextWithOptions_Round2LinearSentinelAndWhatsAppSendQuery(t *testing.T) {
	t.Parallel()

	// 1. Adversarial 64 KiB PUA sentinel-poisoned input must finish in linear O(N) time
	//    without O(N^2) CPU/memory amplification.
	poisoned := "\uE000" + strings.Repeat("\uE001", 65536) + " email alice@example.com and \uE000"
	start := time.Now()
	got, cats := piimask.ScrubTextWithOptions(poisoned, piimask.WithPlaceholder("[masked]"))
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("ScrubTextWithOptions(64 KiB PUA poisoned) took %v, expected linear O(N)", elapsed)
	}
	want := "\uE000" + strings.Repeat("\uE001", 65536) + " email [masked] and \uE000"
	if got != want || !slices.Equal(cats, []string{"email"}) {
		t.Fatalf("poisoned scrub mismatch: len=%d wantLen=%d cats=%v", len(got), len(want), cats)
	}

	// 2. Real-world WhatsApp click-to-chat query links (api.whatsapp.com/send?phone=... and web.whatsapp.com/send?phone=...).
	waInput := "Chat https://api.whatsapp.com/send?phone=919876543210 or https://web.whatsapp.com/send?phone=919876543210&text=hi or api.whatsapp.com/send/?phone=919876543210."
	gotWA, catsWA := piimask.ScrubTextWithOptions(waInput, piimask.WithRedactContactLinks(true))
	wantWA := "Chat [REDACTED_CONTACT_LINK] or [REDACTED_CONTACT_LINK] or [REDACTED_CONTACT_LINK]."
	if gotWA != wantWA || !slices.Equal(catsWA, []string{"contact_link"}) {
		t.Fatalf("WhatsApp links = (%q, %v), want (%q, [contact_link])", gotWA, catsWA, wantWA)
	}
}
