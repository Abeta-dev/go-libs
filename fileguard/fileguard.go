// SPDX-License-Identifier: MIT

// Package fileguard provides a zero-dependency, deep upload content verifier
// that validates magic bytes, rejects active-content masquerades (SVG, HTML,
// XML, scripts), inspects ZIP and OOXML archives for zip-bomb limits and
// ZipSlip path traversal, and blocks embedded VBA/OLE/ActiveX macros or
// executable payloads.
package fileguard

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net/http"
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

	mimePNG       = "image/png"
	mimeJPEG      = "image/jpeg"
	mimeGIF       = "image/gif"
	mimeWebP      = "image/webp"
	mimePDF       = "application/pdf"
	mimeZIP       = "application/zip"
	mimeDOCX      = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimeXLSX      = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimePPTX      = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	mimeOLE2      = "application/x-ole-storage"
	mimeLegacyDOC = "application/msword"
	mimeLegacyXLS = "application/vnd.ms-excel"
	mimeLegacyPPT = "application/vnd.ms-powerpoint"
	mimeText      = "text/plain"
	mimeCSV       = "text/csv"
	mimeOctet     = "application/octet-stream"
)

var (
	// ErrEmptyPayload is returned when the uploaded byte slice is empty.
	ErrEmptyPayload = errors.New("fileguard: empty payload")
	// ErrPayloadTooLarge is returned when the payload exceeds the configured maximum byte size.
	ErrPayloadTooLarge = errors.New("fileguard: payload exceeds maximum size")
	// ErrUnsafeContent is returned when active or masquerading content (HTML, SVG, XML, script), duplicate archive entries, or corrupt archives are detected.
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
	ole2Magic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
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

// Result describes the verified content properties of an uploaded payload.
type Result struct {
	DetectedMIME      string
	DeclaredMIME      string
	Size              int64
	ArchiveEntries    int
	UncompressedBytes int64
}

type config struct {
	maxPayloadBytes              int64
	maxZipEntries                int
	maxUncompressedBytes         int64
	maxZipEntryBytes             int64
	maxCompressionRatio          float64
	imagePolyglotScanBytes       int
	textMarkupPrefixBytes        int
	allowedMIMEs                 map[string]struct{}
	allowlistConfigured          bool
	requireDeclaredMatch         bool
	allowMacros                  bool
	allowExternalOOXMLHyperlinks bool
	allowLegacySingleByteCSV     bool
	allowLegacyOLE2              bool
	allowPDFActiveContent        bool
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

// WithMaxUncompressedBytes sets the maximum cumulative inflated byte count for a ZIP/OOXML archive
// and for the PDF object streams inflated by the active-content scan.
// Non-positive values are ignored.
func WithMaxUncompressedBytes(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.maxUncompressedBytes = n
		}
	}
}

// WithMaxZipEntryBytes sets a per-entry uncompressed byte cap for ZIP/OOXML
// archives enforced against both entry headers (UncompressedSize64) and real
// bounded inflation (io.LimitReader(rc, entryCap+1)), preventing spoofed-header
// entries from bypassing per-entry limits even when cumulative archive size and
// compression ratio remain within bounds. Zero (the default) applies no separate
// per-entry cap beyond the cumulative archive budget. Negative values are ignored.
func WithMaxZipEntryBytes(n int64) Option {
	return func(c *config) {
		if n >= 0 {
			c.maxZipEntryBytes = n
		}
	}
}

// WithImagePolyglotScanBytes caps polyglot active-markup scanning on verified
// binary images (PNG, JPEG, GIF, WebP) to the leading n bytes with safe
// truncated-XMP handling so real-world photos with compressed pixel entropy or
// >4 KiB Adobe XMP metadata packets never false-fail while polyglot active tags
// and scripts inside the scanned header remain rejected. Zero (the default)
// scans the entire payload for full backward compatibility. Negative values are
// ignored. Non-image binary formats (such as PDF and OLE2) continue scanning the
// full payload.
func WithImagePolyglotScanBytes(n int) Option {
	return func(c *config) {
		if n >= 0 {
			c.imagePolyglotScanBytes = n
		}
	}
}

// WithTextMarkupPrefixBytes restricts active-markup screening on non-binary
// text and CSV uploads to the leading n bytes after trimming leading UTF-8 BOMs,
// whitespace, and control/format characters. It screens leading HTML comments
// ("<!--"), active document prefixes (<!doctype, <html, <svg, <script, <?xml,
// <?php, <?=, <iframe, <body, <head, <object, <embed, <applet, <frameset,
// <foreignobject, <!entity), leading active HTML/XSS tags at document start,
// UTF-16 active-document prefixes (skipping Unicode whitespace/control/format
// prologs), binary magic headers (MZ, ELF, ZIP, PDF, PNG, JPEG, GIF, WebP,
// OLE2), and http.DetectContentType on the trimmed prolog, allowing legitimate
// CSV exports containing HTML columns (such as Shopify "Body (HTML)") to pass
// natively while blocking HTML/SVG/PHP/binary smuggling. Zero (the default)
// scans the entire payload for full backward compatibility. Negative values are
// ignored.
func WithTextMarkupPrefixBytes(n int) Option {
	return func(c *config) {
		if n >= 0 {
			c.textMarkupPrefixBytes = n
		}
	}
}

