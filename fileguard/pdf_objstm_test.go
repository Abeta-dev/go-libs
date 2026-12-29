// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/adler32"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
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

// objStmContent lays objects out the way a PDF writer does: a header of
// "object-number offset" pairs, then the objects. It returns the content and
// the /First offset.
func objStmContent(objs ...string) (string, int) {
	var header, body strings.Builder
	for i, o := range objs {
		fmt.Fprintf(&header, "%d %d ", i+3, body.Len())
		body.WriteString(o + "\n")
	}
	return header.String() + body.String(), header.Len()
}

const objStmDict = "/Type /ObjStm /N 1 /First 4 /Filter /FlateDecode /Length 99"

// jsObjects is object-stream content whose JavaScript action is hidden from
// the raw scan once deflated: the padding makes flate pick a compressed block.
var jsObjects = strings.Repeat("4 0 << /Type /Page >> ", 64) + "3 0 << /S /JavaScript /JS (app.alert(1)) >>"

func hiddenJS(t *testing.T) []byte {
	t.Helper()
	payload := deflate(t, jsObjects)
	if bytes.Contains(payload, []byte("JavaScript")) {
		t.Fatal("test payload must hide the name from the raw scan")
	}
	return payload
}

func requireObjStmJS(t *testing.T, name string, data []byte) {
	t.Helper()
	_, err := Verify(data, "application/pdf")
	if !errors.Is(err, ErrUnsafeContent) || !strings.Contains(err.Error(), "/JavaScript in an object stream") {
		t.Errorf("%s: expected object-stream rejection, got %v", name, err)
	}
}

func requireFailClosed(t *testing.T, name string, data []byte) {
	t.Helper()
	_, err := Verify(data, "application/pdf")
	if !errors.Is(err, ErrUnsafeContent) || !strings.Contains(err.Error(), "object stream") {
		t.Errorf("%s: expected fail-closed rejection, got %v", name, err)
	}
}

func TestVerify_RejectsActiveContentInCompressedObjectStream(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"flate":               objStmDict,
		"abbreviated filter":  "/Type /ObjStm /N 1 /First 4 /Filter /Fl",
		"filter array":        "/Type/ObjStm/N 1/First 4/Filter[/FlateDecode]",
		"hex-escaped type":    "/Type /Obj#53tm /N 1 /First 4 /Filter /FlateDecode",
		"nested dict":         "/Type /ObjStm /N 1 /First 4 /Filter /FlateDecode /Extends << /K 1 >>",
		"no type, only first": "/N 1 /First 4 /Filter /FlateDecode",
		"literal paren dict":  "/Type /ObjStm /X (<<) /N 1 /First 4 /Filter /FlateDecode",
		"null decode parms":   objStmDict + " /DecodeParms null",
		"no-op predictor":     objStmDict + " /DP << /Predictor 1 /Columns 4 >>",
		"comment in dict":     "/Type /ObjStm % note\n/N 1 /First 4 /Filter /Fl",
	}
	payload := hiddenJS(t)
	for name, dict := range cases {
		requireObjStmJS(t, name, pdfWithObjStm(dict, payload))
	}

	// A legal comment between the dictionary and the stream keyword.
	comment := bytes.Replace(pdfWithObjStm(objStmDict, payload), []byte(">>\nstream"), []byte(">> % ok\nstream"), 1)
	requireObjStmJS(t, "comment before stream", comment)

	// Uncompressed object streams are scanned on their own, not only by the
	// raw scan.
	name, err := findPDFActiveNameInObjectStreams(pdfWithObjStm("/Type /ObjStm /N 1 /First 4", []byte("3 0 << /S /JavaScript >>")), 1<<20)
	if err != nil || name != "JavaScript" {
		t.Errorf("uncompressed object stream: got %q, %v", name, err)
	}
}

