// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
)

// maxPDFObjectStreams caps how many object streams one PDF may carry before
// the scan gives up with ErrZipBomb. Large real-world PDFs hold a few hundred.
const maxPDFObjectStreams = 10000

// maxPDFDictDepth caps open "<<" dictionaries and "[" arrays while tokenizing a
// PDF. Real PDFs nest a handful of levels.
const maxPDFDictDepth = 1024

// maxPDFObjStmDictBytes caps the byte length of an object-stream-marked
// dictionary body before tokenizing it, preventing memory amplification.
const maxPDFObjStmDictBytes = 64 * 1024

var (
	pdfStreamKeyword    = []byte("stream")
	pdfEndstreamKeyword = []byte("endstream")
	pdfObjKeyword       = []byte("obj")
)

// errPDFObjStm is the fail-closed error for an object stream (or something
// that could hide one) that this scan cannot inspect.
func errPDFObjStm(reason string) error {
	return fmt.Errorf("%w: PDF object stream cannot be inspected: %s", ErrUnsafeContent, reason)
}

// isObjStmMarker reports whether a decoded name can make a stream an object
// stream for a PDF reader: the /ObjStm type, or the /First key, which readers
// such as pdf.js use without checking /Type.
func isObjStmMarker(name []byte) bool {
	return string(name) == "ObjStm" || string(name) == "First"
}

// pdfRawNames calls fn with every decoded name token in data, without skipping
// strings or comments, and stops early when fn returns true.
func pdfRawNames(data []byte, fn func(name []byte) bool) {
	var buf [maxPDFNameLen]byte
	for i := 0; i < len(data); i++ {
		if data[i] != '/' {
			continue
		}
		n, end, _ := scanPDFName(data, i+1, &buf)
		if fn(buf[:n]) {
			return
		}
		i = end - 1
	}
}

// hasObjStmMarker reports whether data contains any raw /ObjStm or /First name
// token, without allocating.
func hasObjStmMarker(data []byte) bool {
	found := false
	pdfRawNames(data, func(name []byte) bool {
		found = isObjStmMarker(name)
		return found
	})
	return found
}

// hasPDFObjKeyword reports whether b holds an "obj" keyword token bounded on
// both sides by a PDF delimiter (or the start/end of b).
func hasPDFObjKeyword(b []byte) bool {
	for off := 0; ; {
		i := bytes.Index(b[off:], pdfObjKeyword)
		if i < 0 {
			return false
		}
		i += off
		end := i + len(pdfObjKeyword)
		if (i == 0 || isPDFDelimiter(b[i-1])) && (end == len(b) || isPDFDelimiter(b[end])) {
			return true
		}
		off = end
	}
}

// Token kinds produced by nextPDFToken. '[' and ']' stand for themselves.
const (
	tokDictOpen  = '<'
	tokDictClose = '>'
	tokString    = 's' // literal or hex string
	tokOpen      = 'u' // literal or hex string that never closes
	tokName      = 'n'
	tokRegular   = 'r' // number or keyword
	tokOther     = 'x' // stray delimiter
)

// nextPDFToken returns the kind and end of the token at b[i], which must not
// be whitespace or a comment. For a name, buf[:n] holds the decoded name.
func nextPDFToken(b []byte, i int, buf *[maxPDFNameLen]byte) (kind byte, end, n int) {
	switch c := b[i]; {
	case c == '(':
		e, closed := skipPDFString(b, i)
		if !closed {
			return tokOpen, len(b), 0
		}
		return tokString, e + 1, 0
	case (c == '<' || c == '>') && i+1 < len(b) && b[i+1] == c:
		return c, i + 2, 0
	case c == '<':
		e := bytes.IndexByte(b[i:], '>')
		if e < 0 {
			return tokOpen, len(b), 0
		}
		return tokString, i + e + 1, 0
	case c == '/':
		n, end, _ = scanPDFName(b, i+1, buf)
		return tokName, end, n
	case c == '[' || c == ']':
		return c, i + 1, 0
	case isPDFDelimiter(c):
		return tokOther, i + 1, 0
	}
	end = i
	for end < len(b) && !isPDFDelimiter(b[end]) {
		end++
	}
	return tokRegular, end, 0
}

