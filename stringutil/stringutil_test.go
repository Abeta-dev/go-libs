// SPDX-License-Identifier: MIT

package stringutil_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/stringutil"
	"github.com/stretchr/testify/assert"
)

type errorReader struct{}

func (errorReader) Read(p []byte) (int, error) {
	return 0, errors.New("rand error")
}

func TestOrDefault(t *testing.T) {
	if got := stringutil.OrDefault("", "default"); got != "default" {
		t.Errorf("OrDefault() = %v, want %v", got, "default")
	}
	if got := stringutil.OrDefault("value", "default"); got != "value" {
		t.Errorf("OrDefault() = %v, want %v", got, "value")
	}
}

func TestTruncate(t *testing.T) {
	if got := stringutil.Truncate("hello world", 5); got != "hello" {
		t.Errorf("Truncate() = %v, want %v", got, "hello")
	}
	if got := stringutil.Truncate("hi", 5); got != "hi" {
		t.Errorf("Truncate() = %v, want %v", got, "hi")
	}
	if got := stringutil.Truncate("日本語のテスト", 3); got != "日本語" {
		t.Errorf("Truncate() = %v, want %v", got, "日本語")
	}
}

func TestMaskEmail(t *testing.T) {
	tests := []struct {
		name  string
		email string
		want  string
	}{
		{name: "standard_long_local", email: "john.doe@example.com", want: "jo******@example.com"},
		{name: "three_char_local", email: "abc@example.com", want: "ab*@example.com"},
		{name: "two_char_local", email: "ab@example.com", want: "a*@example.com"},
		{name: "one_char_local", email: "a@example.com", want: "*@example.com"},
		{name: "short_domain_one_char_local", email: "a@b.com", want: "*@b.com"},
		{name: "short_domain_two_char_local", email: "ab@b.com", want: "a*@b.com"},
		{name: "utf8_one_rune_local", email: "李@example.com", want: "*@example.com"},
		{name: "utf8_two_rune_local", email: "李雷@example.com", want: "李*@example.com"},
		{name: "utf8_three_rune_local", email: "日本語@example.com", want: "日本*@example.com"},
		{name: "utf8_accented_local", email: "josé.silva@empresa.com.br", want: "jo********@empresa.com.br"},
		{name: "surrounding_whitespace", email: "  a@example.com  ", want: "*@example.com"},
		{name: "whitespace_before_at", email: "a @example.com", want: "*@example.com"},
		{name: "whitespace_after_at", email: "ab@ example.com", want: "a*@example.com"},
		{name: "plus_tag_local", email: "user+tag@example.com", want: "us******@example.com"},
		{name: "short_plus_tag_local", email: "a+tag@example.com", want: "a+***@example.com"},
		{name: "multiple_at_uses_last", email: "a@b@example.com", want: "a@*@example.com"},
		{name: "domain_trailing_pii_space", email: "a@example.com (John Doe)", want: "**@**"},
		{name: "domain_crlf_injection", email: "a@example.com\r\nadmin=true", want: "**@**"},
		{name: "local_newline_injection", email: "a\nb@example.com", want: "**@**"},
		{name: "local_control_bytes", email: "\x00\x01\x02@test.com", want: "**@**"},
		{name: "local_internal_space", email: "alice smith@example.com", want: "**@**"},
		{name: "missing_at", email: "invalidemail", want: "**@**"},
		{name: "missing_local", email: "@example.com", want: "**@**"},
		{name: "missing_domain", email: "user@", want: "**@**"},
		{name: "only_at", email: "@", want: "**@**"},
		{name: "repeated_at_missing_domain", email: "@@@", want: "**@**"},
		{name: "empty", email: "", want: ""},
		{name: "whitespace_only", email: "   \t\n  ", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stringutil.MaskEmail(tt.email)
			assert.Equal(t, tt.want, got, "MaskEmail(%q)", tt.email)
		})
	}
}

