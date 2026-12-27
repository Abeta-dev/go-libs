# `piimask` Package

The `piimask` package provides zero-dependency, domain-agnostic PII masking and privacy-preserving digest helpers for DPDP/GDPR audit trails, consent receipts, and safe observability.

## Features

- **Rune-Safe Person Name Masking (`MaskPersonName`)**: Masks each whitespace-delimited token while preserving leading/trailing Unicode runes (`"Aarav Sharma"` -> `"A***v S****a"`).
- **Generic Identifier Masking (`MaskIdentifier`)**: Replaces leading runes with `'X'` while preserving a configurable number of trailing characters (for example, keeping the last 4 digits).
- **Keyed Client IP Digest (`HMACClientIP`)**: HMAC-SHA256 over the trimmed client IP with a secret key (32+ random bytes); prefer it to the deprecated salted `HashClientIP`, whose digests can be reversed by trying all ~4 billion IPv4 addresses once the salt is known.
- **Salted Client IP Digest (`HashClientIP`, deprecated)**: Computes deterministic SHA-256 hex digests over trimmed client IPs and salts for consent and audit receipts without storing raw IP addresses.
- **OTP & Secret Scrubbing (`ScrubOTPsAndSecrets`)**: Redacts Google `G-######` codes, context-anchored OTP/MPIN/CVV/passcodes, HTTP Bearer tokens (`>= 20` chars), and common API key prefixes (`sk-`, `AIza`, `ghp_`) while preserving currency amounts (`₹1,499`, `Rs. 500`, `INR 12000`, `$49.99`) and ISO dates (`2026-12-10`).
- **Configurable Free-Text PII Scrubbing (`ScrubText`, `ScrubTextWithOptions`, `ScrubOption`, `ScrubCategory`, `WithPlaceholder`, `WithCategoryPlaceholder`, `WithRedactContactLinks`)**: Redacts email addresses (`[REDACTED_EMAIL]`), international E.164 and 10-digit phone numbers (`[REDACTED_PHONE]`), 12-digit numeric identifiers (`[REDACTED_ID]`), 10-character alphanumeric tax identifiers (`[REDACTED_TAX_ID]`), OTPs/secrets (`otp_or_secret`), and opt-in direct contact links (`mailto:`, `tel:`, `wa.me/`, `wa.link/`, `chat.whatsapp.com/`, `api.whatsapp.com/send`, `web.whatsapp.com/send`, `t.me/`, `telegram.me/` via `WithRedactContactLinks(true)`), returning deterministic sorted category names with per-category toggles (`WithRedactEmails`, `WithRedactPhones`, `WithRedactNumericIDs`, `WithRedactTaxIDs`, `WithRedactSecrets`), global custom replacement text (`WithPlaceholder`), and sentinel-isolated per-category overrides (`WithCategoryPlaceholder` over `CategoryContactLink`, `CategoryEmail`, `CategoryNumericID`, `CategoryOTPOrSecret`, `CategoryPhone`, `CategoryTaxID`, taking precedence over `WithPlaceholder` and defaults).
- **Recursive Map Scrubbing (`ScrubMap`)**: Pure-stdlib deep-copy redactor that replaces values under default and caller-supplied sensitive keys with `"[REDACTED]"` and runs `ScrubOTPsAndSecrets` on all nested string values without mutating the input map.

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
	fmt.Println(piimask.HMACClientIP("192.0.2.10", auditKey)) // auditKey: 32+ secret random bytes
	scrubbed, count := piimask.ScrubOTPsAndSecrets("Your OTP for Rs. 500 is 482910")
	fmt.Println(scrubbed, count) // Your OTP for Rs. 500 is [REDACTED_OTP] 1
}
```
