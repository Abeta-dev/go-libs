# `urlguard` Package

The `urlguard` package provides zero-dependency SSRF-safe outbound URL validation, canonicalization, private/metadata IP classification, and DNS-rebinding-resistant `net.Dialer` guards built exclusively on the Go standard library.

## Features

- **Strict URL Validation & Canonicalization (`Validate`, `Clean`)**: Enforces HTTPS by default (`WithAllowHTTP`, `WithAllowedSchemes`), length limits (`WithMaxLength`, default `2048`), rejects embedded userinfo (`user:pass@`), IPv6 zone IDs (`%25`), non-canonical numeric IPv4 aliases (`0x7f000001`, `0177.0.0.1`, `127.1`, `2130706433`), and local/internal suffixes (`.localhost`, `.local`, `.internal`, `.arpa`).
- **Comprehensive Non-Public IP Blocking (`IsBlockedIP`)**: Unmaps IPv4-mapped IPv6 (`::ffff:127.0.0.1`) and blocks loopback, RFC 1918 private, link-local, multicast, unspecified, CGNAT (`100.64.0.0/10`), cloud instance metadata (`169.254.169.254`, `fd00:ec2::254`), benchmark (`198.18.0.0/15`), documentation/TEST-NET ranges, and IPv6 ULA (`fc00::/7`).
- **DNS-Rebinding-Safe Dialer (`SafeDialContext`, `Resolver`, `WithResolver`)**: Resolves hostnames via a configurable `Resolver` (`*net.Resolver`), rejects the connection if any resolved IP is blocked, and dials the validated IP literal directly.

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
	}
	_ = client
}
```
