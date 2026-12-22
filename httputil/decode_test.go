// SPDX-License-Identifier: MIT

package httputil_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/abeta-dev/go-libs/httputil"
)

type decodePayload struct {
	Name  string  `json:"name"`
	Count int     `json:"count"`
	Note  *string `json:"note"`
}

type failingReadCloser struct {
	err   error
	reads int
}

func (f *failingReadCloser) Read([]byte) (int, error) {
	f.reads++
	return 0, f.err
}

func (f *failingReadCloser) Close() error {
	return nil
}

type customUnknownFieldErrorUnmarshaler struct{}

func (*customUnknownFieldErrorUnmarshaler) UnmarshalJSON([]byte) error {
	return errors.New(`json: unknown field "spoofed"`)
}

func TestDecodeJSON_EmptyAndNilInputs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  func() *http.Request
	}{
		{
			name: "nil_request",
			req:  func() *http.Request { return nil },
		},
		{
			name: "nil_body",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/items", nil)
				r.Body = nil
				return r
			},
		},
		{
			name: "http_no_body",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/items", http.NoBody)
				r.Body = http.NoBody
				return r
			},
		},
		{
			name: "empty_body_content_length_zero",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(""))
				r.ContentLength = 0
				return r
			},
		},
		{
			name: "chunked_empty_body_content_length_minus_one",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/items", io.NopCloser(strings.NewReader("")))
				r.ContentLength = -1
				return r
			},
		},
		{
			name: "chunked_whitespace_only_body_content_length_minus_one",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/items", io.NopCloser(strings.NewReader(" \t\r\n   \n")))
				r.ContentLength = -1
				return r
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// DecodeOptionalJSON returns (false, nil) and leaves dst untouched.
			dstOpt := decodePayload{Name: "preserved", Count: 7}
			present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), tc.req(), &dstOpt)
			if err != nil || present {
				t.Fatalf("DecodeOptionalJSON() = (%v, %v), want (false, nil)", present, err)
			}
			if dstOpt.Name != "preserved" || dstOpt.Count != 7 {
				t.Fatalf("DecodeOptionalJSON mutated dst on empty body: %+v", dstOpt)
			}

			// DecodeJSON returns ErrEmptyBody.
			var dstReq decodePayload
			if err := httputil.DecodeJSON(httptest.NewRecorder(), tc.req(), &dstReq); !errors.Is(err, httputil.ErrEmptyBody) {
				t.Fatalf("DecodeJSON() = %v, want ErrEmptyBody", err)
			}
		})
	}
}

