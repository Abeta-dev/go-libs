// SPDX-License-Identifier: MIT

package runtimesettings

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Kind defines the schema type used by Registry to validate and normalize values.
type Kind string

const (
	// KindInt validates base-10 signed 64-bit integers with optional [Min, Max] bounds.
	KindInt Kind = "int"
	// KindFloat validates finite IEEE-754 float64 numbers with optional [Min, Max] bounds.
	KindFloat Kind = "float"
	// KindBool validates boolean strings accepted by strconv.ParseBool.
	KindBool Kind = "bool"
	// KindString validates trimmed UTF-8 string values without embedded NUL bytes.
	KindString Kind = "string"
	// KindDuration validates Go time.Duration strings with optional [Min, Max] nanosecond bounds.
	KindDuration Kind = "duration"
	// KindEnum validates membership in Definition.Options.
	KindEnum Kind = "enum"

	// RedactedValue replaces secret setting values in Registry views and HTTP responses.
	RedactedValue = "***"

	// maxInt64PlusOneFloat is 2^63, which is represented exactly in IEEE-754 float64.
	maxInt64PlusOneFloat = 9223372036854775808.0
)

// Valid reports whether k is one of the supported runtime setting kinds.
func (k Kind) Valid() bool {
	switch k {
	case KindInt, KindFloat, KindBool, KindString, KindDuration, KindEnum:
		return true
	default:
		return false
	}
}

var (
	// ErrNilStore is returned by NewRegistry (or Registry methods on nil/uninitialized receivers) when store is nil.
	ErrNilStore = errors.New("runtimesettings: store must not be nil")
	// ErrUnknownKey is returned when a setting key is not registered in a Registry.
	ErrUnknownKey = errors.New("runtimesettings: unknown key")
	// ErrInvalidDefinition is returned by NewRegistry when a Definition fails schema validation.
	ErrInvalidDefinition = errors.New("runtimesettings: invalid definition")
	// ErrInvalidValue is returned when a raw value fails schema or bounds validation.
	ErrInvalidValue = errors.New("runtimesettings: invalid value")
	// ErrReadOnlySource is returned by Set or Reset when no WritableSource is configured.
	ErrReadOnlySource = errors.New("runtimesettings: source is read-only")
)

// Definition describes the schema, bounds, default value, and redaction policy
// for a single runtime setting managed by a Registry.
//
// For KindInt and KindFloat, Min and Max bound the parsed numeric value.
// For KindDuration, Min and Max bound the parsed time.Duration in nanoseconds
// (matching float64(time.Duration), e.g., float64(time.Second)).
type Definition struct {
	Key         string   `json:"key"`
	Group       string   `json:"group,omitempty"`
	Description string   `json:"description,omitempty"`
	Kind        Kind     `json:"kind"`
	Unit        string   `json:"unit,omitempty"`
	Default     string   `json:"default"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Options     []string `json:"options,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
}

// Entry pairs a Definition with its effective runtime value and override state.
// When Definition.Secret is true, Value (and any non-empty Default) is masked
// as RedactedValue and enum Options are redacted.
type Entry struct {
	Definition
	Value      string `json:"value"`
	Overridden bool   `json:"overridden"`
}

// WritableSource extends Source with write and delete operations for persisting
// runtime setting overrides.
type WritableSource interface {
	Source
	Set(ctx context.Context, key, value, updatedBy string) error
	Delete(ctx context.Context, key string) error
}

// WritableMapSource is a thread-safe in-memory WritableSource implementation
// suited for tests and local development.
type WritableMapSource struct {
	mu        sync.RWMutex
	values    map[string]string
	updatedBy map[string]string
}

var _ WritableSource = (*WritableMapSource)(nil)

// NewWritableMapSource creates a WritableMapSource seeded with a defensive copy of initial.
func NewWritableMapSource(initial map[string]string) *WritableMapSource {
	cp := make(map[string]string, len(initial))
	maps.Copy(cp, initial)
	return &WritableMapSource{
		values:    cp,
		updatedBy: make(map[string]string),
	}
}

