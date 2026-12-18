// SPDX-License-Identifier: MIT

// Package fileguard provides a zero-dependency, deep upload content verifier
// that validates magic bytes, rejects active-content masquerades (SVG, HTML,
// XML, scripts), inspects ZIP and OOXML archives for zip-bomb limits and
// ZipSlip path traversal, and blocks embedded VBA/OLE/ActiveX macros or
// executable payloads.
package fileguard

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultMaxPayloadBytes is the default maximum input payload size (100 MiB).
	DefaultMaxPayloadBytes int64 = 100 << 20
	// DefaultMaxZipEntries is the default maximum number of entries permitted in a ZIP/OOXML archive.
	DefaultMaxZipEntries = 256
	// DefaultMaxUncompressedBytes is the default maximum cumulative uncompressed archive size (50 MiB).
	DefaultMaxUncompressedBytes int64 = 50 << 20
	// DefaultMaxCompressionRatio is the default maximum uncompressed-to-compressed ratio for archives.
	DefaultMaxCompressionRatio = 100.0

	mimePNG   = "image/png"
	mimeJPEG  = "image/jpeg"
	mimeGIF   = "image/gif"
	mimeWebP  = "image/webp"
	mimePDF   = "application/pdf"
	mimeZIP   = "application/zip"
	mimeDOCX  = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimeXLSX  = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimePPTX  = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	mimeText  = "text/plain"
	mimeOctet = "application/octet-stream"
)

var (
	// ErrEmptyPayload is returned when the uploaded byte slice is empty.
	ErrEmptyPayload = errors.New("fileguard: empty payload")
	// ErrPayloadTooLarge is returned when the payload exceeds the configured maximum byte size.
	ErrPayloadTooLarge = errors.New("fileguard: payload exceeds maximum size")
	// ErrUnsafeContent is returned when active or masquerading content (HTML, SVG, XML, script, or corrupt archive) is detected.
	ErrUnsafeContent = errors.New("fileguard: unsafe or active content detected")
	// ErrZipBomb is returned when an archive exceeds entry count, uncompressed byte, or compression ratio limits.
	ErrZipBomb = errors.New("fileguard: archive exceeds safe decompression limits")
	// ErrMacroDetected is returned when a ZIP/OOXML archive contains VBA macros, ActiveX/OLE objects, or executables.
	ErrMacroDetected = errors.New("fileguard: embedded macro or executable payload detected")
	// ErrPathTraversal is returned when an archive entry contains path traversal or absolute path segments.
	ErrPathTraversal = errors.New("fileguard: unsafe path traversal in archive entry")
	// ErrMIMEMismatch is returned when the detected content type does not match the declared MIME type.
	ErrMIMEMismatch = errors.New("fileguard: detected content type does not match declared MIME type")
	// ErrUnsupportedType is returned when the detected MIME type is not in the configured allowlist.
	ErrUnsupportedType = errors.New("fileguard: content type is not allowed")
)

var (
	pngMagic  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}
	gif87a    = []byte("GIF87a")
	gif89a    = []byte("GIF89a")
	riffMagic = []byte("RIFF")
	webpMagic = []byte("WEBP")
	pdfMagic  = []byte("%PDF-")
	zipLocal  = []byte{'P', 'K', 0x03, 0x04}
	zipEmpty  = []byte{'P', 'K', 0x05, 0x06}
	zipSpan   = []byte{'P', 'K', 0x07, 0x08}
	utf8BOM   = []byte{0xEF, 0xBB, 0xBF}
)

var dangerousDeclaredMIMEs = map[string]struct{}{
	"image/svg+xml":             {},
	"text/html":                 {},
	"application/xhtml+xml":     {},
	"application/javascript":    {},
	"text/javascript":           {},
	"application/x-javascript":  {},
	"application/xml":           {},
	"text/xml":                  {},
	"application/x-msdownload":  {},
	"application/x-dosexec":     {},
	"application/x-executable":  {},
	"application/x-sh":          {},
	"application/x-shellscript": {},
}

