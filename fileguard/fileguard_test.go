// SPDX-License-Identifier: MIT

package fileguard_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/fileguard"
)

type zipEntry struct {
	name    string
	content []byte
}

func buildZipEntries(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.Create(entry.name)
		if err != nil {
			t.Fatalf("zip create %q: %v", entry.name, err)
		}
		if _, err := w.Write(entry.content); err != nil {
			t.Fatalf("zip write %q: %v", entry.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	entries := make([]zipEntry, 0, len(files))
	for name, content := range files {
		entries = append(entries, zipEntry{name: name, content: content})
	}
	return buildZipEntries(t, entries)
}

func TestVerify_ValidPayloadsAndMagicSniffing(t *testing.T) {
	t.Parallel()

	pngBytes := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 16)...)
	jpegBytes := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 16)...)
	gif87Bytes := append([]byte("GIF87a"), make([]byte, 10)...)
	gif89Bytes := append([]byte("GIF89a"), make([]byte, 10)...)
	webpBytes := append([]byte("RIFF\x24\x00\x00\x00WEBP"), make([]byte, 16)...)
	pdfBytes := []byte("%PDF-1.7\n%clean pdf payload\n")
	plainText := []byte("Hello, enterprise upload!\nLine 2.")
	binaryTailText := append(bytes.Repeat([]byte("a"), 600), 0x00)
	octetBytes := []byte{0x00, 0x01, 0x02, 0x03, 0x04}

	cases := []struct {
		name     string
		data     []byte
		declared string
		wantMIME string
	}{
		{"png", pngBytes, "image/png; charset=binary", "image/png"},
		{"jpeg", jpegBytes, "image/jpeg", "image/jpeg"},
		{"gif87", gif87Bytes, "image/gif", "image/gif"},
		{"gif89", gif89Bytes, "image/gif", "image/gif"},
		{"webp", webpBytes, "image/webp", "image/webp"},
		{"pdf", pdfBytes, "application/pdf", "application/pdf"},
		{"text", plainText, "text/plain; charset=utf-8", "text/plain"},
		{"text_with_late_nul", binaryTailText, "application/octet-stream", "application/octet-stream"},
		{"octet_stream", octetBytes, "", "application/octet-stream"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := fileguard.Verify(tc.data, tc.declared, nil)
			if err != nil {
				t.Fatalf("Verify(%s) unexpected error: %v", tc.name, err)
			}
			if res.DetectedMIME != tc.wantMIME {
				t.Fatalf("DetectedMIME = %q, want %q", res.DetectedMIME, tc.wantMIME)
			}
			if res.Size != int64(len(tc.data)) {
				t.Fatalf("Size = %d, want %d", res.Size, len(tc.data))
			}
		})
	}
}

func TestVerify_ActiveContentMasqueradeAndLimits(t *testing.T) {
	t.Parallel()

	if _, err := fileguard.Verify(nil, "image/png"); !errors.Is(err, fileguard.ErrEmptyPayload) {
		t.Fatalf("empty payload err = %v, want ErrEmptyPayload", err)
	}

	if _, err := fileguard.Verify([]byte("hello"), "text/plain", fileguard.WithMaxPayloadBytes(4), fileguard.WithMaxPayloadBytes(-1)); !errors.Is(err, fileguard.ErrPayloadTooLarge) {
		t.Fatalf("oversized err = %v, want ErrPayloadTooLarge", err)
	}

	if _, err := fileguard.Verify([]byte("plain"), "image/svg+xml"); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("svg declared err = %v, want ErrUnsafeContent", err)
	}

	// Active markup masquerading as PNG / text (including UTF-8 BOM, >4KiB leading padding, and extra XSS tags).
	masquerades := [][]byte{
		[]byte("\xEF\xBB\xBF<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"),
		[]byte("<!DOCTYPE html><html><body>hi</body></html>"),
		[]byte("<?xml version=\"1.0\"?><root/>"),
		append([]byte("<script>alert(1)</script>"), bytes.Repeat([]byte("x"), 5000)...),
		// >4 KiB padding BEFORE active markup must NOT bypass active-content scanning.
		append(bytes.Repeat([]byte(" "), 5000), []byte("<script>alert(1)</script>")...),
		append(bytes.Repeat([]byte("a"), 5000), []byte("<body onload=alert(1)>")...),
		[]byte("click vbscript:msgbox(1)"),
		[]byte("open data:text/html;base64,PHNjcmlwdD4="),
		// Trigger http.DetectContentType("text/html") without hitting activeMarkupTokens.
		[]byte("<p>hidden html fragment</p>"),
	}
	for i, payload := range masquerades {
		if _, err := fileguard.Verify(payload, "image/png"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("masquerade[%d] err = %v, want ErrUnsafeContent", i, err)
		}
	}

	// Nil *Verifier behaves safely like New() instead of panicking.
	var nilVerifier *fileguard.Verifier
	if res, err := nilVerifier.Verify([]byte("hello"), "text/plain"); err != nil || res.DetectedMIME != "text/plain" {
		t.Fatalf("nilVerifier.Verify = (%+v, %v), want text/plain", res, err)
	}

	// MIME mismatch & allowlist checks.
	pdfBytes := []byte("%PDF-1.7\nbody")
	if _, err := fileguard.Verify(pdfBytes, "image/png"); !errors.Is(err, fileguard.ErrMIMEMismatch) {
		t.Fatalf("mismatch err = %v, want ErrMIMEMismatch", err)
	}
	res, err := fileguard.Verify(pdfBytes, "image/png", fileguard.WithRequireDeclaredMatch(false))
	if err != nil || res.DetectedMIME != "application/pdf" {
		t.Fatalf("WithRequireDeclaredMatch(false) = (%+v, %v), want pdf", res, err)
	}
	if _, err := fileguard.Verify(pdfBytes, "application/pdf", fileguard.WithAllowedMIMEs("image/png", "  ")); !errors.Is(err, fileguard.ErrUnsupportedType) {
		t.Fatalf("disallowed MIME err = %v, want ErrUnsupportedType", err)
	}
	if _, err := fileguard.Verify(pdfBytes, "application/pdf", fileguard.WithAllowedMIMEs("application/pdf")); err != nil {
		t.Fatalf("allowed MIME unexpected err = %v", err)
	}
}

func TestVerify_ArchivesOOXMLMacrosZipSlipAndZipBombs(t *testing.T) {
	t.Parallel()

	// Plain ZIP & x-zip-compressed compatibility.
	plainZip := buildZip(t, map[string][]byte{"notes.txt": []byte("hello zip")})
	res, err := fileguard.Verify(plainZip, "application/x-zip-compressed")
	if err != nil || res.DetectedMIME != "application/zip" || res.ArchiveEntries != 1 || res.UncompressedBytes != 9 {
		t.Fatalf("plainZip = (%+v, %v)", res, err)
	}

	// OOXML DOCX / XLSX / PPTX + unknown Content_Types zip.
	ooxmlCases := []struct {
		name     string
		files    map[string][]byte
		declared string
		wantMIME string
	}{
		{
			"docx",
			map[string][]byte{"[Content_Types].xml": []byte("<Types/>"), "word/document.xml": []byte("<w:doc/>")},
			"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
			"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		},
		{
			"docx_as_zip",
			map[string][]byte{"[Content_Types].xml": []byte("<Types/>"), "word/document.xml": []byte("<w:doc/>")},
			"application/zip",
			"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		},
		{
			"xlsx",
			map[string][]byte{"[Content_Types].xml": []byte("<Types/>"), "xl/workbook.xml": []byte("<workbook/>")},
			"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		},
		{
			"pptx",
			map[string][]byte{"[Content_Types].xml": []byte("<Types/>"), "ppt/presentation.xml": []byte("<p:presentation/>")},
			"application/vnd.openxmlformats-officedocument.presentationml.presentation",
			"application/vnd.openxmlformats-officedocument.presentationml.presentation",
		},
		{
			"content_types_only",
			map[string][]byte{"[Content_Types].xml": []byte("<Types/>"), "other/file.xml": []byte("<x/>")},
			"application/zip",
			"application/zip",
		},
	}
	for _, tc := range ooxmlCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			z := buildZip(t, tc.files)
			r, err := fileguard.Verify(z, tc.declared)
			if err != nil {
				t.Fatalf("Verify(%s) err = %v", tc.name, err)
			}
			if r.DetectedMIME != tc.wantMIME {
				t.Fatalf("DetectedMIME = %q, want %q", r.DetectedMIME, tc.wantMIME)
			}
		})
	}

	// Invalid ZIP magic -> ErrUnsafeContent.
	if _, err := fileguard.Verify([]byte("PK\x03\x04corrupt-zip-data"), "application/zip"); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("corrupt zip err = %v, want ErrUnsafeContent", err)
	}

	// Entry count limit -> ErrZipBomb.
	threeZip := buildZip(t, map[string][]byte{"a.txt": []byte("1"), "b.txt": []byte("2"), "c.txt": []byte("3")})
	if _, err := fileguard.Verify(threeZip, "application/zip", fileguard.WithMaxZipEntries(2), fileguard.WithMaxZipEntries(0)); !errors.Is(err, fileguard.ErrZipBomb) {
		t.Fatalf("entry limit err = %v, want ErrZipBomb", err)
	}

	// Path traversal / ZipSlip entries -> ErrPathTraversal.
	for _, badPath := range []string{"", `dir\evil.txt`, "/etc/passwd", "C:evil.txt", "a/../b.txt", "../escape.txt"} {
		z := buildZip(t, map[string][]byte{badPath: []byte("x")})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrPathTraversal) {
			t.Fatalf("path %q err = %v, want ErrPathTraversal", badPath, err)
		}
	}

	// Macro / ActiveX / executable / XLM dialogsheet rejection -> ErrMacroDetected, bypassed when WithAllowMacros(true).
	for _, badEntry := range []string{
		"word/vbaProject.bin",
		"word/vbaProjectSignature.bin",
		"activeX/control1.bin",
		"word/activeX/a.xml",
		"embeddings/oleObject1.bin",
		"xl/macrosheets/s.xml",
		"xl/dialogsheets/d.xml",
		"bin/run.exe",
	} {
		z := buildZip(t, map[string][]byte{badEntry: []byte("payload")})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrMacroDetected) {
			t.Fatalf("macro %q err = %v, want ErrMacroDetected", badEntry, err)
		}
		if _, err := fileguard.Verify(z, "application/zip", fileguard.WithAllowMacros(true)); err != nil {
			t.Fatalf("WithAllowMacros(true) for %q err = %v", badEntry, err)
		}
	}

	// ZIP symlink entry (ZipSymlink traversal) -> ErrPathTraversal.
	var symBuf bytes.Buffer
	symZW := zip.NewWriter(&symBuf)
	symFH := &zip.FileHeader{Name: "docs/link.txt", Method: zip.Store}
	symFH.SetMode(fs.ModeSymlink | 0o777)
	sw, err := symZW.CreateHeader(symFH)
	if err != nil {
		t.Fatalf("symlink CreateHeader: %v", err)
	}
	_, _ = sw.Write([]byte("/etc/passwd"))
	if err := symZW.Close(); err != nil {
		t.Fatalf("symlink Close: %v", err)
	}
	if _, err := fileguard.Verify(symBuf.Bytes(), "application/zip"); !errors.Is(err, fileguard.ErrPathTraversal) {
		t.Fatalf("symlink zip err = %v, want ErrPathTraversal", err)
	}

	// Uncompressed byte cap -> ErrZipBomb.
	bigZip := buildZip(t, map[string][]byte{"data.txt": bytes.Repeat([]byte("A"), 2048)})
	if _, err := fileguard.Verify(bigZip, "application/zip", fileguard.WithMaxUncompressedBytes(1024), fileguard.WithMaxUncompressedBytes(-5)); !errors.Is(err, fileguard.ErrZipBomb) {
		t.Fatalf("uncompressed cap err = %v, want ErrZipBomb", err)
	}

	// Compression ratio cap (+Inf and NaN are ignored, never disabling enforcement) -> ErrZipBomb.
	zeroBomb := buildZip(t, map[string][]byte{"zeros.bin": make([]byte, 32<<10)})
	if _, err := fileguard.Verify(
		zeroBomb,
		"application/zip",
		fileguard.WithMaxCompressionRatio(10.0),
		fileguard.WithMaxCompressionRatio(0),
		fileguard.WithMaxCompressionRatio(math.Inf(1)),
		fileguard.WithMaxCompressionRatio(math.NaN()),
	); !errors.Is(err, fileguard.ErrZipBomb) {
		t.Fatalf("compression ratio err = %v, want ErrZipBomb", err)
	}
}

