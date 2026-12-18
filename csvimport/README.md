# `csvimport` Package

The `csvimport` package provides zero-dependency, memory-bounded CSV ingestion with UTF-8 BOM stripping, header normalization, column alias resolution, ragged-row safety, blank-row skipping, and 1-based source line tracking.

## Features

- **Header Normalization (`NormalizeHeader`)**: Strips leading UTF-8 BOMs (`\xEF\xBB\xBF`), trims whitespace, lowercases Unicode characters, collapses runs of whitespace, hyphens, and underscores into a single `_`, and trims leading/trailing underscores.
- **Streaming Bounded Ingestion (`Parse`, `ParseWithOptions`, `Options`, `Option`, `DefaultOptions`, `DefaultMaxBytes`, `DefaultMaxRows`, `DefaultMaxColumns`, `WithLazyQuotes`, `WithTruncateOnRowLimit`)**: Streams directly from `r` without full-payload buffering, enforcing byte limits (`ErrSizeLimitExceeded`), row count caps (`ErrRowLimitExceeded`, or clean partial-row truncation with `Result.Truncated = true` via `WithTruncateOnRowLimit(true)`), optional bare-quote leniency (`WithLazyQuotes(true)`), and per-record column caps (`ErrColumnLimitExceeded`) while preventing ragged-row map amplification.
- **Declarative Schema & Alias Mapping (`ColumnSpec`, `Result`, `Row`)**: Resolves canonical column keys via `Key` or `Aliases`, fails fast with `ErrMissingRequiredColumn` on missing required headers, handles ragged rows safely without inflating missing trailing cells, skips all-blank rows when `SkipBlankRows` is true, and annotates every `Row` with its 1-based physical CSV `Line`.

## Usage

```go
package main

import (
	"fmt"
	"strings"

	"github.com/abeta-dev/go-libs/csvimport"
)

func main() {
	raw := "\xEF\xBB\xBF Full-Name , E-Mail\nAlice,alice@example.com\n"
	specs := []csvimport.ColumnSpec{
		{Key: "name", Aliases: []string{"full_name"}, Required: true},
		{Key: "email", Aliases: []string{"e_mail"}, Required: true},
	}
	res, err := csvimport.Parse(strings.NewReader(raw), specs, csvimport.DefaultOptions())
	if err != nil {
		panic(err)
	}
	fmt.Printf("line %d: %s <%s>\n", res.Rows[0].Line, res.Rows[0].Values["name"], res.Rows[0].Values["email"])
}
```