const contentTypesTailKeep = 128

var activeTagNames = []string{
	"svg",
	"!doctype",
	"html",
	"script",
	"?xml",
	"iframe",
	"object",
	"embed",
	"body",
	"img",
	"style",
	"math",
	"details",
	"input",
	"video",
	"audio",
	"source",
	"form",
	"button",
	"link",
	"meta",
	"base",
	"marquee",
	"applet",
	"frameset",
}

var macroContentTypeSignatures = [][]byte{
	[]byte("vnd.ms-excel.sheet.macroenabled"),
	[]byte("vnd.ms-excel.template.macroenabled"),
	[]byte("vnd.ms-excel.addin.macroenabled"),
	[]byte("vnd.ms-excel.sheet.binary.macroenabled"),
	[]byte("vnd.ms-excel.macrosheet"),
	[]byte("vnd.ms-excel.intlmacrosheet"),
	[]byte("vnd.ms-word.document.macroenabled"),
	[]byte("vnd.ms-word.template.macroenabled"),
	[]byte("vnd.ms-powerpoint.presentation.macroenabled"),
	[]byte("vnd.ms-powerpoint.template.macroenabled"),
	[]byte("vnd.ms-powerpoint.slideshow.macroenabled"),
	[]byte("vnd.ms-powerpoint.addin.macroenabled"),
	[]byte("vnd.ms-office.vbaproject"),
	[]byte("vnd.ms-office.activex"),
}

var dangerousArchiveExts = []string{
	".exe", ".dll", ".scr", ".bat", ".cmd", ".ps1",
	".vbs", ".js", ".jse", ".msi", ".com", ".pif",
	".hta", ".jar", ".vba", ".wsf",
}

// Result describes the verified content properties of an uploaded payload.
type Result struct {
	DetectedMIME      string
	DeclaredMIME      string
	Size              int64
	ArchiveEntries    int
	UncompressedBytes int64
}

type config struct {
	maxPayloadBytes      int64
	maxZipEntries        int
	maxUncompressedBytes int64
	maxCompressionRatio  float64
	allowedMIMEs         map[string]struct{}
	requireDeclaredMatch bool
	allowMacros          bool
}

func defaultConfig() config {
	return config{
		maxPayloadBytes:      DefaultMaxPayloadBytes,
		maxZipEntries:        DefaultMaxZipEntries,
		maxUncompressedBytes: DefaultMaxUncompressedBytes,
		maxCompressionRatio:  DefaultMaxCompressionRatio,
		requireDeclaredMatch: true,
	}
}

// Option configures a Verifier.
type Option func(*config)

// WithMaxPayloadBytes sets the maximum permitted raw payload size in bytes.
// Non-positive values are ignored.
func WithMaxPayloadBytes(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.maxPayloadBytes = n
		}
	}
}

// WithMaxZipEntries sets the maximum permitted number of entries in a ZIP/OOXML archive.
// Non-positive values are ignored.
func WithMaxZipEntries(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.maxZipEntries = n
		}
	}
}

// WithMaxUncompressedBytes sets the maximum cumulative inflated byte count for a ZIP/OOXML archive.
// Non-positive values are ignored.
func WithMaxUncompressedBytes(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.maxUncompressedBytes = n
		}
	}
}

// WithMaxCompressionRatio sets the maximum uncompressed-to-compressed ratio permitted for archives.
// Non-positive, NaN, or infinite values are ignored.
func WithMaxCompressionRatio(ratio float64) Option {
	return func(c *config) {
		if !math.IsNaN(ratio) && !math.IsInf(ratio, 0) && ratio > 0 {
			c.maxCompressionRatio = ratio
		}
	}
}