func TestVerify_CraftedZipHeaderSpoofAndCorruptEntries(t *testing.T) {
	t.Parallel()

	// 1. Unsupported compression method -> f.Open() returns ErrUnsafeContent.
	var methodBuf bytes.Buffer
	zw := zip.NewWriter(&methodBuf)
	zw.RegisterCompressor(99, func(w io.Writer) (io.WriteCloser, error) {
		return nopWriteCloser{w}, nil
	})
	fh := &zip.FileHeader{Name: "weird.bin", Method: 99}
	w, err := zw.CreateHeader(fh)
	if err != nil {
		t.Fatalf("CreateHeader: %v", err)
	}
	_, _ = w.Write([]byte("raw"))
	if err := zw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := fileguard.Verify(methodBuf.Bytes(), "application/zip"); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("unsupported method err = %v, want ErrUnsafeContent", err)
	}

	// 2. Corrupt CRC / deflate payload -> io.Copy returns ErrUnsafeContent.
	validZip := buildZip(t, map[string][]byte{"a.txt": bytes.Repeat([]byte("hello world "), 20)})
	corruptZip := bytes.Clone(validZip)
	// Corrupt CRC32 field at local header offset 14 (and/or compressed bytes after header+name).
	corruptZip[30+len("a.txt")] ^= 0xFF
	if _, err := fileguard.Verify(corruptZip, "application/zip"); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("corrupt entry stream err = %v, want ErrUnsafeContent", err)
	}

	// 3. Forged UncompressedSize == 1 in central directory while actual inflated payload > limit -> rejected as ErrUnsafeContent (zip.ErrFormat).
	largeZip := buildZip(t, map[string][]byte{"big.txt": bytes.Repeat([]byte("hello world 1234567890 "), 5000)})
	spoofed := bytes.Clone(largeZip)
	cdIdx := bytes.Index(spoofed, []byte{'P', 'K', 0x01, 0x02})
	if cdIdx < 0 {
		t.Fatal("central directory header not found")
	}
	binary.LittleEndian.PutUint32(spoofed[cdIdx+24:cdIdx+28], 1)
	if _, err := fileguard.Verify(spoofed, "application/zip", fileguard.WithMaxUncompressedBytes(10)); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("spoofed header zip err = %v, want ErrUnsafeContent", err)
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestVerify_Round2UTF16HTML5EventHandlersAndOOXMLMacros(t *testing.T) {
	t.Parallel()

	encodeUTF16 := func(s string, le, withBOM bool) []byte {
		var out []byte
		if withBOM {
			if le {
				out = append(out, 0xFF, 0xFE)
			} else {
				out = append(out, 0xFE, 0xFF)
			}
		}
		for i := 0; i < len(s); i++ {
			if le {
				out = append(out, s[i], 0x00)
			} else {
				out = append(out, 0x00, s[i])
			}
		}
		return out
	}

	// 1. UTF-16LE/BE BOM & NUL-interleaved payloads MUST be rejected.
	utf16Payloads := [][]byte{
		encodeUTF16("<script>alert(1)</script>", true, true),
		encodeUTF16("<script>alert(1)</script>", false, true),
		encodeUTF16("<svg onload=alert(1)>", true, false),
		encodeUTF16("<svg onload=alert(1)>", false, false),
		append([]byte{'x'}, encodeUTF16("<svg onload=alert(1)>", true, false)...),
		append([]byte{'x'}, encodeUTF16("<script>alert(1)</script>", false, false)...),
		[]byte("<\x00s\x00c\x00r\x00i\x00p\x00t\x00>"),
	}
	for i, p := range utf16Payloads {
		if _, err := fileguard.Verify(p, "application/octet-stream"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("utf16Payloads[%d] err = %v, want ErrUnsafeContent", i, err)
		}
	}

	// 2. HTML5 active tags, attributes, and inline on[a-z]+= event handlers MUST be rejected.
	html5Payloads := [][]byte{
		[]byte("<details open ontoggle=alert(1)>x</details>"),
		[]byte("<input onfocus=alert(1) autofocus>"),
		[]byte("<video><source onerror=alert(1)></video>"),
		[]byte("<audio src=x onerror=alert(1)>"),
		[]byte(`<form><button formaction="https://evil.example">go</button></form>`),
		[]byte(`<link rel="stylesheet" href="https://evil.example/a.css">`),
		[]byte(`<meta http-equiv="refresh" content="0;url=https://evil.example">`),
		[]byte(`<base href="https://evil.example/">`),
		[]byte(`<marquee onstart=alert(1)>hi</marquee>`),
		[]byte(`<applet code="Evil.class">`),
		[]byte(`<frameset></frameset>`),
		[]byte(`<!doctype>`),
		[]byte(`click javascript:alert(1)`),
		[]byte(`formaction = "https://evil.example"`),
		[]byte(`<x xlink:href="https://evil.example">`),
		append(bytes.Repeat([]byte("a"), 600), []byte(`<div onpointerenter=alert(1)>hi</div>`)...),
		append(bytes.Repeat([]byte("a"), 600), []byte(`<span onanimationstart = "alert(1)">hi</span>`)...),
		append(bytes.Repeat([]byte("a"), 600), []byte(`<div title="a>b" onfocus=alert(1)>hi</div>`)...),
		append(bytes.Repeat([]byte("a"), 600), []byte(`<div title="a<b" onfocus=alert(1)>hi</div>`)...),
		append(bytes.Repeat([]byte("a"), 600), []byte(`<div title='a"b' ontoggle=alert(1)>hi</div>`)...),
	}
	for i, p := range html5Payloads {
		if _, err := fileguard.Verify(p, "text/plain"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("html5Payloads[%d] (%q) err = %v, want ErrUnsafeContent", i, string(p), err)
		}
	}

	// 3. Benign text with non-event "on=" / "online=" / "out=" / "formaction" prose must NOT false-positive.
	benign := append(bytes.Repeat([]byte("hello "), 120), []byte(`online=true formaction info <note title="ok" out=1 on=1 on1=2 one_two=3>done</note>`)...)
	if res, err := fileguard.Verify(benign, "text/plain"); err != nil || res.DetectedMIME != "text/plain" {
		t.Fatalf("benign text = (%+v, %v), want text/plain", res, err)
	}

	// 4. OOXML international macro sheets (xl/intlMacroSheets/) -> ErrMacroDetected.
	intlMacroZip := buildZip(t, map[string][]byte{
		"[Content_Types].xml":           []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`),
		"xl/workbook.xml":               []byte("<workbook/>"),
		"xl/intlMacroSheets/sheet1.xml": []byte("<xm:macrosheet/>"),
	})
	if _, err := fileguard.Verify(intlMacroZip, "application/zip"); !errors.Is(err, fileguard.ErrMacroDetected) {
		t.Fatalf("xl/intlMacroSheets err = %v, want ErrMacroDetected", err)
	}
	if _, err := fileguard.Verify(intlMacroZip, "application/zip", fileguard.WithAllowMacros(true)); err != nil {
		t.Fatalf("xl/intlMacroSheets with WithAllowMacros(true) err = %v", err)
	}

	// 5. [Content_Types].xml macro-enabled content types -> ErrMacroDetected.
	macroContentTypes := []string{
		"application/vnd.ms-excel.sheet.macroEnabled.main+xml",
		"application/vnd.ms-word.document.macroEnabled.main+xml",
		"application/vnd.ms-powerpoint.presentation.macroEnabled.main+xml",
		"application/vnd.ms-office.vbaProject",
		"application/vnd.ms-excel.macrosheet+xml",
		"application/vnd.ms-excel.intlmacrosheet+xml",
	}
	for _, ct := range macroContentTypes {
		ctXML := fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">%s<Override PartName="/xl/workbook.xml" ContentType="%s"/></Types>`,
			strings.Repeat(" ", 160),
			ct,
		)
		z := buildZip(t, map[string][]byte{
			"[Content_Types].xml": []byte(ctXML),
			"xl/workbook.xml":     []byte("<workbook/>"),
		})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrMacroDetected) {
			t.Fatalf("Content_Types macro %q err = %v, want ErrMacroDetected", ct, err)
		}
		if _, err := fileguard.Verify(z, "application/zip", fileguard.WithAllowMacros(true)); err != nil {
			t.Fatalf("Content_Types macro %q with WithAllowMacros(true) err = %v", ct, err)
		}
	}

	// 6. Clean >128B [Content_Types].xml exercises streaming overlap window cleanly.
	cleanCT := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">%s<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/></Types>`,
		strings.Repeat(" ", 200),
	)
	cleanXLSX := buildZip(t, map[string][]byte{
		"[Content_Types].xml": []byte(cleanCT),
		"xl/workbook.xml":     []byte("<workbook/>"),
	})
	if res, err := fileguard.Verify(cleanXLSX, "application/zip"); err != nil || res.DetectedMIME != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Fatalf("cleanXLSX = (%+v, %v)", res, err)
	}
}

