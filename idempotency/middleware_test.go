// SPDX-License-Identifier: MIT

package idempotency_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockStore struct {
	lockFunc   func(ctx context.Context, key string) (bool, *idempotency.Record, error)
	saveFunc   func(ctx context.Context, key string, response idempotency.Response) error
	unlockFunc func(ctx context.Context, key string) error
	deleteFunc func(ctx context.Context, key string) error
}

func (m *mockStore) Lock(ctx context.Context, key string) (bool, *idempotency.Record, error) {
	if m.lockFunc != nil {
		return m.lockFunc(ctx, key)
	}
	return false, nil, nil
}

func (m *mockStore) Save(ctx context.Context, key string, response idempotency.Response) error {
	if m.saveFunc != nil {
		return m.saveFunc(ctx, key, response)
	}
	return nil
}

func (m *mockStore) Unlock(ctx context.Context, key string) error {
	if m.unlockFunc != nil {
		return m.unlockFunc(ctx, key)
	}
	return nil
}

func (m *mockStore) Delete(ctx context.Context, key string) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, key)
	}
	return nil
}

func TestMiddleware_SafeMethods_Bypass(t *testing.T) {
	store := idempotency.NewMemoryStore()
	mw := idempotency.Middleware(store)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("safe-response"))
	}))

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		req := httptest.NewRequest(method, "/resource", nil)
		req.Header.Set("Idempotency-Key", "test-key")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		if method != http.MethodHead {
			assert.Equal(t, "safe-response", rec.Body.String())
		}
	}
}

func TestMiddleware_MissingHeader(t *testing.T) {
	t.Run("not enforced passes through", func(t *testing.T) {
		store := idempotency.NewMemoryStore()
		mw := idempotency.Middleware(store)

		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("created"))
		}))

		req := httptest.NewRequest(http.MethodPost, "/resource", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusCreated, rec.Code)
		assert.Equal(t, "created", rec.Body.String())
	})

	t.Run("enforced returns 400 Bad Request", func(t *testing.T) {
		store := idempotency.NewMemoryStore()
		mw := idempotency.Middleware(store, idempotency.WithEnforceHeader(true))

		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodPost, "/resource", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "missing idempotency key")
	})
}

