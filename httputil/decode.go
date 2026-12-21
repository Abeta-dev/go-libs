// SPDX-License-Identifier: MIT

package httputil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
)

// DefaultMaxJSONBodyBytes is the default maximum JSON request body size (1 MiB)
// enforced by DecodeJSON and DecodeOptionalJSON when DecodeJSONOptions.MaxBytes <= 0.
const DefaultMaxJSONBodyBytes int64 = 1 << 20

// Sentinel errors returned by DecodeJSON and DecodeOptionalJSON.
var (
	// ErrEmptyBody is returned by DecodeJSON when the request or its body is nil,
	// http.NoBody, empty, or contains only JSON whitespace.
	ErrEmptyBody = errors.New("httputil: empty request body")
	// ErrBodyTooLarge is returned when the request body exceeds MaxBytes
	// (or an outer http.MaxBytesReader limit).
	ErrBodyTooLarge = errors.New("httputil: request body too large")
	// ErrUnknownField is returned when DisallowUnknownFields is enabled and the
	// JSON payload contains an unrecognized field.
	ErrUnknownField = errors.New("httputil: unknown JSON field")
	// ErrNullBody is returned when RejectNull is enabled and the top-level JSON
	// payload is the literal null.
	ErrNullBody = errors.New("httputil: null JSON body")
	// ErrTrailingData is returned when unexpected non-whitespace data follows
	// the first top-level JSON value.
	ErrTrailingData = errors.New("httputil: trailing data after JSON value")
	// ErrInvalidJSON is returned when the request body is malformed JSON or
	// cannot be unmarshaled into dst.
	ErrInvalidJSON = errors.New("httputil: invalid JSON body")
)

const unknownFieldErrPrefix = "json: unknown field "

// DecodeJSONOptions configures request body decoding in DecodeJSON and
// DecodeOptionalJSON.
type DecodeJSONOptions struct {
	// MaxBytes caps the maximum number of request body bytes read via
	// http.MaxBytesReader. Defaults to DefaultMaxJSONBodyBytes (1 MiB) when <= 0.
	MaxBytes int64
	// DisallowUnknownFields rejects JSON objects containing fields not mapped to
	// exported fields in dst, returning an error wrapping ErrUnknownField.
	DisallowUnknownFields bool
	// RejectNull rejects a top-level JSON null payload with ErrNullBody.
	RejectNull bool
}

// DecodeJSON reads and decodes a single required JSON value from r.Body into dst
// using bounded http.MaxBytesReader enforcement. w may be nil when no
// http.ResponseWriter is available. If multiple DecodeJSONOptions values are
// passed, only the first is used.
//
// dst must be a non-nil pointer; otherwise DecodeJSON fails upfront before
// inspecting r or reading r.Body with an error wrapping ErrInvalidJSON and
// *json.InvalidUnmarshalError.
//
// It returns ErrEmptyBody when r is nil, r.Body is nil or http.NoBody, or the
// body (including chunked or HTTP/2 requests where r.ContentLength == -1)
// contains zero bytes or only JSON whitespace. Other decode failures wrap one
// of ErrBodyTooLarge, ErrNullBody, ErrUnknownField, ErrTrailingData, or
// ErrInvalidJSON. These six sentinels are mutually exclusive — ErrEmptyBody,
// ErrBodyTooLarge, ErrNullBody, ErrUnknownField, and ErrTrailingData do not
// wrap ErrInvalidJSON (errors.Is(err, ErrInvalidJSON) is false for them).
// Underlying r.Body.Read transport or context errors (such as client
// disconnects or deadlines) are returned unwrapped without matching any
// sentinel.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any, opts ...DecodeJSONOptions) error {
	present, err := DecodeOptionalJSON(w, r, dst, opts...)
	if err != nil {
		return err
	}
	if !present {
		return ErrEmptyBody
	}
	return nil
}