func TestDecodeJSON_ChunkedAndHTTP2WireRoundTrip(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var dst decodePayload
		present, err := httputil.DecodeOptionalJSON(w, r, &dst, httputil.DecodeJSONOptions{
			DisallowUnknownFields: true,
			RejectNull:            true,
		})
		if err != nil {
			httputil.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		httputil.OK(w, map[string]any{
			"present":        present,
			"name":           dst.Name,
			"content_length": r.ContentLength,
		})
	})

	runWireChecks := func(t *testing.T, client *http.Client, baseURL string, expectChunkedMinusOne bool) {
		t.Helper()

		wireCases := []struct {
			name        string
			body        string
			wantPresent bool
			wantName    string
		}{
			{"empty_unknown_length", "", false, ""},
			{"whitespace_unknown_length", "   \r\n\t ", false, ""},
			{"valid_json_unknown_length", `{"name":"chunked","count":3}`, true, "chunked"},
		}

		for _, tc := range wireCases {
			t.Run(tc.name, func(t *testing.T) {
				// Wrap reader in io.NopCloser(struct{ io.Reader }) so net/http cannot infer ContentLength.
				bodyReader := io.NopCloser(struct{ io.Reader }{strings.NewReader(tc.body)})
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+"/decode", bodyReader)
				if err != nil {
					t.Fatalf("NewRequest: %v", err)
				}
				req.ContentLength = -1

				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("client.Do: %v", err)
				}
				defer resp.Body.Close()

				if resp.StatusCode != http.StatusOK {
					raw, _ := io.ReadAll(resp.Body)
					t.Fatalf("status = %d, body = %s", resp.StatusCode, string(raw))
				}

				var out struct {
					Present       bool   `json:"present"`
					Name          string `json:"name"`
					ContentLength int64  `json:"content_length"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if out.Present != tc.wantPresent || out.Name != tc.wantName {
					t.Fatalf("got (present=%v, name=%q), want (%v, %q)", out.Present, out.Name, tc.wantPresent, tc.wantName)
				}
				if expectChunkedMinusOne && out.ContentLength != -1 {
					t.Fatalf("expected chunked ContentLength == -1 on server, got %d", out.ContentLength)
				}
			})
		}
	}

	t.Run("http1_chunked", func(t *testing.T) {
		srv := httptest.NewServer(handler)
		defer srv.Close()
		runWireChecks(t, srv.Client(), srv.URL, true)
	})

	t.Run("http2_tls", func(t *testing.T) {
		srv := httptest.NewUnstartedServer(handler)
		srv.EnableHTTP2 = true
		srv.StartTLS()
		defer srv.Close()
		runWireChecks(t, srv.Client(), srv.URL, false)
	})
}

func TestDecodeJSON_MaxBytesEnforcement(t *testing.T) {
	t.Parallel()

	t.Run("exact_limit_passes_and_over_limit_fails", func(t *testing.T) {
		exact := `{"name":"12345"}` // 16 bytes
		if len(exact) != 16 {
			t.Fatalf("test fixture length = %d, want 16", len(exact))
		}
		var dst decodePayload
		reqOK := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(exact))
		if err := httputil.DecodeJSON(httptest.NewRecorder(), reqOK, &dst, httputil.DecodeJSONOptions{MaxBytes: 16}); err != nil {
			t.Fatalf("exact MaxBytes failed: %v", err)
		}
		if dst.Name != "12345" {
			t.Fatalf("dst.Name = %q, want 12345", dst.Name)
		}

		over := `{"name":"123456"}` // 17 bytes
		reqOver := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(over))
		err := httputil.DecodeJSON(httptest.NewRecorder(), reqOver, &dst, httputil.DecodeJSONOptions{MaxBytes: 16})
		if !errors.Is(err, httputil.ErrBodyTooLarge) {
			t.Fatalf("over MaxBytes error = %v, want ErrBodyTooLarge", err)
		}
		var maxErr *http.MaxBytesError
		if !errors.As(err, &maxErr) || maxErr.Limit != 16 {
			t.Fatalf("expected wrapped *http.MaxBytesError with Limit=16, got %v", err)
		}
	})

	t.Run("nil_response_writer_and_whitespace_flood_and_outer_maxbytes", func(t *testing.T) {
		var dst decodePayload

		// w == nil still enforces MaxBytes.
		reqNilW := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat(" ", 32)))
		if err := httputil.DecodeJSON(nil, reqNilW, &dst, httputil.DecodeJSONOptions{MaxBytes: 16}); !errors.Is(err, httputil.ErrBodyTooLarge) {
			t.Fatalf("whitespace flood with nil w = %v, want ErrBodyTooLarge", err)
		}

		// Outer http.MaxBytesReader limit smaller than DecodeJSON default still returns ErrBodyTooLarge.
		rec := httptest.NewRecorder()
		reqOuter := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"exceeds-outer"}`))
		reqOuter.Body = http.MaxBytesReader(rec, reqOuter.Body, 8)
		if present, err := httputil.DecodeOptionalJSON(rec, reqOuter, &dst); present || !errors.Is(err, httputil.ErrBodyTooLarge) {
			t.Fatalf("outer MaxBytesReader = (%v, %v), want (false, ErrBodyTooLarge)", present, err)
		}
	})

	t.Run("default_1mib_limit_and_negative_maxbytes_fallback", func(t *testing.T) {
		// Exact 1 MiB JSON string literal: `"` + (1<<20 - 2) 'a's + `"` = 1<<20 bytes.
		exact1MiB := make([]byte, httputil.DefaultMaxJSONBodyBytes, httputil.DefaultMaxJSONBodyBytes+1)
		exact1MiB[0] = '"'
		for i := 1; i < len(exact1MiB)-1; i++ {
			exact1MiB[i] = 'a'
		}
		exact1MiB[len(exact1MiB)-1] = '"'

		var s string
		reqExact := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(exact1MiB))
		if err := httputil.DecodeJSON(httptest.NewRecorder(), reqExact, &s, httputil.DecodeJSONOptions{MaxBytes: -10}); err != nil {
			t.Fatalf("exact 1 MiB body failed: %v", err)
		}
		if len(s) != int(httputil.DefaultMaxJSONBodyBytes)-2 {
			t.Fatalf("decoded length = %d", len(s))
		}

		over1MiB := append(exact1MiB, ' ')
		reqOver := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(over1MiB))
		if err := httputil.DecodeJSON(httptest.NewRecorder(), reqOver, &s); !errors.Is(err, httputil.ErrBodyTooLarge) {
			t.Fatalf("1 MiB + 1 byte error = %v, want ErrBodyTooLarge", err)
		}
	})

	t.Run("underlying_read_error_propagated_unchanged", func(t *testing.T) {
		ioErr := errors.New("connection reset by peer")
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.Body = &failingReadCloser{err: ioErr}

		var dst decodePayload
		present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), req, &dst)
		if present || !errors.Is(err, ioErr) {
			t.Fatalf("DecodeOptionalJSON(read err) = (%v, %v), want (false, %v)", present, err, ioErr)
		}
		if errors.Is(err, httputil.ErrBodyTooLarge) || errors.Is(err, httputil.ErrInvalidJSON) {
			t.Fatalf("transport read error must not be misclassified: %v", err)
		}
	})

	t.Run("large_trailing_data_past_maxbytes_fails_with_body_too_large_without_mutating_dst", func(t *testing.T) {
		dst := decodePayload{Name: "preserved", Count: 9}
		body := `{"name":"ok"}` + strings.Repeat(" ", 64) + `{"name":"extra"}`
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		err := httputil.DecodeJSON(httptest.NewRecorder(), req, &dst, httputil.DecodeJSONOptions{MaxBytes: 32})
		if !errors.Is(err, httputil.ErrBodyTooLarge) {
			t.Fatalf("expected ErrBodyTooLarge, got %v", err)
		}
		if errors.Is(err, httputil.ErrTrailingData) || errors.Is(err, httputil.ErrInvalidJSON) {
			t.Fatalf("ErrBodyTooLarge must be disjoint from ErrTrailingData/ErrInvalidJSON: %v", err)
		}
		if dst.Name != "preserved" || dst.Count != 9 {
			t.Fatalf("dst mutated on ErrBodyTooLarge: %+v", dst)
		}
	})
}

