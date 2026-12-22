// SPDX-License-Identifier: MIT

package oauthstate

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidCallbackURL is returned by BuildSafeCallbackRedirect when baseOrigin
// or callbackPath violates strict same-origin or relative-path safety rules.
var ErrInvalidCallbackURL = errors.New("oauthstate: invalid callback redirect URL")

var (
	urlUserInfoRedact = regexp.MustCompile(`(?i)(https?://)[^/\s@"'<>?#]+@`)

	jsonSecretRedact = regexp.MustCompile(
		`(?i)(["'](?:client_secret|access_token|refresh_token|id_token|code_verifier|code|authorization|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token|secret|password)["']\s*:\s*)(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')`,
	)

	escapedJSONSecretRedact = regexp.MustCompile(
		`(?i)(\\"(?:client_secret|access_token|refresh_token|id_token|code_verifier|code|authorization|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token|secret|password)\\"\s*:\s*)\\"(?:\\\\\\"|\\\\|\\[^"]|[^"\\])*\\"`,
	)

	queryAuthSecretRedact = regexp.MustCompile(
		`(?i)(^|[?&#,\s;({\["'|<])(authorization)=[ \t]*(?:\[REDACTED\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|(?:(?:bearer|basic|token|digest|oauth|dpop)(?:[ \t]+|%20|\+))?[^\s&"',;}\])#<>]+)`,
	)

	querySecretRedact = regexp.MustCompile(
		`(?i)(^|[?&#,\s;({\["'|<])(client_secret|access_token|refresh_token|id_token|code_verifier|code|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token|secret|password)=[ \t]*(?:\[REDACTED\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^&\s"',;}\])#<>]+)`,
	)

	percentQuerySecretRedact = regexp.MustCompile(
		`(?i)(^|%3f|%26|%23|[?&#,\s;({\["'|<])(client_secret|access_token|refresh_token|id_token|code_verifier|code|authorization|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token|secret|password)%3d(?:\[REDACTED\]|(?:[^%&\s"',;}\])#<>]|%(?:[1456789a-f][0-9a-f]|0[0-9bce-f]|2[145789a-f]|3[0-9ad]))+)`,
	)

	authHeaderRedact = regexp.MustCompile(
		`(?i)(^|[\s,;({\["'|<])(authorization)\s*:\s*(?:\[REDACTED\]|\[(?:(?:bearer|basic|token|digest|oauth|dpop)\s+)?[^\]]*\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|(?:(?:bearer|basic|token|digest|oauth|dpop)\s+)?[^\s"',;&}\])<>]+)`,
	)

	colonSecretRedact = regexp.MustCompile(
		`(?i)(^|[\s,;({\["'|<])(client_secret|access_token|refresh_token|id_token|code_verifier|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|secret|password)\s*:\s*(?:\[REDACTED\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s"',;&}\])<>]+)`,
	)

	bearerTokenRedact = regexp.MustCompile(`(?i)\bbearer\s+(?:\[REDACTED\]|[^\s"',;&}\])<>]+)`)
	dpopTokenRedact   = regexp.MustCompile(`(?i)\bdpop\s+(?:\[REDACTED\]|[^\s"',;&}\])<>]+)`)
)

// RedactError scrubs OAuth credentials and query secrets (client_secret,
// access_token, refresh_token, id_token, code, code_verifier, authorization,
// Bearer/DPoP tokens, percent-encoded query secrets, and embedded URL credentials)
// from raw provider error text so failures can be safely logged or surfaced.
// RedactError is idempotent.
func RedactError(raw string) string {
	if raw == "" {
		return ""
	}
	clean := urlUserInfoRedact.ReplaceAllString(raw, "${1}[REDACTED]@")
	clean = jsonSecretRedact.ReplaceAllString(clean, `${1}"[REDACTED]"`)
	clean = escapedJSONSecretRedact.ReplaceAllString(clean, `${1}\"[REDACTED]\"`)
	clean = queryAuthSecretRedact.ReplaceAllString(clean, "${1}${2}=[REDACTED]")
	clean = querySecretRedact.ReplaceAllString(clean, "${1}${2}=[REDACTED]")
	clean = percentQuerySecretRedact.ReplaceAllString(clean, "${1}${2}%3D[REDACTED]")
	clean = authHeaderRedact.ReplaceAllString(clean, "${1}${2}: [REDACTED]")
	clean = colonSecretRedact.ReplaceAllString(clean, "${1}${2}: [REDACTED]")
	clean = bearerTokenRedact.ReplaceAllString(clean, "Bearer [REDACTED]")
	clean = dpopTokenRedact.ReplaceAllString(clean, "DPoP [REDACTED]")
	return clean
}

