// SPDX-License-Identifier: MIT

package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/abeta-dev/go-libs/db"
	"github.com/jackc/pgx/v5"
)

const (
	// DefaultTableName is the default PostgreSQL table name for idempotency records.
	DefaultTableName = "idempotency_keys"
	// DefaultLockTTL is the default lease duration for an in-progress operation.
	DefaultLockTTL = 30 * time.Second
	// DefaultResponseTTL is the default retention period for completed idempotent responses.
	DefaultResponseTTL = 24 * time.Hour

	maxPGLockRetries = 3
)

// IdempotencySchemaDDL defines the canonical PostgreSQL table definition for distributed idempotency.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.SchemaDDL instead.
const IdempotencySchemaDDL = `CREATE TABLE IF NOT EXISTS idempotency_keys (
    key VARCHAR(255) PRIMARY KEY,
    status VARCHAR(32) NOT NULL,
    status_code INT,
    headers JSONB,
    body BYTEA,
    locked_until TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_idempotency_expires_at ON idempotency_keys (expires_at);
`

var tableNameRegex = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// PGStore is a PostgreSQL-backed distributed implementation of Store.
// It leverages atomic SQL operations (INSERT ON CONFLICT, conditional UPDATE)
// ensuring distributed consistency across multi-replica services without race conditions.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.Store instead.
type PGStore struct {
	db                db.DBTX
	tableName         string
	sqlInsert         string
	sqlSelect         string
	sqlReclaimExpired string
	sqlReclaimLease   string
	sqlSave           string
	sqlUnlock         string
	sqlDelete         string
	lockTTL           time.Duration
	responseTTL       time.Duration
	nowFunc           func() time.Time
}

// PGOption configures PGStore.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.Option instead.
type PGOption func(*PGStore)

// WithPGLockTTL configures the maximum duration an in-progress operation holds the lock before expiration.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.WithLockTTL instead.
func WithPGLockTTL(ttl time.Duration) PGOption {
	return func(s *PGStore) {
		if ttl > 0 {
			s.lockTTL = ttl
		}
	}
}

// WithPGResponseTTL configures the retention duration for completed responses.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.WithResponseTTL instead.
func WithPGResponseTTL(ttl time.Duration) PGOption {
	return func(s *PGStore) {
		if ttl > 0 {
			s.responseTTL = ttl
		}
	}
}

// WithPGTableName configures a custom table name for idempotency keys.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.WithTableName instead.
func WithPGTableName(name string) PGOption {
	return func(s *PGStore) {
		s.tableName = name
	}
}

