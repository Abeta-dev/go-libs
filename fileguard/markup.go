// SPDX-License-Identifier: MIT

package fileguard

import "bytes"

var alwaysActiveTagNames = []string{
	"svg",
	"!doctype",
	"html",
	"script",
	"?xml",
	"iframe",
	"object",
	"embed",
	"applet",
	"frameset",
}

var structuralActiveTagNames = []string{
	"body",
	"img",
	"style",
	"math",
	"details",
	"input",
	"video",
	"audio",
	"source",
	"form",
	"button",
	"link",
	"meta",
	"base",
	"marquee",
	"textarea",
	"select",
	"a",
	"dialog",
	"template",
	"animate",
	"set",
}

var polyglotTagNames = []string{
	"script",
	"!doctype",
	"html",
	"svg",
	"iframe",
	"object",
	"embed",
	"?xml",
	"img",
	"body",
}

var dangerousDataURIMIMEs = []string{
	"text/html",
	"image/svg+xml",
	"application/xhtml+xml",
	"text/javascript",
	"application/javascript",
	"text/xml",
	"application/xml",
}

func hasActiveMarkup(data []byte) bool {
	body := bytes.TrimPrefix(data, utf8BOM)
	if scanActiveMarkup(body) {
		return true
	}
	if len(body) >= 2 && bytes.IndexByte(body, 0) >= 0 {
		buf := make([]byte, 0, len(body)/2+1)
		for _, le := range [2]bool{true, false} {
			for offset := range 2 {
				folded := foldUTF16(body, buf, offset, le)
				if scanActiveMarkup(folded) {
					return true
				}
			}
		}
	}
	return false
}

func foldUTF16(src, dst []byte, offset int, littleEndian bool) []byte {
	out := dst[:0]
	for i := offset; i+1 < len(src); i += 2 {
		var lo, hi byte
		if littleEndian {
			lo, hi = src[i], src[i+1]
		} else {
			hi, lo = src[i], src[i+1]
		}
		if hi == 0 && lo > 0 && lo < 0x80 {
			out = append(out, lo)
		} else {
			out = append(out, 0xFF)
		}
	}
	return out
}

func scanActiveMarkup(data []byte) bool {
	lastGT := bytes.LastIndexByte(data, '>')
	inTag := false
	var quote byte
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch asciiLower(b) {
		case '<':
			hasClosingGT := i < lastGT
			if matchActiveTag(data[i:], hasClosingGT) {
				return true
			}
			if quote == 0 && hasClosingGT && i+1 < len(data) && isTagNameStartByte(data[i+1]) {
				inTag = true
				quote = 0
			}
		case '"', '\'':
			if inTag {
				updateQuote(&quote, b)
			}
		case '>':
			if inTag && quote == 0 {
				inTag = false
			}
		case 'j', 'v', 'd', 'x', 'f', 'o':
			if matchActiveAttrOrScheme(data, i, inTag) {
				return true
			}
		}
	}
	return false
}

func hasPolyglotActiveMarkup(data []byte) bool {
	for i := 0; i < len(data); i++ {
		switch asciiLower(data[i]) {
		case '<':
			if matchPolyglotTag(data[i:]) {
				return true
			}
		case 'j':
			if _, ok := matchSchemeFoldASCII(data[i:], "javascript"); ok {
				return true
			}
		case 'v':
			if _, ok := matchSchemeFoldASCII(data[i:], "vbscript"); ok {
				return true
			}
		case 'd':
			if matchDangerousDataURI(data[i:]) {
				return true
			}
		}
	}
	return false
}

func matchPolyglotTag(s []byte) bool {
	rest := stripXMLNamespacePrefix(s[1:])
	for _, tag := range polyglotTagNames {
		if !hasPrefixFoldASCII(rest, tag) || len(rest) <= len(tag) {
			continue
		}
		next := rest[len(tag)]
		if next == '>' || next == '/' || isASCIIWhitespace(next) {
			return true
		}
	}
	return false
}

func stripXMLNamespacePrefix(rest []byte) []byte {
	if len(rest) < 2 || !isTagNameStartByte(rest[0]) {
		return rest
	}
	for i := 1; i < len(rest); i++ {
		b := rest[i]
		if b == ':' {
			return rest[i+1:]
		}
		if !isASCIIAlphaNum(b) && b != '_' && b != '.' && b != '-' && b < 0x80 {
			return rest
		}
	}
	return rest
}

func isTagNameStartByte(b byte) bool {
	return isASCIIAlpha(b) || b == '_' || b >= 0x80
}

func isURLIgnoredWhitespace(b byte) bool {
	return b == '\t' || b == '\n' || b == '\r'
}