// WithAllowedMIMEs restricts verified uploads to the specified canonical MIME types.
func WithAllowedMIMEs(mimes ...string) Option {
	return func(c *config) {
		allowed := make(map[string]struct{}, len(mimes))
		for _, m := range mimes {
			if norm := normalizeMIME(m); norm != "" {
				allowed[norm] = struct{}{}
			}
		}
		if len(allowed) > 0 {
			c.allowedMIMEs = allowed
		}
	}
}

// WithRequireDeclaredMatch controls whether a non-empty declared MIME type must match
// the detected MIME type. Defaults to true.
func WithRequireDeclaredMatch(require bool) Option {
	return func(c *config) {
		c.requireDeclaredMatch = require
	}
}

// WithAllowMacros controls whether VBA/OLE/ActiveX macro and executable archive entries
// are permitted. Defaults to false (fail-closed).
func WithAllowMacros(allow bool) Option {
	return func(c *config) {
		c.allowMacros = allow
	}
}

// Verifier performs deep content verification on untrusted upload payloads.
type Verifier struct {
	cfg config
}

// New constructs a reusable Verifier configured with opts.
func New(opts ...Option) *Verifier {
	cfg := defaultConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Verifier{cfg: cfg}
}

// Verify inspects data against magic bytes, active-content rules, archive bounds,
// and declared MIME consistency using a one-shot Verifier configured with opts.
func Verify(data []byte, declaredMIME string, opts ...Option) (Result, error) {
	return New(opts...).Verify(data, declaredMIME)
}

// Verify inspects data and returns a Result if the payload passes all configured checks.
// A nil Verifier behaves identically to New().
func (v *Verifier) Verify(data []byte, declaredMIME string) (Result, error) {
	cfg := defaultConfig()
	if v != nil {
		cfg = v.cfg
	}
	if len(data) == 0 {
		return Result{}, ErrEmptyPayload
	}
	size := int64(len(data))
	if size > cfg.maxPayloadBytes {
		return Result{}, fmt.Errorf("%w: %d > %d", ErrPayloadTooLarge, size, cfg.maxPayloadBytes)
	}

	declared := normalizeMIME(declaredMIME)
	if _, forbidden := dangerousDeclaredMIMEs[declared]; forbidden {
		return Result{}, fmt.Errorf("%w: declared MIME %q is forbidden", ErrUnsafeContent, declared)
	}

	detected, err := sniffMIME(data)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		DetectedMIME: detected,
		DeclaredMIME: declared,
		Size:         size,
	}

	if detected == mimeZIP {
		ooxmlMIME, entries, inflated, archErr := inspectArchive(data, cfg)
		if archErr != nil {
			return Result{}, archErr
		}
		res.ArchiveEntries = entries
		res.UncompressedBytes = inflated
		if ooxmlMIME != "" {
			res.DetectedMIME = ooxmlMIME
		}
	}

	if len(cfg.allowedMIMEs) > 0 {
		if _, ok := cfg.allowedMIMEs[res.DetectedMIME]; !ok {
			return Result{}, fmt.Errorf("%w: %s", ErrUnsupportedType, res.DetectedMIME)
		}
	}

	if cfg.requireDeclaredMatch && declared != "" && !mimeCompatible(declared, res.DetectedMIME) {
		return Result{}, fmt.Errorf("%w: declared %q, detected %q", ErrMIMEMismatch, declared, res.DetectedMIME)
	}

	return res, nil
}

func normalizeMIME(raw string) string {
	mime, _, _ := strings.Cut(raw, ";")
	return strings.ToLower(strings.TrimSpace(mime))
}

func sniffMIME(data []byte) (string, error) {
	if m := matchBinaryMagic(data); m != "" {
		return m, nil
	}
	if hasActiveMarkup(data) {
		return "", fmt.Errorf("%w: active markup or script signature found", ErrUnsafeContent)
	}
	detected := normalizeMIME(http.DetectContentType(data))
	if _, forbidden := dangerousDeclaredMIMEs[detected]; forbidden {
		return "", fmt.Errorf("%w: detected %q", ErrUnsafeContent, detected)
	}
	if detected == mimeText {
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return mimeOctet, nil
		}
		return mimeText, nil
	}
	return detected, nil
}

