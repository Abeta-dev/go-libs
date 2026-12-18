// SPDX-License-Identifier: MIT

package csvimport_test

import (
	"bytes"
	"testing"

	"github.com/abeta-dev/go-libs/csvimport"
)

func FuzzParse(f *testing.F) {
	f.Add([]byte("email,name\nalice@example.com,Alice\n"))
	f.Add([]byte("\xEF\xBB\xBFEmail Address,Full Name\n\n, \nbob@example.com,\"Bob \"\"B\"\"\"\n"))
	f.Add([]byte("a,b,c\n1,\"unclosed\n2,3,4\n"))
	f.Add([]byte("h1;h2\n1;2\n3;4\n"))
	f.Add([]byte(""))

	specs := []csvimport.ColumnSpec{
		{Key: "email", Aliases: []string{"email address"}, Required: false},
		{Key: "name", Aliases: []string{"full name"}, Required: false},
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			data = data[:64<<10]
		}
		res, err := csvimport.ParseWithOptions(
			bytes.NewReader(data),
			specs,
			csvimport.WithMaxBytes(64<<10),
			csvimport.WithMaxRows(100),
			csvimport.WithMaxColumns(32),
			csvimport.WithLazyQuotes(true),
			csvimport.WithTruncateOnRowLimit(true),
		)
		if err == nil && len(res.Rows) > 100 {
			t.Fatalf("row count %d exceeded MaxRows=100", len(res.Rows))
		}
		if len(data) > 0 {
			_ = csvimport.NormalizeHeader(string(data[:min(len(data), 128)]))
		}
	})
}
