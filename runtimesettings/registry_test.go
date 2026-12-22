// SPDX-License-Identifier: MIT

package runtimesettings_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/runtimesettings"
)

func floatPtr(v float64) *float64 { return &v }

func sampleDefinitions() []runtimesettings.Definition {
	return []runtimesettings.Definition{
		{
			Key:         "worker.concurrency",
			Group:       "worker",
			Description: "Maximum worker goroutines",
			Kind:        runtimesettings.KindInt,
			Unit:        "count",
			Default:     "16",
			Min:         floatPtr(1),
			Max:         floatPtr(256),
		},
		{
			Key:         "telemetry.sample_rate",
			Group:       "telemetry",
			Description: "Trace sampling ratio",
			Kind:        runtimesettings.KindFloat,
			Unit:        "ratio",
			Default:     "0.25",
			Min:         floatPtr(0),
			Max:         floatPtr(1),
		},
		{
			Key:         "feature.audit_enabled",
			Group:       "feature",
			Description: "Enable verbose audit trail",
			Kind:        runtimesettings.KindBool,
			Default:     "true",
		},
		{
			Key:         "app.region",
			Group:       "app",
			Description: "Primary service region",
			Kind:        runtimesettings.KindString,
			Default:     "ap-south-1",
		},
		{
			Key:         "http.request_timeout",
			Group:       "http",
			Description: "Upstream request timeout",
			Kind:        runtimesettings.KindDuration,
			Unit:        "duration",
			Default:     "5s",
			Min:         floatPtr(float64(100 * time.Millisecond)),
			Max:         floatPtr(float64(time.Minute)),
		},
		{
			Key:         "stream.transport",
			Group:       "stream",
			Description: "Realtime delivery mode",
			Kind:        runtimesettings.KindEnum,
			Default:     "sse",
			Options:     []string{"sse", "poll"},
		},
		{
			Key:         "webhook.signing_secret",
			Group:       "security",
			Description: "Outbound webhook HMAC secret",
			Kind:        runtimesettings.KindString,
			Default:     "default-secret-val",
			Secret:      true,
		},
		{
			Key:         "webhook.secondary_secret",
			Group:       "security",
			Description: "Optional rotation secret",
			Kind:        runtimesettings.KindString,
			Default:     "",
			Secret:      true,
		},
	}
}

func TestWritableMapSource(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	// Zero-value WritableMapSource initializes lazily and handles canceled contexts.
	var zero runtimesettings.WritableMapSource
	if _, err := zero.Load(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("zero.Load(canceled) = %v", err)
	}
	if err := zero.Set(canceled, "k", "v", "actor"); !errors.Is(err, context.Canceled) {
		t.Fatalf("zero.Set(canceled) = %v", err)
	}
	if err := zero.Delete(canceled, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("zero.Delete(canceled) = %v", err)
	}
	if loaded, err := zero.Load(ctx); err != nil || len(loaded) != 0 {
		t.Fatalf("zero.Load() = (%v, %v), want empty map", loaded, err)
	}
	if err := zero.Set(ctx, "k", "v", "admin-1"); err != nil {
		t.Fatalf("zero.Set: %v", err)
	}
	if got := zero.UpdatedBy("k"); got != "admin-1" {
		t.Fatalf("UpdatedBy = %q, want admin-1", got)
	}
	if err := zero.Delete(ctx, "k"); err != nil {
		t.Fatalf("zero.Delete: %v", err)
	}
	if got := zero.UpdatedBy("k"); got != "" {
		t.Fatalf("UpdatedBy after Delete = %q, want empty", got)
	}

	// Seeded WritableMapSource makes defensive copies on construction and Load.
	seed := map[string]string{"a": "1"}
	src := runtimesettings.NewWritableMapSource(seed)
	seed["a"] = "mutated"
	snap, err := src.Load(ctx)
	if err != nil || snap["a"] != "1" {
		t.Fatalf("Load after seed mutation = (%v, %v), want a=1", snap, err)
	}
	snap["a"] = "mutated-again"
	snap2, err := src.Load(ctx)
	if err != nil || snap2["a"] != "1" {
		t.Fatalf("Load after snap mutation = (%v, %v), want a=1", snap2, err)
	}
}

