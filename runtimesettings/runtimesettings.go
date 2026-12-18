// SPDX-License-Identifier: MIT

// Package runtimesettings provides a zero-dependency, TTL-cached runtime
// settings store with pluggable Source adapters, singleflight reload
// deduplication, fail-safe last-known-good fallback on reload errors, and
// typed clamped accessors (Int, Float64, Duration, Bool, String).
package runtimesettings

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTTL is the default cache lifetime before a Store triggers a reload.
	DefaultTTL = 30 * time.Second
	// DefaultLoadTimeout is the default timeout applied to automatic background refreshes.
	DefaultLoadTimeout = 10 * time.Second
	// DefaultErrorBackoff is the default maximum failure cooldown for automatic reloads when TTL > 0.
	DefaultErrorBackoff = 5 * time.Second
)

// ErrNilSource is returned by New when source is nil.
var ErrNilSource = errors.New("runtimesettings: source must not be nil")

// Source loads a key-value map of raw runtime setting strings from a backing store.
type Source interface {
	Load(ctx context.Context) (map[string]string, error)
}

// FuncSource adapts an ordinary function to the Source interface.
type FuncSource func(ctx context.Context) (map[string]string, error)

// Load invokes f(ctx).
func (f FuncSource) Load(ctx context.Context) (map[string]string, error) {
	return f(ctx)
}

// MapSource is a thread-safe in-memory reference Source implementation.
type MapSource struct {
	mu     sync.RWMutex
	values map[string]string
}

// NewMapSource creates a MapSource seeded with a defensive copy of initial.
func NewMapSource(initial map[string]string) *MapSource {
	cp := make(map[string]string, len(initial))
	maps.Copy(cp, initial)
	return &MapSource{values: cp}
}

// Load returns a defensive copy of all stored settings.
func (m *MapSource) Load(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	cp := maps.Clone(m.values)
	m.mu.RUnlock()
	return cp, nil
}

// Set writes or updates a single key in the MapSource.
func (m *MapSource) Set(key, value string) {
	m.mu.Lock()
	m.values[key] = value
	m.mu.Unlock()
}

// Delete removes key from the MapSource.
func (m *MapSource) Delete(key string) {
	m.mu.Lock()
	delete(m.values, key)
	m.mu.Unlock()
}

// Replace atomically swaps the entire backing map with a defensive copy of values.
func (m *MapSource) Replace(values map[string]string) {
	cp := make(map[string]string, len(values))
	maps.Copy(cp, values)
	m.mu.Lock()
	m.values = cp
	m.mu.Unlock()
}

type config struct {
	ttl             time.Duration
	loadTimeout     time.Duration
	errorBackoff    time.Duration
	errorBackoffSet bool
	nowFn           func() time.Time
	onError         func(error)
	initial         map[string]string
}

// Option configures a Store created by New.
type Option func(*config)

// WithTTL sets the cache refresh interval. Zero forces reload on every read;
// negative durations are ignored.
func WithTTL(ttl time.Duration) Option {
	return func(c *config) {
		if ttl >= 0 {
			c.ttl = ttl
		}
	}
}

// WithLoadTimeout sets the context timeout applied to automatic reloads triggered
// by read accessors. Non-positive durations are ignored.
func WithLoadTimeout(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.loadTimeout = d
		}
	}
}

// WithErrorBackoff sets the cooldown after a failed reload during which read
// accessors serve the last-known-good snapshot without hammering the Source.
// Negative durations are ignored; zero disables backoff.
func WithErrorBackoff(d time.Duration) Option {
	return func(c *config) {
		if d >= 0 {
			c.errorBackoff = d
			c.errorBackoffSet = true
		}
	}
}

// WithClock overrides the clock function used for TTL expiration checks.
func WithClock(now func() time.Time) Option {
	return func(c *config) {
		if now != nil {
			c.nowFn = now
		}
	}
}

// WithOnError registers an observer callback invoked when a reload fails and
// the Store falls back to its last-known-good snapshot.
func WithOnError(fn func(error)) Option {
	return func(c *config) {
		c.onError = fn
	}
}

// WithInitial seeds the Store with an initial fallback snapshot used if the
// first backend Load fails.
func WithInitial(values map[string]string) Option {
	return func(c *config) {
		if len(values) > 0 {
			c.initial = maps.Clone(values)
		}
	}
}

type reloadFlight struct {
	done              chan struct{}
	cancel            context.CancelFunc
	waiters           int
	gen               uint64
	invalidated       bool
	canceledByWaiters bool
	err               error
}

// Store provides TTL-cached, singleflight-reloaded, fail-safe runtime settings
// with typed and clamped accessors.
type Store struct {
	source       Source
	ttl          time.Duration
	loadTimeout  time.Duration
	errorBackoff time.Duration
	nowFn        func() time.Time
	onError      func(error)

	mu         sync.Mutex
	gen        uint64
	values     map[string]string
	loadedAt   time.Time
	hasLoaded  bool
	stale      bool
	lastFailAt time.Time
	hasFailed  bool
	flight     *reloadFlight
}