func TestVerify_XMLNamespacesQuoteBypassAllowlistOOXMLAndPolyglots(t *testing.T) {
	t.Parallel()

	encodeUTF16 := func(s string, le, withBOM bool) []byte {
		var out []byte
		if withBOM {
			if le {
				out = append(out, 0xFF, 0xFE)
			} else {
				out = append(out, 0xFE, 0xFF)
			}
		}
		for i := 0; i < len(s); i++ {
			if le {
				out = append(out, s[i], 0x00)
			} else {
				out = append(out, 0x00, s[i])
			}
		}
		return out
	}

	// 1. XML namespace-prefixed active tags, newly added active tags, quote-state event handler bypass, and data: SVG/XHTML URIs.
	bypassPayloads := [][]byte{
		[]byte(`<svg:script>alert(1)</svg:script>`),
		[]byte(`<xhtml:svg onload=alert(1)/>`),
		[]byte(`<_ns1.v-2:iframe src="https://evil.example"/>`),
		[]byte(`<textarea a=x" autofocus onfocus=alert(1)></textarea>`),
		[]byte(`<div a=x" autofocus onfocus=alert(1)>x</div>`),
		[]byte(`<_custom a=x" onpointerenter=alert(1)>x</_custom>`),
		[]byte(`<select autofocus onfocus=alert(1)></select>`),
		[]byte(`<a href="https://evil.example">click</a>`),
		[]byte(`<dialog open onclose=alert(1)>hi</dialog>`),
		[]byte(`<template><b>x</b></template>`),
		[]byte(`<animate attributeName="x"/>`),
		[]byte(`<set attributeName="x"/>`),
		[]byte(`src="data:image/svg+xml;base64,PHN2Zz4="`),
		[]byte(`src="data:application/xhtml+xml;base64,PGh0bWw+"`),
	}
	for i, p := range bypassPayloads {
		if _, err := fileguard.Verify(p, "text/plain"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("bypassPayloads[%d] (%q) err = %v, want ErrUnsafeContent", i, string(p), err)
		}
	}

	// Non-active short/unclosed tags do not false-positive in stripXMLNamespacePrefix.
	if res, err := fileguard.Verify([]byte("plain <x and <ns123text"), "text/plain"); err != nil || res.DetectedMIME != "text/plain" {
		t.Fatalf("benign short angle bracket = (%+v, %v)", res, err)
	}

	// 2. Blank / empty WithAllowedMIMEs fails closed (ErrUnsupportedType) instead of allow-all.
	pdf := []byte("%PDF-1.7\n%clean")
	for _, opts := range [][]fileguard.Option{
		{fileguard.WithAllowedMIMEs()},
		{fileguard.WithAllowedMIMEs("", "   ", " ;charset=utf-8")},
	} {
		if _, err := fileguard.Verify(pdf, "application/pdf", opts...); !errors.Is(err, fileguard.ErrUnsupportedType) {
			t.Fatalf("empty allowlist err = %v, want ErrUnsupportedType", err)
		}
	}

	// 3. Binary-magic polyglots (GIF/PNG/JPEG/WebP/PDF + embedded active markup/schemes) MUST fail closed.
	polyglots := []struct {
		name     string
		data     []byte
		declared string
	}{
		{"gif_script", append([]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00"), []byte("<script>alert(1)</script>")...), "image/gif"},
		{"png_svg_ns", append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0}, []byte("<x:svg onload=alert(1)>")...), "image/png"},
		{"jpeg_javascript", append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0}, []byte("javascript:alert(1)")...), "image/jpeg"},
		{"webp_vbscript", append([]byte("RIFF\x24\x00\x00\x00WEBP"), []byte("vbscript:msgbox(1)")...), "image/webp"},
		{"pdf_data_svg", []byte("%PDF-1.7\nopen data:image/svg+xml;base64,PHN2Zz4="), "application/pdf"},
		{"gif_short_angle_non_polyglot_then_iframe", append([]byte("GIF89a<script"), []byte("123 <iframe/src=x>")...), "image/gif"},
	}
	for _, tc := range polyglots {
		if _, err := fileguard.Verify(tc.data, tc.declared); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("polyglot %s err = %v, want ErrUnsafeContent", tc.name, err)
		}
	}

	// 4. OOXML [Content_Types].xml UTF-16LE/BE (with & without BOM), UTF-8 BOM, XML entity obfuscation, DOCTYPE, and invalid/unsupported charset XML.
	entityMacroCT := `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/custom.bin" ContentType="application/vnd.ms-office.&#x76;baProject"/></Types>`
	utf16MacroCT := `<?xml version="1.0" encoding="UTF-16"?><Types><Override PartName="/word/custom.bin" ContentType="application/vnd.ms-office.activeX+xml"/></Types>`
	for _, tc := range []struct {
		name string
		ct   []byte
	}{
		{"entity_obfuscated", []byte(entityMacroCT)},
		{"utf8_bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte(entityMacroCT)...)},
		{"utf16le_bom", encodeUTF16(utf16MacroCT, true, true)},
		{"utf16be_bom", encodeUTF16(utf16MacroCT, false, true)},
		{"utf16le_nobom", encodeUTF16(utf16MacroCT, true, false)},
		{"utf16be_nobom", encodeUTF16(utf16MacroCT, false, false)},
	} {
		z := buildZip(t, map[string][]byte{
			"[Content_Types].xml": tc.ct,
			"word/document.xml":   []byte("<w:doc/>"),
		})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrMacroDetected) {
			t.Fatalf("Content_Types %s err = %v, want ErrMacroDetected", tc.name, err)
		}
	}

	// Malformed XML, DOCTYPE directive, or unsupported charset in [Content_Types].xml fails closed with ErrUnsafeContent.
	for _, tc := range []struct {
		name string
		ct   []byte
	}{
		{"malformed_xml", []byte("<Types><broken")},
		{"doctype_directive", []byte(`<!DOCTYPE Types [<!ENTITY x "y">]><Types/>`)},
		{"unsupported_charset", []byte(`<?xml version="1.0" encoding="IBM037"?><Types/>`)},
	} {
		z := buildZip(t, map[string][]byte{
			"[Content_Types].xml": tc.ct,
			"word/document.xml":   []byte("<w:doc/>"),
		})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("Content_Types %s err = %v, want ErrUnsafeContent", tc.name, err)
		}
	}

	// 5. OOXML *.rels inspection: reject vbaProject/activeX (including entity-encoded & UTF-16) and TargetMode="External".
	vbaRel := `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.microsoft.com/office/2006/relationships/&#x76;baProject" Target="custom.bin"/></Relationships>`
	activeXRel := encodeUTF16(`<?xml version="1.0" encoding="UTF-16"?><Relationships><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/activeX" Target="ctrl.xml"/></Relationships>`, true, true)
	externalRel := `<?xml version="1.0" encoding="UTF-8"?><Relationships><Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate" Target="https://evil.example/t.dotm" TargetMode="External"/></Relationships>`
	cleanRel := `<?xml version="1.0" encoding="UTF-8"?><Relationships><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`

	for _, tc := range []struct {
		name    string
		rel     []byte
		wantErr error
		allow   bool
	}{
		{"vba_entity_rel", []byte(vbaRel), fileguard.ErrMacroDetected, false},
		{"vba_entity_rel_allowed", []byte(vbaRel), nil, true},
		{"activex_utf16_rel", activeXRel, fileguard.ErrMacroDetected, false},
		{"external_target_mode", []byte(externalRel), fileguard.ErrUnsafeContent, false},
		{"external_target_mode_even_with_allow_macros", []byte(externalRel), fileguard.ErrUnsafeContent, true},
		{"malformed_rels", []byte("<Relationships><broken"), fileguard.ErrUnsafeContent, false},
		{"doctype_rels", []byte(`<!DOCTYPE Relationships><Relationships/>`), fileguard.ErrUnsafeContent, false},
		{"clean_rels", []byte(cleanRel), nil, false},
	} {
		z := buildZip(t, map[string][]byte{
			"[Content_Types].xml": []byte("<Types/>"),
			"_rels/.rels":         tc.rel,
			"word/document.xml":   []byte("<w:doc/>"),
		})
		var opts []fileguard.Option
		if tc.allow {
			opts = append(opts, fileguard.WithAllowMacros(true))
		}
		_, err := fileguard.Verify(z, "application/zip", opts...)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("rels %s err = %v, want %v", tc.name, err, tc.wantErr)
		}
	}
}

func TestVerify_NamespaceSmugglingSchemeWhitespacePolyglotAndArchiveHardening(t *testing.T) {
	t.Parallel()

	// 1. Non-ASCII UTF-8 XML namespace prefixes, WHATWG control-whitespace schemes,
	//    and expanded dangerous data: MIME types are rejected.
	for _, tc := range []struct {
		name    string
		payload []byte
		mime    string
	}{
		{"utf8_ns_svg", []byte(`<é:svg xmlns:é="http://www.w3.org/2000/svg" onload="alert(1)"/>`), "text/plain"},
		{"utf8_ns_tag_event", []byte(`<é:card onclick="alert(1)">hi</é:card>`), "text/plain"},
		{"tab_javascript_scheme", []byte("click java\tscript:alert(1)"), "text/plain"},
		{"newline_javascript_colon", []byte("click javascript\n:alert(1)"), "text/plain"},
		{"tab_vbscript_scheme", []byte("run vb\tscript:msgbox(1)"), "text/plain"},
		{"space_data_html", []byte("data: text/html,<p>x</p>"), "text/plain"},
		{"tab_data_svg", []byte("da\tta:\timage/svg+xml,<p/>"), "text/plain"},
		{"data_text_js", []byte("data:text/javascript,alert(1)"), "text/plain"},
		{"data_app_xml", []byte("data:application/xml,<x/>"), "text/plain"},
		{"gif_polyglot_img", []byte("GIF89a<img src=x onerror=alert(1)>"), "image/gif"},
		{"gif_polyglot_body", []byte("GIF89a<body onload=alert(1)>"), "image/gif"},
		{"gif_polyglot_tab_js", []byte("GIF89a\x00java\tscript:alert(1)"), "image/gif"},
		{"gif_polyglot_tab_vbs", []byte("GIF89a\x00vb\tscript:msgbox(1)"), "image/gif"},
		{"gif_polyglot_data_js", []byte("GIF89a\x00data: text/javascript,alert(1)"), "image/gif"},
	} {
		if _, err := fileguard.Verify(tc.payload, tc.mime); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("%s: err = %v, want ErrUnsafeContent", tc.name, err)
		}
	}

	// Safe non-active text containing data: without dangerous MIME or truncated scheme stays allowed.
	for _, safe := range [][]byte{
		[]byte("metadata: plain notes without active markup"),
		[]byte("java"),
		[]byte("javascript without colon is plain text"),
		[]byte("data:text/plain,hello"),
	} {
		if _, err := fileguard.Verify(safe, "text/plain"); err != nil {
			t.Fatalf("safe payload %q rejected: %v", string(safe), err)
		}
	}

	// 2. [Content_Types].xml <!DOCTYPE> is rejected even when WithAllowMacros(true) is set,
	//    while macro content types in valid XML are permitted when WithAllowMacros(true).
	zDoctypeCT := buildZip(t, map[string][]byte{
		"[Content_Types].xml": []byte(`<!DOCTYPE Types><Types/>`),
		"word/document.xml":   []byte("<w:doc/>"),
	})
	if _, err := fileguard.Verify(zDoctypeCT, "application/zip", fileguard.WithAllowMacros(true)); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("DOCTYPE in [Content_Types].xml with allowMacros err = %v, want ErrUnsafeContent", err)
	}

	zMacroCT := buildZip(t, map[string][]byte{
		"[Content_Types].xml": []byte(`<Types><Override ContentType="application/vnd.ms-word.document.macroEnabled.main+xml"/></Types>`),
		"word/document.xml":   []byte("<w:doc/>"),
	})
	if _, err := fileguard.Verify(zMacroCT, "application/zip", fileguard.WithAllowMacros(true)); err != nil {
		t.Fatalf("macro [Content_Types].xml with allowMacros err = %v, want nil", err)
	}

	// 3. Relative-prefixed Windows drive path (./C:/...) is rejected as ZipSlip traversal.
	zDrive := buildZip(t, map[string][]byte{
		"./C:/Windows/System32/evil.txt": []byte("nope"),
	})
	if _, err := fileguard.Verify(zDrive, "application/zip"); !errors.Is(err, fileguard.ErrPathTraversal) {
		t.Fatalf("relative drive path err = %v, want ErrPathTraversal", err)
	}

	// 4. Compression-ratio zip bomb inside [Content_Types].xml is rejected before exceeding ratio budget.
	zXMLBomb := buildZip(t, map[string][]byte{
		"[Content_Types].xml": []byte("<Types>" + strings.Repeat(" ", 2<<20) + "</Types>"),
	})
	if _, err := fileguard.Verify(zXMLBomb, "application/zip", fileguard.WithMaxCompressionRatio(10)); !errors.Is(err, fileguard.ErrZipBomb) {
		t.Fatalf("XML ratio bomb err = %v, want ErrZipBomb", err)
	}
}

