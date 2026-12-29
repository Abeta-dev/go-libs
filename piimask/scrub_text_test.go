// SPDX-License-Identifier: MIT

package piimask_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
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
	assertLinearTime(t, "ScrubText(repeated OTP)", func(n int) func() {
		in := strings.Repeat("OTP is 482910 ", n)
		return func() { piimask.ScrubText(in) }
	}, 900)
	scrubbed, cats := piimask.ScrubText(large)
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
	assertLinearTime(t, "ScrubTextWithOptions(PUA poisoned)", func(n int) func() {
		in := "\uE000" + strings.Repeat("\uE001", n) + " email alice@example.com and \uE000"
		return func() { piimask.ScrubTextWithOptions(in, piimask.WithPlaceholder("[masked]")) }
	}, 16384)
	got, cats := piimask.ScrubTextWithOptions(poisoned, piimask.WithPlaceholder("[masked]"))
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

func TestScrubTextWithOptions_WhatsAppShortAndInviteLinks(t *testing.T) {
	t.Parallel()

	// Short links (wa.link/) and group invite links (chat.whatsapp.com/) with optional scheme,
	// mixed/upper case, query params, wrappers, and trailing sentence punctuation.
	input := strings.Join([]string{
		"DM wa.link/abc123,",
		"open https://wa.link/xyz789?text=hi.",
		"try http://www.wa.link/Code_42!",
		"upper WA.LINK/AbC123;",
		"join https://chat.whatsapp.com/InviteCode123",
		"or (chat.whatsapp.com/GroupInvite99?mode=ems_copy_t)",
		"or HTTPS://CHAT.WHATSAPP.COM/MixCase123?!",
		"or [group](https://Chat.WhatsApp.Com/InviteLink456/)",
		"code `https://wa.link/codeSpan9` and {https://chat.whatsapp.com/Brace42#sec}",
		"digits https://wa.link/9876543210 and https://chat.whatsapp.com/123456789012.",
	}, " ")

	got, cats := piimask.ScrubTextWithOptions(input, piimask.WithRedactContactLinks(true))
	want := strings.Join([]string{
		"DM [REDACTED_CONTACT_LINK],",
		"open [REDACTED_CONTACT_LINK].",
		"try [REDACTED_CONTACT_LINK]!",
		"upper [REDACTED_CONTACT_LINK];",
		"join [REDACTED_CONTACT_LINK]",
		"or ([REDACTED_CONTACT_LINK])",
		"or [REDACTED_CONTACT_LINK]?!",
		"or [group]([REDACTED_CONTACT_LINK])",
		"code `[REDACTED_CONTACT_LINK]` and {[REDACTED_CONTACT_LINK]}",
		"digits [REDACTED_CONTACT_LINK] and [REDACTED_CONTACT_LINK].",
	}, " ")
	if got != want {
		t.Fatalf("WhatsApp short/invite links =\n  %q\nwant:\n  %q", got, want)
	}
	if !slices.Equal(cats, []string{string(piimask.CategoryContactLink)}) {
		t.Fatalf("categories = %v, want [contact_link]", cats)
	}

	// Contact link scrubbing remains opt-in by default for backwards compatibility.
	defaultInput := "DM wa.link/abc123 or https://chat.whatsapp.com/InviteCode123"
	gotDefault, catsDefault := piimask.ScrubText(defaultInput)
	if gotDefault != defaultInput || len(catsDefault) != 0 {
		t.Fatalf("default ScrubText(links) = (%q, %v), want unchanged", gotDefault, catsDefault)
	}

	// Innocent prose, empty-path slashes, lookalike hosts, and path-embedded domains are preserved.
	preserved := []string{
		"Mentioning wa.link and chat.whatsapp.com without paths is safe.",
		"Bare trailing slashes wa.link/ and chat.whatsapp.com/ stay intact.",
		"Punctuation-only paths wa.link/. and https://chat.whatsapp.com/! and wa.link/// stay intact.",
		"Fragment-only and bare send links https://wa.link/# https://chat.whatsapp.com/# https://api.whatsapp.com/send? https://api.whatsapp.com/send/ stay intact.",
		"Non-ASCII prefixes caféwa.link/abc123 and 日本語chat.whatsapp.com/Invite123 stay intact.",
		"Lookalikes https://not-wa.link/abc123 https://sub.wa.link/abc123 https://sub.chat.whatsapp.com/Invite123 https://mywa.link.example.com/abc",
		"Embedded https://example.com/wa.link/abc123 https://example.com/chat.whatsapp.com/Invite123",
		"Prefixed https://mywa.link/abc123 https://mychat.whatsapp.com/Invite123 https://www.whatsapp.com/about",
	}
	for _, sample := range preserved {
		gotPreserved, catsPreserved := piimask.ScrubTextWithOptions(sample, piimask.WithRedactContactLinks(true))
		if gotPreserved != sample || len(catsPreserved) != 0 {
			t.Fatalf("ScrubTextWithOptions(%q) = (%q, %v), want preserved", sample, gotPreserved, catsPreserved)
		}
	}

	// Email address on wa.link domain followed by a path must be scrubbed as email, not split as a contact link.
	gotEmailPath, catsEmailPath := piimask.ScrubTextWithOptions(
		"Owner alice@wa.link/profile",
		piimask.WithRedactContactLinks(true),
	)
	if gotEmailPath != "Owner [REDACTED_EMAIL]/profile" || !slices.Equal(catsEmailPath, []string{string(piimask.CategoryEmail)}) {
		t.Fatalf("email@wa.link/path = (%q, %v)", gotEmailPath, catsEmailPath)
	}

	// ReDoS / linear-time stress check on large adversarial WhatsApp link input.
	unit := "https://chat.whatsapp.com/" + strings.Repeat("A", 32) + "! wa.link/" + strings.Repeat("b", 16) + ". "
	adversarial := strings.Repeat(unit, 600)
	assertLinearTime(t, "ScrubTextWithOptions(WhatsApp links)", func(n int) func() {
		in := strings.Repeat(unit, n)
		return func() { piimask.ScrubTextWithOptions(in, piimask.WithRedactContactLinks(true)) }
	}, 150)
	gotAdv, catsAdv := piimask.ScrubTextWithOptions(adversarial, piimask.WithRedactContactLinks(true))
	if !strings.Contains(gotAdv, "[REDACTED_CONTACT_LINK]") || !slices.Equal(catsAdv, []string{string(piimask.CategoryContactLink)}) {
		t.Fatalf("adversarial WhatsApp link unexpected result: cats=%v", catsAdv)
	}
}