// pdfTok is one token of PDF object syntax.
type pdfTok struct {
	kind byte
	val  string // decoded name, or the text of a regular token
}

// lexPDFTokens splits PDF object syntax into tokens, skipping whitespace and
// comments. An unterminated literal or hex string becomes one string token
// running to the end.
func lexPDFTokens(b []byte) []pdfTok {
	var toks []pdfTok
	var buf [maxPDFNameLen]byte
	for i := 0; i < len(b); {
		if isPDFWhitespace(b[i]) {
			i++
			continue
		}
		if b[i] == '%' {
			i = skipPDFComment(b, i)
			continue
		}
		kind, end, n := nextPDFToken(b, i, &buf)
		tok := pdfTok{kind: kind}
		switch kind {
		case tokOpen:
			tok.kind = tokString
		case tokName:
			tok.val = string(buf[:n])
		case tokRegular:
			tok.val = string(b[i:end])
		}
		toks = append(toks, tok)
		i = end
	}
	return toks
}

// pdfValue is one parsed dictionary value. sub holds the tokens inside an
// array or dictionary value.
type pdfValue struct {
	kind byte // 'n' name, 'r' regular, 'R' indirect reference, 's' string, '<' dict, '[' array
	val  string
	sub  []pdfTok
}

// parsePDFValue parses the value that starts at toks[i] and returns it with
// the index just past it.
func parsePDFValue(toks []pdfTok, i int) (pdfValue, int, bool) {
	t := toks[i]
	switch t.kind {
	case 'n', 's':
		return pdfValue{kind: t.kind, val: t.val}, i + 1, true
	case 'r':
		if i+2 < len(toks) && toks[i+1].kind == 'r' && toks[i+2].kind == 'r' && toks[i+2].val == "R" {
			return pdfValue{kind: 'R'}, i + 3, true
		}
		return pdfValue{kind: 'r', val: t.val}, i + 1, true
	case '<', '[':
		var stack []byte
		for j := i; j < len(toks); j++ {
			switch k := toks[j].kind; k {
			case '<', '[':
				stack = append(stack, k)
			case '>', ']':
				open := byte('<')
				if k == ']' {
					open = '['
				}
				if stack[len(stack)-1] != open {
					return pdfValue{}, 0, false
				}
				stack = stack[:len(stack)-1]
				if len(stack) == 0 {
					return pdfValue{kind: t.kind, sub: toks[i+1 : j]}, j + 1, true
				}
			}
		}
	}
	return pdfValue{}, 0, false
}

// parsePDFDict parses the key/value pairs of a dictionary body (the tokens
// between "<<" and ">>") and calls fn for each pair, stopping at fn's first
// error. It reports false for a body that is not a well-formed dictionary.
func parsePDFDict(toks []pdfTok, fn func(key string, v pdfValue) error) (bool, error) {
	for i := 0; i < len(toks); {
		if toks[i].kind != 'n' || i+1 == len(toks) {
			return false, nil
		}
		v, next, ok := parsePDFValue(toks, i+1)
		if !ok {
			return false, nil
		}
		if err := fn(toks[i].val, v); err != nil {
			return true, err
		}
		i = next
	}
	return true, nil
}

func isFlateName(name string) bool {
	return name == "FlateDecode" || name == "Fl"
}

// objStmInfo is what the scan needs from an object stream's dictionary.
type objStmInfo struct {
	flate    bool
	n, first int
}

type objStmDictParser struct {
	info            objStmInfo
	seenFilter      bool
	seenDecodeParms bool
}

func (p *objStmDictParser) entry(key string, v pdfValue) error {
	switch key {
	case "N":
		return setObjStmInt(&p.info.n, v, "/N")
	case "First":
		return setObjStmInt(&p.info.first, v, "/First")
	case "F":
		return errPDFObjStm("/F (external data or abbreviated filter)")
	case "Filter":
		return p.setFilter(v)
	case "DecodeParms", "DP":
		return p.setDecodeParms(v)
	}
	return nil
}

func (p *objStmDictParser) setFilter(v pdfValue) error {
	if p.seenFilter {
		return errPDFObjStm("duplicate /Filter")
	}
	p.seenFilter = true
	flate, err := objStmFilter(v)
	p.info.flate = flate
	return err
}

