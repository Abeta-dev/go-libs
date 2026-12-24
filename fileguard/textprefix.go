// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"unicode"
	"unicode/utf8"
)

const (
	minUTF16PrefixScanBytes = 512
	utf16PrefixSlackBytes   = 64
	minLeadingTagScanBytes  = 512
)

var (
	mzMagic           = []byte{'M', 'Z'}
	elfMagic          = []byte{0x7F, 'E', 'L', 'F'}
	htmlCommentPrefix = []byte("<!--")
)

var activeDocPrefixTags = []string{
	"!doctype",
	"html",
	"svg",
	"script",
	"?xml",
	"?php",
	"?=",
	"iframe",
	"body",
	"head",
	"object",
	"embed",
	"applet",
	"frameset",
	"foreignobject",
	"!entity",
}

// leadingHTMLDocTags mirrors the HTML document-opening tags sniffed by
// net/http.DetectContentType (WHATWG MIME Sniffing) that are not already in
// alwaysActiveTagNames or structuralActiveTagNames, closing delimiter gaps
// (such as '/', '\t', '\n') when a document starts directly at byte 0 with
// an HTML container tag.
var leadingHTMLDocTags = []string{
	"div",
	"p",
	"h1",
	"table",
	"font",
	"title",
	"b",
	"br",
}

func hasPrefixBinaryMagic(data []byte) bool {
	return matchBinaryMagic(data) != "" || bytes.HasPrefix(data, mzMagic) || bytes.HasPrefix(data, elfMagic)
}

func trimLeadingTextProlog(data []byte) []byte {
	b := data
	for len(b) > 0 {
		if hasPrefixBinaryMagic(b) {
			break
		}
		if bytes.HasPrefix(b, utf8BOM) {
			b = b[len(utf8BOM):]
			continue
		}
		if b[0] < utf8.RuneSelf {
			if b[0] <= 0x20 || b[0] == 0x7F {
				b = b[1:]
				continue
			}
			break
		}
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			break
		}
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			b = b[size:]
			continue
		}
		break
	}
	return b
}

func hasTrimmedActiveDocPrefix(trimmed []byte, maxPrefixBytes int) bool {
	if len(trimmed) == 0 {
		return false
	}
	if hasPrefixBinaryMagic(trimmed) || bytes.HasPrefix(trimmed, htmlCommentPrefix) {
		return true
	}
	if hasLeadingActiveTag(trimmed, maxPrefixBytes) {
		return true
	}
	limit := min(len(trimmed), maxPrefixBytes)
	for i := range limit {
		if trimmed[i] == '<' && matchActiveDocPrefixTag(trimmed[i:]) {
			return true
		}
	}
	return false
}

func hasLeadingActiveTag(trimmed []byte, maxPrefixBytes int) bool {
	if trimmed[0] != '<' {
		return false
	}
	scanEnd := min(len(trimmed), max(maxPrefixBytes, minLeadingTagScanBytes))
	window := trimmed[:scanEnd]
	hasClosingGT := bytes.IndexByte(trimmed, '>') >= 0
	if matchActiveTag(window, hasClosingGT) || matchLeadingHTMLDocTag(window, hasClosingGT) {
		return true
	}
	return hasLeadingTagAttrOrScheme(window)
}

func matchLeadingHTMLDocTag(s []byte, hasClosingGT bool) bool {
	rest := stripXMLNamespacePrefix(s[1:])
	for _, tag := range leadingHTMLDocTags {
		if hasPrefixFoldASCII(rest, tag) && hasStructuralTagClose(rest[len(tag):], hasClosingGT) {
			return true
		}
	}
	return false
}

func hasLeadingTagAttrOrScheme(window []byte) bool {
	if len(window) < 2 || !isTagNameStartByte(window[1]) {
		return false
	}
	var quote byte
	for i := 1; i < len(window); i++ {
		b := window[i]
		switch asciiLower(b) {
		case '"', '\'':
			updateQuote(&quote, b)
		case '>', '<':
			if quote == 0 {
				return false
			}
		case 'j', 'v', 'd', 'x', 'f', 'o':
			if matchActiveAttrOrScheme(window, i, true) {
				return true
			}
		}
	}
	return false
}

func hasUTF16ActiveDocPrefix(data []byte, maxPrefixBytes int) bool {
	if len(data) < 4 || bytes.IndexByte(data, 0) < 0 {
		return false
	}
	scanCap := utf16PrefixScanCap(len(data), maxPrefixBytes)
	buf := make([]byte, 0, scanCap/2+1)
	for _, le := range [2]bool{true, false} {
		for offset := range 2 {
			start := skipUTF16LeadingProlog(data, offset, le)
			end := start + min(len(data)-start, scanCap)
			folded := foldUTF16(data[start:end], buf, 0, le)
			if hasTrimmedActiveDocPrefix(trimLeadingTextProlog(folded), maxPrefixBytes) {
				return true
			}
		}
	}
	return false
}

func utf16PrefixScanCap(dataLen, maxPrefixBytes int) int {
	scanCap := min(dataLen, minUTF16PrefixScanBytes)
	if maxPrefixBytes <= (minUTF16PrefixScanBytes-utf16PrefixSlackBytes)/2 {
		return scanCap
	}
	if maxPrefixBytes >= dataLen/2 {
		return dataLen
	}
	return min(dataLen, maxPrefixBytes*2+utf16PrefixSlackBytes)
}

func skipUTF16LeadingProlog(data []byte, offset int, littleEndian bool) int {
	i := offset
	for i+1 < len(data) {
		var lo, hi byte
		if littleEndian {
			lo, hi = data[i], data[i+1]
		} else {
			hi, lo = data[i], data[i+1]
		}
		u := rune(uint16(lo) | uint16(hi)<<8)
		if u != 0xFEFF && u != 0xFFFE && !unicode.IsSpace(u) && !unicode.IsControl(u) && !unicode.Is(unicode.Cf, u) {
			break
		}
		i += 2
	}
	return i
}

func matchActiveDocPrefixTag(s []byte) bool {
	rest := stripXMLNamespacePrefix(s[1:])
	for _, tag := range activeDocPrefixTags {
		if !hasPrefixFoldASCII(rest, tag) {
			continue
		}
		if len(rest) == len(tag) || isActiveDocPrefixDelim(tag, rest[len(tag)]) {
			return true
		}
	}
	return false
}

func isActiveDocPrefixDelim(tag string, next byte) bool {
	switch tag {
	case "?=":
		return true
	case "?xml", "?php":
		return !isASCIIAlphaNum(next)
	case "!entity":
		return next == '%' || isTagDelim(next)
	default:
		return isTagDelim(next)
	}
}
