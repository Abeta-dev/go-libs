// SPDX-License-Identifier: MIT

package featureflag_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/featureflag"
)

func TestBucketDeterminismAndDistribution(t *testing.T) {
	t.Parallel()

	// Verify exact SHA-256 formula and trimming behavior.
	sum := sha256.Sum256([]byte("tenant-alpha:beta_search"))
	want := int(binary.BigEndian.Uint32(sum[:4]) % 100)

	got1 := featureflag.Bucket("tenant-alpha", "beta_search")
	got2 := featureflag.Bucket("  tenant-alpha  ", "\tbeta_search\n")
	if got1 != want || got2 != want {
		t.Fatalf("Bucket mismatch: got1=%d got2=%d want=%d", got1, got2, want)
	}

	// Verify long-key (>128 byte stack buffer) path matches canonical SHA-256 formula.
	longTenant := "tenant-" + string(make([]byte, 96))
	longKey := "flag-" + string(make([]byte, 64))
	longSum := sha256.Sum256([]byte(longTenant + ":" + longKey))
	wantLong := int(binary.BigEndian.Uint32(longSum[:4]) % 100)
	if gotLong := featureflag.Bucket(longTenant, longKey); gotLong != wantLong {
		t.Fatalf("long Bucket mismatch: got=%d want=%d", gotLong, wantLong)
	}

	// Verify distribution spans [0, 99] cleanly across 1000 tenants.
	inRange := 0
	for i := range 1000 {
		b := featureflag.Bucket(fmt.Sprintf("tenant-%d", i), "rollout_flag")
		if b < 0 || b >= 100 {
			t.Fatalf("bucket %d out of [0, 99]", b)
		}
		if b < 50 {
			inRange++
		}
	}
	if inRange < 400 || inRange > 600 {
		t.Fatalf("unexpected bucket skew for 50%% rollout: %d/1000", inRange)
	}
}

func TestMemoryStoreCRUDAndValidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	// NewMemoryStore ignores invalid initial keys and trims valid ones.
	ms := featureflag.NewMemoryStore(
		featureflag.Flag{Key: "  beta_ui  ", Enabled: true, RolloutPct: 100},
		featureflag.Flag{Key: "   "},
		featureflag.Flag{Key: "bad\tkey"},
	)

	flags, err := ms.LoadFlags(ctx)
	if err != nil || len(flags) != 1 || flags[0].Key != "beta_ui" {
		t.Fatalf("LoadFlags = (%+v, %v), want 1 flag beta_ui", flags, err)
	}

	// UpsertFlag validation & sorting.
	if err := ms.UpsertFlag(ctx, featureflag.Flag{Key: "alpha_api", Enabled: true, RolloutPct: 50}); err != nil {
		t.Fatalf("UpsertFlag failed: %v", err)
	}
	flags, err = ms.LoadFlags(ctx)
	if err != nil || len(flags) != 2 || flags[0].Key != "alpha_api" || flags[1].Key != "beta_ui" {
		t.Fatalf("expected sorted flags [alpha_api, beta_ui], got %+v (err=%v)", flags, err)
	}
	if flags[0].UpdatedAt.IsZero() {
		t.Fatal("expected UpdatedAt to be auto-populated")
	}

	for _, bad := range []featureflag.Flag{
		{Key: ""},
		{Key: "has space"},
		{Key: "ctrl\x00char"},
	} {
		if err := ms.UpsertFlag(ctx, bad); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
			t.Fatalf("UpsertFlag(%q) err = %v, want ErrInvalidFlagKey", bad.Key, err)
		}
	}
	for _, pct := range []int{-1, 101} {
		if err := ms.UpsertFlag(ctx, featureflag.Flag{Key: "k", RolloutPct: pct}); !errors.Is(err, featureflag.ErrInvalidRolloutPct) {
			t.Fatalf("UpsertFlag(pct=%d) err = %v, want ErrInvalidRolloutPct", pct, err)
		}
	}

	// Overrides CRUD & validation.
	if _, err := ms.LoadOverrides(ctx, "   "); !errors.Is(err, featureflag.ErrEmptyTenantID) {
		t.Fatalf("LoadOverrides(empty) err = %v, want ErrEmptyTenantID", err)
	}
	if err := ms.SetOverride(ctx, featureflag.Override{TenantID: "", FlagKey: "alpha_api"}); !errors.Is(err, featureflag.ErrEmptyTenantID) {
		t.Fatalf("SetOverride(empty tenant) err = %v, want ErrEmptyTenantID", err)
	}
	if err := ms.SetOverride(ctx, featureflag.Override{TenantID: "t1", FlagKey: "bad key"}); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
		t.Fatalf("SetOverride(bad key) err = %v, want ErrInvalidFlagKey", err)
	}
	if err := ms.SetOverride(ctx, featureflag.Override{TenantID: "t1", FlagKey: "beta_ui", Enabled: false}); err != nil {
		t.Fatalf("SetOverride(beta_ui) failed: %v", err)
	}
	if err := ms.SetOverride(ctx, featureflag.Override{TenantID: "t1", FlagKey: "alpha_api", Enabled: true, Reason: "pilot"}); err != nil {
		t.Fatalf("SetOverride(alpha_api) failed: %v", err)
	}

	ovs, err := ms.LoadOverrides(ctx, "t1")
	if err != nil || len(ovs) != 2 || ovs[0].FlagKey != "alpha_api" || ovs[1].FlagKey != "beta_ui" {
		t.Fatalf("LoadOverrides(t1) = (%+v, %v), want sorted [alpha_api, beta_ui]", ovs, err)
	}

	if err := ms.DeleteOverride(ctx, "", "alpha_api"); !errors.Is(err, featureflag.ErrEmptyTenantID) {
		t.Fatalf("DeleteOverride(empty tenant) err = %v, want ErrEmptyTenantID", err)
	}
	if err := ms.DeleteOverride(ctx, "t1", " "); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
		t.Fatalf("DeleteOverride(empty key) err = %v, want ErrInvalidFlagKey", err)
	}
	if err := ms.DeleteOverride(ctx, "t1", "alpha_api"); err != nil {
		t.Fatalf("DeleteOverride(alpha_api) failed: %v", err)
	}
	if err := ms.DeleteOverride(ctx, "t1", "beta_ui"); err != nil {
		t.Fatalf("DeleteOverride(beta_ui) failed: %v", err)
	}
	// Idempotent delete on missing tenant.
	if err := ms.DeleteOverride(ctx, "t1", "beta_ui"); err != nil {
		t.Fatalf("DeleteOverride(idempotent) failed: %v", err)
	}
	ovs, err = ms.LoadOverrides(ctx, "t1")
	if err != nil || len(ovs) != 0 {
		t.Fatalf("expected 0 overrides after delete, got %+v (err=%v)", ovs, err)
	}

	// Context cancellation on every MemoryStore method.
	if _, err := ms.LoadFlags(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadFlags(canceled) = %v, want context.Canceled", err)
	}
	if _, err := ms.LoadOverrides(canceledCtx, "t1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadOverrides(canceled) = %v, want context.Canceled", err)
	}
	if err := ms.UpsertFlag(canceledCtx, featureflag.Flag{Key: "k"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpsertFlag(canceled) = %v, want context.Canceled", err)
	}
	if err := ms.SetOverride(canceledCtx, featureflag.Override{TenantID: "t1", FlagKey: "k"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SetOverride(canceled) = %v, want context.Canceled", err)
	}
	if err := ms.DeleteOverride(canceledCtx, "t1", "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteOverride(canceled) = %v, want context.Canceled", err)
	}
}

