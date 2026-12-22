// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
)

// ErrMalformedImage is returned when a JPEG or PNG container has truncated
// headers, invalid segment or chunk lengths, invalid PNG CRC-32 checksums,
// out-of-bounds payloads, missing required structural markers/chunks,
// unknown critical PNG chunks, excessive segment/chunk counts, trailing data
// past the container terminator, or missing EOI/IEND markers.
var ErrMalformedImage = errors.New("fileguard: malformed image container")

const (
	maxMetadataSegments = 16384

	jpegMarkerPrefix    = 0xFF
	jpegMarkerTEM       = 0x01
	jpegMarkerSOFMin    = 0xC0
	jpegMarkerSOFMax    = 0xCF
	jpegMarkerDHT       = 0xC4
	jpegMarkerJPG       = 0xC8
	jpegMarkerDAC       = 0xCC
	jpegMarkerRST0      = 0xD0
	jpegMarkerRST7      = 0xD7
	jpegMarkerSOI       = 0xD8
	jpegMarkerEOI       = 0xD9
	jpegMarkerSOS       = 0xDA
	jpegMarkerAPP0      = 0xE0
	jpegMarkerAPP2      = 0xE2
	jpegMarkerAPP14     = 0xEE
	jpegMarkerAPP15     = 0xEF
	jpegMarkerCOM       = 0xFE
	jpegAdobeMinPayload = 12

	pngChunkOverhead        = 12 // 4-byte length + 4-byte type + 4-byte CRC
	pngIHDRLen              = 13
	pngAncillaryBit  uint32 = 0x20 << 24

	// Critical PNG chunks (ISO/IEC 15948).
	pngChunkIHDR = uint32('I')<<24 | uint32('H')<<16 | uint32('D')<<8 | uint32('R')
	pngChunkPLTE = uint32('P')<<24 | uint32('L')<<16 | uint32('T')<<8 | uint32('E')
	pngChunkIDAT = uint32('I')<<24 | uint32('D')<<16 | uint32('A')<<8 | uint32('T')
	pngChunkIEND = uint32('I')<<24 | uint32('E')<<16 | uint32('N')<<8 | uint32('D')

	// Safe W3C PNG 3rd Edition rendering, color, transparency, and APNG ancillary chunks.
	pngChunkICCP = uint32('i')<<24 | uint32('C')<<16 | uint32('C')<<8 | uint32('P')
	pngChunkSRGB = uint32('s')<<24 | uint32('R')<<16 | uint32('G')<<8 | uint32('B')
	pngChunkGAMA = uint32('g')<<24 | uint32('A')<<16 | uint32('M')<<8 | uint32('A')
	pngChunkCHRM = uint32('c')<<24 | uint32('H')<<16 | uint32('R')<<8 | uint32('M')
	pngChunkSBIT = uint32('s')<<24 | uint32('B')<<16 | uint32('I')<<8 | uint32('T')
	pngChunkCICP = uint32('c')<<24 | uint32('I')<<16 | uint32('C')<<8 | uint32('P')
	pngChunkMDCV = uint32('m')<<24 | uint32('D')<<16 | uint32('C')<<8 | uint32('V')
	pngChunkCLLI = uint32('c')<<24 | uint32('L')<<16 | uint32('L')<<8 | uint32('I')
	pngChunkTRNS = uint32('t')<<24 | uint32('R')<<16 | uint32('N')<<8 | uint32('S')
	pngChunkBKGD = uint32('b')<<24 | uint32('K')<<16 | uint32('G')<<8 | uint32('D')
	pngChunkPHYS = uint32('p')<<24 | uint32('H')<<16 | uint32('Y')<<8 | uint32('s')
	pngChunkSPLT = uint32('s')<<24 | uint32('P')<<16 | uint32('L')<<8 | uint32('T')
	pngChunkACTL = uint32('a')<<24 | uint32('c')<<16 | uint32('T')<<8 | uint32('L')
	pngChunkFCTL = uint32('f')<<24 | uint32('c')<<16 | uint32('T')<<8 | uint32('L')
	pngChunkFDAT = uint32('f')<<24 | uint32('d')<<16 | uint32('A')<<8 | uint32('T')
)

var (
	jpegJFIFPrefix  = []byte("JFIF\x00")
	jpegICCPrefix   = []byte("ICC_PROFILE\x00")
	jpegAdobePrefix = []byte("Adobe")
)

