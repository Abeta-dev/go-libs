// SPDX-License-Identifier: MIT

package idempotency_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

	// Corrupt/incomplete store records (nil record, completed without response,
	// or unknown status) MUST fail closed with 500 IDEMPOTENCY_STORE_ERROR and
	// NEVER fall through to double-execute the handler.
	corruptCases := []struct {
		name string
		rec  *idempotency.Record
	}{
		{name: "exists_with_nil_record", rec: nil},
		{name: "completed_with_nil_response", rec: &idempotency.Record{Status: idempotency.StatusCompleted, Response: nil}},
		{name: "unknown_status", rec: &idempotency.Record{Status: idempotency.Status("CORRUPT")}},
	}
	for _, tc := range corruptCases {
		t.Run(tc.name, func(t *testing.T) {
			executed := 0
			mockCorrupt := &mockStore{
				lockFunc: func(_ context.Context, _ string) (bool, *idempotency.Record, error) {
					return true, tc.rec, nil
				},
			}
			recCorrupt := httptest.NewRecorder()
			idempotency.Middleware(mockCorrupt)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				executed++
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(recCorrupt, req)
			assert.Equal(t, http.StatusInternalServerError, recCorrupt.Code)
			assert.Contains(t, recCorrupt.Body.String(), "IDEMPOTENCY_STORE_ERROR")
			assert.Equal(t, 0, executed, "corrupt existing record must never fall through to double-execute handler")
		})
	}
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

