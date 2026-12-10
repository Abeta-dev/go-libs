# `hmacauth`

Zero-dependency Depth-0 Go standard library package for canonical HMAC-SHA256 request signing, constant-time verification, bounded sliding-window anti-replay protection, and private / Tailscale CGNAT peer filtering.

## Features

- **Canonical HMAC-SHA256 Signing (`SignRequest` / `VerifySignature`)**: Signs `METHOD\nPATH\nTIMESTAMP\nNONCE\nSHA256_HEX(body)` as lowercase hex and verifies in constant time with `crypto/hmac.Equal`.
- **Bounded Anti-Replay (`NonceStore`)**: Thread-safe sliding-window `NewNonceStore(ttl, maxEntries)` and `CheckAndRemember(nonce, now)` with expired-entry pruning and bounded memory eviction.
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