func TestVerify_AcceptsBenignObjectStreams(t *testing.T) {
	t.Parallel()

	benign := deflate(t, "3 0 << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>")
	multi, first := objStmContent(
		"<< /Type /Page /Parent 2 0 R >>",
		"<< /Title (Intro\\) /First) /First 9 0 R >>",
		"[<FEFF0041> % note\n 1 2]",
	)
	twoStreams := append(pdfWithObjStm(objStmDict, benign),
		pdfWithObjStm(fmt.Sprintf("/Type /ObjStm /N 3 /First %d /Filter [/Fl]", first), deflate(t, multi))...)
	cases := map[string][]byte{
		"benign object stream":  pdfWithObjStm(objStmDict, benign),
		"two object streams":    twoStreams,
		"uncompressed objstm":   pdfWithObjStm("/Type /ObjStm /N 1 /First 4", []byte("3 0 << /Type /Page >>")),
		"decode parms":          pdfWithObjStm(objStmDict+" /DecodeParms << /Columns 4 >>", benign),
		"null filter":           pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter null", []byte("3 0 << /Type /Page >>")),
		"empty filter array":    pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter []", []byte("3 0 << /Type /Page >>")),
		"other flate stream":    pdfWithObjStm("/Filter /FlateDecode /Length 10", []byte("not zlib at all")),
		"title names objstm":    pdfWithObjStm("/Filter /FlateDecode /Title (/ObjStm) /ID [<ab12> <CD34>]", []byte("not zlib at all")),
		"stream not after dict": []byte("%PDF-1.7\n(text) stream\nendstream\n%%EOF\n"),
		"outline with first":    pdfWith("/Type /Outlines /First 4 0 R /Last 4 0 R /Count 1 >>\n2 0 obj << /Length 5 >> stream\nab()c\nendstream"),
		"no endstream":          pdfWith("/First 4 0 R >>\n2 0 obj << /Length 5 >> stream\nabc"),
		"space before data":     bytes.Replace(pdfWithObjStm(objStmDict, benign), []byte("stream\r\n"), []byte("stream \n"), 1),
		"lf after keyword":      bytes.Replace(pdfWithObjStm(objStmDict, benign), []byte("stream\r\n"), []byte("stream\n"), 1),
		"stray tokens":          pdfWith("/First 4 0 R >> ) } > ] { [ <<x >> trailer"),
		"unclosed hex at end":   []byte("%PDF-1.7\n/First <abc"),
		"unclosed paren at end": []byte("%PDF-1.7\n/First (abc"),
		"empty object stream":   pdfWithObjStm("/Type /ObjStm /N 0 /First 0 /Filter /Fl", deflate(t, "")),
		"xref stream":           append(pdfWithObjStm(objStmDict, benign), pdfWithObjStm("/Type /XRef /W [1 2 1] /Index [0 6] /Size 6 /Filter /FlateDecode /DecodeParms << /Columns 4 /Predictor 12 >>", deflate(t, "\x02\x01\x00\x10\xff"))...),
		"prose object keyword":  pdfWith("/Type /Outlines /First 4 0 R /Title (An object with objective /First) /Note (obj12)"),
		"large non-objstm dict": pdfWith("/Type /Outlines /First 4 0 R >>\n2 0 obj << /Length 5" + strings.Repeat(" /K 1", (maxPDFObjStmDictBytes/5)*3) + " >>\nstream\nhello\nendstream"),
	}
	for name, data := range cases {
		if _, err := Verify(data, "application/pdf"); err != nil {
			t.Errorf("%s: expected PDF to pass, got %v", name, err)
		}
	}
}

// zlibWithStoredPrefix builds one valid zlib stream that starts with a stored
// (uncompressed) block holding prefix and continues with compressed blocks
// holding rest.
func zlibWithStoredPrefix(t *testing.T, prefix, rest string) []byte {
	t.Helper()
	var b bytes.Buffer
	b.Write([]byte{0x78, 0x01})
	b.WriteByte(0x00) // BFINAL=0, BTYPE=stored
	var lens [4]byte
	binary.LittleEndian.PutUint16(lens[0:], uint16(len(prefix)))
	binary.LittleEndian.PutUint16(lens[2:], ^uint16(len(prefix)))
	b.Write(lens[:])
	b.WriteString(prefix)
	fw, err := flate.NewWriter(&b, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(rest)); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], adler32.Checksum([]byte(prefix+rest)))
	b.Write(sum[:])
	return b.Bytes()
}

func doubleDeflate(t *testing.T, s string) []byte {
	t.Helper()
	return deflate(t, string(deflate(t, s)))
}

