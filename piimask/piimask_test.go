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
