// SPDX-License-Identifier: MIT

package httputil_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/abeta-dev/go-libs/httputil"
)

func ExampleOK() {
	rec := httptest.NewRecorder()
	httputil.OK(rec, map[string]string{"status": "ready"})

	fmt.Printf("status: %d\n", rec.Code)
	fmt.Printf("body: %s\n", strings.TrimSpace(rec.Body.String()))

	// Output:
	// status: 200
	// body: {"status":"ready"}
}

func ExampleValidationError() {
	rec := httptest.NewRecorder()
	httputil.ValidationError(rec, "email is required")

	fmt.Printf("status: %d\n", rec.Code)
	fmt.Printf("body: %s\n", strings.TrimSpace(rec.Body.String()))

	// Output:
	// status: 400
	// body: {"error":"email is required","code":"VALIDATION_ERROR"}
}

func ExampleDecodeJSON() {
	type createReq struct {
		Name string `json:"name"`
	}

	req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":"widget"}`))
	rec := httptest.NewRecorder()
	var payload createReq
	err := httputil.DecodeJSON(rec, req, &payload, httputil.DecodeJSONOptions{
		DisallowUnknownFields: true,
		RejectNull:            true,
	})

	fmt.Printf("err=%v name=%s\n", err, payload.Name)
	// Output:
	// err=<nil> name=widget
}

func ExampleDecodeOptionalJSON() {
	type filterReq struct {
		Status string `json:"status"`
	}

	req := httptest.NewRequest(http.MethodPost, "/items/search", strings.NewReader("   "))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	var payload filterReq
	present, err := httputil.DecodeOptionalJSON(rec, req, &payload)

	fmt.Printf("present=%v err=%v\n", present, err)
	// Output:
	// present=false err=<nil>
}