// NewPGStore creates a new PostgreSQL-backed Store.
//
// Deprecated: Since v0.13.0 (remove in >= v0.15.0). Use github.com/abeta-dev/go-libs/idempotency/pgstore.New instead.
func NewPGStore(dbtx db.DBTX, opts ...PGOption) (*PGStore, error) {
	if dbtx == nil {
		return nil, errors.New("idempotency: db connection is required")
	}

	s := &PGStore{
		db:          dbtx,
		tableName:   DefaultTableName,
		lockTTL:     DefaultLockTTL,
		responseTTL: DefaultResponseTTL,
		nowFunc:     time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	if !tableNameRegex.MatchString(s.tableName) {
		return nil, fmt.Errorf("idempotency: invalid table name %q", s.tableName)
	}
	s.sqlInsert = "INSERT INTO " + s.tableName + " (key, status, locked_until, expires_at, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5) ON CONFLICT (key) DO NOTHING"
	s.sqlSelect = "SELECT status, status_code, headers, body, locked_until, expires_at FROM " + s.tableName + " WHERE key = $1"
	s.sqlReclaimExpired = "UPDATE " + s.tableName + " SET status = $2, status_code = NULL, headers = NULL, body = NULL, locked_until = $3, expires_at = $4, updated_at = $5 WHERE key = $1 AND expires_at = $6"
	s.sqlReclaimLease = "UPDATE " + s.tableName + " SET locked_until = $2, expires_at = $3, updated_at = $4 WHERE key = $1 AND status = $5 AND locked_until = $6"
	s.sqlSave = "UPDATE " + s.tableName + " SET status = $2, status_code = $3, headers = $4, body = $5, expires_at = $6, updated_at = $7 WHERE key = $1"
	s.sqlUnlock = "DELETE FROM " + s.tableName + " WHERE key = $1 AND status = $2"
	s.sqlDelete = "DELETE FROM " + s.tableName + " WHERE key = $1"

	return s, nil
}

// Lock attempts to atomically start a new idempotent operation.
// If the key does not exist or has expired, it is initialized with StatusInProgress.
// If an active in-progress or completed operation exists, it returns exists = true and the existing Record.
func (s *PGStore) Lock(ctx context.Context, key string) (bool, *Record, error) {
	if key == "" {
		return false, nil, errors.New("idempotency: key cannot be empty")
	}

	for range maxPGLockRetries {
		now := s.nowFunc()
		lockedUntil := now.Add(s.lockTTL)
		expiresAt := now.Add(s.responseTTL)
		if expiresAt.Before(lockedUntil) {
			expiresAt = lockedUntil
		}

		// Step 1: Attempt atomic insert if key does not exist
		tag, err := s.db.Exec(ctx, s.sqlInsert, key, string(StatusInProgress), lockedUntil, expiresAt, now)
		if err != nil {
			return false, nil, fmt.Errorf("idempotency: lock insert failed: %w", err)
		}
		if tag.RowsAffected() == 1 {
			return false, nil, nil
		}

		// Step 2: Conflict occurred. Fetch current row state
		var (
			statusStr      string
			statusCode     *int
			headersJSON    []byte
			body           []byte
			rowLockedUntil time.Time
			rowExpiresAt   time.Time
		)
		err = s.db.QueryRow(ctx, s.sqlSelect, key).Scan(
			&statusStr,
			&statusCode,
			&headersJSON,
			&body,
			&rowLockedUntil,
			&rowExpiresAt,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return false, nil, fmt.Errorf("idempotency: lock read failed: %w", err)
		}

		// Step 3: Reclaim expired record or stale lease via conditional CAS
		reclaimed, retry, reclaimErr := s.tryReclaimExpired(ctx, key, statusStr, now, rowLockedUntil, rowExpiresAt, lockedUntil, expiresAt)
		if reclaimErr != nil {
			return false, nil, reclaimErr
		}
		if reclaimed {
			return false, nil, nil
		}
		if retry {
			continue
		}

		return true, buildRecordFromRow(statusStr, statusCode, headersJSON, body), nil
	}

	return false, nil, errors.New("idempotency: lock contention retry limit exceeded")
}

func (s *PGStore) tryReclaimExpired(ctx context.Context, key, statusStr string, now, rowLockedUntil, rowExpiresAt, lockedUntil, expiresAt time.Time) (reclaimed, retry bool, err error) {
	if now.After(rowExpiresAt) {
		uTag, uErr := s.db.Exec(ctx, s.sqlReclaimExpired, key, string(StatusInProgress), lockedUntil, expiresAt, now, rowExpiresAt)
		if uErr != nil {
			return false, false, fmt.Errorf("idempotency: reclaim expired record failed: %w", uErr)
		}
		if uTag.RowsAffected() == 1 {
			return true, false, nil
		}
		return false, true, nil
	}

	if Status(statusStr) == StatusInProgress && now.After(rowLockedUntil) {
		uTag, uErr := s.db.Exec(ctx, s.sqlReclaimLease, key, lockedUntil, expiresAt, now, string(StatusInProgress), rowLockedUntil)
		if uErr != nil {
			return false, false, fmt.Errorf("idempotency: reclaim stale lease failed: %w", uErr)
		}
		if uTag.RowsAffected() == 1 {
			return true, false, nil
		}
		return false, true, nil
	}

	return false, false, nil
}

func buildRecordFromRow(statusStr string, statusCode *int, headersJSON, body []byte) *Record {
	record := &Record{
		Status: Status(statusStr),
	}

	if record.Status == StatusCompleted && statusCode != nil {
		var headers map[string][]string
		if len(headersJSON) > 0 {
			if jsonErr := json.Unmarshal(headersJSON, &headers); jsonErr != nil {
				headers = make(map[string][]string)
			}
		}
		record.Response = &Response{
			StatusCode: *statusCode,
			Headers:    headers,
			Body:       body,
		}
	}

	return record
}

// Save atomically marks the operation as StatusCompleted and stores the response payload.
func (s *PGStore) Save(ctx context.Context, key string, response Response) error {
	if key == "" {
		return errors.New("idempotency: key cannot be empty")
	}

	headersJSON, _ := json.Marshal(response.Headers)

	now := s.nowFunc()
	expiresAt := now.Add(s.responseTTL)

	_, err := s.db.Exec(ctx, s.sqlSave, key, string(StatusCompleted), response.StatusCode, headersJSON, response.Body, expiresAt, now)
	if err != nil {
		return fmt.Errorf("idempotency: save response failed: %w", err)
	}

	return nil
}

// Unlock releases an in-progress lock without saving a response (e.g. on operation failure or cancellation).
// If the record is already completed, Unlock is a no-op.
func (s *PGStore) Unlock(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("idempotency: key cannot be empty")
	}

	_, err := s.db.Exec(ctx, s.sqlUnlock, key, string(StatusInProgress))
	if err != nil {
		return fmt.Errorf("idempotency: unlock failed: %w", err)
	}

	return nil
}

// Delete permanently removes an idempotency key regardless of status.
func (s *PGStore) Delete(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("idempotency: key cannot be empty")
	}

	_, err := s.db.Exec(ctx, s.sqlDelete, key)
	if err != nil {
		return fmt.Errorf("idempotency: delete failed: %w", err)
	}

	return nil
}
