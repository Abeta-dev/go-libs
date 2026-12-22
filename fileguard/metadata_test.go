// SPDX-License-Identifier: MIT

package fileguard_test

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"

	"github.com/abeta-dev/go-libs/fileguard"
)

func buildTestImage() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(x * 32),
				G: uint8(y * 32),
				B: uint8((x + y) * 16),
				A: 255,
			})
		}
	}
	return img
}

func encodeTestJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, buildTestImage(), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func encodeTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, buildTestImage()); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func makeJPEGSegment(marker byte, payload []byte) []byte {
	segLen := len(payload) + 2
	out := make([]byte, 4+len(payload))
	out[0] = 0xFF
	out[1] = marker
	binary.BigEndian.PutUint16(out[2:4], uint16(segLen))
	copy(out[4:], payload)
	return out
}

func makePNGChunk(chunkType string, payload []byte) []byte {
	out := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(payload)))
	copy(out[4:8], chunkType)
	copy(out[8:8+len(payload)], payload)
	crc := crc32.ChecksumIEEE(out[4 : 8+len(payload)])
	binary.BigEndian.PutUint32(out[8+len(payload):], crc)
	return out
}

func makeZTXtPayload(t *testing.T, keyword, value string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write([]byte(value)); err != nil {
		t.Fatalf("zlib write failed: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close failed: %v", err)
	}
	out := make([]byte, 0, len(keyword)+2+compressed.Len())
	out = append(out, keyword...)
	out = append(out, 0x00, 0x00) // NUL separator + deflate compression method 0
	out = append(out, compressed.Bytes()...)
	return out
}

func injectJPEGSegments(baseJPEG []byte, afterSOI [][]byte, beforeEOI [][]byte) []byte {
	var buf bytes.Buffer
	buf.Write(baseJPEG[:2])
	for _, seg := range afterSOI {
		buf.Write(seg)
	}
	buf.Write(baseJPEG[2 : len(baseJPEG)-2])
	for _, seg := range beforeEOI {
		buf.Write(seg)
	}
	buf.Write(baseJPEG[len(baseJPEG)-2:])
	return buf.Bytes()
}

func injectPNGChunks(t *testing.T, basePNG []byte, afterIHDR [][]byte, beforeIEND [][]byte) []byte {
	t.Helper()
	// Offset 8 is IHDR: 4 len + 4 type + len + 4 crc.
	ihdrLen := int(binary.BigEndian.Uint32(basePNG[8:12]))
	afterIHDRPos := 8 + 12 + ihdrLen
	iendPos := len(basePNG) - 12

	var buf bytes.Buffer
	buf.Write(basePNG[:afterIHDRPos])
	for _, ch := range afterIHDR {
		buf.Write(ch)
	}
	buf.Write(basePNG[afterIHDRPos:iendPos])
	for _, ch := range beforeIEND {
		buf.Write(ch)
	}
	buf.Write(basePNG[iendPos:])
	return buf.Bytes()
}

func assertImagesPixelEqual(t *testing.T, want, got image.Image) {
	t.Helper()
	if want.Bounds() != got.Bounds() {
		t.Fatalf("bounds mismatch: got %v, want %v", got.Bounds(), want.Bounds())
	}
	b := want.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			wr, wg, wb, wa := want.At(x, y).RGBA()
			gr, gg, gb, ga := got.At(x, y).RGBA()
			if wr != gr || wg != gg || wb != gb || wa != ga {
				t.Fatalf("pixel (%d,%d) mismatch: got (%d,%d,%d,%d), want (%d,%d,%d,%d)", x, y, gr, gg, gb, ga, wr, wg, wb, wa)
			}
		}
	}
}

func collectJPEGMarkers(t *testing.T, data []byte) []byte {
	t.Helper()
	if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatalf("missing JPEG SOI")
	}
	var markers []byte
	pos := 2
	for pos < len(data) {
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			t.Fatalf("truncated JPEG marker")
		}
		m := data[pos]
		pos++
		markers = append(markers, m)
		if m == 0xD9 {
			break
		}
		if m == 0x01 {
			continue
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		pos += segLen
		if m == 0xDA {
			for pos < len(data) {
				if data[pos] != 0xFF {
					pos++
					continue
				}
				j := pos + 1
				for j < len(data) && data[j] == 0xFF {
					j++
				}
				if j < len(data) && (data[j] == 0x00 || (data[j] >= 0xD0 && data[j] <= 0xD7)) {
					pos = j + 1
					continue
				}
				break
			}
		}
	}
	return markers
}