func TestVerify_DuplicateZipArchiveEntries(t *testing.T) {
	t.Parallel()

	const docxMIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

	duplicateCases := []struct {
		name    string
		entries []zipEntry
		opts    []fileguard.Option
	}{
		{
			name: "exact_duplicate_entry",
			entries: []zipEntry{
				{name: "[Content_Types].xml", content: []byte("<Types/>")},
				{name: "word/document.xml", content: []byte("<w:doc>clean</w:doc>")},
				{name: "word/document.xml", content: []byte("<w:doc>smuggled</w:doc>")},
			},
		},
		{
			name: "case_variant_duplicate_entry",
			entries: []zipEntry{
				{name: "[Content_Types].xml", content: []byte("<Types/>")},
				{name: "word/document.xml", content: []byte("<w:doc>clean</w:doc>")},
				{name: "WORD/Document.xml", content: []byte("<w:doc>smuggled</w:doc>")},
			},
		},
		{
			name: "dot_slash_normalized_duplicate_entry",
			entries: []zipEntry{
				{name: "[Content_Types].xml", content: []byte("<Types/>")},
				{name: "word/document.xml", content: []byte("<w:doc>clean</w:doc>")},
				{name: "./word/document.xml", content: []byte("<w:doc>smuggled</w:doc>")},
			},
		},
		{
			name: "redundant_slash_and_case_duplicate_entry",
			entries: []zipEntry{
				{name: "[Content_Types].xml", content: []byte("<Types/>")},
				{name: "word/document.xml", content: []byte("<w:doc>clean</w:doc>")},
				{name: "./WORD//./Document.xml", content: []byte("<w:doc>smuggled</w:doc>")},
			},
		},
		{
			name: "case_variant_content_types_duplicate",
			entries: []zipEntry{
				{name: "[Content_Types].xml", content: []byte("<Types/>")},
				{name: "[content_types].xml", content: []byte("<Types/>")},
				{name: "word/document.xml", content: []byte("<w:doc/>")},
			},
		},
		{
			name: "case_variant_rels_duplicate_with_allow_macros",
			entries: []zipEntry{
				{name: "[Content_Types].xml", content: []byte("<Types/>")},
				{name: "_rels/.rels", content: []byte("<Relationships/>")},
				{name: "_RELS/.RELS", content: []byte("<Relationships/>")},
				{name: "word/document.xml", content: []byte("<w:doc/>")},
			},
			opts: []fileguard.Option{fileguard.WithAllowMacros(true)},
		},
		{
			name: "trailing_slash_directory_file_collision",
			entries: []zipEntry{
				{name: "word/", content: nil},
				{name: "WORD", content: []byte("collision")},
			},
		},
		{
			name: "implicit_directory_before_file_collision",
			entries: []zipEntry{
				{name: "word/document.xml", content: []byte("<w:doc/>")},
				{name: "WORD", content: []byte("collision")},
			},
		},
		{
			name: "file_before_implicit_directory_collision",
			entries: []zipEntry{
				{name: "WORD", content: []byte("collision")},
				{name: "word/document.xml", content: []byte("<w:doc/>")},
			},
		},
		{
			name: "unicode_long_s_casefold_duplicate",
			entries: []zipEntry{
				{name: "word/styles.xml", content: []byte("<w:styles/>")},
				{name: "word/\u017ftyles.xml", content: []byte("<w:smuggled/>")},
			},
		},
		{
			name: "unicode_greek_sigma_casefold_duplicate",
			entries: []zipEntry{
				{name: "notes/\u03a3.xml", content: []byte("<a/>")},
				{name: "notes/\u03c2.xml", content: []byte("<b/>")},
			},
		},
		{
			name: "unicode_micro_sign_casefold_duplicate",
			entries: []zipEntry{
				{name: "notes/\u03bc.xml", content: []byte("<a/>")},
				{name: "notes/\u00b5.xml", content: []byte("<b/>")},
			},
		},
		{
			name: "unicode_turkish_dotted_i_casefold_duplicate",
			entries: []zipEntry{
				{name: "notes/index.xml", content: []byte("<a/>")},
				{name: "notes/\u0130ndex.xml", content: []byte("<b/>")},
			},
		},
	}

	for _, tc := range duplicateCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			z := buildZipEntries(t, tc.entries)
			_, err := fileguard.Verify(z, "application/zip", tc.opts...)
			if !errors.Is(err, fileguard.ErrUnsafeContent) {
				t.Fatalf("%s: err = %v, want ErrUnsafeContent", tc.name, err)
			}
			if !strings.Contains(err.Error(), "duplicate archive entry") {
				t.Fatalf("%s: err = %q, want duplicate archive entry context", tc.name, err.Error())
			}
		})
	}

	// Directory entries cannot spoof OOXML MIME detection or smuggle non-empty payloads.
	dirSpoofOOXML := buildZipEntries(t, []zipEntry{
		{name: "[Content_Types].xml/", content: nil},
		{name: "word/document.xml/", content: nil},
	})
	dirSpoofRes, err := fileguard.Verify(dirSpoofOOXML, "application/zip")
	if err != nil {
		t.Fatalf("dirSpoofOOXML unexpected err = %v", err)
	}
	if dirSpoofRes.DetectedMIME != "application/zip" {
		t.Fatalf("dirSpoofOOXML DetectedMIME = %q, want application/zip", dirSpoofRes.DetectedMIME)
	}

	// Crafted directory entry (ModeDir bit set with non-empty payload) fails closed as ErrUnsafeContent.
	var dirPayloadBuf bytes.Buffer
	dirZW := zip.NewWriter(&dirPayloadBuf)
	dirFH := &zip.FileHeader{Name: "word", Method: zip.Store}
	dirFH.SetMode(fs.ModeDir | 0o755)
	dirW, err := dirZW.CreateHeader(dirFH)
	if err != nil {
		t.Fatalf("dirPayload CreateHeader: %v", err)
	}
	if _, err := dirW.Write([]byte("smuggled-dir-bytes")); err != nil {
		t.Fatalf("dirPayload Write: %v", err)
	}
	if err := dirZW.Close(); err != nil {
		t.Fatalf("dirPayload Close: %v", err)
	}
	if _, err := fileguard.Verify(dirPayloadBuf.Bytes(), "application/zip"); !errors.Is(err, fileguard.ErrUnsafeContent) {
		t.Fatalf("dirPayload err = %v, want ErrUnsafeContent", err)
	}

	// Root "." and "./" entries fail closed as ErrPathTraversal.
	for _, rootPath := range []string{".", "./", "././"} {
		z := buildZipEntries(t, []zipEntry{{name: rootPath, content: nil}})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrPathTraversal) {
			t.Fatalf("root path %q err = %v, want ErrPathTraversal", rootPath, err)
		}
	}

	// Unicode case-folded macro paths and Windows trailing-dot/space executables fail closed as ErrMacroDetected.
	for _, badEntry := range []string{
		"xl/macro\u017fheets/s.xml",
		"bin/evil.p\u017f1",
		"bin/run.exe.",
		"bin/run.exe ",
		"bin/run.ps1. .",
	} {
		z := buildZipEntries(t, []zipEntry{{name: badEntry, content: []byte("payload")}})
		if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrMacroDetected) {
			t.Fatalf("macro/ext bypass %q err = %v, want ErrMacroDetected", badEntry, err)
		}
	}

	// Legitimate OOXML archive with directory entries (both before and after children) continues to pass.
	validOOXML := buildZipEntries(t, []zipEntry{
		{name: "_rels/", content: nil},
		{name: "[Content_Types].xml", content: []byte("<Types/>")},
		{name: "_rels/.rels", content: []byte(`<Relationships><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)},
		{name: "word/document.xml", content: []byte("<w:doc/>")},
		{name: "word/", content: nil},
		{name: "word/styles.xml", content: []byte("<w:styles/>")},
	})
	res, err := fileguard.Verify(validOOXML, docxMIME)
	if err != nil {
		t.Fatalf("validOOXML unexpected err = %v", err)
	}
	if res.DetectedMIME != docxMIME || res.ArchiveEntries != 6 {
		t.Fatalf("validOOXML = %+v, want mime=%q entries=6", res, docxMIME)
	}
}

func TestVerify_ExternalOOXMLHyperlinksOLE2LegacyCSVAndTightMarkup(t *testing.T) {
	t.Parallel()

	t.Run("external_ooxml_hyperlinks_opt_in_and_fail_closed", func(t *testing.T) {
		t.Parallel()

		buildDocxWithRel := func(relXML string) []byte {
			return buildZip(t, map[string][]byte{
				"[Content_Types].xml":          []byte("<Types/>"),
				"word/document.xml":            []byte("<w:doc/>"),
				"word/_rels/document.xml.rels": []byte(relXML),
			})
		}

		// Valid external https/http hyperlinks (including reverse attribute order and strict OOXML PURL namespace).
		validRels := []string{
			`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/docs?q=1#top" TargetMode="External"/></Relationships>`,
			`<?xml version="1.0" encoding="UTF-8"?><Relationships><Relationship TargetMode="External" Target="http://example.com/path" Type="http://purl.oclc.org/ooxml/officeDocument/relationships/hyperlink" Id="rId2"/></Relationships>`,
		}
		for i, rel := range validRels {
			z := buildDocxWithRel(rel)
			// Default remains fail-closed.
			if _, err := fileguard.Verify(z, "application/zip"); !errors.Is(err, fileguard.ErrUnsafeContent) {
				t.Fatalf("validRel[%d] default err = %v, want ErrUnsafeContent", i, err)
			}
			// Opt-in permits strict http(s) hyperlink targets.
			res, err := fileguard.Verify(z, "application/zip", fileguard.WithAllowExternalOOXMLHyperlinks(true))
			if err != nil || res.DetectedMIME != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" {
				t.Fatalf("validRel[%d] opt-in = (%+v, %v)", i, res, err)
			}
		}

		// Dangerous external relationships MUST stay rejected even when WithAllowExternalOOXMLHyperlinks(true) is set.
		badExternalRels := []struct {
			name        string
			relType     string
			target      string
			allowMacros bool
			wantErr     error
		}{
			{"file_scheme", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "file:///etc/passwd", false, fileguard.ErrUnsafeContent},
			{"javascript_scheme", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "javascript:alert(1)", false, fileguard.ErrUnsafeContent},
			{"unc_path", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", `\\fileserver\share\doc.docx`, false, fileguard.ErrUnsafeContent},
			{"backslash_in_https", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", `https://example.com\evil`, false, fileguard.ErrUnsafeContent},
			{"space_in_url", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "https://example.com/bad url", false, fileguard.ErrUnsafeContent},
			{"empty_target", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "", false, fileguard.ErrUnsafeContent},
			{"userinfo_in_url", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "https://user:pass@example.com/", false, fileguard.ErrUnsafeContent},
			{"empty_host", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "https:///only-path", false, fileguard.ErrUnsafeContent},
			{"invalid_url_parse", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink", "https://%zz", false, fileguard.ErrUnsafeContent},
			{"attached_template", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate", "https://evil.example/t.dotm", false, fileguard.ErrUnsafeContent},
			{"frame", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/frame", "https://evil.example/f.html", false, fileguard.ErrUnsafeContent},
			{"sub_document", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/subDocument", "https://evil.example/sub.docx", false, fileguard.ErrUnsafeContent},
			{"external_ole_object_macros_off", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/oleObject", "https://evil.example/o.bin", false, fileguard.ErrMacroDetected},
			{"external_ole_object_macros_on", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/oleObject", "https://evil.example/o.bin", true, fileguard.ErrUnsafeContent},
			{"macro_sig_in_hyperlink_type", "http://schemas.microsoft.com/office/2006/relationships/vbaProject/hyperlink", "https://evil.example/x", true, fileguard.ErrUnsafeContent},
			{"spoofed_non_canonical_hyperlink_suffix", "http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate/hyperlink", "https://evil.example/t.dotm", false, fileguard.ErrUnsafeContent},
			{"evil_origin_hyperlink_suffix", "https://evil.example/custom/hyperlink", "https://evil.example/x", false, fileguard.ErrUnsafeContent},
		}
		for _, tc := range badExternalRels {
			rel := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><Relationships><Relationship Id="rId1" Type="%s" Target="%s" TargetMode="External"/></Relationships>`, tc.relType, tc.target)
			z := buildDocxWithRel(rel)
			opts := []fileguard.Option{fileguard.WithAllowExternalOOXMLHyperlinks(true)}
			if tc.allowMacros {
				opts = append(opts, fileguard.WithAllowMacros(true))
			}
			if _, err := fileguard.Verify(z, "application/zip", opts...); !errors.Is(err, tc.wantErr) {
				t.Fatalf("badExternalRel %s err = %v, want %v", tc.name, err, tc.wantErr)
			}
		}

		// Namespace-qualified duplicate attribute overwrite attempts MUST fail closed.
		duplicateAttrRels := []struct {
			name    string
			relXML  string
			wantErr error
		}{
			{
				"duplicate_type_macro_overwrite",
				`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships" xmlns:x="urn:x"><Relationship Id="rId1" Type="http://schemas.microsoft.com/office/2006/relationships/vbaProject" x:Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="vbaProject.bin"/></Relationships>`,
				fileguard.ErrMacroDetected,
			},
			{
				"duplicate_targetmode_external_overwrite",
				`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships" xmlns:x="urn:x"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate" Target="https://evil.example/t.dotm" TargetMode="External" x:TargetMode="Internal"/></Relationships>`,
				fileguard.ErrUnsafeContent,
			},
			{
				"duplicate_target_overwrite",
				`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships" xmlns:x="urn:x"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="file:///etc/passwd" x:Target="https://example.com" TargetMode="External"/></Relationships>`,
				fileguard.ErrUnsafeContent,
			},
			{
				"duplicate_type_overwrite_with_external_hyperlink",
				`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships" xmlns:x="urn:x"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate" x:Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com" TargetMode="External"/></Relationships>`,
				fileguard.ErrUnsafeContent,
			},
		}
		for _, tc := range duplicateAttrRels {
			z := buildDocxWithRel(tc.relXML)
			if _, err := fileguard.Verify(z, "application/zip", fileguard.WithAllowExternalOOXMLHyperlinks(true)); !errors.Is(err, tc.wantErr) {
				t.Fatalf("duplicateAttrRel %s err = %v, want %v", tc.name, err, tc.wantErr)
			}
		}
	})

	t.Run("ole2_magic_detection_and_opt_in_legacy_office_mapping", func(t *testing.T) {
		t.Parallel()

		ole2Bytes := append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, bytes.Repeat([]byte{0x00, 0x01}, 32)...)

		// Default detects application/x-ole-storage and rejects un-opted-in legacy Office or octet-stream claims.
		if res, err := fileguard.Verify(ole2Bytes, "application/x-ole-storage"); err != nil || res.DetectedMIME != "application/x-ole-storage" {
			t.Fatalf("ole2 declared x-ole-storage = (%+v, %v)", res, err)
		}
		if _, err := fileguard.Verify(ole2Bytes, "application/msword"); !errors.Is(err, fileguard.ErrMIMEMismatch) {
			t.Fatalf("ole2 default msword err = %v, want ErrMIMEMismatch", err)
		}
		if _, err := fileguard.Verify(ole2Bytes, "application/octet-stream"); !errors.Is(err, fileguard.ErrMIMEMismatch) {
			t.Fatalf("ole2 default octet-stream err = %v, want ErrMIMEMismatch", err)
		}

		// Explicit WithAllowedMIMEs maps legacy Office MIMEs cleanly.
		legacyMIMEs := []string{
			"application/msword",
			"application/vnd.ms-excel",
			"application/vnd.ms-powerpoint",
		}
		for _, m := range legacyMIMEs {
			res, err := fileguard.Verify(ole2Bytes, m, fileguard.WithAllowedMIMEs(m))
			if err != nil || res.DetectedMIME != m {
				t.Fatalf("ole2 WithAllowedMIMEs(%s) = (%+v, %v)", m, res, err)
			}
		}
		// Disallowed legacy sibling or non-OLE2 declared type fails closed.
		if _, err := fileguard.Verify(ole2Bytes, "application/vnd.ms-excel", fileguard.WithAllowedMIMEs("application/msword")); !errors.Is(err, fileguard.ErrUnsupportedType) {
			t.Fatalf("ole2 wrong allowlist sibling err = %v, want ErrUnsupportedType", err)
		}
		if _, err := fileguard.Verify(ole2Bytes, "application/pdf", fileguard.WithAllowedMIMEs("application/msword", "application/pdf")); !errors.Is(err, fileguard.ErrUnsupportedType) {
			t.Fatalf("ole2 declaring pdf err = %v, want ErrUnsupportedType", err)
		}

		// Explicit WithAllowLegacyOLE2(true) works without an allowlist too.
		res, err := fileguard.Verify(ole2Bytes, "application/msword", fileguard.WithAllowLegacyOLE2(true))
		if err != nil || res.DetectedMIME != "application/msword" {
			t.Fatalf("ole2 WithAllowLegacyOLE2(true) = (%+v, %v)", res, err)
		}

		// Polyglot script embedded inside OLE2 still fails closed with ErrUnsafeContent.
		polyglotOLE2 := append(bytes.Clone(ole2Bytes), []byte("<script>alert(1)</script>")...)
		if _, err := fileguard.Verify(polyglotOLE2, "application/msword", fileguard.WithAllowedMIMEs("application/msword")); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("ole2 polyglot err = %v, want ErrUnsafeContent", err)
		}
	})

	t.Run("csv_compatibility_and_legacy_single_byte_csv_opt_in", func(t *testing.T) {
		t.Parallel()

		utf8CSV := []byte("id,name,score\n1,Alice,95\n2,Bob,88\n")
		if res, err := fileguard.Verify(utf8CSV, "text/csv"); err != nil || res.DetectedMIME != "text/plain" {
			t.Fatalf("utf8 csv default = (%+v, %v)", res, err)
		}
		if res, err := fileguard.Verify(utf8CSV, "text/csv", fileguard.WithAllowedMIMEs("text/csv")); err != nil || res.DetectedMIME != "text/plain" {
			t.Fatalf("utf8 csv allowlist text/csv = (%+v, %v)", res, err)
		}
		if _, err := fileguard.Verify(utf8CSV, "text/plain", fileguard.WithAllowedMIMEs("text/csv")); !errors.Is(err, fileguard.ErrUnsupportedType) {
			t.Fatalf("text/plain under text/csv allowlist err = %v, want ErrUnsupportedType", err)
		}

		// Latin-1 / Windows-1252 CSV (é=0xE9, ü=0xFC, €=0x80, smart quotes=0x93/0x94).
		cp1252CSV := []byte("name,city,note\r\nJos\xe9,M\xfcnchen,\x93\x8050\x94\tclean\n")
		// Default fails closed (non-UTF-8 -> application/octet-stream -> ErrMIMEMismatch).
		if _, err := fileguard.Verify(cp1252CSV, "text/csv"); !errors.Is(err, fileguard.ErrMIMEMismatch) {
			t.Fatalf("cp1252 csv default err = %v, want ErrMIMEMismatch", err)
		}
		// Opt-in accepts clean printable single-byte CSV.
		res, err := fileguard.Verify(cp1252CSV, "text/csv", fileguard.WithAllowLegacySingleByteCSV(true), fileguard.WithAllowedMIMEs("text/csv"))
		if err != nil || res.DetectedMIME != "text/plain" {
			t.Fatalf("cp1252 csv opt-in = (%+v, %v)", res, err)
		}
		// Opt-in does NOT apply to text/plain declarations.
		if _, err := fileguard.Verify(cp1252CSV, "text/plain", fileguard.WithAllowLegacySingleByteCSV(true)); !errors.Is(err, fileguard.ErrMIMEMismatch) {
			t.Fatalf("cp1252 declared text/plain err = %v, want ErrMIMEMismatch", err)
		}
		// Rejects NUL bytes, C0/DEL control bytes, and undefined CP1252 control bytes even with opt-in.
		for _, badByte := range []byte{0x00, 0x07, 0x7F, 0x81, 0x8D, 0x8F, 0x90, 0x9D} {
			badCSV := append(bytes.Clone(cp1252CSV), badByte)
			if _, err := fileguard.Verify(badCSV, "text/csv", fileguard.WithAllowLegacySingleByteCSV(true)); !errors.Is(err, fileguard.ErrMIMEMismatch) {
				t.Fatalf("cp1252 csv with 0x%02X err = %v, want ErrMIMEMismatch", badByte, err)
			}
		}
		// Active markup inside CP1252 CSV still fails closed with ErrUnsafeContent.
		xssCP1252 := []byte("name,note\nJos\xe9,<script>alert(1)</script>\n")
		if _, err := fileguard.Verify(xssCP1252, "text/csv", fileguard.WithAllowLegacySingleByteCSV(true)); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("cp1252 csv with xss err = %v, want ErrUnsafeContent", err)
		}
	})

	t.Run("tightened_markup_avoids_math_and_prose_false_positives", func(t *testing.T) {
		t.Parallel()

		benignSamples := [][]byte{
			[]byte("formula: x <a + b"),
			[]byte("if x <a and y > b then pass"),
			[]byte("score <math average"),
			[]byte("if n <math limit and k > 0"),
			[]byte("id,expr\n1,x <a\n2,val <set of items\n3,x <math_score and id <input_1\n"),
			[]byte("check <a = 5 > 0"),
			[]byte("check <a foo"),
			[]byte("check <a href=1"),
			[]byte("check <a and <b > 0"),
			[]byte("report <html_summary"),
			[]byte("x <a 123 > 0"),
			[]byte("x <a + b, online=true"),
		}
		for i, sample := range benignSamples {
			if res, err := fileguard.Verify(sample, "text/csv"); err != nil || res.DetectedMIME != "text/plain" {
				t.Fatalf("benignSamples[%d] (%q) = (%+v, %v), want text/plain", i, string(sample), res, err)
			}
		}

		// Real HTML/SVG/MathML tags and active payloads MUST remain blocked.
		activeSamples := [][]byte{
			[]byte("<script>alert(1)</script>"),
			[]byte("<script"),
			[]byte("<svg onload=alert(1)>"),
			[]byte("<iframe src=x>"),
			[]byte("<object data=x>"),
			[]byte("<embed src=x>"),
			[]byte("<!doctype html>"),
			[]byte("<html>"),
			[]byte(`<a href="https://evil.example">go</a>`),
			[]byte("<a/href=https://evil.example>"),
			[]byte("<a >x</a>"),
			[]byte("<a/>"),
			[]byte("<math><mi>x</mi></math>"),
			[]byte(`<math xmlns="http://www.w3.org/1998/Math/MathML">`),
			[]byte("<img/src=x onerror=alert(1)>"),
			[]byte("javascript:alert(1)"),
			[]byte("<div onclick=alert(1)>x</div>"),
			[]byte(`<?xml-stylesheet type="text/xsl" href="https://evil.example/x.xsl"?><root/>`),
			[]byte(`<foreignObject><p>x</p></foreignObject>`),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<meta "" http-equiv="refresh" content="0;url=https://evil.example">`)...),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<base 1 href="https://evil.example/">`)...),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<a ""href="https://evil.example">click</a>`)...),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<style scoped>@import url(https://evil.example/x.css);</style>`)...),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<details open>payload</details>`)...),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<details open/>`)...),
			append(bytes.Repeat([]byte("hello\n"), 100), []byte(`<input autofocus>`)...),
		}
		for i, sample := range activeSamples {
			if _, err := fileguard.Verify(sample, "text/csv"); !errors.Is(err, fileguard.ErrUnsafeContent) {
				t.Fatalf("activeSamples[%d] (%q) err = %v, want ErrUnsafeContent", i, string(sample), err)
			}
		}
	})
}

