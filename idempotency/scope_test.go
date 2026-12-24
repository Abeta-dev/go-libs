// SPDX-License-Identifier: MIT

package idempotency_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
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

type trackedReadCloser struct {
	io.Reader
	closes atomic.Int32
}

func (t *trackedReadCloser) Close() error {
	t.closes.Add(1)
	return nil
}

// Bodies within MaxFingerprintBytes reach the handler intact and preserve the
// original Closer; bodies exceeding MaxFingerprintBytes fail closed with 413 so
// truncated prefixes can never bypass key-reuse detection.
func TestMiddleware_FingerprintBoundsFailClosedAndRestoreBody(t *testing.T) {
	var got []byte
	calls := 0
	h := idempotency.Middleware(idempotency.NewMemoryStore(), idempotency.WithMaxFingerprintBytes(4))(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			got, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
			w.WriteHeader(http.StatusOK)
		}))

	// Exact boundary (4 bytes) succeeds and preserves original Closer cleanly.
	body := &trackedReadCloser{Reader: strings.NewReader("0123")}
	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Idempotency-Key", "k")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "0123", string(got))
	assert.Equal(t, int32(1), body.closes.Load(), "original io.ReadCloser must be closed exactly once")

	// Exceeding MaxFingerprintBytes (5 bytes > 4) fails closed with 413 and nosniff.
	over := post(h, "/upload", "k", "", "", "01234")
	assert.Equal(t, http.StatusRequestEntityTooLarge, over.Code)
	assert.Contains(t, over.Body.String(), "IDEMPOTENCY_BODY_TOO_LARGE")
	assert.Equal(t, "nosniff", over.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, 1, calls, "oversized body must not execute handler or bypass fingerprint check")

	// Upstream http.MaxBytesReader returning *http.MaxBytesError also yields 413.
	hMax := idempotency.Middleware(idempotency.NewMemoryStore(), idempotency.WithMaxFingerprintBytes(math.MaxInt64))(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	recMax := httptest.NewRecorder()
	reqMax := httptest.NewRequest(http.MethodPost, "/limited", strings.NewReader("0123456789"))
	reqMax.Header.Set("Idempotency-Key", "k-max")
	reqMax.Body = http.MaxBytesReader(recMax, reqMax.Body, 4)
	hMax.ServeHTTP(recMax, reqMax)
	assert.Equal(t, http.StatusRequestEntityTooLarge, recMax.Code)
	assert.Contains(t, recMax.Body.String(), "IDEMPOTENCY_BODY_TOO_LARGE")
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

type nonFlusherWriter struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (n *nonFlusherWriter) Header() http.Header         { return n.header }
func (n *nonFlusherWriter) WriteHeader(code int)        { n.code = code }
func (n *nonFlusherWriter) Write(b []byte) (int, error) { return n.body.Write(b) }

type unwrapOnlyWriter struct {
	inner http.ResponseWriter
}

func (u *unwrapOnlyWriter) Header() http.Header         { return u.inner.Header() }
func (u *unwrapOnlyWriter) WriteHeader(code int)        { u.inner.WriteHeader(code) }
func (u *unwrapOnlyWriter) Write(b []byte) (int, error) { return u.inner.Write(b) }
func (u *unwrapOnlyWriter) Unwrap() http.ResponseWriter { return u.inner }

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
	assert.True(t, rec2.Flushed)

	// Unwrap()-only outer middleware wrapper flushes via http.ResponseController.
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/stream", nil)
	req3.Header.Set("Idempotency-Key", "k3")
	h2.ServeHTTP(&unwrapOnlyWriter{inner: rec3}, req3)
	assert.True(t, rec3.Flushed)

	// Non-flusher writer does not falsely lock status on Flush().
	nf := &nonFlusherWriter{header: make(http.Header)}
	hNF := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		w.WriteHeader(http.StatusCreated)
	}))
	reqNF := httptest.NewRequest(http.MethodPost, "/nf", nil)
	reqNF.Header.Set("Idempotency-Key", "k-nf")
	hNF.ServeHTTP(nf, reqNF)
	assert.Equal(t, http.StatusCreated, nf.code)
}