func matchBinaryMagic(data []byte) string {
	switch {
	case bytes.HasPrefix(data, pngMagic):
		return mimePNG
	case bytes.HasPrefix(data, jpegMagic):
		return mimeJPEG
	case bytes.HasPrefix(data, gif87a), bytes.HasPrefix(data, gif89a):
		return mimeGIF
	case len(data) >= 12 && bytes.HasPrefix(data, riffMagic) && bytes.Equal(data[8:12], webpMagic):
		return mimeWebP
	case bytes.HasPrefix(data, pdfMagic):
		return mimePDF
	case bytes.HasPrefix(data, zipLocal), bytes.HasPrefix(data, zipEmpty), bytes.HasPrefix(data, zipSpan):
		return mimeZIP
	default:
		return ""
	}
}

func hasActiveMarkup(data []byte) bool {
	body := bytes.TrimPrefix(data, utf8BOM)
	if scanActiveMarkup(body) {
		return true
	}
	if len(body) >= 2 && bytes.IndexByte(body, 0) >= 0 {
		buf := make([]byte, 0, len(body)/2+1)
		for _, le := range [2]bool{true, false} {
			for offset := range 2 {
				folded := foldUTF16(body, buf, offset, le)
				if scanActiveMarkup(folded) {
					return true
				}
			}
		}
	}
	return false
}

func foldUTF16(src, dst []byte, offset int, littleEndian bool) []byte {
	out := dst[:0]
	for i := offset; i+1 < len(src); i += 2 {
		var lo, hi byte
		if littleEndian {
			lo, hi = src[i], src[i+1]
		} else {
			hi, lo = src[i], src[i+1]
		}
		if hi == 0 && lo > 0 && lo < 0x80 {
			out = append(out, lo)
		} else {
			out = append(out, 0xFF)
		}
	}
	return out
}

func scanActiveMarkup(data []byte) bool {
	inTag := false
	var quote byte
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch asciiLower(b) {
		case '<':
			if matchActiveTag(data[i:]) {
				return true
			}
			if quote == 0 && i+1 < len(data) && isASCIIAlpha(data[i+1]) {
				inTag = true
				quote = 0
			}
		case '"', '\'':
			if inTag {
				updateQuote(&quote, b)
			}
		case '>':
			if inTag && quote == 0 {
				inTag = false
			}
		case 'j', 'v', 'd', 'x', 'f', 'o':
			if matchActiveAttrOrScheme(data, i, inTag && quote == 0) {
				return true
			}
		}
	}
	return false
}

func updateQuote(quote *byte, b byte) {
	switch *quote {
	case 0:
		*quote = b
	case b:
		*quote = 0
	}
}

func matchActiveTag(s []byte) bool {
	rest := s[1:]
	for _, tag := range activeTagNames {
		if hasPrefixFoldASCII(rest, tag) && (len(rest) == len(tag) || !isASCIIAlphaNum(rest[len(tag)])) {
			return true
		}
	}
	return false
}

func matchActiveAttrOrScheme(data []byte, i int, inTagAttr bool) bool {
	tail := data[i:]
	switch asciiLower(data[i]) {
	case 'j':
		return hasPrefixFoldASCII(tail, "javascript:")
	case 'v':
		return hasPrefixFoldASCII(tail, "vbscript:")
	case 'd':
		return hasPrefixFoldASCII(tail, "data:text/html")
	case 'x':
		return hasPrefixFoldASCII(tail, "xlink:href")
	case 'f':
		return isAttrBoundaryBefore(data, i) && matchAttrAssign(tail, "formaction")
	default:
		return inTagAttr && isAttrBoundaryBefore(data, i) && matchInlineEventHandler(tail)
	}
}

func matchAttrAssign(tail []byte, lowerName string) bool {
	if !hasPrefixFoldASCII(tail, lowerName) {
		return false
	}
	j := len(lowerName)
	for j < len(tail) && isASCIIWhitespace(tail[j]) {
		j++
	}
	return j < len(tail) && tail[j] == '='
}

