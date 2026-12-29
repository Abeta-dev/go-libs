// SPDX-License-Identifier: MIT

package oauthstate

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// DefaultMaxStoreEntries is the default capacity cap for MemoryStateStore.
const DefaultMaxStoreEntries = 10_000

const sealedStoreAADDomain = "oauthstate:sealed-store:v1:"

var (
	// ErrStateNotFound is returned when a state token does not exist, has expired, or was already consumed.
	ErrStateNotFound = errors.New("oauthstate: state not found or expired")
	// ErrStoreFull is returned by a MemoryStateStore created with WithRejectWhenFull
	// when it has reached its configured capacity after pruning expired entries.
	ErrStoreFull = errors.New("oauthstate: state store capacity exceeded")
	// ErrEmptyState is returned when an empty or whitespace-only state token is supplied to Save.
	ErrEmptyState = errors.New("oauthstate: state token must not be empty")
	// ErrNilSealer is returned when a nil Sealer is supplied to NewSealedStore or used on a zero-value SealedStore.
	ErrNilSealer = errors.New("oauthstate: sealer must not be nil")
	// ErrNilStore is returned when a nil StateStore is supplied to NewSealedStore or used on a nil/uninitialized store.
	ErrNilStore = errors.New("oauthstate: state store must not be nil")
)

// StateStore defines the persistence contract for single-use, TTL-enforced
// OAuth CSRF state records. Implementations should index records by
// HashState(rawState) so raw state tokens are never stored in plaintext, and
// must atomically delete records on Consume to prevent replay attacks.
type StateStore interface {
	Save(ctx context.Context, rawState string, payload []byte, ttl time.Duration) error
	Consume(ctx context.Context, rawState string) ([]byte, error)
}

// HashState returns the canonical lowercase SHA-256 hex digest of rawState
// after trimming leading and trailing whitespace. StateStore implementations
// should persist only this digest so plaintext state tokens are never stored at rest.
func HashState(rawState string) string {
	return hashNormalizedState(strings.TrimSpace(rawState))
}

