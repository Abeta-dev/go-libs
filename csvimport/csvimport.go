// SPDX-License-Identifier: MIT

// Package csvimport provides zero-dependency, memory-bounded CSV ingestion with
// UTF-8 BOM handling, header normalization, column alias resolution, ragged-row
// safety, blank-row skipping, and 1-based source line tracking.
package csvimport

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

const (
	// DefaultMaxBytes is the default upper bound on CSV payload size (10 MiB).
	DefaultMaxBytes int64 = 10 << 20
	// DefaultMaxRows is the default upper bound on parsed data rows.
	DefaultMaxRows = 50_000
	// DefaultMaxColumns is the default upper bound on columns per CSV record.
	DefaultMaxColumns = 256
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

var (
	// ErrEmptyInput is returned when the CSV input is nil, empty, or whitespace-only.
	ErrEmptyInput = errors.New("csvimport: empty input")
	// ErrSizeLimitExceeded is returned when the input stream exceeds Options.MaxBytes.
	ErrSizeLimitExceeded = errors.New("csvimport: input exceeds maximum byte size")
	// ErrRowLimitExceeded is returned when the number of data rows exceeds Options.MaxRows.
	ErrRowLimitExceeded = errors.New("csvimport: row count exceeds maximum row limit")
	// ErrColumnLimitExceeded is returned when a CSV record exceeds Options.MaxColumns fields.
	ErrColumnLimitExceeded = errors.New("csvimport: column count exceeds maximum column limit")
	// ErrMissingRequiredColumn is returned when a required ColumnSpec cannot be resolved.
	ErrMissingRequiredColumn = errors.New("csvimport: missing required column")
)

// ColumnSpec defines a target canonical column key, optional alternative header
// aliases, and whether the column is mandatory.
type ColumnSpec struct {
	Key      string
	Aliases  []string
	Required bool
}

// Options configures size, row, column, delimiter, quote leniency, truncation,
// and blank-row handling for Parse.
type Options struct {
	MaxBytes           int64
	MaxRows            int
	MaxColumns         int
	SkipBlankRows      bool
	Comma              rune
	LazyQuotes         bool
	TruncateOnRowLimit bool
}

// Option mutates an Options value when using ParseWithOptions.
type Option func(*Options)

// WithMaxBytes overrides Options.MaxBytes. Non-positive values are ignored.
func WithMaxBytes(n int64) Option {
	return func(o *Options) {
		if n > 0 {
			o.MaxBytes = n
		}
	}
}

// WithMaxRows overrides Options.MaxRows. Non-positive values are ignored.
func WithMaxRows(n int) Option {
	return func(o *Options) {
		if n > 0 {
			o.MaxRows = n
		}
	}
}

// WithMaxColumns overrides Options.MaxColumns. Non-positive values are ignored.
func WithMaxColumns(n int) Option {
	return func(o *Options) {
		if n > 0 {
			o.MaxColumns = n
		}
	}
}

// WithSkipBlankRows controls whether blank CSV data rows are skipped.
func WithSkipBlankRows(skip bool) Option {
	return func(o *Options) {
		o.SkipBlankRows = skip
	}
}

// WithComma overrides the CSV field delimiter rune.
func WithComma(comma rune) Option {
	return func(o *Options) {
		if comma != 0 {
			o.Comma = comma
		}
	}
}

// WithLazyQuotes enables encoding/csv Reader.LazyQuotes so bare quotes inside
// unquoted fields (common in spreadsheet/commerce exports) are accepted.
func WithLazyQuotes(lazy bool) Option {
	return func(o *Options) {
		o.LazyQuotes = lazy
	}
}

// WithTruncateOnRowLimit stops parsing cleanly at MaxRows and returns the
// collected partial rows with Result.Truncated set to true instead of returning
// ErrRowLimitExceeded.
func WithTruncateOnRowLimit(truncate bool) Option {
	return func(o *Options) {
		o.TruncateOnRowLimit = truncate
	}
}

// DefaultOptions returns Options populated with safe defaults: DefaultMaxBytes
// (10 MiB), DefaultMaxRows (50,000), DefaultMaxColumns (256), SkipBlankRows
// true, and ',' delimiter.
func DefaultOptions() Options {
	return Options{
		MaxBytes:      DefaultMaxBytes,
		MaxRows:       DefaultMaxRows,
		MaxColumns:    DefaultMaxColumns,
		SkipBlankRows: true,
		Comma:         ',',
	}
}

// Row represents a single parsed CSV data record with its 1-based CSV line
// number and mapped column values. Missing trailing cells in ragged short rows
// are omitted from Values (reading as "") to prevent memory amplification.
type Row struct {
	Line   int
	Values map[string]string
}

// Result contains the normalized headers, resolved column index mapping, parsed
// data rows, count of skipped blank rows, and whether parsing stopped early at
// MaxRows under TruncateOnRowLimit.
type Result struct {
	Headers          []string
	MappedColumns    map[string]int
	Rows             []Row
	SkippedBlankRows int
	Truncated        bool
}

// NormalizeHeader strips any leading UTF-8 BOMs, trims surrounding whitespace,
// lowercases Unicode letters, collapses runs of whitespace, hyphens, and
// underscores into a single '_', and trims leading or trailing underscores.
// Example: "\xEF\xBB\xBF First-Name " -> "first_name".
func NormalizeHeader(h string) string {
	cleaned := stripLeadingBOMAndSpace(h)
	if cleaned == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(cleaned))
	prevSep := false
	for _, r := range cleaned {
		if unicode.IsSpace(r) || r == '-' || r == '_' {
			if !prevSep {
				b.WriteByte('_')
				prevSep = true
			}
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		prevSep = false
	}
	return strings.Trim(b.String(), "_")
}

func stripLeadingBOMAndSpace(s string) string {
	cleaned := strings.TrimSpace(s)
	for strings.HasPrefix(cleaned, "\uFEFF") {
		cleaned = strings.TrimSpace(strings.TrimPrefix(cleaned, "\uFEFF"))
	}
	return cleaned
}

// ParseWithOptions invokes Parse starting from DefaultOptions modified by opts.
func ParseWithOptions(r io.Reader, specs []ColumnSpec, opts ...Option) (*Result, error) {
	cfg := DefaultOptions()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return Parse(r, specs, cfg)
}

// Parse streams a bounded CSV payload from r, strips a leading UTF-8 BOM,
// normalizes header names, maps columns against specs (or maps all non-empty
// headers when specs is empty), enforces MaxBytes, MaxRows, and MaxColumns,
// safely handles ragged rows without memory amplification, optionally skips
// all-blank data rows, and records 1-based physical CSV line numbers.
func Parse(r io.Reader, specs []ColumnSpec, opts Options) (*Result, error) {
	if r == nil {
		return nil, ErrEmptyInput
	}
	eff := resolveOptions(opts)

	br := bufio.NewReader(&boundedReader{
		r:         r,
		remaining: eff.MaxBytes,
		maxBytes:  eff.MaxBytes,
	})
	if err := stripUTF8BOM(br); err != nil {
		return nil, err
	}

	reader := csv.NewReader(br)
	reader.Comma = eff.Comma
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = eff.LazyQuotes

	rawHeaders, err := readHeaderRecord(reader, eff.MaxColumns)
	if err != nil {
		return nil, err
	}

	headers := normalizeHeaders(rawHeaders)
	mapped, err := mapColumns(headers, specs)
	if err != nil {
		return nil, err
	}

	rows, skipped, truncated, err := parseDataRows(reader, mapped, eff)
	if err != nil {
		return nil, err
	}

	return &Result{
		Headers:          headers,
		MappedColumns:    mapped,
		Rows:             rows,
		SkippedBlankRows: skipped,
		Truncated:        truncated,
	}, nil
}

func resolveOptions(opts Options) Options {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	if opts.MaxRows <= 0 {
		opts.MaxRows = DefaultMaxRows
	}
	if opts.MaxColumns <= 0 {
		opts.MaxColumns = DefaultMaxColumns
	}
	if opts.Comma == 0 {
		opts.Comma = ','
	}
	return opts
}

type boundedReader struct {
	r         io.Reader
	remaining int64
	maxBytes  int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		var probe [1]byte
		n, err := b.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("%w: limit is %d bytes", ErrSizeLimitExceeded, b.maxBytes)
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.r.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func stripUTF8BOM(br *bufio.Reader) error {
	peek, err := br.Peek(len(utf8BOM))
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if bytes.Equal(peek, utf8BOM) {
		_, _ = br.Discard(len(utf8BOM))
	}
	return nil
}

func readHeaderRecord(reader *csv.Reader, maxColumns int) ([]string, error) {
	for {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil, ErrEmptyInput
		}
		if err != nil {
			return nil, err
		}
		if len(rec) > maxColumns {
			return nil, fmt.Errorf("%w: limit is %d columns", ErrColumnLimitExceeded, maxColumns)
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		return rec, nil
	}
}

func normalizeHeaders(raw []string) []string {
	headers := make([]string, len(raw))
	for i, h := range raw {
		headers[i] = NormalizeHeader(h)
	}
	return headers
}

func mapColumns(headers []string, specs []ColumnSpec) (map[string]int, error) {
	headerIdx := make(map[string]int, len(headers))
	for i, h := range headers {
		if h != "" {
			if _, exists := headerIdx[h]; !exists {
				headerIdx[h] = i
			}
		}
	}

	if len(specs) == 0 {
		return headerIdx, nil
	}

	mapped := make(map[string]int, len(specs))
	for _, spec := range specs {
		if idx, ok := resolveSpecIndex(headerIdx, spec); ok {
			mapped[spec.Key] = idx
			continue
		}
		if spec.Required {
			return nil, fmt.Errorf("%w: %s", ErrMissingRequiredColumn, spec.Key)
		}
	}
	return mapped, nil
}

func resolveSpecIndex(headerIdx map[string]int, spec ColumnSpec) (int, bool) {
	if idx, ok := headerIdx[NormalizeHeader(spec.Key)]; ok {
		return idx, true
	}
	for _, alias := range spec.Aliases {
		if idx, ok := headerIdx[NormalizeHeader(alias)]; ok {
			return idx, true
		}
	}
	return 0, false
}

func parseDataRows(reader *csv.Reader, mapped map[string]int, opts Options) (rows []Row, skipped int, truncated bool, err error) {
	rows = make([]Row, 0)

	for {
		record, readErr := reader.Read()
		if errors.Is(readErr, io.EOF) {
			return rows, skipped, false, nil
		}
		if readErr != nil {
			return nil, skipped, false, readErr
		}
		if len(record) > opts.MaxColumns {
			return nil, skipped, false, fmt.Errorf("%w: limit is %d columns", ErrColumnLimitExceeded, opts.MaxColumns)
		}
		if opts.SkipBlankRows && isBlankRecord(record) {
			skipped++
			continue
		}
		if len(rows) >= opts.MaxRows {
			if opts.TruncateOnRowLimit {
				return rows, skipped, true, nil
			}
			return nil, skipped, false, fmt.Errorf("%w: limit is %d rows", ErrRowLimitExceeded, opts.MaxRows)
		}

		line, _ := reader.FieldPos(0)
		rows = append(rows, Row{
			Line:   line,
			Values: extractRowValues(record, mapped),
		})
	}
}

func isBlankRecord(record []string) bool {
	for _, cell := range record {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func extractRowValues(record []string, mapped map[string]int) map[string]string {
	values := make(map[string]string, min(len(mapped), len(record)))
	for key, idx := range mapped {
		if idx < len(record) {
			values[key] = record[idx]
		}
	}
	return values
}
