# `forwardauth`

Zero-dependency `__Host-` HMAC-SHA256 SSO session cookie issuer/verifier and reverse-proxy `forward_auth` HTTP handler (Caddy, Traefik, Envoy `ext_authz`) with fail-closed revocation checking, spoofed header stripping, CR/LF injection rejection, and safe login redirects.

## Features

- **Depth-0 Pure Stdlib Leaf**: Zero internal `github.com/abeta-dev/go-libs/*` imports and zero external dependencies.
- **RFC 6265bis `__Host-` Cookie Enforcement (`CookieConfig`, `DefaultCookieConfig`, `Session`)**:
  - Strictly enforces `Secure: true`, `HttpOnly: true`, `Path: "/"`, `Domain: ""`, and `SameSite` in `{Lax, Strict}` whenever the cookie name uses the `__Host-` prefix.
  - Domain-separated HMAC-SHA256 cookie signatures bound to both domain tag and cookie name, with zero-downtime key rotation (`PreviousSecrets`) and `Close()` zeroization.
  - Rejects duplicate session cookies (`ErrDuplicateCookie`) to defeat cookie-tossing attacks.
- **Fail-Closed Reverse-Proxy `forward_auth` (`Handler`, `NewHandler`, `Config`, `HeaderConfig`, `DefaultHeaderConfig`, `ServeHTTP`)**:
  - Unconditionally strips configured incoming and outgoing identity headers (`X-WEBAUTH-USER`, `X-WEBAUTH-EMAIL`, `X-WEBAUTH-ROLE` by default) and sets `Cache-Control: no-store`.
  - Rejects CR/LF and ASCII control characters in session claims both on `Sign`/`SetCookie` and on `Verify`/`ServeHTTP`.
  - Structural `RevocationChecker` interface satisfied directly by `*github.com/abeta-dev/go-libs/revocation.Checker` — any checker error fails closed with `401 Unauthorized`.
  - Optional validated `LoginRedirectURL` (single-slash relative path or `https://` URL without userinfo) for browser `302 Found` redirects on unauthenticated/expired/revoked sessions.

## Quick Start

```go
checker, _ := revocation.NewChecker(revocation.NewMemoryBackend())

authHandler, err := forwardauth.NewHandler(forwardauth.Config{
	Secret:           signingSecret, // >= 32 bytes
	PreviousSecrets:  [][]byte{previousSecret},
	Revocations:      checker, // *revocation.Checker satisfies RevocationChecker directly
	LoginRedirectURL: "/login",
})
if err != nil {
	return err
}
defer authHandler.Close()

// Issue cookie after admin login:
_ = authHandler.SetCookie(w, forwardauth.Session{
	Subject: "admin_1",
	Email:   "ops@example.com",
	Role:    "Admin",
})

// Mount on internal reverse-proxy forward_auth endpoint:
mux.Handle("/internal/forward-auth", authHandler)
```