func TestVerify_ObjectStreamFailsClosed(t *testing.T) {
	t.Parallel()

	payload := deflate(t, "3 0 << /Type /Page >>")
	jsPayload := hiddenJS(t)
	stringSplit := fmt.Appendf(nil,
		"%%PDF-1.7\n1 0 obj\n<< /A (\n2 0 obj\n%% ) /B (\n<< /Type /ObjStm /N 1 /First 4 /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream\nendobj\n) >>\nendobj\ntrailer << /Root 1 0 R >>\n%%%%EOF\n",
		len(jsPayload), jsPayload,
	)
	streamSplit := fmt.Appendf(nil,
		"%%PDF-1.7\n1 0 obj\n<< /Length 99 >>\nstream\n2 0 obj\n%% endstream << /B (\n<< /Type /ObjStm /N 1 /First 4 /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream\nendobj\n) >>\nendobj\ntrailer << /Root 1 0 R >>\n%%%%EOF\n",
		len(jsPayload), jsPayload,
	)
	encryptedSplit := append(append([]byte{}, stringSplit...), "trailer << /Encrypt 9 0 R >>"...)
	cases := map[string][]byte{
		"lzw filter":              pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter /LZWDecode", payload),
		"filter chain":            pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter [/ASCII85Decode /FlateDecode]", payload),
		"double flate":            pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter [/FlateDecode /FlateDecode]", doubleDeflate(t, jsObjects)),
		"double abbreviated":      pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter [/Fl /Fl]", doubleDeflate(t, jsObjects)),
		"duplicate filter null":   pdfWithObjStm("/Type /ObjStm /N 0 /First 0 /Filter /FlateDecode /Filter null", jsPayload),
		"duplicate filter array":  pdfWithObjStm("/Type /ObjStm /N 0 /First 0 /Filter /FlateDecode /Filter []", jsPayload),
		"duplicate decode parms":  pdfWithObjStm(objStmDict+" /DecodeParms null /DecodeParms null", payload),
		"duplicate dp alias":      pdfWithObjStm(objStmDict+" /DecodeParms << /Columns 4 >> /DP null", payload),
		"indirect filter":         pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter 6 0 R", payload),
		"filter number":           pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter 6", payload),
		"predictor":               pdfWithObjStm(objStmDict+" /DecodeParms << /Predictor 12 >>", payload),
		"indirect decode parms":   pdfWithObjStm(objStmDict+" /DecodeParms 7 0 R", payload),
		"indirect dp":             pdfWithObjStm(objStmDict+" /DP 7 0 R", payload),
		"decode parms array":      pdfWithObjStm(objStmDict+" /DecodeParms [<< >>]", payload),
		"indirect predictor":      pdfWithObjStm(objStmDict+" /DecodeParms << /Predictor 8 0 R >>", payload),
		"malformed decode parms":  pdfWithObjStm(objStmDict+" /DecodeParms << 12 >>", payload),
		"external data":           pdfWithObjStm(objStmDict+" /F (data.bin)", payload),
		"indirect first":          pdfWithObjStm("/Type /ObjStm /N 1 /First 8 0 R /Filter /Fl", payload),
		"missing n":               pdfWithObjStm("/Type /ObjStm /First 4 /Filter /Fl", payload),
		"duplicate n":             pdfWithObjStm(objStmDict+" /N 1", payload),
		"negative first":          pdfWithObjStm("/Type /ObjStm /N 1 /First -4 /Filter /Fl", payload),
		"malformed dict":          pdfWithObjStm("/Type /ObjStm 5 /N 1 /First 4", payload),
		"dangling key":            pdfWithObjStm("/N 1 /First 4 /Type", payload),
		"unbalanced value":        pdfWithObjStm("/N 1 /First 4 /K [ /A", payload),
		"mismatched value":        pdfWithObjStm("/N 1 /First 4 /K [ << ] >>", payload),
		"stray value":             pdfWithObjStm("/N 1 /First 4 /K )", payload),
		"oversized objstm dict":   pdfWithObjStm(objStmDict+strings.Repeat(" /K 1", maxPDFObjStmDictBytes/5+1), payload),
		"not zlib":                pdfWithObjStm(objStmDict, []byte("definitely not zlib")),
		"corrupt zlib":            pdfWithObjStm(objStmDict, append(payload[:2:2], bytes.Repeat([]byte{0xff}, 16)...)),
		"truncated zlib":          pdfWithObjStm(objStmDict, payload[:len(payload)-4]),
		"second stream not zlib":  append(pdfWithObjStm(objStmDict, payload), pdfWithObjStm(objStmDict, []byte("nope"))...),
		"embedded endstream":      pdfWithObjStm(objStmDict, zlibWithStoredPrefix(t, "3 0 % endstream\n", jsObjects)),
		"encrypted":               append(pdfWithObjStm("/Type /ObjStm /N 1 /First 4", []byte("3 0 << >>")), "trailer << /Encrypt 9 0 R >>"...),
		"stream without dict":     pdfWith("/First 4 0 R >>\n2 0 obj /Length 5 stream\nabc\nendstream"),
		"stream after close":      pdfWith("/First 4 0 R >> >>\nstream\nabc\nendstream"),
		"hidden in string":        pdfWith("/First 4 0 R /T (9 0 obj << /Type /ObjStm >> stream\nx)"),
		"hidden in comment":       pdfWith("/First 4 0 R >>\n% 9 0 obj << /Type /ObjStm >>\nstream\nx"),
		"hidden in hex string":    pdfWith("/First 4 0 R /T <9 0 obj /ObjStm>"),
		"hidden in stream data":   pdfWithObjStm("/Length 99", []byte("9 0 obj << /Type /ObjStm /N 1 /First 4 /Filter /Fl >> stream\n")),
		"hidden in zlib data":     pdfWithObjStm(objStmDict, zlibWithStoredPrefix(t, "3 0 9 0 obj /ObjStm ", "<< >>")),
		"hidden in objstm":        pdfWithObjStm("/Type /ObjStm /N 1 /First 4", []byte("3 0 9 0 obj << /Type /ObjStm >>")),
		"hidden after unclosed":   []byte("%PDF-1.7\n/First (9 0 obj /ObjStm"),
		"hidden after open hex":   []byte("%PDF-1.7\n/First <9 0 obj /ObjStm"),
		"split literal string":    stringSplit,
		"split stream body":       streamSplit,
		"split encrypted":         encryptedSplit,
		"split marker before obj": pdfWith("/First 4 0 R /A (/ObjStm) /B (2 0 obj)"),
		"nested too deeply":       pdfWith("/First 4 0 R " + strings.Repeat("<<", maxPDFDictDepth+1)),
		"arrays nested too deep":  pdfWith("/First 4 0 R " + strings.Repeat("[", maxPDFDictDepth+1)),
	}
	for name, data := range cases {
		requireFailClosed(t, name, data)
	}
}

