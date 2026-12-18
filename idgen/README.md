# `idgen` Package

The `idgen` package provides a zero-dependency cryptographically random prefixed public identifier generator with configurable entropy size, encoding alphabet strategies (`AlphabetBase62`, `AlphabetBase32`, `AlphabetBase64URL`, `AlphabetHex`), custom separator, validation, and unambiguous prefix splitting.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages (`crypto/rand`).
- **Configurable Encoding Strategies (`Alphabet`, `AlphabetBase62`, `AlphabetBase32`, `AlphabetBase64URL`, `AlphabetHex`, `WithAlphabet`)**: Fixed-width zero-padded Base62 by default (22 characters for 128-bit entropy), plus RFC 4648 lowercase Base32, Base64URL, and Hex.
- **Reusable Generator & One-Shot Helpers (`Generator`, `NewGenerator`, `New`, `MustNew`, `Validate`, `Split`, `WithEntropyBytes`, `WithSeparator`, `WithReader`)**: Validates prefixes (`ErrInvalidPrefix`), entropy bounds (`8..64` bytes, `ErrInvalidEntropy`), and single-character separators (`ErrInvalidSeparator`) while unambiguously splitting even Base64URL tokens containing `_`.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/idgen"
)

func main() {
	id := idgen.MustNew("usr")
	prefix, token, ok := idgen.Split(id)
	fmt.Println(prefix, len(token), ok, idgen.Validate(id, "usr"))
}
```
