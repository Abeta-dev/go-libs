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
// its visible label text. Safe links and surrounding text are preserved.
func SanitizeLinks(md string, validator ...LinkValidator) string {
	out, _ := processLinks(md, resolveValidator(validator))
	return out
}

// ExtractLinks scans md in O(n) time and returns all inline Markdown links
// whose destinations satisfy validator (or DefaultLinkValidator when omitted).
func ExtractLinks(md string, validator ...LinkValidator) []Link {
	_, links := processLinks(md, resolveValidator(validator))
	return links
}

func resolveValidator(validators []LinkValidator) LinkValidator {
	if len(validators) > 0 && validators[0] != nil {
		return validators[0]
	}
	return DefaultLinkValidator
}

type bracketFrame struct {
	outIdx int
}

func processLinks(md string, validate LinkValidator) (string, []Link) {
	n := len(md)
	if n == 0 {
		return "", nil
	}

	parenMatch := computeParenMatches(md)
	out := make([]byte, 0, n)
	var stack []bracketFrame
	var links []Link

	for i := 0; i < n; {
		ch := md[i]
		if ch == '\\' && i+1 < n {
			out = append(out, ch, md[i+1])
			i += 2
			continue
		}
		if ch == '[' {
			stack = append(stack, bracketFrame{outIdx: len(out)})
			out = append(out, ch)
			i++
			continue
		}
		if ch == ']' && len(stack) > 0 {
			frame := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if i+1 < n && md[i+1] == '(' && parenMatch[i+1] > 0 {
				closeParen := parenMatch[i+1] - 1
				rawURL := extractDestination(md[i+2 : closeParen])
				label := string(out[frame.outIdx+1:])
				if validate(rawURL) {
					links = append(links, Link{Text: label, URL: rawURL})
					out = append(out, md[i:closeParen+1]...)
				} else {
					out = append(out[:frame.outIdx], label...)
				}
				i = closeParen + 1
				continue
			}
			out = append(out, ch)
			i++
			continue
		}
		out = append(out, ch)
		i++
	}

	return string(out), links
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
		if end := strings.IndexByte(trimmed[1:], '>'); end >= 0 {
			content := trimmed[1 : 1+end]
			if !strings.ContainsAny(content, "\n\r<") {
				return content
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
			if len(rest) >= 2 && (rest[0] == '"' || rest[0] == '\'') && rest[len(rest)-1] == rest[0] {
				return i
			}
			return -1
		}
	}
	return -1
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
