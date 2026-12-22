// SPDX-License-Identifier: MIT

package fileguard

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/url"
	"path"
	"strings"
	"unicode/utf16"
)

var macroContentTypeSignatures = []string{
	"vnd.ms-excel.sheet.macroenabled",
	"vnd.ms-excel.template.macroenabled",
	"vnd.ms-excel.addin.macroenabled",
	"vnd.ms-excel.sheet.binary.macroenabled",
	"vnd.ms-excel.macrosheet",
	"vnd.ms-excel.intlmacrosheet",
	"vnd.ms-word.document.macroenabled",
	"vnd.ms-word.template.macroenabled",
	"vnd.ms-powerpoint.presentation.macroenabled",
	"vnd.ms-powerpoint.template.macroenabled",
	"vnd.ms-powerpoint.slideshow.macroenabled",
	"vnd.ms-powerpoint.addin.macroenabled",
	"vnd.ms-office.vbaproject",
	"vnd.ms-office.activex",
}

var dangerousRelTypeSignatures = []string{
	"vbaproject",
	"activex",
	"oleobject",
	"macrosheet",
	"intlmacrosheet",
	"dialogsheet",
}

var dangerousArchiveExts = []string{
	".exe", ".dll", ".scr", ".bat", ".cmd", ".ps1",
	".vbs", ".js", ".jse", ".msi", ".com", ".pif",
	".hta", ".jar", ".vba", ".wsf",
}

func normalizeXMLToUTF8(raw []byte) []byte {
	if bytes.HasPrefix(raw, utf8BOM) {
		return raw[len(utf8BOM):]
	}
	if body, le, ok := detectUTF16(raw); ok {
		return decodeUTF16(body, le)
	}
	return raw
}

func detectUTF16(raw []byte) (body []byte, littleEndian, ok bool) {
	if len(raw) >= 2 {
		if raw[0] == 0xFF && raw[1] == 0xFE {
			return raw[2:], true, true
		}
		if raw[0] == 0xFE && raw[1] == 0xFF {
			return raw[2:], false, true
		}
	}
	if len(raw) >= 4 {
		if raw[0] != 0 && raw[1] == 0 && raw[2] != 0 && raw[3] == 0 {
			return raw, true, true
		}
		if raw[0] == 0 && raw[1] != 0 && raw[2] == 0 && raw[3] != 0 {
			return raw, false, true
		}
	}
	return nil, false, false
}

func decodeUTF16(b []byte, littleEndian bool) []byte {
	n := len(b) / 2
	units := make([]uint16, n)
	for i := range n {
		if littleEndian {
			units[i] = binary.LittleEndian.Uint16(b[2*i:])
		} else {
			units[i] = binary.BigEndian.Uint16(b[2*i:])
		}
	}
	runes := utf16.Decode(units)
	var out bytes.Buffer
	out.Grow(len(runes))
	for _, r := range runes {
		out.WriteRune(r)
	}
	return out.Bytes()
}

func newOOXMLDecoder(raw []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(normalizeXMLToUTF8(raw)))
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(strings.TrimSpace(charset)) {
		case "utf-8", "utf8", "utf-16", "utf-16le", "utf-16be", "us-ascii", "ascii":
			return input, nil
		default:
			return nil, fmt.Errorf("unsupported xml charset %q", charset)
		}
	}
	return dec
}

func walkOOXML(raw []byte, entryName string, onElement func(xml.StartElement) error) error {
	dec := newOOXMLDecoder(raw)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: invalid XML in %q: %w", ErrUnsafeContent, entryName, err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return fmt.Errorf("%w: XML directive forbidden in %q", ErrUnsafeContent, entryName)
		case xml.StartElement:
			if elemErr := onElement(t); elemErr != nil {
				return elemErr
			}
		}
	}
}

func inspectContentTypesXML(raw []byte, entryName string, allowMacros bool) error {
	return walkOOXML(raw, entryName, func(t xml.StartElement) error {
		if allowMacros {
			return nil
		}
		for _, attr := range t.Attr {
			if strings.EqualFold(attr.Name.Local, "ContentType") && containsAnySubstring(strings.ToLower(attr.Value), macroContentTypeSignatures) {
				return fmt.Errorf("%w: macro content type declared in %q", ErrMacroDetected, entryName)
			}
		}
		return nil
	})
}

func inspectRelsXML(raw []byte, entryName string, cfg config) error {
	return walkOOXML(raw, entryName, func(t xml.StartElement) error {
		if !strings.EqualFold(t.Name.Local, "Relationship") {
			return nil
		}
		return checkRelationshipAttrs(t.Attr, entryName, cfg)
	})
}

type relAttrSet struct {
	relType, target                      string
	seenTargetMode, seenType, seenTarget bool
	ambiguous                            bool
	isExternal                           bool
}