// Load returns a defensive copy of all stored overrides.
func (m *WritableMapSource) Load(ctx context.Context) (map[string]string, error) {
	if m == nil {
		return nil, ErrNilSource
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	cp := make(map[string]string, len(m.values))
	maps.Copy(cp, m.values)
	m.mu.RUnlock()
	return cp, nil
}

// Set writes or updates a single override key and records the acting principal.
func (m *WritableMapSource) Set(ctx context.Context, key, value, updatedBy string) error {
	if m == nil {
		return ErrNilSource
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.values == nil {
		m.values = make(map[string]string)
	}
	if m.updatedBy == nil {
		m.updatedBy = make(map[string]string)
	}
	m.values[key] = value
	m.updatedBy[key] = updatedBy
	m.mu.Unlock()
	return nil
}

// Delete removes key and its actor metadata from the WritableMapSource.
func (m *WritableMapSource) Delete(ctx context.Context, key string) error {
	if m == nil {
		return ErrNilSource
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.values, key)
	delete(m.updatedBy, key)
	m.mu.Unlock()
	return nil
}

// UpdatedBy returns the actor string recorded by the last Set for key, or "".
func (m *WritableMapSource) UpdatedBy(key string) string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	actor := m.updatedBy[key]
	m.mu.RUnlock()
	return actor
}

// Registry enforces schema validation, bounds, enum membership, secret masking,
// and immediate cache invalidation/refresh on top of a Store and optional WritableSource.
type Registry struct {
	store  *Store
	writer WritableSource
	defs   []Definition
	byKey  map[string]Definition
}

// NewRegistry constructs a schema-validated Registry backed by store and an
// optional writer. When writer is nil, the Registry operates in read-only mode
// and Set/Reset fail closed with ErrReadOnlySource.
func NewRegistry(store *Store, writer WritableSource, defs []Definition) (*Registry, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	sorted := make([]Definition, 0, len(defs))
	byKey := make(map[string]Definition, len(defs))
	for i := range defs {
		prepared, err := prepareDefinition(&defs[i])
		if err != nil {
			return nil, err
		}
		if _, exists := byKey[prepared.Key]; exists {
			return nil, fmt.Errorf("%w: duplicate key %q", ErrInvalidDefinition, prepared.Key)
		}
		byKey[prepared.Key] = prepared
		sorted = append(sorted, prepared)
	}
	slices.SortFunc(sorted, func(a, b Definition) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return &Registry{
		store:  store,
		writer: writer,
		defs:   sorted,
		byKey:  byKey,
	}, nil
}

func (r *Registry) isInitialized() bool {
	return r != nil && r.store != nil
}

func (r *Registry) isReadOnly() bool {
	return !r.isInitialized() || r.writer == nil
}

// Validate checks rawValue against the registered Definition for key and
// returns its canonical normalized string representation.
func (r *Registry) Validate(key, rawValue string) (string, error) {
	if !r.isInitialized() {
		return "", ErrNilStore
	}
	def, ok := r.byKey[key]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownKey, key)
	}
	return validateValue(&def, rawValue)
}

// Set validates rawValue, writes the normalized value to the WritableSource,
// and immediately invalidates and refreshes the underlying Store. If persistence
// succeeds but the subsequent Store.Refresh returns an error, the committed
// Entry is returned alongside that error.
func (r *Registry) Set(ctx context.Context, key, rawValue, actor string) (Entry, error) {
	ctx, def, err := r.prepareWrite(ctx, key)
	if err != nil {
		return Entry{}, err
	}
	normalized, err := validateValue(&def, rawValue)
	if err != nil {
		return Entry{}, err
	}
	if err := r.writer.Set(ctx, key, normalized, actor); err != nil {
		return Entry{}, err
	}
	return r.refreshAndEntry(ctx, &def, normalized, true)
}

// Reset deletes the override for key via the WritableSource, immediately
// invalidates and refreshes the underlying Store, and returns the default Entry.
// If deletion succeeds but Store.Refresh fails, the default Entry is returned
// alongside the refresh error.
func (r *Registry) Reset(ctx context.Context, key string) (Entry, error) {
	ctx, def, err := r.prepareWrite(ctx, key)
	if err != nil {
		return Entry{}, err
	}
	if err := r.writer.Delete(ctx, key); err != nil {
		return Entry{}, err
	}
	return r.refreshAndEntry(ctx, &def, def.Default, false)
}

func (r *Registry) prepareWrite(ctx context.Context, key string) (context.Context, Definition, error) {
	if !r.isInitialized() {
		return nil, Definition{}, ErrNilStore
	}
	if r.writer == nil {
		return nil, Definition{}, ErrReadOnlySource
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, Definition{}, err
	}
	def, ok := r.byKey[key]
	if !ok {
		return nil, Definition{}, fmt.Errorf("%w: %q", ErrUnknownKey, key)
	}
	return ctx, def, nil
}

func (r *Registry) refreshAndEntry(ctx context.Context, def *Definition, value string, overridden bool) (Entry, error) {
	r.store.Invalidate()
	refreshErr := r.store.Refresh(ctx)
	return makeEntry(def, value, overridden), refreshErr
}

