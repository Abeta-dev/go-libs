# `hmacauth`

Zero-dependency Depth-0 Go standard library package for canonical HMAC-SHA256 request signing, constant-time verification, bounded sliding-window anti-replay protection, and private / Tailscale CGNAT peer filtering.

## Features

- **Canonical HMAC-SHA256 Signing (`SignRequestWithQuery` / `VerifySignatureWithQuery`)**: Signs `METHOD\nPATH\nCANONICAL_QUERY\nTIMESTAMP\nNONCE\nSHA256_HEX(body)` (query keys sorted via `CanonicalQuery`) as lowercase hex and verifies in constant time with `crypto/hmac.Equal`. The older path-only `SignRequest` / `VerifySignature` format is accepted by the middleware only for requests without a query string.
- **Bounded Anti-Replay (`NonceStore`, `ReplayGuard`)**: Thread-safe sliding-window `NewNonceStore(ttl, maxEntries)` with `Check` / `CheckAndRemember(nonce, now)` and expired-entry pruning. A full store refuses new nonces (`ErrNonceStoreFull`, HTTP 503) instead of evicting live ones; set `Config.ReplayGuard` to a shared store when several instances verify the same clients.
- **Private & Tailscale Network Guard (`IsPrivateOrTailscaleIP`)**: Allows loopback, RFC 1918 private, link-local, Tailscale CGNAT (`100.64.0.0/10`), and IPv6 ULA (`fc00::/7`) peers while unmapping IPv4-in-IPv6 addresses.
- **Standard `net/http` Middleware (`NewMiddleware`)**: Validates peer IP, timestamp clock skew (Unix seconds or RFC 3339), bounded body buffering/restoration (`MaxBodyBytes`), HMAC signature, and nonce replay.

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
