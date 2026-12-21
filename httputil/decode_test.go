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
	err error
}

func (f failingReadCloser) Read([]byte) (int, error) {
	return 0, f.err
}

func (f failingReadCloser) Close() error {
	return nil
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
		tc := tc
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
		req.Body = failingReadCloser{err: ioErr}

		var dst decodePayload
		present, err := httputil.DecodeOptionalJSON(httptest.NewRecorder(), req, &dst)
		if present || !errors.Is(err, ioErr) {
			t.Fatalf("DecodeOptionalJSON(read err) = (%v, %v), want (false, %v)", present, err, ioErr)
		}
		if errors.Is(err, httputil.ErrBodyTooLarge) || errors.Is(err, httputil.ErrInvalidJSON) {
			t.Fatalf("transport read error must not be misclassified: %v", err)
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
