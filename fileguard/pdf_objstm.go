// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
)

var (
	pdfStreamKeyword    = []byte("stream")
	pdfEndstreamKeyword = []byte("endstream")
)

// pdfFilterNames are the standard stream filters (ISO 32000-1 7.4) and their
// inline abbreviations.
var pdfFilterNames = map[string]struct{}{
	"FlateDecode": {}, "Fl": {},
	"LZWDecode": {}, "LZW": {},
	"ASCII85Decode": {}, "A85": {},
	"ASCIIHexDecode": {}, "AHx": {},
	"RunLengthDecode": {}, "RL": {},
	"CCITTFaxDecode": {}, "CCF": {},
	"DCTDecode": {}, "DCT": {},
	"JBIG2Decode": {}, "JPXDecode": {}, "Crypt": {},
}

// pdfDictNames returns the decoded names that appear in a PDF dictionary.
func pdfDictNames(dict []byte) map[string]struct{} {
	names := make(map[string]struct{})
	var buf [maxPDFNameLen]byte
	for i := 0; i < len(dict); i++ {
		if dict[i] != '/' {
			continue
		}
		n, end, ok := scanPDFName(dict, i+1, &buf)
		if ok && n > 0 {
			names[string(buf[:n])] = struct{}{}
		}
		i = end - 1
	}
	return names
}

// pdfStreamDict returns the dictionary that ends just before the stream keyword
// at kw, or nil when the keyword is not preceded by a dictionary.
func pdfStreamDict(data []byte, kw int) []byte {
	end := kw
	for end > 0 && isPDFWhitespace(data[end-1]) {
		end--
	}
	if end < 2 || data[end-1] != '>' || data[end-2] != '>' {
		return nil
	}
	depth := 0
	for i := end - 1; i > 0; i-- {
		switch {
		case data[i] == '>' && data[i-1] == '>':
			depth++
			i--
		case data[i] == '<' && data[i-1] == '<':
			depth--
			i--
			if depth == 0 {
				return data[i:end]
			}
		}
	}
	return nil
}

func isPDFWhitespace(c byte) bool {
	switch c {
	case 0, '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}

// pdfStreamBody returns the raw bytes between the end-of-line after the stream
// keyword at kw and the next endstream keyword (or EOF).
func pdfStreamBody(data []byte, kw int) []byte {
	start := kw + len(pdfStreamKeyword)
	if start < len(data) && data[start] == '\r' {
		start++
	}
	if start < len(data) && data[start] == '\n' {
		start++
	}
	end := bytes.Index(data[start:], pdfEndstreamKeyword)
	if end < 0 {
		return data[start:]
	}
	return data[start : start+end]
}

// objStmFilter reports whether a stream dictionary is a /Type /ObjStm object
// stream and, if so, whether it is FlateDecode-compressed. It returns an
// error for an object stream that this scan cannot decode.
func objStmFilter(names map[string]struct{}) (isObjStm, flate bool, err error) {
	if _, ok := names["ObjStm"]; !ok {
		return false, false, nil
	}
	filters := 0
	for name := range names {
		if _, isFilter := pdfFilterNames[name]; isFilter {
			filters++
			flate = flate || name == "FlateDecode" || name == "Fl"
		}
	}
	if filters == 0 {
		return true, false, nil // uncompressed: already covered by the raw scan
	}
	_, predictor := names["Predictor"]
	if filters != 1 || !flate || predictor {
		return true, false, fmt.Errorf("%w: PDF object stream uses filters that cannot be inspected", ErrUnsafeContent)
	}
	return true, true, nil
}

// inflatePDFStream inflates a zlib stream body, failing once more than budget
// bytes come out.
func inflatePDFStream(body []byte, budget int64) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: PDF object stream cannot be inflated", ErrUnsafeContent)
	}
	inflated, err := io.ReadAll(io.LimitReader(zr, budget+1))
	_ = zr.Close()
	if int64(len(inflated)) > budget {
		return nil, fmt.Errorf("%w: PDF object streams inflate beyond %d bytes", ErrZipBomb, budget)
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("%w: PDF object stream cannot be inflated", ErrUnsafeContent)
	}
	return inflated, nil
}

// findPDFActiveNameInObjectStreams inflates every FlateDecode object stream
// (/Type /ObjStm), where PDF 1.5+ files keep most of their objects, and scans
// the result for active-content names. Inflated bytes are capped at budget
// across all streams. An object stream that cannot be inflated, or that uses a
// filter or predictor this scan cannot undo, fails closed.
func findPDFActiveNameInObjectStreams(data []byte, budget int64) (string, error) {
	for off := 0; ; {
		i := bytes.Index(data[off:], pdfStreamKeyword)
		if i < 0 {
			return "", nil
		}
		kw := off + i
		off = kw + len(pdfStreamKeyword)
		if kw >= 3 && string(data[kw-3:kw]) == "end" {
			continue
		}
		dict := pdfStreamDict(data, kw)
		if dict == nil {
			continue
		}
		isObjStm, flate, err := objStmFilter(pdfDictNames(dict))
		if err != nil {
			return "", err
		}
		if !isObjStm || !flate {
			continue
		}
		inflated, err := inflatePDFStream(pdfStreamBody(data, kw), budget)
		if err != nil {
			return "", err
		}
		budget -= int64(len(inflated))
		if name := findPDFActiveName(inflated); name != "" {
			return name, nil
		}
	}
}