func TestDefaultKeyScope(t *testing.T) {
	assert.Empty(t, idempotency.DefaultKeyScope(nil))
	assert.Equal(t, "v2|0:|0:|0:|k", idempotency.BuildStorageKey(nil, nil, "k"))

	r := httptest.NewRequest(http.MethodPost, "/", nil)
	assert.Empty(t, idempotency.DefaultKeyScope(r))

	// X-API-Key fallback when Authorization and Cookie are absent.
	r.Header.Set("X-API-Key", "api-key-1")
	apiKeyScope := idempotency.DefaultKeyScope(r)
	assert.NotEmpty(t, apiKeyScope)

	// HTTP/2 multi-line Cookie headers must all contribute (never collapse on first header).
	rAlice := httptest.NewRequest(http.MethodPost, "/checkout", nil)
	rAlice.Header.Add("Authorization", "   ") // blank Authorization must fall through to Cookie
	rAlice.Header.Add("Cookie", "theme=dark")
	rAlice.Header.Add("Cookie", "session=alice")

	rBob := httptest.NewRequest(http.MethodPost, "/checkout", nil)
	rBob.Header.Add("Authorization", "   ")
	rBob.Header.Add("Cookie", "theme=dark")
	rBob.Header.Add("Cookie", "session=bob")

	aliceScope := idempotency.DefaultKeyScope(rAlice)
	bobScope := idempotency.DefaultKeyScope(rBob)
	assert.NotEmpty(t, aliceScope)
	assert.NotEqual(t, aliceScope, bobScope, "multi-line HTTP/2 Cookie headers must not collide")
	assert.NotEqual(t, apiKeyScope, aliceScope)

	// Authorization overrides Cookie and differs across values.
	r.Header.Set("Cookie", "sid=1")
	cookieScope := idempotency.DefaultKeyScope(r)
	assert.NotEqual(t, apiKeyScope, cookieScope)
	r.Header.Set("Authorization", "Bearer x")
	assert.NotEqual(t, cookieScope, idempotency.DefaultKeyScope(r))
	r.URL = nil
	assert.Contains(t, idempotency.BuildStorageKey(nil, r, "k"), "0:|")
}