func (p *objStmDictParser) setDecodeParms(v pdfValue) error {
	if p.seenDecodeParms {
		return errPDFObjStm("duplicate /DecodeParms")
	}
	p.seenDecodeParms = true
	return objStmDecodeParms(v)
}

// parseObjStmDict reports whether a stream dictionary (including its "<<" and
// ">>") marks an object stream and, if so, reads /N, /First and the filter.
// Any dictionary that mentions /ObjStm or /First, at any depth, counts as an
// object stream. It must then be well formed, within maxPDFObjStmDictBytes,
// with inline /N and /First, no /F (external data, or pdf.js's abbreviation
// for /Filter), at most one inline FlateDecode filter, no duplicate /Filter or
// /DecodeParms keys, and no predictor; anything else fails closed.
func parseObjStmDict(dict []byte) (bool, objStmInfo, error) {
	body := dict[2 : len(dict)-2]
	if !hasObjStmMarker(body) {
		return false, objStmInfo{}, nil
	}
	if len(body) > maxPDFObjStmDictBytes {
		return true, objStmInfo{}, errPDFObjStm("object stream dictionary too large")
	}
	toks := lexPDFTokens(body)
	if !slices.ContainsFunc(toks, func(t pdfTok) bool { return t.kind == 'n' && isObjStmMarker([]byte(t.val)) }) {
		return false, objStmInfo{}, nil
	}
	p := objStmDictParser{info: objStmInfo{n: -1, first: -1}}
	wellFormed, err := parsePDFDict(toks, p.entry)
	switch {
	case err != nil:
		return true, p.info, err
	case !wellFormed:
		return true, p.info, errPDFObjStm("malformed dictionary")
	case p.info.n < 0 || p.info.first < 0:
		return true, p.info, errPDFObjStm("/N and /First must be inline integers")
	}
	return true, p.info, nil
}

// setObjStmInt stores an inline non-negative integer value, rejecting
// duplicates and indirect or non-integer values.
func setObjStmInt(dst *int, v pdfValue, key string) error {
	n, ok := pdfInt(v)
	if !ok || *dst >= 0 {
		return errPDFObjStm(key + " must be a single inline integer")
	}
	*dst = n
	return nil
}

// pdfInt parses a non-negative inline integer value.
func pdfInt(v pdfValue) (int, bool) {
	if v.kind != 'r' || v.val == "" || v.val[0] < '0' || v.val[0] > '9' {
		return 0, false
	}
	n, err := strconv.Atoi(v.val)
	return n, err == nil
}

// objStmFilter accepts no filter (null or an empty array) or exactly one
// inline FlateDecode name, and fails closed on indirect, unknown or chained
// filters.
func objStmFilter(v pdfValue) (bool, error) {
	switch {
	case v.kind == 'r' && v.val == "null", v.kind == '[' && len(v.sub) == 0:
		return false, nil
	case v.kind == 'n' && isFlateName(v.val),
		v.kind == '[' && len(v.sub) == 1 && v.sub[0].kind == 'n' && isFlateName(v.sub[0].val):
		return true, nil
	}
	return false, errPDFObjStm("only a single inline /FlateDecode filter can be inspected")
}

// objStmDecodeParms accepts null or an inline dictionary whose /Predictor, if
// any, is an inline integer of at most 1 (no prediction).
func objStmDecodeParms(v pdfValue) error {
	if v.kind == 'r' && v.val == "null" {
		return nil
	}
	errParms := errPDFObjStm("decode parameters must be inline and predictor-free")
	if v.kind != '<' {
		return errParms
	}
	wellFormed, err := parsePDFDict(v.sub, func(key string, pv pdfValue) error {
		if p, ok := pdfInt(pv); key == "Predictor" && (!ok || p > 1) {
			return errParms
		}
		return nil
	})
	if !wellFormed {
		return errParms
	}
	return err
}

// objStmScanner walks a PDF once, front to back, and inspects every object
// stream it finds. It tokenizes object syntax (respecting comments, literal
// strings and hex strings), skips other stream data up to the first endstream
// keyword, and inflates object streams in place with one reused zlib reader.
type objStmScanner struct {
	data          []byte
	budget        int64
	encrypted     bool
	streams       int
	skippedObj    bool
	skippedMarker bool
	br            bytes.Reader
	zr            io.ReadCloser
	out           bytes.Buffer
}