func TestNewRegistry_ValidationErrors(t *testing.T) {
	t.Parallel()

	src := runtimesettings.NewWritableMapSource(nil)
	store, err := runtimesettings.New(src)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := runtimesettings.NewRegistry(nil, src, nil); !errors.Is(err, runtimesettings.ErrNilStore) {
		t.Fatalf("NewRegistry(nil store) = %v, want ErrNilStore", err)
	}

	cases := []struct {
		name string
		defs []runtimesettings.Definition
	}{
		{
			name: "empty key",
			defs: []runtimesettings.Definition{{Key: "", Kind: runtimesettings.KindString, Default: ""}},
		},
		{
			name: "whitespace in key",
			defs: []runtimesettings.Definition{{Key: "bad key", Kind: runtimesettings.KindString, Default: ""}},
		},
		{
			name: "control char in key",
			defs: []runtimesettings.Definition{{Key: "bad\x00key", Kind: runtimesettings.KindString, Default: ""}},
		},
		{
			name: "duplicate key",
			defs: []runtimesettings.Definition{
				{Key: "dup", Kind: runtimesettings.KindString, Default: "a"},
				{Key: "dup", Kind: runtimesettings.KindString, Default: "b"},
			},
		},
		{
			name: "invalid kind",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.Kind("xml"), Default: "x"}},
		},
		{
			name: "bounds on bool",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindBool, Default: "true", Min: floatPtr(0)}},
		},
		{
			name: "bounds on string",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindString, Default: "a", Max: floatPtr(5)}},
		},
		{
			name: "bounds on enum",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindEnum, Default: "a", Options: []string{"a"}, Min: floatPtr(0)}},
		},
		{
			name: "NaN min bound",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindFloat, Default: "0.5", Min: floatPtr(math.NaN())}},
		},
		{
			name: "Inf max bound",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindFloat, Default: "0.5", Max: floatPtr(math.Inf(1))}},
		},
		{
			name: "min exceeds max",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindInt, Default: "5", Min: floatPtr(10), Max: floatPtr(5)}},
		},
		{
			name: "options on non-enum",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindString, Default: "a", Options: []string{"a"}}},
		},
		{
			name: "empty enum options",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindEnum, Default: "a"}},
		},
		{
			name: "blank enum option",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindEnum, Default: "a", Options: []string{"a", "  "}}},
		},
		{
			name: "untrimmed enum option",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindEnum, Default: "a", Options: []string{"a", " b"}}},
		},
		{
			name: "duplicate enum option",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindEnum, Default: "a", Options: []string{"a", "a"}}},
		},
		{
			name: "default fails validation",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindInt, Default: "500", Min: floatPtr(1), Max: floatPtr(100)}},
		},
		{
			name: "default not in enum",
			defs: []runtimesettings.Definition{{Key: "k", Kind: runtimesettings.KindEnum, Default: "ws", Options: []string{"sse", "poll"}}},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := runtimesettings.NewRegistry(store, src, tc.defs); !errors.Is(err, runtimesettings.ErrInvalidDefinition) {
				t.Fatalf("NewRegistry(%s) err = %v, want ErrInvalidDefinition", tc.name, err)
			}
		})
	}
}