func hashNormalizedState(trimmed string) string {
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

func bindStateAAD(stateHash string, aad []byte) []byte {
	out := make([]byte, 0, len(sealedStoreAADDomain)+len(stateHash)+1+len(aad))
	out = append(out, sealedStoreAADDomain...)
	out = append(out, stateHash...)
	out = append(out, ':')
	out = append(out, aad...)
	return out
}

type storeConfig struct {
	nowFn          func() time.Time
	maxEntries     int
	rejectWhenFull bool
}

// StoreOption configures a MemoryStateStore created by NewMemoryStateStore.
type StoreOption func(*storeConfig)

// WithStoreClock overrides the wall clock used by MemoryStateStore for TTL enforcement.
// Nil functions are ignored.
func WithStoreClock(now func() time.Time) StoreOption {
	return func(c *storeConfig) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithMaxEntries bounds the maximum number of live entries retained by
// MemoryStateStore. Non-positive values are ignored.
func WithMaxEntries(n int) StoreOption {
	return func(c *storeConfig) {
		if n > 0 {
			c.maxEntries = n
		}
	}
}

// WithRejectWhenFull makes Save return ErrStoreFull at capacity instead of
// evicting the oldest pending state. This was the behavior before eviction
// became the default; it lets anyone who can call the login-start endpoint
// block all new logins by filling the store.
func WithRejectWhenFull() StoreOption {
	return func(c *storeConfig) {
		c.rejectWhenFull = true
	}
}

type stateEntry struct {
	payload   []byte
	expiresAt time.Time
	elem      *list.Element // position in insertion order; Value is the key
}

// MemoryStateStore is a concurrency-safe, bounded, TTL-enforced in-memory
// StateStore keyed by HashState(rawState) with atomic single-use deletion on Consume.
//
// When it is full, Save evicts the oldest pending state (by issue order) so
// that a flood of unauthenticated login starts cannot lock everyone out; an
// attacker must then outpace real users' round trips to the identity provider
// to drop their states. Rate-limit the login-start endpoint per client as
// well. WithRejectWhenFull restores the old refuse-when-full behavior.
// Size WithMaxEntries well above your peak of concurrent pending logins, and
// use ratelimit.New (keyed per client) on the login-start route.
type MemoryStateStore struct {
	nowFn          func() time.Time
	maxEntries     int
	rejectWhenFull bool

	mu          sync.Mutex
	entries     map[string]stateEntry
	order       *list.List
	earliestExp time.Time
}

var _ StateStore = (*MemoryStateStore)(nil)

// NewMemoryStateStore creates a bounded in-memory StateStore configured by opts.
func NewMemoryStateStore(opts ...StoreOption) *MemoryStateStore {
	cfg := storeConfig{
		nowFn:      time.Now,
		maxEntries: DefaultMaxStoreEntries,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &MemoryStateStore{
		nowFn:          cfg.nowFn,
		maxEntries:     cfg.maxEntries,
		rejectWhenFull: cfg.rejectWhenFull,
		entries:        make(map[string]stateEntry),
		order:          list.New(),
	}
}

func (m *MemoryStateStore) isInitialized() bool {
	return m != nil && m.nowFn != nil && m.entries != nil && m.order != nil && m.maxEntries > 0
}

// removeLocked deletes key and wipes its payload.
func (m *MemoryStateStore) removeLocked(key string, entry stateEntry) {
	clear(entry.payload)
	m.order.Remove(entry.elem)
	delete(m.entries, key)
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// Save stores a defensive copy of payload under HashState(rawState) for ttl.
// Expired entries are pruned lazily on write before enforcing the capacity cap.
func (m *MemoryStateStore) Save(ctx context.Context, rawState string, payload []byte, ttl time.Duration) error {
	if !m.isInitialized() {
		return ErrNilStore
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(rawState)
	if trimmed == "" {
		return ErrEmptyState
	}
	if ttl <= 0 {
		return ErrInvalidTTL
	}

	key := hashNormalizedState(trimmed)
	copied := bytes.Clone(payload)

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn().UTC()
	if !m.earliestExp.IsZero() && !now.Before(m.earliestExp) {
		m.pruneExpiredLocked(now)
	}
	if old, exists := m.entries[key]; exists {
		m.removeLocked(key, old)
	} else if len(m.entries) >= m.maxEntries {
		if m.rejectWhenFull {
			clear(copied)
			return ErrStoreFull
		}
		oldestKey := m.order.Front().Value.(string)
		m.removeLocked(oldestKey, m.entries[oldestKey])
	}

	exp := now.Add(ttl)
	m.entries[key] = stateEntry{
		payload:   copied,
		expiresAt: exp,
		elem:      m.order.PushBack(key),
	}
	if m.earliestExp.IsZero() || exp.Before(m.earliestExp) {
		m.earliestExp = exp
	}
	return nil
}

// Consume atomically removes and returns the payload associated with rawState.
// Missing, expired, or replayed tokens fail closed with ErrStateNotFound.
func (m *MemoryStateStore) Consume(ctx context.Context, rawState string) ([]byte, error) {
	if !m.isInitialized() {
		return nil, ErrNilStore
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(rawState)
	if trimmed == "" {
		return nil, ErrStateNotFound
	}

	key := hashNormalizedState(trimmed)

	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.entries[key]
	if !ok {
		return nil, ErrStateNotFound
	}
	m.order.Remove(entry.elem)
	delete(m.entries, key)
	if len(m.entries) == 0 {
		m.earliestExp = time.Time{}
	}
	if !entry.expiresAt.After(m.nowFn().UTC()) {
		clear(entry.payload)
		return nil, ErrStateNotFound
	}
	return entry.payload, nil
}

// Len returns the number of unexpired state entries currently held in the store.
func (m *MemoryStateStore) Len() int {
	if !m.isInitialized() {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn().UTC()
	count := 0
	for _, entry := range m.entries {
		if entry.expiresAt.After(now) {
			count++
		}
	}
	return count
}

func (m *MemoryStateStore) pruneExpiredLocked(now time.Time) {
	var earliest time.Time
	for k, entry := range m.entries {
		if !entry.expiresAt.After(now) {
			m.removeLocked(k, entry)
			continue
		}
		if earliest.IsZero() || entry.expiresAt.Before(earliest) {
			earliest = entry.expiresAt
		}
	}
	m.earliestExp = earliest
}

type sealedStoreConfig struct {
	stateBytes int
	randReader io.Reader
}

// SealedStoreOption configures a SealedStore created by NewSealedStore.
type SealedStoreOption func(*sealedStoreConfig)

// WithStateBytes configures the CSPRNG entropy size in bytes used when minting
// opaque state tokens in SealedStore.Issue (must be within [MinStateBytes, MaxStateBytes]).
func WithStateBytes(n int) SealedStoreOption {
	return func(c *sealedStoreConfig) {
		c.stateBytes = n
	}
}

// WithStateRandReader overrides the CSPRNG reader used to mint opaque state
// tokens in SealedStore.Issue. Nil readers are ignored.
func WithStateRandReader(r io.Reader) SealedStoreOption {
	return func(c *sealedStoreConfig) {
		if r != nil {
			c.randReader = r
		}
	}
}

// SealedStore combines AES-256-GCM AAD-bound encryption (Sealer) with
// single-use server-side replay protection (StateStore). Ciphertext remains
// server-side while only an opaque random state token travels through the browser.
type SealedStore struct {
	sealer     *Sealer
	store      StateStore
	stateBytes int
	randReader io.Reader
}

// NewSealedStore creates a SealedStore pairing sealer with store.
func NewSealedStore(sealer *Sealer, store StateStore, opts ...SealedStoreOption) (*SealedStore, error) {
	if sealer == nil {
		return nil, ErrNilSealer
	}
	if store == nil {
		return nil, ErrNilStore
	}
	cfg := sealedStoreConfig{
		stateBytes: DefaultStateBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.stateBytes < MinStateBytes || cfg.stateBytes > MaxStateBytes {
		return nil, ErrInvalidStateSize
	}
	return &SealedStore{
		sealer:     sealer,
		store:      store,
		stateBytes: cfg.stateBytes,
		randReader: cfg.randReader,
	}, nil
}

// Issue seals payload under aad with ttl, persists the authenticated ciphertext
// in the backing StateStore under a fresh CSPRNG state token, and returns the
// opaque rawState token for transmission in the OAuth authorization request.
func (s *SealedStore) Issue(ctx context.Context, payload any, aad []byte, ttl time.Duration) (string, error) {
	if s == nil || s.store == nil {
		return "", ErrNilStore
	}
	if s.sealer == nil {
		return "", ErrNilSealer
	}
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	if ttl <= 0 {
		return "", ErrInvalidTTL
	}

	rawState, err := GenerateStateFromReader(s.randReader, s.stateBytes)
	if err != nil {
		return "", err
	}
	boundAAD := bindStateAAD(hashNormalizedState(rawState), aad)
	defer clear(boundAAD)

	sealed, err := s.sealer.SealWithTTL(payload, boundAAD, ttl)
	if err != nil {
		return "", err
	}
	sealedBytes := []byte(sealed)
	defer clear(sealedBytes)

	if err := s.store.Save(ctx, rawState, sealedBytes, ttl); err != nil {
		return "", fmt.Errorf("oauthstate: save sealed state failed: %w", err)
	}
	return rawState, nil
}

// Consume atomically removes rawState from the backing StateStore and opens the
// sealed ciphertext under a domain-separated AAD binding HashState(rawState)
// and aad, verifying AEAD integrity and TTL expiry before unmarshaling the
// payload into dst. Replays, store key swaps, and tampered/mismatched AAD fail closed.
func (s *SealedStore) Consume(ctx context.Context, rawState string, aad []byte, dst any) error {
	if s == nil || s.store == nil {
		return ErrNilStore
	}
	if s.sealer == nil {
		return ErrNilSealer
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(rawState)
	if trimmed == "" {
		return ErrStateNotFound
	}

	sealed, err := s.store.Consume(ctx, trimmed)
	if err != nil {
		return err
	}
	defer clear(sealed)

	if len(sealed) == 0 {
		return ErrInvalidToken
	}
	boundAAD := bindStateAAD(hashNormalizedState(trimmed), aad)
	defer clear(boundAAD)
	return s.sealer.Open(string(sealed), boundAAD, dst)
}