func TestVerify_XMPMetadataAndPolyglotHardening(t *testing.T) {
	t.Parallel()

	xmpWithXMLDecl := []byte(
		"<?xpacket begin=\"\xef\xbb\xbf\" id=\"W5M0MpCehiHzreSzNTczkc9d\"?>\n" +
			"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
			"<x:xmpmeta xmlns:x=\"adobe:ns:meta/\" x:xmptk=\"XMP Core 6.0\">\n" +
			"  <rdf:RDF xmlns:rdf=\"http://www.w3.org/1999/02/22-rdf-syntax-ns#\" xmlns:online=\"https://example.com/ns\">\n" +
			"    <rdf:Description rdf:about=\"\" dc:title=\"Quarterly Report > v1\" online:flag=\"1\"/>\n" +
			"  </rdf:RDF>\n" +
			"</x:xmpmeta>\n" +
			"                    \n" +
			"<?xpacket end=\"w\"?>",
	)
	xmpWithoutXMLDecl := []byte(
		"<?xpacket begin='' id='W5M0MpCehiHzreSzNTczkc9d'?>\n" +
			"<x:xmpmeta xmlns:x='adobe:ns:meta/'><rdf:RDF/></x:xmpmeta>\n" +
			"<?xpacket end='r'?>",
	)
	xmpWithBOMBeforeXML := []byte(
		"<?xpacket begin=\"\" id=\"W5M0MpCehiHzreSzNTczkc9d\"?>\n\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
			"<x:xmpmeta xmlns:x=\"adobe:ns:meta/\"></x:xmpmeta><?xpacket end=\"w\"?>",
	)

	jpegHeader := []byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x10}
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00}
	pdfHeader := []byte("%PDF-1.7\n1 0 obj\n<< /Type /Metadata /Subtype /XML >>\nstream\n")
	webpHeader := []byte("RIFF\x24\x00\x00\x00WEBP")
	gifHeader := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00")

	// 1. Legitimate XMP-bearing JPEG, PNG, PDF, WebP, and GIF payloads MUST be allowed.
	validCases := []struct {
		name     string
		data     []byte
		declared string
		wantMIME string
	}{
		{"jpeg_xmp_with_xml_decl", append(bytes.Clone(jpegHeader), xmpWithXMLDecl...), "image/jpeg", "image/jpeg"},
		{"png_xmp_with_bom_xml_decl", append(bytes.Clone(pngHeader), xmpWithBOMBeforeXML...), "image/png", "image/png"},
		{"pdf_two_xmp_packets", append(append(bytes.Clone(pdfHeader), xmpWithoutXMLDecl...), append([]byte("\nendstream\n"), xmpWithXMLDecl...)...), "application/pdf", "application/pdf"},
		{"webp_xmp_after_binary_angle_bracket", append(append(bytes.Clone(webpHeader), []byte("<a\x00\x01")...), xmpWithXMLDecl...), "image/webp", "image/webp"},
		{"gif_xmp_without_xml_decl", append(append(bytes.Clone(gifHeader), []byte("<note>ok</note>")...), xmpWithoutXMLDecl...), "image/gif", "image/gif"},
	}
	for _, tc := range validCases {
		res, err := fileguard.Verify(tc.data, tc.declared)
		if err != nil || res.DetectedMIME != tc.wantMIME {
			t.Fatalf("valid %s = (%+v, %v), want %s", tc.name, res, err, tc.wantMIME)
		}
	}

	// 2. XXE, active markup, inline event handlers, bare <?xml, and malformed/unclosed XMP MUST be rejected.
	maliciousCases := []struct {
		name     string
		data     []byte
		declared string
	}{
		{
			"xxe_entity_inside_xmp",
			append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><!ENTITY xxe SYSTEM "file:///etc/passwd"></x:xmpmeta><?xpacket end="w"?>`)...),
			"application/pdf",
		},
		{
			"xxe_param_entity_outside_xmp",
			append(bytes.Clone(pngHeader), []byte(`<!ENTITY%pe SYSTEM "file:///etc/passwd">`)...),
			"image/png",
		},
		{
			"doctype_inside_xmp",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><!DOCTYPE rdf [<!ENTITY x "1">]></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"script_inside_xmp",
			append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><script>alert(1)</script></x:xmpmeta><?xpacket end="w"?>`)...),
			"application/pdf",
		},
		{
			"svg_inside_xmp",
			append(bytes.Clone(pngHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><svg onload=alert(1)/></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/png",
		},
		{
			"iframe_inside_xmp",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><iframe src="https://evil.example"/></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"javascript_scheme_inside_xmp",
			append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:Description rdf:about="javascript:alert(1)"/></x:xmpmeta><?xpacket end="w"?>`)...),
			"application/pdf",
		},
		{
			"vbscript_scheme_inside_xmp",
			append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:Description rdf:about="vbscript:msgbox(1)"/></x:xmpmeta><?xpacket end="w"?>`)...),
			"application/pdf",
		},
		{
			"event_handler_inside_xmp_quoted_gt",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:Description title="a>b" onclick="alert(1)"/></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"event_handler_outside_xmp",
			append(bytes.Clone(pngHeader), []byte(`<div title="a>b" onload="alert(1)">x</div>`)...),
			"image/png",
		},
		{
			"event_handler_in_xml_prolog",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0" onload="alert(1)"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"event_handler_in_xpacket_begin_pi",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" onload="alert(1)"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"bare_xml_polyglot_outside_xmp_jpeg",
			append(bytes.Clone(jpegHeader), []byte(`<?xml version="1.0" encoding="UTF-8"?><root/>`)...),
			"image/jpeg",
		},
		{
			"bare_xml_polyglot_outside_xmp_pdf",
			append(bytes.Clone(pdfHeader), []byte(`<?xml version="1.0"?><evil/>`)...),
			"application/pdf",
		},
		{
			"second_xml_decl_after_xmpmeta",
			append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><?xml version="1.0"?></x:xmpmeta><?xpacket end="w"?>`)...),
			"application/pdf",
		},
		{
			"unclosed_xpacket_with_xml",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta>`)...),
			"image/jpeg",
		},
		{
			"unclosed_xpacket_without_xml",
			append(bytes.Clone(pngHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta>`)...),
			"image/png",
		},
		{
			"unclosed_xpacket_header_pi",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"`)...),
			"image/jpeg",
		},
		{
			"xpacket_missing_begin_attr",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket id="W5M0MpCehiHzreSzNTczkc9d"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_malformed_close_not_pi",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket_bad?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_nested_begin_instead_of_end",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket begin=""?><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_missing_xmpmeta",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><other xmlns="adobe:ns:meta/"></other><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_spoofed_xmpmeta_tag_and_eof",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta_fake/><x:xmpmeta<?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_missing_closing_xmpmeta",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_missing_adobe_namespace",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><x:xmpmeta xmlns:x="https://other.example/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_non_xml_prolog",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?>junk<x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_extra_tag_in_xml_prolog",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><!DOCTYPE x?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_exceeds_max_packet_bytes",
			append(append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/">`+strings.Repeat(" ", 260<<10)+`</x:xmpmeta><?xpacket end="w"?>`)...), []byte("\n")...),
			"application/pdf",
		},
		{
			"xpacket_short_body_triggers_index_bounds",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?>x<?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xml_stylesheet_polyglot_in_png",
			append(bytes.Clone(pngHeader), []byte(`<?xml-stylesheet type="text/xsl" href="https://evil.example/x.xsl"?>`)...),
			"image/png",
		},
		{
			"xml_stylesheet_inside_xmp",
			append(bytes.Clone(pdfHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><?xml-stylesheet type="text/xsl" href="https://evil.example/x.xsl"?></x:xmpmeta><?xpacket end="w"?>`)...),
			"application/pdf",
		},
		{
			"xpacket_control_byte_in_body_with_event_handler",
			append(bytes.Clone(jpegHeader), []byte("<?xpacket begin=\"\"?><?xml version=\"1.0\"?><x:xmpmeta xmlns:x=\"adobe:ns:meta/\"><rdf:Description \x01 onclick=\"alert(1)\"/></x:xmpmeta><?xpacket end=\"w\"?>")...),
			"image/jpeg",
		},
		{
			"xpacket_control_byte_in_begin_pi",
			append(bytes.Clone(jpegHeader), []byte("<?xpacket begin=\"\x01\"?><x:xmpmeta xmlns:x=\"adobe:ns:meta/\"></x:xmpmeta><?xpacket end=\"w\"?>")...),
			"image/jpeg",
		},
		{
			"xpacket_gt_in_begin_pi",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="" >"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_trailing_non_whitespace_after_xmpmeta",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><meta http-equiv="refresh" content="0;url=https://evil.example"><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"xpacket_xlink_href_inside_xmp",
			append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:Description xlink:href="https://evil.example"/></x:xmpmeta><?xpacket end="w"?>`)...),
			"image/jpeg",
		},
		{
			"gif_polyglot_details_with_control_byte",
			append(bytes.Clone(gifHeader), []byte("<details \x01 open ontoggle=alert(1)>")...),
			"image/gif",
		},
	}
	for _, tc := range maliciousCases {
		if _, err := fileguard.Verify(tc.data, tc.declared); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("malicious %s err = %v, want ErrUnsafeContent", tc.name, err)
		}
	}
}