func collectPNGChunkTypes(t *testing.T, data []byte) []string {
	t.Helper()
	var types []string
	pos := 8
	for pos < len(data) {
		n := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		typ := string(data[pos+4 : pos+8])
		types = append(types, typ)
		pos += 12 + n
	}
	return types
}

func TestStripImageMetadata_JPEGStripsMetadataAndPreservesICC(t *testing.T) {
	t.Parallel()

	baseJPEG := encodeTestJPEG(t)
	origImg, err := jpeg.Decode(bytes.NewReader(baseJPEG))
	if err != nil {
		t.Fatalf("decode base JPEG: %v", err)
	}

	exifPayload := append([]byte("Exif\x00\x00II*\x00GPS:37.7749,-122.4194"), []byte{0xFF, 0xD8, 0xFF, 0xD9}...)
	xmpPayload := []byte("http://ns.adobe.com/xap/1.0/\x00<?xpacket begin=\"\" id=\"W5M0MpCehiHzreSzNTczkc9d\"?><x:xmpmeta xmlns:x=\"adobe:ns:meta/\">camera-serial</x:xmpmeta><?xpacket end=\"w\"?>")
	iccPayload := append([]byte("ICC_PROFILE\x00\x01\x01sRGB-COLOR-DATA"), []byte{0xFF, 0xE1, 0x00, 0x02}...)
	duckyPayload := []byte("Ducky\x00\x01\x00\x04picture-info")
	iptcPayload := []byte("Photoshop 3.0\x008BIMiptc-author")
	comPayload := []byte("camera-comment-secret")
	postScanCom := []byte("trailing-comment-secret")

	withMeta := injectJPEGSegments(
		baseJPEG,
		[][]byte{
			makeJPEGSegment(0xE1, exifPayload),
			makeJPEGSegment(0xE1, xmpPayload),
			makeJPEGSegment(0xE2, iccPayload),
			makeJPEGSegment(0xEC, duckyPayload),
			makeJPEGSegment(0xED, iptcPayload),
			makeJPEGSegment(0xFE, comPayload),
		},
		[][]byte{
			makeJPEGSegment(0xFE, postScanCom),
		},
	)

	if _, err := fileguard.Verify(withMeta, "image/jpeg"); err != nil {
		t.Fatalf("Verify JPEG with benign EXIF/XMP failed: %v", err)
	}
	cleaned, stripped, err := fileguard.StripImageMetadata(withMeta)
	if err != nil {
		t.Fatalf("StripImageMetadata unexpected error: %v", err)
	}
	if !stripped {
		t.Fatalf("stripped = false, want true")
	}
	if _, err := fileguard.Verify(cleaned, "image/jpeg"); err != nil {
		t.Fatalf("Verify cleaned JPEG failed: %v", err)
	}

	for _, forbidden := range [][]byte{
		[]byte("GPS:37.7749"),
		[]byte("camera-serial"),
		[]byte("picture-info"),
		[]byte("iptc-author"),
		[]byte("camera-comment-secret"),
		[]byte("trailing-comment-secret"),
	} {
		if bytes.Contains(cleaned, forbidden) {
			t.Fatalf("cleaned JPEG still contains forbidden metadata %q", forbidden)
		}
	}
	if !bytes.Contains(cleaned, iccPayload) {
		t.Fatalf("cleaned JPEG lost APP2 ICC_PROFILE payload")
	}

	markers := collectJPEGMarkers(t, cleaned)
	for _, removed := range []byte{0xE1, 0xEC, 0xED, 0xFE} {
		if slices.Contains(markers, removed) {
			t.Fatalf("marker 0x%02X remained after stripping", removed)
		}
	}
	if !slices.Contains(markers, 0xE2) {
		t.Fatalf("APP2 ICC marker 0xE2 missing after stripping")
	}

	decoded, err := jpeg.Decode(bytes.NewReader(cleaned))
	if err != nil {
		t.Fatalf("decode cleaned JPEG failed: %v", err)
	}
	assertImagesPixelEqual(t, origImg, decoded)

	cleanedAgain, strippedAgain, err := fileguard.StripImageMetadata(cleaned)
	if err != nil || strippedAgain || !bytes.Equal(cleanedAgain, cleaned) {
		t.Fatalf("second StripImageMetadata = (len=%d, %v, %v), want idempotent clean output", len(cleanedAgain), strippedAgain, err)
	}
}