// New creates a Store backed by source.
func New(source Source, opts ...Option) (*Store, error) {
	if source == nil {
		return nil, ErrNilSource
	}
	cfg := config{
		ttl:         DefaultTTL,
		loadTimeout: DefaultLoadTimeout,
		nowFn:       time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	backoff := cfg.errorBackoff
	if !cfg.errorBackoffSet && cfg.ttl > 0 {
		backoff = min(cfg.ttl, DefaultErrorBackoff)
	}
	seed := make(map[string]string, len(cfg.initial))
	maps.Copy(seed, cfg.initial)
	return &Store{
		source:       source,
		ttl:          cfg.ttl,
		loadTimeout:  cfg.loadTimeout,
		errorBackoff: backoff,
		nowFn:        cfg.nowFn,
		onError:      cfg.onError,
		values:       seed,
	}, nil
}

// Refresh forces a singleflight reload from the backing Source. On error, the
// previous last-known-good snapshot is preserved and onError is notified.
func (s *Store) Refresh(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	flight := s.flight
	if flight != nil {
		flight.waiters++
		s.mu.Unlock()
		return s.awaitReload(ctx, flight)
	}

	loadCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	flight = &reloadFlight{
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
		gen:     s.gen,
	}
	s.flight = flight
	s.mu.Unlock()

	go s.runReload(loadCtx, flight)
	return s.awaitReload(ctx, flight)
}

func (s *Store) runReload(loadCtx context.Context, flight *reloadFlight) {
	defer flight.cancel()

	loaded, err := s.invokeLoad(loadCtx)

	s.mu.Lock()
	if !flight.invalidated && flight.gen == s.gen {
		if err == nil && !flight.canceledByWaiters {
			cp := make(map[string]string, len(loaded))
			maps.Copy(cp, loaded)
			s.values = cp
			s.loadedAt = s.nowFn()
			s.hasLoaded = true
			s.stale = false
			s.hasFailed = false
			s.gen++
		} else if err != nil {
			s.lastFailAt = s.nowFn()
			s.hasFailed = true
		}
	}
	flight.err = err
	if s.flight == flight {
		s.flight = nil
	}
	close(flight.done)
	s.mu.Unlock()

	if err != nil {
		s.notifyError(err)
	}
}

func (s *Store) notifyError(err error) {
	if s.onError == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	s.onError(err)
}

func (s *Store) invokeLoad(ctx context.Context) (loaded map[string]string, err error) {
	defer func() {
		if r := recover(); r != nil {
			loaded = nil
			err = fmt.Errorf("runtimesettings: source load panic: %v", r)
		}
	}()
	return s.source.Load(ctx)
}

func (s *Store) awaitReload(ctx context.Context, flight *reloadFlight) error {
	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		s.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			flight.canceledByWaiters = true
			flight.cancel()
			if s.flight == flight {
				s.flight = nil
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && !flight.invalidated && flight.gen == s.gen {
				s.lastFailAt = s.nowFn()
				s.hasFailed = true
			}
		}
		s.mu.Unlock()
		return ctx.Err()
	}
}

// Invalidate marks the current snapshot stale and invalidates any in-flight
// reload so the next lookup triggers a fresh load while retaining the
// last-known-good values as a fallback on error.
func (s *Store) Invalidate() {
	s.mu.Lock()
	s.gen++
	s.stale = true
	s.hasFailed = false
	if s.flight != nil {
		s.flight.invalidated = true
		s.flight = nil
	}
	s.mu.Unlock()
}

// Snapshot returns a defensive clone of the current (reloaded if stale) settings map.
func (s *Store) Snapshot() map[string]string {
	s.ensureFresh()
	s.mu.Lock()
	cp := maps.Clone(s.values)
	s.mu.Unlock()
	return cp
}

// Int returns the integer setting for key clamped to [minVal, maxVal], or def
// (clamped to [minVal, maxVal]) if missing or invalid.
func (s *Store) Int(key string, def, minVal, maxVal int) int {
	raw, ok := s.rawValue(key)
	if !ok {
		return clampOrdered(def, minVal, maxVal)
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return clampOrdered(def, minVal, maxVal)
	}
	return clampOrdered(parsed, minVal, maxVal)
}

// Float64 returns the float64 setting for key clamped to [minVal, maxVal], or
// def (clamped) if missing, invalid, NaN, or infinite.
func (s *Store) Float64(key string, def, minVal, maxVal float64) float64 {
	raw, ok := s.rawValue(key)
	if !ok {
		return clampOrdered(def, minVal, maxVal)
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return clampOrdered(def, minVal, maxVal)
	}
	return clampOrdered(parsed, minVal, maxVal)
}

// Duration returns the time.Duration setting for key clamped to [minVal, maxVal],
// or def (clamped) if missing or unparseable.
func (s *Store) Duration(key string, def, minVal, maxVal time.Duration) time.Duration {
	raw, ok := s.rawValue(key)
	if !ok {
		return clampOrdered(def, minVal, maxVal)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return clampOrdered(def, minVal, maxVal)
	}
	return clampOrdered(parsed, minVal, maxVal)
}

// Bool returns the boolean setting for key, or def if missing or unparseable.
func (s *Store) Bool(key string, def bool) bool {
	raw, ok := s.rawValue(key)
	if !ok {
		return def
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return def
	}
	return parsed
}

// String returns the trimmed non-blank string setting for key, or def if missing or blank.
func (s *Store) String(key, def string) string {
	raw, ok := s.rawValue(key)
	if !ok {
		return def
	}
	return raw
}

func (s *Store) rawValue(key string) (string, bool) {
	s.ensureFresh()
	s.mu.Lock()
	raw, ok := s.values[key]
	s.mu.Unlock()
	if !ok {
		return "", false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	return trimmed, true
}

func (s *Store) ensureFresh() {
	now := s.nowFn()
	s.mu.Lock()
	fresh := s.hasLoaded && !s.stale && s.ttl > 0 && now.Sub(s.loadedAt) < s.ttl
	backingOff := !fresh && s.hasFailed && s.errorBackoff > 0 && now.Sub(s.lastFailAt) < s.errorBackoff
	s.mu.Unlock()
	if !fresh && !backingOff {
		ctx, cancel := context.WithTimeout(context.Background(), s.loadTimeout)
		defer cancel()
		_ = s.Refresh(ctx)
	}
}

func clampOrdered[T cmp.Ordered](v, lo, hi T) T {
	if lo > hi {
		lo, hi = hi, lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
