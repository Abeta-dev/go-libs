# loopbackguard

Local-first loopback security and CSRF protection for desktop and localhost BFFs:

- **`ValidateLoopbackAddr` & `IsLoopbackRemoteAddr`**: Guarantees listeners only bind to `127.0.0.0/8`, `::1`, or `localhost` (rejecting `:port`, `0.0.0.0`, `[::]`, and LAN/external addresses) and provides reusable remote peer IP loopback verification (`IsLoopbackRemoteAddr`).
- **DNS-Rebinding `Host` Allowlist**: Rejects non-loopback `Host` headers (`403 DNS_REBINDING_BLOCKED`).
- **`Origin`, `Referer` & `Sec-Fetch-Site` Same-Origin Guards**: Blocks cross-origin and cross-site subresource/mutating requests (`403 ORIGIN_MISMATCH` / `403 CROSS_SITE_BLOCKED`), with optional `WithStrictReferer(true)` validation when `Origin` is absent.
- **Constant-Time Per-Boot Ephemeral CSRF Token**: Auto-generates a 256-bit `crypto/rand` token per process boot and verifies unsafe HTTP methods using `crypto/subtle.ConstantTimeCompare`, supporting `WithFallbackCSRFHeaders`, `WithCSRFCookie`, `WithAutoNativeBypass`, and `path.Clean`-normalized segment-boundary `WithExemptPaths` (so `/health` never exempts `/health-admin` or `/health/../admin`).
- **Zero External Dependencies**: Pure Go standard library Depth-0 leaf package.

## Usage

```go
if err := loopbackguard.ValidateLoopbackAddr("127.0.0.1:8080"); err != nil {
	log.Fatal(err)
}
guard, err := loopbackguard.New()
if err != nil {
	log.Fatal(err)
}
// Inject guard.Token() into index.html via compress.WithCSRFMetaToken(guard.Token())
handler := guard.Middleware(mux)
```
