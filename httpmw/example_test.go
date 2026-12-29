// SPDX-License-Identifier: MIT

package httpmw_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/abeta-dev/go-libs/httpmw"
	"github.com/abeta-dev/go-libs/securityheaders"
)

func ExampleChain() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("pong"))
	})

	handler := httpmw.Chain(
		mux,
		httpmw.RequestID(),
		httpmw.SecurityHeaders(securityheaders.WithDisableHSTS()),
		httpmw.Recovery(),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
	fmt.Println(rec.Code, rec.Body.String())
	// Output:
	// 200 pong
}

func ExampleNewMemoryIdempotencyStore() {
	store := httpmw.NewMemoryIdempotencyStore(
		httpmw.WithMemoryIdempotencyLockTTL(10*time.Second),
		httpmw.WithMemoryIdempotencyResponseTTL(time.Hour),
	)
	exists, _, _ := store.Lock(context.Background(), "order-42")
	fmt.Println(exists)
	// Output: false
}
