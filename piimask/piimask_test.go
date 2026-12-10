// SPDX-License-Identifier: MIT

package piimask_test

import (
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/piimask"
)

func TestMaskPersonName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "whitespace only", input: "   \t\n ", want: ""},
		{name: "single rune", input: "A", want: "*"},
		{name: "two runes", input: "Li", want: "L*"},
		{name: "three runes", input: "Ana", want: "A*a"},
		{name: "standard full name", input: "Aarav Sharma", want: "A***v S****a"},
		{name: "extra whitespace and multi word", input: "  Li   Wei   Chen  ", want: "L* W*i C**n"},
		{name: "unicode runes", input: "José Álvarez", want: "J**é Á*****z"},
		{name: "non-latin runes", input: "आरव शर्मा", want: "आ*व श***ा"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := piimask.MaskPersonName(tc.input); got != tc.want {
				t.Fatalf("MaskPersonName(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestMaskIdentifier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		value    string
		keepTail int
		want     string
	}{
		{name: "empty", value: "", keepTail: 4, want: ""},
		{name: "keep last four digits", value: "9876543210", keepTail: 4, want: "XXXXXX3210"},
		{name: "alphanumeric id", value: "USR-123456", keepTail: 4, want: "XXXXXX3456"},
		{name: "exact length equals keepTail", value: "1234", keepTail: 4, want: "XXXX"},
		{name: "shorter than keepTail", value: "123", keepTail: 4, want: "XXX"},
		{name: "zero keepTail", value: "12345", keepTail: 0, want: "XXXXX"},
		{name: "negative keepTail", value: "12345", keepTail: -3, want: "XXXXX"},
		{name: "unicode runes", value: "αβγδεζ", keepTail: 2, want: "XXXXεζ"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := piimask.MaskIdentifier(tc.value, tc.keepTail); got != tc.want {
				t.Fatalf("MaskIdentifier(%q, %d) = %q, want %q", tc.value, tc.keepTail, got, tc.want)
			}
		})
	}
}

func TestHashClientIP(t *testing.T) {
	t.Parallel()

	if got := piimask.HashClientIP("", "salt"); got != "" {
		t.Fatalf("HashClientIP empty = %q, want empty", got)
	}
	if got := piimask.HashClientIP("   \t ", "salt"); got != "" {
		t.Fatalf("HashClientIP blank = %q, want empty", got)
	}

	d1 := piimask.HashClientIP("192.0.2.10", "tenant-salt")
	d2 := piimask.HashClientIP(" 192.0.2.10 ", "tenant-salt")
	if d1 == "" || len(d1) != 64 {
		t.Fatalf("expected 64-char sha256 hex digest, got %q (len=%d)", d1, len(d1))
	}
	if d1 != d2 {
		t.Fatalf("expected deterministic trimmed digest: %q != %q", d1, d2)
	}
	if strings.Contains(d1, "192.0.2.10") {
		t.Fatalf("digest must not expose raw IP: %q", d1)
	}

	dOtherSalt := piimask.HashClientIP("192.0.2.10", "other-salt")
	if dOtherSalt == d1 {
		t.Fatalf("expected different salt to produce different digest")
	}

	// Delimiter prevents concatenation collision ("1.2.3" + "4" vs "1.2" + "34").
	if piimask.HashClientIP("1.2.3", "4") == piimask.HashClientIP("1.2", "34") {
		t.Fatalf("expected salt/ip delimiter to prevent hash collision")
	}

	ipv6 := piimask.HashClientIP("2001:db8::1", "")
	if len(ipv6) != 64 {
		t.Fatalf("expected valid ipv6 digest, got %q", ipv6)
	}
}