// WithMaxCompressionRatio sets the maximum uncompressed-to-compressed ratio permitted for archives
// and, relative to the whole PDF, for the PDF object streams inflated by the active-content scan.
// Non-positive, NaN, or infinite values are ignored.
func WithMaxCompressionRatio(ratio float64) Option {
	return func(c *config) {
		if !math.IsNaN(ratio) && !math.IsInf(ratio, 0) && ratio > 0 {
			c.maxCompressionRatio = ratio
		}
	}
}

// WithAllowedMIMEs restricts verified uploads to the specified canonical MIME types.
// Passing an empty or blank allowlist fails closed (rejecting all uploads with
// ErrUnsupportedType) rather than allowing all types.
func WithAllowedMIMEs(mimes ...string) Option {
	return func(c *config) {
		allowed := make(map[string]struct{}, len(mimes))
		for _, m := range mimes {
			if norm := normalizeMIME(m); norm != "" {
				allowed[norm] = struct{}{}
			}
		}
		c.allowedMIMEs = allowed
		c.allowlistConfigured = true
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

// WithAllowExternalOOXMLHyperlinks controls whether OOXML .rels entries with
// TargetMode="External" are permitted when their Type is a canonical OOXML
// hyperlink relationship URI
// (http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink
// or http://purl.oclc.org/ooxml/officeDocument/relationships/hyperlink) and
// their Target parses as a strict http:// or https:// URL without userinfo,
// backslashes, or control characters. External relationships of any other type
// (such as attachedTemplate, oleObject, frame, or subDocument) and non-HTTP(S)
// targets (such as file://, javascript:, or UNC paths) remain rejected.
// Defaults to false (fail-closed).
func WithAllowExternalOOXMLHyperlinks(allow bool) Option {
	return func(c *config) {
		c.allowExternalOOXMLHyperlinks = allow
	}
}

// WithAllowLegacySingleByteCSV controls whether non-UTF-8 single-byte printable
// text (Latin-1 / Windows-1252 without NUL or binary control bytes) is accepted
// as text/plain when the declared MIME type is text/csv. Active markup scanning
// still runs unconditionally. Defaults to false (fail-closed).
func WithAllowLegacySingleByteCSV(allow bool) Option {
	return func(c *config) {
		c.allowLegacySingleByteCSV = allow
	}
}

// WithAllowLegacyOLE2 controls whether OLE2 Compound File Binary Format uploads
// (magic bytes D0 CF 11 E0 A1 B1 1A E1) map cleanly to declared legacy Office
// MIME types (application/msword, application/vnd.ms-excel,
// application/vnd.ms-powerpoint) when no MIME allowlist is configured. When
// WithAllowedMIMEs explicitly includes a legacy Office MIME type, matching OLE2
// uploads map to that declared type automatically. Defaults to false (fail-closed).
func WithAllowLegacyOLE2(allow bool) Option {
	return func(c *config) {
		c.allowLegacyOLE2 = allow
	}
}

// WithAllowPDFActiveContent controls whether PDFs containing active-content name
// objects are accepted: JavaScript (/JavaScript, /JS), launch actions (/Launch),
// embedded files (/EmbeddedFile, /EmbeddedFiles, /GoToE), rich media (/RichMedia),
// XFA forms (/XFA), and form submission or import actions (/SubmitForm, /ImportData).
// Names written with #xx hex escapes are decoded before matching, and object
// streams (/Type /ObjStm) are inflated, within WithMaxUncompressedBytes and
// WithMaxCompressionRatio, and scanned too. The scan fails closed
// (ErrUnsafeContent) on an object stream it cannot inspect: a filter other
// than one inline /FlateDecode, a predictor, truncated zlib data, or any
// object stream in an encrypted PDF. Other compressed streams (page content,
// images) are not inflated, so this is a best-effort screen, not a PDF
// sanitizer. Defaults to false (fail-closed).
func WithAllowPDFActiveContent(allow bool) Option {
	return func(c *config) {
		c.allowPDFActiveContent = allow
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

	detected, err := sniffMIME(data, declared, cfg)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		DetectedMIME: detected,
		DeclaredMIME: declared,
		Size:         size,
	}

	if detected == mimePDF {
		if err := checkPDFActiveContent(data, cfg); err != nil {
			return Result{}, err
		}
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

	res.DetectedMIME = resolveOLE2MIME(res.DetectedMIME, declared, cfg)
	if err := checkMIMEPolicy(res.DetectedMIME, declared, cfg); err != nil {
		return Result{}, err
	}

	return res, nil
}

func resolveOLE2MIME(detected, declared string, cfg config) string {
	if detected == mimeOLE2 && isLegacyOLE2OfficeMIME(declared) && allowsLegacyOLE2(cfg, declared) {
		return declared
	}
	return detected
}

func checkMIMEPolicy(detected, declared string, cfg config) error {
	if cfg.allowlistConfigured && !isAllowedMIME(detected, declared, cfg.allowedMIMEs) {
		return fmt.Errorf("%w: %s", ErrUnsupportedType, detected)
	}
	if cfg.requireDeclaredMatch && declared != "" && !mimeCompatible(declared, detected) {
		return fmt.Errorf("%w: declared %q, detected %q", ErrMIMEMismatch, declared, detected)
	}
	return nil
}

func normalizeMIME(raw string) string {
	mime, _, _ := strings.Cut(raw, ";")
	return strings.ToLower(strings.TrimSpace(mime))
}

func sniffMIME(data []byte, declared string, cfg config) (string, error) {
	if m := matchBinaryMagic(data); m != "" {
		if m != mimeZIP && hasBinaryPolyglotMarkup(data, m, cfg) {
			return "", fmt.Errorf("%w: active markup or script polyglot found in %s", ErrUnsafeContent, m)
		}
		return m, nil
	}
	if cfg.textMarkupPrefixBytes > 0 {
		return sniffTextPrefixMode(data, declared, cfg)
	}
	if hasActiveMarkup(data) {
		return "", fmt.Errorf("%w: active markup or script signature found", ErrUnsafeContent)
	}
	detected := normalizeMIME(http.DetectContentType(data))
	if isForbiddenMIME(detected) {
		return "", fmt.Errorf("%w: detected %q", ErrUnsafeContent, detected)
	}
	if detected == mimeText {
		return classifyPlainText(data, declared, cfg), nil
	}
	return detected, nil
}

func isImageMIME(mime string) bool {
	return mime == mimePNG || mime == mimeJPEG || mime == mimeGIF || mime == mimeWebP
}

func isForbiddenMIME(mime string) bool {
	_, forbidden := dangerousDeclaredMIMEs[mime]
	return forbidden
}

func hasBinaryPolyglotMarkup(data []byte, mime string, cfg config) bool {
	if cfg.imagePolyglotScanBytes > 0 && isImageMIME(mime) {
		return hasPolyglotActiveMarkupBounded(data, cfg.imagePolyglotScanBytes)
	}
	return hasPolyglotActiveMarkup(data)
}

func sniffTextPrefixMode(data []byte, declared string, cfg config) (string, error) {
	trimmed := trimLeadingTextProlog(data)
	if hasTrimmedActiveDocPrefix(trimmed, cfg.textMarkupPrefixBytes) ||
		hasUTF16ActiveDocPrefix(data, cfg.textMarkupPrefixBytes) {
		return "", fmt.Errorf("%w: active markup or binary signature found in prefix", ErrUnsafeContent)
	}
	if len(trimmed) > 0 {
		if sniffed := normalizeMIME(http.DetectContentType(trimmed)); isForbiddenMIME(sniffed) {
			return "", fmt.Errorf("%w: detected %q", ErrUnsafeContent, sniffed)
		}
	}
	detected := normalizeMIME(http.DetectContentType(data))
	if detected == mimeText {
		return classifyPlainText(data, declared, cfg), nil
	}
	return detected, nil
}

func classifyPlainText(data []byte, declared string, cfg config) string {
	if bytes.IndexByte(data, 0) >= 0 {
		return mimeOctet
	}
	if utf8.Valid(data) {
		return mimeText
	}
	if cfg.allowLegacySingleByteCSV && declared == mimeCSV && isLegacySingleByteText(data) {
		return mimeText
	}
	return mimeOctet
}

func isLegacySingleByteText(data []byte) bool {
	for _, b := range data {
		if isPrintableASCIIOrLineSpace(b) || isPrintableCP1252Byte(b) {
			continue
		}
		return false
	}
	return true
}

func isPrintableASCIIOrLineSpace(b byte) bool {
	return b == '\t' || b == '\n' || b == '\r' || (b >= 0x20 && b <= 0x7E)
}

func isPrintableCP1252Byte(b byte) bool {
	if b >= 0xA0 {
		return true
	}
	if b < 0x80 {
		return false
	}
	return b != 0x81 && b != 0x8D && b != 0x8F && b != 0x90 && b != 0x9D
}

func isLegacyOLE2OfficeMIME(mime string) bool {
	return mime == mimeLegacyDOC || mime == mimeLegacyXLS || mime == mimeLegacyPPT
}

func allowsLegacyOLE2(cfg config, declared string) bool {
	if cfg.allowlistConfigured {
		_, ok := cfg.allowedMIMEs[declared]
		return ok
	}
	return cfg.allowLegacyOLE2
}

func isAllowedMIME(detected, declared string, allowed map[string]struct{}) bool {
	if _, ok := allowed[detected]; ok {
		return true
	}
	if detected == mimeText && declared == mimeCSV {
		_, ok := allowed[mimeCSV]
		return ok
	}
	return false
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
	case bytes.HasPrefix(data, ole2Magic):
		return mimeOLE2
	default:
		return ""
	}
}

func mimeCompatible(declared, detected string) bool {
	if declared == detected {
		return true
	}
	if declared == mimeCSV && detected == mimeText {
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
