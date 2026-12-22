// SPDX-License-Identifier: MIT

package fileguard

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

// ErrMalformedImage is returned when a JPEG or PNG container has truncated
// headers, invalid segment or chunk lengths, out-of-bounds payloads, trailing
// data past the container terminator, or missing EOI/IEND markers.
var ErrMalformedImage = errors.New("fileguard: malformed image container")

const (
	jpegMarkerPrefix = 0xFF
	jpegMarkerTEM    = 0x01
	jpegMarkerRST0   = 0xD0
	jpegMarkerRST7   = 0xD7
	jpegMarkerSOI    = 0xD8
	jpegMarkerEOI    = 0xD9
	jpegMarkerSOS    = 0xDA
	jpegMarkerAPP1   = 0xE1
	jpegMarkerAPP12  = 0xEC
	jpegMarkerAPP13  = 0xED
	jpegMarkerCOM    = 0xFE

	pngChunkOverhead = 12 // 4-byte length + 4-byte type + 4-byte CRC
	pngChunkEXIf     = uint32('e')<<24 | uint32('X')<<16 | uint32('I')<<8 | uint32('f')
	pngChunkTEXT     = uint32('t')<<24 | uint32('E')<<16 | uint32('X')<<8 | uint32('t')
	pngChunkITXt     = uint32('i')<<24 | uint32('T')<<16 | uint32('X')<<8 | uint32('t')
	pngChunkZTXt     = uint32('z')<<24 | uint32('T')<<16 | uint32('X')<<8 | uint32('t')
	pngChunkTIME     = uint32('t')<<24 | uint32('I')<<16 | uint32('M')<<8 | uint32('E')
	pngChunkIEND     = uint32('I')<<24 | uint32('E')<<16 | uint32('N')<<8 | uint32('D')
)

// StripImageMetadata losslessly removes privacy-sensitive metadata segments and
// chunks from JPEG and PNG containers without decoding or re-encoding pixel data.
//
// For JPEG inputs (SOI marker FF D8), StripImageMetadata removes APP1
// (EXIF/GPS/XMP, 0xFFE1), APP12 (Picture Info/Ducky, 0xFFEC), APP13
// (Photoshop/IPTC, 0xFFED), and COM (comments, 0xFFFE) while preserving SOI,
// APP0 (JFIF), APP2 (ICC_PROFILE), quantization/Huffman/restart tables,
// frame/scan headers, entropy-coded scan data (including FF 00 byte stuffing
// and RST0..RST7 restart markers), and EOI.
//
// For PNG inputs (8-byte PNG signature), StripImageMetadata removes eXIf, tEXt,
// iTXt, zTXt, and tIME chunks while preserving critical chunks (IHDR, PLTE,
// IDAT, IEND) and color/rendering chunks (iCCP, sRGB, gAMA, cHRM, tRNS, pHYs,
// bKGD, and other non-text ancillary chunks).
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

	for pos < len(data) {
		segStart := pos
		marker, afterMarker, mErr := readJPEGMarker(data, pos)
		if mErr != nil {
			return nil, false, mErr
		}
		if marker == jpegMarkerEOI {
			if afterMarker != len(data) {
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
		if isStrippedJPEGMarker(marker) {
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

func isStrippedJPEGMarker(marker byte) bool {
	switch marker {
	case jpegMarkerAPP1, jpegMarkerAPP12, jpegMarkerAPP13, jpegMarkerCOM:
		return true
	default:
		return false
	}
}

func stripPNGMetadata(data []byte) (cleaned []byte, stripped bool, err error) {
	pos := len(pngMagic)
	var out []byte

	for pos < len(data) {
		chunkType, chunkLen, chunkEnd, cErr := readPNGChunk(data, pos)
		if cErr != nil {
			return nil, false, cErr
		}
		if chunkType == pngChunkIEND {
			if chunkLen != 0 || chunkEnd != len(data) {
				return nil, false, ErrMalformedImage
			}
			cleaned, stripped = finalizeStrip(data, out, pos, chunkEnd, stripped)
			return cleaned, stripped, nil
		}
		if isStrippedPNGChunk(chunkType) {
			if !stripped {
				out = initStrippedOutput(data, pos, chunkEnd)
				stripped = true
			}
		} else {
			out = appendIfStripped(out, data[pos:chunkEnd], stripped)
		}
		pos = chunkEnd
	}

	return nil, false, ErrMalformedImage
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
	return binary.BigEndian.Uint32(typeBytes), chunkLen, pos + pngChunkOverhead + chunkLen, nil
}

func isValidPNGChunkType(raw []byte) bool {
	return isASCIIAlpha(raw[0]) && isASCIIAlpha(raw[1]) && isASCIIAlpha(raw[2]) && isASCIIAlpha(raw[3])
}

func isStrippedPNGChunk(chunkType uint32) bool {
	switch chunkType {
	case pngChunkEXIf, pngChunkTEXT, pngChunkITXt, pngChunkZTXt, pngChunkTIME:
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