func TestRegistryEvaluationPrecedenceAndResolveAll(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	reg := featureflag.NewRegistry(nil, nil, featureflag.WithTTL(0), featureflag.WithNow(nil))

	// Find deterministic tenant IDs whose buckets fall below and at/above 30 for "partial_rollout".
	var inTenant, outTenant string
	for i := range 500 {
		cand := fmt.Sprintf("tenant-%d", i)
		b := featureflag.Bucket(cand, "partial_rollout")
		if inTenant == "" && b < 30 {
			inTenant = cand
		}
		if outTenant == "" && b >= 30 {
			outTenant = cand
		}
		if inTenant != "" && outTenant != "" {
			break
		}
	}

	seed := []featureflag.Flag{
		{Key: "disabled_flag", Enabled: false, RolloutPct: 100},
		{Key: "zero_rollout", Enabled: true, RolloutPct: 0},
		{Key: "full_rollout", Enabled: true, RolloutPct: 100},
		{Key: "partial_rollout", Enabled: true, RolloutPct: 30},
	}
	for _, f := range seed {
		if err := reg.UpsertFlag(ctx, f); err != nil {
			t.Fatalf("UpsertFlag(%s) failed: %v", f.Key, err)
		}
	}

	// ListFlags returns sorted catalog.
	listed, err := reg.ListFlags(ctx)
	if err != nil || len(listed) != 4 || listed[0].Key != "disabled_flag" || listed[3].Key != "zero_rollout" {
		t.Fatalf("ListFlags = (%+v, %v)", listed, err)
	}

	// 1. Global disabled (without override).
	dec, err := reg.Evaluate(ctx, inTenant, "disabled_flag")
	if err != nil || dec.Enabled || dec.Source != featureflag.SourceGlobalDisabled {
		t.Fatalf("disabled_flag decision = (%+v, %v)", dec, err)
	}

	// 2. Rollout zero.
	dec, err = reg.Evaluate(ctx, inTenant, "zero_rollout")
	if err != nil || dec.Enabled || dec.Source != featureflag.SourceRolloutZero {
		t.Fatalf("zero_rollout decision = (%+v, %v)", dec, err)
	}

	// 3. Global enabled (100% rollout, also works with empty tenantID).
	dec, err = reg.Evaluate(ctx, "", "full_rollout")
	if err != nil || !dec.Enabled || dec.Source != featureflag.SourceGlobalEnabled {
		t.Fatalf("full_rollout decision = (%+v, %v)", dec, err)
	}

	// 4. Deterministic rollout bucketing (below vs at/above threshold).
	decIn, err := reg.Evaluate(ctx, inTenant, "partial_rollout")
	if err != nil || !decIn.Enabled || decIn.Source != featureflag.SourceRolloutBucket || decIn.Bucket >= 30 {
		t.Fatalf("partial_rollout in-bucket = (%+v, %v)", decIn, err)
	}
	decOut, err := reg.Evaluate(ctx, outTenant, "partial_rollout")
	if err != nil || decOut.Enabled || decOut.Source != featureflag.SourceRolloutBucket || decOut.Bucket < 30 {
		t.Fatalf("partial_rollout out-of-bucket = (%+v, %v)", decOut, err)
	}

	// 5. Explicit tenant override wins over global disabled AND global enabled.
	if err := reg.SetTenantOverride(ctx, featureflag.Override{
		TenantID: inTenant,
		FlagKey:  "disabled_flag",
		Enabled:  true,
		Reason:   "early_access",
	}); err != nil {
		t.Fatalf("SetTenantOverride(enable) failed: %v", err)
	}
	if err := reg.SetTenantOverride(ctx, featureflag.Override{
		TenantID: inTenant,
		FlagKey:  "full_rollout",
		Enabled:  false,
		Reason:   "opt_out",
	}); err != nil {
		t.Fatalf("SetTenantOverride(disable) failed: %v", err)
	}

	dec, err = reg.Evaluate(ctx, inTenant, "disabled_flag")
	if err != nil || !dec.Enabled || dec.Source != featureflag.SourceTenantOverride {
		t.Fatalf("override-enabled decision = (%+v, %v)", dec, err)
	}
	dec, err = reg.Evaluate(ctx, inTenant, "full_rollout")
	if err != nil || dec.Enabled || dec.Source != featureflag.SourceTenantOverride {
		t.Fatalf("override-disabled decision = (%+v, %v)", dec, err)
	}

	// ResolveAll with tenant and with empty tenant.
	allTenant, err := reg.ResolveAll(ctx, inTenant)
	if err != nil || len(allTenant) != 4 || !allTenant["disabled_flag"].Enabled || allTenant["full_rollout"].Enabled {
		t.Fatalf("ResolveAll(inTenant) = (%+v, %v)", allTenant, err)
	}
	allGlobal, err := reg.ResolveAll(ctx, "")
	if err != nil || len(allGlobal) != 4 || allGlobal["disabled_flag"].Enabled || !allGlobal["full_rollout"].Enabled {
		t.Fatalf("ResolveAll(empty) = (%+v, %v)", allGlobal, err)
	}

	// DeleteTenantOverride immediately restores global rule.
	if err := reg.DeleteTenantOverride(ctx, inTenant, "disabled_flag"); err != nil {
		t.Fatalf("DeleteTenantOverride failed: %v", err)
	}
	if reg.IsEnabled(ctx, inTenant, "disabled_flag") {
		t.Fatal("expected disabled_flag to revert to false immediately after DeleteTenantOverride")
	}

	// Unknown flag & invalid key handling.
	decMissing, err := reg.Evaluate(ctx, inTenant, "unknown_flag")
	if !errors.Is(err, featureflag.ErrFlagNotFound) || decMissing.Source != featureflag.SourceDefault || decMissing.Enabled {
		t.Fatalf("unknown flag = (%+v, %v), want ErrFlagNotFound + SourceDefault", decMissing, err)
	}
	if _, err := reg.Evaluate(ctx, inTenant, "   "); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
		t.Fatalf("invalid key err = %v, want ErrInvalidFlagKey", err)
	}
	if reg.IsEnabled(ctx, inTenant, "unknown_flag") {
		t.Fatal("IsEnabled for unknown flag must be false")
	}

	// Registry write validation errors.
	if err := reg.UpsertFlag(ctx, featureflag.Flag{Key: ""}); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
		t.Fatalf("UpsertFlag(empty) = %v", err)
	}
	if err := reg.UpsertFlag(ctx, featureflag.Flag{Key: "k", RolloutPct: 120}); !errors.Is(err, featureflag.ErrInvalidRolloutPct) {
		t.Fatalf("UpsertFlag(120) = %v", err)
	}
	if err := reg.SetTenantOverride(ctx, featureflag.Override{TenantID: "", FlagKey: "k"}); !errors.Is(err, featureflag.ErrEmptyTenantID) {
		t.Fatalf("SetTenantOverride(empty tenant) = %v", err)
	}
	if err := reg.SetTenantOverride(ctx, featureflag.Override{TenantID: "t1", FlagKey: ""}); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
		t.Fatalf("SetTenantOverride(empty key) = %v", err)
	}
	if err := reg.DeleteTenantOverride(ctx, "", "k"); !errors.Is(err, featureflag.ErrEmptyTenantID) {
		t.Fatalf("DeleteTenantOverride(empty tenant) = %v", err)
	}
	if err := reg.DeleteTenantOverride(ctx, "t1", ""); !errors.Is(err, featureflag.ErrInvalidFlagKey) {
		t.Fatalf("DeleteTenantOverride(empty key) = %v", err)
	}
}

