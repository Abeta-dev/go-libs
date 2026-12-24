// SPDX-License-Identifier: MIT

package ginmw_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abeta-dev/go-libs/ginmw"
	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ginPost(r *gin.Engine, key, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/checkout", strings.NewReader("{}"))
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("Authorization", auth)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// Regression for review finding 2 (ginmw copy): Bob reusing Alice's key must
// not receive Alice's response or session cookie.
func TestGinIdempotency_KeysAreScopedPerCaller(t *testing.T) {
	calls := 0
	r := gin.New()
	r.Use(ginmw.Idempotency(idempotency.NewMemoryStore()))
	r.POST("/checkout", func(c *gin.Context) {
		calls++
		c.SetCookie("session", "for-"+c.GetHeader("Authorization"), 0, "/", "", true, true)
		c.String(http.StatusCreated, "data of %s", c.GetHeader("Authorization"))
	})

	ginPost(r, "shared", "alice")
	bob := ginPost(r, "shared", "bob")
	assert.Equal(t, 2, calls)
	assert.Equal(t, "data of bob", bob.Body.String())

	again := ginPost(r, "shared", "alice")
	assert.Equal(t, 2, calls)
	assert.Equal(t, "data of alice", again.Body.String())
	assert.Empty(t, again.Header().Values("Set-Cookie"), "Set-Cookie must never be replayed")
}

type ctxCapturingStore struct {
	*idempotency.MemoryStore
	saveCtxErr error
	saved      bool
}

func (s *ctxCapturingStore) Save(ctx context.Context, key string, resp idempotency.Response) error {
	s.saved = true
	s.saveCtxErr = ctx.Err()
	return s.MemoryStore.Save(ctx, key, resp)
}

// Regression for review finding 6: a client disconnect during the handler must
// not leave the key locked forever.
func TestGinIdempotency_ClientDisconnectStillSaves(t *testing.T) {
	store := &ctxCapturingStore{MemoryStore: idempotency.NewMemoryStore()}
	ctx, cancel := context.WithCancel(context.Background())
	r := gin.New()
	r.Use(ginmw.Idempotency(store))
	r.POST("/checkout", func(c *gin.Context) {
		cancel() // client goes away mid-request
		c.String(http.StatusCreated, "done")
	})

	req := httptest.NewRequest(http.MethodPost, "/checkout", nil).WithContext(ctx)
	req.Header.Set("Idempotency-Key", "k")
	r.ServeHTTP(httptest.NewRecorder(), req)
	require.True(t, store.saved)
	assert.NoError(t, store.saveCtxErr, "cleanup must use a context detached from the request")

	retry := httptest.NewRequest(http.MethodPost, "/checkout", nil)
	retry.Header.Set("Idempotency-Key", "k")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, retry)
	assert.Equal(t, http.StatusCreated, w.Code, "retry must replay, not get 409")
	assert.Equal(t, "done", w.Body.String())
}