// skipped checks a region that the tokenizer does not parse (a string,
// comment, hex string or stream data). A reader parses objects from the
// "N G obj" positions in the xref table, and from anywhere outside such a
// region it tokenizes exactly as this scan does. A hidden object stream can be
// split across multiple skipped regions (for example via a "% ) /B (" comment
// bridge), so skippedObj and skippedMarker accumulate across the entire scan
// and fail closed as soon as both have appeared in skipped regions.
func (s *objStmScanner) skipped(region []byte) error {
	if !s.skippedMarker {
		s.skippedMarker = hasObjStmMarker(region)
	}
	if !s.skippedObj {
		s.skippedObj = hasPDFObjKeyword(region)
	}
	if s.skippedObj && s.skippedMarker {
		return errPDFObjStm("object stream hidden in a string, comment or stream data")
	}
	return nil
}

// findPDFActiveNameInObjectStreams inflates every object stream, where PDF
// 1.5+ files keep most of their objects, and scans the result for
// active-content names. Inflated bytes are capped at budget across all
// streams, and at most maxPDFObjectStreams streams are inspected. It fails
// closed on anything it cannot inspect: unknown, indirect or chained filters,
// predictors, external data, truncated or corrupt zlib data, object streams in
// an encrypted PDF, object offsets that point inside a string or comment, and
// object-stream names in strings, comments or other stream data.
func findPDFActiveNameInObjectStreams(data []byte, budget int64) (string, error) {
	var marker, encrypted bool
	pdfRawNames(data, func(name []byte) bool {
		marker = marker || isObjStmMarker(name)
		encrypted = encrypted || string(name) == "Encrypt"
		return false
	})
	if !marker {
		return "", nil // no reader can find an object stream without one of these names
	}
	s := objStmScanner{data: data, budget: budget, encrypted: encrypted}
	defer func() {
		if s.zr != nil {
			_ = s.zr.Close()
		}
	}()
	return s.run()
}

// pdfDicts tracks open "<<" dictionaries, the one that closed last, and
// nested "[" array depth.
type pdfDicts struct {
	open       []int
	arrayDepth int
	start, end int
	justClosed bool
}

func (d *pdfDicts) push(i int) error {
	if len(d.open) == maxPDFDictDepth {
		return errPDFObjStm("dictionaries nested too deeply")
	}
	d.open = append(d.open, i)
	return nil
}

func (d *pdfDicts) pop(end int) {
	if len(d.open) > 0 {
		d.start, d.end, d.justClosed = d.open[len(d.open)-1], end, true
		d.open = d.open[:len(d.open)-1]
	}
}

func (d *pdfDicts) pushArray() error {
	if d.arrayDepth == maxPDFDictDepth {
		return errPDFObjStm("arrays nested too deeply")
	}
	d.arrayDepth++
	return nil
}

func (d *pdfDicts) popArray() {
	if d.arrayDepth > 0 {
		d.arrayDepth--
	}
}

func (d *pdfDicts) step(kind byte, i, end int) error {
	switch kind {
	case tokDictOpen:
		return d.push(i)
	case tokDictClose:
		d.pop(end)
	case '[':
		return d.pushArray()
	case ']':
		d.popArray()
	}
	return nil
}

func (d *pdfDicts) reset() {
	d.open = d.open[:0]
	d.arrayDepth = 0
}

// space skips whitespace and comments from i, checking each comment, and
// returns the start of the next token (or len(data)).
func (s *objStmScanner) space(i int) (int, error) {
	for i < len(s.data) {
		switch {
		case isPDFWhitespace(s.data[i]):
			i++
		case s.data[i] == '%':
			e := skipPDFComment(s.data, i)
			if err := s.skipped(s.data[i:e]); err != nil {
				return 0, err
			}
			i = e
		default:
			return i, nil
		}
	}
	return i, nil
}

