// SPDX-License-Identifier: MIT

package cacheepoch_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/abeta-dev/go-libs/cacheepoch"
)

func ExampleFormatHeader() {
	fmt.Println(cacheepoch.FormatHeader(cacheepoch.Epochs{Global: 12, User: 5}))
	fmt.Println(cacheepoch.FormatGlobalHeader(12))
	// Output:
	// g:12:u:5
	// g:12
}

func ExampleParseHeader() {
	ep, err := cacheepoch.ParseHeader("g:12:u:5")
	if err != nil {
		fmt.Println("invalid:", err)
		return
	}
	globalOnly, err := cacheepoch.ParseHeader("g:12")
	if err != nil {
		fmt.Println("invalid:", err)
		return
	}
	fmt.Printf("global=%d user=%d\n", ep.Global, ep.User)
	fmt.Printf("global=%d user=%d\n", globalOnly.Global, globalOnly.User)
	// Output:
	// global=12 user=5
	// global=12 user=0
}

func ExampleMiddleware() {
	store := cacheepoch.NewMemoryStore()
	svc, _ := cacheepoch.NewService(store)
	_, _ = svc.BumpGlobal(context.Background())
	_, _ = svc.BumpUser(context.Background(), "user-42")

	mw := cacheepoch.Middleware(
		svc,
		cacheepoch.WithUserIDFunc(func(r *http.Request) string {
			return r.Header.Get("X-User-ID")
		}),
		cacheepoch.WithExposeHeader(true),
	)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed", nil)
	req.Header.Set("X-User-ID", "user-42")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	fmt.Println(rec.Header().Get(cacheepoch.DefaultHeaderName))
	fmt.Println(rec.Header().Get("Access-Control-Expose-Headers"))
	// Output:
	// g:1:u:1
	// X-Cache-Epoch
}
