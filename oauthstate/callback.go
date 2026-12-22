// SPDX-License-Identifier: MIT

package oauthstate

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// ErrInvalidCallbackURL is returned by BuildSafeCallbackRedirect when baseOrigin
// or callbackPath violates strict same-origin or relative-path safety rules.
var ErrInvalidCallbackURL = errors.New("oauthstate: invalid callback redirect URL")

var (
	urlUserInfoRedact = regexp.MustCompile(`(?i)(https?://)[^/\s@"'<>]+:[^/\s@"'<>]+@`)

	jsonSecretRedact = regexp.MustCompile(
		`(?i)(["'](?:client_secret|access_token|refresh_token|id_token|code_verifier|code|authorization|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token)["']\s*:\s*)(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')`,
	)

	escapedJSONSecretRedact = regexp.MustCompile(
		`(?i)(\\"(?:client_secret|access_token|refresh_token|id_token|code_verifier|code|authorization|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token)\\"\s*:\s*)\\"(?:[^"\\]|\\[^"])*\\"`,
	)

	querySecretRedact = regexp.MustCompile(
		`(?i)(^|[?&#,\s;({\["'|<])(client_secret|access_token|refresh_token|id_token|code_verifier|code|authorization|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token|api_key|apikey|token|secret|password)=[ \t]*(?:\[REDACTED\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^&\s"',;}\])#<>]+)`,
	)

	authHeaderRedact = regexp.MustCompile(
		`(?i)(^|[\s,;({\["'|<])(authorization)\s*:\s*(?:\[REDACTED\]|\[(?:(?:bearer|basic|token|digest|oauth)\s+)?[^\]]*\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|(?:(?:bearer|basic|token|digest|oauth)\s+)?[^\s"',;&}\])<>]+)`,
	)

	colonSecretRedact = regexp.MustCompile(
		`(?i)(^|[\s,;({\["'|<])(client_secret|access_token|refresh_token|id_token|code_verifier|client_assertion|fb_exchange_token|oauth_token_secret|oauth_token)\s*:\s*(?:\[REDACTED\]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s"',;&}\])<>]+)`,
	)

	bearerTokenRedact = regexp.MustCompile(`(?i)\bbearer\s+(?:\[REDACTED\]|[^\s"',;&}\])<>]+)`)
)

// RedactError scrubs OAuth credentials and query secrets (client_secret,
// access_token, refresh_token, id_token, code, code_verifier, authorization,
// Bearer tokens, and embedded URL credentials) from raw provider error text so
// failures can be safely logged or surfaced. RedactError is idempotent.
func RedactError(raw string) string {
	if raw == "" {
		return ""
	}
	clean := urlUserInfoRedact.ReplaceAllString(raw, "${1}[REDACTED]@")
	clean = jsonSecretRedact.ReplaceAllString(clean, `${1}"[REDACTED]"`)
	clean = escapedJSONSecretRedact.ReplaceAllString(clean, `${1}\"[REDACTED]\"`)
	clean = querySecretRedact.ReplaceAllString(clean, "${1}${2}=[REDACTED]")
	clean = authHeaderRedact.ReplaceAllString(clean, "${1}${2}: [REDACTED]")
	clean = colonSecretRedact.ReplaceAllString(clean, "${1}${2}: [REDACTED]")
	clean = bearerTokenRedact.ReplaceAllString(clean, "Bearer [REDACTED]")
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
	if hasControlBackslashOrBidi(raw) {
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
		if addr, err := netip.ParseAddr(host); err == nil {
			host = addr.String()
		}
		return host, true
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return "", false
	}
	for i := 0; i < len(host); i++ {
		if !isHostnameByte(host[i]) {
			return "", false
		}
	}
	return host, true
}

func isHostnameByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.'
}

func isValidPort(port string) bool {
	if port == "" {
		return true
	}
	if len(port) > 5 || port[0] == '0' {
		return false
	}
	var n int
	for i := 0; i < len(port); i++ {
		n = n*10 + int(port[i]-'0')
	}
	return n <= 65535
}

func validateCallbackPath(callbackPath string) (string, error) {
	if callbackPath == "" || hasForbiddenPathRune(callbackPath) || !isSafeRelativePath(callbackPath) {
		return "", ErrInvalidCallbackURL
	}
	if strings.Contains(callbackPath, "%") {
		decoded, err := url.PathUnescape(callbackPath)
		if err != nil || strings.Contains(decoded, "%") || hasForbiddenPathRune(decoded) || !isSafeRelativePath(decoded) {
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
		if r == '\\' || unicode.IsControl(r) || isBidiRune(r) {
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

func isBidiRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == 0x200E || r == 0x200F || r == 0x061C
}