func TestMaskPhone(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "whitespace_only", input: "   \t\r\n  ", want: ""},
		{name: "plus_only", input: "+", want: "****"},
		{name: "one_digit", input: "1", want: "****"},
		{name: "three_digits", input: "123", want: "****"},
		{name: "four_digits", input: "1234", want: "****"},
		{name: "four_digits_whitespace", input: "  1234  ", want: "****"},
		{name: "plus_three_digits", input: "+123", want: "****"},
		{name: "plus_four_digits", input: "+1234", want: "****"},
		{name: "plus_space_four_digits", input: "+ 1234", want: "****"},
		{name: "hyphen_prefix_four_digits", input: "-1234", want: "****"},
		{name: "plus_hyphen_four_digits", input: "+-1234", want: "****"},
		{name: "double_plus_four_digits", input: "++1234", want: "****"},
		{name: "hyphenated_four_digits", input: "12-34", want: "****"},
		{name: "parens_four_digits", input: "(1234)", want: "****"},
		{name: "label_prefix_four_digits", input: "tel: 1234", want: "****"},
		{name: "non_numeric_text", input: "phone-number-with-letters", want: "****"},
		{name: "five_digits", input: "12345", want: "*2345"},
		{name: "plus_five_digits", input: "+12345", want: "+*2345"},
		{name: "plus_space_five_digits", input: "+ 12345", want: "+*2345"},
		{name: "seven_digits", input: "1234567", want: "***4567"},
		{name: "ten_digits", input: "9876543210", want: "******3210"},
		{name: "e164_in", input: "+919876543210", want: "+********3210"},
		{name: "formatted_e164_in", input: "+91-98765-43210", want: "+********3210"},
		{name: "formatted_e164_us", input: "+1 (555) 019-2834", want: "+*******2834"},
		{name: "crlf_injected_phone", input: "12345\r\n67", want: "***4567"},
		{name: "e164_us", input: "+14155552671", want: "+*******2671"},
		{name: "e164_uk", input: "+447911123456", want: "+********3456"},
		{name: "e164_trimmed", input: "  +919876543210  ", want: "+********3210"},
		{name: "utf8_four_runes", input: "１２３４", want: "****"},
		{name: "utf8_plus_four_runes", input: "+１２３４", want: "****"},
		{name: "utf8_five_runes", input: "１２３４５", want: "*２３４５"},
		{name: "utf8_plus_five_runes", input: "+１２３４５", want: "+*２３４５"},
		{name: "utf8_emoji_short", input: "📞123", want: "****"},
		{name: "utf8_emoji_four_digits", input: "📞1234", want: "****"},
		{name: "utf8_emoji_long", input: "📞12345", want: "*2345"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stringutil.MaskPhone(tt.input)
			assert.Equal(t, tt.want, got, "MaskPhone(%q)", tt.input)
		})
	}
}

func TestTrimAndLower(t *testing.T) {
	if got := stringutil.TrimAndLower("  Hello World  "); got != "hello world" {
		t.Errorf("TrimAndLower() = %v, want %v", got, "hello world")
	}
}

func TestIsBlank(t *testing.T) {
	if !stringutil.IsBlank("   ") {
		t.Errorf("IsBlank() returned false for blank string")
	}
	if stringutil.IsBlank(" a ") {
		t.Errorf("IsBlank() returned true for non-blank string")
	}
}

func TestContainsAny(t *testing.T) {
	if !stringutil.ContainsAny("hello world", "world", "planet") {
		t.Errorf("ContainsAny() returned false")
	}
	if stringutil.ContainsAny("hello world", "planet", "galaxy") {
		t.Errorf("ContainsAny() returned true")
	}
}

func TestRandomSecureString(t *testing.T) {
	got, err := stringutil.RandomSecureString(12)
	if err != nil {
		t.Errorf("RandomSecureString() error = %v", err)
	}
	if len(got) != 12 {
		t.Errorf("RandomSecureString() length = %v, want %v", len(got), 12)
	}
}