type jpegScanState struct {
	segments int
	seenSOF  bool
	seenSOS  bool
}

type pngScanState struct {
	chunks    int
	seenIHDR  bool
	idatState int // 0 = before IDAT, 1 = inside IDAT run, 2 = after IDAT run
}

// StripImageMetadata losslessly removes privacy-sensitive metadata segments and
// chunks from JPEG and PNG containers without decoding or re-encoding pixel data.
//
// For JPEG inputs (SOI marker FF D8), StripImageMetadata validates container
// framing (requiring at least one SOF frame header, valid SOS headers, entropy
// scan framing with FF 00 byte stuffing and RST0..RST7 markers, EOI with zero
// trailing bytes, and bounded segment count) and applies a fail-closed allowlist
// to APP0..APP15 segments: preserving APP0 only for JFIF\x00, APP2 only for
// ICC_PROFILE\x00, and APP14 only for Adobe color-transform blocks (len >= 12)
// while stripping COM (0xFFFE), APP1 (EXIF/GPS/XMP), non-ICC APP2 (such as MPF
// embedded thumbnails and FPXR), APP3..APP13 (Meta EXIF, JUMBF, Ducky,
// Photoshop/IPTC), non-Adobe APP14, and APP15.
//
// For PNG inputs (8-byte PNG signature), StripImageMetadata verifies IEEE CRC-32
// checksums on every chunk, enforces ISO/IEC 15948 critical structure (IHDR
// first with length 13, no duplicate IHDR, consecutive IDAT run, zero-length
// IEND at EOF, fail-closed rejection of unknown critical chunks, and bounded
// chunk count), preserves critical chunks (IHDR, PLTE, IDAT, IEND) plus W3C
// safe rendering/color/APNG ancillary chunks (iCCP, sRGB, gAMA, cHRM, sBIT,
// cICP, mDCV, cLLI, tRNS, bKGD, pHYs, sPLT, acTL, fcTL, fdAT), and strips all
// other ancillary chunks (including eXIf, tEXt, iTXt, zTXt, tIME, dSIG, and
// private/vendor metadata chunks).
//
// Non-JPEG/PNG inputs (such as GIF, WebP, or PDF) are returned unchanged as a
// defensive copy with stripped=false and err=nil so callers can safely compose
// StripImageMetadata on any verified upload without MIME branching. Empty
// inputs fail closed with ErrEmptyPayload, and structurally invalid JPEG or PNG
// containers fail closed with ErrMalformedImage.
func StripImageMetadata(data []byte) (cleaned []byte, stripped bool, err error) {
	if len(data) == 0 {
		return nil, false, ErrEmptyPayload
	}
	if hasJPEGSignature(data) {
		return stripJPEGMetadata(data)
	}
	if bytes.HasPrefix(data, pngMagic) {
		return stripPNGMetadata(data)
	}
	return bytes.Clone(data), false, nil
}

func hasJPEGSignature(data []byte) bool {
	return len(data) >= 2 && data[0] == jpegMarkerPrefix && data[1] == jpegMarkerSOI
}

func stripJPEGMetadata(data []byte) (cleaned []byte, stripped bool, err error) {
	pos := 2
	var out []byte
	var st jpegScanState

	for pos < len(data) {
		st.segments++
		if st.segments > maxMetadataSegments {
			return nil, false, ErrMalformedImage
		}
		segStart := pos
		marker, afterMarker, mErr := readJPEGMarker(data, pos)
		if mErr != nil {
			return nil, false, mErr
		}
		if marker == jpegMarkerEOI {
			if afterMarker != len(data) || !st.seenSOF || !st.seenSOS {
				return nil, false, ErrMalformedImage
			}
			cleaned, stripped = finalizeStrip(data, out, segStart, afterMarker, stripped)
			return cleaned, stripped, nil
		}
		if isUnexpectedJPEGMarker(marker) {
			return nil, false, ErrMalformedImage
		}
		if marker == jpegMarkerTEM {
			out = appendIfStripped(out, data[segStart:afterMarker], stripped)
			pos = afterMarker
			continue
		}

		segEnd, sErr := readJPEGSegmentEnd(data, afterMarker)
		if sErr != nil {
			return nil, false, sErr
		}
		payload := data[afterMarker+2 : segEnd]
		if err := updateJPEGScanState(&st, marker, payload); err != nil {
			return nil, false, err
		}
		if shouldStripJPEGSegment(marker, payload) {
			if !stripped {
				out = initStrippedOutput(data, segStart, segEnd)
				stripped = true
			}
			pos = segEnd
			continue
		}

		nextPos, pErr := readJPEGPreservedEnd(data, marker, segEnd)
		if pErr != nil {
			return nil, false, pErr
		}
		out = appendIfStripped(out, data[segStart:nextPos], stripped)
		pos = nextPos
	}

	return nil, false, ErrMalformedImage
}