// run tokenizes the whole file in one forward pass.
func (s *objStmScanner) run() (string, error) {
	var dicts pdfDicts
	var buf [maxPDFNameLen]byte
	for pos := 0; ; {
		i, err := s.space(pos)
		if err != nil || i == len(s.data) {
			return "", err
		}
		kind, end, _ := nextPDFToken(s.data, i, &buf)
		afterDict := dicts.justClosed
		dicts.justClosed = false
		switch kind {
		case tokOpen:
			return "", s.skipped(s.data[i:])
		case tokString:
			err = s.skipped(s.data[i:end])
		case tokDictOpen, tokDictClose, '[', ']':
			err = dicts.step(kind, i, end)
		case tokRegular:
			if bytes.Equal(s.data[i:end], pdfStreamKeyword) {
				var name string
				if end, name, err = s.stream(dicts, afterDict, end); name != "" {
					return name, nil
				}
				// A stream ends its object, so no dictionary or array stays open
				// across it; clearing them also keeps every dictionary re-parse linear.
				dicts.reset()
			}
		}
		if err != nil {
			return "", err
		}
		pos = end
	}
}

// stream handles the stream whose keyword ends at kwEnd and returns where
// tokenizing resumes. The keyword must directly follow a dictionary.
func (s *objStmScanner) stream(dicts pdfDicts, afterDict bool, kwEnd int) (next int, name string, err error) {
	if !afterDict {
		return 0, "", errPDFObjStm("stream keyword without a dictionary")
	}
	start := kwEnd
	if start < len(s.data) && s.data[start] == '\r' {
		start++
	}
	if start < len(s.data) && s.data[start] == '\n' {
		start++
	}
	isObjStm, info, err := parseObjStmDict(s.data[dicts.start:dicts.end])
	if err != nil {
		return 0, "", err
	}
	if !isObjStm {
		body, after := streamBody(s.data, start)
		return after, "", s.skipped(body)
	}
	s.streams++
	if s.streams > maxPDFObjectStreams {
		return 0, "", fmt.Errorf("%w: PDF has more than %d object streams", ErrZipBomb, maxPDFObjectStreams)
	}
	if s.encrypted {
		return 0, "", errPDFObjStm("object streams in an encrypted PDF")
	}
	if !info.flate {
		body, after := streamBody(s.data, start)
		if skipErr := s.skipped(body); skipErr != nil {
			return 0, "", skipErr
		}
		name, err = scanObjStmContent(body, info.n, info.first)
		return after, name, err
	}
	return s.flateObjStm(info, start)
}

// flateObjStm inflates and scans a FlateDecode object stream whose data
// starts at start.
func (s *objStmScanner) flateObjStm(info objStmInfo, start int) (next int, name string, err error) {
	for start < len(s.data) && isPDFWhitespace(s.data[start]) {
		start++ // a zlib header never starts with whitespace
	}
	content, consumed, err := s.inflate(s.data[start:])
	if err != nil {
		return 0, "", err
	}
	span := s.data[start : start+consumed]
	if bytes.Contains(span, pdfEndstreamKeyword) {
		return 0, "", errPDFObjStm("endstream keyword inside compressed data")
	}
	if skipErr := s.skipped(span); skipErr != nil {
		return 0, "", skipErr
	}
	name, err = scanObjStmContent(content, info.n, info.first)
	return start + consumed, name, err
}

// streamBody returns the bytes from start up to the first endstream keyword
// (or EOF) and the index just past that keyword. Stopping at the first
// endstream means no reader can see stream data end earlier than this scan.
func streamBody(data []byte, start int) (body []byte, next int) {
	end := bytes.Index(data[start:], pdfEndstreamKeyword)
	if end < 0 {
		return data[start:], len(data)
	}
	return data[start : start+end], start + end + len(pdfEndstreamKeyword)
}

// inflate decompresses one zlib stream from the front of body with the
// reused reader. zlib stops at its own Adler-32 trailer, so no endstream
// search is needed; consumed is how many bytes of body the stream used. Any
// inflate error, a truncated stream included, fails closed.
func (s *objStmScanner) inflate(body []byte) (out []byte, consumed int, err error) {
	s.br.Reset(body)
	if s.zr == nil {
		s.zr, err = zlib.NewReader(&s.br)
	} else {
		err = s.zr.(zlib.Resetter).Reset(&s.br, nil)
	}
	if err != nil {
		return nil, 0, errPDFObjStm("data is not zlib")
	}
	limit := s.budget
	if limit < math.MaxInt64 {
		limit++
	}
	s.out.Reset()
	_, err = s.out.ReadFrom(io.LimitReader(s.zr, limit))
	if int64(s.out.Len()) > s.budget {
		return nil, 0, fmt.Errorf("%w: PDF object streams inflate beyond the uncompressed byte budget", ErrZipBomb)
	}
	if err != nil {
		return nil, 0, errPDFObjStm("zlib data is truncated or corrupt")
	}
	s.budget -= int64(s.out.Len())
	return s.out.Bytes(), len(body) - s.br.Len(), nil
}

