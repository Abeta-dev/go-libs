// SPDX-License-Identifier: MIT

package featureflag

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DefaultTTL is the default cache lifetime used by Registry when WithTTL is not provided.
const DefaultTTL = 15 * time.Second

// maxCachedOverrideTenants bounds Registry's per-tenant override cache size.
var maxCachedOverrideTenants = 4096

// Source identifies which evaluation rule produced a Decision.
type Source string

const (
	// SourceTenantOverride indicates an explicit per-tenant override decided the flag.
	SourceTenantOverride Source = "tenant_override"
	// SourceGlobalDisabled indicates the flag is globally disabled.
	SourceGlobalDisabled Source = "global_disabled"
	// SourceGlobalEnabled indicates the flag is globally enabled at 100% rollout.
	SourceGlobalEnabled Source = "global_enabled"
	// SourceRolloutZero indicates the flag is globally enabled with 0% rollout.
	SourceRolloutZero Source = "rollout_zero"
	// SourceRolloutBucket indicates deterministic percentage bucketing decided the flag.
	SourceRolloutBucket Source = "rollout_bucket"
	// SourceDefault indicates no matching flag was found or a fallback default applied.
	SourceDefault Source = "default"
)

var (
	// ErrFlagNotFound is returned when a requested flag key does not exist in the store.
	ErrFlagNotFound = errors.New("featureflag: flag not found")
	// ErrInvalidFlagKey is returned when a flag key is blank or contains whitespace or control characters.
	ErrInvalidFlagKey = errors.New("featureflag: invalid flag key")
	// ErrInvalidRolloutPct is returned when a flag rollout percentage is outside [0, 100].
	ErrInvalidRolloutPct = errors.New("featureflag: rollout percentage must be between 0 and 100")
	// ErrEmptyTenantID is returned when a tenant-scoped operation receives a blank tenant ID.
	ErrEmptyTenantID = errors.New("featureflag: tenant ID must not be empty")
)

// Flag defines a globally managed feature flag with deterministic percentage rollout.
type Flag struct {
	Key         string    `json:"key"`
	Category    string    `json:"category,omitempty"`
	Description string    `json:"description,omitempty"`
	Enabled     bool      `json:"enabled"`
	RolloutPct  int       `json:"rollout_pct"`
	DefaultOn   bool      `json:"default_on"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Override defines an explicit per-tenant override for a single feature flag.
type Override struct {
	TenantID  string    `json:"tenant_id"`
	FlagKey   string    `json:"flag_key"`
	Enabled   bool      `json:"enabled"`
	Reason    string    `json:"reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Decision captures the deterministic evaluation outcome and provenance of a flag check.
type Decision struct {
	FlagKey    string `json:"flag_key"`
	Enabled    bool   `json:"enabled"`
	Source     Source `json:"source"`
	RolloutPct int    `json:"rollout_pct"`
	Bucket     int    `json:"bucket"`
}

// Store defines the Ports & Adapters persistence contract for flags and tenant overrides.
type Store interface {
	LoadFlags(ctx context.Context) ([]Flag, error)
	LoadOverrides(ctx context.Context, tenantID string) ([]Override, error)
	UpsertFlag(ctx context.Context, flag Flag) error
	SetOverride(ctx context.Context, override Override) error
	DeleteOverride(ctx context.Context, tenantID, flagKey string) error
}

// Bucket returns a deterministic rollout bucket in [0, 99] computed from the
// SHA-256 digest of "<trimmed tenantID>:<trimmed flagKey>".
// Uses a stack buffer for keys up to 128 bytes to avoid heap allocations on hot paths.
func Bucket(tenantID, flagKey string) int {
	tid := strings.TrimSpace(tenantID)
	key := strings.TrimSpace(flagKey)
	totalLen := len(tid) + 1 + len(key)

	var sum [sha256.Size]byte
	var stackBuf [128]byte
	if totalLen <= len(stackBuf) {
		n := copy(stackBuf[:], tid)
		stackBuf[n] = ':'
		copy(stackBuf[n+1:], key)
		sum = sha256.Sum256(stackBuf[:totalLen])
	} else {
		buf := make([]byte, totalLen)
		n := copy(buf, tid)
		buf[n] = ':'
		copy(buf[n+1:], key)
		sum = sha256.Sum256(buf)
	}
	return int(binary.BigEndian.Uint32(sum[:4]) % 100)
}

func normalizeTenantID(tenantID string) (string, error) {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "", ErrEmptyTenantID
	}
	return tid, nil
}

func sortFlagsByKey(flags []Flag) {
	slices.SortFunc(flags, func(a, b Flag) int {
		return cmp.Compare(a.Key, b.Key)
	})
}

func validateFlagKey(key string) (string, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return "", ErrInvalidFlagKey
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrInvalidFlagKey
		}
	}
	return trimmed, nil
}