func TestScrubOTPsAndSecrets(t *testing.T) {
	t.Parallel()

	// Build synthetic API keys dynamically to avoid tripping static secret scanners.
	skKey := "sk-" + strings.Repeat("a1b2", 5)
	aizaKey := "AIza" + strings.Repeat("Xy90", 6)
	ghpKey := "ghp_" + strings.Repeat("Z8w7", 6)
	bearerTok := "eyJhbGciOiJIUzI1NiJ9." + strings.Repeat("p", 24)

	tests := []struct {
		name      string
		input     string
		want      string
		wantCount int
	}{
		{
			name:      "empty",
			input:     "",
			want:      "",
			wantCount: 0,
		},
		{
			name:      "google verification code",
			input:     "Your Google verification code is G-482910.",
			want:      "Your Google verification code is [REDACTED_OTP].",
			wantCount: 1,
		},
		{
			name:      "direct otp and mpin and passcode",
			input:     "OTP: 482910, MPIN is 4321, passcode - 99887766, pin is 7744",
			want:      "OTP: [REDACTED_OTP], MPIN is [REDACTED_OTP], passcode - [REDACTED_OTP], pin is [REDACTED_OTP]",
			wantCount: 4,
		},
		{
			name:      "verification code one-time security code and cvv",
			input:     "verification code: 123456; one-time password is 654321; security code 112233; CVV: 842; CVV: 4829",
			want:      "verification code: [REDACTED_OTP]; one-time password is [REDACTED_OTP]; security code [REDACTED_OTP]; CVV: [REDACTED_OTP]; CVV: [REDACTED_OTP]",
			wantCount: 5,
		},
		{
			name:      "reverse phrasing digits before keyword",
			input:     "482910 is your OTP and 839201 is the verification code",
			want:      "[REDACTED_OTP] is your OTP and [REDACTED_OTP] is the verification code",
			wantCount: 2,
		},
		{
			name:      "bank sms preserves currency and iso date while redacting otp",
			input:     "Your OTP for INR 12000 (Rs. 500, ₹1,499, $49.99) on 2026-12-10 is 482910.",
			want:      "Your OTP for INR 12000 (Rs. 500, ₹1,499, $49.99) on 2026-12-10 is [REDACTED_OTP].",
			wantCount: 1,
		},
		{
			name:      "bearer token redacted without double counting",
			input:     "Authorization: Bearer " + bearerTok + " and Bearer " + skKey,
			want:      "Authorization: Bearer [REDACTED_TOKEN] and Bearer [REDACTED_TOKEN]",
			wantCount: 2,
		},
		{
			name:      "api key prefixes redacted",
			input:     "keys: " + skKey + ", " + aizaKey + ", " + ghpKey,
			want:      "keys: [REDACTED_KEY], [REDACTED_KEY], [REDACTED_KEY]",
			wantCount: 3,
		},
		{
			name:      "protected currency and date right after keyword skipped",
			input:     "OTP is 2026-12-10; 12-2026 is your OTP; OTP is ₹1,499; OTP is INR 12000; OTP is 49.99",
			want:      "OTP is 2026-12-10; 12-2026 is your OTP; OTP is ₹1,499; OTP is INR 12000; OTP is 49.99",
			wantCount: 0,
		},
		{
			name:      "protected skipped then valid otp redacted in same pass",
			input:     "OTP is INR 12000; OTP is 482910",
			want:      "OTP is INR 12000; OTP is [REDACTED_OTP]",
			wantCount: 1,
		},
		{
			name:      "preserves normal currency amounts dates and non-secret numbers",
			input:     "Invoice #987654 for ₹1,499, Rs. 500, INR 12000, $49.99 dated 2026-12-10 with Bearer short123",
			want:      "Invoice #987654 for ₹1,499, Rs. 500, INR 12000, $49.99 dated 2026-12-10 with Bearer short123",
			wantCount: 0,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, count := piimask.ScrubOTPsAndSecrets(tc.input)
			if got != tc.want || count != tc.wantCount {
				t.Fatalf("ScrubOTPsAndSecrets(%q) = (%q, %d), want (%q, %d)", tc.input, got, count, tc.want, tc.wantCount)
			}
		})
	}
}
