# `markdownutil` Package

The `markdownutil` package provides zero-dependency, single-pass `O(n)` Markdown inline link sanitization and extraction resistant to XSS URI schemes and adversarial unbalanced bracket or parenthesis payloads.

## Features

- **Linear-Time `O(n)` Link Neutralization (`SanitizeLinks`)**: Neutralizes unsafe `[label](url)` links into their visible label text without regex backtracking, even on nested brackets, double-wrapped XSS payloads, whitespace obfuscation, or 100k+ unbalanced delimiter payloads.
- **Safe Link Extraction (`ExtractLinks`, `Link`)**: Extracts validated inline links (`Text` and `URL`) in a single linear pass, supporting balanced parentheses in URLs, `<...>` angle-bracket destinations, and optional link titles.
- **Strict Default Allowlist (`DefaultLinkValidator`, `LinkValidator`)**: Permits only well-formed `http://`, `https://`, and `mailto:` destinations without ASCII control characters or embedded whitespace, rejecting `javascript:`, `data:`, and `vbscript:` schemes.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/markdownutil"
)

func main() {
	md := `Read [Docs](https://example.com) or [Click](javascript:alert(1))`
	fmt.Println(markdownutil.SanitizeLinks(md))
	// Read [Docs](https://example.com) or Click
}
```
