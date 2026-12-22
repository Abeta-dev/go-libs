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
	"!entity",
	"html",
	"svg",
	"iframe",
	"object",
	"embed",
	"?xml",
	"img",
	"body",
}

const (
	maxXMPPacketBytes = 256 << 10
	maxXMPHeaderBytes = 256
)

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
	return scanPolyglot(data, true)
}

func scanPolyglot(data []byte, allowXMP bool) bool {
	inTag := false
	var quote byte
	for i := 0; i < len(data); i++ {
		b := data[i]
		updatePolyglotTagState(&inTag, &quote, b)
		if b == '<' {
			if allowXMP && isXPacketStart(data[i:]) {
				packetLen, ok := matchSafeXMPPacket(data[i:])
				if !ok {
					return true
				}
				i += packetLen - 1
				inTag, quote = false, 0
				continue
			}
			if matchPolyglotTag(data[i:]) {
				return true
			}
			if quote == 0 && i+1 < len(data) && isTagNameStartByte(data[i+1]) {
				inTag, quote = true, 0
			}
			continue
		}
		if matchPolyglotSchemeOrEvent(data, i, inTag) {
			return true
		}
	}
	return false
}

func updatePolyglotTagState(inTag *bool, quote *byte, b byte) {
	if !*inTag {
		return
	}
	switch b {
	case '"', '\'':
		updateQuote(quote, b)
	case '>':
		if *quote == 0 {
			*inTag = false
		}
	default:
		if b < 0x20 && !isASCIIWhitespace(b) {
			*inTag = false
			*quote = 0
		}
	}
}

func matchPolyglotSchemeOrEvent(data []byte, i int, inTag bool) bool {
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
	case 'o':
		return inTag && isAttrBoundaryBefore(data, i) && matchInlineEventHandler(tail)
	default:
		return false
	}
}

func hasPolyglotSchemeOrEventInTag(inner []byte) bool {
	for i := range inner {
		if matchPolyglotSchemeOrEvent(inner, i, true) {
			return true
		}
	}
	return false
}

func isXPacketStart(s []byte) bool {
	const prefix = "<?xpacket"
	return len(s) > len(prefix) && hasPrefixFoldASCII(s, prefix) && isASCIIWhitespace(s[len(prefix)])
}

func parseXPacketPI(s []byte, requiredAttr string) (int, bool) {
	const prefix = "<?xpacket"
	if !isXPacketStart(s) {
		return 0, false
	}
	limit := min(len(s), maxXMPHeaderBytes)
	end := bytes.Index(s[len(prefix):limit], []byte("?>"))
	if end < 0 {
		return 0, false
	}
	inner := s[len(prefix) : len(prefix)+end]
	if bytes.IndexByte(inner, '<') >= 0 || indexFoldASCII(inner, requiredAttr) < 0 || hasPolyglotSchemeOrEventInTag(inner) {
		return 0, false
	}
	return len(prefix) + end + 2, true
}

func matchSafeXMPPacket(s []byte) (int, bool) {
	openLen, ok := parseXPacketPI(s, "begin=")
	if !ok {
		return 0, false
	}
	limit := min(len(s), maxXMPPacketBytes)
	relEnd := indexFoldASCII(s[openLen:limit], "<?xpacket")
	if relEnd < 0 {
		return 0, false
	}
	endStart := openLen + relEnd
	closeLen, ok := parseXPacketPI(s[endStart:limit], "end=")
	if !ok {
		return 0, false
	}
	if !isSafeXMPBody(s[openLen:endStart]) {
		return 0, false
	}
	return endStart + closeLen, true
}

func isSafeXMPBody(body []byte) bool {
	metaStart := findXMPMetaStart(body)
	if metaStart < 0 || !isBenignXMPProlog(body[:metaStart]) {
		return false
	}
	relClose := indexFoldASCII(body[metaStart:], "</x:xmpmeta>")
	if relClose < 0 || indexFoldASCII(body[metaStart:metaStart+relClose], "adobe:ns:meta/") < 0 {
		return false
	}
	return !scanPolyglot(body[metaStart:], false)
}

func isBenignXMPProlog(prolog []byte) bool {
	trimmed := trimASCIIWhitespace(bytes.TrimPrefix(trimASCIIWhitespace(prolog), utf8BOM))
	if len(trimmed) == 0 {
		return true
	}
	if len(trimmed) < 7 || !hasPrefixFoldASCII(trimmed, "<?xml") || !isASCIIWhitespace(trimmed[5]) || !bytes.HasSuffix(trimmed, []byte("?>")) {
		return false
	}
	inner := trimmed[5 : len(trimmed)-2]
	if bytes.IndexByte(inner, '<') >= 0 || bytes.IndexByte(inner, '>') >= 0 {
		return false
	}
	return !hasPolyglotSchemeOrEventInTag(inner)
}

func findXMPMetaStart(body []byte) int {
	const tag = "<x:xmpmeta"
	for offset := 0; offset < len(body); {
		rel := indexFoldASCII(body[offset:], tag)
		if rel < 0 {
			return -1
		}
		pos := offset + rel
		after := pos + len(tag)
		if after < len(body) && (body[after] == '>' || isASCIIWhitespace(body[after])) {
			return pos
		}
		offset = after
	}
	return -1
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

func matchPolyglotTag(s []byte) bool {
	rest := stripXMLNamespacePrefix(s[1:])
	for _, tag := range polyglotTagNames {
		if !hasPrefixFoldASCII(rest, tag) || len(rest) <= len(tag) {
			continue
		}
		next := rest[len(tag)]
		if next == '>' || next == '/' || next == '%' || isASCIIWhitespace(next) {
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