func TestStripImageMetadata_JPEGCleanAndSpecialFraming(t *testing.T) {
	t.Parallel()

	cleanJPEG := encodeTestJPEG(t)
	origCopy := bytes.Clone(cleanJPEG)
	out, stripped, err := fileguard.StripImageMetadata(cleanJPEG)
	if err != nil {
		t.Fatalf("clean JPEG unexpected error: %v", err)
	}
	if stripped {
		t.Fatalf("clean JPEG stripped = true, want false")
	}
	if !bytes.Equal(out, cleanJPEG) {
		t.Fatalf("clean JPEG output bytes changed")
	}
	out[0] ^= 0xFF
	if !bytes.Equal(cleanJPEG, origCopy) {
		t.Fatalf("mutating output aliased input slice")
	}

	// Synthetic multi-scan progressive JPEG with TEM, fill 0xFF bytes, FF 00 byte-stuffing,
	// RST0..RST7 restart markers (including fill byte before RST0), APP0, APP2, and strippable APP1/COM.
	var framed bytes.Buffer
	framed.Write([]byte{0xFF, 0xD8})                        // SOI
	framed.Write([]byte{0xFF, 0x01})                        // TEM before strip
	framed.Write([]byte{0xFF})                              // extra fill byte before APP1
	framed.Write(makeJPEGSegment(0xE1, []byte("Exif\x00"))) // APP1 (stripped)
	framed.Write([]byte{0xFF, 0x01})                        // TEM after strip
	framed.Write(makeJPEGSegment(0xE0, []byte("JFIF\x00"))) // APP0 (preserved)
	framed.Write(makeJPEGSegment(0xDA, []byte{1, 2, 3, 4})) // SOS #1
	framed.Write([]byte{0x12, 0xFF, 0x00, 0x34, 0xFF, 0xFF, 0xD0, 0x56, 0xFF, 0xD7, 0x78})
	framed.Write(makeJPEGSegment(0xFE, []byte("between-scans"))) // COM (stripped)
	framed.Write(makeJPEGSegment(0xDA, []byte{5, 6}))            // SOS #2
	framed.Write([]byte{0xAB, 0xFF, 0x00, 0xCD})
	framed.Write([]byte{0xFF, 0xFF, 0xD9}) // EOI with fill byte

	cleaned, stripped, err := fileguard.StripImageMetadata(framed.Bytes())
	if err != nil {
		t.Fatalf("framed JPEG unexpected error: %v", err)
	}
	if !stripped {
		t.Fatalf("framed JPEG stripped = false, want true")
	}
	if bytes.Contains(cleaned, []byte("Exif")) || bytes.Contains(cleaned, []byte("between-scans")) {
		t.Fatalf("framed JPEG retained stripped metadata")
	}
	if !bytes.Contains(cleaned, []byte{0xFF, 0x00, 0x34, 0xFF, 0xFF, 0xD0, 0x56, 0xFF, 0xD7, 0x78}) {
		t.Fatalf("framed JPEG altered stuffed scan or RST markers")
	}
	if !bytes.Contains(cleaned, []byte{0xFF, 0x01}) {
		t.Fatalf("framed JPEG dropped TEM marker")
	}
	if !bytes.HasSuffix(cleaned, []byte{0xFF, 0xFF, 0xD9}) {
		t.Fatalf("framed JPEG dropped EOI")
	}
}