func TestRandomSecureString_Error(t *testing.T) {
	stringutil.SetRandReader(errorReader{})
	defer stringutil.ResetRandReader()

	str, err := stringutil.RandomSecureString(10)
	assert.Error(t, err)
	assert.Equal(t, "", str)
	assert.Contains(t, err.Error(), "rand error")
}

func TestRandomAlphanumeric(t *testing.T) {
	got, err := stringutil.RandomAlphanumeric(32)
	assert.NoError(t, err)
	assert.Len(t, got, 32)

	// Verify all characters are in [a-zA-Z0-9]
	matched, err := regexp.MatchString(`^[a-zA-Z0-9]{32}$`, got)
	assert.NoError(t, err)
	assert.True(t, matched, "expected alphanumeric string, got: %s", got)

	// Verify it contains no symbols (!@#$)
	assert.False(t, strings.ContainsAny(got, "!@#$"))
}

func TestRandomAlphanumeric_Error(t *testing.T) {
	stringutil.SetRandReader(errorReader{})
	defer stringutil.ResetRandReader()

	str, err := stringutil.RandomAlphanumeric(10)
	assert.Error(t, err)
	assert.Equal(t, "", str)
	assert.Contains(t, err.Error(), "rand error")
}

func TestRandomStringFromCharset_EmptyCharset(t *testing.T) {
	str, err := stringutil.RandomStringFromCharset(10, "")
	assert.Error(t, err)
	assert.Equal(t, "", str)
	assert.Contains(t, err.Error(), "charset cannot be empty")
}

func TestPrefixedID(t *testing.T) {
	id, err := stringutil.PrefixedID("usr-01_a", 16)
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(id, "usr-01_a_"))
	matched, err := regexp.MatchString(`^usr-01_a_[a-zA-Z0-9]{16}$`, id)
	assert.NoError(t, err)
	assert.True(t, matched, "unexpected prefixed ID: %s", id)

	for _, badPrefix := range []string{"", "bad prefix", "bad/prefix", "bad.prefix", "prefix$"} {
		_, err := stringutil.PrefixedID(badPrefix, 8)
		assert.ErrorIs(t, err, stringutil.ErrInvalidPrefix)
	}

	for _, badLen := range []int{0, -1, -10} {
		_, err := stringutil.PrefixedID("key", badLen)
		assert.ErrorIs(t, err, stringutil.ErrInvalidLength)
	}

	detID, err := stringutil.PrefixedIDFromReader(strings.NewReader("0123456789abcdef"), "req", 8)
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(detID, "req_"))
	assert.Len(t, detID, len("req_")+8)

	nilReaderID, err := stringutil.PrefixedIDFromReader(nil, "req", 8)
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(nilReaderID, "req_"))
	assert.Len(t, nilReaderID, len("req_")+8)

	_, err = stringutil.PrefixedIDFromReader(errorReader{}, "req", 8)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "rand error")
}

func TestFirstNonEmpty(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", stringutil.FirstNonEmpty())
	assert.Equal(t, "", stringutil.FirstNonEmpty("", "   ", "\t\n", "\u00A0\u3000"))
	assert.Equal(t, "fallback", stringutil.FirstNonEmpty("", "  ", "  fallback  ", "later"))
	assert.Equal(t, "日本語", stringutil.FirstNonEmpty("\u3000", "  日本語  ", "other"))
	assert.Equal(t, "first", stringutil.FirstNonEmpty("first", "second"))
}

func TestNullIfBlank(t *testing.T) {
	t.Parallel()

	assert.Nil(t, stringutil.NullIfBlank(""))
	assert.Nil(t, stringutil.NullIfBlank(" \t\r\n \u00A0\u3000"))

	ptr := stringutil.NullIfBlank("  hello world  ")
	if assert.NotNil(t, ptr) {
		assert.Equal(t, "hello world", *ptr)
	}
	ptr2 := stringutil.NullIfBlank("  日本語  ")
	if assert.NotNil(t, ptr2) {
		assert.Equal(t, "日本語", *ptr2)
		assert.NotSame(t, ptr, ptr2)
	}
}
