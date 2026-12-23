# `phoneutil` Package

The `phoneutil` package provides zero-dependency, pure standard-library ITU-T E.164 international phone number normalization, strict validation, canonical prefix stripping, longest-prefix country calling code splitting, and privacy-safe (DPDP/GDPR) masking for logs and UIs.

## Features

- **Strict E.164 Validation (`IsValidE164`, `MinDigits`, `MaxDigits`)**: Zero-allocation, O(1) bounded check enforcing a leading `+` followed by `7` (`MinDigits`) to `15` (`MaxDigits`) ASCII digits with a non-zero leading digit (`1`-`9`).
- **International Normalization (`NormalizeE164`, `MinCountryCodeDigits`, `MaxCountryCodeDigits`, `ErrEmptyPhone`, `ErrInvalidPhone`, `ErrInvalidCountryCode`)**: Trims whitespace, strips formatting punctuation (` `, `-`, `(`, `)`, `.`) while rejecting leading or trailing `-`/`.` separators and enforcing balanced non-empty non-nested parentheses, requires a non-zero digit immediately after `+`, converts literal `00` international dialing prefixes to `+` (rejecting punctuation-separated leading zeros), strips leading trunk `0` when applying `defaultCountryCode`, avoids double-prefixing already-prefixed 11..15 digit international inputs, and rejects letters, control characters, and non-ASCII bytes fail-closed.
- **Gateway Canonical Digits (`StripPlus`)**: Validates strict E.164 input and returns the zero-allocation digits-only canonical form expected by SMS and messaging gateways.
- **Privacy-Safe Masking (`Mask`, `MaskPreserveLast`, `DefaultVisibleSuffix`)**: Masks phone numbers safely for DPDP/GDPR logs and UIs (`+919876543210` -> `+91******3210`, `+141555501990` -> `+1*******1990`), preserving up to `DefaultVisibleSuffix` (`4`) trailing digits by default, capping preserved prefix digits to `1` for ITU-T E.164 1-digit calling-code zones `+1` and `+7` (never leaking subscriber/area-code digits or preserving `+0...`), clamping visible digits so at least half of all digits are always masked, and failing closed to `"****"` on oversized (`> 128` bytes or `> 32` digits), short (`< 4` digits in `MaskPreserveLast`, `< 7` digits in `Mask`), or malformed inputs.
- **Longest-Prefix Calling Code Splitting (`SplitCountryCode`)**: Zero-allocation longest-prefix match against caller-supplied 1..3 digit ITU-T E.164 calling codes (`"1"`, `"44"`, `"91"`, `"971"`) without bundling heavyweight static numbering-plan tables.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/phoneutil"
)

func main() {
	e164, err := phoneutil.NormalizeE164("098765-43210", "+91")
	if err != nil {
		panic(err)
	}
	digits, _ := phoneutil.StripPlus(e164)
	cc, national, _ := phoneutil.SplitCountryCode(e164, "1", "44", "91", "971")

	fmt.Printf("e164=%s digits=%s cc=%s national=%s masked=%s\n",
		e164, digits, cc, national, phoneutil.Mask(e164))
}
```
