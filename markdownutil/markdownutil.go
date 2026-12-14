// SPDX-License-Identifier: MIT

package markdownutil

import (
	"net/url"
	"strings"
)

// Link represents a parsed Markdown inline link ([Text](URL)).
type Link struct {
	Text string
	URL  string
}

// LinkValidator reports whether rawURL is safe to keep in sanitized Markdown
// or include in extracted links.
type LinkValidator func(rawURL string) bool

// DefaultLinkValidator allows only well-formed http://, https://, and mailto:
// URLs without embedded ASCII control characters or whitespace, rejecting
// javascript:, data:, vbscript:, and relative/scheme-less destinations.
func DefaultLinkValidator(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || hasForbiddenURLChars(trimmed) {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	default:
		return false
	}
}

// SanitizeLinks scans md in O(n) time and neutralizes any inline Markdown link
// ([label](url)) whose destination fails validation by replacing the link with
// its visible label text. Safe links and surrounding text are preserved, and
// newly adjacent bracket/destination pairs created by neutralization are
// re-evaluated in the same linear pass to prevent link re-assembly XSS.
func SanitizeLinks(md string, validator ...LinkValidator) string {
	out, _ := processLinks(md, resolveValidator(validator), false)
	return out
}

// ExtractLinks scans md in O(n) time and returns all inline Markdown links
// whose destinations satisfy validator (or DefaultLinkValidator when omitted).
func ExtractLinks(md string, validator ...LinkValidator) []Link {
	_, links := processLinks(md, resolveValidator(validator), true)
	return links
}

func resolveValidator(validators []LinkValidator) LinkValidator {
	if len(validators) > 0 && validators[0] != nil {
		return validators[0]
	}
	return DefaultLinkValidator
}

type bracketFrame struct {
	outIdx        int
	isImage       bool
	hasNestedLink bool
	nestedImages  int
}

type closedBracket struct {
	openOutIdx    int
	closeOutIdx   int
	isImage       bool
	hasNestedLink bool
	nestedImages  int
}

type linkProcessor struct {
	md           string
	parenMatch   []int
	validate     LinkValidator
	collectLinks bool

	out      []byte
	deleted  []bool
	prevLive []int
	lastLive int

	openStack   []bracketFrame
	closedStack []closedBracket
	links       []Link
}

func processLinks(md string, validate LinkValidator, collectLinks bool) (string, []Link) {
	n := len(md)
	if n == 0 {
		return "", nil
	}

	p := linkProcessor{
		md:           md,
		parenMatch:   computeParenMatches(md),
		validate:     validate,
		collectLinks: collectLinks,
		out:          make([]byte, 0, n),
		deleted:      make([]bool, 0, n),
		prevLive:     make([]int, 0, n),
		lastLive:     -1,
	}
	p.run()
	return p.buildOutput(), p.links
}

func (p *linkProcessor) run() {
	n := len(p.md)
	for i := 0; i < n; {
		ch := p.md[i]
		if ch == '\\' && i+1 < n {
			p.appendByte(ch)
			p.appendByte(p.md[i+1])
			i += 2
			continue
		}
		if ch == '[' {
			isImg := p.lastLive >= 0 && p.out[p.lastLive] == '!'
			outIdx := p.appendByte(ch)
			p.openStack = append(p.openStack, bracketFrame{outIdx: outIdx, isImage: isImg})
			i++
			continue
		}
		if ch == ']' && len(p.openStack) > 0 {
			i = p.handleCloseBracket(i)
			continue
		}
		p.appendByte(ch)
		i++
	}
}

func (p *linkProcessor) handleCloseBracket(i int) int {
	frame := p.openStack[len(p.openStack)-1]
	p.openStack = p.openStack[:len(p.openStack)-1]

	if i+1 < len(p.md) && p.md[i+1] == '(' && p.parenMatch[i+1] > 0 {
		closeParen := p.parenMatch[i+1] - 1
		rawURL := extractDestination(p.md[i+2 : closeParen])
		if p.validate(rawURL) {
			labelEnd := len(p.out)
			p.recordSafeLink(frame.outIdx, labelEnd, frame.isImage, frame.hasNestedLink, frame.nestedImages, rawURL)
			p.appendSlice(p.md[i : closeParen+1])
			return closeParen + 1
		}
		p.markDeleted(frame.outIdx)
		return p.resolveAdjacentClosed(closeParen + 1)
	}

	closeOutIdx := p.appendByte(']')
	p.closedStack = append(p.closedStack, closedBracket{
		openOutIdx:    frame.outIdx,
		closeOutIdx:   closeOutIdx,
		isImage:       frame.isImage,
		hasNestedLink: frame.hasNestedLink,
		nestedImages:  frame.nestedImages,
	})
	return i + 1
}

