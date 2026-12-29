# `hmacauth`

Zero-dependency Depth-0 Go standard library package for canonical HMAC-SHA256 request signing, constant-time verification, bounded sliding-window anti-replay protection, and private / Tailscale CGNAT peer filtering.

## Features

- **Host and Header Signing (`SignHTTPRequest` / `SignCanonicalRequest` / `VerifyCanonicalRequest`)**: Signs the versioned `HMACAUTH-SHA256-HOST-V1` payload covering `METHOD`, `CanonicalHost` (lowercased, OWS-trimmed, trailing dot and trailing empty `:` port dropped; empty, malformed, or control-character hosts fail closed), escaped path (`""` normalized to `"/"` by `SignHTTPRequest` to match `net/http` wire format), `CanonicalQuery`, `SIGNED_HEADER_NAMES` (sorted lowercase tokens joined by `;`), each signed header using injective count-prefixed framing (`<name>:<count>\n` followed by `<count>` HTTP OWS-trimmed value lines), timestamp, nonce, and `SHA256_HEX(body)`. Because each header records its exact value count, an absent header (`name:0`) never collides with a present empty header (`name:1\n`), and a single comma-containing value (`name:1\nread,write`) never collides with split multi-value headers (`name:2\nread\nwrite`). Raw control characters (`\r`, `\n`, `\x00`) are rejected before any OWS trimming. `NewMiddleware` accepts only this host-covering form by default; set `Config.AllowLegacySignatures` to also accept the older path and path-and-query forms while clients migrate (ignored when `SignedHeaders` is set).
- **Canonical HMAC-SHA256 Signing (`SignRequestWithQuery` / `VerifySignatureWithQuery`)**: Signs `METHOD\nPATH\nCANONICAL_QUERY\nTIMESTAMP\nNONCE\nSHA256_HEX(body)` using the URL-escaped path (`r.URL.EscapedPath()`), sorted query keys preserving repeated-key value order (`CanonicalQuery`), CR/LF/NUL delimiter rejection, and constant-time `crypto/hmac.Equal` verification. Neither this form nor the older path-only `SignRequest` / `VerifySignature` format covers the host, so `NewMiddleware` rejects both unless `Config.AllowLegacySignatures` is set, and then accepts the path-only form only for requests without a query string (`RawQuery == "" && !ForceQuery`). New clients should sign with `SignHTTPRequest` / `SignCanonicalRequest`.
- **Bounded Anti-Replay (`NonceStore`, `ReplayGuard`)**: Thread-safe sliding-window min-heap `NewNonceStore(ttl, maxEntries)` with `Check` / `CheckAndRemember(nonce, now)`, `MaxNonceLength` bounds (`ErrInvalidNonce`), and out-of-order-safe expired-entry pruning. A full store refuses new nonces (`ErrNonceStoreFull`, HTTP 503) instead of evicting live ones (`ErrNonceReplay`, HTTP 401); set `Config.ReplayGuard` to a shared store when several instances verify the same clients.
- **Private & Tailscale Network Guard (`IsPrivateOrTailscaleIP`)**: Allows loopback, RFC 1918 private, link-local, Tailscale CGNAT (`100.64.0.0/10`), and IPv6 ULA (`fc00::/7`) peers while unmapping IPv4-in-IPv6 addresses.
- **Standard `net/http` Middleware (`NewMiddleware`)**: Validates peer IP, duplicate auth headers, nonce length/control chars, overflow-safe timestamp clock skew (Unix seconds or RFC 3339, pre- and post-body read), bounded body buffering/restoration (`MaxBodyBytes`), HMAC signature, and nonce replay with `nosniff` + `no-store` JSON error responses.

## Canonical `HMACAUTH-SHA256-HOST-V1` Payload

```text
HMACAUTH-SHA256-HOST-V1
METHOD
HOST
PATH
CANONICAL_QUERY
SIGNED_HEADER_NAMES
name1:count1
value1_1
...
TIMESTAMP
NONCE
SHA256_HEX(body)
```

## Usage

```go
mw, err := hmacauth.NewMiddleware(hmacauth.Config{
	Secret:                sharedSecret,
	MaxClockSkew:          5 * time.Minute,
	RequirePrivateNetwork: true,
	NonceStore:            hmacauth.NewNonceStore(10*time.Minute, 10000),
})
if err != nil {
	log.Fatal(err)
}
mux.Handle("/api/sync", mw(syncHandler))
```

To cover the host and selected headers, configure the server and sign each client request with the same header list:

```go
mw, err := hmacauth.NewMiddleware(hmacauth.Config{
	Secret:        sharedSecret,
	SignedHeaders: []string{"X-Tenant-ID", "Content-Type"}, // header values are signed along with the host
})

// Client: set the timestamp, nonce and signed headers, then sign.
req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
req.Header.Set(hmacauth.DefaultNonceHeader, nonce)
req.Header.Set(hmacauth.DefaultSignatureHeader,
	hmacauth.SignHTTPRequest(sharedSecret, req, []string{"X-Tenant-ID", "Content-Type"}, ts, nonce, body))
```

The server checks the host it receives in `r.Host`. Behind a proxy that rewrites `Host`, sign the host the service sees.