func matchInlineEventHandler(tail []byte) bool {
	if len(tail) < 4 || asciiLower(tail[0]) != 'o' || asciiLower(tail[1]) != 'n' {
		return false
	}
	j := 2
	for j < len(tail) && isASCIIAlpha(tail[j]) {
		j++
	}
	if j == 2 {
		return false
	}
	for j < len(tail) && isASCIIWhitespace(tail[j]) {
		j++
	}
	return j < len(tail) && tail[j] == '='
}

func hasPrefixFoldASCII(data []byte, lowerPrefix string) bool {
	if len(data) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if asciiLower(data[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func isAttrBoundaryBefore(data []byte, i int) bool {
	if i == 0 {
		return true
	}
	prev := data[i-1]
	return !isASCIIAlphaNum(prev) && prev != '_' && prev != '-'
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIAlphaNum(b byte) bool {
	return isASCIIAlpha(b) || (b >= '0' && b <= '9')
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

type macroContentTypesWriter struct {
	buf      []byte
	detected bool
}

func (w *macroContentTypesWriter) Write(p []byte) (int, error) {
	if !w.detected {
		start := len(w.buf)
		w.buf = append(w.buf, p...)
		for i := start; i < len(w.buf); i++ {
			w.buf[i] = asciiLower(w.buf[i])
		}
		if hasMacroContentType(w.buf) {
			w.detected = true
			w.buf = nil
		} else if len(w.buf) > contentTypesTailKeep {
			copy(w.buf, w.buf[len(w.buf)-contentTypesTailKeep:])
			w.buf = w.buf[:contentTypesTailKeep]
		}
	}
	return len(p), nil
}

func hasMacroContentType(lower []byte) bool {
	for _, sig := range macroContentTypeSignatures {
		if bytes.Contains(lower, sig) {
			return true
		}
	}
	return false
}

type ooxmlParts struct {
	contentTypes bool
	word         bool
	xl           bool
	ppt          bool
}

func (p *ooxmlParts) record(cleanLower string) {
	switch cleanLower {
	case "[content_types].xml":
		p.contentTypes = true
	case "word/document.xml":
		p.word = true
	case "xl/workbook.xml":
		p.xl = true
	case "ppt/presentation.xml":
		p.ppt = true
	}
}

func inspectArchive(data []byte, cfg config) (ooxmlMIME string, entries int, totalUncompressed int64, err error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", 0, 0, fmt.Errorf("%w: invalid zip archive: %w", ErrUnsafeContent, err)
	}
	if len(zr.File) > cfg.maxZipEntries {
		return "", 0, 0, fmt.Errorf("%w: entry count %d exceeds limit %d", ErrZipBomb, len(zr.File), cfg.maxZipEntries)
	}

	var parts ooxmlParts
	for _, f := range zr.File {
		inflated, cleanLower, entryErr := inspectArchiveEntry(f, cfg, cfg.maxUncompressedBytes-totalUncompressed)
		if entryErr != nil {
			return "", 0, 0, entryErr
		}
		totalUncompressed += inflated
		if float64(totalUncompressed)/float64(len(data)) > cfg.maxCompressionRatio {
			return "", 0, 0, fmt.Errorf("%w: compression ratio exceeds %.1f", ErrZipBomb, cfg.maxCompressionRatio)
		}
		parts.record(cleanLower)
	}

	return resolveOOXMLMIME(parts.contentTypes, parts.word, parts.xl, parts.ppt), len(zr.File), totalUncompressed, nil
}

func inspectArchiveEntry(f *zip.File, cfg config, remaining int64) (inflated int64, cleanLower string, err error) {
	if f.Mode()&fs.ModeSymlink != 0 {
		return 0, "", fmt.Errorf("%w: symlink entry %q", ErrPathTraversal, f.Name)
	}
	if isUnsafeArchivePath(f.Name) {
		return 0, "", fmt.Errorf("%w: %q", ErrPathTraversal, f.Name)
	}
	if !cfg.allowMacros && isDangerousArchiveEntry(f.Name) {
		return 0, "", fmt.Errorf("%w: %q", ErrMacroDetected, f.Name)
	}

	cleanLower = strings.ToLower(path.Clean(f.Name))
	var ctScanner *macroContentTypesWriter
	dst := io.Discard
	if !cfg.allowMacros && cleanLower == "[content_types].xml" {
		ctScanner = &macroContentTypesWriter{}
		dst = ctScanner
	}

	inflated, err = readArchiveEntryBounded(f, remaining, dst)
	if err != nil {
		return 0, "", err
	}
	if ctScanner != nil && ctScanner.detected {
		return 0, "", fmt.Errorf("%w: macro content type declared in %q", ErrMacroDetected, f.Name)
	}
	return inflated, cleanLower, nil
}

func readArchiveEntryBounded(f *zip.File, remaining int64, dst io.Writer) (int64, error) {
	if f.UncompressedSize64 > math.MaxInt64 || int64(f.UncompressedSize64) > remaining {
		return 0, fmt.Errorf("%w: entry %q exceeds uncompressed byte budget", ErrZipBomb, f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("%w: cannot open archive entry %q: %w", ErrUnsafeContent, f.Name, err)
	}
	defer func() { _ = rc.Close() }()

	return copyBoundedEntry(rc, dst, f.Name, remaining)
}

func copyBoundedEntry(rc io.Reader, dst io.Writer, name string, remaining int64) (int64, error) {
	limit := remaining
	if limit < math.MaxInt64 {
		limit++
	}
	n, err := io.Copy(dst, io.LimitReader(rc, limit))
	if err != nil {
		return 0, fmt.Errorf("%w: corrupt archive entry %q: %w", ErrUnsafeContent, name, err)
	}
	if n > remaining {
		return 0, fmt.Errorf("%w: entry %q exceeds uncompressed byte budget", ErrZipBomb, name)
	}
	return n, nil
}

func resolveOOXMLMIME(hasContentTypes, hasWord, hasXL, hasPPT bool) string {
	if !hasContentTypes {
		return ""
	}
	switch {
	case hasWord:
		return mimeDOCX
	case hasXL:
		return mimeXLSX
	case hasPPT:
		return mimePPTX
	default:
		return ""
	}
}

func isUnsafeArchivePath(name string) bool {
	if name == "" || strings.ContainsAny(name, "\x00\\") {
		return true
	}
	if strings.HasPrefix(name, "/") {
		return true
	}
	if len(name) >= 2 && name[1] == ':' {
		return true
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return true
		}
	}
	cleaned := path.Clean(name)
	return cleaned == ".." || strings.HasPrefix(cleaned, "../")
}

func isDangerousArchiveEntry(name string) bool {
	lower := strings.ToLower(path.Clean(name))
	if strings.Contains(lower, "vbaproject") ||
		strings.Contains(lower, "vbadata.xml") ||
		strings.HasPrefix(lower, "activex/") ||
		strings.Contains(lower, "/activex/") ||
		strings.Contains(lower, "/embeddings/") ||
		strings.HasPrefix(lower, "embeddings/") ||
		strings.Contains(lower, "xl/macrosheets/") ||
		strings.Contains(lower, "xl/intlmacrosheets/") ||
		strings.Contains(lower, "xl/dialogsheets/") ||
		strings.Contains(lower, "oleobject") {
		return true
	}
	for _, ext := range dangerousArchiveExts {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func mimeCompatible(declared, detected string) bool {
	if declared == detected {
		return true
	}
	if detected == mimeZIP && declared == "application/x-zip-compressed" {
		return true
	}
	if declared == mimeZIP && (detected == mimeDOCX || detected == mimeXLSX || detected == mimePPTX) {
		return true
	}
	return false
}
