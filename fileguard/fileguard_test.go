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
	"testing"

	"github.com/abeta-dev/go-libs/fileguard"
)

func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %q: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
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

func ExampleVerify() {
	pdf := []byte("%PDF-1.7\n%sample")
	res, err := fileguard.Verify(pdf, "application/pdf", fileguard.WithAllowedMIMEs("application/pdf"))
	fmt.Printf("mime=%s err=%v\n", res.DetectedMIME, err)
	// Output:
	// mime=application/pdf err=<nil>
}