func TestMiddleware_DetachedCleanupContext_SaveFailureUnlock_And_LongScopedKeyHash(t *testing.T) {
	t.Run("canceled_request_context_still_saves_and_unlocks_with_bounded_context", func(t *testing.T) {
		var saveCtxErr error
		var saveHasDeadline bool
		var unlockCtxErr error
		var unlockHasDeadline bool

		mock := &mockStore{
			saveFunc: func(ctx context.Context, _ string, _ idempotency.Response) error {
				saveCtxErr = ctx.Err()
				_, saveHasDeadline = ctx.Deadline()
				return nil
			},
			unlockFunc: func(ctx context.Context, _ string) error {
				unlockCtxErr = ctx.Err()
				_, unlockHasDeadline = ctx.Deadline()
				return nil
			},
		}

		// 1. Save path after client disconnect (canceled r.Context)
		mw := idempotency.Middleware(mock)
		ctx1, cancel1 := context.WithCancel(context.Background())
		req1 := httptest.NewRequest(http.MethodPost, "/pay", nil).WithContext(ctx1)
		req1.Header.Set("Idempotency-Key", "k-save")
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			cancel1()
			w.WriteHeader(http.StatusCreated)
		})).ServeHTTP(httptest.NewRecorder(), req1)
		assert.NoError(t, saveCtxErr)
		assert.True(t, saveHasDeadline)

		// 2. Panic unlock path after client disconnect
		ctx2, cancel2 := context.WithCancel(context.Background())
		req2 := httptest.NewRequest(http.MethodPost, "/pay", nil).WithContext(ctx2)
		req2.Header.Set("Idempotency-Key", "k-panic")
		assert.Panics(t, func() {
			mw(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				cancel2()
				panic("boom-after-cancel")
			})).ServeHTTP(httptest.NewRecorder(), req2)
		})
		assert.NoError(t, unlockCtxErr)
		assert.True(t, unlockHasDeadline)
	})

	t.Run("failed_save_releases_lock_instead_of_stranding_409", func(t *testing.T) {
		unlockedKey := ""
		mock := &mockStore{
			saveFunc: func(_ context.Context, _ string, _ idempotency.Response) error {
				return errors.New("db write timeout")
			},
			unlockFunc: func(ctx context.Context, key string) error {
				assert.NoError(t, ctx.Err())
				unlockedKey = key
				return nil
			},
		}

		mw := idempotency.Middleware(mock)
		req := httptest.NewRequest(http.MethodPost, "/orders", nil)
		req.Header.Set("Idempotency-Key", "save-fail-key")
		rec := httptest.NewRecorder()
		mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("ok"))
		})).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusCreated, rec.Code)
		assert.Equal(t, idempotency.BuildStorageKey(nil, req, "save-fail-key"), unlockedKey)
		assert.True(t, strings.HasSuffix(unlockedKey, "save-fail-key"))
	})

	t.Run("oversized_scoped_key_deterministically_hashes_within_255_bytes", func(t *testing.T) {
		var lockedKeys []string
		mem := idempotency.NewMemoryStore()
		spy := &mockStore{
			lockFunc: func(ctx context.Context, key string) (bool, *idempotency.Record, error) {
				lockedKeys = append(lockedKeys, key)
				return mem.Lock(ctx, key)
			},
			saveFunc:   mem.Save,
			unlockFunc: mem.Unlock,
			deleteFunc: mem.Delete,
		}

		mw := idempotency.Middleware(spy, idempotency.WithKeyScope(func(r *http.Request) string {
			return r.Header.Get("X-Tenant") + ":" + strings.Repeat("segment/", 40)
		}))

		calls := 0
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("tenant=" + r.Header.Get("X-Tenant")))
		}))

		req1 := httptest.NewRequest(http.MethodPost, "/charges", nil)
		req1.Header.Set("X-Tenant", "tenant-alpha")
		req1.Header.Set("Idempotency-Key", strings.Repeat("k", 64))
		rec1 := httptest.NewRecorder()
		h.ServeHTTP(rec1, req1)
		assert.Equal(t, http.StatusCreated, rec1.Code)
		require.Len(t, lockedKeys, 1)
		assert.LessOrEqual(t, len(lockedKeys[0]), 255)
		assert.True(t, strings.HasPrefix(lockedKeys[0], "sha256:"))
		assert.Len(t, lockedKeys[0], 71)

		// Identical tenant + key replays deterministically
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req1)
		assert.Equal(t, "HIT - Idempotency", rec2.Header().Get("X-Cache-Lookup"))
		assert.Equal(t, 1, calls)

		// Distinct tenant with identical long raw key produces distinct hash
		reqOther := httptest.NewRequest(http.MethodPost, "/charges", nil)
		reqOther.Header.Set("X-Tenant", "tenant-beta")
		reqOther.Header.Set("Idempotency-Key", strings.Repeat("k", 64))
		recOther := httptest.NewRecorder()
		h.ServeHTTP(recOther, reqOther)
		assert.Equal(t, "tenant=tenant-beta", recOther.Body.String())
		assert.Equal(t, 2, calls)
		assert.NotEqual(t, lockedKeys[0], lockedKeys[2])
	})

	t.Run("oversized_unscoped_key_hashes_with_distinct_domain_from_scoped", func(t *testing.T) {
		var unscopedKey, scopedKey string
		mem := idempotency.NewMemoryStore()
		spyUnscoped := &mockStore{
			lockFunc: func(ctx context.Context, key string) (bool, *idempotency.Record, error) {
				unscopedKey = key
				return mem.Lock(ctx, key)
			},
			saveFunc:   mem.Save,
			unlockFunc: mem.Unlock,
			deleteFunc: mem.Delete,
		}
		spyScoped := &mockStore{
			lockFunc: func(ctx context.Context, key string) (bool, *idempotency.Record, error) {
				scopedKey = key
				return false, nil, nil
			},
		}

		longRaw := strings.Repeat("x", 300)
		calls := 0
		hUnscoped := idempotency.Middleware(spyUnscoped)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("unscoped-ok"))
		}))

		req1 := httptest.NewRequest(http.MethodPost, "/orders", nil)
		req1.Header.Set("Idempotency-Key", longRaw)
		rec1 := httptest.NewRecorder()
		hUnscoped.ServeHTTP(rec1, req1)
		assert.Equal(t, http.StatusCreated, rec1.Code)
		assert.LessOrEqual(t, len(unscopedKey), 255)
		assert.True(t, strings.HasPrefix(unscopedKey, "sha256:"))
		assert.Len(t, unscopedKey, 71)

		// Replay hits cached response deterministically
		rec2 := httptest.NewRecorder()
		hUnscoped.ServeHTTP(rec2, req1)
		assert.Equal(t, "HIT - Idempotency", rec2.Header().Get("X-Cache-Lookup"))
		assert.Equal(t, "unscoped-ok", rec2.Body.String())
		assert.Equal(t, 1, calls)

		// A non-empty principal scope with the same raw value hashes to a different key
		hScoped := idempotency.Middleware(spyScoped, idempotency.WithKeyScope(func(*http.Request) string { return "user-1" }))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		)
		hScoped.ServeHTTP(httptest.NewRecorder(), req1)
		assert.NotEqual(t, unscopedKey, scopedKey)
	})

	t.Run("interim_1xx_status_forwarded_without_locking_final_status", func(t *testing.T) {
		store := idempotency.NewMemoryStore()
		mw := idempotency.Middleware(store)

		// Custom writer that records all WriteHeader calls (unlike httptest.ResponseRecorder which latches first code).
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("after-103"))
		}))

		req := httptest.NewRequest(http.MethodPost, "/early-hints", nil)
		req.Header.Set("Idempotency-Key", "k-103")
		spyW := &multiStatusRecorder{header: make(http.Header)}
		h.ServeHTTP(spyW, req)
		assert.Equal(t, []int{http.StatusEarlyHints, http.StatusCreated}, spyW.codes)

		// Replay serves final 201 Created, NOT 103 Early Hints!
		recReplay := httptest.NewRecorder()
		h.ServeHTTP(recReplay, req)
		assert.Equal(t, http.StatusCreated, recReplay.Code)
		assert.Equal(t, "after-103", recReplay.Body.String())
		assert.Equal(t, "HIT - Idempotency", recReplay.Header().Get("X-Cache-Lookup"))

		// 101 Switching Protocols IS terminal and locks headerWritten.
		h101 := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
			w.WriteHeader(http.StatusOK) // ignored because 101 committed headers
		}))
		req101 := httptest.NewRequest(http.MethodPost, "/upgrade", nil)
		req101.Header.Set("Idempotency-Key", "k-101")
		spy101 := &multiStatusRecorder{header: make(http.Header)}
		h101.ServeHTTP(spy101, req101)
		assert.Equal(t, []int{http.StatusSwitchingProtocols}, spy101.codes)
	})

	t.Run("replay_filters_hop_by_hop_preserves_request_id_and_avoids_header_duplication", func(t *testing.T) {
		store := idempotency.NewMemoryStore()
		mw := idempotency.Middleware(store)

		// Simulate outer middleware (requestid + securityheaders)
		outer := func(reqID string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-Id", reqID)
				w.Header().Set("X-Content-Type-Options", "nosniff")
				next.ServeHTTP(w, r)
			})
		}

		inner := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-App", "created")
			w.Header().Add("Set-Cookie", "a=1")
			w.Header().Add("Set-Cookie", "b=2")
			w.Header().Set("Connection", "keep-alive, X-Custom-Hop")
			w.Header().Set("Keep-Alive", "timeout=5")
			w.Header().Set("Transfer-Encoding", "chunked")
			w.Header().Set("Upgrade", "h2c")
			w.Header().Set("Proxy-Authenticate", "Basic")
			w.Header().Set("Proxy-Authorization", "Basic secret")
			w.Header().Set("Te", "trailers")
			w.Header().Set("Trailer", "Expires")
			w.Header().Set("X-Custom-Hop", "drop-me")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))

		req1 := httptest.NewRequest(http.MethodPost, "/orders", nil)
		req1.Header.Set("Idempotency-Key", "hdr-key-1")
		rec1 := httptest.NewRecorder()
		outer("req-id-1", inner).ServeHTTP(rec1, req1)
		assert.Equal(t, http.StatusCreated, rec1.Code)

		// Replay under Request #2 with its own X-Request-Id and outer headers
		req2 := httptest.NewRequest(http.MethodPost, "/orders", nil)
		req2.Header.Set("Idempotency-Key", "hdr-key-1")
		rec2 := httptest.NewRecorder()
		outer("req-id-2", inner).ServeHTTP(rec2, req2)

		assert.Equal(t, http.StatusCreated, rec2.Code)
		assert.Equal(t, []string{"req-id-2"}, rec2.Header().Values("X-Request-Id"), "must preserve Request #2's X-Request-Id")
		assert.Equal(t, []string{"nosniff"}, rec2.Header().Values("X-Content-Type-Options"), "must not duplicate outer headers")
		assert.Equal(t, "created", rec2.Header().Get("X-App"))
		assert.Empty(t, rec2.Header().Values("Set-Cookie"), "session cookies must never be replayed")
		for _, forbidden := range []string{
			"Connection", "Keep-Alive", "Transfer-Encoding", "Upgrade",
			"Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "X-Custom-Hop",
		} {
			assert.Empty(t, rec2.Header().Values(forbidden), "hop-by-hop header %s must be filtered on replay", forbidden)
		}

		// Defense-in-depth: pre-existing stored record containing hop-by-hop + X-Request-Id is also filtered on replay
		prePopulated := &mockStore{
			lockFunc: func(_ context.Context, _ string) (bool, *idempotency.Record, error) {
				return true, &idempotency.Record{
					Status: idempotency.StatusCompleted,
					Response: &idempotency.Response{
						StatusCode: http.StatusOK,
						Headers: map[string][]string{
							"X-Request-Id":      {"leaked-req-1"},
							"Connection":        {"X-Legacy-Hop"},
							"X-Legacy-Hop":      {"secret-hop"},
							"Transfer-Encoding": {"chunked"},
							"X-Safe":            {"kept"},
						},
						Body: []byte("replayed"),
					},
				}, nil
			},
		}
		recLegacy := httptest.NewRecorder()
		outer("req-id-fresh", idempotency.Middleware(prePopulated)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("handler must not run on cached replay")
		}))).ServeHTTP(recLegacy, req2)
		assert.Equal(t, []string{"req-id-fresh"}, recLegacy.Header().Values("X-Request-Id"))
		assert.Empty(t, recLegacy.Header().Values("X-Legacy-Hop"))
		assert.Empty(t, recLegacy.Header().Values("Transfer-Encoding"))
		assert.Equal(t, "kept", recLegacy.Header().Get("X-Safe"))
	})
}

type multiStatusRecorder struct {
	header http.Header
	codes  []int
}

func (m *multiStatusRecorder) Header() http.Header         { return m.header }
func (m *multiStatusRecorder) WriteHeader(statusCode int)  { m.codes = append(m.codes, statusCode) }
func (m *multiStatusRecorder) Write(b []byte) (int, error) { return len(b), nil }
