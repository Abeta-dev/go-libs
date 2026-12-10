// SPDX-License-Identifier: MIT

package reverseproxy_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/abeta-dev/go-libs/reverseproxy"
)

func ExampleNew() {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer upstream.Close()

	proxy, err := reverseproxy.New(reverseproxy.Config{
		BaseURL: upstream.URL,
		Routes: []reverseproxy.Route{
			{Method: http.MethodGet, Path: "/api/status"},
		},
		AllowedHeaders: []string{"X-Request-ID"},
	})
	if err != nil {
		panic(err)
	}

	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	fmt.Printf("%d %s\n", rec.Code, rec.Body.String())
	// Output:
	// 200 {"status":"ok"}
}