func TestVerify_ImagePolyglotScanBytesAndTruncatedXMP(t *testing.T) {
	t.Parallel()

	jpegHeader := []byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x10}
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00}
	gifHeader := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00")
	webpHeader := []byte("RIFF\x24\x00\x00\x00WEBP")
	pdfHeader := []byte("%PDF-1.7\n")

	t.Run("entropy_after_header_passes_with_cap_and_reverts_on_zero", func(t *testing.T) {
		t.Parallel()

		entropyTail := append(bytes.Repeat([]byte{0x41, 0x42, 0x43, 0x44}, 1030), []byte("<script>entropy</script>javascript:x")...)
		jpegWithEntropy := append(bytes.Clone(jpegHeader), entropyTail...)
		pngWithEntropy := append(bytes.Clone(pngHeader), entropyTail...)

		// Default (0) scans full buffer and rejects.
		if _, err := fileguard.Verify(jpegWithEntropy, "image/jpeg"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("default jpeg entropy err = %v, want ErrUnsafeContent", err)
		}
		// Negative value is ignored; 0 resets back to full-buffer scan.
		if _, err := fileguard.Verify(jpegWithEntropy, "image/jpeg",
			fileguard.WithImagePolyglotScanBytes(4096),
			fileguard.WithImagePolyglotScanBytes(-1),
			fileguard.WithImagePolyglotScanBytes(0),
		); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("reset-to-zero jpeg entropy err = %v, want ErrUnsafeContent", err)
		}

		// Opt-in 4096-byte header scan allows both JPEG and PNG with compressed entropy past 4 KiB.
		if res, err := fileguard.Verify(jpegWithEntropy, "image/jpeg", fileguard.WithImagePolyglotScanBytes(4096), fileguard.WithImagePolyglotScanBytes(-10)); err != nil || res.DetectedMIME != "image/jpeg" {
			t.Fatalf("bounded jpeg entropy = (%+v, %v)", res, err)
		}
		if res, err := fileguard.Verify(pngWithEntropy, "image/png", fileguard.WithImagePolyglotScanBytes(4096)); err != nil || res.DetectedMIME != "image/png" {
			t.Fatalf("bounded png entropy = (%+v, %v)", res, err)
		}

		// Non-image PDF continues full-buffer polyglot scan even when WithImagePolyglotScanBytes is set.
		pdfWithLateScript := append(bytes.Clone(pdfHeader), entropyTail...)
		if _, err := fileguard.Verify(pdfWithLateScript, "application/pdf", fileguard.WithImagePolyglotScanBytes(4096)); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("pdf late script err = %v, want ErrUnsafeContent", err)
		}
	})

	t.Run("polyglot_inside_scanned_header_still_rejected", func(t *testing.T) {
		t.Parallel()

		pad := bytes.Repeat([]byte("Z"), 5000)
		for _, tc := range []struct {
			name     string
			data     []byte
			declared string
		}{
			{"jpeg_svg", append(append(bytes.Clone(jpegHeader), []byte("<svg onload=alert(1)>")...), pad...), "image/jpeg"},
			{"png_script", append(append(bytes.Clone(pngHeader), []byte("<script>alert(1)</script>")...), pad...), "image/png"},
			{"gif_javascript", append(append(bytes.Clone(gifHeader), []byte("javascript:alert(1)")...), pad...), "image/gif"},
			{"webp_xml", append(append(bytes.Clone(webpHeader), []byte(`<?xml version="1.0"?><x/>`)...), pad...), "image/webp"},
		} {
			if _, err := fileguard.Verify(tc.data, tc.declared, fileguard.WithImagePolyglotScanBytes(4096)); !errors.Is(err, fileguard.ErrUnsafeContent) {
				t.Fatalf("%s err = %v, want ErrUnsafeContent", tc.name, err)
			}
		}
	})

	t.Run("large_valid_xmp_and_truncation_boundaries", func(t *testing.T) {
		t.Parallel()

		// 1. >4 KiB Adobe XMP packet with UTF-8 metadata (cut mid-body).
		largeXMP := []byte(
			"<?xpacket begin=\"\xef\xbb\xbf\" id=\"W5M0MpCehiHzreSzNTczkc9d\"?>\n" +
				"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
				"<x:xmpmeta xmlns:x=\"adobe:ns:meta/\" x:xmptk=\"XMP Core 6.0\">\n" +
				"  <rdf:RDF xmlns:rdf=\"http://www.w3.org/1999/02/22-rdf-syntax-ns#\">\n" +
				"    <rdf:Description dc:rights=\"\u00a9 2026 Studio\">" + strings.Repeat("photo metadata ", 400) + "</rdf:Description>\n" +
				"  </rdf:RDF>\n</x:xmpmeta>\n<?xpacket end=\"w\"?>",
		)
		jpegLargeXMP := append(bytes.Clone(jpegHeader), largeXMP...)
		if res, err := fileguard.Verify(jpegLargeXMP, "image/jpeg", fileguard.WithImagePolyglotScanBytes(4096)); err != nil || res.DetectedMIME != "image/jpeg" {
			t.Fatalf("jpeg large XMP = (%+v, %v)", res, err)
		}
		pngLargeXMP := append(bytes.Clone(pngHeader), largeXMP...)
		if res, err := fileguard.Verify(pngLargeXMP, "image/png", fileguard.WithImagePolyglotScanBytes(4096)); err != nil || res.DetectedMIME != "image/png" {
			t.Fatalf("png large XMP = (%+v, %v)", res, err)
		}

		// 2. Multi-byte UTF-8 runes (2-byte, 3-byte E0/E2, 4-byte F0) split right across the scan boundary.
		for _, tc := range []struct {
			name string
			rune string
			cut  int // bytes of rune kept before boundary
		}{
			{"2byte_copyright", "\u00a9", 1},    // C2 | A9
			{"3byte_e0_sam", "\u0905", 1},       // E0 | A4 85
			{"3byte_emdash", "\u2014", 2},       // E2 80 | 94
			{"4byte_f0_emoji", "\U0001F600", 1}, // F0 | 9F 98 80
			{"4byte_f0_emoji2", "\U0001F600", 3},
		} {
			prefix := append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">`)...)
			// Pad so the rune starts at (256 - tc.cut) bytes.
			padLen := 256 - tc.cut - len(prefix)
			payload := append(prefix, bytes.Repeat([]byte("a"), padLen)...)
			payload = append(payload, []byte(tc.rune)...)
			payload = append(payload, []byte("</x:xmpmeta><?xpacket end=\"w\"?>")...)
			if _, err := fileguard.Verify(payload, "image/jpeg", fileguard.WithImagePolyglotScanBytes(256)); err != nil {
				t.Fatalf("split utf8 %s err = %v", tc.name, err)
			}
		}

		// 3. Exact boundary cuts: mid-open-PI, prolog-only, truncated <?xml, mid-<x:xmpmeta, post-</x:xmpmeta> trailer, mid-close-PI, exact <?xpacket at close.
		tailPad := bytes.Repeat([]byte(" "), 128)
		boundaryCases := []struct {
			name   string
			prefix []byte
			cap    int
		}{
			{
				"mid_open_pi",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin="\xef\xbb\xbf" id="W5M0`)...),
				len(jpegHeader) + 24,
			},
			{
				"empty_prolog_at_cut",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?>   `)...),
				len(jpegHeader) + 23,
			},
			{
				"partial_xmpmeta_prolog_at_cut",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmp`)...),
				len(jpegHeader) + 26,
			},
			{
				"partial_xml_decl_prefix_at_cut",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xm`)...),
				len(jpegHeader) + 24,
			},
			{
				"truncated_xml_decl_at_cut",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"`)...),
				len(jpegHeader) + 39,
			},
			{
				"complete_xml_decl_and_partial_xmpmeta_at_cut",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?>`+"\n<x:xmp")...),
				len(jpegHeader) + 48,
			},
			{
				"complete_xml_decl_only_at_cut",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><?xml version="1.0"?>  `)...),
				len(jpegHeader) + 43,
			},
			{
				"mid_xmpmeta_open_tag_before_gt",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:`)...),
				len(jpegHeader) + 49,
			},
			{
				"after_close_xmpmeta_whitespace_only",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta>   `)...),
				len(jpegHeader) + 71,
			},
			{
				"after_close_xmpmeta_partial_xpacket",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta> <?xpac`)...),
				len(jpegHeader) + 75,
			},
			{
				"mid_close_pi_exact_xpacket",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket`)...),
				len(jpegHeader) + 77,
			},
			{
				"mid_close_pi_with_end_attr",
				append(bytes.Clone(jpegHeader), []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket end="w"`)...),
				len(jpegHeader) + 85,
			},
		}
		for _, tc := range boundaryCases {
			full := append(bytes.Clone(tc.prefix), tailPad...)
			if _, err := fileguard.Verify(full, "image/jpeg", fileguard.WithImagePolyglotScanBytes(tc.cap)); err != nil {
				t.Fatalf("boundary %s err = %v", tc.name, err)
			}
		}
	})

	t.Run("malicious_truncated_xmp_still_rejected", func(t *testing.T) {
		t.Parallel()

		pad := bytes.Repeat([]byte(" "), 5000)
		badCases := []struct {
			name string
			body []byte
			cap  int
		}{
			{"script_inside_truncated_xmp", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"><script>alert(1)</script>`), 4096},
			{"svg_inside_truncated_xmp", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"><svg onload=alert(1)/>`), 4096},
			{"js_inside_truncated_xmp", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">javascript:alert(1)`), 4096},
			{"missing_adobe_ns_after_gt", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="https://other.example/">data`), 4096},
			{"missing_adobe_ns_overlong_open_tag", []byte(`<?xpacket begin=""?><x:xmpmeta ` + strings.Repeat("a", 300)), 4096},
			{"bad_prolog_before_xmpmeta", []byte(`<?xpacket begin=""?>junk<x:xmpmeta xmlns:x="adobe:ns:meta/">`), 4096},
			{"bad_prolog_no_xmpmeta_overlong", []byte(`<?xpacket begin=""?>` + strings.Repeat(" ", 300)), 4096},
			{"bad_prolog_no_xmpmeta_junk", []byte(`<?xpacket begin=""?>junk`), 128},
			{"bad_prolog_xml_stylesheet", []byte(`<?xpacket begin=""?><?xml-stylesheet href=x`), 128},
			{"bad_prolog_xml_event_handler", []byte(`<?xpacket begin=""?><?xml version="1.0" onload=alert(1)`), 128},
			{"bad_prolog_xml_closed_then_bad_decl", []byte(`<?xpacket begin=""?><?xml version="1.0" onload=alert(1)?>`), 128},
			{"bad_prolog_xml_closed_then_evil", []byte(`<?xpacket begin=""?><?xml version="1.0"?><other/>`), 128},
			{"bad_trailer_after_close_xmpmeta", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><script>x</script>`), 4096},
			{"missing_adobe_ns_with_close_xmpmeta", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="urn:other"></x:xmpmeta>  `), 4096},
			{"control_byte_in_truncated_body", []byte("<?xpacket begin=\"\"?><x:xmpmeta xmlns:x=\"adobe:ns:meta/\">\x01"), 4096},
			{"invalid_utf8_ff_in_truncated_body", append([]byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">`), 0xFF, 0xFE, 'x', 'y', 'z'), 4096},
			{"invalid_utf8_overlong_at_cut", append([]byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">`), 0xE0, 0x80), len(jpegHeader) + 58},
			{"invalid_utf8_2byte_too_long", append([]byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">`), 0xC2, 0x20, 0x20), len(jpegHeader) + 59},
			{"open_pi_overlong_no_close", []byte(`<?xpacket begin="" ` + strings.Repeat("a", 300)), 4096},
			{"open_pi_malformed_with_close", []byte(`<?xpacket id="missing-begin"?>`), 128},
			{"open_pi_with_invalid_utf8", append([]byte(`<?xpacket begin="`), 0xFF, 0xFE), len(jpegHeader) + 19},
			{"close_pi_nested_begin", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket begin=""`), len(jpegHeader) + 86},
			{"close_pi_not_xpacket_space", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/"></x:xmpmeta><?xpacket_bad`), len(jpegHeader) + 81},
			{"unclosed_xmp_in_small_untruncated_image", []byte(`<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">`), 8192},
		}
		for _, tc := range badCases {
			data := append(bytes.Clone(jpegHeader), tc.body...)
			if tc.name != "unclosed_xmp_in_small_untruncated_image" {
				data = append(data, pad...)
			}
			if _, err := fileguard.Verify(data, "image/jpeg", fileguard.WithImagePolyglotScanBytes(tc.cap)); !errors.Is(err, fileguard.ErrUnsafeContent) {
				t.Fatalf("bad truncated XMP %s err = %v, want ErrUnsafeContent", tc.name, err)
			}
		}
	})
}