func TestMiddleware_EscapedPath_ConflictingKeys_NilStore_And_SensitiveHeaders(t *testing.T) {
	// 1. EscapedPath distinguishes /items/a%2Fb from /items/a/b.
	calls := 0
	h := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("X-Path", r.URL.EscapedPath())
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(r.URL.EscapedPath()))
	}))
	reqEsc := httptest.NewRequest(http.MethodPost, "/items/a/b", nil)
	reqEsc.URL = &url.URL{Path: "/items/a/b", RawPath: "/items/a%2Fb"}
	reqEsc.Header.Set("Idempotency-Key", "esc-k")
	recEsc := httptest.NewRecorder()
	h.ServeHTTP(recEsc, reqEsc)
	assert.Equal(t, http.StatusCreated, recEsc.Code)

	reqRaw := httptest.NewRequest(http.MethodPost, "/items/a/b", nil)
	reqRaw.Header.Set("Idempotency-Key", "esc-k")
	recRaw := httptest.NewRecorder()
	h.ServeHTTP(recRaw, reqRaw)
	assert.Equal(t, 2, calls, "encoded slash path must not collide with unencoded slash path")

	// 2. Conflicting duplicate Idempotency-Key headers fail closed with 400 INVALID_IDEMPOTENCY_KEY,
	//    while blank+valid and identical duplicates succeed.
	reqConflict := httptest.NewRequest(http.MethodPost, "/dup", nil)
	reqConflict.Header.Add("Idempotency-Key", "   ")
	reqConflict.Header.Add("Idempotency-Key", "k-one")
	reqConflict.Header.Add("Idempotency-Key", "k-two")
	recConflict := httptest.NewRecorder()
	h.ServeHTTP(recConflict, reqConflict)
	assert.Equal(t, http.StatusBadRequest, recConflict.Code)
	assert.Contains(t, recConflict.Body.String(), "INVALID_IDEMPOTENCY_KEY")
	assert.Equal(t, "nosniff", recConflict.Header().Get("X-Content-Type-Options"))

	reqIdentical := httptest.NewRequest(http.MethodPost, "/dup", nil)
	reqIdentical.Header.Add("Idempotency-Key", "   ")
	reqIdentical.Header.Add("Idempotency-Key", "k-same")
	reqIdentical.Header.Add("Idempotency-Key", "k-same")
	recIdentical := httptest.NewRecorder()
	h.ServeHTTP(recIdentical, reqIdentical)
	assert.Equal(t, http.StatusCreated, recIdentical.Code)

	// 3. Nil store fails closed with 500 IDEMPOTENCY_STORE_ERROR (never panics).
	hNil := idempotency.Middleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	recNil := post(hNil, "/nil", "k-nil", "", "", "{}")
	assert.Equal(t, http.StatusInternalServerError, recNil.Code)
	assert.Contains(t, recNil.Body.String(), "IDEMPOTENCY_STORE_ERROR")

	// 4. Sensitive headers (Set-Cookie2, Authorization, WWW-Authenticate) are never
	//    stored or replayed; post-WriteHeader mutations are not cached; non-canonical
	//    duplicate headers are preserved; empty 204 body does not call w.Write.
	store := idempotency.NewMemoryStore()
	hSens := idempotency.Middleware(store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty-200" {
			w.Header().Set("X-Implicit", "yes")
			return
		}
		if r.URL.Path == "/no-content" {
			w.Header().Set("X-Deleted", "true")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Set-Cookie", "sid=secret")
		w.Header().Set("Set-Cookie2", "sid2=secret")
		w.Header().Set("Authorization", "Bearer leaked")
		w.Header().Set("WWW-Authenticate", `Digest nonce="one-time"`)
		w.Header()["x-multi"] = []string{"a"}
		w.Header()["X-Multi"] = []string{"b"}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("ok"))
		// Mutating headers after WriteHeader must not affect stored snapshot.
		w.Header().Set("X-After-Commit", "mutated")
	}))

	post(hSens, "/sens", "k-sens", "Bearer u1", "", "{}")
	rep := post(hSens, "/sens", "k-sens", "Bearer u1", "", "{}")
	assert.Equal(t, http.StatusCreated, rep.Code)
	assert.Empty(t, rep.Header().Values("Set-Cookie"))
	assert.Empty(t, rep.Header().Values("Set-Cookie2"))
	assert.Empty(t, rep.Header().Values("Authorization"))
	assert.Empty(t, rep.Header().Values("Www-Authenticate"))
	assert.Empty(t, rep.Header().Get("X-After-Commit"), "post-WriteHeader header mutation must not be cached")
	assert.ElementsMatch(t, []string{"a", "b"}, rep.Header().Values("X-Multi"))

	// Implicit empty 200 captures headers cleanly.
	post(hSens, "/empty-200", "k-empty", "", "", "")
	repEmpty := post(hSens, "/empty-200", "k-empty", "", "", "")
	assert.Equal(t, http.StatusOK, repEmpty.Code)
	assert.Equal(t, "yes", repEmpty.Header().Get("X-Implicit"))

	// 204 No Content replays without writing body bytes.
	post(hSens, "/no-content", "k-204", "", "", "")
	rep204 := post(hSens, "/no-content", "k-204", "", "", "")
	assert.Equal(t, http.StatusNoContent, rep204.Code)
	assert.Empty(t, rep204.Body.Bytes())
	assert.Equal(t, "true", rep204.Header().Get("X-Deleted"))

	// Pre-populated store with non-canonical duplicate keys and sensitive headers filters + merges safely.
	preStore := &mockStore{
		lockFunc: func(_ context.Context, _ string) (bool, *idempotency.Record, error) {
			return true, &idempotency.Record{
				Status: idempotency.StatusCompleted,
				Response: &idempotency.Response{
					StatusCode: http.StatusOK,
					Headers: map[string][]string{
						"set-cookie2":      {"legacy=1"},
						"authorization":    {"Bearer leak"},
						"www-authenticate": {"Basic realm=x"},
						"x-dup":            {"v1"},
						"X-Dup":            {"v2"},
					},
					Body: []byte("replayed"),
				},
			}, nil
		},
	}
	recPre := post(idempotency.Middleware(preStore)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})), "/pre", "k", "", "", "")
	assert.Empty(t, recPre.Header().Values("Set-Cookie2"))
	assert.Empty(t, recPre.Header().Values("Authorization"))
	assert.Empty(t, recPre.Header().Values("Www-Authenticate"))
	assert.ElementsMatch(t, []string{"v1", "v2"}, recPre.Header().Values("X-Dup"))
}

func TestMiddleware_ConcurrentDuplicateRequests_RaceSafe(t *testing.T) {
	var executed atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{})
	h := idempotency.Middleware(idempotency.NewMemoryStore())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if executed.Add(1) == 1 {
			close(started)
		}
		<-gate
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("once"))
	}))

	var wg sync.WaitGroup
	var conflicts atomic.Int32
	var successes atomic.Int32
	wg.Add(1)
	go func() {
		defer wg.Done()
		rec := post(h, "/pay", "race-k", "Bearer alice", "", `{"amt":50}`)
		if rec.Code == http.StatusCreated {
			successes.Add(1)
		}
	}()
	<-started
	var dupWG sync.WaitGroup
	for range 8 {
		dupWG.Add(1)
		go func() {
			defer dupWG.Done()
			rec := post(h, "/pay", "race-k", "Bearer alice", "", `{"amt":50}`)
			if rec.Code == http.StatusConflict {
				conflicts.Add(1)
			}
		}()
	}
	dupWG.Wait()
	close(gate)
	wg.Wait()
	assert.Equal(t, int32(1), executed.Load())
	assert.Equal(t, int32(1), successes.Load())
	assert.Equal(t, int32(8), conflicts.Load())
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
