# `piimask` Package

The `piimask` package provides zero-dependency, domain-agnostic PII masking and privacy-preserving digest helpers for DPDP/GDPR audit trails, consent receipts, and safe observability.

## Features

- **Rune-Safe Person Name Masking (`MaskPersonName`)**: Masks each whitespace-delimited token while preserving leading/trailing Unicode runes (`"Aarav Sharma"` -> `"A***v S****a"`).
- **Generic Identifier Masking (`MaskIdentifier`)**: Replaces leading runes with `'X'` while preserving a configurable number of trailing characters (for example, keeping the last 4 digits).
- **Salted Client IP Digest (`HashClientIP`)**: Computes deterministic SHA-256 hex digests over trimmed client IPs and salts for consent and audit receipts without storing raw IP addresses.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/piimask"
)

func main() {
	fmt.Println(piimask.MaskPersonName("Aarav Sharma"))   // A***v S****a
	fmt.Println(piimask.MaskIdentifier("9876543210", 4)) // XXXXXX3210
	fmt.Println(piimask.HashClientIP("192.0.2.10", "audit-salt"))
}
```