// Get returns the current Entry for key with effective value and secret redaction.
func (r *Registry) Get(key string) (Entry, error) {
	if !r.isInitialized() {
		return Entry{}, ErrNilStore
	}
	def, ok := r.byKey[key]
	if !ok {
		return Entry{}, fmt.Errorf("%w: %q", ErrUnknownKey, key)
	}
	snap := r.store.Snapshot()
	if val, overridden := snap[def.Key]; overridden {
		return makeEntry(&def, val, true), nil
	}
	return makeEntry(&def, def.Default, false), nil
}

// List returns all registered settings sorted deterministically by Key with
// effective values, override flags, and secret masking applied.
func (r *Registry) List() []Entry {
	if !r.isInitialized() {
		return []Entry{}
	}
	snap := r.store.Snapshot()
	entries := make([]Entry, 0, len(r.defs))
	for i := range r.defs {
		def := &r.defs[i]
		if val, overridden := snap[def.Key]; overridden {
			entries = append(entries, makeEntry(def, val, true))
		} else {
			entries = append(entries, makeEntry(def, def.Default, false))
		}
	}
	return entries
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func prepareDefinition(raw *Definition) (Definition, error) {
	if err := validateDefinitionKey(raw.Key); err != nil {
		return Definition{}, err
	}
	if !raw.Kind.Valid() {
		return Definition{}, fmt.Errorf("%w: unsupported kind %q for key %q", ErrInvalidDefinition, raw.Kind, raw.Key)
	}
	if err := validateBounds(raw); err != nil {
		return Definition{}, err
	}
	opts, err := validateEnumOptions(raw)
	if err != nil {
		return Definition{}, err
	}
	def := cloneDefinition(raw)
	def.Options = opts
	normalizedDefault, err := validateValue(&def, def.Default)
	if err != nil {
		return Definition{}, fmt.Errorf("%w: invalid default for key %q: %w", ErrInvalidDefinition, def.Key, err)
	}
	def.Default = normalizedDefault
	return def, nil
}

func validateDefinitionKey(key string) error {
	if key == "" || key == "." || key == ".." {
		return fmt.Errorf("%w: key %q is invalid", ErrInvalidDefinition, key)
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) || isUnsafeKeyChar(r) {
			return fmt.Errorf("%w: key %q contains forbidden characters", ErrInvalidDefinition, key)
		}
	}
	return nil
}

func isUnsafeKeyChar(r rune) bool {
	switch r {
	case '/', '\\', '?', '#', '%':
		return true
	default:
		return false
	}
}

func validateBounds(def *Definition) error {
	supportsBounds := def.Kind == KindInt || def.Kind == KindFloat || def.Kind == KindDuration
	if !supportsBounds {
		if def.Min != nil || def.Max != nil {
			return fmt.Errorf("%w: min/max bounds are not supported for kind %q on key %q", ErrInvalidDefinition, def.Kind, def.Key)
		}
		return nil
	}
	if def.Min != nil && (math.IsNaN(*def.Min) || math.IsInf(*def.Min, 0)) {
		return fmt.Errorf("%w: non-finite min bound on key %q", ErrInvalidDefinition, def.Key)
	}
	if def.Max != nil && (math.IsNaN(*def.Max) || math.IsInf(*def.Max, 0)) {
		return fmt.Errorf("%w: non-finite max bound on key %q", ErrInvalidDefinition, def.Key)
	}
	if def.Min != nil && def.Max != nil && *def.Min > *def.Max {
		return fmt.Errorf("%w: min (%g) exceeds max (%g) on key %q", ErrInvalidDefinition, *def.Min, *def.Max, def.Key)
	}
	return nil
}

func validateEnumOptions(def *Definition) ([]string, error) {
	if def.Kind != KindEnum {
		if len(def.Options) > 0 {
			return nil, fmt.Errorf("%w: options are only supported for enum kind on key %q", ErrInvalidDefinition, def.Key)
		}
		return nil, nil
	}
	if len(def.Options) == 0 {
		return nil, fmt.Errorf("%w: enum key %q requires at least one option", ErrInvalidDefinition, def.Key)
	}
	seen := make(map[string]struct{}, len(def.Options))
	opts := make([]string, 0, len(def.Options))
	for _, opt := range def.Options {
		trimmed := strings.TrimSpace(opt)
		if trimmed == "" || trimmed != opt {
			return nil, fmt.Errorf("%w: enum option on key %q must be non-blank and trimmed", ErrInvalidDefinition, def.Key)
		}
		if _, dup := seen[opt]; dup {
			return nil, fmt.Errorf("%w: duplicate enum option %q on key %q", ErrInvalidDefinition, opt, def.Key)
		}
		seen[opt] = struct{}{}
		opts = append(opts, opt)
	}
	return opts, nil
}