func TestMiddleware_Lifecycle_SuccessAndReplay(t *testing.T) {
	store := idempotency.NewMemoryStore()
	mw := idempotency.Middleware(store)

	execCount := 0
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		execCount++
		w.Header().Set("X-Custom-Header", "custom-value")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"order_id":"12345"}`))
	}))

	// Request 1: Fresh execution
	req1 := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req1.Header.Set("Idempotency-Key", "order-key-1")
	rec1 := httptest.NewRecorder()

	handler.ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusCreated, rec1.Code)
	assert.Equal(t, "custom-value", rec1.Header().Get("X-Custom-Header"))
	assert.Equal(t, `{"order_id":"12345"}`, rec1.Body.String())
	assert.Equal(t, 1, execCount)

	// Request 2: Replay of completed idempotent request
	req2 := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req2.Header.Set("Idempotency-Key", "order-key-1")
	rec2 := httptest.NewRecorder()

	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusCreated, rec2.Code)
	assert.Equal(t, "custom-value", rec2.Header().Get("X-Custom-Header"))
	assert.Equal(t, "HIT - Idempotency", rec2.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, `{"order_id":"12345"}`, rec2.Body.String())
	assert.Equal(t, 1, execCount, "handler must not execute twice for same idempotency key")
}

func TestMiddleware_Conflict_InProgress(t *testing.T) {
	mock := &mockStore{
		lockFunc: func(ctx context.Context, key string) (bool, *idempotency.Record, error) {
			return true, &idempotency.Record{Status: idempotency.StatusInProgress}, nil
		},
	}

	mw := idempotency.Middleware(mock)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req.Header.Set("Idempotency-Key", "in-progress-key")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "idempotent operation already in progress")

	// Completed record with nil response falls through safely without panic
	mockNilResp := &mockStore{
		lockFunc: func(ctx context.Context, key string) (bool, *idempotency.Record, error) {
			return true, &idempotency.Record{Status: idempotency.StatusCompleted, Response: nil}, nil
		},
	}
	recFallthrough := httptest.NewRecorder()
	idempotency.Middleware(mockNilResp)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fallthrough"))
	})).ServeHTTP(recFallthrough, req)
	assert.Equal(t, http.StatusOK, recFallthrough.Code)
	assert.Equal(t, "fallthrough", recFallthrough.Body.String())
}

func TestMiddleware_StoreError(t *testing.T) {
	mock := &mockStore{
		lockFunc: func(ctx context.Context, key string) (bool, *idempotency.Record, error) {
			return false, nil, errors.New("redis/db down")
		},
	}

	mw := idempotency.Middleware(mock)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req.Header.Set("Idempotency-Key", "err-key")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "idempotency store error")
}

func TestMiddleware_ServerError_UnlocksKey(t *testing.T) {
	unlockCalled := false
	store := idempotency.NewMemoryStore()

	mw := idempotency.Middleware(store)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("db connection lost"))
	}))

	req := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req.Header.Set("Idempotency-Key", "retryable-fail-key")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	// Since 500 unlocks the key, a subsequent request must be allowed to acquire lock again
	exists, record, err := store.Lock(context.Background(), "retryable-fail-key")
	require.NoError(t, err)
	assert.False(t, exists, "key should be unlocked after 5xx error")
	assert.Nil(t, record)
	_ = unlockCalled
}

func TestMiddleware_Panic_UnlocksKey(t *testing.T) {
	store := idempotency.NewMemoryStore()
	mw := idempotency.Middleware(store)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("unhandled crash")
	}))

	req := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req.Header.Set("Idempotency-Key", "panic-key")
	rec := httptest.NewRecorder()

	assert.Panics(t, func() {
		handler.ServeHTTP(rec, req)
	})

	// Key must be unlocked so retry can occur
	exists, _, err := store.Lock(context.Background(), "panic-key")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestMiddleware_CustomOptions(t *testing.T) {
	store := idempotency.NewMemoryStore()
	mw := idempotency.Middleware(
		store,
		idempotency.WithHeaderName("X-Custom-Idempotency"),
		idempotency.WithIgnoredMethods(http.MethodPatch),
		idempotency.WithStatusCodeMatcher(func(code int) bool {
			return code == http.StatusCreated
		}),
	)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok-not-created"))
	}))

	// PATCH is in ignored methods
	req := httptest.NewRequest(http.MethodPatch, "/orders", nil)
	req.Header.Set("X-Custom-Idempotency", "custom-key")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// POST with custom header, returns 200 which is not cached per custom matcher
	req2 := httptest.NewRequest(http.MethodPost, "/orders", nil)
	req2.Header.Set("X-Custom-Idempotency", "custom-key")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
}

func TestMiddleware_KeyScope_TenantIsolation_And_CollisionSafety(t *testing.T) {
	store := idempotency.NewMemoryStore()
	mw := idempotency.Middleware(
		store,
		nil,
		idempotency.WithKeyScope(nil),
		idempotency.WithKeyScope(func(r *http.Request) string {
			return r.Header.Get("X-Tenant-ID") + ":" + r.Method + ":" + r.URL.Path
		}),
	)

	calls := 0
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("tenant=" + r.Header.Get("X-Tenant-ID")))
	}))

	// Tenant A executes with key "k1"
	reqA := httptest.NewRequest(http.MethodPost, "/charges", nil)
	reqA.Header.Set("X-Tenant-ID", "tenant-a")
	reqA.Header.Set("Idempotency-Key", "k1")
	recA := httptest.NewRecorder()
	handler.ServeHTTP(recA, reqA)
	assert.Equal(t, http.StatusOK, recA.Code)
	assert.Equal(t, "tenant=tenant-a", recA.Body.String())
	assert.Equal(t, 1, calls)

	// Tenant B with the SAME Idempotency-Key "k1" MUST NOT replay Tenant A's response!
	reqB := httptest.NewRequest(http.MethodPost, "/charges", nil)
	reqB.Header.Set("X-Tenant-ID", "tenant-b")
	reqB.Header.Set("Idempotency-Key", "k1")
	recB := httptest.NewRecorder()
	handler.ServeHTTP(recB, reqB)
	assert.Equal(t, http.StatusOK, recB.Code)
	assert.Equal(t, "tenant=tenant-b", recB.Body.String())
	assert.Empty(t, recB.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, 2, calls)

	// Tenant A replay hits Tenant A's cached response
	reqAReplay := httptest.NewRequest(http.MethodPost, "/charges", nil)
	reqAReplay.Header.Set("X-Tenant-ID", "tenant-a")
	reqAReplay.Header.Set("Idempotency-Key", "k1")
	recAReplay := httptest.NewRecorder()
	handler.ServeHTTP(recAReplay, reqAReplay)
	assert.Equal(t, "tenant=tenant-a", recAReplay.Body.String())
	assert.Equal(t, "HIT - Idempotency", recAReplay.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, 2, calls)

	// Delimiter collision attack: scope="a" + key="b:c" vs scope="a:b" + key="c"
	store2 := idempotency.NewMemoryStore()
	mw2 := idempotency.Middleware(store2, idempotency.WithKeyScope(func(r *http.Request) string {
		return r.Header.Get("X-Scope")
	}))
	calls2 := 0
	h2 := mw2(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls2++
		_, _ = w.Write([]byte(r.Header.Get("X-Scope") + "|" + r.Header.Get("Idempotency-Key")))
	}))

	r1 := httptest.NewRequest(http.MethodPost, "/x", nil)
	r1.Header.Set("X-Scope", "a")
	r1.Header.Set("Idempotency-Key", "b:c")
	w1 := httptest.NewRecorder()
	h2.ServeHTTP(w1, r1)

	r2 := httptest.NewRequest(http.MethodPost, "/x", nil)
	r2.Header.Set("X-Scope", "a:b")
	r2.Header.Set("Idempotency-Key", "c")
	w2 := httptest.NewRecorder()
	h2.ServeHTTP(w2, r2)

	assert.Equal(t, 2, calls2, "length-prefixed framing must prevent delimiter collisions")
	assert.Equal(t, "a:b|c", w2.Body.String())
}

func TestMiddleware_MaxResponseBytes_HeaderWritten_And_Unwrap(t *testing.T) {
	store := idempotency.NewMemoryStore()
	mw := idempotency.Middleware(
		store,
		idempotency.WithMaxResponseBytes(0),
		idempotency.WithMaxResponseBytes(10),
	)

	execCount := 0
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		execCount++
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusAccepted) // duplicate WriteHeader ignored
		if r.URL.Path == "/large" {
			_, _ = w.Write([]byte("0123456789-overflow"))
		} else {
			_, _ = w.Write([]byte("small"))
		}
		// Verify ResponseController Unwrap works through responseRecorder
		rc := http.NewResponseController(w)
		require.NoError(t, rc.Flush())
	}))

	// Small response (<= 10 bytes) is cached and replayed
	reqSmall := httptest.NewRequest(http.MethodPost, "/small", nil)
	reqSmall.Header.Set("Idempotency-Key", "small-key")
	recSmall1 := httptest.NewRecorder()
	handler.ServeHTTP(recSmall1, reqSmall)
	assert.Equal(t, http.StatusCreated, recSmall1.Code)
	assert.Equal(t, "small", recSmall1.Body.String())

	recSmall2 := httptest.NewRecorder()
	handler.ServeHTTP(recSmall2, reqSmall)
	assert.Equal(t, "HIT - Idempotency", recSmall2.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, 1, execCount)

	// Large response (> 10 bytes) streams fully to client, does NOT cache truncated body, and unlocks key
	reqLarge := httptest.NewRequest(http.MethodPost, "/large", nil)
	reqLarge.Header.Set("Idempotency-Key", "large-key")
	recLarge1 := httptest.NewRecorder()
	handler.ServeHTTP(recLarge1, reqLarge)
	assert.Equal(t, http.StatusCreated, recLarge1.Code)
	assert.Equal(t, "0123456789-overflow", recLarge1.Body.String())
	assert.Equal(t, 2, execCount)

	// Because lock was released on overflow, a retry executes cleanly rather than 409 or truncated replay
	recLarge2 := httptest.NewRecorder()
	handler.ServeHTTP(recLarge2, reqLarge)
	assert.Equal(t, http.StatusCreated, recLarge2.Code)
	assert.Equal(t, "0123456789-overflow", recLarge2.Body.String())
	assert.Empty(t, recLarge2.Header().Get("X-Cache-Lookup"))
	assert.Equal(t, 3, execCount)
}
