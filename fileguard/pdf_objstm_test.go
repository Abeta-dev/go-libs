// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"compress/zlib"
	"errors"
	"strings"
	"testing"
)

func deflate(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pdfWithObjStm(dict string, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	b.WriteString("5 0 obj\n<< " + dict + " >>\nstream\r\n")
	b.Write(body)
	b.WriteString("\nendstream\nendobj\ntrailer << /Root 1 0 R >>\n%%EOF\n")
	return b.Bytes()
}

const objStmDict = "/Type /ObjStm /N 1 /First 4 /Filter /FlateDecode /Length 99"

func TestVerify_RejectsActiveContentInCompressedObjectStream(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"flate":              objStmDict,
		"abbreviated filter": "/Type /ObjStm /N 1 /First 4 /Filter /Fl",
		"filter array":       "/Type/ObjStm/N 1/First 4/Filter[/FlateDecode]",
		"hex-escaped type":   "/Type /Obj#53tm /N 1 /First 4 /Filter /FlateDecode",
		"nested dict":        "/Type /ObjStm /N 1 /First 4 /Filter /FlateDecode /Extends << /K 1 >>",
	}
	// Padding makes flate pick a compressed block, so the name is not visible
	// to the raw byte scan.
	payload := deflate(t, strings.Repeat("4 0 << /Type /Page >> ", 64)+"3 0 << /S /JavaScript /JS (app.alert(1)) >>")
	if bytes.Contains(payload, []byte("JavaScript")) {
		t.Fatal("test payload must hide the name from the raw scan")
	}
	for name, dict := range cases {
		_, err := Verify(pdfWithObjStm(dict, payload), "application/pdf")
		if !errors.Is(err, ErrUnsafeContent) || !strings.Contains(err.Error(), "/JavaScript in an object stream") {
			t.Errorf("%s: expected object-stream rejection, got %v", name, err)
		}
	}
}

func TestVerify_AcceptsBenignCompressedObjectStreams(t *testing.T) {
	t.Parallel()

	benign := deflate(t, "3 0 << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>")
	cases := map[string][]byte{
		"benign object stream":  pdfWithObjStm(objStmDict, benign),
		"uncompressed objstm":   pdfWithObjStm("/Type /ObjStm /N 1 /First 4", []byte("3 0 << /Type /Page >>")),
		"other flate stream":    pdfWithObjStm("/Filter /FlateDecode /Length 10", []byte("not zlib at all")),
		"stream not after dict": []byte("%PDF-1.7\n(text) stream\nendstream\n%%EOF\n"),
		"truncated objstm":      pdfWithObjStm(objStmDict, benign[:len(benign)-4]),
	}
	for name, data := range cases {
		if _, err := Verify(data, "application/pdf"); err != nil {
			t.Errorf("%s: expected PDF to pass, got %v", name, err)
		}
	}
}

func TestVerify_ObjectStreamFailsClosed(t *testing.T) {
	t.Parallel()

	payload := deflate(t, "3 0 << /Type /Page >>")
	cases := map[string][]byte{
		"lzw filter":   pdfWithObjStm("/Type /ObjStm /Filter /LZWDecode", payload),
		"filter chain": pdfWithObjStm("/Type /ObjStm /Filter [/ASCII85Decode /FlateDecode]", payload),
		"predictor":    pdfWithObjStm(objStmDict+" /DecodeParms << /Predictor 12 >>", payload),
		"not zlib":     pdfWithObjStm(objStmDict, []byte("definitely not zlib")),
		"corrupt zlib": pdfWithObjStm(objStmDict, append(payload[:2:2], bytes.Repeat([]byte{0xff}, 16)...)),
	}
	for name, data := range cases {
		_, err := Verify(data, "application/pdf")
		if !errors.Is(err, ErrUnsafeContent) || !strings.Contains(err.Error(), "object stream") {
			t.Errorf("%s: expected fail-closed rejection, got %v", name, err)
		}
	}
}

func TestVerify_ObjectStreamInflationIsBounded(t *testing.T) {
	t.Parallel()

	bomb := deflate(t, strings.Repeat("A", 4096))
	_, err := New(WithMaxUncompressedBytes(1024)).Verify(pdfWithObjStm(objStmDict, bomb), "application/pdf")
	if !errors.Is(err, ErrZipBomb) {
		t.Fatalf("expected ErrZipBomb, got %v", err)
	}

	two := append(pdfWithObjStm(objStmDict, deflate(t, strings.Repeat("B", 700))), pdfWithObjStm(objStmDict, deflate(t, strings.Repeat("C", 700)))...)
	if _, err := New(WithMaxUncompressedBytes(1024)).Verify(two, "application/pdf"); !errors.Is(err, ErrZipBomb) {
		t.Fatalf("expected the budget to be shared across streams, got %v", err)
	}
}

func TestVerify_ObjectStreamOptOut(t *testing.T) {
	t.Parallel()

	data := pdfWithObjStm(objStmDict, []byte("not zlib"))
	if _, err := New(WithAllowPDFActiveContent(true)).Verify(data, "application/pdf"); err != nil {
		t.Fatalf("opt-out should skip object stream inspection, got %v", err)
	}
}

func TestPDFStreamHelpers(t *testing.T) {
	t.Parallel()

	if got := pdfStreamDict([]byte(">> stream"), 3); got != nil {
		t.Errorf("unbalanced dict should return nil, got %q", got)
	}
	if got := pdfStreamDict([]byte("x stream"), 2); got != nil {
		t.Errorf("no dict should return nil, got %q", got)
	}
	if got := string(pdfStreamBody([]byte("stream\nabc"), 0)); got != "abc" {
		t.Errorf("body without endstream = %q", got)
	}
	if got := string(pdfStreamBody([]byte("stream\rabc endstream"), 0)); got != "abc " {
		t.Errorf("body after bare CR = %q", got)
	}
	names := pdfDictNames([]byte("<< /" + strings.Repeat("Z", 40) + " /Type /ObjStm / >>"))
	if _, ok := names["ObjStm"]; !ok || len(names) != 2 {
		t.Errorf("dict names = %v", names)
	}
}
