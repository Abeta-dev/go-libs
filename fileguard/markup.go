// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"unicode"
	"unicode/utf8"
)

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
	"applet",
	"frameset",
	"foreignobject",
	"details",
	"dialog",
	"marquee",
	"template",
	"style",
}

const (
	maxXMPPacketBytes = 256 << 10
	maxXMPHeaderBytes = 256
)

var (
	mzMagic  = []byte{'M', 'Z'}
	elfMagic = []byte{0x7F, 'E', 'L', 'F'}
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
	"!entity",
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
	return scanPolyglot(data, true, false)
}

func hasPolyglotActiveMarkupBounded(data []byte, maxBytes int) bool {
	if maxBytes > 0 && len(data) > maxBytes {
		return scanPolyglot(data[:maxBytes], true, true)
	}
	return scanPolyglot(data, true, false)
}

func scanPolyglot(data []byte, allowXMP, allowTruncatedXMP bool) bool {
	inTag := false
	var quote byte
	for i := 0; i < len(data); i++ {
		b := data[i]
		updatePolyglotTagState(&inTag, &quote, b)
		if b == '<' {
			if allowXMP && isXPacketStart(data[i:]) {
				packetLen, ok := matchSafeXMPPacket(data[i:], allowTruncatedXMP)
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
		if allowXMP {
			if matchPolyglotSchemeOrEvent(data, i, inTag) {
				return true
			}
		} else if matchActiveAttrOrScheme(data, i, inTag) {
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
	if hasUnsafeXPacketPIInner(inner) || indexFoldASCII(inner, requiredAttr) < 0 {
		return 0, false
	}
	return len(prefix) + end + 2, true
}

func hasUnsafeXPacketPIInner(inner []byte) bool {
	return bytes.IndexByte(inner, '<') >= 0 ||
		bytes.IndexByte(inner, '>') >= 0 ||
		hasForbiddenXMLControlByte(inner) ||
		hasPolyglotSchemeOrEventInTag(inner)
}

func isSafeTruncatedXPacketPI(s []byte, isOpen bool) bool {
	const prefix = "<?xpacket"
	if len(s) >= maxXMPHeaderBytes {
		return false
	}
	if !isXPacketStart(s) && !bytes.EqualFold(s, []byte(prefix)) {
		return false
	}
	inner := s[len(prefix):]
	if bytes.Contains(inner, []byte("?>")) ||
		hasUnsafeXPacketPIInner(inner) ||
		!isValidTruncatedUTF8(inner) {
		return false
	}
	return isOpen || indexFoldASCII(inner, "begin=") < 0
}

func hasForbiddenXMLControlByte(data []byte) bool {
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			return true
		}
	}
	return false
}

func matchSafeXMPPacket(s []byte, allowTruncated bool) (int, bool) {
	openLen, ok := parseXPacketPI(s, "begin=")
	if !ok {
		if allowTruncated && isSafeTruncatedXPacketPI(s, true) {
			return len(s), true
		}
		return 0, false
	}
	truncated := allowTruncated && len(s) <= maxXMPPacketBytes
	limit := min(len(s), maxXMPPacketBytes)
	relEnd := indexFoldASCII(s[openLen:limit], "<?xpacket")
	if relEnd < 0 {
		if truncated && isSafeTruncatedXMPBody(s[openLen:]) {
			return len(s), true
		}
		return 0, false
	}
	endStart := openLen + relEnd
	closeLen, ok := parseXPacketPI(s[endStart:limit], "end=")
	if !ok {
		if truncated && isSafeTruncatedXPacketPI(s[endStart:], false) && isSafeXMPBody(s[openLen:endStart]) {
			return len(s), true
		}
		return 0, false
	}
	if !isSafeXMPBody(s[openLen:endStart]) {
		return 0, false
	}
	return endStart + closeLen, true
}

func isSafeXMPBody(body []byte) bool {
	if hasForbiddenXMLControlByte(body) {
		return false
	}
	metaStart := findXMPMetaStart(body)
	if metaStart < 0 || !isBenignXMPProlog(body[:metaStart]) {
		return false
	}
	const closeTag = "</x:xmpmeta>"
	relClose := indexFoldASCII(body[metaStart:], closeTag)
	if relClose < 0 || indexFoldASCII(body[metaStart:metaStart+relClose], "adobe:ns:meta/") < 0 {
		return false
	}
	if len(trimASCIIWhitespace(body[metaStart+relClose+len(closeTag):])) != 0 {
		return false
	}
	return !scanPolyglot(body[metaStart:metaStart+relClose], false, false)
}

func isSafeTruncatedXMPBody(body []byte) bool {
	if hasForbiddenXMLControlByte(body) || !isValidTruncatedUTF8(body) {
		return false
	}
	metaStart := findXMPMetaStart(body)
	if metaStart < 0 {
		return isBenignTruncatedXMPProlog(body)
	}
	if !isBenignXMPProlog(body[:metaStart]) {
		return false
	}
	metaBody := body[metaStart:]
	const closeTag = "</x:xmpmeta>"
	if relClose := indexFoldASCII(metaBody, closeTag); relClose >= 0 {
		if indexFoldASCII(metaBody[:relClose], "adobe:ns:meta/") < 0 ||
			!isSafeTruncatedXMPTrailer(metaBody[relClose+len(closeTag):]) {
			return false
		}
		return !scanPolyglot(metaBody[:relClose], false, false)
	}
	if indexFoldASCII(metaBody, "adobe:ns:meta/") < 0 &&
		(len(metaBody) >= maxXMPHeaderBytes || bytes.IndexByte(metaBody, '>') >= 0) {
		return false
	}
	return !scanPolyglot(metaBody, false, false)
}

func isSafeTruncatedXMPTrailer(trailer []byte) bool {
	trimmed := trimASCIIWhitespace(trailer)
	return len(trimmed) == 0 || isPrefixOfFoldASCII(trimmed, "<?xpacket")
}

func isBenignTruncatedXMPProlog(prolog []byte) bool {
	if len(prolog) >= maxXMPHeaderBytes {
		return false
	}
	trimmed := trimASCIIWhitespace(bytes.TrimPrefix(trimASCIIWhitespace(prolog), utf8BOM))
	if len(trimmed) == 0 || isPrefixOfFoldASCII(trimmed, "<x:xmpmeta") || isPrefixOfFoldASCII(trimmed, "<?xml") {
		return true
	}
	if len(trimmed) < 6 || !hasPrefixFoldASCII(trimmed, "<?xml") || !isASCIIWhitespace(trimmed[5]) {
		return false
	}
	end := bytes.Index(trimmed[5:], []byte("?>"))
	if end < 0 {
		inner := trimmed[5:]
		return !hasUnsafeXPacketPIInner(inner)
	}
	if !isBenignXMPProlog(trimmed[:5+end+2]) {
		return false
	}
	rest := trimASCIIWhitespace(trimmed[5+end+2:])
	return len(rest) == 0 || isPrefixOfFoldASCII(rest, "<x:xmpmeta")
}

func isPrefixOfFoldASCII(data []byte, lowerTarget string) bool {
	if len(data) == 0 || len(data) > len(lowerTarget) {
		return false
	}
	for i := range data {
		if asciiLower(data[i]) != lowerTarget[i] {
			return false
		}
	}
	return true
}

func isValidTruncatedUTF8(b []byte) bool {
	if utf8.Valid(b) {
		return true
	}
	for trim := 1; trim <= 3 && trim <= len(b); trim++ {
		if isTruncatedUTF8Rune(b[len(b)-trim:]) && utf8.Valid(b[:len(b)-trim]) {
			return true
		}
	}
	return false
}

func isTruncatedUTF8Rune(tail []byte) bool {
	lead := tail[0]
	need := utf8LeadByteWidth(lead)
	if need == 0 || len(tail) >= need {
		return false
	}
	var buf [4]byte
	copy(buf[:], tail)
	for i := len(tail); i < need; i++ {
		if i == 1 && (lead == 0xE0 || lead == 0xF0) {
			buf[i] = 0xA0
		} else {
			buf[i] = 0x80
		}
	}
	return utf8.Valid(buf[:need])
}

func utf8LeadByteWidth(lead byte) int {
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		return 2
	case lead >= 0xE0 && lead <= 0xEF:
		return 3
	case lead >= 0xF0 && lead <= 0xF4:
		return 4
	default:
		return 0
	}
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
	if hasPrefixBinaryMagic(trimmed) || bytes.HasPrefix(trimmed, []byte("<!--")) {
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

func hasUTF16ActiveDocPrefix(data []byte, maxPrefixBytes int) bool {
	if len(data) < 4 || bytes.IndexByte(data, 0) < 0 {
		return false
	}
	scanCap := max(maxPrefixBytes*2+64, 512)
	buf := make([]byte, 0, min(len(data), scanCap)/2+1)
	for _, le := range [2]bool{true, false} {
		for offset := range 2 {
			start := skipUTF16LeadingProlog(data, offset, le)
			sample := data[start:min(len(data), start+scanCap)]
			folded := foldUTF16(sample, buf, 0, le)
			if hasTrimmedActiveDocPrefix(trimLeadingTextProlog(folded), maxPrefixBytes) {
				return true
			}
		}
	}
	return false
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
		isBOM := (lo == 0xFF && hi == 0xFE) || (lo == 0xFE && hi == 0xFF)
		isASCIISpaceOrCtrl := hi == 0 && (lo <= 0x20 || lo == 0x7F)
		if !isBOM && !isASCIISpaceOrCtrl {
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
		if isPolyglotTagDelim(tag, next) {
			return true
		}
	}
	return false
}

func isPolyglotTagDelim(tag string, next byte) bool {
	if tag == "?xml" && !isASCIIAlphaNum(next) {
		return true
	}
	return next == '>' || next == '/' || next == '%' || isASCIIWhitespace(next)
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