// BuildSafeCallbackRedirect constructs a canonical same-origin SPA callback
// redirect URL from baseOrigin, callbackPath, and optional encoded query params.
//
// baseOrigin must use "https://" (or "http://localhost" / "http://127.0.0.1"
// with an optional valid port) and must not include userinfo, paths, queries,
// fragments, or control characters. callbackPath must be a clean relative path
// beginning with "/" without "//", backslashes, traversal segments, scheme
// injection, query/fragment delimiters, double percent-encoding, or control chars.
func BuildSafeCallbackRedirect(baseOrigin, callbackPath string, params url.Values) (string, error) {
	origin, err := canonicalizeOrigin(baseOrigin)
	if err != nil {
		return "", err
	}
	path, err := validateCallbackPath(callbackPath)
	if err != nil {
		return "", err
	}
	if encoded := params.Encode(); encoded != "" {
		return origin + path + "?" + encoded, nil
	}
	return origin + path, nil
}

func canonicalizeOrigin(raw string) (string, error) {
	u, err := parseOriginURL(raw)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	bracketed := strings.HasPrefix(u.Host, "[")
	host, ok := normalizeOriginHost(strings.ToLower(u.Hostname()), bracketed)
	port := u.Port()
	if !ok || !isValidPort(port) || !isAllowedOriginSchemeHost(scheme, host) {
		return "", ErrInvalidCallbackURL
	}
	return formatOrigin(scheme, host, port, bracketed), nil
}

func parseOriginURL(raw string) (*url.URL, error) {
	if !utf8.ValidString(raw) || hasControlBackslashOrBidi(raw) {
		return nil, ErrInvalidCallbackURL
	}
	trimmed := strings.Trim(raw, " ")
	if trimmed == "" || strings.ContainsAny(trimmed, "?#") || hasWhitespaceRune(trimmed) {
		return nil, ErrInvalidCallbackURL
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" {
		return nil, ErrInvalidCallbackURL
	}
	if (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") || strings.Contains(u.Host, "%") {
		return nil, ErrInvalidCallbackURL
	}
	return u, nil
}

func isAllowedOriginSchemeHost(scheme, host string) bool {
	if scheme == "https" {
		return true
	}
	return scheme == "http" && (host == "localhost" || host == "127.0.0.1")
}

func formatOrigin(scheme, host, port string, bracketed bool) string {
	hostPart := host
	if bracketed {
		hostPart = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + hostPart + ":" + port
	}
	return scheme + "://" + hostPart
}

func normalizeOriginHost(host string, bracketed bool) (string, bool) {
	if host == "" {
		return "", false
	}
	if bracketed {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", false
		}
		return addr.String(), true
	}
	if len(host) > 253 || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return "", false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !isValidDNSLabel(label) {
			return "", false
		}
	}
	return host, true
}

func isValidDNSLabel(label string) bool {
	if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := range len(label) {
		c := label[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func isValidPort(port string) bool {
	if port == "" {
		return true
	}
	if len(port) > 5 || port[0] == '0' {
		return false
	}
	var n int
	for i := range len(port) {
		c := port[i]
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n <= 65535
}

func validateCallbackPath(callbackPath string) (string, error) {
	if callbackPath == "" || !utf8.ValidString(callbackPath) || hasForbiddenPathRune(callbackPath) || !isSafeRelativePath(callbackPath) {
		return "", ErrInvalidCallbackURL
	}
	if strings.Contains(callbackPath, "%") {
		decoded, err := url.PathUnescape(callbackPath)
		if err != nil || !utf8.ValidString(decoded) || strings.Contains(decoded, "%") || hasForbiddenPathRune(decoded) || !isSafeRelativePath(decoded) {
			return "", ErrInvalidCallbackURL
		}
	}
	return callbackPath, nil
}

func isSafeRelativePath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "//") || strings.ContainsAny(p, "?#") {
		return false
	}
	segments := strings.Split(p[1:], "/")
	if strings.Contains(segments[0], ":") {
		return false
	}
	for _, seg := range segments {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func hasControlBackslashOrBidi(s string) bool {
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

func hasWhitespaceRune(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func hasForbiddenPathRune(s string) bool {
	return hasControlBackslashOrBidi(s) || hasWhitespaceRune(s)
}