func TestStripImageMetadata_PNGStripsMetadataAndPreservesColorChunks(t *testing.T) {
	t.Parallel()

	basePNG := encodeTestPNG(t)
	origImg, err := png.Decode(bytes.NewReader(basePNG))
	if err != nil {
		t.Fatalf("decode base PNG: %v", err)
	}

	sRGBChunk := makePNGChunk("sRGB", []byte{0x00})
	iCCPChunk := makePNGChunk("iCCP", makeZTXtPayload(t, "sRGB", "icc-profile-bytes"))
	gAMAChunk := makePNGChunk("gAMA", []byte{0x00, 0x00, 0xB1, 0x8F})
	cHRMChunk := makePNGChunk("cHRM", make([]byte, 32))
	pHYsChunk := makePNGChunk("pHYs", []byte{0, 0, 0x0B, 0x13, 0, 0, 0x0B, 0x13, 1})
	bKGDChunk := makePNGChunk("bKGD", []byte{0, 0xFF, 0, 0xFF, 0, 0xFF})
	exifBefore := makePNGChunk("eXIf", []byte("MM\x00*exif-before-idat"))
	tEXtBefore := makePNGChunk("tEXt", []byte("Author\x00Alice"))
	iTXtBefore := makePNGChunk("iTXt", []byte("Description\x00\x00\x00\x00\x00GPS:12.97,77.59"))
	zTXtBefore := makePNGChunk("zTXt", makeZTXtPayload(t, "Comment", "secret-compressed-comment"))
	tIMEBefore := makePNGChunk("tIME", []byte{0x07, 0xEA, 0x0C, 0x16, 0x0A, 0x1E, 0x00})
	exifAfter := makePNGChunk("eXIf", []byte("II*\x00exif-after-idat"))
	tEXtAfter := makePNGChunk("tEXt", []byte("Software\x00SecretTool"))

	withMeta := injectPNGChunks(
		t,
		basePNG,
		[][]byte{sRGBChunk, iCCPChunk, exifBefore, tEXtBefore, gAMAChunk, cHRMChunk, iTXtBefore, zTXtBefore, pHYsChunk, bKGDChunk, tIMEBefore},
		[][]byte{exifAfter, tEXtAfter},
	)

	cleaned, stripped, err := fileguard.StripImageMetadata(withMeta)
	if err != nil {
		t.Fatalf("StripImageMetadata PNG unexpected error: %v", err)
	}
	if !stripped {
		t.Fatalf("PNG stripped = false, want true")
	}

	types := collectPNGChunkTypes(t, cleaned)
	for _, removed := range []string{"eXIf", "tEXt", "iTXt", "zTXt", "tIME"} {
		if slices.Contains(types, removed) {
			t.Fatalf("chunk %q remained after stripping: %v", removed, types)
		}
	}
	for _, kept := range []string{"IHDR", "sRGB", "iCCP", "gAMA", "cHRM", "pHYs", "bKGD", "IDAT", "IEND"} {
		if !slices.Contains(types, kept) {
			t.Fatalf("required chunk %q missing after stripping: %v", kept, types)
		}
	}

	for _, forbidden := range [][]byte{
		[]byte("exif-before-idat"),
		[]byte("Alice"),
		[]byte("GPS:12.97,77.59"),
		[]byte("exif-after-idat"),
		[]byte("SecretTool"),
	} {
		if bytes.Contains(cleaned, forbidden) {
			t.Fatalf("cleaned PNG still contains forbidden bytes %q", forbidden)
		}
	}

	decoded, err := png.Decode(bytes.NewReader(cleaned))
	if err != nil {
		t.Fatalf("decode cleaned PNG failed: %v", err)
	}
	assertImagesPixelEqual(t, origImg, decoded)

	cleanedAgain, strippedAgain, err := fileguard.StripImageMetadata(cleaned)
	if err != nil || strippedAgain || !bytes.Equal(cleanedAgain, cleaned) {
		t.Fatalf("second PNG StripImageMetadata = (len=%d, %v, %v), want idempotent clean output", len(cleanedAgain), strippedAgain, err)
	}

	// Verify paletted PNG preserves PLTE + tRNS while stripping tEXt and composes cleanly with Verify.
	pal := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{
		color.NRGBA{R: 0, G: 0, B: 0, A: 0},
		color.NRGBA{R: 255, G: 0, B: 0, A: 255},
	})
	pal.SetColorIndex(1, 1, 1)
	var palBuf bytes.Buffer
	if err := png.Encode(&palBuf, pal); err != nil {
		t.Fatalf("encode paletted PNG: %v", err)
	}
	palWithMeta := injectPNGChunks(t, palBuf.Bytes(), [][]byte{tEXtBefore}, nil)
	if _, err := fileguard.Verify(palWithMeta, "image/png"); err != nil {
		t.Fatalf("Verify paletted PNG with metadata failed: %v", err)
	}
	palCleaned, palStripped, err := fileguard.StripImageMetadata(palWithMeta)
	if err != nil || !palStripped {
		t.Fatalf("StripImageMetadata paletted PNG = (stripped=%v, err=%v), want (true, nil)", palStripped, err)
	}
	palTypes := collectPNGChunkTypes(t, palCleaned)
	for _, kept := range []string{"IHDR", "PLTE", "tRNS", "IDAT", "IEND"} {
		if !slices.Contains(palTypes, kept) {
			t.Fatalf("paletted PNG missing chunk %q: %v", kept, palTypes)
		}
	}
	if _, err := fileguard.Verify(palCleaned, "image/png"); err != nil {
		t.Fatalf("Verify cleaned paletted PNG failed: %v", err)
	}
	palDecoded, err := png.Decode(bytes.NewReader(palCleaned))
	if err != nil {
		t.Fatalf("decode cleaned paletted PNG failed: %v", err)
	}
	assertImagesPixelEqual(t, pal, palDecoded)
}

