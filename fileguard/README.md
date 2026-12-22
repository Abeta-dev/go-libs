# `fileguard` Package

The `fileguard` package provides a zero-dependency, deep upload content verifier that sniffs binary magic bytes, blocks active-content masquerades (SVG, HTML, XML, scripts), inspects ZIP and OOXML archives for zip-bomb limits and ZipSlip path traversal, and rejects embedded VBA/OLE/ActiveX macros or executable payloads.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Magic-Byte & Masquerade Verification (`Verify`, `New`, `Verifier`, `Result`)**: Sniffs PNG, JPEG, GIF, WebP, PDF, ZIP/OOXML (`docx`, `xlsx`, `pptx`), and UTF-8 text while blocking SVG, HTML, XML, and script payloads even when masquerading under image or text MIME declarations.
- **Archive Zip-Bomb, ZipSlip & Duplicate-Entry Defense (`WithMaxPayloadBytes`, `WithMaxZipEntries`, `WithMaxUncompressedBytes`, `WithMaxCompressionRatio`)**: Streams archive entries through bounded `io.LimitReader` counters to catch forged headers, enforces compression ratio caps (`ErrZipBomb`), blocks `..`, backslash, NUL, drive-prefixed, symlink, and absolute paths (`ErrPathTraversal`), and rejects case-insensitive normalized duplicate entry names (`ErrUnsafeContent`) to prevent ZIP parser-differential smuggling.
- **Macro & Executable Blocking (`WithAllowMacros`, `ErrMacroDetected`)**: Rejects `vbaProject.bin`, `activeX/`, `embeddings/`, `xl/macrosheets/`, `oleObject`, and executable extensions (`.exe`, `.dll`, `.scr`, `.ps1`, `.vbs`, `.js`, etc.) by default.
- **Allowlists & Declared-MIME Matching (`WithAllowedMIMEs`, `WithRequireDeclaredMatch`, `ErrMIMEMismatch`, `ErrUnsupportedType`, `ErrEmptyPayload`, `ErrUnsafeContent`, `ErrPayloadTooLarge`)**: Enforces declared-to-detected MIME consistency and optional MIME allowlists.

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
	fmt.Printf("verified %s (%d bytes)\n", res.DetectedMIME, res.Size)
}
```