func TestDecodeJSON_UnknownFieldsNullTrailingAndMalformed(t *testing.T) {
	t.Parallel()

	t.Run("disallow_unknown_fields", func(t *testing.T) {
		body := `{"name":"ok","extra_field":123}`

		// Default allows unknown fields.
		var dst1 decodePayload
		if err := httputil.DecodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), &dst1); err != nil {
			t.Fatalf("default DecodeJSON rejected unknown field: %v", err)
		}
		if dst1.Name != "ok" {
			t.Fatalf("dst1.Name = %q, want ok", dst1.Name)
		}

		// Strict rejects unknown fields with ErrUnknownField preserving field name.
		var dst2 decodePayload
		err := httputil.DecodeJSON(
			httptest.NewRecorder(),
			httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)),
			&dst2,
			httputil.DecodeJSONOptions{DisallowUnknownFields: true},
		)
		if !errors.Is(err, httputil.ErrUnknownField) {
			t.Fatalf("expected ErrUnknownField, got %v", err)
		}
		if !strings.Contains(err.Error(), "extra_field") {
			t.Fatalf("error should preserve offending field name, got %v", err)
		}
	})

	t.Run("reject_null_behavior", func(t *testing.T) {
		// RejectNull=false allows top-level null and reports present=true.
		var dst1 decodePayload
		present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("  null\n")), &dst1)
		if err != nil || !present {
			t.Fatalf("RejectNull=false DecodeOptionalJSON(null) = (%v, %v), want (true, nil)", present, err)
		}

		// RejectNull=true rejects top-level null (with surrounding JSON whitespace).
		for _, raw := range []string{"null", " \t null \r\n "} {
			var dst2 decodePayload
			present, err := httputil.DecodeOptionalJSON(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/", strings.NewReader(raw)),
				&dst2,
				httputil.DecodeJSONOptions{RejectNull: true},
			)
			if present || !errors.Is(err, httputil.ErrNullBody) {
				t.Fatalf("RejectNull=true DecodeOptionalJSON(%q) = (%v, %v), want (false, ErrNullBody)", raw, present, err)
			}
			if err := httputil.DecodeJSON(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/", strings.NewReader(raw)),
				&dst2,
				httputil.DecodeJSONOptions{RejectNull: true},
			); !errors.Is(err, httputil.ErrNullBody) {
				t.Fatalf("RejectNull=true DecodeJSON(%q) = %v, want ErrNullBody", raw, err)
			}
		}

		// Field-level null inside an object is still permitted when RejectNull=true.
		var dst3 decodePayload
		if err := httputil.DecodeJSON(
			httptest.NewRecorder(),
			httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"ok","note":null}`)),
			&dst3,
			httputil.DecodeJSONOptions{RejectNull: true, DisallowUnknownFields: true},
		); err != nil {
			t.Fatalf("field-level null should be allowed: %v", err)
		}
		if dst3.Name != "ok" || dst3.Note != nil {
			t.Fatalf("unexpected decoded struct: %+v", dst3)
		}
	})

	t.Run("trailing_data_and_trailing_whitespace", func(t *testing.T) {
		// Trailing JSON whitespace is valid.
		var dstOK decodePayload
		if err := httputil.DecodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("  {\"name\":\"ok\"}\r\n\t  ")), &dstOK); err != nil {
			t.Fatalf("trailing JSON whitespace rejected: %v", err)
		}

		trailingPayloads := []string{
			`{"name":"a"}{"name":"b"}`,
			`{"name":"a"} null`,
			`{"name":"a"} 42`,
			`{"name":"a"} "extra"`,
			`{"name":"a"} [1]`,
			`{"name":"a"} trailing`,
			`{"name":"a"},`,
			`{"name":"a"}}`,
			`null {}`,
		}
		for _, payload := range trailingPayloads {
			var dst decodePayload
			err := httputil.DecodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)), &dst)
			if !errors.Is(err, httputil.ErrTrailingData) {
				t.Fatalf("payload %q: error = %v, want ErrTrailingData", payload, err)
			}
		}
	})

	t.Run("malformed_json_and_non_json_whitespace", func(t *testing.T) {
		malformedPayloads := []string{
			`{bad}`,
			`{"name":`,
			`{"count":"not-an-int"}`,
			"\x0b",           // vertical tab is not RFC 8259 JSON whitespace
			"\x0c",           // form feed is not RFC 8259 JSON whitespace
			"\u00a0",         // NBSP is not RFC 8259 JSON whitespace
			"\xef\xbb\xbf{}", // UTF-8 BOM is rejected by encoding/json
		}
		for _, payload := range malformedPayloads {
			var dst decodePayload
			present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)), &dst)
			if present || !errors.Is(err, httputil.ErrInvalidJSON) {
				t.Fatalf("payload %q: got (%v, %v), want (false, ErrInvalidJSON)", payload, present, err)
			}
		}

		// Non-pointer / nil dst returns ErrInvalidJSON wrapping *json.InvalidUnmarshalError.
		err := httputil.DecodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"ok"}`)), nil)
		if !errors.Is(err, httputil.ErrInvalidJSON) {
			t.Fatalf("nil dst error = %v, want ErrInvalidJSON", err)
		}
		var invalidUnmarshalErr *json.InvalidUnmarshalError
		if !errors.As(err, &invalidUnmarshalErr) {
			t.Fatalf("expected wrapped *json.InvalidUnmarshalError, got %v", err)
		}
	})

	t.Run("invalid_dst_rejected_upfront_before_reading_body", func(t *testing.T) {
		var typedNil *decodePayload
		invalidTargets := []struct {
			name string
			dst  any
		}{
			{name: "untyped_nil", dst: nil},
			{name: "non_pointer_struct", dst: decodePayload{}},
			{name: "typed_nil_pointer", dst: typedNil},
		}

		reqBuilders := []struct {
			name string
			req  func() (*http.Request, *failingReadCloser)
		}{
			{name: "nil_request", req: func() (*http.Request, *failingReadCloser) { return nil, nil }},
			{name: "nil_body", req: func() (*http.Request, *failingReadCloser) {
				r := httptest.NewRequest(http.MethodPost, "/", nil)
				r.Body = nil
				return r, nil
			}},
			{name: "http_no_body", req: func() (*http.Request, *failingReadCloser) {
				r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
				r.Body = http.NoBody
				return r, nil
			}},
			{name: "empty_body", req: func() (*http.Request, *failingReadCloser) {
				return httptest.NewRequest(http.MethodPost, "/", strings.NewReader("")), nil
			}},
			{name: "null_body_with_reject_null", req: func() (*http.Request, *failingReadCloser) {
				return httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), nil
			}},
			{name: "body_never_read", req: func() (*http.Request, *failingReadCloser) {
				spy := &failingReadCloser{err: errors.New("body should not be read")}
				r := httptest.NewRequest(http.MethodPost, "/", nil)
				r.Body = spy
				return r, spy
			}},
		}

		opts := httputil.DecodeJSONOptions{RejectNull: true, DisallowUnknownFields: true}
		for _, target := range invalidTargets {
			for _, rb := range reqBuilders {
				req1, spy1 := rb.req()
				present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), req1, target.dst, opts)
				if present || !errors.Is(err, httputil.ErrInvalidJSON) {
					t.Fatalf("%s/%s DecodeOptionalJSON = (%v, %v), want (false, ErrInvalidJSON)", target.name, rb.name, present, err)
				}
				if errors.Is(err, httputil.ErrNullBody) || errors.Is(err, httputil.ErrEmptyBody) {
					t.Fatalf("%s/%s misclassified invalid dst as %v", target.name, rb.name, err)
				}
				var iue *json.InvalidUnmarshalError
				if !errors.As(err, &iue) {
					t.Fatalf("%s/%s expected *json.InvalidUnmarshalError, got %v", target.name, rb.name, err)
				}
				if spy1 != nil && spy1.reads != 0 {
					t.Fatalf("%s/%s read r.Body %d times before validating dst", target.name, rb.name, spy1.reads)
				}

				req2, spy2 := rb.req()
				if err := httputil.DecodeJSON(httptest.NewRecorder(), req2, target.dst, opts); !errors.Is(err, httputil.ErrInvalidJSON) {
					t.Fatalf("%s/%s DecodeJSON = %v, want ErrInvalidJSON", target.name, rb.name, err)
				}
				if spy2 != nil && spy2.reads != 0 {
					t.Fatalf("%s/%s DecodeJSON read r.Body %d times before validating dst", target.name, rb.name, spy2.reads)
				}
			}
		}
	})

	t.Run("reject_null_with_trailing_bytes_returns_trailing_data_and_never_mutates_dst", func(t *testing.T) {
		payloads := []string{
			"null {}",
			"null garbage",
			"null 123",
			"null,1",
			"null{}",
			"  null\t{}",
		}

		for _, payload := range payloads {
			// Pointer target: trailing data after null must return ErrTrailingData (not ErrNullBody) and leave dst untouched.
			ptrVal := &decodePayload{Name: "keep", Count: 42}
			present, err := httputil.DecodeOptionalJSON(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)),
				&ptrVal,
				httputil.DecodeJSONOptions{RejectNull: true},
			)
			if present || !errors.Is(err, httputil.ErrTrailingData) || errors.Is(err, httputil.ErrNullBody) {
				t.Fatalf("RejectNull=true ptr payload %q: got (%v, %v), want (false, ErrTrailingData)", payload, present, err)
			}
			if ptrVal == nil || ptrVal.Name != "keep" || ptrVal.Count != 42 {
				t.Fatalf("RejectNull=true payload %q mutated pointer dst: %#v", payload, ptrVal)
			}

			// Slice target
			sliceVal := []string{"keep"}
			if err := httputil.DecodeJSON(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)),
				&sliceVal,
				httputil.DecodeJSONOptions{RejectNull: true},
			); !errors.Is(err, httputil.ErrTrailingData) || errors.Is(err, httputil.ErrNullBody) {
				t.Fatalf("RejectNull=true slice payload %q: got %v, want ErrTrailingData", payload, err)
			}
			if len(sliceVal) != 1 || sliceVal[0] != "keep" {
				t.Fatalf("RejectNull=true payload %q mutated slice dst: %#v", payload, sliceVal)
			}

			// Map target
			mapVal := map[string]int{"keep": 1}
			if err := httputil.DecodeJSON(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)),
				&mapVal,
				httputil.DecodeJSONOptions{RejectNull: true},
			); !errors.Is(err, httputil.ErrTrailingData) || errors.Is(err, httputil.ErrNullBody) {
				t.Fatalf("RejectNull=true map payload %q: got %v, want ErrTrailingData", payload, err)
			}
			if len(mapVal) != 1 || mapVal["keep"] != 1 {
				t.Fatalf("RejectNull=true payload %q mutated map dst: %#v", payload, mapVal)
			}

			// RejectNull=false returns ErrTrailingData without mutating dst.
			anyVal := any("keep")
			if err := httputil.DecodeJSON(
				httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)),
				&anyVal,
			); !errors.Is(err, httputil.ErrTrailingData) {
				t.Fatalf("RejectNull=false any payload %q: got %v, want ErrTrailingData", payload, err)
			}
			if anyVal != "keep" {
				t.Fatalf("RejectNull=false payload %q mutated any dst: %#v", payload, anyVal)
			}
		}
	})

	t.Run("malformed_single_literals_return_invalid_json_not_trailing_and_leave_dst_untouched", func(t *testing.T) {
		literals := []string{
			"01",
			"-01",
			"0.1.2",
			"1e2e3",
			"123abc",
			"truefalse",
			"nullify",
		}

		for _, rejectNull := range []bool{false, true} {
			for _, payload := range literals {
				dst := any("preserved")
				present, err := httputil.DecodeOptionalJSON(
					httptest.NewRecorder(),
					httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)),
					&dst,
					httputil.DecodeJSONOptions{RejectNull: rejectNull},
				)
				if present || !errors.Is(err, httputil.ErrInvalidJSON) {
					t.Fatalf("rejectNull=%v literal %q: got (%v, %v), want (false, ErrInvalidJSON)", rejectNull, payload, present, err)
				}
				if errors.Is(err, httputil.ErrTrailingData) || errors.Is(err, httputil.ErrNullBody) {
					t.Fatalf("rejectNull=%v literal %q misclassified: %v", rejectNull, payload, err)
				}
				var syntaxErr *json.SyntaxError
				if !errors.As(err, &syntaxErr) {
					t.Fatalf("rejectNull=%v literal %q expected wrapped *json.SyntaxError, got %v", rejectNull, payload, err)
				}
				if dst != "preserved" {
					t.Fatalf("rejectNull=%v literal %q mutated dst: %#v", rejectNull, payload, dst)
				}
			}
		}
	})

	t.Run("reject_null_false_decodes_null_into_nullable_types", func(t *testing.T) {
		ptrVal := &decodePayload{Name: "initial"}
		present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), &ptrVal)
		if err != nil || !present || ptrVal != nil {
			t.Fatalf("pointer null decode = (%v, %v, %#v), want (true, nil, nil)", present, err, ptrVal)
		}

		sliceVal := []string{"a"}
		present, err = httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), &sliceVal)
		if err != nil || !present || sliceVal != nil {
			t.Fatalf("slice null decode = (%v, %v, %#v), want (true, nil, nil)", present, err, sliceVal)
		}

		mapVal := map[string]int{"a": 1}
		present, err = httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), &mapVal)
		if err != nil || !present || mapVal != nil {
			t.Fatalf("map null decode = (%v, %v, %#v), want (true, nil, nil)", present, err, mapVal)
		}

		anyVal := any("initial")
		present, err = httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), &anyVal)
		if err != nil || !present || anyVal != nil {
			t.Fatalf("any null decode = (%v, %v, %#v), want (true, nil, nil)", present, err, anyVal)
		}

		rawVal := json.RawMessage(`{"x":1}`)
		present, err = httputil.DecodeOptionalJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), &rawVal)
		if err != nil || !present || string(rawVal) != "null" {
			t.Fatalf("RawMessage null decode = (%v, %v, %q), want (true, nil, \"null\")", present, err, string(rawVal))
		}
	})

	t.Run("custom_unmarshaler_unknown_field_prefix_gated_on_disallow_unknown_fields", func(t *testing.T) {
		var dst customUnknownFieldErrorUnmarshaler
		err := httputil.DecodeJSON(
			httptest.NewRecorder(),
			httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1}`)),
			&dst,
			httputil.DecodeJSONOptions{DisallowUnknownFields: false},
		)
		if !errors.Is(err, httputil.ErrInvalidJSON) {
			t.Fatalf("DisallowUnknownFields=false custom unmarshaler error = %v, want ErrInvalidJSON", err)
		}
		if errors.Is(err, httputil.ErrUnknownField) {
			t.Fatalf("DisallowUnknownFields=false must NOT wrap custom error as ErrUnknownField: %v", err)
		}
	})

	t.Run("sentinel_errors_are_mutually_exclusive", func(t *testing.T) {
		allSentinels := []error{
			httputil.ErrEmptyBody,
			httputil.ErrBodyTooLarge,
			httputil.ErrUnknownField,
			httputil.ErrNullBody,
			httputil.ErrTrailingData,
			httputil.ErrInvalidJSON,
		}

		cases := []struct {
			name string
			body string
			opts httputil.DecodeJSONOptions
			want error
		}{
			{name: "empty", body: "", want: httputil.ErrEmptyBody},
			{name: "too_large", body: `{"name":"1234567890"}`, opts: httputil.DecodeJSONOptions{MaxBytes: 8}, want: httputil.ErrBodyTooLarge},
			{name: "unknown_field", body: `{"extra":1}`, opts: httputil.DecodeJSONOptions{DisallowUnknownFields: true}, want: httputil.ErrUnknownField},
			{name: "null_body", body: "null", opts: httputil.DecodeJSONOptions{RejectNull: true}, want: httputil.ErrNullBody},
			{name: "trailing_data", body: `{"name":"a"}{"name":"b"}`, want: httputil.ErrTrailingData},
			{name: "invalid_json", body: `{bad}`, want: httputil.ErrInvalidJSON},
		}

		for _, tc := range cases {
			var dst decodePayload
			err := httputil.DecodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), &dst, tc.opts)
			if !errors.Is(err, tc.want) {
				t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
			}
			for _, other := range allSentinels {
				if errors.Is(other, tc.want) {
					continue
				}
				if errors.Is(err, other) {
					t.Fatalf("%s: error %v unexpectedly matched disjoint sentinel %v", tc.name, err, other)
				}
			}
		}
	})

	t.Run("first_options_wins_and_concurrent_safety", func(t *testing.T) {
		var dst decodePayload
		err := httputil.DecodeJSON(
			httptest.NewRecorder(),
			httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")),
			&dst,
			httputil.DecodeJSONOptions{RejectNull: true},
			httputil.DecodeJSONOptions{RejectNull: false},
		)
		if !errors.Is(err, httputil.ErrNullBody) {
			t.Fatalf("expected first options to govern (ErrNullBody), got %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var out decodePayload
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"concurrent","count":1}`))
				if err := httputil.DecodeJSON(httptest.NewRecorder(), req, &out, httputil.DecodeJSONOptions{
					MaxBytes:              256,
					DisallowUnknownFields: true,
					RejectNull:            true,
				}); err != nil {
					t.Errorf("concurrent DecodeJSON failed: %v", err)
				}
			}()
		}
		wg.Wait()
	})
}