func TestStripImageMetadata_PNGCleanAndNonImagePassthrough(t *testing.T) {
	t.Parallel()

	cleanPNG := encodeTestPNG(t)
	origPNG := bytes.Clone(cleanPNG)
	outPNG, stripped, err := fileguard.StripImageMetadata(cleanPNG)
	if err != nil || stripped || !bytes.Equal(outPNG, cleanPNG) {
		t.Fatalf("clean PNG = (len=%d, %v, %v), want untouched clean PNG", len(outPNG), stripped, err)
	}
	outPNG[0] ^= 0xFF
	if !bytes.Equal(cleanPNG, origPNG) {
		t.Fatalf("clean PNG output aliased input")
	}

	passthroughCases := []struct {
		name string
		data []byte
	}{
		{"gif87a", []byte("GIF87a\x01\x00\x01\x00\x00\x00\x00;")},
		{"gif89a", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")},
		{"webp", []byte("RIFF\x14\x00\x00\x00WEBPVP8 \x08\x00\x00\x00\x00\x00\x00\x00")},
		{"pdf", []byte("%PDF-1.7\n%EOF\n")},
		{"plain_text", []byte("hello world")},
		{"single_ff_byte", []byte{0xFF}},
		{"partial_png_sig", []byte{0x89, 'P', 'N', 'G'}},
	}

	for _, tc := range passthroughCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			orig := bytes.Clone(tc.data)
			got, wasStripped, gotErr := fileguard.StripImageMetadata(tc.data)
			if gotErr != nil || wasStripped || !bytes.Equal(got, tc.data) {
				t.Fatalf("StripImageMetadata(%s) = (%x, %v, %v), want unchanged copy", tc.name, got, wasStripped, gotErr)
			}
			got[0] ^= 0xFF
			if !bytes.Equal(tc.data, orig) {
				t.Fatalf("StripImageMetadata(%s) aliased caller input", tc.name)
			}
		})
	}
}