func TestVerify_ObjectStreamOffsets(t *testing.T) {
	t.Parallel()

	js := "<< /S /JavaScript /JS (x) >>"
	failClosed := map[string]string{
		"offset inside string":  "1 0 2 5 (a" + js + ")",
		"offset inside comment": "1 0 2 3 %" + js + "\n",
		"offset past end":       "1 0 2 99 << >>",
		"header not numbers":    "1 x 2 4 << >>",
		"header number glued":   "1 0 2 4x << >>",
		"header too short":      "1 0     << >>",
	}
	for name, content := range failClosed {
		requireFailClosed(t, name, pdfWithObjStm("/Type /ObjStm /N 2 /First 8 /Filter /Fl", deflate(t, content)))
	}
	requireFailClosed(t, "first past end", pdfWithObjStm("/Type /ObjStm /N 1 /First 400 /Filter /Fl", deflate(t, "1 0 << >>")))
	requireFailClosed(t, "n larger than header", pdfWithObjStm("/Type /ObjStm /N 9 /First 4 /Filter /Fl", deflate(t, "1 0 << >>")))

	// Content that is not valid object syntax is scanned raw. The padding
	// hides the name from the raw scan of the file.
	pad := strings.Repeat("<< /Type /Page >> ", 64)
	for name, content := range map[string]string{
		"unclosed string": "1 0 " + pad + "(( " + js,
		"bad hex string":  "1 0 " + pad + "<zz " + js,
		"open hex string": "1 0 " + pad + "<ab /JavaScript",
	} {
		requireObjStmJS(t, name, pdfWithObjStm("/Type /ObjStm /N 1 /First 4 /Filter /Fl", deflate(t, content)))
	}
}

