// SPDX-License-Identifier: MIT

package fileguard

import "bytes"

var alwaysActiveTagNames = []string{
	"svg",
	"!doctype",
	"!entity",
	"html",
	"script",
	"?xml",
	"iframe",
	"object",
	"embed",
	"applet",
	"frameset",
	"foreignobject",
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
		if hasPrefixFoldASCII(rest, tag) && (len(rest) == len(tag) || isAlwaysActiveTagDelim(tag, rest[len(tag)])) {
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

func isAlwaysActiveTagDelim(tag string, next byte) bool {
	if tag == "?xml" && !isASCIIAlphaNum(next) {
		return true
	}
	return isTagDelim(next)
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

type structuralTagScan struct {
	wordCount      int
	inWord         bool
	wordReady      bool
	sawNonAttr     bool
	slashAfterWord bool
	prevDelim      bool
}

func (s *structuralTagScan) advance(b byte) {
	switch {
	case isAttrSeparator(b):
		if b == '/' {
			s.slashAfterWord = s.inWord || s.wordCount == 0
			s.wordReady = false
		}
		s.inWord, s.prevDelim = false, true
	case s.prevDelim && isAttrNameStart(b):
		s.wordCount++
		s.inWord, s.wordReady, s.prevDelim, s.slashAfterWord = true, true, false, false
	case s.inWord && isAttrNameCont(b):
	default:
		s.sawNonAttr, s.inWord, s.wordReady, s.slashAfterWord = true, false, false, false
		s.prevDelim = b == '"' || b == '\''
	}
}

func (s *structuralTagScan) isClosedTag() bool {
	if s.sawNonAttr {
		return false
	}
	if s.wordCount == 0 {
		return true
	}
	return s.wordCount == 1 && (s.inWord || s.slashAfterWord)
}

func hasStructuralTagClose(tail []byte, hasClosingGT bool) bool {
	if len(tail) == 0 || !isTagDelim(tail[0]) {
		return false
	}
	st := structuralTagScan{prevDelim: true}
	for _, b := range tail {
		switch b {
		case '<':
			return false
		case '>':
			return st.isClosedTag()
		case '=':
			if st.wordReady && hasClosingGT {
				return true
			}
			st.sawNonAttr, st.inWord, st.wordReady, st.prevDelim, st.slashAfterWord = true, false, false, true, false
		default:
			st.advance(b)
		}
	}
	return false
}

func matchActiveAttrOrScheme(data []byte, i int, inTagAttr bool) bool {
	if matchPolyglotSchemeOrEvent(data, i, inTagAttr) {
		return true
	}
	tail := data[i:]
	switch asciiLower(data[i]) {
	case 'x':
		return hasPrefixFoldASCII(tail, "xlink:href")
	case 'f':
		return isAttrBoundaryBefore(data, i) && matchAttrAssign(tail, "formaction")
	default:
		return false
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

func indexFoldASCII(data []byte, lowerSub string) int {
	if len(data) < len(lowerSub) {
		return -1
	}
	first := lowerSub[0]
	for i := 0; i <= len(data)-len(lowerSub); i++ {
		if asciiLower(data[i]) == first && hasPrefixFoldASCII(data[i:], lowerSub) {
			return i
		}
	}
	return -1
}

func trimASCIIWhitespace(b []byte) []byte {
	start := 0
	for start < len(b) && isASCIIWhitespace(b[start]) {
		start++
	}
	end := len(b)
	for end > start && isASCIIWhitespace(b[end-1]) {
		end--
	}
	return b[start:end]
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
	return !isASCIIAlphaNum(prev) && prev != '_' && prev != '-' && prev != ':'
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