func (p *linkProcessor) resolveAdjacentClosed(i int) int {
	n := len(p.md)
	for i < n && p.md[i] == '(' && p.parenMatch[i] > 0 && len(p.closedStack) > 0 {
		top := p.closedStack[len(p.closedStack)-1]
		if top.closeOutIdx != p.lastLive {
			break
		}
		p.closedStack = p.closedStack[:len(p.closedStack)-1]
		closeParen := p.parenMatch[i] - 1
		rawURL := extractDestination(p.md[i+1 : closeParen])
		if p.validate(rawURL) {
			p.recordSafeLink(top.openOutIdx, top.closeOutIdx, top.isImage, top.hasNestedLink, top.nestedImages, rawURL)
			p.appendSlice(p.md[i : closeParen+1])
			return closeParen + 1
		}
		p.markDeleted(top.openOutIdx)
		p.markDeleted(top.closeOutIdx)
		i = closeParen + 1
	}
	return i
}

func (p *linkProcessor) recordSafeLink(openOutIdx, labelEnd int, isImage, hasNestedLink bool, nestedImages int, rawURL string) {
	if len(p.openStack) > 0 {
		parent := &p.openStack[len(p.openStack)-1]
		if isImage {
			parent.nestedImages++
		} else {
			parent.hasNestedLink = true
		}
	}
	if !p.collectLinks {
		return
	}
	// CommonMark forbids links inside links; also bound nested image extraction
	// so adversarial nesting remains strictly O(n) in output size and runtime.
	if hasNestedLink || (isImage && nestedImages > 0) || nestedImages > 1 {
		return
	}
	p.links = append(p.links, Link{
		Text: p.liveText(openOutIdx+1, labelEnd),
		URL:  rawURL,
	})
}

func (p *linkProcessor) appendByte(b byte) int {
	idx := len(p.out)
	p.out = append(p.out, b)
	p.deleted = append(p.deleted, false)
	p.prevLive = append(p.prevLive, p.lastLive)
	p.lastLive = idx
	return idx
}

func (p *linkProcessor) appendSlice(s string) {
	for i := 0; i < len(s); i++ {
		p.appendByte(s[i])
	}
}

func (p *linkProcessor) markDeleted(idx int) {
	p.deleted[idx] = true
	for p.lastLive >= 0 && p.deleted[p.lastLive] {
		p.lastLive = p.prevLive[p.lastLive]
	}
}

func (p *linkProcessor) liveText(start, end int) string {
	buf := make([]byte, 0, end-start)
	for i := start; i < end; i++ {
		if !p.deleted[i] {
			buf = append(buf, p.out[i])
		}
	}
	return string(buf)
}

func (p *linkProcessor) buildOutput() string {
	return p.liveText(0, len(p.out))
}

// computeParenMatches computes matching ')' indices for every '(' in md in O(n)
// time. match[openIdx] stores closeIdx+1 (so 0 represents an unmatched '(').
func computeParenMatches(md string) []int {
	n := len(md)
	match := make([]int, n)
	var stack []int

	for i := 0; i < n; {
		ch := md[i]
		if ch == '\\' && i+1 < n {
			i += 2
			continue
		}
		if ch == '(' {
			stack = append(stack, i)
			if end := scanAngleDestination(md, i+1); end > 0 {
				i = end + 1
				continue
			}
			i++
			continue
		}
		if ch == ')' && len(stack) > 0 {
			openIdx := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			match[openIdx] = i + 1
		}
		i++
	}
	return match
}

// scanAngleDestination checks whether md[start:] begins with optional spaces/tabs
// followed by a Markdown angle-bracketed destination (<...>). Returns the index
// of the closing '>' or -1 if none is found before a newline or another '<'.
func scanAngleDestination(md string, start int) int {
	n := len(md)
	j := start
	for j < n && (md[j] == ' ' || md[j] == '\t') {
		j++
	}
	if j >= n || md[j] != '<' {
		return -1
	}
	for k := j + 1; k < n; k++ {
		if md[k] == '\\' && k+1 < n {
			k++
			continue
		}
		if md[k] == '>' {
			return k
		}
		if md[k] == '\n' || md[k] == '\r' || md[k] == '<' {
			return -1
		}
	}
	return -1
}

// extractDestination extracts the raw URL from inside "(...)", unwrapping
// optional <...> delimiters and stripping any optional trailing link title.
func extractDestination(inner string) string {
	trimmed := strings.TrimSpace(inner)
	if trimmed == "" {
		return ""
	}
	if trimmed[0] == '<' {
		if end := scanAngleDestination(trimmed, 0); end > 0 {
			rest := strings.TrimSpace(trimmed[end+1:])
			if rest == "" || isValidQuotedTitle(rest) {
				return trimmed[1:end]
			}
		}
		return trimmed
	}
	// Strip an optional quoted title separated by ASCII whitespace (e.g. `https://a.com "title"`).
	if idx := findTitleSeparator(trimmed); idx >= 0 {
		return trimmed[:idx]
	}
	return trimmed
}

func findTitleSeparator(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' {
			rest := strings.TrimSpace(s[i:])
			if isValidQuotedTitle(rest) {
				return i
			}
			return -1
		}
	}
	return -1
}

func isValidQuotedTitle(s string) bool {
	if len(s) < 2 || (s[0] != '"' && s[0] != '\'') || s[len(s)-1] != s[0] {
		return false
	}
	quote := s[0]
	for i := 1; i < len(s)-1; i++ {
		if s[i] == '\\' && i+1 < len(s)-1 {
			i++
			continue
		}
		if s[i] == quote {
			return false
		}
	}
	return true
}

func hasForbiddenURLChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}
