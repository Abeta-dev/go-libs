// SPDX-License-Identifier: MIT

package phoneutil_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/phoneutil"
)

func TestIsValidE164(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "min_7_digits", in: "+1234567", want: true},
		{name: "us_11_digits", in: "+14155550199", want: true},
		{name: "in_12_digits", in: "+919876543210", want: true},
		{name: "max_15_digits", in: "+123456789012345", want: true},
		{name: "empty", in: "", want: false},
		{name: "too_short_6_digits", in: "+123456", want: false},
		{name: "too_long_16_digits", in: "+1234567890123456", want: false},
		{name: "missing_plus", in: "919876543210", want: false},
		{name: "leading_zero_after_plus", in: "+01234567", want: false},
		{name: "space_inside", in: "+91 9876543210", want: false},
		{name: "hyphen_inside", in: "+91-9876543210", want: false},
		{name: "letter_inside", in: "+91987654321a", want: false},
		{name: "double_plus", in: "++919876543210", want: false},
		{name: "non_ascii_digits", in: "+٩١٩٨٧٦٥٤٣٢١٠", want: false},
		{name: "leading_space", in: " +919876543210", want: false},
		{name: "trailing_newline", in: "+919876543210\n", want: false},
		{name: "non_digit_after_plus", in: "+:1234567", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := phoneutil.IsValidE164(tc.in); got != tc.want {
				t.Fatalf("IsValidE164(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeE164(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		cc      string
		want    string
		wantErr error
	}{
		// Already canonical and formatted international inputs.
		{name: "canonical_fast_path", raw: "+919876543210", cc: "", want: "+919876543210"},
		{name: "canonical_with_whitespace", raw: "  +919876543210 \t ", cc: "91", want: "+919876543210"},
		{name: "formatted_plus_spaces_hyphens", raw: "+91 98765-43210", cc: "", want: "+919876543210"},
		{name: "formatted_plus_parens_dots", raw: "+1 (415) 555.0199", cc: "", want: "+14155550199"},
		{name: "explicit_plus_overrides_default_cc", raw: "+44 20 7946 0958", cc: "91", want: "+442079460958"},
		{name: "min_7_digits_with_plus", raw: "+1 234 567", cc: "", want: "+1234567"},
		{name: "max_15_digits_with_plus", raw: "+123 456 789 012 345", cc: "", want: "+123456789012345"},

		// 00 international dialing prefix.
		{name: "00_prefix_no_default", raw: "0091 98765 43210", cc: "", want: "+919876543210"},
		{name: "00_prefix_formatted", raw: "00-1-(415)-555.0199", cc: "91", want: "+14155550199"},
		{name: "00_prefix_15_digits", raw: "00 123456789012345", cc: "", want: "+123456789012345"},
		{name: "00_prefix_leading_zero_invalid", raw: "0001234567", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "00_prefix_too_short", raw: "00123456", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "00_only", raw: "00", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "00_prefix_16_digits_invalid", raw: "001234567890123456", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "punctuation_separated_zeros_hyphen_rejected", raw: "0-0-9876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "punctuation_separated_zeros_paren_rejected", raw: "0 (098) 76543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "paren_zero_then_zero_rejected", raw: "(0) 09876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},

		// National numbers with default country code.
		{name: "national_with_cc_no_plus", raw: "9876543210", cc: "91", want: "+919876543210"},
		{name: "national_with_cc_plus", raw: "98765-43210", cc: "+91", want: "+919876543210"},
		{name: "national_with_cc_spaces", raw: "98765 43210", cc: " +91 ", want: "+919876543210"},
		{name: "trunk_zero_stripped", raw: "09876543210", cc: "91", want: "+919876543210"},
		{name: "trunk_zero_stripped_plus_cc", raw: "09876543210", cc: "+91", want: "+919876543210"},
		{name: "trunk_zero_formatted_uk", raw: "(020) 7946 0958", cc: "44", want: "+442079460958"},
		{name: "trunk_zero_with_cc_digits_in_subscriber", raw: "09123456789", cc: "91", want: "+919123456789"},
		{name: "subscriber_starting_with_cc_10_digits_prefixed", raw: "9123456789", cc: "91", want: "+919123456789"},
		{name: "already_prefixed_12_digits_not_doubled", raw: "919876543210", cc: "91", want: "+919876543210"},
		{name: "already_prefixed_us_11_digits_not_doubled", raw: "1 (415) 555-0199", cc: "1", want: "+14155550199"},
		{name: "already_prefixed_uae_12_digits_not_doubled", raw: "971 50 123 4567", cc: "971", want: "+971501234567"},
		{name: "national_11_digits_different_prefix_prepended", raw: "88123456789", cc: "91", want: "+9188123456789"},
		{name: "national_us_10_digits", raw: "(415) 555-0199", cc: "1", want: "+14155550199"},

		// Error cases: empty input.
		{name: "empty_string", raw: "", cc: "91", wantErr: phoneutil.ErrEmptyPhone},
		{name: "whitespace_only", raw: " \t\r\n ", cc: "91", wantErr: phoneutil.ErrEmptyPhone},

		// Error cases: invalid country code.
		{name: "invalid_cc_letters", raw: "+919876543210", cc: "abc", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_spaces_only", raw: "9876543210", cc: "   ", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_plus_only", raw: "9876543210", cc: "+", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_leading_zero", raw: "9876543210", cc: "01", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_zero", raw: "9876543210", cc: "0", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_too_long", raw: "9876543210", cc: "1234", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_non_digit_tail", raw: "9876543210", cc: "9a", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_double_plus", raw: "9876543210", cc: "++91", wantErr: phoneutil.ErrInvalidCountryCode},
		{name: "invalid_cc_exceeds_max_raw_length", raw: "9876543210", cc: strings.Repeat(" ", 130) + "91", wantErr: phoneutil.ErrInvalidCountryCode},

		// Error cases: invalid phone inputs.
		{name: "national_without_default_cc", raw: "9876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_only", raw: "+", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "punctuation_only", raw: "--- .", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "empty_parens_only", raw: "--- ( ) .", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "leading_hyphen_rejected", raw: "-9876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "trailing_hyphen_rejected", raw: "9876543210-", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "leading_dot_rejected", raw: ".9876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "trailing_dot_rejected", raw: "9876543210.", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_trailing_hyphen_rejected", raw: "+919876543210-", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_trailing_dot_rejected", raw: "+919876543210.", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_followed_by_hyphen_rejected", raw: "+-919876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_followed_by_space_rejected", raw: "+ 91 98765 43210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_followed_by_paren_rejected", raw: "+(91)9876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "unclosed_paren_rejected", raw: "+1 (415 555-0199", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "unmatched_close_paren_rejected", raw: "+1 415) 555-0199", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "reversed_parens_rejected", raw: "+1 )415( 555-0199", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "nested_empty_parens_after_plus_rejected", raw: "+((()))919876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "nested_parens_rejected", raw: "+1 ((415)) 555-0199", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "empty_parens_inside_number_rejected", raw: "+1 () 415-555-0199", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "double_plus", raw: "++919876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "interior_plus", raw: "91+9876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "plus_leading_zero", raw: "+09876543210", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "letters_rejected", raw: "+91 98765 ABCDE", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "control_char_nul_rejected", raw: "+919876543210\x00", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "control_char_newline_inside_rejected", raw: "+919876\n543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "non_ascii_digits_rejected", raw: "+٩١٩٨٧٦٥٤٣٢١٠", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "non_ascii_nbsp_inside_rejected", raw: "+91\u00A09876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "bidi_override_rejected", raw: "\u202e+919876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_short_with_plus", raw: "+123456", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_long_with_plus", raw: "+1234567890123456", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_short_after_prepend", raw: "1234", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "single_zero_trunk_only", raw: "0", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_long_after_prepend", raw: "98765432101234", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
		{name: "exceeds_max_raw_length", raw: "+" + strings.Repeat(" ", 130) + "919876543210", cc: "", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_many_digits_total", raw: "123456789012345678", cc: "91", wantErr: phoneutil.ErrInvalidPhone},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := phoneutil.NormalizeE164(tc.raw, tc.cc)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("NormalizeE164(%q, %q) err = %v, want %v", tc.raw, tc.cc, err, tc.wantErr)
				}
				if got != "" {
					t.Fatalf("NormalizeE164(%q, %q) got = %q on error, want empty", tc.raw, tc.cc, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeE164(%q, %q) unexpected err = %v", tc.raw, tc.cc, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeE164(%q, %q) = %q, want %q", tc.raw, tc.cc, got, tc.want)
			}
		})
	}
}

func TestStripPlus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      string
		want    string
		wantErr error
	}{
		{name: "valid_in", in: "+919876543210", want: "919876543210"},
		{name: "valid_us", in: "+14155550199", want: "14155550199"},
		{name: "empty", in: "", wantErr: phoneutil.ErrEmptyPhone},
		{name: "whitespace_only", in: "   ", wantErr: phoneutil.ErrEmptyPhone},
		{name: "missing_plus", in: "919876543210", wantErr: phoneutil.ErrInvalidPhone},
		{name: "formatted_not_canonical", in: "+91 9876543210", wantErr: phoneutil.ErrInvalidPhone},
		{name: "leading_zero", in: "+01234567", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_short", in: "+123456", wantErr: phoneutil.ErrInvalidPhone},
		{name: "too_long", in: "+1234567890123456", wantErr: phoneutil.ErrInvalidPhone},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := phoneutil.StripPlus(tc.in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("StripPlus(%q) err = %v, want %v", tc.in, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("StripPlus(%q) unexpected err = %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("StripPlus(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestMask(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace_only", in: "  \t\n ", want: ""},
		{name: "non_numeric", in: "not-a-phone", want: "****"},
		{name: "short_4_digits", in: "1234", want: "****"},
		{name: "short_6_digits_with_plus", in: "+123456", want: "****"},
		{name: "min_7_digits_with_plus", in: "+1234567", want: "+****567"},
		{name: "8_digits_with_plus", in: "+12345678", want: "+****5678"},
		{name: "10_digits_no_plus", in: "9876543210", want: "******3210"},
		{name: "10_digits_with_plus", in: "+6581234567", want: "+******4567"},
		{name: "11_digits_us_with_plus", in: "+14155550199", want: "+1******0199"},
		{name: "12_digits_zone1_no_area_code_leak", in: "+141555501990", want: "+1*******1990"},
		{name: "15_digits_zone1_no_area_code_leak", in: "+141555501991234", want: "+1**********1234"},
		{name: "11_digits_zone7_with_plus", in: "+79161234567", want: "+7******4567"},
		{name: "12_digits_zone7_no_area_code_leak", in: "+770123456789", want: "+7*******6789"},
		{name: "12_digits_in_with_plus", in: "+919876543210", want: "+91******3210"},
		{name: "12_digits_formatted", in: " +91 98765-43210 ", want: "+91******3210"},
		{name: "13_digits_de_with_plus", in: "+4915123456789", want: "+49*******6789"},
		{name: "15_digits_max_with_plus", in: "+919876543210123", want: "+91*********0123"},
		{name: "over_15_digits_no_prefix", in: "+1234567890123456", want: "+************3456"},
		{name: "plus_leading_zero_no_prefix", in: "+012345678901", want: "+********8901"},
		{name: "plus_double_zero_no_prefix", in: "+00919876543210", want: "+**********3210"},
		{name: "oversized_raw_dos_bounded", in: strings.Repeat("9", 10000), want: "****"},
		{name: "over_32_digits_bounded", in: strings.Repeat("9", 33), want: "****"},
		{name: "log_injection_sanitized", in: "+919876543210\r\nINJECTED", want: "+91******3210"},
		{name: "non_ascii_digits_safe", in: "١٢٣٤٥٦٧٨٩٠", want: "****"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := phoneutil.Mask(tc.in); got != tc.want {
				t.Fatalf("Mask(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestMaskPreserveLast(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		in     string
		suffix int
		want   string
	}{
		{name: "empty", in: "", suffix: 4, want: ""},
		{name: "whitespace_only", in: "   ", suffix: 4, want: ""},
		{name: "no_digits", in: "+abc", suffix: 4, want: "****"},
		{name: "zero_suffix", in: "+919876543210", suffix: 0, want: "+************"},
		{name: "negative_suffix", in: "+919876543210", suffix: -3, want: "+************"},
		{name: "keep_2", in: "+919876543210", suffix: 2, want: "+**********10"},
		{name: "keep_4", in: "+919876543210", suffix: 4, want: "+********3210"},
		{name: "keep_6_exact_half", in: "+919876543210", suffix: 6, want: "+******543210"},
		{name: "clamped_to_half", in: "+919876543210", suffix: 12, want: "+******543210"},
		{name: "short_4_digits_clamped", in: "1234", suffix: 4, want: "**34"},
		{name: "short_3_digits_fail_closed", in: "123", suffix: 4, want: "****"},
		{name: "short_2_digits_fail_closed", in: "12", suffix: 4, want: "****"},
		{name: "single_digit_fail_closed", in: "5", suffix: 4, want: "****"},
		{name: "single_digit_with_plus_fail_closed", in: "+5", suffix: 4, want: "****"},
		{name: "no_plus_formatted", in: "98765-43210", suffix: 4, want: "******3210"},
		{name: "oversized_raw_dos_bounded", in: strings.Repeat("9", 10000), suffix: 4, want: "****"},
		{name: "over_32_digits_bounded", in: strings.Repeat("9", 33), suffix: 4, want: "****"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := phoneutil.MaskPreserveLast(tc.in, tc.suffix); got != tc.want {
				t.Fatalf("MaskPreserveLast(%q, %d) = %q, want %q", tc.in, tc.suffix, got, tc.want)
			}
		})
	}
}

func TestSplitCountryCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		e164         string
		codes        []string
		wantCC       string
		wantNational string
		wantOK       bool
	}{
		{
			name:         "longest_prefix_match_ascending",
			e164:         "+971501234567",
			codes:        []string{"1", "44", "9", "97", "971"},
			wantCC:       "971",
			wantNational: "501234567",
			wantOK:       true,
		},
		{
			name:         "longest_prefix_match_descending",
			e164:         "+971501234567",
			codes:        []string{"971", "97", "91", "1"},
			wantCC:       "971",
			wantNational: "501234567",
			wantOK:       true,
		},
		{
			name:         "codes_with_plus_and_whitespace",
			e164:         "+919876543210",
			codes:        []string{" +1 ", "+44", " +91 "},
			wantCC:       "91",
			wantNational: "9876543210",
			wantOK:       true,
		},
		{
			name:         "ignores_invalid_codes_and_matches_valid",
			e164:         "+442079460958",
			codes:        []string{"", "+", "044", "4a", "4420", "442079460958", "44"},
			wantCC:       "44",
			wantNational: "2079460958",
			wantOK:       true,
		},
		{
			name:   "rejects_codes_longer_than_3_digits",
			e164:   "+919876543210",
			codes:  []string{"4420", "91987654321", "911234"},
			wantOK: false,
		},
		{
			name:   "invalid_e164",
			e164:   "919876543210",
			codes:  []string{"91"},
			wantOK: false,
		},
		{
			name:   "no_codes_supplied",
			e164:   "+919876543210",
			codes:  nil,
			wantOK: false,
		},
		{
			name:   "no_matching_code",
			e164:   "+81312345678",
			codes:  []string{"1", "44", "91", "971"},
			wantOK: false,
		},
		{
			name:   "code_equal_to_full_number_rejected",
			e164:   "+1234567",
			codes:  []string{"1234567"},
			wantOK: false,
		},
		{
			name:         "ignores_oversized_raw_code",
			e164:         "+919876543210",
			codes:        []string{strings.Repeat(" ", 130) + "91", "91"},
			wantCC:       "91",
			wantNational: "9876543210",
			wantOK:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cc, nat, ok := phoneutil.SplitCountryCode(tc.e164, tc.codes...)
			if ok != tc.wantOK || cc != tc.wantCC || nat != tc.wantNational {
				t.Fatalf("SplitCountryCode(%q, %v) = (%q, %q, %v), want (%q, %q, %v)",
					tc.e164, tc.codes, cc, nat, ok, tc.wantCC, tc.wantNational, tc.wantOK)
			}
		})
	}
}

func TestHotPathAllocations(t *testing.T) {
	if allocs := testing.AllocsPerRun(100, func() {
		if !phoneutil.IsValidE164("+919876543210") {
			t.Fatal("expected valid E.164")
		}
	}); allocs != 0 {
		t.Fatalf("IsValidE164 allocated %.1f times, want 0", allocs)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		got, err := phoneutil.StripPlus("+919876543210")
		if err != nil || got != "919876543210" {
			t.Fatalf("unexpected StripPlus result: %q, %v", got, err)
		}
	}); allocs != 0 {
		t.Fatalf("StripPlus allocated %.1f times, want 0", allocs)
	}

	codes := []string{"1", "44", "91", "971"}
	if allocs := testing.AllocsPerRun(100, func() {
		cc, nat, ok := phoneutil.SplitCountryCode("+971501234567", codes...)
		if !ok || cc != "971" || nat != "501234567" {
			t.Fatalf("unexpected SplitCountryCode result: %q, %q, %v", cc, nat, ok)
		}
	}); allocs != 0 {
		t.Fatalf("SplitCountryCode allocated %.1f times, want 0", allocs)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		got, err := phoneutil.NormalizeE164("+919876543210", "91")
		if err != nil || got != "+919876543210" {
			t.Fatalf("unexpected NormalizeE164 result: %q, %v", got, err)
		}
	}); allocs != 0 {
		t.Fatalf("NormalizeE164 canonical fast path allocated %.1f times, want 0", allocs)
	}
}

func BenchmarkIsValidE164(b *testing.B) {
	for b.Loop() {
		_ = phoneutil.IsValidE164("+919876543210")
	}
}

func BenchmarkNormalizeE164(b *testing.B) {
	b.Run("canonical", func(b *testing.B) {
		for b.Loop() {
			_, _ = phoneutil.NormalizeE164("+919876543210", "91")
		}
	})
	b.Run("formatted_national", func(b *testing.B) {
		for b.Loop() {
			_, _ = phoneutil.NormalizeE164("098765-43210", "+91")
		}
	})
}

func BenchmarkMask(b *testing.B) {
	for b.Loop() {
		_ = phoneutil.Mask("+919876543210")
	}
}

func BenchmarkSplitCountryCode(b *testing.B) {
	codes := []string{"1", "44", "91", "971"}
	for b.Loop() {
		_, _, _ = phoneutil.SplitCountryCode("+971501234567", codes...)
	}
}

func FuzzNormalizeE164(f *testing.F) {
	f.Add("+91 98765-43210", "91")
	f.Add("09876543210", "+91")
	f.Add("0044 20 7946 0958", "1")
	f.Add("(415) 555.0199", "1")
	f.Add("14155550199", "1")
	f.Add("9123456789", "91")
	f.Add("+01234567", "")
	f.Add("abc", "91")
	f.Add("", "91")

	f.Fuzz(func(t *testing.T, raw, cc string) {
		got, err := phoneutil.NormalizeE164(raw, cc)
		if err != nil {
			if got != "" {
				t.Fatalf("non-empty result %q with error %v", got, err)
			}
			return
		}
		if !phoneutil.IsValidE164(got) {
			t.Fatalf("NormalizeE164(%q, %q) = %q which failed IsValidE164", raw, cc, got)
		}
		again, err := phoneutil.NormalizeE164(got, cc)
		if err != nil || again != got {
			t.Fatalf("NormalizeE164 not idempotent on %q: got (%q, %v)", got, again, err)
		}
		digits, err := phoneutil.StripPlus(got)
		if err != nil || digits != got[1:] {
			t.Fatalf("StripPlus(%q) = (%q, %v)", got, digits, err)
		}
	})
}

func FuzzMask(f *testing.F) {
	f.Add("+919876543210", 4)
	f.Add("+141555501990", 4)
	f.Add("+770123456789", 4)
	f.Add("+14155550199", 2)
	f.Add("123", 4)
	f.Add("1234", 4)
	f.Add("abc\r\n", 10)
	f.Add("", 0)

	f.Fuzz(func(t *testing.T, raw string, visibleSuffix int) {
		maskOut := phoneutil.Mask(raw)
		if (strings.HasPrefix(maskOut, "+1") || strings.HasPrefix(maskOut, "+7")) && (len(maskOut) < 3 || maskOut[2] != '*') {
			t.Fatalf("Mask(%q) = %q leaked subscriber digit after 1-digit zone calling code", raw, maskOut)
		}
		preserveOut := phoneutil.MaskPreserveLast(raw, visibleSuffix)
		for _, masked := range []string{maskOut, preserveOut} {
			if strings.TrimSpace(raw) == "" {
				if masked != "" {
					t.Fatalf("expected empty mask for blank input %q, got %q", raw, masked)
				}
				continue
			}
			if len(masked) > 33 {
				t.Fatalf("masked output %q exceeded bounded max length 33 (len=%d)", masked, len(masked))
			}
			stars, digits := 0, 0
			for i := 0; i < len(masked); i++ {
				b := masked[i]
				switch {
				case b == '*':
					stars++
				case b >= '0' && b <= '9':
					digits++
				case b == '+' && i == 0:
					continue
				default:
					t.Fatalf("unexpected byte %q in masked output %q", b, masked)
				}
			}
			if stars < digits {
				t.Fatalf("masked output %q exposed more digits (%d) than masked (%d)", masked, digits, stars)
			}
			if masked != "****" && stars+digits < phoneutil.DefaultVisibleSuffix {
				t.Fatalf("masked output %q leaked short length (%d digits)", masked, stars+digits)
			}
		}
	})
}

func FuzzSplitCountryCode(f *testing.F) {
	f.Add("+971501234567", "971", "97")
	f.Add("+919876543210", "+91", "1")
	f.Add("+14155550199", "1", "44")
	f.Add("invalid", "91", "")

	f.Fuzz(func(t *testing.T, e164, codeA, codeB string) {
		cc, national, ok := phoneutil.SplitCountryCode(e164, codeA, codeB)
		if !ok {
			if cc != "" || national != "" {
				t.Fatalf("expected empty outputs when ok=false, got (%q, %q)", cc, national)
			}
			return
		}
		if !phoneutil.IsValidE164(e164) {
			t.Fatalf("SplitCountryCode returned ok=true for invalid E.164 %q", e164)
		}
		if len(cc) < phoneutil.MinCountryCodeDigits || len(cc) > phoneutil.MaxCountryCodeDigits {
			t.Fatalf("SplitCountryCode(%q) returned out-of-range cc %q (len=%d)", e164, cc, len(cc))
		}
		if cc == "" || national == "" || "+"+cc+national != e164 {
			t.Fatalf("SplitCountryCode(%q) = (%q, %q) does not reconstruct input", e164, cc, national)
		}
	})
}
