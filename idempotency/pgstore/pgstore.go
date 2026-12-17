// SPDX-License-Identifier: MIT

package pgstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/abeta-dev/go-libs/idempotency"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// DefaultTableName is the default PostgreSQL table name for idempotency records.
	DefaultTableName = "idempotency_keys"
	// DefaultLockTTL is the default lease duration for an in-progress operation.
	DefaultLockTTL = 30 * time.Second
	// DefaultResponseTTL is the default retention period for completed idempotent responses.
	DefaultResponseTTL = 24 * time.Hour
)

// SchemaDDL defines the canonical PostgreSQL table definition for distributed idempotency.
const SchemaDDL = `CREATE TABLE IF NOT EXISTS idempotency_keys (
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

// DBTX defines the minimal PostgreSQL execution interface required by Store.
// *pgxpool.Pool, *pgx.Conn, pgx.Tx, and db.DBTX all satisfy this interface directly.
type DBTX interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store is a PostgreSQL-backed distributed implementation of idempotency.Store.
// It uses atomic SQL operations (INSERT ON CONFLICT, conditional UPDATE) to
// guarantee multi-replica consistency without race conditions.
type Store struct {
	db          DBTX
	tableName   string
	lockTTL     time.Duration
	responseTTL time.Duration
	nowFunc     func() time.Time
}

// Compile-time check that Store implements idempotency.Store.
var _ idempotency.Store = (*Store)(nil)

// Option configures Store.
type Option func(*Store)

// WithLockTTL configures the maximum duration an in-progress operation holds
// its lease before another worker may reclaim it. Non-positive values are ignored.
func WithLockTTL(ttl time.Duration) Option {
	return func(s *Store) {
		if ttl > 0 {
			s.lockTTL = ttl
		}
	}
}

// WithResponseTTL configures the retention duration for completed responses.
// Non-positive values are ignored.
func WithResponseTTL(ttl time.Duration) Option {
	return func(s *Store) {
		if ttl > 0 {
			s.responseTTL = ttl
		}
	}
}

// WithTableName configures a custom PostgreSQL table name for idempotency keys.
// The identifier must match ^[a-zA-Z_][a-zA-Z0-9_]*$.
func WithTableName(name string) Option {
	return func(s *Store) {
		s.tableName = name
	}
}

// WithNowFunc overrides the wall-clock time source used for lease and expiry
// calculations, enabling deterministic testing without sleeping. Nil values are ignored.
func WithNowFunc(fn func() time.Time) Option {
	return func(s *Store) {
		if fn != nil {
			s.nowFunc = fn
		}
	}
}

// New creates a new PostgreSQL-backed idempotency.Store adapter.
func New(db DBTX, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("pgstore: db connection is required")
	}

	s := &Store{
		db:          db,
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
		return nil, fmt.Errorf("pgstore: invalid table name %q", s.tableName)
	}

	return s, nil
}

// Lock attempts to atomically start a new idempotent operation.
// If the key does not exist or its lease/record has expired, it is initialized
// with idempotency.StatusInProgress and (false, nil, nil) is returned.
// Otherwise, (true, record, nil) is returned.
func (s *Store) Lock(ctx context.Context, key string) (bool, *idempotency.Record, error) {
	if key == "" {
		return false, nil, errors.New("pgstore: key cannot be empty")
	}

	now := s.nowFunc()
	lockedUntil := now.Add(s.lockTTL)
	expiresAt := now.Add(s.responseTTL)

	insertQuery := fmt.Sprintf(
		"INSERT INTO %s (key, status, locked_until, expires_at, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $5) ON CONFLICT (key) DO NOTHING",
		s.tableName,
	)

	tag, err := s.db.Exec(ctx, insertQuery, key, string(idempotency.StatusInProgress), lockedUntil, expiresAt, now)
	if err != nil {
		return false, nil, fmt.Errorf("pgstore: lock insert failed: %w", err)
	}

	if tag.RowsAffected() == 1 {
		return false, nil, nil
	}

	selectQuery := fmt.Sprintf(
		"SELECT status, status_code, headers, body, locked_until, expires_at FROM %s WHERE key = $1",
		s.tableName,
	)

	var (
		statusStr      string
		statusCode     *int
		headersJSON    []byte
		body           []byte
		rowLockedUntil time.Time
		rowExpiresAt   time.Time
	)

	err = s.db.QueryRow(ctx, selectQuery, key).Scan(
		&statusStr,
		&statusCode,
		&headersJSON,
		&body,
		&rowLockedUntil,
		&rowExpiresAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return s.Lock(ctx, key)
		}
		return false, nil, fmt.Errorf("pgstore: lock read failed: %w", err)
	}

	if s.tryReclaimExpired(ctx, key, statusStr, now, rowLockedUntil, rowExpiresAt, lockedUntil, expiresAt) {
		return false, nil, nil
	}

	return true, buildRecordFromRow(statusStr, statusCode, headersJSON, body), nil
}

func (s *Store) tryReclaimExpired(ctx context.Context, key, statusStr string, now, rowLockedUntil, rowExpiresAt, lockedUntil, expiresAt time.Time) bool {
	if now.After(rowExpiresAt) {
		updateQuery := fmt.Sprintf(
			"UPDATE %s SET status = $2, status_code = NULL, headers = NULL, body = NULL, "+
				"locked_until = $3, expires_at = $4, updated_at = $5 WHERE key = $1 AND expires_at = $6",
			s.tableName,
		)
		uTag, uErr := s.db.Exec(ctx, updateQuery, key, string(idempotency.StatusInProgress), lockedUntil, expiresAt, now, rowExpiresAt)
		if uErr == nil && uTag.RowsAffected() == 1 {
			return true
		}
	}

	if idempotency.Status(statusStr) == idempotency.StatusInProgress && now.After(rowLockedUntil) {
		updateQuery := fmt.Sprintf(
			"UPDATE %s SET locked_until = $2, expires_at = $3, updated_at = $4 "+
				"WHERE key = $1 AND status = $5 AND locked_until = $6",
			s.tableName,
		)
		uTag, uErr := s.db.Exec(ctx, updateQuery, key, lockedUntil, expiresAt, now, string(idempotency.StatusInProgress), rowLockedUntil)
		if uErr == nil && uTag.RowsAffected() == 1 {
			return true
		}
	}

	return false
}

func buildRecordFromRow(statusStr string, statusCode *int, headersJSON, body []byte) *idempotency.Record {
	record := &idempotency.Record{
		Status: idempotency.Status(statusStr),
	}

	if record.Status == idempotency.StatusCompleted && statusCode != nil {
		var headers map[string][]string
		if len(headersJSON) > 0 {
			if jsonErr := json.Unmarshal(headersJSON, &headers); jsonErr != nil {
				headers = make(map[string][]string)
			}
		}
		record.Response = &idempotency.Response{
			StatusCode: *statusCode,
			Headers:    headers,
			Body:       body,
		}
	}

	return record
}

// Save atomically marks the operation as idempotency.StatusCompleted and stores
// the response payload.
func (s *Store) Save(ctx context.Context, key string, response idempotency.Response) error {
	if key == "" {
		return errors.New("pgstore: key cannot be empty")
	}

	headersJSON, _ := json.Marshal(response.Headers)

	now := s.nowFunc()
	expiresAt := now.Add(s.responseTTL)

	query := fmt.Sprintf(
		"UPDATE %s SET status = $2, status_code = $3, headers = $4, body = $5, expires_at = $6, updated_at = $7 "+
			"WHERE key = $1",
		s.tableName,
	)

	_, err := s.db.Exec(ctx, query, key, string(idempotency.StatusCompleted), response.StatusCode, headersJSON, response.Body, expiresAt, now)
	if err != nil {
		return fmt.Errorf("pgstore: save response failed: %w", err)
	}

	return nil
}

// Unlock releases an in-progress lock without saving a response.
// If the record is already completed, Unlock is a no-op.
func (s *Store) Unlock(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("pgstore: key cannot be empty")
	}

	query := fmt.Sprintf("DELETE FROM %s WHERE key = $1 AND status = $2", s.tableName)
	_, err := s.db.Exec(ctx, query, key, string(idempotency.StatusInProgress))
	if err != nil {
		return fmt.Errorf("pgstore: unlock failed: %w", err)
	}

	return nil
}

// Delete permanently removes an idempotency key regardless of status.
func (s *Store) Delete(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("pgstore: key cannot be empty")
	}

	query := fmt.Sprintf("DELETE FROM %s WHERE key = $1", s.tableName)
	_, err := s.db.Exec(ctx, query, key)
	if err != nil {
		return fmt.Errorf("pgstore: delete failed: %w", err)
	}

	return nil
}
