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
	req.Header.Set(hmacauth.DefaultSignatureHeader, hmacauth.SignRequest("shared-sync-secret", http.MethodPost, "/api/sync", ts, nonce, body))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	fmt.Println(rec.Code)
	// Output:
	// 200
}