type hookStore struct {
	mu               sync.Mutex
	inner            *featureflag.MemoryStore
	loadFlagsCalls   atomic.Int32
	loadOvCalls      atomic.Int32
	flagsErr         error
	overridesErr     error
	upsertErr        error
	setOverrideErr   error
	deleteOverrideEr error
	onLoadFlags      func()
	onLoadOverrides  func()
}

func (h *hookStore) LoadFlags(ctx context.Context) ([]featureflag.Flag, error) {
	h.loadFlagsCalls.Add(1)
	h.mu.Lock()
	err := h.flagsErr
	cb := h.onLoadFlags
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
	if err != nil {
		return nil, err
	}
	return h.inner.LoadFlags(ctx)
}

func (h *hookStore) LoadOverrides(ctx context.Context, tenantID string) ([]featureflag.Override, error) {
	h.loadOvCalls.Add(1)
	h.mu.Lock()
	err := h.overridesErr
	cb := h.onLoadOverrides
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
	if err != nil {
		return nil, err
	}
	return h.inner.LoadOverrides(ctx, tenantID)
}

func (h *hookStore) UpsertFlag(ctx context.Context, flag featureflag.Flag) error {
	h.mu.Lock()
	err := h.upsertErr
	h.mu.Unlock()
	if err != nil {
		return err
	}
	return h.inner.UpsertFlag(ctx, flag)
}

func (h *hookStore) SetOverride(ctx context.Context, override featureflag.Override) error {
	h.mu.Lock()
	err := h.setOverrideErr
	h.mu.Unlock()
	if err != nil {
		return err
	}
	return h.inner.SetOverride(ctx, override)
}

