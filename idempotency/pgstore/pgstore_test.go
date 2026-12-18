// SPDX-License-Identifier: MIT

package pgstore_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/abeta-dev/go-libs/idempotency/pgstore"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockRow struct {
	scanFunc func(dest ...any) error
}

func (m *mockRow) Scan(dest ...any) error {
	if m.scanFunc != nil {
		return m.scanFunc(dest...)
	}
	return nil
}

type mockDBTX struct {
	execFunc     func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	queryRowFunc func(ctx context.Context, sql string, args ...any) pgx.Row
}

func (m *mockDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	if m.execFunc != nil {
		return m.execFunc(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("INSERT 1"), nil
}

func (m *mockDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFunc != nil {
		return m.queryRowFunc(ctx, sql, args...)
	}
	return &mockRow{}
}

func TestNew_Validation(t *testing.T) {
	t.Run("nil DBTX returns error", func(t *testing.T) {
		store, err := pgstore.New(nil)
		assert.Error(t, err)
		assert.Nil(t, store)
	})

	t.Run("invalid table name returns error", func(t *testing.T) {
		store, err := pgstore.New(&mockDBTX{}, pgstore.WithTableName("table; DROP TABLE users;--"))
		assert.Error(t, err)
		assert.Nil(t, store)
	})

	t.Run("valid configuration succeeds", func(t *testing.T) {
		fixed := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
		store, err := pgstore.New(
			&mockDBTX{},
			nil,
			pgstore.WithTableName("custom_idempotency_keys"),
			pgstore.WithLockTTL(0),
			pgstore.WithLockTTL(45*time.Second),
			pgstore.WithResponseTTL(0),
			pgstore.WithResponseTTL(12*time.Hour),
			pgstore.WithNowFunc(nil),
			pgstore.WithNowFunc(func() time.Time { return fixed }),
		)
		require.NoError(t, err)
		assert.NotNil(t, store)
		assert.Contains(t, pgstore.SchemaDDL, pgstore.DefaultTableName)
	})
}

func TestStore_Lock_NewKeyAndErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("new key acquired", func(t *testing.T) {
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, arguments ...any) (pgconn.CommandTag, error) {
				assert.Equal(t, "test-key-1", arguments[0])
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "test-key-1")
		require.NoError(t, err)
		assert.False(t, exists)
		assert.Nil(t, record)
	})

	t.Run("empty key rejected", func(t *testing.T) {
		store, err := pgstore.New(&mockDBTX{})
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "")
		assert.Error(t, err)
		assert.False(t, exists)
		assert.Nil(t, record)
	})

	t.Run("insert error", func(t *testing.T) {
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return pgconn.CommandTag{}, errors.New("db connection down")
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "key-error")
		assert.Error(t, err)
		assert.False(t, exists)
		assert.Nil(t, record)
	})

	t.Run("read error on conflict", func(t *testing.T) {
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("INSERT 0"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{scanFunc: func(_ ...any) error { return errors.New("read failed") }}
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "read-err-key")
		assert.Error(t, err)
		assert.False(t, exists)
		assert.Nil(t, record)
	})
}