func TestVerify_ObjectStreamInflationIsBounded(t *testing.T) {
	t.Parallel()

	bomb := deflate(t, "1 0 "+strings.Repeat("A", 4096))
	_, err := New(WithMaxUncompressedBytes(1024)).Verify(pdfWithObjStm(objStmDict, bomb), "application/pdf")
	if !errors.Is(err, ErrZipBomb) {
		t.Fatalf("expected ErrZipBomb, got %v", err)
	}

	two := append(pdfWithObjStm(objStmDict, deflate(t, "1 0 "+strings.Repeat("B", 700))),
		pdfWithObjStm(objStmDict, deflate(t, "1 0 "+strings.Repeat("C", 700)))...)
	if _, err := New(WithMaxUncompressedBytes(1024)).Verify(two, "application/pdf"); !errors.Is(err, ErrZipBomb) {
		t.Fatalf("expected the budget to be shared across streams, got %v", err)
	}

	// The compression-ratio cap applies too: a small PDF cannot claim the
	// whole 50 MiB budget.
	ratio := pdfWithObjStm(objStmDict, deflate(t, "1 0 "+strings.Repeat("D", 64<<10)))
	if _, err := Verify(ratio, "application/pdf"); !errors.Is(err, ErrZipBomb) {
		t.Fatalf("expected the ratio cap to apply, got %v", err)
	}
	if _, err := New(WithMaxCompressionRatio(1e6)).Verify(ratio, "application/pdf"); err != nil {
		t.Fatalf("expected a raised ratio to admit the stream, got %v", err)
	}
}

func TestFindPDFActiveNameInObjectStreams_Limits(t *testing.T) {
	t.Parallel()

	// A budget of MaxInt64 must not overflow the read limit.
	name, err := findPDFActiveNameInObjectStreams(pdfWithObjStm(objStmDict, hiddenJS(t)), math.MaxInt64)
	if err != nil || name != "JavaScript" {
		t.Fatalf("got %q, %v", name, err)
	}

	one := []byte("<< /Type /ObjStm /N 0 /First 0 /Filter /Fl >>\nstream\n" + string(deflate(t, "")) + "\nendstream\n")
	many := bytes.Repeat(one, maxPDFObjectStreams+1)
	if _, err := findPDFActiveNameInObjectStreams(many, DefaultMaxUncompressedBytes); !errors.Is(err, ErrZipBomb) {
		t.Fatalf("expected ErrZipBomb past %d object streams, got %v", maxPDFObjectStreams, err)
	}
	if _, err := findPDFActiveNameInObjectStreams(many[:len(one)*maxPDFObjectStreams], DefaultMaxUncompressedBytes); err != nil {
		t.Fatalf("expected %d object streams to pass, got %v", maxPDFObjectStreams, err)
	}
}

func TestInflateReportsConsumedBytes(t *testing.T) {
	t.Parallel()

	z := deflate(t, "hello")
	s := objStmScanner{budget: 1 << 20}
	defer func() {
		if s.zr != nil {
			_ = s.zr.Close()
		}
	}()
	for range 2 { // the second pass reuses the reader
		out, consumed, err := s.inflate(append(append([]byte{}, z...), "\nendstream trailing"...))
		if err != nil || string(out) != "hello" || consumed != len(z) {
			t.Fatalf("inflate = %q, %d, %v; want hello, %d", out, consumed, err, len(z))
		}
	}
}

func TestVerify_ObjectStreamOptOut(t *testing.T) {
	t.Parallel()

	data := pdfWithObjStm(objStmDict, []byte("not zlib"))
	if _, err := New(WithAllowPDFActiveContent(true)).Verify(data, "application/pdf"); err != nil {
		t.Fatalf("opt-out should skip object stream inspection, got %v", err)
	}
}

func TestPDFObjectSyntaxHelpers(t *testing.T) {
	t.Parallel()

	for _, in := range []string{"/A (open", "/A <ab"} {
		if toks := lexPDFTokens([]byte(in)); len(toks) != 2 || toks[1].kind != 's' {
			t.Errorf("lexPDFTokens(%q) = %v", in, toks)
		}
	}
	for in, want := range map[string]bool{"12": true, "0": true, "-1": false, "1.5": false, "": false, "99999999999999999999": false} {
		if _, ok := pdfInt(pdfValue{kind: 'r', val: in}); ok != want {
			t.Errorf("pdfInt(%q) ok = %v, want %v", in, ok, want)
		}
	}
	if _, ok := pdfInt(pdfValue{kind: 'n', val: "1"}); ok {
		t.Error("a name is not an integer")
	}
	for in, want := range map[string]bool{
		"obj":          true,
		" obj":         true,
		"obj ":         true,
		"obj\n":        true,
		"obj/":         true,
		"x\nobj<<":     true,
		"endobj":       false,
		"x\nobject":    false,
		"x\nobjective": false,
		"x\nobj12":     false,
		"":             false,
		"endobj obj":   true,
	} {
		if got := hasPDFObjKeyword([]byte(in)); got != want {
			t.Errorf("hasPDFObjKeyword(%q) = %v, want %v", in, got, want)
		}
	}
	if !isPDFHex([]byte("ab 12\nCD")) || isPDFHex([]byte("ag")) {
		t.Error("isPDFHex")
	}
}

