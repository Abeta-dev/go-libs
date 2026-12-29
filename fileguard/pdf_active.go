// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"fmt"
)

// pdfActiveNames are PDF name objects that introduce executable or externally
// loaded content: JavaScript actions, launch actions, embedded files, rich media
// (Flash/3D), XFA forms, and form submission/import actions. Actions such as
// /OpenAction or /AA are only triggers; the dangerous ones they point to carry
// one of these names (for example "/S /JavaScript" or "/S /Launch").
var pdfActiveNames = map[string]struct{}{
	"JavaScript":    {},
	"JS":            {},
	"Launch":        {},
	"EmbeddedFile":  {},
	"EmbeddedFiles": {},
	"RichMedia":     {},
	"XFA":           {},
	"SubmitForm":    {},
	"ImportData":    {},
	"GoToE":         {},
}

var pdfEndobjKeyword = []byte("endobj")

// maxPDFNameLen bounds a scanned name token; longer names cannot match pdfActiveNames.
const maxPDFNameLen = 32

// skipPDFComment advances past a '%' comment through the line ending (ISO 32000-1 7.2.3).
func skipPDFComment(data []byte, start int) int {
	i := start + 1
	for i < len(data) && data[i] != '\n' && data[i] != '\r' {
		i++
	}
	return i
}

// skipPDFString advances past a balanced PDF literal string '(' ... ')' handling backslash
// escapes and nested parentheses (ISO 32000-1 7.3.4.2). If the string is unclosed before EOF,
// it returns (start, false) so the caller fails closed and scans inside it.
func skipPDFString(data []byte, start int) (int, bool) {
	depth := 1
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++ // skip escaped byte (including \\, \(, \))
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return start, false
}

// scanPDFName decodes a PDF name token starting at data[start] (immediately after '/')
// into buf, handling #xx hex escapes. It returns the decoded byte length, the index of
// the first delimiter (or len(data)), and ok=false when the token exceeds maxPDFNameLen.
func scanPDFName(data []byte, start int, buf *[maxPDFNameLen]byte) (n, end int, ok bool) {
	ok = true
	end = start
	for ; end < len(data) && !isPDFDelimiter(data[end]); end++ {
		c := data[end]
		if c == '#' && end+2 < len(data) {
			if hi, okHi := hexVal(data[end+1]); okHi {
				if lo, okLo := hexVal(data[end+2]); okLo {
					c = hi<<4 | lo
					end += 2
				}
			}
		}
		if n == maxPDFNameLen {
			ok = false
			continue
		}
		buf[n] = c
		n++
	}
	return n, end, ok
}

// findPDFActiveName scans raw PDF bytes for a name object in pdfActiveNames,
// decoding #xx hex escapes (so "/J#61vaScript" matches "/JavaScript"). Comments and
// balanced literal strings "(...)" are skipped so ordinary text or URLs such as
// "(https://example.com/Web/JavaScript)" do not false-positive. A '(' that does not
// close before the next endobj or endstream keyword (or EOF) fails closed: the
// bytes up to that keyword are scanned raw, strings and comments included, and the
// scan resumes there. Bounding strings that way keeps the scan linear; retrying
// every later '(' to the end of the input was quadratic. Compressed object
// streams are inflated and scanned separately by findPDFActiveNameInObjectStreams.
func findPDFActiveName(data []byte) string {
	var name [maxPDFNameLen]byte
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '%':
			i = skipPDFComment(data, i)
			continue
		case '(':
			end, closed := skipPDFStringInObject(data, i)
			if !closed {
				if found := findPDFActiveNameRaw(data[i+1 : end]); found != "" {
					return found
				}
				end--
			}
			i = end
			continue
		case '/':
		default:
			continue
		}
		n, end, ok := scanPDFName(data, i+1, &name)
		if ok && n > 0 {
			if _, active := pdfActiveNames[string(name[:n])]; active {
				return string(name[:n])
			}
		}
		i = end - 1
	}
	return ""
}

// skipPDFStringInObject is skipPDFString bounded by the object it starts in: a
// literal string that reaches an endobj or endstream keyword (or EOF) before it
// closes is unclosed, and end is that keyword's index (or len(data)).
func skipPDFStringInObject(data []byte, start int) (end int, closed bool) {
	depth := 1
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i, true
			}
		case 'e':
			if bytes.HasPrefix(data[i:], pdfEndobjKeyword) || bytes.HasPrefix(data[i:], pdfEndstreamKeyword) {
				return i, false
			}
		}
	}
	return len(data), false
}

// findPDFActiveNameRaw returns the first active name in data without skipping
// strings or comments.
func findPDFActiveNameRaw(data []byte) string {
	found := ""
	pdfRawNames(data, func(name []byte) bool {
		if _, active := pdfActiveNames[string(name)]; active {
			found = string(name)
		}
		return found != ""
	})
	return found
}

// isPDFDelimiter reports whether c ends a PDF name token (whitespace or delimiter, ISO 32000-1 7.2.2).
func isPDFDelimiter(c byte) bool {
	switch c {
	case 0, '\t', '\n', '\f', '\r', ' ', '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func checkPDFActiveContent(data []byte, cfg config) error {
	if cfg.allowPDFActiveContent {
		return nil
	}
	if name := findPDFActiveName(data); name != "" {
		return fmt.Errorf("%w: PDF active content /%s", ErrUnsafeContent, name)
	}
	name, err := findPDFActiveNameInObjectStreams(data, maxArchiveUncompressedBudget(int64(len(data)), cfg))
	if err != nil {
		return err
	}
	if name != "" {
		return fmt.Errorf("%w: PDF active content /%s in an object stream", ErrUnsafeContent, name)
	}
	return nil
}