func matchSchemeFoldASCII(data []byte, lowerScheme string) ([]byte, bool) {
	j := 0
	for i := 0; i < len(lowerScheme); i++ {
		for j < len(data) && isURLIgnoredWhitespace(data[j]) {
			j++
		}
		if j >= len(data) || asciiLower(data[j]) != lowerScheme[i] {
			return nil, false
		}
		j++
	}
	for j < len(data) && isURLIgnoredWhitespace(data[j]) {
		j++
	}
	if j >= len(data) || data[j] != ':' {
		return nil, false
	}
	return data[j+1:], true
}

func matchDangerousDataURI(tail []byte) bool {
	rest, ok := matchSchemeFoldASCII(tail, "data")
	if !ok {
		return false
	}
	i := 0
	for i < len(rest) && isASCIIWhitespace(rest[i]) {
		i++
	}
	rest = rest[i:]
	for _, mime := range dangerousDataURIMIMEs {
		if hasPrefixFoldASCII(rest, mime) {
			return true
		}
	}
	return false
}

func updateQuote(quote *byte, b byte) {
	switch *quote {
	case 0:
		*quote = b
	case b:
		*quote = 0
	}
}

func matchActiveTag(s []byte, hasClosingGT bool) bool {
	rest := stripXMLNamespacePrefix(s[1:])
	for _, tag := range alwaysActiveTagNames {
		if hasPrefixFoldASCII(rest, tag) && (len(rest) == len(tag) || isTagDelim(rest[len(tag)])) {
			return true
		}
	}
	for _, tag := range structuralActiveTagNames {
		if hasPrefixFoldASCII(rest, tag) && hasStructuralTagClose(rest[len(tag):], hasClosingGT) {
			return true
		}
	}
	return false
}

func isTagDelim(b byte) bool {
	return b == '>' || b == '/' || isASCIIWhitespace(b)
}

func isAttrSeparator(b byte) bool {
	return b == '/' || isASCIIWhitespace(b)
}

func isAttrNameStart(b byte) bool {
	return isASCIIAlpha(b) || b == '_'
}

func isAttrNameCont(b byte) bool {
	return isASCIIAlphaNum(b) || b == '-' || b == '_' || b == ':'
}

func hasStructuralTagClose(tail []byte, hasClosingGT bool) bool {
	if len(tail) == 0 || !isTagDelim(tail[0]) {
		return false
	}
	var sawWord, inWord, wordReady bool
	prevDelim := true
	for _, b := range tail {
		if b == '>' {
			return !sawWord
		}
		if b == '=' {
			return wordReady && hasClosingGT
		}
		if isAttrSeparator(b) {
			inWord, prevDelim = false, true
			continue
		}
		if prevDelim && isAttrNameStart(b) {
			sawWord, inWord, wordReady, prevDelim = true, true, true, false
			continue
		}
		if !inWord || !isAttrNameCont(b) {
			return false
		}
	}
	return false
}

func matchActiveAttrOrScheme(data []byte, i int, inTagAttr bool) bool {
	tail := data[i:]
	switch asciiLower(data[i]) {
	case 'j':
		_, ok := matchSchemeFoldASCII(tail, "javascript")
		return ok
	case 'v':
		_, ok := matchSchemeFoldASCII(tail, "vbscript")
		return ok
	case 'd':
		return matchDangerousDataURI(tail)
	case 'x':
		return hasPrefixFoldASCII(tail, "xlink:href")
	case 'f':
		return isAttrBoundaryBefore(data, i) && matchAttrAssign(tail, "formaction")
	default:
		return inTagAttr && isAttrBoundaryBefore(data, i) && matchInlineEventHandler(tail)
	}
}

func matchAttrAssign(tail []byte, lowerName string) bool {
	if !hasPrefixFoldASCII(tail, lowerName) {
		return false
	}
	j := len(lowerName)
	for j < len(tail) && isASCIIWhitespace(tail[j]) {
		j++
	}
	return j < len(tail) && tail[j] == '='
}

func matchInlineEventHandler(tail []byte) bool {
	if len(tail) < 4 || asciiLower(tail[0]) != 'o' || asciiLower(tail[1]) != 'n' {
		return false
	}
	j := 2
	for j < len(tail) && isASCIIAlpha(tail[j]) {
		j++
	}
	if j == 2 {
		return false
	}
	for j < len(tail) && isASCIIWhitespace(tail[j]) {
		j++
	}
	return j < len(tail) && tail[j] == '='
}

func hasPrefixFoldASCII(data []byte, lowerPrefix string) bool {
	if len(data) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if asciiLower(data[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func isAttrBoundaryBefore(data []byte, i int) bool {
	if i == 0 {
		return true
	}
	prev := data[i-1]
	return !isASCIIAlphaNum(prev) && prev != '_' && prev != '-'
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIAlphaNum(b byte) bool {
	return isASCIIAlpha(b) || (b >= '0' && b <= '9')
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}