func TestScrubTextWithOptions_CategoryPlaceholders(t *testing.T) {
	t.Parallel()

	skKey := "sk-" + strings.Repeat("a1b2", 5)
	bearerTok := "eyJhbGciOiJIUzI1NiJ9." + strings.Repeat("p", 24)

	// 1. Mask contact channels with one UX placeholder while preserving distinct default OTP/token/key/ID/tax placeholders.
	mixed := "Email alice@example.com, call +1-202-555-0199 or 9876543210, chat wa.link/abc123, id 2345 6789 0123, tax ABCDE1234F, OTP is 482910, key " + skKey + ", Bearer " + bearerTok
	gotUX, catsUX := piimask.ScrubTextWithOptions(
		mixed,
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[contact hidden]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryPhone, "[contact hidden]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, "[contact hidden]"),
	)
	wantUX := "Email [contact hidden], call [contact hidden] or [contact hidden], chat [contact hidden], id [REDACTED_ID], tax [REDACTED_TAX_ID], OTP is [REDACTED_OTP], key [REDACTED_KEY], Bearer [REDACTED_TOKEN]"
	if gotUX != wantUX {
		t.Fatalf("UX contact placeholders =\n  %q\nwant:\n  %q", gotUX, wantUX)
	}
	wantAllCats := []string{
		string(piimask.CategoryContactLink),
		string(piimask.CategoryEmail),
		string(piimask.CategoryNumericID),
		string(piimask.CategoryOTPOrSecret),
		string(piimask.CategoryPhone),
		string(piimask.CategoryTaxID),
	}
	if !slices.Equal(catsUX, wantAllCats) {
		t.Fatalf("UX categories = %v, want %v", catsUX, wantAllCats)
	}

	// 2. All 6 categories customized independently with distinct placeholders.
	gotAll, catsAll := piimask.ScrubTextWithOptions(
		mixed,
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, "[LINK]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[EMAIL]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryNumericID, "[ID]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryOTPOrSecret, "[SECRET]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryPhone, "[PHONE]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryTaxID, "[TAX]"),
	)
	wantAll := "Email [EMAIL], call [PHONE] or [PHONE], chat [LINK], id [ID], tax [TAX], OTP is [SECRET], key [SECRET], [SECRET]"
	if gotAll != wantAll || !slices.Equal(catsAll, wantAllCats) {
		t.Fatalf("all distinct placeholders =\n  %q (%v)\nwant:\n  %q (%v)", gotAll, catsAll, wantAll, wantAllCats)
	}

	// 3. Precedence: per-category overrides global WithPlaceholder regardless of option ordering.
	sample := "Email alice@example.com, chat https://chat.whatsapp.com/InviteCode123, OTP is 482910."
	gotPrec1, _ := piimask.ScrubTextWithOptions(
		sample,
		piimask.WithRedactContactLinks(true),
		piimask.WithPlaceholder("[global]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[email-only]"),
	)
	gotPrec2, _ := piimask.ScrubTextWithOptions(
		sample,
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[email-only]"),
		piimask.WithPlaceholder("[global]"),
	)
	wantPrec := "Email [email-only], chat [global], OTP is [global]."
	if gotPrec1 != wantPrec || gotPrec2 != wantPrec {
		t.Fatalf("precedence mismatch: order1=%q order2=%q want=%q", gotPrec1, gotPrec2, wantPrec)
	}

	// 4. Empty placeholder guard clears prior category override (falling back to global or default) and ignores empty category.
	gotClearToGlobal, _ := piimask.ScrubTextWithOptions(
		sample,
		piimask.WithRedactContactLinks(true),
		piimask.WithPlaceholder("[global]"),
		piimask.WithCategoryPlaceholder("", "[ignored]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryPhone, ""),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[temp]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, ""),
	)
	if gotClearToGlobal != "Email [global], chat [global], OTP is [global]." {
		t.Fatalf("clear to global = %q", gotClearToGlobal)
	}

	gotClearToDefault, _ := piimask.ScrubTextWithOptions(
		"Email alice@example.com",
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[temp]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, ""),
	)
	if gotClearToDefault != "Email [REDACTED_EMAIL]" {
		t.Fatalf("clear to default = %q, want default placeholder", gotClearToDefault)
	}

	// 5. Category override only on disabled or unrecognized category leaves remaining categories on defaults with zero sentinel overhead.
	gotDisabled, catsDisabled := piimask.ScrubTextWithOptions(
		"Email alice@example.com, phone 9876543210",
		piimask.WithRedactEmails(false),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[unused]"),
		piimask.WithCategoryPlaceholder(piimask.ScrubCategory("unknown"), "[unused]"),
	)
	if gotDisabled != "Email alice@example.com, phone [REDACTED_PHONE]" || !slices.Equal(catsDisabled, []string{string(piimask.CategoryPhone)}) {
		t.Fatalf("disabled category placeholder = (%q, %v)", gotDisabled, catsDisabled)
	}

	// 6. Cross-category sentinel isolation: PII-like placeholders, regex-like $1 sequences, and sentinel-like placeholders
	//    must NOT trigger later passes, fabricate categories, or corrupt each other even on PUA-poisoned input or trailing \uE000.
	poisonedIn := "\uE000\uE001\uE001\uE001\uE001\uE001\uE001\uE001 DM wa.link/abc123 or email bob@example.com tail \uE000"
	gotIsolated, catsIsolated := piimask.ScrubTextWithOptions(
		poisonedIn,
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, "alice@invalid.local \uE000\uE002"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "$1 +1-202-555-0199"),
	)
	wantIsolated := "\uE000\uE001\uE001\uE001\uE001\uE001\uE001\uE001 DM alice@invalid.local \uE000\uE002 or email $1 +1-202-555-0199 tail \uE000"
	wantIsoCats := []string{string(piimask.CategoryContactLink), string(piimask.CategoryEmail)}
	if gotIsolated != wantIsolated || !slices.Equal(catsIsolated, wantIsoCats) {
		t.Fatalf("sentinel isolation =\n  %q (%v)\nwant:\n  %q (%v)", gotIsolated, catsIsolated, wantIsolated, wantIsoCats)
	}

	// 7. Simultaneous single-pass restoration on clean (non-PUA) input: placeholder 1 embedding default sentinel 2 is never re-scanned.
	gotSimul, catsSimul := piimask.ScrubTextWithOptions(
		"DM wa.link/abc123 or email bob@example.com",
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, "keep \uE000\uE002 intact"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[EMAIL]"),
	)
	wantSimul := "DM keep \uE000\uE002 intact or email [EMAIL]"
	if gotSimul != wantSimul || !slices.Equal(catsSimul, wantIsoCats) {
		t.Fatalf("simultaneous restore = (%q, %v), want (%q, %v)", gotSimul, catsSimul, wantSimul, wantIsoCats)
	}

	// 8. Customized category that did not match skips restore cleanly while non-customized matched category uses default.
	gotSkipRestore, catsSkipRestore := piimask.ScrubTextWithOptions(
		"OTP is 482910",
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[EMAIL]"),
	)
	if gotSkipRestore != "OTP is [REDACTED_OTP]" || !slices.Equal(catsSkipRestore, []string{string(piimask.CategoryOTPOrSecret)}) {
		t.Fatalf("skip restore = (%q, %v)", gotSkipRestore, catsSkipRestore)
	}

	// 9. Reusable ScrubOption slice is concurrency-safe under -race with zero shared mutable map state.
	sharedOpts := []piimask.ScrubOption{
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, "[LINK]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[EMAIL]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryPhone, "[PHONE]"),
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 15 {
				out, cats := piimask.ScrubTextWithOptions("wa.link/abc123 alice@example.com 9876543210", sharedOpts...)
				if out != "[LINK] [EMAIL] [PHONE]" || !slices.Equal(cats, []string{"contact_link", "email", "phone"}) {
					t.Errorf("concurrent scrub = (%q, %v)", out, cats)
				}
			}
		})
	}
	wg.Wait()
}

func ExampleWithCategoryPlaceholder() {
	scrubbed, cats := piimask.ScrubTextWithOptions(
		"Chat wa.link/abc123 or email alice@example.com (OTP is 482910)",
		piimask.WithRedactContactLinks(true),
		piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, "[contact hidden]"),
		piimask.WithCategoryPlaceholder(piimask.CategoryEmail, "[contact hidden]"),
	)
	fmt.Printf("%s %v\n", scrubbed, cats)
	// Output:
	// Chat [contact hidden] or email [contact hidden] (OTP is [REDACTED_OTP]) [contact_link email otp_or_secret]
}