func TestStore_Lock_ConflictsAndReclaim(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	t.Run("completed record", func(t *testing.T) {
		headersJSON, _ := json.Marshal(map[string][]string{"Content-Type": {"application/json"}})
		statusCode := 201
		body := []byte(`{"status":"created"}`)

		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("INSERT 0"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusCompleted)
						*dest[1].(**int) = &statusCode
						*dest[2].(*[]byte) = headersJSON
						*dest[3].(*[]byte) = body
						*dest[4].(*time.Time) = now.Add(time.Hour)
						*dest[5].(*time.Time) = now.Add(24 * time.Hour)
						return nil
					},
				}
			},
		}

		store, err := pgstore.New(mock, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "existing-key")
		require.NoError(t, err)
		assert.True(t, exists)
		require.NotNil(t, record)
		assert.Equal(t, idempotency.StatusCompleted, record.Status)
		require.NotNil(t, record.Response)
		assert.Equal(t, 201, record.Response.StatusCode)
		assert.Equal(t, "application/json", record.Response.Headers["Content-Type"][0])
		assert.Equal(t, `{"status":"created"}`, string(record.Response.Body))
	})

	t.Run("in-progress active lease", func(t *testing.T) {
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("INSERT 0"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusInProgress)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						*dest[4].(*time.Time) = now.Add(10 * time.Minute)
						*dest[5].(*time.Time) = now.Add(24 * time.Hour)
						return nil
					},
				}
			},
		}

		store, err := pgstore.New(mock, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "in-progress-key")
		require.NoError(t, err)
		assert.True(t, exists)
		require.NotNil(t, record)
		assert.Equal(t, idempotency.StatusInProgress, record.Status)
		assert.Nil(t, record.Response)
	})

	t.Run("expired in-progress lease reclaimed", func(t *testing.T) {
		execCount := 0
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCount++
				if execCount == 1 {
					return pgconn.NewCommandTag("INSERT 0"), nil
				}
				return pgconn.NewCommandTag("UPDATE 1"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusInProgress)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						*dest[4].(*time.Time) = now.Add(-5 * time.Minute)
						*dest[5].(*time.Time) = now.Add(24 * time.Hour)
						return nil
					},
				}
			},
		}

		store, err := pgstore.New(mock, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "stale-lease-key")
		require.NoError(t, err)
		assert.False(t, exists)
		assert.Nil(t, record)
		assert.Equal(t, 2, execCount)
	})

	t.Run("expired record overwritten", func(t *testing.T) {
		execCount := 0
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCount++
				if execCount == 1 {
					return pgconn.NewCommandTag("INSERT 0"), nil
				}
				return pgconn.NewCommandTag("UPDATE 1"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusCompleted)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						*dest[4].(*time.Time) = now.Add(-10 * time.Minute)
						*dest[5].(*time.Time) = now.Add(-10 * time.Minute)
						return nil
					},
				}
			},
		}

		store, err := pgstore.New(mock, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)

		exists, record, err := store.Lock(ctx, "expired-rec-key")
		require.NoError(t, err)
		assert.False(t, exists)
		assert.Nil(t, record)
		assert.Equal(t, 2, execCount)
	})

	t.Run("concurrent delete retry and corrupt headers fallback", func(t *testing.T) {
		execCalls := 0
		mockRetry := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCalls++
				if execCalls == 1 {
					return pgconn.NewCommandTag("INSERT 0"), nil
				}
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{scanFunc: func(_ ...any) error { return pgx.ErrNoRows }}
			},
		}
		storeRetry, err := pgstore.New(mockRetry)
		require.NoError(t, err)
		exists, rec, err := storeRetry.Lock(ctx, "concurrent-del-key")
		require.NoError(t, err)
		assert.False(t, exists)
		assert.Nil(t, rec)
		assert.Equal(t, 2, execCalls)

		statusCode := 200
		mockCorrupt := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("INSERT 0"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusCompleted)
						*dest[1].(**int) = &statusCode
						*dest[2].(*[]byte) = []byte("{invalid-json")
						*dest[3].(*[]byte) = []byte("ok")
						*dest[4].(*time.Time) = now.Add(time.Hour)
						*dest[5].(*time.Time) = now.Add(time.Hour)
						return nil
					},
				}
			},
		}
		storeCorrupt, err := pgstore.New(mockCorrupt, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)
		exists, rec, err = storeCorrupt.Lock(ctx, "corrupt-hdr-key")
		require.NoError(t, err)
		assert.True(t, exists)
		require.NotNil(t, rec)
		require.NotNil(t, rec.Response)
		assert.Empty(t, rec.Response.Headers)
	})

	t.Run("expired record CAS lost re-reads live in-progress row", func(t *testing.T) {
		statusCode := 200
		execCount := 0
		queryCount := 0
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCount++
				switch execCount {
				case 1:
					return pgconn.NewCommandTag("INSERT 0"), nil
				case 2:
					// Reclaim CAS loses to another worker
					return pgconn.NewCommandTag("UPDATE 0"), nil
				default:
					return pgconn.NewCommandTag("INSERT 0"), nil
				}
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				queryCount++
				return &mockRow{
					scanFunc: func(dest ...any) error {
						if queryCount == 1 {
							// First read sees an expired COMPLETED record
							*dest[0].(*string) = string(idempotency.StatusCompleted)
							*dest[1].(**int) = &statusCode
							*dest[2].(*[]byte) = nil
							*dest[3].(*[]byte) = []byte("stale-expired-body")
							*dest[4].(*time.Time) = now.Add(-10 * time.Minute)
							*dest[5].(*time.Time) = now.Add(-10 * time.Minute)
							return nil
						}
						// Second read sees the winning worker's live IN_PROGRESS row
						*dest[0].(*string) = string(idempotency.StatusInProgress)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						*dest[4].(*time.Time) = now.Add(30 * time.Second)
						*dest[5].(*time.Time) = now.Add(24 * time.Hour)
						return nil
					},
				}
			},
		}

		store, err := pgstore.New(mock, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)

		exists, rec, err := store.Lock(ctx, "expired-cas-lost")
		require.NoError(t, err)
		assert.True(t, exists)
		require.NotNil(t, rec)
		assert.Equal(t, idempotency.StatusInProgress, rec.Status)
		assert.Nil(t, rec.Response, "must not replay stale expired response after losing reclaim CAS")
		assert.Equal(t, 2, queryCount)
	})

	t.Run("stale lease CAS lost re-reads live row", func(t *testing.T) {
		execCount := 0
		queryCount := 0
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCount++
				if execCount == 2 {
					return pgconn.NewCommandTag("UPDATE 0"), nil
				}
				return pgconn.NewCommandTag("INSERT 0"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				queryCount++
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusInProgress)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						if queryCount == 1 {
							*dest[4].(*time.Time) = now.Add(-5 * time.Minute)
						} else {
							*dest[4].(*time.Time) = now.Add(5 * time.Minute)
						}
						*dest[5].(*time.Time) = now.Add(24 * time.Hour)
						return nil
					},
				}
			},
		}

		store, err := pgstore.New(mock, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)

		exists, rec, err := store.Lock(ctx, "lease-cas-lost")
		require.NoError(t, err)
		assert.True(t, exists)
		require.NotNil(t, rec)
		assert.Equal(t, idempotency.StatusInProgress, rec.Status)
		assert.Equal(t, 2, queryCount)
	})

	t.Run("reclaim DB errors propagate", func(t *testing.T) {
		// 1. reclaimExpired DB error
		execCalls := 0
		mockExpErr := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCalls++
				if execCalls == 1 {
					return pgconn.NewCommandTag("INSERT 0"), nil
				}
				return pgconn.CommandTag{}, errors.New("reclaim expired failed")
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusCompleted)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						*dest[4].(*time.Time) = now.Add(-10 * time.Minute)
						*dest[5].(*time.Time) = now.Add(-10 * time.Minute)
						return nil
					},
				}
			},
		}
		storeExpErr, err := pgstore.New(mockExpErr, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)
		exists, rec, err := storeExpErr.Lock(ctx, "exp-db-err")
		assert.ErrorContains(t, err, "reclaim expired record failed")
		assert.False(t, exists)
		assert.Nil(t, rec)

		// 2. reclaimStaleLease DB error
		leaseCalls := 0
		mockLeaseErr := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				leaseCalls++
				if leaseCalls == 1 {
					return pgconn.NewCommandTag("INSERT 0"), nil
				}
				return pgconn.CommandTag{}, errors.New("reclaim lease failed")
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{
					scanFunc: func(dest ...any) error {
						*dest[0].(*string) = string(idempotency.StatusInProgress)
						*dest[1].(**int) = nil
						*dest[2].(*[]byte) = nil
						*dest[3].(*[]byte) = nil
						*dest[4].(*time.Time) = now.Add(-5 * time.Minute)
						*dest[5].(*time.Time) = now.Add(24 * time.Hour)
						return nil
					},
				}
			},
		}
		storeLeaseErr, err := pgstore.New(mockLeaseErr, pgstore.WithNowFunc(func() time.Time { return now }))
		require.NoError(t, err)
		exists, rec, err = storeLeaseErr.Lock(ctx, "lease-db-err")
		assert.ErrorContains(t, err, "reclaim stale lease failed")
		assert.False(t, exists)
		assert.Nil(t, rec)
	})

	t.Run("ErrNoRows retry exhaustion returns error instead of infinite recursion", func(t *testing.T) {
		execCalls := 0
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				execCalls++
				return pgconn.NewCommandTag("INSERT 0"), nil
			},
			queryRowFunc: func(_ context.Context, _ string, _ ...any) pgx.Row {
				return &mockRow{scanFunc: func(_ ...any) error { return pgx.ErrNoRows }}
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)

		exists, rec, err := store.Lock(ctx, "contention-key")
		assert.ErrorContains(t, err, "lock contention retry limit exceeded")
		assert.False(t, exists)
		assert.Nil(t, rec)
		assert.Equal(t, 3, execCalls)
	})

	t.Run("responseTTL shorter than lockTTL clamps expiresAt to lockedUntil", func(t *testing.T) {
		var insertedLockedUntil, insertedExpiresAt time.Time
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, arguments ...any) (pgconn.CommandTag, error) {
				insertedLockedUntil = arguments[2].(time.Time)
				insertedExpiresAt = arguments[3].(time.Time)
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}
		store, err := pgstore.New(
			mock,
			pgstore.WithLockTTL(5*time.Minute),
			pgstore.WithResponseTTL(10*time.Second),
			pgstore.WithNowFunc(func() time.Time { return now }),
		)
		require.NoError(t, err)

		exists, rec, err := store.Lock(ctx, "short-response-ttl-key")
		require.NoError(t, err)
		assert.False(t, exists)
		assert.Nil(t, rec)
		assert.Equal(t, now.Add(5*time.Minute), insertedLockedUntil)
		assert.Equal(t, insertedLockedUntil, insertedExpiresAt, "expires_at must be clamped to at least locked_until so reclaimExpired cannot steal an active lock")
	})
}

