// SPDX-License-Identifier: MIT

package idempotency_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sessionHandler echoes the caller and sets a session cookie, like a login or
// checkout endpoint that returns per-user data.
func sessionHandler(calls *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		body, _ := io.ReadAll(r.Body)
		who := r.Header.Get("Authorization") + r.Header.Get("Cookie")
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "for-" + who})
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("private data of " + who + " body=" + string(body)))
	})
}

func post(h http.Handler, path, key, auth, cookie, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Idempotency-Key", key)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Regression for review finding 2: Bob reusing Alice's key must not receive
// Alice's response body or session cookie.
func TestMiddleware_KeysAreScopedPerCaller(t *testing.T) {
	calls := 0
	h := idempotency.Middleware(idempotency.NewMemoryStore())(sessionHandler(&calls))

	alice := post(h, "/checkout", "shared-key", "Bearer alice", "", "{}")
	require.Equal(t, http.StatusCreated, alice.Code)

	bob := post(h, "/checkout", "shared-key", "Bearer bob", "", "{}")
	assert.Equal(t, 2, calls, "Bob's request must execute, not replay Alice's")
	assert.NotContains(t, bob.Body.String(), "alice")
	assert.NotContains(t, strings.Join(bob.Header().Values("Set-Cookie"), ";"), "alice")

	// Cookie-authenticated callers are scoped by their Cookie header.
	post(h, "/checkout", "cookie-key", "", "sid=alice", "{}")
	carol := post(h, "/checkout", "cookie-key", "", "sid=carol", "{}")
	assert.Equal(t, 4, calls)
	assert.NotContains(t, carol.Body.String(), "alice")
}

// Regression for review finding 2: the same caller retrying gets the cached
// body, but never a replayed Set-Cookie.
func TestMiddleware_ReplayNeverIncludesSetCookie(t *testing.T) {
	calls := 0
	h := idempotency.Middleware(idempotency.NewMemoryStore())(sessionHandler(&calls))

	first := post(h, "/checkout", "k", "Bearer alice", "", "{}")
	require.NotEmpty(t, first.Header().Values("Set-Cookie"))
	again := post(h, "/checkout", "k", "Bearer alice", "", "{}")
	assert.Equal(t, 1, calls)
	assert.Equal(t, "HIT - Idempotency", again.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, first.Body.String(), again.Body.String())
	assert.Empty(t, again.Header().Values("Set-Cookie"))
	assert.Empty(t, again.Header().Get(idempotency.FingerprintHeader), "internal fingerprint must not leak")
}

// Regression for review finding 2: reusing a key with a different request is
// rejected with 422, and the same key on another route is independent.
func TestMiddleware_KeyReuseWithDifferentRequest(t *testing.T) {
	calls := 0
	h := idempotency.Middleware(idempotency.NewMemoryStore())(sessionHandler(&calls))

	post(h, "/transfer", "k", "Bearer alice", "", `{"amount":10}`)
	changed := post(h, "/transfer", "k", "Bearer alice", "", `{"amount":9999}`)
	assert.Equal(t, http.StatusUnprocessableEntity, changed.Code)
	assert.Contains(t, changed.Body.String(), "IDEMPOTENCY_KEY_MISMATCH")
	assert.Equal(t, 1, calls)

	other := post(h, "/refund", "k", "Bearer alice", "", `{"amount":10}`)
	assert.Equal(t, http.StatusCreated, other.Code)
	assert.Equal(t, 2, calls, "same key on another route must not replay")
}

// Bodies larger than the fingerprint window still reach the handler intact.
func TestMiddleware_FingerprintKeepsFullBody(t *testing.T) {
	var got []byte
	h := idempotency.Middleware(idempotency.NewMemoryStore(), idempotency.WithMaxFingerprintBytes(4))(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
	rec := post(h, "/upload", "k", "", "", "0123456789")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "0123456789", string(got))
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("broken body") }

func TestMiddleware_UnreadableBody(t *testing.T) {
	var gotStatus int
	var gotCode string
	h := idempotency.Middleware(idempotency.NewMemoryStore(), idempotency.WithErrorHandler(
		func(w http.ResponseWriter, _ *http.Request, status int, code, _ string) {
			gotStatus, gotCode = status, code
			w.WriteHeader(status)
		}))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	req := httptest.NewRequest(http.MethodPost, "/x", io.NopCloser(errReader{}))
	req.Header.Set("Idempotency-Key", "k")
	h.ServeHTTP(httptest.NewRecorder(), req)
	assert.Equal(t, http.StatusBadRequest, gotStatus)
	assert.Equal(t, "INVALID_REQUEST_BODY", gotCode)
}

// Regression for review finding 18: responses above DefaultMaxResponseBytes
// are not buffered for replay by default.
func TestMiddleware_DefaultMaxResponseBytes(t *testing.T) {
	calls := 0
	big := bytes.Repeat([]byte("x"), int(idempotency.DefaultMaxResponseBytes)+1)
	h := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write(big)
	}))
	post(h, "/big", "k", "", "", "")
	post(h, "/big", "k", "", "", "")
	assert.Equal(t, 2, calls)
}

func TestMiddleware_RecorderFlush(t *testing.T) {
	h := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("a"))
		w.(http.Flusher).Flush()
	}))
	rec := post(h, "/stream", "k", "", "", "")
	assert.True(t, rec.Flushed)

	h2 := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
	}))
	rec2 := post(h2, "/stream", "k2", "", "", "")
	assert.Equal(t, http.StatusOK, rec2.Code)
}

func TestDefaultKeyScope(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	assert.Empty(t, idempotency.DefaultKeyScope(r))
	r.Header.Set("Cookie", "sid=1")
	cookieScope := idempotency.DefaultKeyScope(r)
	assert.NotEmpty(t, cookieScope)
	r.Header.Set("Authorization", "Bearer x")
	assert.NotEqual(t, cookieScope, idempotency.DefaultKeyScope(r))
	r.URL = nil
	assert.Contains(t, idempotency.BuildStorageKey(nil, r, "k"), "0:|")
}

func TestMiddleware_RecorderUnwrap(t *testing.T) {
	var unwrapped bool
	h := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		unwrapped = ok && u.Unwrap() != nil
		w.WriteHeader(http.StatusOK)
	}))
	post(h, "/u", "k", "", "", "")
	assert.True(t, unwrapped)
}
