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
	"slices"
	"strconv"
	"strings"
)

// canonicalRequestVersion prefixes the host-covering signing payload so its
// digests can never collide with the older path-only or path-and-query forms.
const canonicalRequestVersion = "HMACAUTH-SHA256-HOST-V1"

var colonByte = []byte{':'}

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
//	name1:count1
//	value1_1
//	...
//	TIMESTAMP
//	NONCE
//	SHA256_HEX(body)
//
// HOST is CanonicalHost(Host) and must be non-empty and free of path, query,
// fragment, userinfo, whitespace, or control characters. PATH should be the
// URL-escaped path (r.URL.EscapedPath()). SIGNED_HEADER_NAMES is the lowercase,
// sorted, de-duplicated SignedHeaders joined with ";". Each signed header is
// then framed as "name:count" followed by count lines, each containing one HTTP
// OWS-trimmed (" \t") value from Headers in order. An absent header is framed
// as "name:0" with zero value lines, distinguishing it from a present empty
// header ("name:1" followed by one empty line) and distinguishing a single
// comma-containing value ("name:1\na,b") from multiple values ("name:2\na\nb").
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

type signedHeaderSpec struct {
	lower string
	canon string
}

type preparedSignedHeaders struct {
	headers   []signedHeaderSpec
	namesLine string
}

// CanonicalHost lowercases host, trims leading and trailing spaces/tabs,
// drops a trailing empty port (":"), and removes a trailing dot from its name,
// so "API.Example.com." and "api.example.com" sign the same. A non-empty port
// is kept as given.
func CanonicalHost(host string) string {
	host = strings.ToLower(strings.Trim(host, " \t"))
	name, port := host, ""
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		name, port = host[:i], host[i:]
	}
	if port == ":" {
		port = ""
	}
	return strings.TrimSuffix(name, ".") + port
}

// SignCanonicalRequest returns the lowercase hex HMAC-SHA256 signature over
// the host-covering canonical payload described on CanonicalRequest. It
// returns "" when secret is empty, Host is empty or malformed, SignedHeaders
// contains an invalid header token, or any field contains CR, LF or NUL.
func SignCanonicalRequest(secret string, in CanonicalRequest) string {
	signed, ok := prepareSignedHeaders(in.SignedHeaders)
	if !ok {
		return ""
	}
	sum, ok := computeCanonicalRequestMACPrepared(secret, in, signed)
	if !ok {
		return ""
	}
	return hex.EncodeToString(sum[:])
}

// VerifyCanonicalRequest checks providedHex against SignCanonicalRequest's
// digest in constant time. Empty secrets, empty or malformed hosts, invalid
// SignedHeaders, fields containing CR/LF/NUL, and malformed signatures return
// false.
func VerifyCanonicalRequest(secret string, in CanonicalRequest, providedHex string) bool {
	signed, ok := prepareSignedHeaders(in.SignedHeaders)
	if !ok {
		return false
	}
	return verifyCanonicalRequestPrepared(secret, in, signed, providedHex)
}

func verifyCanonicalRequestPrepared(secret string, in CanonicalRequest, signed preparedSignedHeaders, providedHex string) bool {
	provided, ok := decodeSignature(providedHex)
	if !ok {
		return false
	}
	expected, ok := computeCanonicalRequestMACPrepared(secret, in, signed)
	return ok && hmac.Equal(expected[:], provided[:])
}

// SignHTTPRequest signs r for a middleware configured with the same
// SignedHeaders. It covers r.Method, the host (r.Host, or r.URL.Host when
// r.Host is empty or OWS-only, as net/http sends it), r.URL.EscapedPath()
// (normalized to "/" when empty, matching net/http wire format),
// r.URL.RawQuery, the signedHeaders values from r.Header, timestamp, nonce and
// body. Set the timestamp, nonce and signed headers on r before sending.
func SignHTTPRequest(secret string, r *http.Request, signedHeaders []string, timestamp, nonce string, body []byte) string {
	if r == nil || r.URL == nil {
		return ""
	}
	host := r.Host
	if strings.Trim(host, " \t") == "" {
		host = r.URL.Host
	}
	path := r.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	return SignCanonicalRequest(secret, CanonicalRequest{
		Method:        r.Method,
		Host:          host,
		Path:          path,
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

// prepareSignedHeaders returns the normalized lowercase, sorted, de-duplicated
// header names, their canonical MIME lookup keys, and the ";"-joined header
// names line, or false if any name is empty or not a valid header token.
func prepareSignedHeaders(names []string) (preparedSignedHeaders, bool) {
	if len(names) == 0 {
		return preparedSignedHeaders{}, true
	}
	lowerNames := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		lower := strings.ToLower(strings.Trim(name, " \t"))
		if !validHeaderToken(lower) {
			return preparedSignedHeaders{}, false
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		lowerNames = append(lowerNames, lower)
	}
	slices.Sort(lowerNames)
	headers := make([]signedHeaderSpec, len(lowerNames))
	for i, name := range lowerNames {
		headers[i] = signedHeaderSpec{
			lower: name,
			canon: textproto.CanonicalMIMEHeaderKey(name),
		}
	}
	return preparedSignedHeaders{
		headers:   headers,
		namesLine: strings.Join(lowerNames, ";"),
	}, true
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

func isValidCanonicalHost(host string) bool {
	if host == "" || host[0] == ':' {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c <= 0x20 || c == 0x7f || c == '/' || c == '?' || c == '#' || c == '@' {
			return false
		}
	}
	return true
}

func hasInvalidCanonicalFields(in CanonicalRequest, headers []signedHeaderSpec) bool {
	if hasCanonicalControl(in.Method) || hasCanonicalControl(in.Host) ||
		hasCanonicalControl(in.Path) || hasCanonicalControl(in.RawQuery) ||
		hasCanonicalControl(in.Timestamp) || hasCanonicalControl(in.Nonce) {
		return true
	}
	for _, h := range headers {
		for _, v := range in.Headers[h.canon] {
			if hasCanonicalControl(v) {
				return true
			}
		}
	}
	return false
}

func computeCanonicalRequestMACPrepared(secret string, in CanonicalRequest, signed preparedSignedHeaders) ([sha256.Size]byte, bool) {
	var out [sha256.Size]byte
	if secret == "" || hasInvalidCanonicalFields(in, signed.headers) {
		return out, false
	}
	host := CanonicalHost(in.Host)
	if !isValidCanonicalHost(host) {
		return out, false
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
	writeLine(signed.namesLine)

	var countBuf [20]byte
	for _, h := range signed.headers {
		vals := in.Headers[h.canon]
		_, _ = io.WriteString(mac, h.lower)
		_, _ = mac.Write(colonByte)
		_, _ = mac.Write(strconv.AppendInt(countBuf[:0], int64(len(vals)), 10))
		_, _ = mac.Write(newlineByte)
		for _, v := range vals {
			writeLine(strings.Trim(v, " \t"))
		}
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