func TestStore_Save_Unlock_Delete(t *testing.T) {
	ctx := context.Background()

	t.Run("Save succeeds", func(t *testing.T) {
		called := false
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, arguments ...any) (pgconn.CommandTag, error) {
				called = true
				assert.Equal(t, "key-save", arguments[0])
				assert.Equal(t, string(idempotency.StatusCompleted), arguments[1])
				assert.Equal(t, http.StatusOK, arguments[2])
				return pgconn.NewCommandTag("UPDATE 1"), nil
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)
		require.NoError(t, store.Save(ctx, "key-save", idempotency.Response{
			StatusCode: http.StatusOK,
			Headers:    map[string][]string{"X-Test": {"val"}},
			Body:       []byte("OK"),
		}))
		assert.True(t, called)
	})

	t.Run("Unlock succeeds", func(t *testing.T) {
		called := false
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, arguments ...any) (pgconn.CommandTag, error) {
				called = true
				assert.Equal(t, "key-unlock", arguments[0])
				assert.Equal(t, string(idempotency.StatusInProgress), arguments[1])
				return pgconn.NewCommandTag("DELETE 1"), nil
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)
		require.NoError(t, store.Unlock(ctx, "key-unlock"))
		assert.True(t, called)
	})

	t.Run("Delete succeeds", func(t *testing.T) {
		called := false
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, arguments ...any) (pgconn.CommandTag, error) {
				called = true
				assert.Equal(t, "key-delete", arguments[0])
				return pgconn.NewCommandTag("DELETE 1"), nil
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)
		require.NoError(t, store.Delete(ctx, "key-delete"))
		assert.True(t, called)
	})

	t.Run("empty keys rejected", func(t *testing.T) {
		store, err := pgstore.New(&mockDBTX{})
		require.NoError(t, err)
		assert.Error(t, store.Save(ctx, "", idempotency.Response{}))
		assert.Error(t, store.Unlock(ctx, ""))
		assert.Error(t, store.Delete(ctx, ""))
	})

	t.Run("db error propagation", func(t *testing.T) {
		mock := &mockDBTX{
			execFunc: func(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
				return pgconn.CommandTag{}, errors.New("query failed")
			},
		}
		store, err := pgstore.New(mock)
		require.NoError(t, err)
		assert.Error(t, store.Save(ctx, "k", idempotency.Response{StatusCode: 200}))
		assert.Error(t, store.Unlock(ctx, "k"))
		assert.Error(t, store.Delete(ctx, "k"))
	})
}