func (s *relAttrSet) record(attr xml.Attr) {
	switch {
	case strings.EqualFold(attr.Name.Local, "TargetMode"):
		s.ambiguous = s.ambiguous || s.seenTargetMode || attr.Name.Space != ""
		s.seenTargetMode = true
		if strings.EqualFold(strings.TrimSpace(attr.Value), "External") {
			s.isExternal = true
		}
	case strings.EqualFold(attr.Name.Local, "Type"):
		s.ambiguous = s.ambiguous || s.seenType || attr.Name.Space != ""
		s.seenType = true
		s.relType = attr.Value
	case strings.EqualFold(attr.Name.Local, "Target"):
		s.ambiguous = s.ambiguous || s.seenTarget || attr.Name.Space != ""
		s.seenTarget = true
		s.target = attr.Value
	}
}

func checkRelationshipAttrs(attrs []xml.Attr, entryName string, cfg config) error {
	var state relAttrSet
	for _, attr := range attrs {
		if !cfg.allowMacros && strings.EqualFold(attr.Name.Local, "Type") &&
			containsAnySubstring(strings.ToLower(attr.Value), dangerousRelTypeSignatures) {
			return fmt.Errorf("%w: macro relationship declared in %q", ErrMacroDetected, entryName)
		}
		state.record(attr)
	}
	if state.ambiguous {
		return fmt.Errorf("%w: ambiguous relationship attribute in %q", ErrUnsafeContent, entryName)
	}
	if state.isExternal && (!cfg.allowExternalOOXMLHyperlinks || !isSafeExternalHyperlinkRel(state.relType, state.target)) {
		return fmt.Errorf("%w: external relationship forbidden in %q", ErrUnsafeContent, entryName)
	}
	return nil
}

func isSafeExternalHyperlinkRel(relType, target string) bool {
	trimmed := strings.TrimSpace(relType)
	if !strings.EqualFold(trimmed, "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink") &&
		!strings.EqualFold(trimmed, "http://purl.oclc.org/ooxml/officeDocument/relationships/hyperlink") {
		return false
	}
	return isStrictHTTPURL(target)
}

func isStrictHTTPURL(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f || raw[i] == '\\' {
			return false
		}
	}
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "https" || u.Scheme == "http") && u.Opaque == "" && u.User == nil && u.Hostname() != ""
}

func containsAnySubstring(lower string, sigs []string) bool {
	for _, sig := range sigs {
		if strings.Contains(lower, sig) {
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

func maxArchiveUncompressedBudget(compressedSize int64, cfg config) int64 {
	budget := cfg.maxUncompressedBytes
	maxByRatio := float64(compressedSize) * cfg.maxCompressionRatio
	if maxByRatio < float64(budget) {
		budget = int64(math.Floor(maxByRatio))
	}
	return budget
}

func inspectArchive(data []byte, cfg config) (ooxmlMIME string, entries int, totalUncompressed int64, err error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", 0, 0, fmt.Errorf("%w: invalid zip archive: %w", ErrUnsafeContent, err)
	}
	if len(zr.File) > cfg.maxZipEntries {
		return "", 0, 0, fmt.Errorf("%w: entry count %d exceeds limit %d", ErrZipBomb, len(zr.File), cfg.maxZipEntries)
	}

	budget := maxArchiveUncompressedBudget(int64(len(data)), cfg)
	var parts ooxmlParts
	for _, f := range zr.File {
		inflated, cleanLower, entryErr := inspectArchiveEntry(f, cfg, budget-totalUncompressed)
		if entryErr != nil {
			return "", 0, 0, entryErr
		}
		totalUncompressed += inflated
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
	inspectCT := cleanLower == "[content_types].xml"
	inspectRels := strings.HasSuffix(cleanLower, ".rels")
	var xmlBuf *bytes.Buffer
	dst := io.Discard
	if inspectCT || inspectRels {
		xmlBuf = &bytes.Buffer{}
		dst = xmlBuf
	}

	inflated, err = readArchiveEntryBounded(f, remaining, dst)
	if err != nil {
		return 0, "", err
	}
	if inspectCT {
		if ctErr := inspectContentTypesXML(xmlBuf.Bytes(), f.Name, cfg.allowMacros); ctErr != nil {
			return 0, "", ctErr
		}
	}
	if inspectRels {
		if relErr := inspectRelsXML(xmlBuf.Bytes(), f.Name, cfg); relErr != nil {
			return 0, "", relErr
		}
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
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return true
		}
	}
	cleaned := path.Clean(name)
	return cleaned == ".." || strings.HasPrefix(cleaned, "../") || (len(cleaned) >= 2 && cleaned[1] == ':')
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