func validateRolloutPct(pct int) error {
	if pct < 0 || pct > 100 {
		return ErrInvalidRolloutPct
	}
	return nil
}

// MemoryStore is a thread-safe in-memory reference implementation of Store.
type MemoryStore struct {
	mu        sync.RWMutex
	flags     map[string]Flag
	overrides map[string]map[string]Override
}

// NewMemoryStore allocates a thread-safe MemoryStore pre-populated with initial flags.
// Initial flags with invalid keys or out-of-range rollout percentages are ignored.
func NewMemoryStore(initial ...Flag) *MemoryStore {
	ms := &MemoryStore{
		flags:     make(map[string]Flag, len(initial)),
		overrides: make(map[string]map[string]Override),
	}
	for _, f := range initial {
		key, err := validateFlagKey(f.Key)
		if err != nil || validateRolloutPct(f.RolloutPct) != nil {
			continue
		}
		f.Key = key
		ms.flags[key] = f
	}
	return ms
}

// LoadFlags returns all stored flags sorted lexicographically by Key.
func (s *MemoryStore) LoadFlags(ctx context.Context) ([]Flag, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	out := make([]Flag, 0, len(s.flags))
	for _, f := range s.flags {
		out = append(out, f)
	}
	s.mu.RUnlock()
	sortFlagsByKey(out)
	return out, nil
}

// LoadOverrides returns all stored overrides for tenantID sorted by FlagKey.
func (s *MemoryStore) LoadOverrides(ctx context.Context, tenantID string) ([]Override, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tid, err := normalizeTenantID(tenantID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	tenantOverrides := s.overrides[tid]
	out := make([]Override, 0, len(tenantOverrides))
	for _, ov := range tenantOverrides {
		out = append(out, ov)
	}
	s.mu.RUnlock()
	slices.SortFunc(out, func(a, b Override) int {
		return cmp.Compare(a.FlagKey, b.FlagKey)
	})
	return out, nil
}

// UpsertFlag validates and stores flag in memory.
func (s *MemoryStore) UpsertFlag(ctx context.Context, flag Flag) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := validateFlagKey(flag.Key)
	if err != nil {
		return err
	}
	if err := validateRolloutPct(flag.RolloutPct); err != nil {
		return err
	}
	flag.Key = key
	if flag.UpdatedAt.IsZero() {
		flag.UpdatedAt = time.Now().UTC()
	}
	s.mu.Lock()
	s.flags[key] = flag
	s.mu.Unlock()
	return nil
}

// SetOverride validates and stores a tenant-specific override in memory.
func (s *MemoryStore) SetOverride(ctx context.Context, override Override) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tid, err := normalizeTenantID(override.TenantID)
	if err != nil {
		return err
	}
	key, err := validateFlagKey(override.FlagKey)
	if err != nil {
		return err
	}
	override.TenantID = tid
	override.FlagKey = key
	if override.UpdatedAt.IsZero() {
		override.UpdatedAt = time.Now().UTC()
	}
	s.mu.Lock()
	perTenant, ok := s.overrides[tid]
	if !ok {
		perTenant = make(map[string]Override)
		s.overrides[tid] = perTenant
	}
	perTenant[key] = override
	s.mu.Unlock()
	return nil
}

// DeleteOverride removes an override for tenantID and flagKey if present.
func (s *MemoryStore) DeleteOverride(ctx context.Context, tenantID, flagKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tid, err := normalizeTenantID(tenantID)
	if err != nil {
		return err
	}
	key, err := validateFlagKey(flagKey)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if perTenant, ok := s.overrides[tid]; ok {
		delete(perTenant, key)
		if len(perTenant) == 0 {
			delete(s.overrides, tid)
		}
	}
	s.mu.Unlock()
	return nil
}

// Option configures a Registry created by NewRegistry.
type Option func(*Registry)

// WithTTL sets the cache lifetime for loaded flags and tenant overrides.
// Non-positive durations are ignored and DefaultTTL (15s) is retained.
func WithTTL(ttl time.Duration) Option {
	return func(r *Registry) {
		if ttl > 0 {
			r.ttl = ttl
		}
	}
}

// WithNow overrides the clock function used for TTL expiration and timestamps.
// A nil function is ignored.
func WithNow(fn func() time.Time) Option {
	return func(r *Registry) {
		if fn != nil {
			r.now = fn
		}
	}
}

type cachedOverrides struct {
	items     map[string]Override
	expiresAt time.Time
}

// Registry evaluates feature flags backed by a Store with a thread-safe TTL cache
// and instant write-through invalidation.
type Registry struct {
	store Store
	ttl   time.Duration
	now   func() time.Time

	mu             sync.RWMutex
	flags          map[string]Flag
	flagsFresh     bool
	flagsExpiresAt time.Time
	flagsGen       uint64
	overrides      map[string]cachedOverrides
	overrideGen    uint64
}