func TestRegistry_ValidateAllKinds(t *testing.T) {
	t.Parallel()

	src := runtimesettings.NewWritableMapSource(nil)
	store, err := runtimesettings.New(src)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	reg, err := runtimesettings.NewRegistry(store, src, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	if _, err := reg.Validate("unknown.key", "1"); !errors.Is(err, runtimesettings.ErrUnknownKey) {
		t.Fatalf("Validate(unknown) = %v, want ErrUnknownKey", err)
	}

	validCases := []struct {
		key  string
		raw  string
		want string
	}{
		{"worker.concurrency", " 042 ", "42"},
		{"telemetry.sample_rate", " -0.0 ", "0"},
		{"telemetry.sample_rate", " 0.750 ", "0.75"},
		{"feature.audit_enabled", " 1 ", "true"},
		{"feature.audit_enabled", " FALSE ", "false"},
		{"app.region", "  eu-west-1  ", "eu-west-1"},
		{"app.region", "   ", ""},
		{"http.request_timeout", " 1500ms ", "1.5s"},
		{"stream.transport", " poll ", "poll"},
	}
	for _, tc := range validCases {
		got, err := reg.Validate(tc.key, tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("Validate(%q, %q) = (%q, %v), want (%q, nil)", tc.key, tc.raw, got, err, tc.want)
		}
	}

	invalidCases := []struct {
		key string
		raw string
	}{
		{"worker.concurrency", "abc"},
		{"worker.concurrency", "0"},
		{"worker.concurrency", "257"},
		{"telemetry.sample_rate", "not-a-float"},
		{"telemetry.sample_rate", "NaN"},
		{"telemetry.sample_rate", "+Inf"},
		{"telemetry.sample_rate", "-Inf"},
		{"telemetry.sample_rate", "-0.1"},
		{"telemetry.sample_rate", "1.1"},
		{"feature.audit_enabled", "maybe"},
		{"http.request_timeout", "forever"},
		{"http.request_timeout", "50ms"},
		{"http.request_timeout", "2m"},
		{"stream.transport", "grpc"},
	}
	for _, tc := range invalidCases {
		if _, err := reg.Validate(tc.key, tc.raw); !errors.Is(err, runtimesettings.ErrInvalidValue) {
			t.Fatalf("Validate(%q, %q) err = %v, want ErrInvalidValue", tc.key, tc.raw, err)
		}
	}
}

func TestRegistry_SetResetListGetSecretsAndImmutability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	src := runtimesettings.NewWritableMapSource(nil)
	// Long TTL proves Set/Reset invalidate & refresh Store immediately.
	store, err := runtimesettings.New(src, runtimesettings.WithTTL(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defs := sampleDefinitions()
	reg, err := runtimesettings.NewRegistry(store, src, defs)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Mutating caller's original slice/pointers must not affect Registry.
	*defs[0].Min = 999
	defs[5].Options[0] = "mutated"

	list := reg.List()
	if len(list) != len(defs) {
		t.Fatalf("len(List) = %d, want %d", len(list), len(defs))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Key >= list[i].Key {
			t.Fatalf("List not sorted by key: %q >= %q", list[i-1].Key, list[i].Key)
		}
	}

	// Mutating returned Entry pointers/slices must not affect Registry.
	e0, err := reg.Get("worker.concurrency")
	if err != nil {
		t.Fatalf("Get(worker.concurrency): %v", err)
	}
	*e0.Min = -500
	*e0.Max = -500
	if _, err := reg.Validate("worker.concurrency", "50"); err != nil {
		t.Fatalf("mutating returned Entry bounds corrupted Registry: %v", err)
	}

	if _, err := reg.Get("missing"); !errors.Is(err, runtimesettings.ErrUnknownKey) {
		t.Fatalf("Get(missing) = %v, want ErrUnknownKey", err)
	}

	// Set updates source, invalidates & immediately refreshes Store.
	updated, err := reg.Set(ctx, "worker.concurrency", " 64 ", "admin-42")
	if err != nil {
		t.Fatalf("Set(worker.concurrency): %v", err)
	}
	if updated.Value != "64" || !updated.Overridden {
		t.Fatalf("updated entry = %+v", updated)
	}
	if got := store.Int("worker.concurrency", 16, 1, 256); got != 64 {
		t.Fatalf("Store.Int after Set = %d, want 64 (immediate refresh)", got)
	}
	if got := src.UpdatedBy("worker.concurrency"); got != "admin-42" {
		t.Fatalf("UpdatedBy = %q, want admin-42", got)
	}

	gotEntry, err := reg.Get("worker.concurrency")
	if err != nil || gotEntry.Value != "64" || !gotEntry.Overridden {
		t.Fatalf("Get after Set = (%+v, %v)", gotEntry, err)
	}

	// Secret redaction in List, Get, Set, and Reset while Store holds raw secret.
	secEntry, err := reg.Set(ctx, "webhook.signing_secret", "super-live-secret", "admin-42")
	if err != nil {
		t.Fatalf("Set(secret): %v", err)
	}
	if secEntry.Value != runtimesettings.RedactedValue || secEntry.Default != runtimesettings.RedactedValue || !secEntry.Overridden {
		t.Fatalf("secret Set entry leaked values: %+v", secEntry)
	}
	if got := store.String("webhook.signing_secret", ""); got != "super-live-secret" {
		t.Fatalf("Store.String(secret) = %q, want raw secret", got)
	}
	for _, item := range reg.List() {
		if item.Key == "webhook.signing_secret" {
			if item.Value != runtimesettings.RedactedValue || item.Default != runtimesettings.RedactedValue || !item.Overridden {
				t.Fatalf("List leaked secret: %+v", item)
			}
		}
		if item.Key == "webhook.secondary_secret" {
			if item.Value != runtimesettings.RedactedValue || item.Default != "" || item.Overridden {
				t.Fatalf("List empty-default secret mismatch: %+v", item)
			}
		}
	}

	// Reset deletes override, invalidates & refreshes Store immediately.
	resetEntry, err := reg.Reset(ctx, "worker.concurrency")
	if err != nil {
		t.Fatalf("Reset(worker.concurrency): %v", err)
	}
	if resetEntry.Value != "16" || resetEntry.Overridden {
		t.Fatalf("Reset entry = %+v", resetEntry)
	}
	if got := store.Int("worker.concurrency", 16, 1, 256); got != 16 {
		t.Fatalf("Store.Int after Reset = %d, want 16", got)
	}
}

type failingWritableSource struct {
	mu      sync.Mutex
	values  map[string]string
	setErr  error
	delErr  error
	loadErr error
}

func (f *failingWritableSource) Load(_ context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	cp := make(map[string]string, len(f.values))
	for k, v := range f.values {
		cp[k] = v
	}
	return cp, nil
}

func (f *failingWritableSource) Set(_ context.Context, key, value, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	if f.values == nil {
		f.values = make(map[string]string)
	}
	f.values[key] = value
	return nil
}

func (f *failingWritableSource) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.values, key)
	return nil
}

