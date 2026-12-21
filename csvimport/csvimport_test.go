// SPDX-License-Identifier: MIT

package csvimport_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/csvimport"
)

type errReader struct {
	err error
}

func (e errReader) Read([]byte) (int, error) {
	return 0, e.err
}

func TestNormalizeHeader(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   \t  ", ""},
		{"\xEF\xBB\xBF", ""},
		{"\xEF\xBB\xBF\xEF\xBB\xBF  Name  ", "name"},
		{"---", ""},
		{" - _ - ", ""},
		{" - First Name - ", "first_name"},
		{"\xEF\xBB\xBF First-Name ", "first_name"},
		{" \xEF\xBB\xBF  Email---Address__Primary  ", "email_address_primary"},
		{"USER_ID", "user_id"},
		{"Phone\tNumber", "phone_number"},
		{"Café - Name", "café_name"},
	}
	for _, tc := range cases {
		if got := csvimport.NormalizeHeader(tc.in); got != tc.want {
			t.Fatalf("NormalizeHeader(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDefaultOptions(t *testing.T) {
	t.Parallel()

	opts := csvimport.DefaultOptions()
	if opts.MaxBytes != csvimport.DefaultMaxBytes ||
		opts.MaxRows != csvimport.DefaultMaxRows ||
		opts.MaxColumns != csvimport.DefaultMaxColumns ||
		!opts.SkipBlankRows ||
		opts.Comma != ',' {
		t.Fatalf("DefaultOptions() = %+v, unexpected defaults", opts)
	}
}

func TestParse_BasicBOMAliasesRaggedAndBlankRows(t *testing.T) {
	t.Parallel()

	payload := "\xEF\xBB\xBF Full-Name , E-Mail , Notes , Extra\n" +
		"Alice,\"alice@example.com\",\"line1\nline2\",ignored\n" +
		" , , \n" +
		"Bob,bob@example.com\n" // ragged short row (missing Notes)

	specs := []csvimport.ColumnSpec{
		{Key: "name", Aliases: []string{"Full Name", "full_name"}, Required: true},
		{Key: "email", Aliases: []string{"e_mail"}, Required: true},
		{Key: "notes", Required: false},
		{Key: "optional_missing", Required: false},
	}

	res, err := csvimport.Parse(strings.NewReader(payload), specs, csvimport.DefaultOptions())
	if err != nil {
		t.Fatalf("Parse unexpected error: %v", err)
	}

	wantHeaders := []string{"full_name", "e_mail", "notes", "extra"}
	if len(res.Headers) != len(wantHeaders) {
		t.Fatalf("Headers = %v, want %v", res.Headers, wantHeaders)
	}
	for i, w := range wantHeaders {
		if res.Headers[i] != w {
			t.Fatalf("Headers[%d] = %q, want %q", i, res.Headers[i], w)
		}
	}

	if res.SkippedBlankRows != 1 {
		t.Fatalf("SkippedBlankRows = %d, want 1", res.SkippedBlankRows)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("len(Rows) = %d, want 2", len(res.Rows))
	}

	if res.Rows[0].Line != 2 || res.Rows[0].Values["name"] != "Alice" || res.Rows[0].Values["email"] != "alice@example.com" || res.Rows[0].Values["notes"] != "line1\nline2" {
		t.Fatalf("Row[0] = %+v, unexpected", res.Rows[0])
	}
	if res.Rows[1].Line != 5 || res.Rows[1].Values["name"] != "Bob" || res.Rows[1].Values["notes"] != "" {
		t.Fatalf("Row[1] = %+v, unexpected", res.Rows[1])
	}
	if _, inflated := res.Rows[1].Values["notes"]; inflated {
		t.Fatalf("ragged short row should not inflate Values map with missing trailing keys: %+v", res.Rows[1].Values)
	}
	if _, exists := res.MappedColumns["optional_missing"]; exists {
		t.Fatalf("optional_missing should not be mapped: %+v", res.MappedColumns)
	}
}

func TestParse_BOMQuotedCRLFAndLeadingWhitespaceLines(t *testing.T) {
	t.Parallel()

	payload := "\xEF\xBB\xBF\"Full-Name\",\"E-Mail\"\r\nAlice,alice@example.com\r\n"
	res, err := csvimport.Parse(strings.NewReader(payload), nil, csvimport.DefaultOptions())
	if err != nil {
		t.Fatalf("Parse(BOM quoted CRLF) unexpected error: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0].Line != 2 || res.Rows[0].Values["full_name"] != "Alice" {
		t.Fatalf("unexpected BOM quoted CRLF result: %+v", res)
	}

	withLeadingSpace := "   \n,,,\nname,email\nAlice,alice@example.com\n"
	res2, err := csvimport.Parse(strings.NewReader(withLeadingSpace), nil, csvimport.DefaultOptions())
	if err != nil {
		t.Fatalf("Parse(leading blank line) unexpected error: %v", err)
	}
	if len(res2.Rows) != 1 || res2.Rows[0].Line != 4 || res2.Rows[0].Values["name"] != "Alice" {
		t.Fatalf("unexpected leading blank line result: %+v", res2)
	}
}

func TestParse_KeepBlankRowsAndNoSpecsAndCustomDelimiter(t *testing.T) {
	t.Parallel()

	// Duplicate header keeps first column; empty header ignored; semicolon delimiter.
	payload := "ID;Name;;ID\n1;Alpha;;99\n;;;\n2;Beta;;88\n"
	opts := csvimport.Options{
		SkipBlankRows: false,
		Comma:         ';',
	}

	res, err := csvimport.Parse(strings.NewReader(payload), nil, opts)
	if err != nil {
		t.Fatalf("Parse unexpected error: %v", err)
	}
	if res.MappedColumns["id"] != 0 || res.MappedColumns["name"] != 1 || len(res.MappedColumns) != 2 {
		t.Fatalf("MappedColumns = %+v, want {id:0, name:1}", res.MappedColumns)
	}
	if res.SkippedBlankRows != 0 || len(res.Rows) != 3 {
		t.Fatalf("Rows=%d Skipped=%d, want 3 and 0", len(res.Rows), res.SkippedBlankRows)
	}
	if res.Rows[1].Line != 3 || res.Rows[1].Values["id"] != "" {
		t.Fatalf("Row[1] = %+v, want blank row at line 3", res.Rows[1])
	}
	if res.Rows[0].Values["id"] != "1" || res.Rows[2].Values["name"] != "Beta" {
		t.Fatalf("unexpected row values: %+v", res.Rows)
	}
}

func TestParse_HeaderOnlyAndZeroOptions(t *testing.T) {
	t.Parallel()

	specs := []csvimport.ColumnSpec{{Key: "email", Required: true}}
	res, err := csvimport.Parse(strings.NewReader("Email\n"), specs, csvimport.Options{})
	if err != nil {
		t.Fatalf("Parse(header only) unexpected error: %v", err)
	}
	if len(res.Rows) != 0 || res.MappedColumns["email"] != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestParse_Errors(t *testing.T) {
	t.Parallel()

	// Nil reader & empty inputs.
	if _, err := csvimport.Parse(nil, nil, csvimport.DefaultOptions()); !errors.Is(err, csvimport.ErrEmptyInput) {
		t.Fatalf("Parse(nil) err = %v, want ErrEmptyInput", err)
	}
	for _, raw := range []string{"", "   \n\t ", "\xEF\xBB\xBF   "} {
		if _, err := csvimport.Parse(strings.NewReader(raw), nil, csvimport.DefaultOptions()); !errors.Is(err, csvimport.ErrEmptyInput) {
			t.Fatalf("Parse(%q) err = %v, want ErrEmptyInput", raw, err)
		}
	}

	// Underlying reader error.
	boom := errors.New("disk read failed")
	if _, err := csvimport.Parse(errReader{err: boom}, nil, csvimport.DefaultOptions()); !errors.Is(err, boom) {
		t.Fatalf("Parse(errReader) err = %v, want %v", err, boom)
	}

	// Size limit exceeded (exact boundary passes, +1 byte fails, math.MaxInt64 safe).
	exact := "a,b\n1,2\n"
	if _, err := csvimport.Parse(strings.NewReader(exact), nil, csvimport.Options{MaxBytes: math.MaxInt64}); err != nil {
		t.Fatalf("Parse(math.MaxInt64) unexpected error: %v", err)
	}
	if _, err := csvimport.Parse(strings.NewReader(exact), nil, csvimport.Options{MaxBytes: int64(len(exact))}); err != nil {
		t.Fatalf("Parse(exact MaxBytes) unexpected error: %v", err)
	}
	if _, err := csvimport.Parse(strings.NewReader(exact), nil, csvimport.Options{MaxBytes: int64(len(exact) - 1)}); !errors.Is(err, csvimport.ErrSizeLimitExceeded) {
		t.Fatalf("Parse(over MaxBytes) err = %v, want ErrSizeLimitExceeded", err)
	}

	// Missing required column.
	specs := []csvimport.ColumnSpec{
		{Key: "id", Required: true},
		{Key: "email", Aliases: []string{"mail"}, Required: true},
	}
	if _, err := csvimport.Parse(strings.NewReader("id,name\n1,Alice\n"), specs, csvimport.DefaultOptions()); !errors.Is(err, csvimport.ErrMissingRequiredColumn) {
		t.Fatalf("Parse(missing required) err = %v, want ErrMissingRequiredColumn", err)
	}

	// Row limit exceeded.
	if _, err := csvimport.Parse(strings.NewReader("id\n1\n2\n3\n"), nil, csvimport.Options{MaxRows: 2}); !errors.Is(err, csvimport.ErrRowLimitExceeded) {
		t.Fatalf("Parse(over MaxRows) err = %v, want ErrRowLimitExceeded", err)
	}

	// Column limit exceeded on header and on ragged wide data row (memory amplification DoS defense).
	if _, err := csvimport.Parse(strings.NewReader("a,b,c\n1,2,3\n"), nil, csvimport.Options{MaxColumns: 2}); !errors.Is(err, csvimport.ErrColumnLimitExceeded) {
		t.Fatalf("Parse(over MaxColumns header) err = %v, want ErrColumnLimitExceeded", err)
	}
	if _, err := csvimport.Parse(strings.NewReader("a,b\n1,2,3\n"), nil, csvimport.Options{MaxColumns: 2}); !errors.Is(err, csvimport.ErrColumnLimitExceeded) {
		t.Fatalf("Parse(over MaxColumns row) err = %v, want ErrColumnLimitExceeded", err)
	}

	// Invalid CSV delimiter rejected.
	if _, err := csvimport.Parse(strings.NewReader("a,b\n1,2\n"), nil, csvimport.Options{Comma: '"'}); err == nil {
		t.Fatal("Parse(invalid comma delimiter) expected error, got nil")
	}

	// Malformed CSV header.
	if _, err := csvimport.Parse(strings.NewReader("\"unclosed_header\n"), nil, csvimport.DefaultOptions()); err == nil {
		t.Fatal("Parse(malformed header) expected error, got nil")
	}

	// Malformed CSV data row.
	if _, err := csvimport.Parse(strings.NewReader("id,name\n1,\"unclosed\n"), nil, csvimport.DefaultOptions()); err == nil {
		t.Fatal("Parse(malformed data row) expected error, got nil")
	}
}

func TestParseWithOptions_LazyQuotesAndTruncateOnRowLimit(t *testing.T) {
	t.Parallel()

	// Bare quote inside unquoted field fails without LazyQuotes and succeeds with WithLazyQuotes(true).
	lazyCSV := "id,title\n1,Abeta 12\" Widget\n2,Beta\n3,Gamma\n"
	if _, err := csvimport.ParseWithOptions(strings.NewReader(lazyCSV), nil); err == nil {
		t.Fatal("expected error for bare quote without LazyQuotes")
	}

	res, err := csvimport.ParseWithOptions(
		strings.NewReader(lazyCSV),
		nil,
		nil,
		csvimport.WithMaxBytes(1<<20),
		csvimport.WithMaxBytes(0),
		csvimport.WithMaxColumns(10),
		csvimport.WithMaxColumns(0),
		csvimport.WithMaxRows(2),
		csvimport.WithMaxRows(0),
		csvimport.WithSkipBlankRows(true),
		csvimport.WithComma(','),
		csvimport.WithComma(0),
		csvimport.WithLazyQuotes(true),
		csvimport.WithTruncateOnRowLimit(true),
	)
	if err != nil {
		t.Fatalf("ParseWithOptions unexpected error: %v", err)
	}
	if !res.Truncated {
		t.Fatal("expected Result.Truncated == true")
	}
	if len(res.Rows) != 2 {
		t.Fatalf("len(Rows) = %d, want 2", len(res.Rows))
	}
	if res.Rows[0].Values["title"] != `Abeta 12" Widget` || res.Rows[1].Values["title"] != "Beta" {
		t.Fatalf("unexpected rows: %+v", res.Rows)
	}

	// Exact row count followed by blank line must NOT set Truncated.
	exactCSV := "id\n1\n2\n   \n"
	resExact, err := csvimport.ParseWithOptions(
		strings.NewReader(exactCSV),
		nil,
		csvimport.WithMaxRows(2),
		csvimport.WithTruncateOnRowLimit(true),
	)
	if err != nil {
		t.Fatalf("ParseWithOptions(exact) unexpected error: %v", err)
	}
	if resExact.Truncated || len(resExact.Rows) != 2 || resExact.SkippedBlankRows != 1 {
		t.Fatalf("unexpected exact result: %+v", resExact)
	}
}

func ExampleParse() {
	raw := "\xEF\xBB\xBFFirst-Name,E-Mail\nAlice,alice@example.com\n"
	specs := []csvimport.ColumnSpec{
		{Key: "name", Aliases: []string{"first_name"}, Required: true},
		{Key: "email", Aliases: []string{"e_mail"}, Required: true},
	}
	res, _ := csvimport.Parse(strings.NewReader(raw), specs, csvimport.DefaultOptions())
	fmt.Printf("line=%d name=%s email=%s\n", res.Rows[0].Line, res.Rows[0].Values["name"], res.Rows[0].Values["email"])
	// Output:
	// line=2 name=Alice email=alice@example.com
}
