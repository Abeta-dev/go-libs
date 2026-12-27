// SPDX-License-Identifier: MIT

package fileguard

import "fmt"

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

// maxPDFNameLen bounds a scanned name token; longer names cannot match pdfActiveNames.
const maxPDFNameLen = 32

// findPDFActiveName scans raw PDF bytes for a name object in pdfActiveNames,
// decoding #xx hex escapes (so "/J#61vaScript" matches "/JavaScript"). It returns
// the first match, or "" when none is found. Names inside compressed object streams
// are not visible to this byte-level scan.
func findPDFActiveName(data []byte) string {
	var name [maxPDFNameLen]byte
	for i := 0; i < len(data); i++ {
		if data[i] != '/' {
			continue
		}
		n, j, ok := 0, i+1, true
		for ; j < len(data) && !isPDFDelimiter(data[j]); j++ {
			c := data[j]
			if c == '#' && j+2 < len(data) {
				hi, okHi := hexVal(data[j+1])
				lo, okLo := hexVal(data[j+2])
				if okHi && okLo {
					c = hi<<4 | lo
					j += 2
				}
			}
			if n == maxPDFNameLen {
				ok = false
				continue
			}
			name[n] = c
			n++
		}
		if ok && n > 0 {
			if _, active := pdfActiveNames[string(name[:n])]; active {
				return string(name[:n])
			}
		}
		i = j - 1
	}
	return ""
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
	return nil
}
