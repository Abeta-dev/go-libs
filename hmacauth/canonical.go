// SPDX-License-Identifier: MIT

package hmacauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
)

// canonicalRequestVersion prefixes the host-covering signing payload so its
// digests can never collide with the older path-only or path-and-query forms.
const canonicalRequestVersion = "HMACAUTH-SHA256-HOST-V1"

// ErrInvalidSignedHeader is returned by NewMiddleware when Config.SignedHeaders
// names an empty or malformed header, Host, or one of the timestamp, nonce or
// signature headers (those are covered separately or cannot sign themselves).
var ErrInvalidSignedHeader = errors.New("hmacauth: invalid signed header name")

// CanonicalRequest holds every request field covered by the host-covering
// signature produced by SignCanonicalRequest:
//
//	HMACAUTH-SHA256-HOST-V1
//	METHOD
//	HOST
//	PATH
//	CANONICAL_QUERY
//	SIGNED_HEADER_NAMES
//	name1:value1
//	...
//	TIMESTAMP
//	NONCE
//	SHA256_HEX(body)
//
// HOST is CanonicalHost(Host). PATH should be the URL-escaped path
// (r.URL.EscapedPath()). SIGNED_HEADER_NAMES is the lowercase, sorted,
// de-duplicated SignedHeaders joined with ";", followed by one "name:value"
// line per signed header, where value is the header's values from Headers,
// each trimmed, joined with ",". A signed header that is absent is signed as
// an empty value, so it cannot be added later without breaking the signature.
type CanonicalRequest struct {
	Method        string
	Host          string
	Path          string
	RawQuery      string
	Headers       http.Header
	SignedHeaders []string
	Timestamp     string
	Nonce         string
	Body          []byte
}

// CanonicalHost lowercases host and removes a trailing dot from its name, so
// "API.Example.com." and "api.example.com" sign the same. A port is kept as given.
func CanonicalHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	name, port := host, ""
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		name, port = host[:i], host[i:]
	}
	return strings.TrimSuffix(name, ".") + port
}

// SignCanonicalRequest returns the lowercase hex HMAC-SHA256 signature over
// the host-covering canonical payload described on CanonicalRequest. It
// returns "" when secret is empty or a field contains CR, LF or NUL.
func SignCanonicalRequest(secret string, in CanonicalRequest) string {
	sum, ok := computeCanonicalRequestMAC(secret, in)
	if !ok {
		return ""
	}
	return hex.EncodeToString(sum[:])
}

// VerifyCanonicalRequest checks providedHex against SignCanonicalRequest's
// digest in constant time. Empty secrets, fields containing CR/LF/NUL, and
// malformed signatures return false.
func VerifyCanonicalRequest(secret string, in CanonicalRequest, providedHex string) bool {
	provided, ok := decodeSignature(providedHex)
	if !ok {
		return false
	}
	expected, ok := computeCanonicalRequestMAC(secret, in)
	return ok && hmac.Equal(expected[:], provided[:])
}

// SignHTTPRequest signs r for a middleware configured with the same
// SignedHeaders. It covers r.Method, the host (r.Host, or r.URL.Host when
// r.Host is empty, as net/http sends it), r.URL.EscapedPath(),
// r.URL.RawQuery, the signedHeaders values from r.Header, timestamp, nonce and
// body. Set the timestamp, nonce and signed headers on r before sending.
func SignHTTPRequest(secret string, r *http.Request, signedHeaders []string, timestamp, nonce string, body []byte) string {
	if r == nil || r.URL == nil {
		return ""
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	return SignCanonicalRequest(secret, CanonicalRequest{
		Method:        r.Method,
		Host:          host,
		Path:          r.URL.EscapedPath(),
		RawQuery:      r.URL.RawQuery,
		Headers:       r.Header,
		SignedHeaders: signedHeaders,
		Timestamp:     timestamp,
		Nonce:         nonce,
		Body:          body,
	})
}

func decodeSignature(providedHex string) ([sha256.Size]byte, bool) {
	var provided [sha256.Size]byte
	trimmed := strings.TrimSpace(providedHex)
	if len(trimmed) != sha256.Size*2 {
		return provided, false
	}
	_, err := hex.Decode(provided[:], []byte(trimmed))
	return provided, err == nil
}

// normalizeSignedHeaders returns the lowercase, sorted, de-duplicated header
// names, or false if any name is empty or not a valid header token.
func normalizeSignedHeaders(names []string) ([]string, bool) {
	out := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		lower := strings.ToLower(strings.TrimSpace(name))
		if !validHeaderToken(lower) {
			return nil, false
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, lower)
	}
	sort.Strings(out)
	return out, true
}

func validHeaderToken(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func headerValue(h http.Header, name string) string {
	vals := h.Values(textproto.CanonicalMIMEHeaderKey(name))
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = strings.TrimSpace(v)
	}
	return strings.Join(parts, ",")
}

func computeCanonicalRequestMAC(secret string, in CanonicalRequest) ([sha256.Size]byte, bool) {
	var out [sha256.Size]byte
	names, ok := normalizeSignedHeaders(in.SignedHeaders)
	if secret == "" || !ok {
		return out, false
	}
	host := CanonicalHost(in.Host)
	fields := []string{in.Method, host, in.Path, in.RawQuery, in.Timestamp, in.Nonce}
	values := make([]string, len(names))
	for i, name := range names {
		values[i] = headerValue(in.Headers, name)
	}
	for _, f := range append(fields, values...) {
		if hasCanonicalControl(f) {
			return out, false
		}
	}

	mac := hmac.New(sha256.New, []byte(secret))
	writeLine := func(s string) {
		_, _ = io.WriteString(mac, s)
		_, _ = mac.Write(newlineByte)
	}
	writeLine(canonicalRequestVersion)
	writeLine(normalizedMethod(in.Method))
	writeLine(host)
	writeLine(in.Path)
	writeLine(CanonicalQuery(in.RawQuery))
	writeLine(strings.Join(names, ";"))
	for i, name := range names {
		writeLine(name + ":" + values[i])
	}
	writeLine(in.Timestamp)
	writeLine(in.Nonce)
	bodySum := sha256.Sum256(in.Body)
	var bodyHex [sha256.Size * 2]byte
	hex.Encode(bodyHex[:], bodySum[:])
	_, _ = mac.Write(bodyHex[:])
	mac.Sum(out[:0])
	return out, true
}
