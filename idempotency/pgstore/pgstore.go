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
	DefaultTableName = idempotency.DefaultTableName
	// DefaultLockTTL is the default lease duration for an in-progress operation.
	DefaultLockTTL = idempotency.DefaultLockTTL
	// DefaultResponseTTL is the default retention period for completed idempotent responses.
	DefaultResponseTTL = idempotency.DefaultResponseTTL

	maxLockRetries = 3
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

type sqlQueries struct {
	insert            string
	selectRow         string
	reclaimExpired    string
	reclaimStaleLease string
	save              string
	unlock            string
	deleteKey         string
}

func compileQueries(table string) sqlQueries {
	return sqlQueries{
		insert: "INSERT INTO " + table +
			" (key, status, locked_until, expires_at, created_at, updated_at)" +
			" VALUES ($1, $2, $3, $4, $5, $5) ON CONFLICT (key) DO NOTHING",
		selectRow: "SELECT status, status_code, headers, body, locked_until, expires_at FROM " +
			table + " WHERE key = $1",
		reclaimExpired: "UPDATE " + table +
			" SET status = $2, status_code = NULL, headers = NULL, body = NULL," +
			" locked_until = $3, expires_at = $4, updated_at = $5" +
			" WHERE key = $1 AND expires_at = $6",
		reclaimStaleLease: "UPDATE " + table +
			" SET locked_until = $2, expires_at = $3, updated_at = $4" +
			" WHERE key = $1 AND status = $5 AND locked_until = $6",
		save: "UPDATE " + table +
			" SET status = $2, status_code = $3, headers = $4, body = $5, expires_at = $6, updated_at = $7" +
			" WHERE key = $1",
		unlock:    "DELETE FROM " + table + " WHERE key = $1 AND status = $2",
		deleteKey: "DELETE FROM " + table + " WHERE key = $1",
	}
}

type rowSnapshot struct {
	status      string
	statusCode  *int
	headersJSON []byte
	body        []byte
	lockedUntil time.Time
	expiresAt   time.Time
}

// Store is a PostgreSQL-backed distributed implementation of idempotency.Store.
// It uses precompiled, atomic SQL operations (INSERT ON CONFLICT, conditional UPDATE)
// to guarantee multi-replica consistency without per-request query formatting.
type Store struct {
	db          DBTX
	tableName   string
	queries     sqlQueries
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
	s.queries = compileQueries(s.tableName)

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

	for range maxLockRetries {
		now := s.nowFunc()
		lockedUntil := now.Add(s.lockTTL)
		expiresAt := now.Add(s.responseTTL)
		if expiresAt.Before(lockedUntil) {
			expiresAt = lockedUntil
		}

		tag, err := s.db.Exec(ctx, s.queries.insert, key, string(idempotency.StatusInProgress), lockedUntil, expiresAt, now)
		if err != nil {
			return false, nil, fmt.Errorf("pgstore: lock insert failed: %w", err)
		}
		if tag.RowsAffected() == 1 {
			return false, nil, nil
		}

		snap, err := s.fetchRow(ctx, key)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return false, nil, fmt.Errorf("pgstore: lock read failed: %w", err)
		}

		reclaimed, retry, err := s.tryReclaimExpired(ctx, key, snap, now, lockedUntil, expiresAt)
		if err != nil {
			return false, nil, err
		}
		if reclaimed {
			return false, nil, nil
		}
		if retry {
			continue
		}

		return true, decodeRecord(snap), nil
	}

	return false, nil, errors.New("pgstore: lock contention retry limit exceeded")
}

func (s *Store) fetchRow(ctx context.Context, key string) (rowSnapshot, error) {
	var snap rowSnapshot
	err := s.db.QueryRow(ctx, s.queries.selectRow, key).Scan(
		&snap.status,
		&snap.statusCode,
		&snap.headersJSON,
		&snap.body,
		&snap.lockedUntil,
		&snap.expiresAt,
	)
	return snap, err
}

func (s *Store) tryReclaimExpired(ctx context.Context, key string, snap rowSnapshot, now, lockedUntil, expiresAt time.Time) (reclaimed, retry bool, err error) {
	if now.After(snap.expiresAt) {
		tag, execErr := s.db.Exec(ctx, s.queries.reclaimExpired, key, string(idempotency.StatusInProgress), lockedUntil, expiresAt, now, snap.expiresAt)
		if execErr != nil {
			return false, false, fmt.Errorf("pgstore: reclaim expired record failed: %w", execErr)
		}
		if tag.RowsAffected() == 1 {
			return true, false, nil
		}
		return false, true, nil
	}

	if idempotency.Status(snap.status) == idempotency.StatusInProgress && now.After(snap.lockedUntil) {
		tag, execErr := s.db.Exec(ctx, s.queries.reclaimStaleLease, key, lockedUntil, expiresAt, now, string(idempotency.StatusInProgress), snap.lockedUntil)
		if execErr != nil {
			return false, false, fmt.Errorf("pgstore: reclaim stale lease failed: %w", execErr)
		}
		if tag.RowsAffected() == 1 {
			return true, false, nil
		}
		return false, true, nil
	}

	return false, false, nil
}

func decodeRecord(snap rowSnapshot) *idempotency.Record {
	record := &idempotency.Record{Status: idempotency.Status(snap.status)}
	if record.Status != idempotency.StatusCompleted || snap.statusCode == nil {
		return record
	}

	var headers map[string][]string
	if len(snap.headersJSON) > 0 {
		if err := json.Unmarshal(snap.headersJSON, &headers); err != nil {
			headers = make(map[string][]string)
		}
	}
	record.Response = &idempotency.Response{
		StatusCode: *snap.statusCode,
		Headers:    headers,
		Body:       snap.body,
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

	if _, err := s.db.Exec(ctx, s.queries.save, key, string(idempotency.StatusCompleted), response.StatusCode, headersJSON, response.Body, expiresAt, now); err != nil {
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
	if _, err := s.db.Exec(ctx, s.queries.unlock, key, string(idempotency.StatusInProgress)); err != nil {
		return fmt.Errorf("pgstore: unlock failed: %w", err)
	}
	return nil
}

// Delete permanently removes an idempotency key regardless of status.
func (s *Store) Delete(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("pgstore: key cannot be empty")
	}
	if _, err := s.db.Exec(ctx, s.queries.deleteKey, key); err != nil {
		return fmt.Errorf("pgstore: delete failed: %w", err)
	}
	return nil
}
