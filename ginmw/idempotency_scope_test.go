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
