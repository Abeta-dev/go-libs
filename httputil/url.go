// SPDX-License-Identifier: MIT

package httputil

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// DefaultMaxURLLength is the maximum URL length permitted by ValidateSafeURL
// when URLOptions.MaxLength is <= 0.
const DefaultMaxURLLength = 2048

// Sentinel errors returned by ValidateSafeURL.
var (
	// ErrInvalidURL is returned when a URL is empty, malformed, lacks a host, or
	// contains control characters or backslashes.
	ErrInvalidURL = errors.New("httputil: invalid URL")
	// ErrURLTooLong is returned when a URL exceeds the configured maximum length.
	ErrURLTooLong = errors.New("httputil: URL exceeds maximum length")
	// ErrDisallowedURLScheme is returned when a URL scheme is not permitted.
	ErrDisallowedURLScheme = errors.New("httputil: URL scheme not allowed")
	// ErrURLUserInfoDisallowed is returned when userinfo is present and disallowed.
	ErrURLUserInfoDisallowed = errors.New("httputil: URL user info not allowed")
)

// URLOptions configures safe URL validation in ValidateSafeURL.
type URLOptions struct {
	// AllowHTTP permits plain "http" URLs in addition to "https".
	AllowHTTP bool
	// MaxLength caps the trimmed URL length in bytes. Defaults to DefaultMaxURLLength (2048).
	MaxLength int
	// AllowUserInfo permits embedded userinfo (user:pass@host) when true.
	AllowUserInfo bool
}

// ValidateSafeURL parses and validates raw as a syntactically safe absolute
// HTTP(S) URL according to opts. It rejects empty strings, ASCII/Unicode C1
// control characters, BiDi overrides, embedded whitespace, backslashes, relative
// URLs, missing or malformed hosts (leading/multi-dot labels, IPv6 zone IDs),
// out-of-range ports, disallowed schemes (such as javascript: or data:),
// excessive lengths, and (by default) embedded userinfo.
//
// For outbound SSRF defense (blocking private/loopback/metadata IPs, DNS
// rebinding, and redirect-chain SSRF), use package urlguard instead.
func ValidateSafeURL(raw string, opts URLOptions) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidURL
	}

	maxLen := opts.MaxLength
	if maxLen <= 0 {
		maxLen = DefaultMaxURLLength
	}
	if len(trimmed) > maxLen {
		return "", ErrURLTooLong
	}

	if hasDisallowedURLRune(trimmed) {
		return "", ErrInvalidURL
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidURL, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && (scheme != "http" || !opts.AllowHTTP) {
		return "", ErrDisallowedURLScheme
	}

	if !isValidURLHostAndPort(u) {
		return "", ErrInvalidURL
	}

	if u.User != nil && !opts.AllowUserInfo {
		return "", ErrURLUserInfoDisallowed
	}

	u.Scheme = scheme
	return u.String(), nil
}

func isValidURLHostAndPort(u *url.URL) bool {
	if u.Opaque != "" || u.Host == "" || strings.HasSuffix(u.Host, ":") || strings.Contains(u.Host, "%") {
		return false
	}
	host := u.Hostname()
	if host == "" || strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	return isValidPort(u.Port())
}

func hasDisallowedURLRune(s string) bool {
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) || isBidiOrFormatRune(r) {
			return true
		}
	}
	return false
}

// IsSafeHTTPURL reports whether raw is a valid absolute http:// or https:// URL
// with default safety constraints (max 2048 bytes, no userinfo, no control chars).
func IsSafeHTTPURL(raw string) bool {
	_, err := ValidateSafeURL(raw, URLOptions{AllowHTTP: true})
	return err == nil
}

// IsSafeHTTPSURL reports whether raw is a valid absolute https:// URL with
// default safety constraints (max 2048 bytes, no userinfo, no control chars).
func IsSafeHTTPSURL(raw string) bool {
	_, err := ValidateSafeURL(raw, URLOptions{AllowHTTP: false})
	return err == nil
}
