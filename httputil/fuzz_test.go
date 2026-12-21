// SPDX-License-Identifier: MIT

package httputil_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/httputil"
)

func FuzzDecodeJSON(f *testing.F) {
	f.Add([]byte(""), int64(64))
	f.Add([]byte("   \t\r\n "), int64(64))
	f.Add([]byte("null"), int64(64))
	f.Add([]byte(`{"name":"ok","count":1}`), int64(64))
	f.Add([]byte(`{"name":"ok","unknown":true}`), int64(64))
	f.Add([]byte(`{"name":"a"}{"name":"b"}`), int64(64))
	f.Add([]byte(`{"name":"a"} trailing`), int64(64))
	f.Add([]byte(`{invalid`), int64(64))
	f.Add([]byte("\x0b\x0c\u00a0"), int64(64))
	f.Add([]byte("null {}"), int64(64))
	f.Add([]byte("null,1"), int64(64))
	f.Add([]byte("null garbage"), int64(64))
	f.Add([]byte("01"), int64(64))
	f.Add([]byte("0.1.2"), int64(64))
	f.Add([]byte("1e2e3"), int64(64))
	f.Add([]byte("123abc"), int64(64))
	f.Add([]byte("truefalse"), int64(64))
	f.Add([]byte("nullify"), int64(64))

	f.Fuzz(func(t *testing.T, body []byte, maxBytes int64) {
		if maxBytes <= 0 {
			maxBytes = 64
		}
		if maxBytes > 4096 {
			maxBytes = 4096
		}
		opts := httputil.DecodeJSONOptions{
			MaxBytes:              maxBytes,
			DisallowUnknownFields: true,
			RejectNull:            true,
		}

		req1 := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		req1.ContentLength = -1
		var dst1 decodePayload
		present, optErr := httputil.DecodeOptionalJSON(httptest.NewRecorder(), req1, &dst1, opts)

		req2 := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		req2.ContentLength = -1
		var dst2 decodePayload
		reqErr := httputil.DecodeJSON(httptest.NewRecorder(), req2, &dst2, opts)

		// Size bound invariant: bodies exceeding maxBytes must fail with ErrBodyTooLarge.
		if int64(len(body)) > maxBytes {
			if present || !errors.Is(optErr, httputil.ErrBodyTooLarge) {
				t.Fatalf("len=%d > max=%d: DecodeOptionalJSON = (%v, %v), want ErrBodyTooLarge", len(body), maxBytes, present, optErr)
			}
			if !errors.Is(reqErr, httputil.ErrBodyTooLarge) {
				t.Fatalf("len=%d > max=%d: DecodeJSON = %v, want ErrBodyTooLarge", len(body), maxBytes, reqErr)
			}
			return
		}

		// Consistency invariant between DecodeOptionalJSON and DecodeJSON.
		if optErr != nil {
			if present {
				t.Fatalf("present must be false when optErr != nil: %v", optErr)
			}
			if reqErr == nil {
				t.Fatalf("DecodeJSON succeeded when DecodeOptionalJSON failed with %v", optErr)
			}
		} else if !present {
			if !errors.Is(reqErr, httputil.ErrEmptyBody) {
				t.Fatalf("DecodeJSON = %v, want ErrEmptyBody when DecodeOptionalJSON returned present=false", reqErr)
			}
		} else if reqErr != nil {
			t.Fatalf("DecodeJSON failed (%v) when DecodeOptionalJSON returned present=true", reqErr)
		}
	})
}