// Status set via gin's WriteHeaderNow (AbortWithStatus) is captured correctly.
func TestGinIdempotency_AbortWithStatusIsCaptured(t *testing.T) {
	calls := 0
	r := gin.New()
	r.Use(ginmw.Idempotency(idempotency.NewMemoryStore(), idempotency.WithIgnoredMethods(http.MethodGet)))
	r.POST("/checkout", func(c *gin.Context) {
		calls++
		c.AbortWithStatus(http.StatusAccepted)
	})
	r.GET("/checkout", func(c *gin.Context) { c.Status(http.StatusOK) })

	first := ginPost(r, "k", "alice")
	second := ginPost(r, "k", "alice")
	assert.Equal(t, http.StatusAccepted, first.Code)
	assert.Equal(t, http.StatusAccepted, second.Code)
	assert.Equal(t, 1, calls)

	// Ignored methods pass straight through.
	req := httptest.NewRequest(http.MethodGet, "/checkout", nil)
	req.Header.Set("Idempotency-Key", "k")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// Regression for ginNetWriter lazy status updates, Flush/Unwrap, 1xx interim
// statuses, empty 204 replays, 422 mismatch, 413 body limit, and nil store.
func TestGinIdempotency_LazyStatusFlush1xxEmptyReplayAndErrors(t *testing.T) {
	// 1. c.Status(201) followed by c.AbortWithStatusJSON(500, ...) must NOT be
	//    cached as 201 and must unlock the key for retry.
	calls := 0
	r := gin.New()
	r.Use(ginmw.Idempotency(idempotency.NewMemoryStore(), idempotency.WithMaxFingerprintBytes(16)))
	r.POST("/lazy-err", func(c *gin.Context) {
		calls++
		if calls == 1 {
			c.Status(http.StatusCreated)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "boom"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"ok": true})
	})
	r.POST("/no-content", func(c *gin.Context) {
		calls++
		c.Status(http.StatusNoContent)
	})
	r.POST("/flush-1xx", func(c *gin.Context) {
		c.Writer.WriteHeader(http.StatusEarlyHints)
		c.Status(http.StatusCreated)
		c.Writer.Flush()
		u, ok := c.Writer.(interface{ Unwrap() http.ResponseWriter })
		assert.True(t, ok && u.Unwrap() != nil)
		_, _ = c.Writer.Write([]byte("flushed"))
	})

	req1 := httptest.NewRequest(http.MethodPost, "/lazy-err", strings.NewReader(`{"a":1}`))
	req1.Header.Set("Idempotency-Key", "lazy-k")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	assert.Equal(t, http.StatusInternalServerError, w1.Code)

	// Retry succeeds because 500 unlocked the key.
	req2 := httptest.NewRequest(http.MethodPost, "/lazy-err", strings.NewReader(`{"a":1}`))
	req2.Header.Set("Idempotency-Key", "lazy-k")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusCreated, w2.Code)
	assert.Equal(t, 2, calls)

	// Mismatched body on same key returns 422 + nosniff.
	reqMismatch := httptest.NewRequest(http.MethodPost, "/lazy-err", strings.NewReader(`{"a":2}`))
	reqMismatch.Header.Set("Idempotency-Key", "lazy-k")
	wMismatch := httptest.NewRecorder()
	r.ServeHTTP(wMismatch, reqMismatch)
	assert.Equal(t, http.StatusUnprocessableEntity, wMismatch.Code)
	assert.Equal(t, "nosniff", wMismatch.Header().Get("X-Content-Type-Options"))

	// Body > MaxFingerprintBytes returns 413.
	reqBig := httptest.NewRequest(http.MethodPost, "/lazy-err", strings.NewReader(strings.Repeat("a", 32)))
	reqBig.Header.Set("Idempotency-Key", "big-k")
	wBig := httptest.NewRecorder()
	r.ServeHTTP(wBig, reqBig)
	assert.Equal(t, http.StatusRequestEntityTooLarge, wBig.Code)

	// Empty 204 response is captured and replayed cleanly.
	req204a := httptest.NewRequest(http.MethodPost, "/no-content", nil)
	req204a.Header.Set("Idempotency-Key", "k-204")
	w204a := httptest.NewRecorder()
	r.ServeHTTP(w204a, req204a)
	assert.Equal(t, http.StatusNoContent, w204a.Code)

	req204b := httptest.NewRequest(http.MethodPost, "/no-content", nil)
	req204b.Header.Set("Idempotency-Key", "k-204")
	w204b := httptest.NewRecorder()
	r.ServeHTTP(w204b, req204b)
	assert.Equal(t, http.StatusNoContent, w204b.Code)
	assert.Equal(t, "HIT - Idempotency", w204b.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, 3, calls)

	// 103 Early Hints + Flush + Unwrap.
	reqFlush := httptest.NewRequest(http.MethodPost, "/flush-1xx", nil)
	reqFlush.Header.Set("Idempotency-Key", "k-flush")
	wFlush := httptest.NewRecorder()
	r.ServeHTTP(wFlush, reqFlush)
	assert.True(t, wFlush.Flushed)
	assert.Equal(t, "flushed", wFlush.Body.String())

	// Nil store fails closed with 500 instead of panicking.
	rNil := gin.New()
	rNil.Use(ginmw.Idempotency(nil))
	rNil.POST("/nil", func(c *gin.Context) { c.Status(http.StatusOK) })
	reqNil := httptest.NewRequest(http.MethodPost, "/nil", nil)
	reqNil.Header.Set("Idempotency-Key", "k-nil")
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, reqNil)
	assert.Equal(t, http.StatusInternalServerError, wNil.Code)
}