// NewRegistry creates a Registry backed by store. If store is nil, a fresh
// MemoryStore is used.
func NewRegistry(store Store, opts ...Option) *Registry {
	if store == nil {
		store = NewMemoryStore()
	}
	r := &Registry{
		store:     store,
		ttl:       DefaultTTL,
		now:       time.Now,
		overrides: make(map[string]cachedOverrides),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Evaluate determines whether flagKey is enabled for tenantID and returns the
// Decision with full evaluation provenance.
//
// Precedence:
//  1. Explicit tenant override -> SourceTenantOverride
//  2. Global flag disabled (!flag.Enabled) -> SourceGlobalDisabled
//  3. Zero rollout (flag.RolloutPct <= 0) -> SourceRolloutZero
//  4. Full rollout (flag.RolloutPct >= 100) -> SourceGlobalEnabled
//  5. Deterministic bucket (Bucket(tenantID, key) < flag.RolloutPct) -> SourceRolloutBucket
func (r *Registry) Evaluate(ctx context.Context, tenantID, flagKey string) (Decision, error) {
	key, err := validateFlagKey(flagKey)
	if err != nil {
		return Decision{}, err
	}
	flags, err := r.getFlags(ctx)
	if err != nil {
		return Decision{}, err
	}
	flag, ok := flags[key]
	if !ok {
		return Decision{
			FlagKey: key,
			Enabled: false,
			Source:  SourceDefault,
		}, ErrFlagNotFound
	}
	tid := strings.TrimSpace(tenantID)
	var overrides map[string]Override
	if tid != "" {
		overrides, err = r.getOverrides(ctx, tid)
		if err != nil {
			return Decision{}, err
		}
	}
	return evaluateFlag(flag, tid, overrides), nil
}

// IsEnabled returns whether flagKey is enabled for tenantID, failing safe to
// the cached flag's DefaultOn value on store errors, or false if the flag is unknown.
func (r *Registry) IsEnabled(ctx context.Context, tenantID, flagKey string) bool {
	decision, err := r.Evaluate(ctx, tenantID, flagKey)
	if err == nil {
		return decision.Enabled
	}
	key := strings.TrimSpace(flagKey)
	r.mu.RLock()
	flag, ok := r.flags[key]
	r.mu.RUnlock()
	if ok {
		return flag.DefaultOn
	}
	return false
}

// ResolveAll evaluates every defined flag for tenantID and returns decisions keyed by flag key.
func (r *Registry) ResolveAll(ctx context.Context, tenantID string) (map[string]Decision, error) {
	flags, err := r.getFlags(ctx)
	if err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(tenantID)
	var overrides map[string]Override
	if tid != "" {
		overrides, err = r.getOverrides(ctx, tid)
		if err != nil {
			return nil, err
		}
	}
	decisions := make(map[string]Decision, len(flags))
	for key, flag := range flags {
		decisions[key] = evaluateFlag(flag, tid, overrides)
	}
	return decisions, nil
}

// ListFlags returns all defined flags sorted lexicographically by Key.
func (r *Registry) ListFlags(ctx context.Context) ([]Flag, error) {
	flags, err := r.getFlags(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Flag, 0, len(flags))
	for _, flag := range flags {
		out = append(out, flag)
	}
	sortFlagsByKey(out)
	return out, nil
}

// UpsertFlag validates and persists flag through the backing Store and immediately
// invalidates the cached flag catalog.
func (r *Registry) UpsertFlag(ctx context.Context, flag Flag) error {
	key, err := validateFlagKey(flag.Key)
	if err != nil {
		return err
	}
	if err := validateRolloutPct(flag.RolloutPct); err != nil {
		return err
	}
	flag.Key = key
	if flag.UpdatedAt.IsZero() {
		flag.UpdatedAt = r.now().UTC()
	}
	if err := r.store.UpsertFlag(ctx, flag); err != nil {
		return err
	}
	r.mu.Lock()
	r.flagsFresh = false
	r.flagsGen++
	r.mu.Unlock()
	return nil
}

// SetTenantOverride validates and persists a per-tenant override and immediately
// invalidates that tenant's cached overrides.
func (r *Registry) SetTenantOverride(ctx context.Context, override Override) error {
	tid, err := normalizeTenantID(override.TenantID)
	if err != nil {
		return err
	}
	key, err := validateFlagKey(override.FlagKey)
	if err != nil {
		return err
	}
	override.TenantID = tid
	override.FlagKey = key
	if override.UpdatedAt.IsZero() {
		override.UpdatedAt = r.now().UTC()
	}
	if err := r.store.SetOverride(ctx, override); err != nil {
		return err
	}
	r.InvalidateTenant(tid)
	return nil
}

// DeleteTenantOverride removes a per-tenant override and immediately invalidates
// that tenant's cached overrides.
func (r *Registry) DeleteTenantOverride(ctx context.Context, tenantID, flagKey string) error {
	tid, err := normalizeTenantID(tenantID)
	if err != nil {
		return err
	}
	key, err := validateFlagKey(flagKey)
	if err != nil {
		return err
	}
	if err := r.store.DeleteOverride(ctx, tid, key); err != nil {
		return err
	}
	r.InvalidateTenant(tid)
	return nil
}

// Invalidate marks the global flag cache stale and evicts all cached tenant overrides.
func (r *Registry) Invalidate() {
	r.mu.Lock()
	r.flagsFresh = false
	r.flagsGen++
	clear(r.overrides)
	r.overrideGen++
	r.mu.Unlock()
}

// InvalidateTenant evicts cached overrides for a single tenant.
func (r *Registry) InvalidateTenant(tenantID string) {
	tid := strings.TrimSpace(tenantID)
	r.mu.Lock()
	delete(r.overrides, tid)
	r.overrideGen++
	r.mu.Unlock()
}

func (r *Registry) getFlags(ctx context.Context) (map[string]Flag, error) {
	now := r.now()
	r.mu.RLock()
	if r.flagsFresh && now.Before(r.flagsExpiresAt) {
		cached := r.flags
		r.mu.RUnlock()
		return cached, nil
	}
	gen := r.flagsGen
	r.mu.RUnlock()

	list, err := r.store.LoadFlags(ctx)
	if err != nil {
		return nil, err
	}

	loaded := make(map[string]Flag, len(list))
	for _, f := range list {
		if key, err := validateFlagKey(f.Key); err == nil {
			f.Key = key
			loaded[key] = f
		}
	}

	r.mu.Lock()
	if r.flagsGen == gen {
		r.flags = loaded
		r.flagsFresh = true
		r.flagsExpiresAt = r.now().Add(r.ttl)
	}
	r.mu.Unlock()
	return loaded, nil
}

func (r *Registry) getOverrides(ctx context.Context, tenantID string) (map[string]Override, error) {
	now := r.now()
	r.mu.RLock()
	if entry, ok := r.overrides[tenantID]; ok && now.Before(entry.expiresAt) {
		cached := entry.items
		r.mu.RUnlock()
		return cached, nil
	}
	gen := r.overrideGen
	r.mu.RUnlock()

	list, err := r.store.LoadOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	loaded := make(map[string]Override, len(list))
	for _, ov := range list {
		if key, err := validateFlagKey(ov.FlagKey); err == nil {
			ov.FlagKey = key
			loaded[key] = ov
		}
	}

	r.mu.Lock()
	if r.overrideGen == gen {
		writeNow := r.now()
		if len(r.overrides) >= maxCachedOverrideTenants {
			for tid, entry := range r.overrides {
				if !writeNow.Before(entry.expiresAt) {
					delete(r.overrides, tid)
				}
			}
			if len(r.overrides) >= maxCachedOverrideTenants {
				clear(r.overrides)
			}
		}
		r.overrides[tenantID] = cachedOverrides{
			items:     loaded,
			expiresAt: writeNow.Add(r.ttl),
		}
	}
	r.mu.Unlock()
	return loaded, nil
}

func evaluateFlag(flag Flag, tenantID string, overrides map[string]Override) Decision {
	bucket := Bucket(tenantID, flag.Key)
	if ov, ok := overrides[flag.Key]; ok {
		return Decision{
			FlagKey:    flag.Key,
			Enabled:    ov.Enabled,
			Source:     SourceTenantOverride,
			RolloutPct: flag.RolloutPct,
			Bucket:     bucket,
		}
	}
	if !flag.Enabled {
		return Decision{
			FlagKey:    flag.Key,
			Enabled:    false,
			Source:     SourceGlobalDisabled,
			RolloutPct: flag.RolloutPct,
			Bucket:     bucket,
		}
	}
	if flag.RolloutPct <= 0 {
		return Decision{
			FlagKey:    flag.Key,
			Enabled:    false,
			Source:     SourceRolloutZero,
			RolloutPct: flag.RolloutPct,
			Bucket:     bucket,
		}
	}
	if flag.RolloutPct >= 100 {
		return Decision{
			FlagKey:    flag.Key,
			Enabled:    true,
			Source:     SourceGlobalEnabled,
			RolloutPct: flag.RolloutPct,
			Bucket:     bucket,
		}
	}
	return Decision{
		FlagKey:    flag.Key,
		Enabled:    bucket < flag.RolloutPct,
		Source:     SourceRolloutBucket,
		RolloutPct: flag.RolloutPct,
		Bucket:     bucket,
	}
}
