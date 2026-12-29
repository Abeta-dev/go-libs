# `fileguard` Package

The `fileguard` package provides a zero-dependency, deep upload content verifier and lossless image metadata sanitizer that sniffs binary magic bytes, blocks active-content masquerades (SVG, HTML, XML, scripts), inspects ZIP and OOXML archives for zip-bomb limits and ZipSlip path traversal, rejects embedded VBA/OLE/ActiveX macros or executable payloads, and losslessly strips privacy-sensitive JPEG/PNG EXIF and text metadata without re-encoding pixel data.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Magic-Byte & Masquerade Verification (`Verify`, `New`, `Verifier`, `Result`, `WithImagePolyglotScanBytes`, `WithTextMarkupPrefixBytes`)**: Sniffs PNG, JPEG, GIF, WebP, PDF, ZIP/OOXML (`docx`, `xlsx`, `pptx`), opt-in legacy OLE2 (`WithAllowLegacyOLE2` or explicit `WithAllowedMIMEs` for legacy `.doc`/`.xls`/`.ppt`), `text/plain` / `text/csv`, and opt-in Latin-1/Windows-1252 single-byte CSV (`WithAllowLegacySingleByteCSV`) while blocking SVG, HTML, XML, XXE `<!ENTITY`, inline event handlers, and script payloads even when masquerading under image or text MIME declarations — permitting benign ISO 16684-1 XMP metadata packets (`<?xpacket` + `<x:xmpmeta` / `adobe:ns:meta/`) inside verified binary images/PDFs, avoiding false positives on innocent math/prose like `<a + b` or `<math`, and offering opt-in `WithImagePolyglotScanBytes(n)` (header-only image polyglot scan with safe truncated-XMP handling for large photos/XMP packets) and `WithTextMarkupPrefixBytes(n)` (prefix-only screening of BOMs, control/format chars, leading `<!--` comments, active document/PHP prefixes, UTF-16 prefixes, binary magic headers `MZ`/ELF/ZIP/PDF/PNG/JPEG/GIF/WebP/OLE2, and `http.DetectContentType` so legitimate CSV exports containing HTML columns pass natively).
- **Archive Zip-Bomb, External Relationship, Duplicate-Entry & ZipSlip Defense (`WithMaxPayloadBytes`, `WithMaxZipEntries`, `WithMaxUncompressedBytes`, `WithMaxZipEntryBytes`, `WithMaxCompressionRatio`, `WithAllowExternalOOXMLHyperlinks`)**: Streams archive entries through bounded `io.LimitReader(rc, entryLimit+1)` counters to catch forged `UncompressedSize64` headers and enforce per-entry (`WithMaxZipEntryBytes`), cumulative uncompressed (`WithMaxUncompressedBytes`), and compression ratio (`WithMaxCompressionRatio`) caps (`ErrZipBomb`), blocks `.`, `..`, backslash, NUL, drive-prefixed, symlink, and absolute paths (`ErrPathTraversal`), rejects Unicode case-folded duplicate entries, file-vs-directory path collisions, and non-empty directory payloads (`ErrUnsafeContent`) while excluding directory entries from OOXML part spoofing, and rejects `TargetMode="External"` OOXML relationships and duplicate/namespaced relationship attributes by default (with opt-in `WithAllowExternalOOXMLHyperlinks(true)` allowing only canonical OOXML hyperlink relationship URIs pointing to strict `http://`/`https://` URLs).
- **PDF Active-Content Screening (`WithAllowPDFActiveContent`)**: Rejects PDFs whose name objects introduce JavaScript (`/JavaScript`, `/JS`), launch actions (`/Launch`), embedded files (`/EmbeddedFile`, `/EmbeddedFiles`, `/GoToE`), rich media (`/RichMedia`), XFA forms (`/XFA`), or form submit/import actions (`/SubmitForm`, `/ImportData`), decoding `#xx` hex escapes first. Plain `/OpenAction` view settings and `/URI` links still pass. Object streams (`/Type /ObjStm`), where PDF 1.5+ files keep most objects, are inflated in one forward pass within `WithMaxUncompressedBytes` and `WithMaxCompressionRatio` (`ErrZipBomb` past either, or past 10,000 object streams) and scanned too. Anything the scan cannot inspect fails closed with `ErrUnsafeContent`: a filter other than one inline `/FlateDecode` (indirect, unknown or chained filters), a predictor, truncated or corrupt zlib data, an object stream in an encrypted (`/Encrypt`) PDF, or object-stream markers hidden in strings, comments or other stream data. Page content and image streams are not inflated, so treat this as a screen, not a sanitizer. Opt out with `WithAllowPDFActiveContent(true)`.
- **Macro & Executable Blocking (`WithAllowMacros`, `ErrMacroDetected`)**: Rejects `vbaProject.bin`, `activeX/`, `embeddings/`, `xl/macrosheets/`, `oleObject`, and executable extensions (`.exe`, `.dll`, `.scr`, `.ps1`, `.vbs`, `.js`, etc.) by default.
- **Allowlists & Declared-MIME Matching (`WithAllowedMIMEs`, `WithRequireDeclaredMatch`, `ErrMIMEMismatch`, `ErrUnsupportedType`, `ErrEmptyPayload`, `ErrUnsafeContent`, `ErrPayloadTooLarge`)**: Enforces declared-to-detected MIME consistency (treating `text/csv` as compatible with sniffed `text/plain`) and optional MIME allowlists.
- **Lossless JPEG & PNG Metadata Stripping (`StripImageMetadata`, `ErrMalformedImage`)**: Walks JPEG marker segments and PNG chunks strictly with overflow-safe bounds checks and segment/chunk count caps without decoding or re-encoding pixel data — validating JPEG `SOF`/`SOS` framing, entropy scan `FF 00` byte stuffing and `RST0..RST7` markers, and `EOI` with zero trailing bytes while allowlisting only `APP0` (`JFIF\x00`), `APP2` (`ICC_PROFILE\x00`), and `APP14` (`Adobe` color-transform blocks) and stripping `COM`, `APP1` (EXIF/GPS/XMP), non-ICC `APP2` (`MPF`/FPXR), `APP3`–`APP13` (Meta EXIF, JUMBF, Ducky, Photoshop/IPTC), non-Adobe `APP14`, and `APP15`; and verifying PNG IEEE CRC-32 checksums on every chunk, `IHDR`-first (13-byte) and consecutive `IDAT` structure, zero-length `IEND` at EOF, and unknown critical chunk rejection while preserving critical `IHDR`/`PLTE`/`IDAT`/`IEND` and W3C safe rendering/color/APNG ancillary chunks (`iCCP`, `sRGB`, `gAMA`, `cHRM`, `sBIT`, `cICP`, `mDCV`, `cLLI`, `tRNS`, `bKGD`, `pHYs`, `sPLT`, `acTL`, `fcTL`, `fdAT`) and stripping all other ancillary chunks (`eXIf`, `tEXt`, `iTXt`, `zTXt`, `tIME`, `dSIG`, and private vendor metadata). Returns a defensive unchanged copy with `stripped=false` for non-JPEG/PNG uploads and fails closed with `ErrEmptyPayload` or `ErrMalformedImage` on empty or malformed containers.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/fileguard"
)

func main() {
	verifier := fileguard.New(
		fileguard.WithAllowedMIMEs("image/png", "image/jpeg", "application/pdf"),
		fileguard.WithMaxUncompressedBytes(25<<20),
	)
	res, err := verifier.Verify([]byte("%PDF-1.7\n..."), "application/pdf")
	if err != nil {
		panic(err)
	}
	cleaned, stripped, err := fileguard.StripImageMetadata([]byte("%PDF-1.7\n..."))
	if err != nil {
		panic(err)
	}
	fmt.Printf("verified %s (%d bytes, stripped=%v, out=%d)\n", res.DetectedMIME, res.Size, stripped, len(cleaned))
}
```
