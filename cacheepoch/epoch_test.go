// SPDX-License-Identifier: MIT

package cacheepoch_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/cacheepoch"
)

func TestFormatAndParseHeaderRoundTrip(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		epochs cacheepoch.Epochs
		want   string
	}{
		{name: "zero", epochs: cacheepoch.Epochs{Global: 0, User: 0}, want: "g:0:u:0"},
		{name: "small", epochs: cacheepoch.Epochs{Global: 12, User: 5}, want: "g:12:u:5"},
		{name: "global_only_nonzero", epochs: cacheepoch.Epochs{Global: 42, User: 0}, want: "g:42:u:0"},
		{name: "user_only_nonzero", epochs: cacheepoch.Epochs{Global: 0, User: 99}, want: "g:0:u:99"},
		{
			name:   "max_uint64",
			epochs: cacheepoch.Epochs{Global: math.MaxUint64, User: math.MaxUint64},
			want:   "g:18446744073709551615:u:18446744073709551615",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := cacheepoch.FormatHeader(tc.epochs)
			if got != tc.want {
				t.Fatalf("FormatHeader(%+v) = %q, want %q", tc.epochs, got, tc.want)
			}
			if str := tc.epochs.String(); str != tc.want {
				t.Fatalf("Epochs.String() = %q, want %q", str, tc.want)
			}
			parsed, err := cacheepoch.ParseHeader(got)
			if err != nil {
				t.Fatalf("ParseHeader(%q) unexpected error: %v", got, err)
			}
			if parsed != tc.epochs {
				t.Fatalf("ParseHeader(%q) = %+v, want %+v", got, parsed, tc.epochs)
			}
		})
	}
}

func TestParseHeaderRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	invalid := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "global_only", raw: "g:1"},
		{name: "missing_prefix", raw: "1:u:2"},
		{name: "uppercase_prefix", raw: "G:1:u:2"},
		{name: "uppercase_user_tag", raw: "g:1:U:2"},
		{name: "leading_space", raw: " g:1:u:2"},
		{name: "trailing_space", raw: "g:1:u:2 "},
		{name: "internal_space", raw: "g: 1:u:2"},
		{name: "crlf_injection", raw: "g:1:u:2\r\nX-Injected: 1"},
		{name: "empty_global", raw: "g::u:0"},
		{name: "empty_user", raw: "g:0:u:"},
		{name: "negative_global", raw: "g:-1:u:0"},
		{name: "negative_user", raw: "g:0:u:-1"},
		{name: "plus_sign_global", raw: "g:+1:u:0"},
		{name: "plus_sign_user", raw: "g:0:u:+1"},
		{name: "leading_zero_global", raw: "g:01:u:0"},
		{name: "leading_zero_user", raw: "g:0:u:00"},
		{name: "alpha_global", raw: "g:1a:u:0"},
		{name: "alpha_user", raw: "g:1:u:2b"},
		{name: "underscore_separator", raw: "g:1_000:u:0"},
		{name: "extra_segment", raw: "g:1:u:2:u:3"},
		{name: "global_uint64_overflow", raw: "g:18446744073709551616:u:0"},
		{name: "user_uint64_overflow", raw: "g:0:u:18446744073709551616"},
		{name: "global_too_many_digits", raw: "g:100000000000000000000:u:0"},
		{name: "user_too_many_digits", raw: "g:0:u:100000000000000000000"},
		{name: "exceeds_max_header_len", raw: "g:" + strings.Repeat("9", 50) + ":u:0"},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := cacheepoch.ParseHeader(tc.raw)
			if !errors.Is(err, cacheepoch.ErrInvalidHeader) {
				t.Fatalf("ParseHeader(%q) error = %v, want ErrInvalidHeader", tc.raw, err)
			}
			if got != (cacheepoch.Epochs{}) {
				t.Fatalf("ParseHeader(%q) returned non-zero %+v on error", tc.raw, got)
			}
		})
	}
}

func FuzzParseHeader(f *testing.F) {
	f.Add("g:0:u:0")
	f.Add("g:12:u:5")
	f.Add("g:18446744073709551615:u:18446744073709551615")
	f.Add("g:18446744073709551616:u:0")
	f.Add("g:-1:u:0")
	f.Add("g:01:u:0")
	f.Add("")
	f.Add("g:1:u:2:u:3")

	f.Fuzz(func(t *testing.T, raw string) {
		ep, err := cacheepoch.ParseHeader(raw)
		if err != nil {
			if !errors.Is(err, cacheepoch.ErrInvalidHeader) {
				t.Fatalf("ParseHeader(%q) returned unexpected error %v", raw, err)
			}
			return
		}
		if formatted := cacheepoch.FormatHeader(ep); formatted != raw {
			t.Fatalf("non-canonical roundtrip: ParseHeader(%q) -> %+v -> %q", raw, ep, formatted)
		}
	})
}

func BenchmarkFormatHeader(b *testing.B) {
	ep := cacheepoch.Epochs{Global: 123456, User: 7890}
	b.ReportAllocs()
	for b.Loop() {
		_ = cacheepoch.FormatHeader(ep)
	}
}

func BenchmarkParseHeader(b *testing.B) {
	const raw = "g:123456:u:7890"
	b.ReportAllocs()
	for b.Loop() {
		_, _ = cacheepoch.ParseHeader(raw)
	}
}