func TestRegistry_ReadOnlyErrorsAndConcurrency(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	// Read-only registry (writer == nil).
	roSrc := runtimesettings.NewMapSource(map[string]string{"worker.concurrency": "32"})
	roStore, err := runtimesettings.New(roSrc)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	roReg, err := runtimesettings.NewRegistry(roStore, nil, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry(read-only): %v", err)
	}
	if _, err := roReg.Set(ctx, "worker.concurrency", "64", "admin"); !errors.Is(err, runtimesettings.ErrReadOnlySource) {
		t.Fatalf("read-only Set err = %v, want ErrReadOnlySource", err)
	}
	if _, err := roReg.Reset(ctx, "worker.concurrency"); !errors.Is(err, runtimesettings.ErrReadOnlySource) {
		t.Fatalf("read-only Reset err = %v, want ErrReadOnlySource", err)
	}
	if e, err := roReg.Get("worker.concurrency"); err != nil || e.Value != "32" || !e.Overridden {
		t.Fatalf("read-only Get = (%+v, %v)", e, err)
	}

	// Error paths on writable Registry: canceled ctx, unknown key, invalid value, backend write/delete/refresh failure.
	failSrc := &failingWritableSource{}
	failStore, err := runtimesettings.New(failSrc)
	if err != nil {
		t.Fatalf("New(failSrc): %v", err)
	}
	failReg, err := runtimesettings.NewRegistry(failStore, failSrc, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry(failSrc): %v", err)
	}

	if _, err := failReg.Set(canceled, "worker.concurrency", "32", "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Set(canceled) = %v", err)
	}
	if _, err := failReg.Reset(canceled, "worker.concurrency"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Reset(canceled) = %v", err)
	}
	if _, err := failReg.Set(ctx, "unknown", "32", "a"); !errors.Is(err, runtimesettings.ErrUnknownKey) {
		t.Fatalf("Set(unknown) = %v", err)
	}
	if _, err := failReg.Reset(ctx, "unknown"); !errors.Is(err, runtimesettings.ErrUnknownKey) {
		t.Fatalf("Reset(unknown) = %v", err)
	}
	if _, err := failReg.Set(ctx, "worker.concurrency", "9999", "a"); !errors.Is(err, runtimesettings.ErrInvalidValue) {
		t.Fatalf("Set(out-of-bounds) = %v", err)
	}

	writeErr := errors.New("write failed")
	failSrc.setErr = writeErr
	if _, err := failReg.Set(ctx, "worker.concurrency", "32", "a"); !errors.Is(err, writeErr) {
		t.Fatalf("Set(writeErr) = %v", err)
	}
	failSrc.setErr = nil

	delErr := errors.New("delete failed")
	failSrc.delErr = delErr
	if _, err := failReg.Reset(ctx, "worker.concurrency"); !errors.Is(err, delErr) {
		t.Fatalf("Reset(delErr) = %v", err)
	}
	failSrc.delErr = nil

	// Write succeeds, subsequent Refresh fails: committed Entry is returned alongside refresh error.
	refreshErr := errors.New("reload timeout")
	failSrc.loadErr = refreshErr
	entry, err := failReg.Set(ctx, "worker.concurrency", "48", "admin")
	if !errors.Is(err, refreshErr) || entry.Value != "48" || !entry.Overridden {
		t.Fatalf("Set(refreshErr) = (%+v, %v)", entry, err)
	}
	resetEntry, err := failReg.Reset(ctx, "worker.concurrency")
	if !errors.Is(err, refreshErr) || resetEntry.Value != "16" || resetEntry.Overridden {
		t.Fatalf("Reset(refreshErr) = (%+v, %v)", resetEntry, err)
	}

	// Concurrent Set/Reset/List/Get under -race.
	liveSrc := runtimesettings.NewWritableMapSource(nil)
	liveStore, err := runtimesettings.New(liveSrc, runtimesettings.WithTTL(time.Minute))
	if err != nil {
		t.Fatalf("New(liveSrc): %v", err)
	}
	liveReg, err := runtimesettings.NewRegistry(liveStore, liveSrc, sampleDefinitions())
	if err != nil {
		t.Fatalf("NewRegistry(liveSrc): %v", err)
	}

	var wg sync.WaitGroup
	var errs atomic.Int32
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				val := fmt.Sprintf("%d", (id*10+i)%200+1)
				if _, err := liveReg.Set(ctx, "worker.concurrency", val, "admin"); err != nil {
					errs.Add(1)
				}
				_ = liveReg.List()
				if _, err := liveReg.Get("worker.concurrency"); err != nil {
					errs.Add(1)
				}
				if i%5 == 0 {
					if _, err := liveReg.Reset(ctx, "worker.concurrency"); err != nil {
						errs.Add(1)
					}
				}
			}
		}(g)
	}
	wg.Wait()
	if errs.Load() != 0 {
		t.Fatalf("concurrent Registry operations produced %d errors", errs.Load())
	}
}

func ExampleRegistry() {
	src := runtimesettings.NewWritableMapSource(nil)
	store, _ := runtimesettings.New(src, runtimesettings.WithTTL(time.Minute))
	minWorkers := 1.0
	maxWorkers := 128.0
	reg, _ := runtimesettings.NewRegistry(store, src, []runtimesettings.Definition{
		{
			Key:     "worker.concurrency",
			Kind:    runtimesettings.KindInt,
			Default: "16",
			Min:     &minWorkers,
			Max:     &maxWorkers,
		},
	})
	entry, _ := reg.Set(context.Background(), "worker.concurrency", "32", "ops-admin")
	fmt.Println(entry.Key, entry.Value, entry.Overridden, store.Int("worker.concurrency", 16, 1, 128))
	// Output:
	// worker.concurrency 32 true 32
}