func (h *hookStore) DeleteOverride(ctx context.Context, tenantID, flagKey string) error {
	h.mu.Lock()
	err := h.deleteOverrideEr
	h.mu.Unlock()
	if err != nil {
		return err
	}
	return h.inner.DeleteOverride(ctx, tenantID, flagKey)
}

func TestRegistryCachingTTLInvalidationAndFailSafe(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, time.December, 16, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clockFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	store := &hookStore{
		inner: featureflag.NewMemoryStore(
			featureflag.Flag{Key: "export_v2", Enabled: false, RolloutPct: 100, DefaultOn: true},
		),
	}
	reg := featureflag.NewRegistry(store, featureflag.WithTTL(10*time.Second), featureflag.WithNow(clockFn))

	// First call populates both caches.
	if reg.IsEnabled(ctx, "t1", "export_v2") {
		t.Fatal("expected disabled initially")
	}
	if store.loadFlagsCalls.Load() != 1 || store.loadOvCalls.Load() != 1 {
		t.Fatalf("expected 1 load each, got flags=%d ov=%d", store.loadFlagsCalls.Load(), store.loadOvCalls.Load())
	}

	// Second call within TTL hits cache.
	if reg.IsEnabled(ctx, "t1", "export_v2") {
		t.Fatal("expected cached disabled")
	}
	if store.loadFlagsCalls.Load() != 1 || store.loadOvCalls.Load() != 1 {
		t.Fatalf("expected cache hit, got flags=%d ov=%d", store.loadFlagsCalls.Load(), store.loadOvCalls.Load())
	}

	// Advance beyond TTL -> reloads both flags and overrides.
	advance(11 * time.Second)
	if reg.IsEnabled(ctx, "t1", "export_v2") {
		t.Fatal("expected disabled after TTL reload")
	}
	if store.loadFlagsCalls.Load() != 2 || store.loadOvCalls.Load() != 2 {
		t.Fatalf("expected 2 loads after TTL expiry, got flags=%d ov=%d", store.loadFlagsCalls.Load(), store.loadOvCalls.Load())
	}

	// Explicit Invalidate forces reload on next call.
	reg.Invalidate()
	if _, err := reg.ListFlags(ctx); err != nil {
		t.Fatalf("ListFlags after Invalidate failed: %v", err)
	}
	if store.loadFlagsCalls.Load() != 3 {
		t.Fatalf("expected 3 flag loads after Invalidate, got %d", store.loadFlagsCalls.Load())
	}

	// Store failure on overrides -> Evaluate/ResolveAll fail, IsEnabled fails safe to Flag.DefaultOn (true).
	boom := errors.New("backend unavailable")
	store.mu.Lock()
	store.overridesErr = boom
	store.mu.Unlock()
	reg.InvalidateTenant("t1")

	if _, err := reg.Evaluate(ctx, "t1", "export_v2"); !errors.Is(err, boom) {
		t.Fatalf("Evaluate with override error = %v, want boom", err)
	}
	if _, err := reg.ResolveAll(ctx, "t1"); !errors.Is(err, boom) {
		t.Fatalf("ResolveAll with override error = %v, want boom", err)
	}
	if !reg.IsEnabled(ctx, "t1", "export_v2") {
		t.Fatal("IsEnabled must fail safe to Flag.DefaultOn=true on override load error")
	}

	// Store failure on flags -> Evaluate/ResolveAll/ListFlags fail, IsEnabled still uses cached DefaultOn.
	store.mu.Lock()
	store.flagsErr = boom
	store.overridesErr = nil
	store.mu.Unlock()
	reg.Invalidate()

	if _, err := reg.Evaluate(ctx, "t1", "export_v2"); !errors.Is(err, boom) {
		t.Fatalf("Evaluate with flags error = %v, want boom", err)
	}
	if _, err := reg.ResolveAll(ctx, "t1"); !errors.Is(err, boom) {
		t.Fatalf("ResolveAll with flags error = %v, want boom", err)
	}
	if _, err := reg.ListFlags(ctx); !errors.Is(err, boom) {
		t.Fatalf("ListFlags with flags error = %v, want boom", err)
	}
	if !reg.IsEnabled(ctx, "t1", "export_v2") {
		t.Fatal("IsEnabled must fail safe to last-known Flag.DefaultOn=true on flags load error")
	}

	// Write error propagation.
	store.mu.Lock()
	store.flagsErr = nil
	store.upsertErr = boom
	store.setOverrideErr = boom
	store.deleteOverrideEr = boom
	store.mu.Unlock()

	if err := reg.UpsertFlag(ctx, featureflag.Flag{Key: "export_v2", Enabled: true, RolloutPct: 100}); !errors.Is(err, boom) {
		t.Fatalf("UpsertFlag store error = %v, want boom", err)
	}
	if err := reg.SetTenantOverride(ctx, featureflag.Override{TenantID: "t1", FlagKey: "export_v2", Enabled: true}); !errors.Is(err, boom) {
		t.Fatalf("SetTenantOverride store error = %v, want boom", err)
	}
	if err := reg.DeleteTenantOverride(ctx, "t1", "export_v2"); !errors.Is(err, boom) {
		t.Fatalf("DeleteTenantOverride store error = %v, want boom", err)
	}

	// Generation guard: concurrent invalidation during in-flight load prevents caching stale data.
	store.mu.Lock()
	store.upsertErr = nil
	store.setOverrideErr = nil
	store.deleteOverrideEr = nil
	store.onLoadFlags = func() { reg.Invalidate() }
	store.onLoadOverrides = func() { reg.InvalidateTenant("t1") }
	store.mu.Unlock()

	prevFlags := store.loadFlagsCalls.Load()
	prevOvs := store.loadOvCalls.Load()
	if _, err := reg.Evaluate(ctx, "t1", "export_v2"); err != nil {
		t.Fatalf("Evaluate during concurrent invalidation failed: %v", err)
	}
	// Clear hooks and confirm neither stale read was cached.
	store.mu.Lock()
	store.onLoadFlags = nil
	store.onLoadOverrides = nil
	store.mu.Unlock()
	if _, err := reg.Evaluate(ctx, "t1", "export_v2"); err != nil {
		t.Fatalf("Evaluate after cleared hooks failed: %v", err)
	}
	if store.loadFlagsCalls.Load() != prevFlags+2 || store.loadOvCalls.Load() != prevOvs+2 {
		t.Fatalf("generation guard failed to prevent stale cache write: flags=%d ov=%d", store.loadFlagsCalls.Load(), store.loadOvCalls.Load())
	}
}

