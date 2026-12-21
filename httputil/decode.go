// SPDX-License-Identifier: MIT

package httputil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
// It returns ErrEmptyBody when r is nil, r.Body is nil or http.NoBody, or the
// body (including chunked or HTTP/2 requests where r.ContentLength == -1)
// contains zero bytes or only JSON whitespace. Other failures wrap
// ErrBodyTooLarge, ErrNullBody, ErrUnknownField, ErrTrailingData, or
// ErrInvalidJSON.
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
// When r is nil, r.Body is nil or http.NoBody, or the body (including chunked
// or HTTP/2 requests where r.ContentLength == -1) is empty or contains only
// JSON whitespace, DecodeOptionalJSON leaves dst untouched and returns
// (false, nil). When a JSON value is decoded successfully, it returns
// (true, nil). On error it returns (false, err).
func DecodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any, opts ...DecodeJSONOptions) (bool, error) {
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
	if cfg.RejectNull && bytes.Equal(trimmed, []byte("null")) {
		return false, ErrNullBody
	}

	if err := decodeSingleJSON(trimmed, dst, cfg.DisallowUnknownFields); err != nil {
		return false, err
	}
	return true, nil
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

func decodeSingleJSON(data []byte, dst any, disallowUnknown bool) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		if strings.HasPrefix(err.Error(), unknownFieldErrPrefix) {
			return fmt.Errorf("%w: %w", ErrUnknownField, err)
		}
		return fmt.Errorf("%w: %w", ErrInvalidJSON, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrTrailingData, err)
		}
		return ErrTrailingData
	}
	return nil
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