// DecodeOptionalJSON reads and decodes an optional single JSON value from r.Body
// into dst using bounded http.MaxBytesReader enforcement. w may be nil when no
// http.ResponseWriter is available. If multiple DecodeJSONOptions values are
// passed, only the first is used.
//
// dst must be a non-nil pointer; otherwise DecodeOptionalJSON fails upfront
// before inspecting r or reading r.Body with an error wrapping ErrInvalidJSON
// and *json.InvalidUnmarshalError.
//
// When r is nil, r.Body is nil or http.NoBody, or the body (including chunked
// or HTTP/2 requests where r.ContentLength == -1) is empty or contains only
// JSON whitespace, DecodeOptionalJSON leaves dst untouched and returns
// (false, nil). When a JSON value is decoded successfully, it returns
// (true, nil). On error it returns (false, err). Decode sentinels
// (ErrBodyTooLarge, ErrNullBody, ErrUnknownField, ErrTrailingData,
// ErrInvalidJSON) are mutually exclusive — none of the other sentinels wrap
// ErrInvalidJSON — and underlying r.Body.Read transport or context errors are
// returned unwrapped.
func DecodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any, opts ...DecodeJSONOptions) (bool, error) {
	if err := validateDecodeTarget(dst); err != nil {
		return false, err
	}
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return false, nil
	}

	cfg := normalizeDecodeJSONOptions(opts...)
	raw, err := readBoundedBody(w, r.Body, cfg.MaxBytes)
	if err != nil {
		return false, err
	}

	trimmed := trimJSONSpace(raw)
	if len(trimmed) == 0 {
		return false, nil
	}
	if json.Valid(trimmed) {
		if cfg.RejectNull && bytes.Equal(trimmed, []byte("null")) {
			return false, ErrNullBody
		}
		if err := decodeValidJSON(trimmed, dst, cfg.DisallowUnknownFields); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, classifyInvalidJSON(trimmed, cfg.RejectNull)
}

func validateDecodeTarget(dst any) error {
	rv := reflect.ValueOf(dst)
	if !rv.IsValid() || rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("%w: %w", ErrInvalidJSON, &json.InvalidUnmarshalError{Type: reflect.TypeOf(dst)})
	}
	return nil
}

func normalizeDecodeJSONOptions(opts ...DecodeJSONOptions) DecodeJSONOptions {
	var cfg DecodeJSONOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxJSONBodyBytes
	}
	return cfg
}

func readBoundedBody(w http.ResponseWriter, body io.ReadCloser, maxBytes int64) ([]byte, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, body, maxBytes))
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return nil, fmt.Errorf("%w: %w", ErrBodyTooLarge, err)
		}
		return nil, err
	}
	return raw, nil
}

func decodeValidJSON(data []byte, dst any, disallowUnknown bool) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		if disallowUnknown && strings.HasPrefix(err.Error(), unknownFieldErrPrefix) {
			return fmt.Errorf("%w: %w", ErrUnknownField, err)
		}
		return fmt.Errorf("%w: %w", ErrInvalidJSON, err)
	}
	return nil
}

func classifyInvalidJSON(data []byte, rejectNull bool) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var first json.RawMessage
	if err := dec.Decode(&first); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidJSON, err)
	}
	if isMalformedSingleJSONLiteral(data, dec.InputOffset()) {
		var discard any
		err := json.Unmarshal(data, &discard)
		return fmt.Errorf("%w: %w", ErrInvalidJSON, err)
	}
	if rejectNull && bytes.Equal(first, []byte("null")) {
		return ErrNullBody
	}
	if _, err := dec.Token(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %w", ErrTrailingData, err)
	}
	return ErrTrailingData
}

func isMalformedSingleJSONLiteral(data []byte, off int64) bool {
	return off > 0 && off < int64(len(data)) &&
		data[off-1] != '}' && data[off-1] != ']' && data[off-1] != '"' &&
		!isJSONDelimiterOrSpace(data[off])
}

func isJSONDelimiterOrSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '{', '[', '"', ',', ':', '}', ']':
		return true
	default:
		return false
	}
}

func trimJSONSpace(b []byte) []byte {
	start := 0
	for start < len(b) && isJSONSpace(b[start]) {
		start++
	}
	end := len(b)
	for end > start && isJSONSpace(b[end-1]) {
		end--
	}
	return b[start:end]
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}