func TestRegistryConcurrencyRaceFree(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := featureflag.NewMemoryStore(
		featureflag.Flag{Key: "concurrent_feature", Enabled: true, RolloutPct: 50},
	)
	reg := featureflag.NewRegistry(store, featureflag.WithTTL(50*time.Millisecond))

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			tid := fmt.Sprintf("tenant-%d", id%4)
			for j := range 25 {
				_ = reg.IsEnabled(ctx, tid, "concurrent_feature")
				_, _ = reg.ResolveAll(ctx, tid)
				if j%5 == 0 {
					_ = reg.SetTenantOverride(ctx, featureflag.Override{
						TenantID: tid,
						FlagKey:  "concurrent_feature",
						Enabled:  j%2 == 0,
					})
				}
				if j%7 == 0 {
					_ = reg.UpsertFlag(ctx, featureflag.Flag{
						Key:        "concurrent_feature",
						Enabled:    true,
						RolloutPct: (j * 10) % 101,
					})
				}
				if j%11 == 0 {
					reg.Invalidate()
				}
			}
		}(i)
	}
	wg.Wait()
}

func ExampleRegistry_Evaluate() {
	ctx := context.Background()
	store := featureflag.NewMemoryStore(
		featureflag.Flag{
			Key:        "new_checkout",
			Category:   "billing",
			Enabled:    true,
			RolloutPct: 100,
		},
	)
	reg := featureflag.NewRegistry(store)
	dec, _ := reg.Evaluate(ctx, "tenant-42", "new_checkout")
	fmt.Printf("flag=%s enabled=%t source=%s\n", dec.FlagKey, dec.Enabled, dec.Source)
	// Output:
	// flag=new_checkout enabled=true source=global_enabled
}