func TestVerify_TextMarkupPrefixBytesAndBinarySmuggling(t *testing.T) {
	t.Parallel()

	t.Run("shopify_csv_with_html_columns_passes_in_prefix_mode", func(t *testing.T) {
		t.Parallel()

		shopifyCSV := []byte("Handle,Title,Body (HTML),Vendor,Price\n" +
			"classic-tee,\"Classic Tee\",\"<p>100% organic cotton</p><img src=\"\"https://cdn.example.com/tee.jpg\"\"><a href=\"\"https://example.com\"\">Size guide</a><header>Promo</header><!-- note --><iframe src=\"\"https://youtube.com/embed/1\"\"></iframe>\",AcmeStore,499\n")

		// Default (0) scans entire body and rejects HTML tags.
		if _, err := fileguard.Verify(shopifyCSV, "text/csv"); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("default shopifyCSV err = %v, want ErrUnsafeContent", err)
		}
		// Reset to 0 restores full-body scan; negative value is ignored.
		if _, err := fileguard.Verify(shopifyCSV, "text/csv",
			fileguard.WithTextMarkupPrefixBytes(64),
			fileguard.WithTextMarkupPrefixBytes(-1),
			fileguard.WithTextMarkupPrefixBytes(0),
		); !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("reset-to-zero shopifyCSV err = %v, want ErrUnsafeContent", err)
		}

		// Opt-in prefix-only mode accepts UTF-8, UTF-8 BOM, whitespace-only, non-matching tag-like prose, and legacy CP1252 Shopify CSVs.
		for _, tc := range []struct {
			name     string
			data     []byte
			declared string
			opts     []fileguard.Option
		}{
			{"utf8_shopify_csv", shopifyCSV, "text/csv", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64), fileguard.WithTextMarkupPrefixBytes(-5), fileguard.WithAllowedMIMEs("text/csv")}},
			{"utf8_bom_shopify_csv", append([]byte{0xEF, 0xBB, 0xBF}, shopifyCSV...), "text/csv", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"utf8_non_ascii_leading_header_csv", []byte("\u00c9clair,Body (HTML)\nPastry,\"<p>Rich cream</p>\"\n"), "text/csv", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"header_tag_not_head_and_html_ident", []byte("id,col\n1,<header>ok</header> <html_summary>\n"), "text/csv", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"leading_benign_math_expr", []byte("<math + x\n"), "text/plain", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"leading_benign_header_tag", []byte("<header>ok</header>\n"), "text/plain", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"leading_non_tag_lt_digit", []byte("<123,col\n"), "text/plain", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"leading_unclosed_nested_lt", []byte("<foo <bar>\n"), "text/plain", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"whitespace_only", []byte("  \t\r\n  "), "text/plain", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64)}},
			{"cp1252_leading_high_byte_csv", []byte("\xe9,Body (HTML)\nJos\xe9,\"<p>Hola</p><a href='https://example.com'>x</a>\"\n"), "text/csv", []fileguard.Option{fileguard.WithTextMarkupPrefixBytes(64), fileguard.WithAllowLegacySingleByteCSV(true)}},
		} {
			res, err := fileguard.Verify(tc.data, tc.declared, tc.opts...)
			if err != nil || res.DetectedMIME != "text/plain" {
				t.Fatalf("%s = (%+v, %v), want text/plain", tc.name, res, err)
			}
		}

		// Binary control bytes without active markup still classify as application/octet-stream (not text/plain).
		if res, err := fileguard.Verify([]byte("\x01\x02\x03plain"), "application/octet-stream", fileguard.WithTextMarkupPrefixBytes(64)); err != nil || res.DetectedMIME != "application/octet-stream" {
			t.Fatalf("binary control prefix = (%+v, %v), want application/octet-stream", res, err)
		}
		// Non-UTF16 payload containing a NUL byte passes prefix check and classifies as application/octet-stream.
		if res, err := fileguard.Verify([]byte("plain\x00binary"), "application/octet-stream", fileguard.WithTextMarkupPrefixBytes(64)); err != nil || res.DetectedMIME != "application/octet-stream" {
			t.Fatalf("nul binary = (%+v, %v), want application/octet-stream", res, err)
		}
	})

	t.Run("active_document_prefixes_comments_php_binary_magic_and_detect_content_type_blocked", func(t *testing.T) {
		t.Parallel()

		encodeUTF16Runes := func(runes []rune, le, withBOM bool) []byte {
			var out []byte
			if withBOM {
				if le {
					out = append(out, 0xFF, 0xFE)
				} else {
					out = append(out, 0xFE, 0xFF)
				}
			}
			for _, r := range runes {
				u := uint16(r)
				if le {
					out = append(out, byte(u), byte(u>>8))
				} else {
					out = append(out, byte(u>>8), byte(u))
				}
			}
			return out
		}
		encodeUTF16 := func(s string, le, withBOM bool) []byte {
			return encodeUTF16Runes([]rune(s), le, withBOM)
		}
		repeatRune := func(r rune, n int, suffix string) []rune {
			out := make([]rune, 0, n+len(suffix))
			for range n {
				out = append(out, r)
			}
			for _, sr := range suffix {
				out = append(out, sr)
			}
			return out
		}

		blocked := []struct {
			name string
			data []byte
			n    int
		}{
			{"doctype", []byte("<!DOCTYPE html><html></html>"), 64},
			{"html", []byte("<html><body>hi</body></html>"), 64},
			{"svg", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), 64},
			{"script", []byte("<script>alert(1)</script>"), 64},
			{"xml", []byte(`<?xml version="1.0"?><root/>`), 64},
			{"php", []byte("<?php system($_GET['x']); ?>"), 64},
			{"php_short_echo", []byte("<?=$x?>"), 64},
			{"php_within_prefix", []byte("hello <?php echo 1; ?>"), 64},
			{"iframe", []byte("<iframe src='https://evil.example'></iframe>"), 64},
			{"body", []byte("<body>hi</body>"), 64},
			{"head", []byte("<head><title>x</title></head>"), 64},
			{"object", []byte("<object data='x'></object>"), 64},
			{"embed", []byte("<embed src='x'>"), 64},
			{"applet", []byte("row1,<applet code='Evil.class'></applet>"), 64},
			{"frameset", []byte("row1,<frameset><frame src='javascript:alert(1)'></frameset>"), 64},
			{"foreignobject", []byte("row1,<foreignObject></foreignObject>"), 64},
			{"entity", []byte(`<!ENTITY xxe SYSTEM "file:///etc/passwd">`), 64},
			{"entity_param", []byte(`<!ENTITY%pe SYSTEM "file:///etc/passwd">`), 64},
			{"ns_svg_script", []byte(`<svg:script>alert(1)</svg:script>`), 64},
			{"leading_img_onerror", []byte(`<img src=x onerror=alert(1)>`), 64},
			{"leading_details_ontoggle", []byte(`<details open ontoggle=alert(1)>`), 64},
			{"leading_meta_refresh", []byte(`<meta http-equiv="refresh" content="0;url=javascript:alert(1)">`), 64},
			{"leading_anchor_slash_js", []byte(`<a/href="javascript:alert(1)">click</a>`), 64},
			{"leading_style_slash_onload", []byte(`<style/onload=alert(1)>`), 64},
			{"leading_p_slash_onclick", []byte(`<p/onclick=alert(1)>hi</p>`), 64},
			{"leading_div_tab_padding_script", []byte("<div\tclass=\"" + strings.Repeat(" ", 120) + "\"><script>alert(1)</script></div>"), 64},
			{"leading_custom_tag_quoted_gt_onclick", []byte(`<custom title=">" onclick=alert(1)>hi</custom>`), 64},
			{"leading_custom_tag_xlink", []byte(`<custom xlink:href="javascript:alert(1)">`), 64},
			{"leading_comment_before_html", []byte("<!-- comment --><html></html>"), 64},
			{"leading_comment_unclosed", []byte("<!-- unclosed comment"), 64},
			{"leading_bom_ctrl_format_space_before_svg", []byte("\xEF\xBB\xBF\xEF\xBB\xBF\x00\x7F\u00A0\u0085\u200B\u202E  <svg/>"), 64},
			{"leading_bom_detect_content_type_p", []byte("\xEF\xBB\xBF<p>hidden html fragment</p>"), 64},
			{"leading_bom_tiny_prefix_p", []byte("\xEF\xBB\xBF<p>hidden html fragment</p>"), 2},
			{"leading_bom_unclosed_p_detect_content_type", []byte("\xEF\xBB\xBF<p hidden html fragment without closing bracket"), 2},
			{"tiny_prefix_detect_content_type_fallback", []byte("<p>hidden html fragment</p>"), 2},
			{"raw_mz_pe", append([]byte("MZ\x90\x00"), bytes.Repeat([]byte{0x00}, 16)...), 64},
			{"raw_elf", append([]byte{0x7F, 'E', 'L', 'F'}, bytes.Repeat([]byte{0x00}, 16)...), 64},
			{"bom_mz_pe", []byte("\xEF\xBB\xBFMZ\x90\x00"), 64},
			{"bom_elf", []byte("\xEF\xBB\xBF\x7FELF"), 64},
			{"bom_zip", []byte("\xEF\xBB\xBFPK\x03\x04dummy"), 64},
			{"bom_pdf", []byte("\xEF\xBB\xBF%PDF-1.7"), 64},
			{"bom_png", append([]byte("\xEF\xBB\xBF"), 0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'), 64},
			{"bom_jpeg", []byte("\xEF\xBB\xBF\xFF\xD8\xFF\xE0"), 64},
			{"bom_gif", []byte("\xEF\xBB\xBFGIF89a"), 64},
			{"bom_webp", []byte("\xEF\xBB\xBFRIFF\x24\x00\x00\x00WEBP"), 64},
			{"utf16le_bom_padded_script", encodeUTF16(strings.Repeat(" ", 300)+"<script>alert(1)</script>", true, true), 64},
			{"utf16le_nbsp_padded_script", encodeUTF16Runes(repeatRune('\u00A0', 300, "<script>alert(1)</script>"), true, true), 64},
			{"utf16be_zwsp_padded_php", encodeUTF16Runes(repeatRune('\u200B', 300, "<?php echo 1; ?>"), false, true), 64},
			{"utf16be_bom_php", encodeUTF16("  <?php echo 1; ?>", false, true), 64},
			{"utf16le_large_prefix_no_overflow", encodeUTF16("  <script>alert(1)</script>", true, true), math.MaxInt/2 - 33},
			{"utf16le_max_int_prefix_no_overflow", encodeUTF16("  <script>alert(1)</script>", true, true), math.MaxInt},
			{"utf16le_large_mid_prefix_cap", encodeUTF16(strings.Repeat("x", 260)+"<script>alert(1)</script>"+strings.Repeat("y", 400), true, false), 300},
		}
		for _, tc := range blocked {
			if _, err := fileguard.Verify(tc.data, "text/csv", fileguard.WithTextMarkupPrefixBytes(tc.n)); !errors.Is(err, fileguard.ErrUnsafeContent) {
				t.Fatalf("blocked %s err = %v, want ErrUnsafeContent", tc.name, err)
			}
		}
		// Large mid-prefix scan cap branch (< len(data)/2) on a clean UTF-16-like buffer with NUL bytes.
		cleanWithNul := append(bytes.Repeat([]byte("a"), 2000), 0x00)
		if res, err := fileguard.Verify(cleanWithNul, "application/octet-stream", fileguard.WithTextMarkupPrefixBytes(300)); err != nil || res.DetectedMIME != "application/octet-stream" {
			t.Fatalf("cleanWithNul large prefix = (%+v, %v), want application/octet-stream", res, err)
		}
	})
}