func TestStripImageMetadata_ErrorsFailClosed(t *testing.T) {
	t.Parallel()

	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	validIHDR := makePNGChunk("IHDR", make([]byte, 13))
	validIEND := makePNGChunk("IEND", nil)

	highBitChunk := append(bytes.Clone(pngSig), []byte{0x80, 0x00, 0x00, 0x00, 't', 'E', 'X', 't', 0, 0, 0, 0}...)
	invalidTypeChunk := append(bytes.Clone(pngSig), []byte{0x00, 0x00, 0x00, 0x00, 't', 'E', 'X', '!', 0, 0, 0, 0}...)
	overflowChunk := append(bytes.Clone(pngSig), []byte{0x00, 0x00, 0x00, 0x20, 't', 'E', 'X', 't', 0, 0, 0, 0}...)
	nonZeroIEND := append(bytes.Clone(pngSig), makePNGChunk("IEND", []byte{0x01})...)
	trailingPNG := append(append(bytes.Clone(pngSig), validIEND...), 0x00)

	cases := []struct {
		name    string
		data    []byte
		wantErr error
	}{
		{"nil_payload", nil, fileguard.ErrEmptyPayload},
		{"empty_payload", []byte{}, fileguard.ErrEmptyPayload},
		{"jpeg_soi_only", []byte{0xFF, 0xD8}, fileguard.ErrMalformedImage},
		{"jpeg_non_ff_marker", []byte{0xFF, 0xD8, 0x00, 0x01}, fileguard.ErrMalformedImage},
		{"jpeg_trailing_ff_marker", []byte{0xFF, 0xD8, 0xFF}, fileguard.ErrMalformedImage},
		{"jpeg_unexpected_ff00_marker", []byte{0xFF, 0xD8, 0xFF, 0x00, 0xFF, 0xD9}, fileguard.ErrMalformedImage},
		{"jpeg_duplicate_soi", []byte{0xFF, 0xD8, 0xFF, 0xD8, 0xFF, 0xD9}, fileguard.ErrMalformedImage},
		{"jpeg_stray_rst_outside_scan", []byte{0xFF, 0xD8, 0xFF, 0xD0, 0xFF, 0xD9}, fileguard.ErrMalformedImage},
		{"jpeg_truncated_seg_len", []byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00}, fileguard.ErrMalformedImage},
		{"jpeg_seg_len_lt_2", []byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x01, 0xFF, 0xD9}, fileguard.ErrMalformedImage},
		{"jpeg_truncated_seg_payload", []byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x10, 0x01, 0x02}, fileguard.ErrMalformedImage},
		{"jpeg_missing_eoi_after_seg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x04, 0x01, 0x02}, fileguard.ErrMalformedImage},
		{"jpeg_trailing_bytes_after_eoi", []byte{0xFF, 0xD8, 0xFF, 0xD9, 0x00}, fileguard.ErrMalformedImage},
		{"jpeg_sos_scan_no_ff", []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0x22}, fileguard.ErrMalformedImage},
		{"jpeg_sos_scan_trailing_ff", []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0xFF}, fileguard.ErrMalformedImage},
		{"jpeg_sos_scan_ends_after_ff00", []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0xFF, 0x00}, fileguard.ErrMalformedImage},
		{"jpeg_sos_scan_ends_after_rst", []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0xFF, 0xD0}, fileguard.ErrMalformedImage},
		{"jpeg_sos_scan_multi_ff_00", []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0xFF, 0xFF, 0x00, 0xFF, 0xD9}, fileguard.ErrMalformedImage},
		{"png_signature_only", pngSig, fileguard.ErrMalformedImage},
		{"png_truncated_chunk_header", append(bytes.Clone(pngSig), 0x00, 0x00, 0x00, 0x01, 't', 'E'), fileguard.ErrMalformedImage},
		{"png_length_gt_max_int32", highBitChunk, fileguard.ErrMalformedImage},
		{"png_invalid_chunk_type", invalidTypeChunk, fileguard.ErrMalformedImage},
		{"png_length_overflow", overflowChunk, fileguard.ErrMalformedImage},
		{"png_missing_iend", append(bytes.Clone(pngSig), validIHDR...), fileguard.ErrMalformedImage},
		{"png_nonzero_iend", nonZeroIEND, fileguard.ErrMalformedImage},
		{"png_trailing_bytes_after_iend", trailingPNG, fileguard.ErrMalformedImage},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, stripped, err := fileguard.StripImageMetadata(tc.data)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("StripImageMetadata(%s) err = %v, want %v", tc.name, err, tc.wantErr)
			}
			if out != nil || stripped {
				t.Fatalf("StripImageMetadata(%s) = (%x, %v), want (nil, false)", tc.name, out, stripped)
			}
		})
	}
}

func FuzzStripImageMetadata(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xD9})
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x06, 'E', 'x', 'i', 'f', 0xFF, 0xD9})
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0x12, 0xFF, 0x00, 0xFF, 0xD0, 0xFF, 0xD9})
	f.Add([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82})
	f.Add([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 2, 't', 'E', 'X', 't', 'a', 'b', 0, 0, 0, 0, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0, 0, 0, 0})
	f.Add([]byte("GIF89a\x01\x00\x01\x00"))
	f.Add([]byte("%PDF-1.7\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			data = data[:64<<10]
		}
		orig := bytes.Clone(data)
		cleaned, stripped, err := fileguard.StripImageMetadata(data)
		if !bytes.Equal(data, orig) {
			t.Fatalf("StripImageMetadata mutated input slice")
		}
		if len(data) == 0 {
			if !errors.Is(err, fileguard.ErrEmptyPayload) {
				t.Fatalf("empty input err = %v, want ErrEmptyPayload", err)
			}
			return
		}
		if err != nil {
			if cleaned != nil || stripped {
				t.Fatalf("error case returned non-zero result: len=%d stripped=%v", len(cleaned), stripped)
			}
			return
		}
		if len(cleaned) == 0 {
			t.Fatalf("non-empty input produced empty cleaned slice")
		}
		if !stripped && !bytes.Equal(cleaned, data) {
			t.Fatalf("stripped=false but output differed from input")
		}
		if stripped && len(cleaned) >= len(data) {
			t.Fatalf("stripped=true but output len=%d >= input len=%d", len(cleaned), len(data))
		}
		cleaned2, stripped2, err2 := fileguard.StripImageMetadata(cleaned)
		if err2 != nil || stripped2 || !bytes.Equal(cleaned2, cleaned) {
			t.Fatalf("not idempotent: stripped2=%v err2=%v", stripped2, err2)
		}
		cleaned[0] ^= 0xFF
		if !bytes.Equal(data, orig) {
			t.Fatalf("mutating cleaned slice aliased input slice")
		}
	})
}
