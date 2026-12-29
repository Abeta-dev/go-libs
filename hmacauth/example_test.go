// SPDX-License-Identifier: MIT

package hmacauth_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/abeta-dev/go-libs/hmacauth"
)

func ExampleNewMiddleware() {
	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	mw, err := hmacauth.NewMiddleware(hmacauth.Config{
		Secret:                "shared-sync-secret",
		RequirePrivateNetwork: true,
		Now:                   func() time.Time { return fixedNow },
	})
	if err != nil {
		panic(err)
	}

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	body := []byte(`{"op":"sync"}`)
	ts := strconv.FormatInt(fixedNow.Unix(), 10)
	nonce := "req-001"

	req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(string(body)))
	req.RemoteAddr = "100.64.0.10:52000"
	req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
	req.Header.Set(hmacauth.DefaultNonceHeader, nonce)
	req.Header.Set(hmacauth.DefaultSignatureHeader, hmacauth.SignHTTPRequest("shared-sync-secret", req, nil, ts, nonce, body))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	fmt.Println(rec.Code)
	// Output:
	// 200
}

func ExampleSignHTTPRequest() {
	fixedNow := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	signed := []string{"X-Tenant-ID"}
	mw, err := hmacauth.NewMiddleware(hmacauth.Config{
		Secret:        "shared-sync-secret",
		SignedHeaders: signed, // header values are signed along with the host
		Now:           func() time.Time { return fixedNow },
	})
	if err != nil {
		panic(err)
	}
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	send := func(host, tenant string) int {
		body := []byte(`{"op":"sync"}`)
		ts := strconv.FormatInt(fixedNow.Unix(), 10)
		nonce := "req-" + host + "-" + tenant
		req := httptest.NewRequest(http.MethodPost, "http://payments.internal/api/sync?full=1", strings.NewReader(string(body)))
		req.Header.Set("X-Tenant-ID", "acme")
		req.Header.Set(hmacauth.DefaultTimestampHeader, ts)
		req.Header.Set(hmacauth.DefaultNonceHeader, nonce)
		req.Header.Set(hmacauth.DefaultSignatureHeader, hmacauth.SignHTTPRequest("shared-sync-secret", req, signed, ts, nonce, body))
		req.Host = host                       // where the request actually arrives
		req.Header.Set("X-Tenant-ID", tenant) // what the server actually receives
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	fmt.Println(send("payments.internal", "acme"))
	fmt.Println(send("ledger.internal", "acme"))
	fmt.Println(send("payments.internal", "other"))
	// Output:
	// 200
	// 401
	// 401
}