func TestVerify_MaxZipEntryBytesAndOOXMLSpoofedHeaderGuard(t *testing.T) {
	t.Parallel()

	const xlsxMIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

	// 1. Multi-entry OOXML where each entry <= 1024 B while total uncompressed > 1024 B passes.
	validXLSX := buildZip(t, map[string][]byte{
		"[Content_Types].xml":      []byte("<Types/>"),
		"xl/workbook.xml":          []byte("<workbook/>"),
		"xl/worksheets/sheet1.xml": bytes.Repeat([]byte("a"), 900),
		"xl/worksheets/sheet2.xml": bytes.Repeat([]byte("b"), 900),
	})
	res, err := fileguard.Verify(
		validXLSX,
		xlsxMIME,
		fileguard.WithMaxUncompressedBytes(50<<20),
		fileguard.WithMaxZipEntryBytes(1024),
		fileguard.WithMaxZipEntryBytes(-5),
	)
	if err != nil || res.DetectedMIME != xlsxMIME {
		t.Fatalf("valid bounded XLSX = (%+v, %v)", res, err)
	}

	// 2. Honest single entry > maxEntryBytes rejected with ErrZipBomb even when total archive & ratio stay well within limits.
	// Include a non-compressible random-like stored entry so compression ratio stays very low (< 5x).
	overEntryXLSX := buildZip(t, map[string][]byte{
		"[Content_Types].xml":      []byte("<Types/>"),
		"xl/workbook.xml":          []byte("<workbook/>"),
		"xl/worksheets/sheet1.xml": bytes.Repeat([]byte("<c>12345678</c>"), 200), // 3000 bytes > 1024
	})
	if _, err := fileguard.Verify(
		overEntryXLSX,
		xlsxMIME,
		fileguard.WithMaxUncompressedBytes(50<<20),
		fileguard.WithMaxCompressionRatio(1000.0),
		fileguard.WithMaxZipEntryBytes(1024),
	); !errors.Is(err, fileguard.ErrZipBomb) {
		t.Fatalf("over-entry XLSX err = %v, want ErrZipBomb", err)
	}

	// Resetting WithMaxZipEntryBytes(0) disables the separate per-entry cap.
	if res, err := fileguard.Verify(
		overEntryXLSX,
		xlsxMIME,
		fileguard.WithMaxUncompressedBytes(50<<20),
		fileguard.WithMaxCompressionRatio(1000.0),
		fileguard.WithMaxZipEntryBytes(1024),
		fileguard.WithMaxZipEntryBytes(0),
	); err != nil || res.DetectedMIME != xlsxMIME {
		t.Fatalf("reset WithMaxZipEntryBytes(0) = (%+v, %v)", res, err)
	}

	// 3. Spoofed UncompressedSize64 (both < maxEntryBytes and == maxEntryBytes) while real DEFLATE inflates past maxEntryBytes
	//    and cumulative archive size & compression ratio stay well within limits -> MUST fail closed!
	for _, spoofedSize := range []uint32{100, 1024} {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, entry := range []zipEntry{
			{name: "[Content_Types].xml", content: []byte("<Types/>")},
			{name: "xl/workbook.xml", content: []byte("<workbook/>")},
			{name: "xl/worksheets/sheet1.xml", content: bytes.Repeat([]byte("<row><c>ABCDEFGH</c></row>"), 200)}, // 5200 bytes
		} {
			w, err := zw.Create(entry.name)
			if err != nil {
				t.Fatalf("zip create %q: %v", entry.name, err)
			}
			if _, err := w.Write(entry.content); err != nil {
				t.Fatalf("zip write %q: %v", entry.name, err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zip close: %v", err)
		}
		spoofed := bytes.Clone(buf.Bytes())
		// Locate central directory entry for sheet1.xml and spoof UncompressedSize.
		targetName := []byte("xl/worksheets/sheet1.xml")
		searchFrom := bytes.Index(spoofed, []byte{'P', 'K', 0x01, 0x02})
		for searchFrom >= 0 {
			rel := bytes.Index(spoofed[searchFrom:], []byte{'P', 'K', 0x01, 0x02})
			if rel < 0 {
				break
			}
			cdPos := searchFrom + rel
			nameLen := int(binary.LittleEndian.Uint16(spoofed[cdPos+28 : cdPos+30]))
			if bytes.Equal(spoofed[cdPos+46:cdPos+46+nameLen], targetName) {
				binary.LittleEndian.PutUint32(spoofed[cdPos+24:cdPos+28], spoofedSize)
				break
			}
			searchFrom = cdPos + 4
		}

		if _, err := fileguard.Verify(
			spoofed,
			xlsxMIME,
			fileguard.WithMaxUncompressedBytes(50<<20),
			fileguard.WithMaxCompressionRatio(1000.0),
			fileguard.WithMaxZipEntryBytes(1024),
		); !errors.Is(err, fileguard.ErrZipBomb) && !errors.Is(err, fileguard.ErrUnsafeContent) {
			t.Fatalf("spoofedSize=%d: err = %v, want ErrZipBomb or ErrUnsafeContent on spoofed OOXML entry inflating past maxEntryBytes", spoofedSize, err)
		}
	}
}

func ExampleVerify() {
	pdf := []byte("%PDF-1.7\n%sample")
	res, err := fileguard.Verify(pdf, "application/pdf", fileguard.WithAllowedMIMEs("application/pdf"))
	fmt.Printf("mime=%s err=%v\n", res.DetectedMIME, err)
	// Output:
	// mime=application/pdf err=<nil>
}

func ExampleWithAllowPDFActiveContent() {
	pdf := []byte("%PDF-1.7\n1 0 obj << /Type /Catalog /OpenAction << /S /JavaScript /JS (app.alert(1)) >> >> endobj")

	_, err := fileguard.Verify(pdf, "application/pdf")
	fmt.Println("default:", errors.Is(err, fileguard.ErrUnsafeContent))

	res, err := fileguard.Verify(pdf, "application/pdf", fileguard.WithAllowPDFActiveContent(true))
	fmt.Println("opted in:", res.DetectedMIME, err)
	// Output:
	// default: true
	// opted in: application/pdf <nil>
}