// assertLinear fails when quadrupling the input costs far more than four
// times as much, which is what a quadratic scan does (about 16x).
// It times the two sizes back to back several times and takes the median of
// the paired ratios rather than checking an absolute limit, so a loaded or
// -race machine slows both sizes alike and a burst of load from parallel tests
// that hits a few runs cannot fail it, while a real quadratic still does.
func assertLinear(t *testing.T, name string, build func(n int) []byte, run func([]byte), n int) {
	t.Helper()
	if raceEnabled {
		n /= 8
	}
	smallIn, largeIn := build(n), build(4*n)
	timed := func(run func()) time.Duration {
		start := time.Now()
		run()
		return max(time.Since(start), time.Microsecond) // never divide by a zero reading
	}
	ratios := make([]float64, 0, 11)
	var large time.Duration
	for range cap(ratios) {
		small := timed(func() { run(smallIn) })
		large = timed(func() { run(largeIn) })
		ratios = append(ratios, float64(large)/float64(small))
	}
	slices.Sort(ratios)
	ratio := ratios[len(ratios)/2]
	// Below a few milliseconds the ratio is mostly timer noise.
	if large > 5*time.Millisecond && ratio > 10 {
		t.Fatalf("%s: 4x input took %.1fx as long (median of %d paired runs), expected roughly linear growth", name, ratio, len(ratios))
	}
}

func TestObjectStreamScanIsLinear(t *testing.T) {
	t.Parallel()

	scan := func(data []byte) { _, _ = findPDFActiveNameInObjectStreams(data, DefaultMaxUncompressedBytes) }
	repeat := func(prefix, unit string) func(int) []byte {
		return func(n int) []byte { return []byte(prefix + strings.Repeat(unit, n)) }
	}
	empty := string(deflate(t, ""))
	assertLinear(t, "unterminated stream", repeat("/First <<>>", "stream\n"), scan, 250000)
	assertLinear(t, "plain streams", repeat("/First ", "<< /Length 1 >>stream\nx\nendstream\n"), scan, 8000)
	assertLinear(t, "empty object streams", repeat("", "<</N 0/First 0/Filter/Fl>>stream\n"+empty+"\nendstream\n"), scan, 1500)
	assertLinear(t, "balanced dictionaries", repeat("/First ", "<< /A (x) /B <00> >> "), scan, 16000)
	assertLinear(t, "strings in content", func(n int) []byte {
		return pdfWithObjStm("/Type /ObjStm /N 1 /First 4", []byte("1 0 "+strings.Repeat("(a(b)c) ", n)))
	}, scan, 100000)
	raw := func(data []byte) { findPDFActiveName(data) }
	assertLinear(t, "unclosed parens", repeat("%PDF-1.7\n", "("), raw, 2000000)
	assertLinear(t, "unclosed parens per object", repeat("%PDF-1.7\n", "( endobj "), raw, 200000)
}

func TestFindPDFActiveName_UnclosedParenStaysInItsObject(t *testing.T) {
	t.Parallel()

	// Binary stream data often holds a '(' that never closes. Strings after
	// the stream are still skipped, so a link to a JavaScript page passes.
	data := pdfWith("/Length 4 >>\nstream\n\x8b(\xe9\nendstream\nendobj\n2 0 obj\n<< /A << /S /URI /URI (https://developer.mozilla.org/en-US/docs/Web/JavaScript) >>")
	if _, err := Verify(data, "application/pdf"); err != nil {
		t.Fatalf("expected the PDF to pass, got %v", err)
	}
	// Inside the unclosed string's own object the bytes are scanned raw.
	data = pdfWith("/T (x /JavaScript >>\nendobj")
	if got := findPDFActiveName(data); got != "JavaScript" {
		t.Fatalf("findPDFActiveName = %q", got)
	}
}
