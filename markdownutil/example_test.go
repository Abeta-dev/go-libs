// SPDX-License-Identifier: MIT

package markdownutil_test

import (
	"fmt"

	"github.com/abeta-dev/go-libs/markdownutil"
)

func ExampleSanitizeLinks() {
	input := `See [Docs](https://example.com/docs) and [Unsafe](javascript:alert(1)).`
	fmt.Println(markdownutil.SanitizeLinks(input))
	for _, l := range markdownutil.ExtractLinks(input) {
		fmt.Printf("%s -> %s\n", l.Text, l.URL)
	}
	// Output:
	// See [Docs](https://example.com/docs) and Unsafe.
	// Docs -> https://example.com/docs
}