func updateJPEGScanState(st *jpegScanState, marker byte, payload []byte) error {
	if isJPEGSOFMarker(marker) {
		st.seenSOF = true
		return nil
	}
	if marker != jpegMarkerSOS {
		return nil
	}
	if !st.seenSOF || !isValidJPEGSOSPayload(payload) {
		return ErrMalformedImage
	}
	st.seenSOS = true
	return nil
}

func isJPEGSOFMarker(marker byte) bool {
	return marker >= jpegMarkerSOFMin && marker <= jpegMarkerSOFMax &&
		marker != jpegMarkerDHT && marker != jpegMarkerJPG && marker != jpegMarkerDAC
}

func isValidJPEGSOSPayload(payload []byte) bool {
	if len(payload) < 6 {
		return false
	}
	ns := int(payload[0])
	return ns >= 1 && ns <= 4 && len(payload) == 4+2*ns
}

func readJPEGPreservedEnd(data []byte, marker byte, segEnd int) (int, error) {
	if marker == jpegMarkerSOS {
		return scanJPEGEntropyData(data, segEnd)
	}
	return segEnd, nil
}

func readJPEGMarker(data []byte, pos int) (marker byte, nextPos int, err error) {
	if data[pos] != jpegMarkerPrefix {
		return 0, 0, ErrMalformedImage
	}
	for pos < len(data) && data[pos] == jpegMarkerPrefix {
		pos++
	}
	if pos >= len(data) {
		return 0, 0, ErrMalformedImage
	}
	return data[pos], pos + 1, nil
}

func readJPEGSegmentEnd(data []byte, pos int) (int, error) {
	if len(data)-pos < 2 {
		return 0, ErrMalformedImage
	}
	segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	if segLen < 2 || segLen > len(data)-pos {
		return 0, ErrMalformedImage
	}
	return pos + segLen, nil
}

func scanJPEGEntropyData(data []byte, start int) (int, error) {
	i := start
	for i < len(data) {
		rel := bytes.IndexByte(data[i:], jpegMarkerPrefix)
		if rel < 0 {
			return 0, ErrMalformedImage
		}
		markerStart := i + rel
		j := markerStart + 1
		for j < len(data) && data[j] == jpegMarkerPrefix {
			j++
		}
		if j >= len(data) {
			return 0, ErrMalformedImage
		}
		b := data[j]
		if b == 0x00 {
			if j > markerStart+1 {
				return 0, ErrMalformedImage
			}
			i = j + 1
			continue
		}
		if b >= jpegMarkerRST0 && b <= jpegMarkerRST7 {
			i = j + 1
			continue
		}
		return markerStart, nil
	}
	return 0, ErrMalformedImage
}

func isUnexpectedJPEGMarker(marker byte) bool {
	return marker == 0x00 || marker == jpegMarkerSOI || (marker >= jpegMarkerRST0 && marker <= jpegMarkerRST7)
}

func shouldStripJPEGSegment(marker byte, payload []byte) bool {
	if marker == jpegMarkerCOM {
		return true
	}
	if marker < jpegMarkerAPP0 || marker > jpegMarkerAPP15 {
		return false
	}
	switch marker {
	case jpegMarkerAPP0:
		return !bytes.HasPrefix(payload, jpegJFIFPrefix)
	case jpegMarkerAPP2:
		return !bytes.HasPrefix(payload, jpegICCPrefix)
	case jpegMarkerAPP14:
		return len(payload) < jpegAdobeMinPayload || !bytes.HasPrefix(payload, jpegAdobePrefix)
	default:
		return true
	}
}