// offsetCursor walks ascending object offsets alongside a forward scan.
type offsetCursor struct {
	targets []int
	t       int
}

// inside reports whether an object offset falls strictly between s and e.
func (c *offsetCursor) inside(s, e int) bool {
	for c.t < len(c.targets) && c.targets[c.t] <= s {
		c.t++
	}
	return c.t < len(c.targets) && c.targets[c.t] < e
}

// pdfHexEnd returns the index of the last byte of the "<<" or hex string that
// starts at b[i], or false for a hex string that never closes or holds
// anything but hex digits and whitespace.
func pdfHexEnd(b []byte, i int) (int, bool) {
	if i+1 < len(b) && b[i+1] == '<' {
		return i + 1, true
	}
	e := bytes.IndexByte(b[i:], '>')
	if e < 0 || !isPDFHex(b[i+1:i+e]) {
		return 0, false
	}
	return i + e, true // an offset inside hex digits cannot start a string, comment or name
}

// scanObjStmContent scans an object stream's decoded content for active names.
// A reader parses each object from the offset in the stream's header, so every
// offset must land where this front-to-back scan is outside any string or
// comment; otherwise the reader could see names that the scan skipped. Content
// that is not valid object syntax is scanned raw from that point on.
func scanObjStmContent(content []byte, n, first int) (string, error) {
	targets, err := objStmOffsets(content, n, first)
	if err != nil {
		return "", err
	}
	offsets := offsetCursor{targets: targets}
	errOffset := errPDFObjStm("object offset points inside a string or comment")
	var name [maxPDFNameLen]byte
	for i := 0; i < len(content); i++ {
		switch content[i] {
		case '%':
			e := skipPDFComment(content, i)
			if offsets.inside(i, e) {
				return "", errOffset
			}
			i = e
		case '(':
			e, closed := skipPDFString(content, i)
			if !closed {
				return findPDFActiveNameRaw(content[i:]), nil
			}
			if offsets.inside(i, e) {
				return "", errOffset
			}
			i = e
		case '<':
			e, ok := pdfHexEnd(content, i)
			if !ok {
				return findPDFActiveNameRaw(content[i:]), nil
			}
			i = e
		case '/':
			n, end, _ := scanPDFName(content, i+1, &name)
			if _, active := pdfActiveNames[string(name[:n])]; active {
				return string(name[:n]), nil
			}
			i = end - 1
		}
	}
	return "", nil
}

// objStmOffsets reads the n "object-number offset" pairs before first and
// returns the absolute object offsets in ascending order.
func objStmOffsets(content []byte, n, first int) ([]int, error) {
	errHeader := errPDFObjStm("invalid object stream header")
	if first > len(content) || n > first {
		return nil, errHeader // each pair needs at least two header bytes per number
	}
	header := content[:first]
	var targets []int
	for i, pos := 0, 0; i < 2*n; i++ {
		for pos < len(header) && isPDFWhitespace(header[pos]) {
			pos++
		}
		end := pos
		for end < len(header) && header[end] >= '0' && header[end] <= '9' {
			end++
		}
		v, err := strconv.Atoi(string(header[pos:end]))
		if err != nil || (end < len(header) && !isPDFWhitespace(header[end])) {
			return nil, errHeader
		}
		if i%2 == 1 {
			if v > len(content)-first {
				return nil, errHeader
			}
			targets = append(targets, first+v)
		}
		pos = end
	}
	slices.Sort(targets)
	return targets, nil
}

// isPDFHex reports whether b is a valid hex string body (hex digits and
// whitespace only).
func isPDFHex(b []byte) bool {
	for _, c := range b {
		if _, ok := hexVal(c); !ok && !isPDFWhitespace(c) {
			return false
		}
	}
	return true
}

func isPDFWhitespace(c byte) bool {
	switch c {
	case 0, '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}
