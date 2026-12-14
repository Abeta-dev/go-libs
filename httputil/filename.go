// SPDX-License-Identifier: MIT

package httputil

import (
	"fmt"
	"strings"
	"unicode"
)

const (
	defaultFallbackFilename = "download"
	maxFilenameRunes        = 255
)

// SanitizeFilename returns a header- and path-safe filename by stripping path
// separators ('/' and '\'), traversal sequences (".."), CRLF and ASCII control
// characters, quotes, and semicolons. If the sanitized name is empty, the
// sanitized fallback is returned, defaulting to "download".
func SanitizeFilename(name, fallback string) string {
	if clean := cleanFilename(name); clean != "" {
		return clean
	}
	if cleanFallback := cleanFilename(fallback); cleanFallback != "" {
		return cleanFallback
	}
	return defaultFallbackFilename
}

func isBidiOrFormatRune(r rune) bool {
	switch {
	case r == 0x061C, r == 0x200E, r == 0x200F, r == 0x2028, r == 0x2029, r == 0xFEFF:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	default:
		return false
	}
}

func cleanFilename(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsControl(r) || isBidiOrFormatRune(r) {
			continue
		}
		switch r {
		case '/', '\\', '"', '\'', ';':
			continue
		default:
			b.WriteRune(r)
		}
	}

	s := b.String()
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", "")
	}
	s = strings.Trim(s, " .")
	if s == "" {
		return ""
	}

	runes := []rune(s)
	if len(runes) > maxFilenameRunes {
		s = strings.Trim(string(runes[:maxFilenameRunes]), " .")
	}
	return s
}

// FormatContentDisposition formats an RFC 6266 / RFC 5987 Content-Disposition
// header value. dispositionType may be "inline" or "attachment" (any other value
// defaults to "attachment"). Non-ASCII filenames emit both an ASCII fallback
// `filename="..."` parameter and a UTF-8 `filename*=UTF-8”...` parameter.
func FormatContentDisposition(dispositionType, filename, fallback string) string {
	disp := strings.ToLower(strings.TrimSpace(dispositionType))
	if disp != "inline" && disp != "attachment" {
		disp = "attachment"
	}

	safe := SanitizeFilename(filename, fallback)
	asciiName := toASCIIFilename(safe, fallback)
	if safe == asciiName {
		return fmt.Sprintf("%s; filename=%q", disp, asciiName)
	}
	return fmt.Sprintf("%s; filename=%q; filename*=UTF-8''%s", disp, asciiName, encodeRFC5987(safe))
}

func toASCIIFilename(safe, fallback string) string {
	var b strings.Builder
	b.Grow(len(safe))
	for _, r := range safe {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	candidate := strings.Trim(b.String(), " ._")
	if candidate != "" {
		return strings.Trim(b.String(), " .")
	}
	if cleanFallback := cleanASCIIOnly(fallback); cleanFallback != "" {
		return cleanFallback
	}
	return defaultFallbackFilename
}

func cleanASCIIOnly(raw string) string {
	cleaned := cleanFilename(raw)
	var b strings.Builder
	for _, r := range cleaned {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	s := b.String()
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", "")
	}
	return strings.Trim(s, " .")
}

func encodeRFC5987(s string) string {
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isRFC5987AttrChar(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isRFC5987AttrChar(c byte) bool {
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '!', '#', '$', '&', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}
