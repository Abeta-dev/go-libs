# `urlguard` Package

The `urlguard` package provides zero-dependency (Depth-0 pure stdlib) SSRF-safe outbound URL validation, canonicalization, private/metadata IP classification, redirect-chain validation, and DNS-rebinding-resistant `net.Dialer` guards built exclusively on the Go standard library.

> **Choosing between `urlguard` and `httputil.ValidateSafeURL`**: Use `urlguard` for outbound SSRF defense (blocking private/loopback/CGNAT/metadata IPs, DNS rebinding via `SafeDialContext`, and redirect SSRF via `SafeCheckRedirect`). Use `httputil.ValidateSafeURL` when only syntactic HTTP(S) URL validation is needed (for example, UI links or local dev callbacks where private hosts are permitted).

## Features

- **Strict URL Validation & Canonicalization (`Validate`, `Clean`)**: Enforces HTTPS by default (`WithAllowHTTP`, `WithAllowedSchemes`), length limits (`WithMaxLength`, default `2048`), rejects embedded userinfo (`user:pass@`), IPv6 zone IDs (`%25`), non-canonical numeric IPv4 aliases (`0x7f000001`, `0177.0.0.1`, `127.1`, `2130706433`), malformed multi-dot suffixes, single-label internal DNS names (`redis`, `postgres`, `intranet.` — opt-in via `WithAllowSingleLabelHost(true)`), and local/metadata hostnames (`localhost`, `localhost.localdomain`, `metadata`, `metadata.goog`, `.localhost`, `.local`, `.localdomain`, `.internal`, `.arpa`).
- **Comprehensive Non-Public IP Blocking (`IsBlockedIP`)**: Unmaps IPv4-mapped IPv6 (`::ffff:127.0.0.1`), fails closed on zoned IPv6 addresses, and blocks loopback, RFC 1918 private, link-local, multicast, unspecified, CGNAT (`100.64.0.0/10`), cloud instance metadata (`169.254.169.254`, `fd00:ec2::254`), benchmark (`198.18.0.0/15`, `2001:2::/48`), documentation/TEST-NET ranges, deprecated IPv4-compatible/translated/site-local IPv6, and IPv6 ULA (`fc00::/7`).
- **DNS-Rebinding-Safe Dialer, IP Resolver & Redirect Guard (`SafeDialContext`, `SafeDialFunc`, `ResolveAndValidateIPs`, `SafeCheckRedirect`, `WithMaxRedirects`, `WithStripSensitiveHeadersOnRedirect`, `Resolver`, `WithResolver`)**: Resolves hostnames via a configurable `Resolver` (`*net.Resolver`), rejects connections if any resolved IP is blocked, dials validated IP literals directly (for both `*net.Dialer` and custom `DialFunc`), enforces exact redirect hop budgets (including `WithMaxRedirects(0)`), and strips `Authorization`, `Cookie`, and `Proxy-Authorization` across cross-origin redirects by default.

## Usage

```go
package main

import (
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/urlguard"
)

func main() {
	clean := urlguard.Clean("HTTPS://API.Example.COM/webhook")
	fmt.Println(clean) // https://api.example.com/webhook

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: urlguard.SafeDialContext(&net.Dialer{Timeout: 5 * time.Second}),
		},
		CheckRedirect: urlguard.SafeCheckRedirect(),
	}
	_ = client
}
```

## Redirect Budget Semantics (`WithMaxRedirects`)

`SafeCheckRedirect` counts redirect hops exactly: `WithMaxRedirects(N)` allows **N** redirect hops and rejects hop **N+1** with `ErrTooManyRedirects` (default `DefaultMaxRedirects = 10`: ten hops pass, the eleventh is blocked; `WithMaxRedirects(0)` rejects the first redirect). net/http passes every request already issued as `via`, so the rule is `len(via) > N`.

| `WithMaxRedirects` | 0 hops | 1 hop | 3 hops | 4 hops |
|---|---|---|---|---|
| `0` | allowed | blocked | blocked | blocked |
| `1` | allowed | allowed | blocked | blocked |
| `3` | allowed | allowed | allowed | **blocked** |

This behavior has been in place since the `v0.13.0` off-by-one fix and is pinned by `TestSafeCheckRedirect_MaxRedirectsSemantics` (real `http.Client` against an `httptest` redirect chain) and `ExampleSafeCheckRedirect_hopSemantics`. If your SSRF tests asserted that an `N`-hop chain is rejected, update them: an `N`-hop chain now succeeds and an `(N+1)`-hop chain is the rejection case.