func validateValue(def *Definition, rawValue string) (string, error) {
	trimmed := strings.TrimSpace(rawValue)
	switch def.Kind {
	case KindInt:
		return validateIntValue(def, trimmed)
	case KindFloat:
		return validateFloatValue(def, trimmed)
	case KindBool:
		v, err := strconv.ParseBool(trimmed)
		if err != nil {
			return "", fmt.Errorf("%w: %q must be a boolean", ErrInvalidValue, def.Key)
		}
		return strconv.FormatBool(v), nil
	case KindString:
		if !utf8.ValidString(trimmed) || strings.IndexByte(trimmed, 0) >= 0 {
			return "", fmt.Errorf("%w: %q must be valid UTF-8 without NUL bytes", ErrInvalidValue, def.Key)
		}
		return trimmed, nil
	case KindDuration:
		return validateDurationValue(def, trimmed)
	default: // KindEnum (validated at registration)
		if !slices.Contains(def.Options, trimmed) {
			if def.Secret {
				return "", fmt.Errorf("%w: %q is not an allowed option", ErrInvalidValue, def.Key)
			}
			return "", fmt.Errorf("%w: %q must be one of %v", ErrInvalidValue, def.Key, def.Options)
		}
		return trimmed, nil
	}
}

func validateIntValue(def *Definition, trimmed string) (string, error) {
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return "", fmt.Errorf("%w: %q must be an integer", ErrInvalidValue, def.Key)
	}
	if err := checkInt64Bounds(def.Key, v, def.Min, def.Max); err != nil {
		return "", err
	}
	return strconv.FormatInt(v, 10), nil
}

func validateFloatValue(def *Definition, trimmed string) (string, error) {
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return "", fmt.Errorf("%w: %q must be a finite number", ErrInvalidValue, def.Key)
	}
	if err := checkBounds(def.Key, v, def.Min, def.Max); err != nil {
		return "", err
	}
	if v == 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'g', -1, 64), nil
}

func validateDurationValue(def *Definition, trimmed string) (string, error) {
	v, err := time.ParseDuration(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %q must be a valid duration", ErrInvalidValue, def.Key)
	}
	if err := checkInt64Bounds(def.Key, int64(v), def.Min, def.Max); err != nil {
		return "", err
	}
	return v.String(), nil
}

func checkBounds(key string, val float64, minBound, maxBound *float64) error {
	if minBound != nil && val < *minBound {
		return fmt.Errorf("%w: %q is below minimum %g", ErrInvalidValue, key, *minBound)
	}
	if maxBound != nil && val > *maxBound {
		return fmt.Errorf("%w: %q exceeds maximum %g", ErrInvalidValue, key, *maxBound)
	}
	return nil
}

func checkInt64Bounds(key string, val int64, minBound, maxBound *float64) error {
	if minBound != nil && int64BelowFloat(val, *minBound) {
		return fmt.Errorf("%w: %q is below minimum %g", ErrInvalidValue, key, *minBound)
	}
	if maxBound != nil && int64AboveFloat(val, *maxBound) {
		return fmt.Errorf("%w: %q exceeds maximum %g", ErrInvalidValue, key, *maxBound)
	}
	return nil
}

func int64BelowFloat(val int64, bound float64) bool {
	if bound >= maxInt64PlusOneFloat {
		return true
	}
	if bound < -maxInt64PlusOneFloat {
		return false
	}
	return val < int64(math.Ceil(bound))
}

func int64AboveFloat(val int64, bound float64) bool {
	if bound >= maxInt64PlusOneFloat {
		return false
	}
	if bound < -maxInt64PlusOneFloat {
		return true
	}
	return val > int64(math.Floor(bound))
}

func cloneDefinition(def *Definition) Definition {
	cp := *def
	if def.Min != nil {
		v := *def.Min
		cp.Min = &v
	}
	if def.Max != nil {
		v := *def.Max
		cp.Max = &v
	}
	if len(def.Options) > 0 {
		cp.Options = slices.Clone(def.Options)
	}
	return cp
}

func makeEntry(def *Definition, value string, overridden bool) Entry {
	cp := cloneDefinition(def)
	if cp.Secret {
		value = RedactedValue
		if cp.Default != "" {
			cp.Default = RedactedValue
		}
		cp.Options = nil
	}
	return Entry{
		Definition: cp,
		Value:      value,
		Overridden: overridden,
	}
}