func stripPNGMetadata(data []byte) (cleaned []byte, stripped bool, err error) {
	pos := len(pngMagic)
	var out []byte
	var st pngScanState

	for pos < len(data) {
		st.chunks++
		if st.chunks > maxMetadataSegments {
			return nil, false, ErrMalformedImage
		}
		chunkType, chunkLen, chunkEnd, cErr := readPNGChunk(data, pos)
		if cErr != nil {
			return nil, false, cErr
		}
		if err := updatePNGScanState(&st, chunkType, chunkLen); err != nil {
			return nil, false, err
		}
		if chunkType == pngChunkIEND {
			if chunkLen != 0 || chunkEnd != len(data) || st.idatState == 0 {
				return nil, false, ErrMalformedImage
			}
			cleaned, stripped = finalizeStrip(data, out, pos, chunkEnd, stripped)
			return cleaned, stripped, nil
		}
		if isPreservedPNGChunk(chunkType) {
			out = appendIfStripped(out, data[pos:chunkEnd], stripped)
		} else if !stripped {
			out = initStrippedOutput(data, pos, chunkEnd)
			stripped = true
		}
		pos = chunkEnd
	}

	return nil, false, ErrMalformedImage
}

func updatePNGScanState(st *pngScanState, chunkType uint32, chunkLen int) error {
	if !st.seenIHDR {
		if chunkType != pngChunkIHDR || chunkLen != pngIHDRLen {
			return ErrMalformedImage
		}
		st.seenIHDR = true
		return nil
	}
	if chunkType == pngChunkIHDR {
		return ErrMalformedImage
	}
	if chunkType&pngAncillaryBit == 0 && !isNonIHDRCriticalPNGChunk(chunkType) {
		return ErrMalformedImage
	}
	if chunkType == pngChunkIDAT {
		if st.idatState == 2 {
			return ErrMalformedImage
		}
		st.idatState = 1
	} else if st.idatState == 1 {
		st.idatState = 2
	}
	return nil
}

func isNonIHDRCriticalPNGChunk(chunkType uint32) bool {
	return chunkType == pngChunkPLTE || chunkType == pngChunkIDAT || chunkType == pngChunkIEND
}

func readPNGChunk(data []byte, pos int) (chunkType uint32, chunkLen, chunkEnd int, err error) {
	if len(data)-pos < pngChunkOverhead {
		return 0, 0, 0, ErrMalformedImage
	}
	rawLen := binary.BigEndian.Uint32(data[pos : pos+4])
	if rawLen > math.MaxInt32 {
		return 0, 0, 0, ErrMalformedImage
	}
	typeBytes := data[pos+4 : pos+8]
	if !isValidPNGChunkType(typeBytes) {
		return 0, 0, 0, ErrMalformedImage
	}
	chunkLen = int(rawLen)
	if chunkLen > len(data)-pos-pngChunkOverhead {
		return 0, 0, 0, ErrMalformedImage
	}
	chunkEnd = pos + pngChunkOverhead + chunkLen
	wantCRC := binary.BigEndian.Uint32(data[chunkEnd-4 : chunkEnd])
	if crc32.ChecksumIEEE(data[pos+4:chunkEnd-4]) != wantCRC {
		return 0, 0, 0, ErrMalformedImage
	}
	return binary.BigEndian.Uint32(typeBytes), chunkLen, chunkEnd, nil
}

func isValidPNGChunkType(raw []byte) bool {
	return isASCIIAlpha(raw[0]) && isASCIIAlpha(raw[1]) && isASCIIAlpha(raw[2]) && isASCIIAlpha(raw[3])
}

func isPreservedPNGChunk(chunkType uint32) bool {
	switch chunkType {
	case pngChunkIHDR, pngChunkPLTE, pngChunkIDAT,
		pngChunkICCP, pngChunkSRGB, pngChunkGAMA, pngChunkCHRM, pngChunkSBIT,
		pngChunkCICP, pngChunkMDCV, pngChunkCLLI,
		pngChunkTRNS, pngChunkBKGD, pngChunkPHYS, pngChunkSPLT,
		pngChunkACTL, pngChunkFCTL, pngChunkFDAT:
		return true
	default:
		return false
	}
}

func initStrippedOutput(data []byte, start, end int) []byte {
	out := make([]byte, 0, len(data)-(end-start))
	return append(out, data[:start]...)
}

func appendIfStripped(out, segment []byte, stripped bool) []byte {
	if stripped {
		return append(out, segment...)
	}
	return out
}

func finalizeStrip(data, out []byte, tailStart, tailEnd int, stripped bool) ([]byte, bool) {
	if !stripped {
		return bytes.Clone(data), false
	}
	return append(out, data[tailStart:tailEnd]...), true
}
